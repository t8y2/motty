package workbench

import (
	"context"
	"net"
	"testing"
	"testing/synctest"

	"motty/internal/desktop"
)

type stalledDesktopTunnel struct {
	Connection
	peer net.Conn
}

func (t *stalledDesktopTunnel) Cancel() { t.peer.Close() }

type writingDesktop struct {
	desktop.Session
	stream net.Conn
	closed bool
}

func (s *writingDesktop) Close() error {
	// The peer never reads the last write. Only ending the underlying
	// transport can interrupt it, as on a stalled SSH channel.
	s.stream.Write([]byte("shutdown"))
	err := s.stream.Close()
	s.closed = true
	return err
}

func TestRDPTunnelCancellationInterruptsShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local, peer := net.Pipe()
		defer peer.Close()
		defer local.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		session := &writingDesktop{stream: local}
		conn := &desktopConn{
			ctx: ctx, cancel: cancel,
			inner:   &stalledDesktopTunnel{peer: peer},
			session: session,
		}
		tab := Session{conn: conn, desk: &desktopView{session: session}}
		ended := make(chan struct{})
		go func() {
			tab.endConnection()
			close(ended)
		}()
		synctest.Wait()
		select {
		case <-ended:
			if !session.closed || tab.desk != nil {
				t.Fatal("closing the tab retained the session or picture")
			}
		default:
			t.Fatal("closing the tab is waiting for the peer during session shutdown")
		}
	})
}
