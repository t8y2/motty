package rdp

import (
	"context"
	"net"
	"testing"
	"time"

	rdpcore "motty/internal/rdpcore"
)

func TestNetworkRTTOnlyUsesDirectTCP(t *testing.T) {
	client := &rdpcore.Client{}
	conn := new(net.TCPConn)
	tr := newSessionTransport(func(context.Context, string, string) (net.Conn, error) { return conn, nil }, "target")
	tr.current = conn
	tr.measured, tr.rtt = time.Now(), 17*time.Millisecond
	s := Session{client: client, transport: tr}
	if d, at := s.NetworkRTT(); d != 0 || !at.IsZero() {
		t.Fatal("exposed first hop RTT for an indirect dial")
	}
	s.opts.DirectTCP = true
	if d, at := s.NetworkRTT(); d != tr.rtt || at != tr.measured || d == 0 {
		t.Fatalf("direct: %v %v", d, at)
	}
	if _, err := tr.dialConn(context.Background(), "tcp", "target"); err != nil {
		t.Fatal(err)
	}
	if !tr.measured.IsZero() || tr.rtt != 0 {
		t.Fatal("reused a previous connection's RTT")
	}
	if d, at := s.NetworkRTT(); d != 0 || !at.IsZero() {
		t.Fatalf("no socket measurement: %v %v", d, at)
	}
}
