package sshconn

import (
	"context"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// connectTestServer dials the harness server and waits for it to connect.
func connectTestServer(t *testing.T, server *testServer) *harness {
	t.Helper()
	harness := dial(t, server, nil)
	harness.phase(PhaseHostKeyPrompt)
	harness.conn.TrustHostKey(false)
	harness.phase(PhasePasswordPrompt)
	harness.conn.SubmitPassword("pw")
	harness.phase(PhaseConnected)
	return harness
}

// A server-run copy needs its command session to reach this computer's
// ssh-agent: the forwarding request rides the exec session, not a shell.
func TestExecAgentForwardedRunsCommandWithAgent(t *testing.T) {
	startTestAgent(t, "exec-forward@e2e")
	server := startServer(t, func(server *testServer) {
		server.password = "pw"
		server.agentForward = true
		server.command = func(command string, channel ssh.Channel) {
			_, _ = channel.Write([]byte(command + " done\n"))
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = channel.Close()
		}
	})
	harness := connectTestServer(t, server)

	result, err := harness.conn.ExecAgentForwarded(context.Background(), "rsync -a src dst", 4096)
	if err != nil {
		t.Fatalf("agent-forwarded exec: %v", err)
	}
	if result.ExitCode != 0 || !strings.Contains(string(result.Stdout), "done") {
		t.Fatalf("unexpected exec result: %+v", result)
	}
	var lines []string
	if err := harness.conn.StreamCommandAgentForwarded(context.Background(), "seq 1 3", 1024, func(line []byte) bool {
		lines = append(lines, string(line))
		return true
	}); err != nil {
		t.Fatalf("agent-forwarded stream: %v", err)
	}
	if len(lines) != 1 || lines[0] != "seq 1 3 done\n" {
		t.Fatalf("streamed lines: %q", lines)
	}
}

// A connection without a reachable agent cannot forward one: the command is
// never started, so the caller can fall back before any work begins.
func TestExecAgentForwardedFailsWithoutAgent(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	server := startServer(t, func(server *testServer) {
		server.password = "pw"
		server.agentForward = true
		server.command = func(command string, channel ssh.Channel) {
			t.Errorf("no command may run without an agent to forward")
			_ = channel.Close()
		}
	})
	harness := connectTestServer(t, server)

	if _, err := harness.conn.ExecAgentForwarded(context.Background(), "rsync -a src dst", 4096); err == nil {
		t.Fatal("agent-forwarded exec must fail when this computer has no ssh-agent")
	}
}

// Without a server that accepts the forwarding request the command never runs
// either: an unattended copy must not continue with a half-ready session.
func TestExecAgentForwardedFailsWhenServerRefuses(t *testing.T) {
	startTestAgent(t, "refused@e2e")
	server := startServer(t, func(server *testServer) {
		server.password = "pw"
		server.command = func(command string, channel ssh.Channel) {
			t.Errorf("no command may run when the server refuses forwarding")
			_ = channel.Close()
		}
	})
	harness := connectTestServer(t, server)

	if _, err := harness.conn.ExecAgentForwarded(context.Background(), "rsync -a src dst", 4096); err == nil {
		t.Fatal("agent-forwarded exec must fail when the server refuses the request")
	}
}

// OpenSSH sshd only accepts auth-agent-req@openssh.com once per connection and
// rejects subsequent requests while keeping SSH_AUTH_SOCK active for every
// session. A probe followed by a streamed transfer must still succeed.
func TestExecAgentForwardedToleratesRepeatRefusalAfterAcceptance(t *testing.T) {
	startTestAgent(t, "once-per-conn@e2e")
	server := startServer(t, func(server *testServer) {
		server.version = "SSH-2.0-OpenSSH_9.6"
		server.password = "pw"
		server.agentForward = true
		server.agentForwardOnce = true
		server.command = func(command string, channel ssh.Channel) {
			_, _ = channel.Write([]byte(command + " ok\n"))
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = channel.Close()
		}
	})
	harness := connectTestServer(t, server)

	if _, err := harness.conn.ExecAgentForwarded(context.Background(), "probe", 4096); err != nil {
		t.Fatalf("first agent-forwarded exec: %v", err)
	}
	var lines []string
	if err := harness.conn.StreamCommandAgentForwarded(context.Background(), "transfer", 1024, func(line []byte) bool {
		lines = append(lines, string(line))
		return true
	}); err != nil {
		t.Fatalf("second agent-forwarded command must tolerate OpenSSH repeat refusal: %v", err)
	}
	if len(lines) != 1 || lines[0] != "transfer ok\n" {
		t.Fatalf("streamed lines: %q", lines)
	}
}

// Opening an interactive shell with agent forwarding first and then running a
// direct-copy command on the same connection must reuse the accepted client
// without re-sending auth-agent-req@openssh.com.
func TestShellAgentForwardFollowedByDirectCopyCommand(t *testing.T) {
	startTestAgent(t, "shell-then-direct@e2e")
	server := startServer(t, func(server *testServer) {
		server.version = "SSH-2.0-OpenSSH_9.6"
		server.password = "pw"
		server.agentForward = true
		server.agentForwardOnce = true
		server.shell = func(shell *fakeShell) { shell.exit(0) }
		server.command = func(command string, channel ssh.Channel) {
			_, _ = channel.Write([]byte(command + " ok\n"))
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = channel.Close()
		}
	})
	harness := connectTestServer(t, server)

	shell, err := harness.conn.OpenShell(ShellConfig{AgentForward: true})
	if err != nil {
		t.Fatalf("open forwarding shell: %v", err)
	}
	defer shell.Close()
	if note := shell.AgentForwardNote(); note != "" {
		t.Fatalf("unexpected shell agent-forward note: %q", note)
	}

	if _, err := harness.conn.ExecAgentForwarded(context.Background(), "probe", 4096); err != nil {
		t.Fatalf("direct probe after forwarding shell: %v", err)
	}
	var lines []string
	if err := harness.conn.StreamCommandAgentForwarded(context.Background(), "transfer", 1024, func(line []byte) bool {
		lines = append(lines, string(line))
		return true
	}); err != nil {
		t.Fatalf("direct transfer after forwarding shell: %v", err)
	}
	if len(lines) != 1 || lines[0] != "transfer ok\n" {
		t.Fatalf("streamed lines: %q", lines)
	}
}

// Concurrent agent-forwarded sessions on the same OpenSSH connection must
// serialize check, request, and record so only the first session sends
// auth-agent-req@openssh.com and every concurrent session succeeds.
func TestExecAgentForwardedConcurrentSessionsSerializeOnOpenSSH(t *testing.T) {
	startTestAgent(t, "concurrent@e2e")
	server := startServer(t, func(server *testServer) {
		server.version = "SSH-2.0-OpenSSH_9.6"
		server.password = "pw"
		server.agentForward = true
		server.agentForwardOnce = true
		server.command = func(command string, channel ssh.Channel) {
			_, _ = channel.Write([]byte(command + " ok\n"))
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = channel.Close()
		}
	})
	harness := connectTestServer(t, server)

	const workers = 6
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			if id%2 == 0 {
				_, err := harness.conn.ExecAgentForwarded(context.Background(), "exec", 4096)
				errs <- err
				return
			}
			err := harness.conn.StreamCommandAgentForwarded(context.Background(), "stream", 1024, func([]byte) bool {
				return true
			})
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent OpenSSH agent-forwarded session failed: %v", err)
		}
	}
}
