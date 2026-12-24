package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"motty/internal/sshconn"
)

func localProxyTestSetup(t *testing.T, clipboard func(string) error) (*State, *Session, localProxyTarget, *localProxyOperation) {
	t.Helper()
	options := freshOptions(t)
	if clipboard == nil {
		clipboard = func(string) error { return nil }
	}
	options.SetClipboardText = clipboard
	state := newTestState(t, options)
	conn := &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected, ConnectionGeneration: 1}}
	state.sessions = append(state.sessions, Session{
		ID: 7, HostID: 1, Address: "example.com",
		host:  Host{Protocol: protocolSSH, Address: "example.com", User: "dev", Port: 22},
		conn:  conn,
		phase: sshconn.PhaseConnected,
	})
	state.activeSessionID = 7
	session := &state.sessions[0]
	target, ok := state.localProxyTarget(session)
	if !ok {
		t.Fatal("test session is not a valid local proxy target")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	operation := &localProxyOperation{
		target: target, source: conn, ctx: ctx, cancel: cancel, localPort: 7897,
		remotePort: 43210, phase: localProxyConnected, users: map[localProxySubscription]struct{}{},
	}
	manager := state.localProxyManager()
	manager.mu.Lock()
	manager.operations[target] = operation
	manager.mu.Unlock()
	return state, session, target, operation
}

func TestLocalProxyStopCopiesRestoreForConfiguredModes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		docker bool
		want   string
	}{
		{name: "terminal only", docker: false, want: localProxyDisableCommand()},
		{name: "docker configured", docker: true, want: localProxyRestoreCommand(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clipboard := ""
			state, session, _, operation := localProxyTestSetup(t, func(text string) error { clipboard = text; return nil })
			operation.dockerConfigured = tc.docker
			state.openLocalProxy(session)
			state.clickLocalProxy(hitLocalProxyStop)

			if clipboard != tc.want {
				t.Fatalf("clipboard = %q, want %q", clipboard, tc.want)
			}
			if !tc.docker && strings.Contains(clipboard, localProxyDockerRestoreCommand()) {
				t.Fatalf("terminal-only stop copied Docker restore command: %q", clipboard)
			}
			if state.modal != modalNone {
				t.Fatalf("modal = %v after stop, want closed", state.modal)
			}
		})
	}
}

func TestLocalProxyDockerSetupStartRestoresDockerOnStop(t *testing.T) {
	clipboard := ""
	state, session, _, operation := localProxyTestSetup(t, func(text string) error { clipboard = text; return nil })
	operation.phase, operation.remotePort = localProxyConnecting, 0
	state.openLocalProxy(session)
	state.clickLocalProxy(hitLocalProxyStartDocker)
	if !state.localProxyUI.copyDocker {
		t.Fatal("Docker start did not mark the pending Docker copy")
	}
	state.localProxyManager().mu.Lock()
	operation.phase, operation.remotePort = localProxyConnected, 43210
	state.localProxyManager().mu.Unlock()
	state.finishLocalProxyStart()
	if clipboard != localProxyDockerConfigCommand(43210) {
		t.Fatalf("clipboard = %q, want Docker setup command", clipboard)
	}

	state.openLocalProxy(session)
	state.clickLocalProxy(hitLocalProxyStop)
	if clipboard != localProxyRestoreCommand(true) {
		t.Fatalf("clipboard = %q, want combined terminal and Docker restore", clipboard)
	}
	if !strings.Contains(clipboard, localProxyDockerRestoreCommand()) {
		t.Fatalf("stop after Docker setup did not copy the Docker restore command: %q", clipboard)
	}
}

func TestLocalProxyStopRestoresDockerCopiedFromDockerSettings(t *testing.T) {
	clipboard := ""
	state, session, _, _ := localProxyTestSetup(t, func(text string) error { clipboard = text; return nil })
	state.openLocalProxy(session)
	state.clickLocalProxy(hitLocalProxyDockerConfig)
	if clipboard != localProxyDockerConfigCommand(43210) {
		t.Fatalf("clipboard = %q, want Docker setup command", clipboard)
	}
	state.clickLocalProxy(hitLocalProxyStop)
	if clipboard != localProxyRestoreCommand(true) {
		t.Fatalf("clipboard = %q, want combined terminal and Docker restore", clipboard)
	}
}

func TestLocalProxyStopRetryKeepsDockerRestoreAfterStop(t *testing.T) {
	fail := true
	clipboard := ""
	state, session, _, operation := localProxyTestSetup(t, func(text string) error {
		if fail {
			return errors.New("clipboard busy")
		}
		clipboard = text
		return nil
	})
	operation.dockerConfigured = true
	state.openLocalProxy(session)
	state.clickLocalProxy(hitLocalProxyStop)
	if state.modal != modalLocalProxy {
		t.Fatalf("modal = %v after failed copy, want open", state.modal)
	}
	fail = false
	state.clickLocalProxy(hitLocalProxyDisableCopy)
	if clipboard != localProxyRestoreCommand(true) {
		t.Fatalf("clipboard = %q, want combined terminal and Docker restore", clipboard)
	}
}
