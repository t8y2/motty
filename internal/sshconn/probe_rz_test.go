package sshconn

import (
	"context"
	"io"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
)

func rzProbeServer(t *testing.T, available *atomic.Bool) *harness {
	t.Helper()
	server := startServer(t, func(server *testServer) {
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
	h := dial(t, server, func(config *Config) { config.PrimaryShell = true })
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
	h := rzProbeServer(t, &available)
	if !h.conn.ProbeRZ(context.Background()) {
		t.Fatal("ProbeRZ = false with rz installed")
	}
	available.Store(false)
	if h.conn.ProbeRZ(context.Background()) {
		t.Fatal("ProbeRZ = true when rz exited non-zero")
	}
}

func TestProbeRZIsNotSentToAnInteractiveOnlyConnection(t *testing.T) {
	var available atomic.Bool
	available.Store(true)
	h := rzProbeServer(t, &available)
	// A connection confined to its interactive session has no command session
	// to ask, so the probe is not sent at all.
	h.conn.config.InteractiveOnly = true
	if h.conn.ProbeRZ(context.Background()) {
		t.Fatal("ProbeRZ = true on an interactive-only connection")
	}
}

func TestRZProbeKnownRejectsAGatewayBanner(t *testing.T) {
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
	h := dial(t, server, func(config *Config) { config.PrimaryShell = true })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("secret")
	h.phase(PhaseConnected)
	if h.conn.RZProbeKnown() {
		t.Fatal("a JumpServer banner claimed the login-account rz probe could run")
	}
	if h.conn.ProbeRZ(context.Background()) {
		t.Fatal("ProbeRZ = true on a JumpServer banner")
	}
	if asked.Load() {
		t.Fatal("JumpServer received the login-account rz probe")
	}
}
