package rdp

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"motty/internal/rdpcore/protocol/egfx"
	"motty/internal/rdpcore/protocol/orders"
	"motty/internal/rdpcore/protocol/tpkt"
)

// newConnectedPipeClient is a connected client backed by an in-memory pipe whose
// written PDUs can be observed from packets.
func newConnectedPipeClient(t *testing.T) (*Client, <-chan []byte) {
	t.Helper()
	server, conn := net.Pipe()
	t.Cleanup(func() {
		conn.Close()
		server.Close()
	})
	log := slog.New(slog.DiscardHandler)
	client := &Client{
		opts:          &Options{},
		log:           log,
		done:          make(chan struct{}),
		tpktConn:      tpkt.NewConn(conn, log),
		userChannelID: 1002,
		ioChannelID:   1003,
		framebuf:      NewFramebuffer(64, 64),
	}
	client.setState(StateConnected)
	packets := make(chan []byte, 16)
	go func() {
		defer close(packets)
		buf := make([]byte, 4096)
		for {
			n, err := server.Read(buf)
			if err != nil {
				return
			}
			packets <- append([]byte(nil), buf[:n]...)
		}
	}()
	return client, packets
}

func expectPacket(t *testing.T, packets <-chan []byte, what string) {
	t.Helper()
	select {
	case _, ok := <-packets:
		if !ok {
			t.Fatalf("%s: the connection was closed", what)
		}
	case <-time.After(time.Second):
		t.Fatalf("%s: no PDU was written", what)
	}
}

func TestSetOutputSuppressedToggles(t *testing.T) {
	client, packets := newConnectedPipeClient(t)

	if err := client.SetOutputSuppressed(true); err != nil {
		t.Fatalf("suppress output: %v", err)
	}
	expectPacket(t, packets, "suppress output")

	if err := client.SetOutputSuppressed(false); err != nil {
		t.Fatalf("resume output: %v", err)
	}
	expectPacket(t, packets, "resume output")
}

func TestMemBltCacheMissRequestsRefresh(t *testing.T) {
	client, packets := newConnectedPipeClient(t)
	client.logPdu = slog.New(slog.DiscardHandler)
	client.executeMemBlt(&orders.MemBltState{
		CacheID: 0, CacheIndex: 7,
		Left: 10, Top: 20, Width: 30, Height: 40,
	})
	expectPacket(t, packets, "bitmap cache miss refresh")
}

// egfxAckGoroutines counts the graphics handlers' acknowledgement goroutines
// that are still running.
func egfxAckGoroutines() int {
	buf := make([]byte, 1<<20)
	return strings.Count(string(buf[:runtime.Stack(buf, true)]), "egfx.NewHandler.func")
}

// A connection the server ends must let go of what it holds, even though the
// owner then closes a client that has already ended (issue #1840). The graphics
// handler's goroutine refers to the client: left running, it kept every ended
// client's framebuffer and decoder caches alive, one more per reconnection, and
// closing the tab did not release them.
func TestServerEndingReleasesTheConnection(t *testing.T) {
	before := egfxAckGoroutines()
	server, conn := net.Pipe()
	defer server.Close()
	log := slog.New(slog.DiscardHandler)
	client := &Client{opts: &Options{}, log: log, done: make(chan struct{}), conn: conn, framebuf: NewFramebuffer(64, 64)}
	client.egfxHandler = egfx.NewHandler(func([]byte) error { return nil }, log)
	client.setState(StateConnected)
	ended := make(chan error, 1)
	client.OnDisconnect(func(err error) { ended <- err })

	client.handleDisconnect(io.ErrUnexpectedEOF)
	select {
	case <-ended:
	case <-time.After(time.Second):
		t.Fatal("the ending was not reported")
	}
	server.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the transport of an ended client is still open: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("closing an ended client: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for egfxAckGoroutines() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := egfxAckGoroutines(); n > before {
		t.Fatalf("%d graphics goroutines outlive the ended client", n-before)
	}
}

// A server can stop reading just before the client sends close_notify.
// Closing again must interrupt the write, not wait for a TLS deadline.
func TestCloseInterruptsTLSShutdown(t *testing.T) {
	cert := newRigCertificate(t)
	for _, redirect := range []bool{false, true} {
		name := "session"
		if redirect {
			name = "redirect"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local, peer := net.Pipe()
				defer peer.Close()
				conn := &lifecycleConn{Conn: local}
				client := lifecycleClient(t, func(context.Context, string, string) (net.Conn, error) {
					return conn, nil
				})
				client.opts.VerifyCertificate = rigVerifyOnce(t, cert, new(atomic.Int32))
				if err := client.dialConn("rdp.test:3389"); err != nil {
					t.Fatal(err)
				}
				server := tls.Server(peer, &tls.Config{Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12})
				ready := make(chan error, 1)
				go func() { ready <- server.Handshake() }()
				if err := client.upgradeTLS(); err != nil {
					t.Fatal(err)
				}
				if err := <-ready; err != nil {
					t.Fatal(err)
				}
				client.connecting = redirect
				done := make(chan struct{})
				go func() {
					if redirect {
						client.resetForReconnect()
					} else {
						client.Close()
					}
					close(done)
				}()
				synctest.Wait()
				client.Close()
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("Close did not interrupt TLS shutdown")
				}
				if n := conn.closes.Load(); n != 1 {
					t.Fatalf("socket closed %d times, want once", n)
				}
			})
		})
	}
}

// Closing a client while it reconnects ends it: the reconnection that was under
// way does not resume the connection or report its failure to an owner that has
// already gone, and what it held is released.
func TestCloseDuringReconnectionEndsTheClient(t *testing.T) {
	first, firstServer := net.Pipe()
	defer firstServer.Close()
	attempt := make(chan net.Conn, 1)
	client, err := NewClient(&Options{
		Host: "rdp.test", Port: 3389, Width: 640, Height: 480, Logger: slog.New(slog.DiscardHandler),
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, server := net.Pipe()
			attempt <- server
			return conn, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.conn = first
	client.setState(StateConnected)
	reported := make(chan error, 1)
	client.OnDisconnect(func(err error) { reported <- err })

	resized := make(chan struct{})
	go func() {
		client.resizeViaReconnect()
		close(resized)
	}()
	server := <-attempt
	// The new connection is asking the server; the owner closes meanwhile, and
	// then the attempt fails.
	server.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := server.Read(make([]byte, 64)); err != nil {
		t.Fatalf("the reconnection never asked: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	server.Close()
	select {
	case <-resized:
	case <-time.After(5 * time.Second):
		t.Fatal("the reconnection did not end")
	}
	select {
	case err := <-reported:
		t.Fatalf("an owner that closed the client was told the reconnection failed: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	client.closeMu.Lock()
	closed, reconnecting := client.closed, client.reconnecting
	client.closeMu.Unlock()
	if !closed || reconnecting {
		t.Fatalf("after closing during a reconnection: closed %v, reconnecting %v", closed, reconnecting)
	}
}
