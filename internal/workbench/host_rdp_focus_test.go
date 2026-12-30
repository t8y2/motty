package workbench

import (
	"context"
	"errors"
	"testing"
	"time"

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
	edited := owner.hosts[0]
	edited.ColorDepth = 16
	if owner.focusRDPHost(edited) {
		t.Fatal("a live desktop still uses its original color depth")
	}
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

func TestRDPHostDoubleClickKeepsScheduledRetryAfterHostEdit(t *testing.T) {
	options := freshOptions(t)
	options.Group = NewGroup()
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	raised := false
	options.Raise = func() { raised = true }
	owner := newTestState(t, options)
	owner.setReconnectPolicy(reconnectThree)
	original := addStreamHost(owner, Host{
		CatalogID: "desk", Label: "Desk", Address: "desk.example", User: "alice",
		Protocol: protocolRDP, Port: 3389, ColorDepth: 16,
	})

	dials := make(chan desktopRequest, 3)
	dial := func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		select {
		case dials <- request:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if request.Host.ColorDepth == original.ColorDepth {
			return nil, errors.New("temporary network failure")
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	owner.dialDesktop = dial
	openHost(owner)
	first := owner.activeSessionID
	waitUntil(t, owner, "scheduled RDP retry", func() bool { return owner.sessions[0].reconnectPending })
	originalDial := <-dials
	if originalDial.Host.ColorDepth != original.ColorDepth {
		t.Fatal("initial dial did not use the original color depth")
	}
	due := owner.sessions[0].reconnectDue
	updated := original
	updated.ColorDepth = 24
	if err := owner.saveEditedHost(updated, original, true); err != nil {
		t.Fatal(err)
	}

	owner.Click(hitHosts)
	openHost(owner)
	if len(owner.sessions) != 1 || owner.activeSessionID != first || owner.activeSection != sectionTerminal ||
		!owner.sessions[0].reconnectPending || owner.sessions[0].reconnectDue != due {
		t.Fatal("double-click after editing should focus the same pane and leave its scheduled retry in place")
	}

	owner.Click(hitHosts)
	options.WindowID, options.Raise = 2, nil
	other := newTestState(t, options)
	other.dialDesktop = dial
	host, found := other.hostByCatalogID(updated.CatalogID)
	if !found || host.ColorDepth != updated.ColorDepth {
		t.Fatal("second window did not load the updated saved host")
	}
	other.selectedHostID = host.ID
	differentUser := host
	differentUser.User = "bob"
	if other.focusRDPHost(differentUser) {
		t.Fatal("a retry for another user must not claim the host row")
	}
	differentRoute := host
	differentRoute.Proxy = &outboundProxy{kind: sshconn.ProxySOCKS5, address: "proxy.example:1080"}
	if other.focusRDPHost(differentRoute) {
		t.Fatal("a retry over another route must not claim the host row")
	}
	openHost(other)
	if !raised || len(other.sessions) != 0 || owner.activeSessionID != first || owner.activeSection != sectionTerminal {
		t.Fatal("double-click in another window should raise the existing retry")
	}

	now = due
	owner.Wake()
	if len(owner.sessions) != 1 || owner.sessions[0].ID != first ||
		owner.sessions[0].reconnectPending || owner.sessions[0].reconnectAttempt != 1 {
		t.Fatal("the scheduled retry did not dial once in the same pane")
	}
	select {
	case request := <-dials:
		if request.Host.ColorDepth != updated.ColorDepth {
			t.Fatalf("retry color depth = %d, want %d", request.Host.ColorDepth, updated.ColorDepth)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduled RDP dial did not start")
	}
}
