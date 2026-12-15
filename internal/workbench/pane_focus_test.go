package workbench

import (
	"testing"

	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// paneDriver drives a state through the real painter and input router, so a test
// sees the focus and the clicks a window would.
func paneDriver(t *testing.T, state *State, size gfx.Size) *app.Driver {
	t.Helper()
	driver, err := app.NewDriver(state.WindowConfig(app.Config{
		Title: "panes", Width: int(size.Width), Height: int(size.Height),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnResize: state.Resize,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if context.Terminal {
				return state.TerminalInput(context)
			}
			return nil
		},
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(driver.Close)
	return driver
}

// hitOf returns the hit a driver painted with that identity.
func hitOf(t *testing.T, driver *app.Driver, id gfx.ID) gfx.Hit {
	t.Helper()
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == id {
			return hit
		}
	}
	t.Fatalf("hit %d was not painted", id)
	return gfx.Hit{}
}

// pagedIdentity is a page identity as the window sees it: a workspace of one
// pane paints its page in place, and panes side by side mount theirs.
func pagedIdentity(state *State, session *Session, local gfx.ID) gfx.ID {

	if state.paintsTerminalPane(session) {
		return local
	}
	if len(state.Panes(nil)) > 1 {
		return tree.MountID(paneMount(session), local)
	}
	return local
}

// terminalOf is the identity of the terminal a session's page paints.
func terminalOf(state *State, session *Session) gfx.ID {
	return pagedIdentity(state, session, terminalTestHit(state, session))
}

// paneBoundsOf is where a session's pane sits in the window.
func paneBoundsOf(t *testing.T, state *State, size gfx.Size, session *Session) gfx.Rect {
	t.Helper()
	pane, ok := state.paneForSession(session.ID)
	if !ok {
		t.Fatalf("session %d has no pane", session.ID)
	}
	return pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
}

// clickPaneGrid presses the middle of a pane's terminal, the way a user puts the
// keyboard in a pane.
func clickPaneGrid(t *testing.T, state *State, driver *app.Driver, session *Session) {
	t.Helper()
	hit := hitOf(t, driver, terminalOf(state, session))
	if err := driver.Click(hit.Bounds.X+20, hit.Bounds.Y+40); err != nil {
		t.Fatal(err)
	}
}

// clickPaneBar presses a pane's bar, the ground above its terminal.
func clickPaneBar(t *testing.T, state *State, driver *app.Driver, size gfx.Size, session *Session) {
	t.Helper()
	bounds := paneBoundsOf(t, state, size, session)
	if err := driver.Click(bounds.X+bounds.Width/2, bounds.Y+infoBarHeight/2); err != nil {
		t.Fatal(err)
	}
}

// clickPanePage presses a pane's page away from the controls it painted.
func clickPanePage(t *testing.T, state *State, driver *app.Driver, size gfx.Size, session *Session) {
	t.Helper()
	bounds := paneBoundsOf(t, state, size, session)
	if err := driver.Click(bounds.X+bounds.Width/2, bounds.Y+bounds.Height-40); err != nil {
		t.Fatal(err)
	}
}

// twoLivePanes opens a split tab with a live shell in each pane and returns both
// shells.
func twoLivePanes(t *testing.T) (*State, *fakeShell, *fakeShell) {
	t.Helper()
	state, world, _, firstShell := liveSession(t)
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("split right")
	}
	state.chooseHostSection()
	state.Click(hitHostList.At(2))
	openHost(state)
	secondConn := world.conns[1]
	secondConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	secondShell := secondConn.shell(t)
	secondShell.say("ready")
	state.Wake()
	return state, firstShell, secondShell
}
