package rdp

import (
	"context"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"motty/internal/rdpcore/protocol/x224"
)

// Motty: count the actual transport operations, not just the state the
// client reports. net.Pipe alone would silently accept a second Close.
type lifecycleConn struct {
	net.Conn
	writes atomic.Int32
	closes atomic.Int32
}

func (c *lifecycleConn) Write(p []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(p)
}

func (c *lifecycleConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}

func lifecycleClient(t *testing.T, dial func(context.Context, string, string) (net.Conn, error)) *Client {
	t.Helper()
	opts := DefaultOptions()
	opts.Host, opts.Logger, opts.Dial = "rdp.test", discardLogger, dial
	client, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestCloseBeforeConnectSkipsDial(t *testing.T) {
	client := lifecycleClient(t, func(context.Context, string, string) (net.Conn, error) {
		t.Error("dialed after Close")
		return nil, io.ErrClosedPipe
	})
	client.Close()
	if err := client.Connect(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Connect after Close: %v, want ErrClosed", err)
	}
}

func TestCloseDuringDial(t *testing.T) {
	for _, simultaneous := range []bool{false, true} {
		name := "late socket"
		if simultaneous {
			name = "simultaneous completion"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local, peer := net.Pipe()
				defer peer.Close()
				conn := &lifecycleConn{Conn: local}
				started := make(chan context.Context)
				finish := make(chan struct{})
				client := lifecycleClient(t, func(ctx context.Context, _, _ string) (net.Conn, error) {
					started <- ctx
					<-finish
					return conn, nil
				})
				result := make(chan error, 1)
				go func() { result <- client.Connect() }()
				ctx := <-started
				if simultaneous {
					go func() { <-finish; client.Close() }()
				} else {
					client.Close()
					if !errors.Is(ctx.Err(), context.Canceled) {
						t.Errorf("Close left Dial running: %v", ctx.Err())
					}
				}
				close(finish)
				synctest.Wait()
				select {
				case err := <-result:
					if !errors.Is(err, ErrClosed) {
						t.Errorf("Connect: %v, want ErrClosed", err)
					}
				default:
					t.Fatal("Connect is waiting for the peer after Close")
				}
				if !simultaneous && conn.writes.Load() != 0 {
					t.Error("sent a request on a socket returned after Close")
				}
				client.Close()
				if n := conn.closes.Load(); n != 1 {
					t.Errorf("transport closed %d times, want once", n)
				}
			})
		})
	}
}

func TestCloseInterruptsHandshake(t *testing.T) {
	for _, stage := range []ConnectionState{StateX224Negotiation, StateTLSHandshake} {
		t.Run(stage.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				local, peer := net.Pipe()
				defer peer.Close()
				conn := &lifecycleConn{Conn: local}
				client := lifecycleClient(t, func(context.Context, string, string) (net.Conn, error) {
					return conn, nil
				})
				result := make(chan error, 1)
				go func() { result <- client.Connect() }()
				if _, err := readTPKT(peer); err != nil {
					t.Fatal(err)
				}
				if stage == StateTLSHandshake {
					if _, err := peer.Write(rigConnectionConfirm(x224.ProtocolSSL)); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait() // blocked on the X.224 response or the TLS ClientHello write
				if got := client.State(); got != stage {
					t.Fatalf("state = %v, want %v", got, stage)
				}
				go client.Close()
				client.Close()
				synctest.Wait()
				select {
				case err := <-result:
					if !errors.Is(err, ErrClosed) {
						t.Fatalf("Connect: %v, want ErrClosed", err)
					}
				default:
					t.Fatal("Close did not interrupt the handshake")
				}
				if n := conn.closes.Load(); n != 1 {
					t.Fatalf("transport closed %d times, want once", n)
				}
			})
		})
	}
}

func TestCloseStopsAutoReconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := lifecycleClient(t, func(ctx context.Context, _, _ string) (net.Conn, error) {
			t.Error("redialed after cancellation")
			return nil, io.ErrClosedPipe
		})
		client.opts.AutoReconnect = true
		local, peer := net.Pipe()
		defer peer.Close()
		client.conn = local
		client.setState(StateConnected)
		client.OnDisconnect(func(err error) { t.Errorf("reported an owner's Close: %v", err) })
		client.handleDisconnect(io.ErrUnexpectedEOF)
		synctest.Wait()
		client.Close()
		synctest.Wait()
		if client.reconnecting || client.State() != StateDisconnected {
			t.Error("Close left the reconnect loop waiting for another attempt")
		}
	})
}

func TestConnectRetryAndResizeReconnect(t *testing.T) {
	cert := newRigCertificate(t)
	server := newRigServer(t, cert, []rigScript{{logon: [3]string{"", rigUser, rigSecret}}}, false)
	opts := rigOptions(t, server, cert)
	var conns []*lifecycleConn
	first := true
	opts.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		if first {
			first = false
			return nil, io.ErrUnexpectedEOF
		}
		var d net.Dialer
		conn, err := d.DialContext(ctx, network, server.listener.Addr().String())
		if err != nil {
			return nil, err
		}
		tracked := &lifecycleConn{Conn: conn}
		conns = append(conns, tracked)
		return tracked, nil
	}
	client, err := NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.Connect(); !errors.Is(err, ErrConnectionFailed) {
		t.Fatalf("first dial: %v, want ErrConnectionFailed", err)
	}
	disconnected := rigDisconnected(client)
	pictures := make(chan struct{}, 1)
	client.OnBitmap(func(*BitmapUpdate) {
		select {
		case pictures <- struct{}{}:
		default:
		}
	})
	if err := client.Connect(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	rigAwait(t, "first bitmap", pictures, disconnected)
	client.resizeViaReconnect()
	if client.State() != StateConnected || len(conns) != 2 {
		t.Fatalf("after reconnect: %v, %d connections", client.State(), len(conns))
	}
	rigAwait(t, "bitmap after resize", pictures, disconnected)
	client.Close()
	rigAwait(t, "receive loop exit", client.receiveLoopDone, disconnected)
	for i, conn := range conns {
		if n := conn.closes.Load(); n != 1 {
			t.Errorf("transport %d closed %d times, want once", i, n)
		}
	}
}
