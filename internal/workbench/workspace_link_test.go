package workbench

import (
	"testing"

	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/gfx"
)

func setWorkspaceSessionsLive(state *State) {
	for index := range state.sessions {
		session := &state.sessions[index]
		session.phase = sshconn.PhaseConnected
		if session.term == nil {
			continue
		}
		session.term.ended = false
		session.term.live = true
		if session.term.shell == nil {
			session.term.shell = &fakeShell{done: make(chan struct{})}
		}
	}
}

func TestTabMenuOffersWorkspaceWideLinkActions(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	setWorkspaceSessionsLive(state)
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	canvas, _ := paintedTexts(state)
	for _, id := range []gfx.ID{hitTabMenuReconnectAll, hitTabMenuDisconnectAll} {
		if _, ok := hitByID(canvas, id); ok {
			t.Fatalf("single-session tab menu offered workspace-wide action %v", id)
		}
	}

	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	setWorkspaceSessionsLive(state)
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	canvas, _ = paintedTexts(state)
	for _, id := range []gfx.ID{hitTabMenuReconnectAll, hitTabMenuDisconnectAll} {
		if _, ok := hitByID(canvas, id); !ok {
			t.Fatalf("multi-session workspace tab menu lacks action %v", id)
		}
	}
}

func TestWorkspaceDisconnectAllDisconnectsOnlyThatWorkspace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	setWorkspaceSessionsLive(state)
	workspace := state.deck.ActiveWorkspace()
	inside := make([]uint32, 0, len(state.sessions))
	for _, session := range state.sessions {
		inside = append(inside, session.ID)
	}

	outsideWorkspace, panes := createEmptyWorkspace(t, state, 1)
	outside := state.bindWorkspaceSession(outsideWorkspace, panes[0], testWorkspaceHost("Outside", "outside.example.com"), "")
	outside.phase = sshconn.PhaseConnected
	outside.term = newTerminalWithScrollback(80, 24, 100)
	outside.term.ended = false
	outside.term.live = true
	outside.term.shell = &fakeShell{done: make(chan struct{})}

	state.tabMenu = tabMenu{open: true, workspace: workspace}
	state.chooseTabMenu(hitTabMenuDisconnectAll)
	if state.modal != modalSessionLink || !state.sessionLink.disconnect || len(state.sessionLink.sessions) != len(inside) {
		t.Fatalf("disconnect all dialog = modal %v link %+v", state.modal, state.sessionLink)
	}
	if state.deck.ActiveWorkspace() != workspace {
		t.Fatal("disconnect all did not activate the target workspace")
	}
	state.Click(hitSessionLinkConfirm)
	if state.modal != modalNone {
		t.Fatalf("modal stayed open after confirmation: %v", state.modal)
	}
	for _, id := range inside {
		session, ok := state.sessionByIDPointer(id)
		if !ok || !session.disconnected || !session.term.ended {
			t.Fatalf("workspace session %d was not disconnected: %+v", id, session)
		}
	}
	if outside.disconnected || outside.term.ended {
		t.Fatal("disconnect all changed a session in another workspace")
	}
}

func TestWorkspaceReconnectAllRestartsLiveSessionsAfterConfirmation(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	setWorkspaceSessionsLive(state)
	oldConns := make([]Connection, len(state.sessions))
	for index := range state.sessions {
		oldConns[index] = state.sessions[index].conn
	}
	before := len(world.conns)
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	state.chooseTabMenu(hitTabMenuReconnectAll)
	if state.modal != modalSessionLink || state.sessionLink.disconnect || len(state.sessionLink.sessions) != len(state.sessions) {
		t.Fatalf("reconnect all dialog = modal %v link %+v", state.modal, state.sessionLink)
	}
	if len(world.conns) != before {
		t.Fatal("reconnect all dialed before the user confirmed")
	}
	state.Click(hitSessionLinkConfirm)
	if len(world.conns) != before+len(state.sessions) {
		t.Fatalf("reconnect all dialed %d connections, want %d", len(world.conns)-before, len(state.sessions))
	}
	for index := range state.sessions {
		if state.sessions[index].conn == oldConns[index] || state.sessions[index].phase != sshconn.PhaseConnecting {
			t.Fatalf("session %d was not reconnected: phase=%v", state.sessions[index].ID, state.sessions[index].phase)
		}
	}
}

func TestWorkspaceReconnectAllReconnectsClosedSessionsWithoutConfirmation(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	for index := range state.sessions {
		session := &state.sessions[index]
		session.phase = sshconn.PhaseClosed
		session.term.ended = true
		session.term.live = false
		session.term.shell = nil
	}
	before := len(world.conns)
	state.tabMenu = tabMenu{open: true, workspace: state.deck.ActiveWorkspace()}
	state.chooseTabMenu(hitTabMenuReconnectAll)
	if state.modal != modalNone {
		t.Fatalf("reconnecting down sessions opened a dialog: %v", state.modal)
	}
	if len(world.conns) != before+len(state.sessions) {
		t.Fatalf("reconnect all dialed %d connections, want %d", len(world.conns)-before, len(state.sessions))
	}
	for index := range state.sessions {
		if state.sessions[index].phase != sshconn.PhaseConnecting {
			t.Fatalf("closed session %d did not reconnect: phase=%v", state.sessions[index].ID, state.sessions[index].phase)
		}
	}
}
