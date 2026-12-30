package workbench

import (
	"context"
	"testing"

	"github.com/vivaui/viva/gfx"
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
	for _, target := range []gfx.ID{hitHostList.At(int(other.hosts[0].ID)), {}} {
		raised = false
		if _, handled := other.hostsKey(gfx.KeyEvent{Key: gfx.KeyEnter, Target: target}); !handled || !raised || len(other.sessions) != 0 {
			t.Fatal("Enter on the host page should raise the existing desktop")
		}
	}

	for _, query := range []string{"Desk", "Des"} {
		other.clearSearch()
		other.search.Insert(query)
		raised = false
		other.connectTyped()
		if !raised || len(other.sessions) != 0 {
			t.Fatalf("search %q should raise the existing desktop", query)
		}
	}
	other.clearSearch()

	owner.hostsPanel.open = true
	owner.hostsPanel.stale = true
	paintedTexts(owner)
	row := owner.hostsPanelRowIndex(owner.hosts[0].ID)
	if row < 0 {
		t.Fatal("missing RDP host in session manager")
	}
	if _, handled := owner.hostsPanelKeyPress(gfx.KeyEvent{Key: gfx.KeyEnter, Target: owner.hostsPanel.tree.RowID(row)}); !handled || len(owner.sessions) != 1 {
		t.Fatal("Enter in the session manager should keep the existing desktop")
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
