package sshconn

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// A connection confined to its interactive session sends the pty and shell
// request and nothing else: no env request, no optional command session, and
// a file transport is refused locally rather than opening a second session
// channel on the transport.
func TestInteractiveOnlySendsOnlyTheInteractiveSession(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
		server.version = "SSH-2.0-OpenSSH_9.6p1"
		server.exec = func(string) (string, uint32) { return "kernel=Linux\n", 0 }
	})
	h := dial(t, server, func(config *Config) {
		config.InteractiveOnly = true
		config.PrimaryShell = true
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)

	watcher := openShell(t, h, 80, 24)
	watcher.until("the shell greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	// Give the optional probes a chance to run if any gate were missing.
	time.Sleep(50 * time.Millisecond)
	if got := server.sessionsAccepted(); got != 1 {
		t.Fatalf("accepted %d session channels, want only the interactive shell", got)
	}
	_, _, _, env, _ := fakeShellState(server)
	if len(env) != 0 {
		t.Fatalf("interactive-only shell received env requests: %v", env)
	}
	if _, err := h.conn.FileClient(context.Background()); !errors.Is(err, ErrInteractiveOnly) {
		t.Fatalf("FileClient error = %v, want ErrInteractiveOnly", err)
	}
	if got := server.sessionsAccepted(); got != 1 {
		t.Fatalf("a refused file transport opened a session channel: total %d", got)
	}
	if status := h.conn.Status(); status.Phase != PhaseConnected {
		t.Fatalf("connection ended after the refused file transport: %+v", status)
	}
}

// A gateway that refuses a command probe without closing the connection still
// proves what it permits: the connection reports the refusal, withholds later
// optional channels on the same transport and refuses file transports.
func TestRefusedCommandProbeConfinesTheConnection(t *testing.T) {
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
		server.version = "SSH-2.0-OpenSSH_9.6p1"
		server.refuseCommand = func(string) bool { return true }
	})
	h := dial(t, server, func(config *Config) {
		config.PrimaryShell = true
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)

	watcher := openShell(t, h, 80, 24)
	watcher.until("the shell greeting", func(output string) bool { return strings.Contains(output, "welcome") })
	status := h.until("the server's probe refusal", func(status Status) bool { return status.ProbeRefused })
	if status.ProbesAnswered {
		t.Fatal("a refused probe was reported as answered")
	}
	accepted := server.sessionsAccepted()
	if _, err := h.conn.FileClient(context.Background()); !errors.Is(err, ErrInteractiveOnly) {
		t.Fatalf("FileClient error = %v, want ErrInteractiveOnly", err)
	}
	if _, err := h.conn.RunCommand(context.Background(), "true", 64); !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("RunCommand error = %v, want ErrCommandRefused", err)
	}
	time.Sleep(50 * time.Millisecond)
	if got := server.sessionsAccepted(); got != accepted {
		t.Fatalf("a later optional request opened a session channel: accepted %d, then %d", accepted, got)
	}
	if _, ok := h.conn.PtyShellIntegration("token", ""); ok {
		t.Fatal("a refused server was still offered the pty directory hook")
	}
	if status := h.conn.Status(); status.Phase != PhaseConnected || !status.ProbeRefused {
		t.Fatalf("connection after refusal = %+v", status)
	}
}
