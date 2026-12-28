package workbench

import (
	"context"
	"testing"

	"motty/internal/sshconn"
)

func TestLocalProxyStartCopiesTheRequestedCommand(t *testing.T) {
	for _, tc := range []struct {
		name       string
		id         uint64
		wantDocker bool
		want       func(uint16) string
	}{
		{name: "terminal setup", id: 0, want: localProxyEnableCommand},
		{name: "docker setup", id: 1, wantDocker: true, want: localProxyDockerConfigCommand},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clipboard := ""
			options := freshOptions(t)
			options.SetClipboardText = func(text string) error { clipboard = text; return nil }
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
			state.openLocalProxy(session)
			if state.modal != modalLocalProxy {
				t.Fatalf("openLocalProxy modal = %v", state.modal)
			}
			target, ok := state.localProxyTarget(session)
			if !ok {
				t.Fatal("test session is not a valid local proxy target")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			operation := &localProxyOperation{
				target: target, source: conn, ctx: ctx, cancel: cancel, localPort: 7897,
				phase: localProxyConnecting, users: map[localProxySubscription]struct{}{},
			}
			manager := state.localProxyManager()
			manager.mu.Lock()
			manager.operations[target] = operation
			manager.mu.Unlock()

			clickID := hitLocalProxyStart
			if tc.wantDocker {
				clickID = hitLocalProxyStartDocker
			}
			state.clickLocalProxy(clickID)
			if state.localProxyUI.copyTarget != target || state.localProxyUI.copyDocker != tc.wantDocker {
				t.Fatalf("pending copy = %+v docker=%v, want target docker=%v", state.localProxyUI.copyTarget, state.localProxyUI.copyDocker, tc.wantDocker)
			}
			manager.mu.Lock()
			operation.phase, operation.remotePort = localProxyConnected, 43210
			manager.mu.Unlock()
			state.finishLocalProxyStart()

			if clipboard != tc.want(43210) {
				t.Fatalf("clipboard = %q, want %q", clipboard, tc.want(43210))
			}
			if state.modal != modalNone {
				t.Fatalf("modal = %v after copy, want closed", state.modal)
			}
			if state.localProxyUI.copyDocker {
				t.Fatal("pending Docker copy was not cleared")
			}
		})
	}
}
