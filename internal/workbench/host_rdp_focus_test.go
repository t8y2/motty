package workbench

import (
	"context"
	"testing"

	"motty/internal/desktop"
	"motty/internal/sshconn"
)

func TestRDPHostDoubleClickReturnsToDesktop(t *testing.T) {
	options := freshOptions(t)
	options.Group = NewGroup()
	raised := false
	options.Raise = func() { raised = true }
	owner := newTestState(t, options)
	options.WindowID = 2
	options.Raise = nil
	other := newTestState(t, options)
	for _, state := range []*State{owner, other} {
		state.dialDesktop = func(ctx context.Context, _ desktopRequest) (desktop.Session, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		addStreamHost(state, Host{CatalogID: "desk", Label: "Desk", Protocol: protocolRDP, Address: "desk.example", User: "alice", Port: 3389})
	}

	openHost(owner)
	first := owner.activeSessionID
	owner.Click(hitHosts)
	openHost(owner)
	if first == 0 || len(owner.sessions) != 1 || owner.activeSessionID != first || owner.activeSection != sectionTerminal {
		t.Fatal("double-click while connecting should return to the pending desktop")
	}

	owner.sessions[0].phase = sshconn.PhaseConnected
	owner.Click(hitHosts)
	raised = false
	openHost(other)
	if !raised || len(other.sessions) != 0 || owner.activeSection != sectionTerminal || owner.activeSessionID != first {
		t.Fatal("double-click in another window should raise the existing desktop")
	}
	// The same address can name different machines behind two proxies.
	proxyKey := owner.sessions[0].reuseRoute.proxyKey
	owner.sessions[0].reuseRoute.proxyKey = "previous-proxy"
	if other.focusRDPHost(other.hosts[0]) {
		t.Fatal("selected a desktop reached over a different route")
	}
	owner.sessions[0].reuseRoute.proxyKey = proxyKey
	other.hosts[0].User = "bob"
	openHost(other)
	if len(other.sessions) != 1 {
		t.Fatal("changing the login should open a different desktop")
	}
	owner.newHostSession(owner.hosts[0])
	if len(owner.sessions) != 2 {
		t.Fatal("explicit new session should still open a separate tab")
	}
}
