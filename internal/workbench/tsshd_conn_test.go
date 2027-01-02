package workbench

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestTsshdHostTransportPersistenceAndCatalog(t *testing.T) {
	original := Host{
		Label:     "Roaming Box",
		Address:   "10.0.0.5",
		User:      "alice",
		Port:      2222,
		Protocol:  protocolSSH,
		Terminal:  terminalTsshd,
		TsshdPort: "61001-61020",
		ShareTabs: true,
		SetEnv:    "FOO=bar",
	}
	saved := original.transport()
	if saved.Terminal != "tsshd" || saved.TsshdPort != "61001-61020" || !saved.ShareTabs || saved.SetEnv != "FOO=bar" {
		t.Fatalf("unexpected saved transport: %+v", saved)
	}

	var restored Host
	if !restored.applyTransport(saved) {
		t.Fatal("applyTransport rejected valid tsshd transport")
	}
	if !restored.tsshd() || restored.TsshdPort != "61001-61020" || !restored.ShareTabs || restored.SetEnv != "FOO=bar" {
		t.Fatalf("unexpected restored host: %+v", restored)
	}
	if restored.bootTerminal() {
		t.Fatal("tsshd host must not be classified as terminal-only bootTerminal")
	}
	if !restored.fileEndpoint() {
		t.Fatal("tsshd host must remain a fileEndpoint")
	}

	bad := saved
	bad.TsshdPort = "99999"
	if (&Host{}).applyTransport(bad) {
		t.Fatal("applyTransport accepted invalid tsshd port range")
	}

	if got := hostSheetProtocolOf(restored); got != "tsshd" {
		t.Fatalf("hostSheetProtocolOf = %q, want tsshd", got)
	}
	sheetTransport, ok := hostSheetTransport("tsshd")
	if !ok || sheetTransport.Terminal != "tsshd" {
		t.Fatalf("hostSheetTransport(tsshd) = (%+v, %v)", sheetTransport, ok)
	}
}

func TestTsshdEditorValidationAndConnectionType(t *testing.T) {
	messages := i18n.For(i18n.English)
	var editor hostEditor
	editor.reset()
	editor.address.Insert("example.com")
	editor.connection = connectionTsshd
	editor.applyConnection(connectionSSH)

	if editor.protocol != protocolSSH || editor.terminal != terminalTsshd {
		t.Fatalf("unexpected protocol/terminal: %v/%v", editor.protocol, editor.terminal)
	}
	if editor.connectionType() != connectionTsshd {
		t.Fatalf("connectionType() = %v, want connectionTsshd", editor.connectionType())
	}

	// Default empty tsshd port range is valid.
	if errMsg := editor.validate(nil, 0, messages); errMsg != "" {
		t.Fatalf("unexpected validation error: %s", errMsg)
	}

	// Invalid port range fails validation.
	editor.tsshdPort.Insert("62000-61000")
	if errMsg := editor.validate(nil, 0, messages); errMsg != messages.Tools.ErrTsshdPort {
		t.Fatalf("validate() = %q, want %q", errMsg, messages.Tools.ErrTsshdPort)
	}

	// Valid port range normalizes on host().
	editor.tsshdPort = text.Editor{}
	editor.tsshdPort.Insert("61001 - 61010")
	if errMsg := editor.validate(nil, 0, messages); errMsg != "" {
		t.Fatalf("unexpected validation error: %s", errMsg)
	}
	host := editor.host(1)
	if !host.tsshd() || host.TsshdPort != "61001-61010" {
		t.Fatalf("unexpected built host: %+v", host)
	}

	// Forwarding and interactive-only are rejected for tsshd.
	editor.forwardX11 = true
	if errMsg := editor.validate(nil, 0, messages); errMsg != messages.Tools.ErrTsshdForwarding {
		t.Fatalf("validate() = %q, want %q", errMsg, messages.Tools.ErrTsshdForwarding)
	}
	editor.forwardX11 = false
	editor.interactiveOnly = true
	if errMsg := editor.validate(nil, 0, messages); errMsg != messages.Tools.ErrTsshdInteractive {
		t.Fatalf("validate() = %q, want %q", errMsg, messages.Tools.ErrTsshdInteractive)
	}

	proto, termKind, ok := connectionTsshd.quickConnectTarget()
	if !ok || proto != protocolSSH || termKind != terminalTsshd {
		t.Fatalf("quickConnectTarget = (%v, %v, %v)", proto, termKind, ok)
	}
}

func TestTsshdBootstrapErrors(t *testing.T) {
	t.Run("missing binary", func(t *testing.T) {
		state := newTestState(t, Options{
			Dial: func(config sshconn.Config) Connection {
				return &tsshdBootstrapFakeConn{
					execResult: sshconn.ExecResult{Output: []byte("sh: tsshd: not found\n"), ExitCode: 127},
				}
			},
		})
		host := Host{ID: 1, Address: "127.0.0.1", Port: 22, User: "tester", Protocol: protocolSSH, Terminal: terminalTsshd}
		session := &Session{ID: 1, host: host}
		conn := state.newTsshdConn(session, host, sshconn.Config{}, false)
		defer conn.Cancel()

		// Trigger bootstrap.
		_ = conn.Status()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			st := conn.Status()
			if st.Phase == sshconn.PhaseFailed {
				if st.Err == nil || !strings.Contains(st.Err.Error(), state.messages.Tools.TsshdServerMissing) {
					t.Fatalf("err = %v, want %q", st.Err, state.messages.Tools.TsshdServerMissing)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for PhaseFailed, last status=%+v", conn.Status())
	})

	t.Run("jump unsupported", func(t *testing.T) {
		state := newTestState(t, Options{
			Dial: func(config sshconn.Config) Connection {
				return &tsshdBootstrapFakeConn{}
			},
		})
		host := Host{ID: 2, Address: "127.0.0.1", Port: 22, User: "tester", Protocol: protocolSSH, Terminal: terminalTsshd}
		session := &Session{ID: 2, host: host}
		conn := state.newTsshdConn(session, host, sshconn.Config{}, true)
		defer conn.Cancel()

		_ = conn.Status()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			st := conn.Status()
			if st.Phase == sshconn.PhaseFailed {
				if st.Err == nil || !strings.Contains(st.Err.Error(), state.messages.Tools.TsshdJumpUnsupported) {
					t.Fatalf("err = %v, want %q", st.Err, state.messages.Tools.TsshdJumpUnsupported)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for jump failure, last status=%+v", conn.Status())
	})
}

type tsshdBootstrapFakeConn struct {
	fakeConn
	execResult sshconn.ExecResult
	execErr    error
	lastCmd    string
}

func (c *tsshdBootstrapFakeConn) Status() sshconn.Status {
	return sshconn.Status{Version: 2, Phase: sshconn.PhaseConnected, System: sshconn.SystemLinux}
}

func (c *tsshdBootstrapFakeConn) Exec(_ context.Context, cmd string, _ int) (sshconn.ExecResult, error) {
	c.lastCmd = cmd
	return c.execResult, c.execErr
}
