package sshconn

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestConnectionTimingsFollowRealHandshakeAndSharedTransport(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "pw" })
	h := dial(t, server, func(config *Config) { config.NoProbes = true })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	values := h.conn.ConnectionTimings()
	if len(values) != 4 || values[0].Stage != ConnectTCP || values[1].Stage != ConnectPreparation || values[2].Stage != ConnectKeyExchange || values[3].Stage != ConnectAuthentication || !values[3].Running {
		t.Fatalf("prompt timings = %+v", values)
	}
	h.conn.SubmitPassword("pw")
	h.phase(PhaseConnected)
	values = h.conn.ConnectionTimings()
	for _, value := range values {
		if value.Running || value.Failed || value.Elapsed < 0 {
			t.Fatalf("completed timings = %+v", values)
		}
	}
	child, err := h.conn.Share(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if got := child.ConnectionTimings(); len(got) != len(values) || got[3] != values[3] {
		t.Fatalf("shared timings = %+v, want %+v", got, values)
	}
	values[0].Failed = true
	if h.conn.ConnectionTimings()[0].Failed {
		t.Fatal("snapshot mutated connection")
	}
}

func TestConnectionTimingsIdentifyHandshakeTimeout(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "pw" })
	var peer net.Conn
	h := dial(t, server, func(config *Config) {
		config.DialTimeout = 30 * time.Millisecond
		config.TargetDialContext = func(context.Context, Endpoint) (net.Conn, error) {
			var client net.Conn
			client, peer = net.Pipe()
			return client, nil
		}
	})
	defer func() {
		if peer != nil {
			peer.Close()
		}
	}()
	h.phase(PhaseFailed)
	values := h.conn.ConnectionTimings()
	if len(values) != 3 || values[0].Stage != ConnectTransport || values[0].Failed || values[2].Stage != ConnectKeyExchange || !values[2].Failed || values[2].Running {
		t.Fatalf("timeout timings = %+v", values)
	}
}

func TestConnectionTimingsIdentifyTCPFailure(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "pw" })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	h := dial(t, server, func(config *Config) { config.Port = port })
	h.phase(PhaseFailed)
	values := h.conn.ConnectionTimings()
	if len(values) != 1 || values[0].Stage != ConnectTCP || !values[0].Failed || values[0].Running {
		t.Fatalf("TCP failure = %+v", values)
	}
}

func TestConnectionTimingsIdentifyDNSFailureWithoutChangingResolver(t *testing.T) {
	conn := &Conn{ctx: context.Background()}
	endpoint := Endpoint{Host: "unresolvable.invalid", Port: 22}
	ctx, finish := conn.dialTrace(conn.ctx, endpoint)
	var calls atomic.Int32
	dialer := tcpDialer(time.Second)
	dialer.Resolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		calls.Add(1)
		return nil, context.DeadlineExceeded
	}}
	socket, err := dialer.DialContext(ctx, "tcp", endpoint.address())
	if socket != nil {
		socket.Close()
	}
	finish(err)
	values := conn.ConnectionTimings()
	if err == nil || calls.Load() == 0 || len(values) != 1 || values[0].Stage != ConnectDNS || !values[0].Failed || values[0].Running {
		t.Fatalf("DNS failure: err=%v calls=%d timings=%+v", err, calls.Load(), values)
	}
}

func TestConnectionTimingsIdentifyAuthenticationFailure(t *testing.T) {
	server := startServer(t, func(server *testServer) { server.password = "pw" })
	h := dial(t, server, func(config *Config) {
		config.Authentication = map[Endpoint]Authentication{{Host: config.Host, Port: config.Port, User: config.User}: {Methods: AuthPassword, IdentityFiles: []string{}}}
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	prompt := h.phase(PhasePasswordPrompt)
	for attempt := range maxPasswordAttempts {
		h.conn.SubmitPassword("wrong")
		if attempt+1 < maxPasswordAttempts {
			previous := prompt.Prompt
			prompt = h.until("the next password prompt", func(status Status) bool { return status.Phase == PhasePasswordPrompt && status.Prompt > previous })
		}
	}
	h.phase(PhaseFailed)
	values := h.conn.ConnectionTimings()
	last := values[len(values)-1]
	if last.Stage != ConnectAuthentication || !last.Failed || last.Running {
		t.Fatalf("authentication failure = %+v", values)
	}
	for _, value := range values[:len(values)-1] {
		if value.Failed {
			t.Fatalf("earlier stage falsely failed: %+v", value)
		}
	}
}
