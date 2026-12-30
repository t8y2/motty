package workbench

import (
	"testing"

	"motty/internal/sshconn"
)

func TestForwardMenuTogglesTheForwardsOfTheSessionsHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connectToHost(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	addForwardRule(t, state, "Dashboard", freePort(t), "dashboard.test", 8443)
	addForwardRule(t, state, "Elsewhere", freePort(t), "reports.test", 8080)
	state.forwards[1].HostLabel, state.forwards[1].HostAddress = "other", "other.test"
	state.activateTab(0)

	view := openWorkbenchHeadless(t, state)
	state.Click(hitForwardMenu)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	painted := func(want string) bool {
		for _, item := range view.Snapshot().Texts {
			if item.Value == want {
				return true
			}
		}
		return false
	}
	if painted("Elsewhere") {
		t.Fatal("the menu lists a forward of another host")
	}
	if !painted(state.forwards[0].listenAddress() + " → dashboard.test:8443") {
		t.Fatal("the row does not say where the forward leads")
	}
	choose := func() {
		t.Helper()
		row := findPaintedText(t, view, "Dashboard")
		if err := view.Click(row.X+10, row.Y+8); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	choose()
	if state.forwards[0].runner == nil || state.forwards[0].sessionID != state.sessions[0].ID {
		t.Fatal("choosing the row did not start the forward over this session")
	}
	if !state.forwardMenu.open {
		t.Fatal("the menu closed before saying how the start went")
	}
	if !state.sessionForwarding(&state.sessions[0]) {
		t.Fatal("the button does not show that a forward runs")
	}
	choose()
	if state.forwardActive(&state.forwards[0]) || state.sessionForwarding(&state.sessions[0]) {
		t.Fatal("choosing the row again did not stop the forward")
	}

	active := state.activeSessionID
	state.activeSessionID++
	state.declareForwardMenu()
	if state.forwardMenu.open {
		t.Fatal("the menu stayed open for a session that is no longer the active one")
	}
	state.activeSessionID = active

	state.openForwardMenu(&state.sessions[0])
	state.clickForwardMenu(hitForwardMenuNew)
	if state.modal != modalNewForward || state.forwardEditor.hostID != state.sessions[0].host.ID {
		t.Fatalf("modal %d for host %d", state.modal, state.forwardEditor.hostID)
	}
}

func TestForwardMenuStartsOnTheInvokingSession(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.startupReuse = false
	first := connectToHost(t, state, world)
	first.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	firstID := state.sessions[0].ID
	second := connectToHost(t, state, world)
	second.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	secondID := state.sessions[1].ID
	addForwardRule(t, state, "Dashboard", freePort(t), "dashboard.test", 8443)
	state.activateTab(1)
	if state.activeSessionID != secondID {
		t.Fatalf("active session = %d, want %d", state.activeSessionID, secondID)
	}

	view := openWorkbenchHeadless(t, state)
	state.Click(hitForwardMenu)
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	row := findPaintedText(t, view, "Dashboard")
	if err := view.Click(row.X+10, row.Y+8); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	forward := &state.forwards[0]
	if forward.runner == nil || forward.sessionID != secondID {
		t.Fatalf("forward from second session = %+v, want it running on session %d", forward, secondID)
	}

	state.closeSession(firstID)
	if forward.runner == nil {
		t.Fatal("closing the first session stopped the second session's forward")
	}
	state.closeSession(secondID)
	if state.forwardActive(forward) {
		t.Fatal("closing the owning session left its forward running")
	}
}

func TestForwardMenuIsOfferedForSSHOnly(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	connectToHost(t, state, world)
	session := &state.sessions[0]
	if !state.sessionForwardable(session) {
		t.Fatal("a saved SSH host is not offered")
	}
	unsaved := *session
	unsaved.host.ID = 0
	local := *session
	local.host.Protocol = protocolLocal
	if !state.sessionForwardable(&unsaved) || !state.terminalToolbarOffers(&unsaved, hitForwardMenu) {
		t.Fatal("a temporary SSH session has no forwarding entry")
	}
	if state.sessionForwardable(&local) || state.terminalToolbarOffers(&local, hitForwardMenu) {
		t.Fatal("port forwarding was offered on a local terminal")
	}
}

func TestForwardMenuNamesTheCauseOfAFailure(t *testing.T) {
	state := newTestState(t, testOptions(t))
	forward := forwardRecord{status: forwardStoppedError, detail: "portforward: listen on 127.0.0.1:80: bind: address already in use"}
	if got := state.forwardMenuDetail(&forward); got != "address already in use" {
		t.Fatalf("detail = %q", got)
	}
	forward.detail = "no route"
	if got := state.forwardMenuDetail(&forward); got != "no route" {
		t.Fatalf("detail = %q", got)
	}
}
