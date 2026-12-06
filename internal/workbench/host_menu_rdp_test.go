package workbench

import (
	"context"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
	"motty/internal/sshconn"
)

func TestRDPHostMenuConnectAndDisconnectFollowTheConnection(t *testing.T) {
	picture := newPictureOnly()
	state, session := openedDesktopSession(t, Host{Label: "Windows", Address: "win.example.com", Protocol: protocolRDP}, picture)
	state.startupReuse = false
	hostID := session.HostID
	state.Click(hitHosts)
	rightClickHost(state, hostID)
	assertRow := func(label string, disabled bool) {
		t.Helper()
		canvas, _ := paintedTexts(state)
		hit, ok := hitByLabelRoleLast(canvas, label, gfx.RoleMenuItem)
		if !ok || hit.Disabled != disabled {
			t.Fatalf("%s found=%t, disabled=%t, want disabled=%t", label, ok, hit.Disabled, disabled)
		}
	}
	assertRow(state.messages.Connect, true)
	assertRow(state.messages.MenuDisconnect, false)
	clickPageMenuRow(t, state, state.messages.Connect)
	if len(state.sessions) != 1 {
		t.Fatal("disabled Connect created a duplicate tab")
	}
	clickPageMenuRow(t, state, state.messages.MenuDisconnect)
	if state.modal != modalSessionLink || state.sessionLink.session != session.ID {
		t.Fatalf("disconnect dialog = %+v", state.sessionLink)
	}
	state.Click(hitSessionLinkCancel)
	rightClickHost(state, hostID)
	assertRow(state.messages.Connect, true)
	clickPageMenuRow(t, state, state.messages.MenuDisconnect)
	state.Click(hitSessionLinkConfirm)
	select {
	case <-picture.Done():
	default:
		t.Fatal("desktop transport still open")
	}
	if len(state.sessions) != 1 || !state.canReconnect(session) || session.reconnectPending {
		t.Fatal("manual disconnect should leave an idle tab ready to reconnect")
	}
	rightClickHost(state, hostID)
	assertRow(state.messages.Connect, false)
	assertRow(state.messages.MenuDisconnect, true)
	clickPageMenuRow(t, state, state.messages.MenuDisconnect)
	if state.modal != modalNone {
		t.Fatal("disabled Disconnect opened a dialog")
	}
	// Reuse follows the user's existing tab preference once the host is idle.
	state.startupReuse = true
	state.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return newPictureOnly(), nil }
	clickPageMenuRow(t, state, state.messages.Connect)
	waitUntil(t, state, "the reconnected desktop", func() bool { return state.canDisconnect(session) })
	if len(state.sessions) != 1 {
		t.Fatal("reconnecting left a duplicate tab")
	}
}

func TestPendingRDPHostMenuOffersNeitherAction(t *testing.T) {
	cert := []byte("certificate")
	var requests []desktopRequest
	state, session := rdpState(t, &cert, &requests)
	if session.phase != sshconn.PhaseConnecting {
		t.Fatal("expected a connection in progress")
	}
	state.Click(hitHosts)
	rightClickHost(state, session.HostID)
	canvas, _ := paintedTexts(state)
	for _, label := range []string{state.messages.Connect, state.messages.MenuDisconnect} {
		hit, ok := hitByLabelRoleLast(canvas, label, gfx.RoleMenuItem)
		if !ok || !hit.Disabled {
			t.Errorf("%s while dialing: found=%t disabled=%t", label, ok, hit.Disabled)
		}
	}
}

func TestRDPHostMenuWaitsForScheduledReconnect(t *testing.T) {
	picture := newPictureOnly()
	state, session := openedDesktopSession(t, Host{Label: "Windows", Address: "rdp.example", Protocol: protocolRDP}, picture)
	state.startupReuse = false
	state.connectionReconnect = reconnectThree
	state.Click(hitHosts)
	if err := picture.Close(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "the scheduled reconnect", func() bool { return session.reconnectPending })
	rightClickHost(state, session.HostID)
	canvas, _ := paintedTexts(state)
	for _, label := range []string{state.messages.Connect, state.messages.MenuDisconnect} {
		hit, ok := hitByLabelRoleLast(canvas, label, gfx.RoleMenuItem)
		if !ok || !hit.Disabled {
			t.Fatalf("%s should be disabled while the tab waits to retry", label)
		}
	}
	state.cancelReconnect(session)
	canvas, _ = paintedTexts(state)
	if hit, ok := hitByLabelRoleLast(canvas, state.messages.Connect, gfx.RoleMenuItem); !ok || hit.Disabled {
		t.Fatal("Connect did not return after canceling the retry")
	}
}

func TestNonRDPHostMenuKeepsConnectAvailable(t *testing.T) {
	state, _, _, _ := liveSession(t)
	hostID := state.sessions[0].HostID
	state.Click(hitHosts)
	rightClickHost(state, hostID)
	canvas, _ := paintedTexts(state)
	if hit, ok := hitByLabelRoleLast(canvas, state.messages.Connect, gfx.RoleMenuItem); !ok || hit.Disabled {
		t.Fatal("SSH Connect is unavailable")
	}
	if canvasHasMenuRow(canvas, state.messages.MenuDisconnect) {
		t.Fatal("SSH host menu shows an RDP action")
	}
}
