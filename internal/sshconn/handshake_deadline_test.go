package sshconn_test

import (
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"motty/internal/sshconn"
)

// A server that accepts the TCP connection and then says nothing is what a
// path that went dark after the connect looks like: a VPN still coming back
// after the machine woke from a lock. The dial must fail within its timeout
// instead of leaving the tab connecting with nothing to reconnect.
func TestASilentServerFailsTheDialWithinItsTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// The accepted sockets are kept open and never answered. Cleanup closes the
	// listener first and waits for the accept loop, so nothing is still being
	// accepted while the held sockets are closed.
	var held []net.Conn
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			socket, err := listener.Accept()
			if err != nil {
				return
			}
			held = append(held, socket)
		}
	}()
	defer func() {
		listener.Close()
		<-accepted
		for _, socket := range held {
			socket.Close()
		}
	}()
	host, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	conn := sshconn.Dial(sshconn.Config{
		Host: host, Port: uint16(port), User: "tester",
		IdentityFiles:  []string{},
		KnownHostsPath: filepath.Join(t.TempDir(), "known_hosts"),
		DialTimeout:    200 * time.Millisecond,
		PrimaryShell:   true,
		NoProbes:       true,
	})
	defer conn.Cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		status := conn.Status()
		if status.Phase == sshconn.PhaseFailed {
			if !errors.Is(status.Err, sshconn.ErrHandshakeTimeout) {
				t.Fatalf("err = %v, want ErrHandshakeTimeout", status.Err)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still %v after 25 dial timeouts: the handshake has no bound", status.Phase)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
