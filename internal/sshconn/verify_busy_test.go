package sshconn

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// A transfer keeps the transport's receive side busy, and the answer to an
// in-band keepalive request queues behind the data already in flight. Holding
// the answer past the verification bound must not end a transport that is
// demonstrably still delivering bytes: that turns a late answer into a failed
// download.
func TestVerifyKeepsABusyTransportWhoseAnswerIsQueuedBehindData(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.request = func(_ *ssh.ServerConn, request *ssh.Request) {
			if request.Type == keepAliveRequest {
				<-release
			}
			_ = request.Reply(true, nil)
		}
		server.command = func(_ string, channel ssh.Channel) {
			defer channel.Close()
			payload := make([]byte, 32*1024)
			for {
				if _, err := channel.Write(payload); err != nil {
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	})
	harness := connect(t, server)
	harness.conn.verifySilence = 500 * time.Millisecond
	session, err := harness.conn.Client().NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer session.Close()
	session.Stdout = io.Discard
	running := make(chan error, 1)
	go func() { running <- session.Run("stream") }()
	// Let the transfer fill the pipe before the probe is sent.
	time.Sleep(100 * time.Millisecond)
	go func() {
		time.Sleep(1200 * time.Millisecond)
		unblock()
	}()
	started := time.Now()
	if err := harness.conn.Verify(context.Background()); err != nil {
		t.Fatalf("Verify while data flows = %v after %v, want nil", err, time.Since(started))
	}
	if elapsed := time.Since(started); elapsed < harness.conn.verifySilence {
		t.Fatalf("Verify returned after %v, before the held answer", elapsed)
	}
	if status := harness.conn.Status(); status.Phase != PhaseConnected {
		t.Fatalf("status after a late answer = %+v", status)
	}
	select {
	case err := <-running:
		t.Fatalf("transfer ended: %v", err)
	default:
	}
}

// The other half of the same rule: a transport that delivers nothing and
// answers nothing is gone, and the probe still ends it.
func TestVerifyEndsASilentConnection(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.request = func(_ *ssh.ServerConn, _ *ssh.Request) {}
	})
	harness := connect(t, server)
	harness.conn.verifySilence = 50 * time.Millisecond
	if err := harness.conn.Verify(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Verify error = %v, want deadline exceeded", err)
	}
	status := harness.phase(PhaseClosed)
	if !errors.Is(status.Err, ErrDisconnected) {
		t.Fatalf("error = %v, want ErrDisconnected", status.Err)
	}
}
