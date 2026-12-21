package sshconn

import (
	"context"
	"io"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

func rzProbeServer(t *testing.T, available *atomic.Bool, refuse func(string) bool) *testServer {
	t.Helper()
	return startServer(t, func(server *testServer) {
		server.refuseCommand = refuse
		server.password = "secret"
		server.shell = echoShell
		server.version = "SSH-2.0-OpenSSH_9.6p1"
		server.exec = func(string) (string, uint32) { return "kernel=Linux\n", 0 }
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			status := uint32(0)
			if command == shellRZProbe {
				if available.Load() {
					io.WriteString(channel, "/usr/bin/rz\n")
				} else {
					status = 1
				}
			}
			channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		}
	})
}

func connectRZProbe(t *testing.T, server *testServer, interactiveOnly bool) *harness {
	t.Helper()
	h := dial(t, server, func(config *Config) {
		config.PrimaryShell = true
		config.InteractiveOnly = interactiveOnly
	})
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	watcher := openShell(t, h, 80, 24)
	watcher.until("the shell greeting", func(output string) bool { return len(output) > 0 })
	return h
}

func TestProbeRZReportsWhetherRZIsInstalled(t *testing.T) {
	var available atomic.Bool
	available.Store(true)
	h := connectRZProbe(t, rzProbeServer(t, &available, nil), false)
	if got := h.conn.ProbeRZ(context.Background()); got != RZAvailable {
		t.Fatalf("ProbeRZ = %v with rz installed, want available", got)
	}
	available.Store(false)
	if got := h.conn.ProbeRZ(context.Background()); got != RZMissing {
		t.Fatalf("ProbeRZ = %v after a nonzero exit, want missing", got)
	}
}

func TestProbeRZIsNotSentToAnInteractiveOnlyConnection(t *testing.T) {
	var available atomic.Bool
	available.Store(true)
	server := rzProbeServer(t, &available, nil)
	h := connectRZProbe(t, server, true)
	before := server.sessionsAccepted()
	if got := h.conn.ProbeRZ(context.Background()); got != RZUnknown {
		t.Fatalf("ProbeRZ = %v on an interactive-only connection, want unknown", got)
	}
	if server.sessionsAccepted() != before {
		t.Fatal("rz probe opened a command session on an interactive-only connection")
	}
}

func TestProbeRZReportsFirstExecRefusalAsUnknown(t *testing.T) {
	var available atomic.Bool
	server := rzProbeServer(t, &available, func(command string) bool { return command == shellRZProbe })
	h := connectRZProbe(t, server, false)
	if got := h.conn.ProbeRZ(context.Background()); got != RZUnknown {
		t.Fatalf("ProbeRZ = %v on the first exec refusal, want unknown", got)
	}
	if !h.conn.Status().ProbeRefused {
		t.Fatal("the first exec refusal was not recorded")
	}
	before := server.sessionsAccepted()
	if got := h.conn.ProbeRZ(context.Background()); got != RZUnknown || server.sessionsAccepted() != before {
		t.Fatal("the remembered refusal did not suppress later rz probes")
	}
}

func TestProbeRZSkipsGatewayBanner(t *testing.T) {
	var asked atomic.Bool
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.shell = echoShell
		server.version = "SSH-2.0-JumpServer"
		server.command = func(command string, channel ssh.Channel) {
			defer channel.Close()
			if command == shellRZProbe {
				asked.Store(true)
			}
			channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		}
	})
	h := connectRZProbe(t, server, false)
	if got := h.conn.ProbeRZ(context.Background()); got != RZUnknown {
		t.Fatalf("ProbeRZ = %v on a JumpServer banner, want unknown", got)
	}
	if asked.Load() {
		t.Fatal("JumpServer received the login-account rz probe")
	}
}
