package rdp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/egfx"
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

func TestDialConnConfiguresTCPKeepAlive(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			accepted <- conn
		}
	}()

	opts := DefaultOptions()
	opts.Host = "127.0.0.1"
	client, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.dialConn(listener.Addr().String())
	if err != nil {
		t.Fatalf("dialConn: %v", err)
	}
	defer conn.Close()
	if _, ok := conn.(*net.TCPConn); !ok {
		t.Fatalf("dialConn returned %T, want *net.TCPConn", conn)
	}
	server := <-accepted
	server.Close()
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
	if err := client.Close(); err != nil {
		t.Fatalf("closing an ended client: %v", err)
	}
	server.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the transport of an ended client is still open: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for egfxAckGoroutines() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := egfxAckGoroutines(); n > before {
		t.Fatalf("%d graphics goroutines outlive the ended client", n-before)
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
