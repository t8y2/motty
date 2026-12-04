//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"

	"motty/internal/sshconn"
)

func openTwoLiveTabSession(t *testing.T) (*State, *fakeShell, *fakeShell, *headless.Session) {
	t.Helper()
	state, world, _, firstShell := liveSession(t)
	state.newHostSession(state.hosts[1])
	secondConn := world.conns[len(world.conns)-1]
	secondConn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	secondShell := secondConn.shell(t)
	secondShell.say("ready\r\n")
	state.Wake()

	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "tab click focus", Width: 1400, Height: 900,
		Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize,
	}), nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return state, firstShell, secondShell, view
}

func TestClickingCurrentTabKeepsTerminalFocus(t *testing.T) {
	for _, tc := range []struct {
		name        string
		orientation tabOrientation
	}{
		{name: "horizontal", orientation: tabsHorizontal},
		{name: "vertical", orientation: tabsVertical},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, firstShell, secondShell, view := openTwoLiveTabSession(t)
			if tc.orientation != tabsHorizontal {
				state.setTabOrientation(tc.orientation)
				if err := view.Rest(); err != nil {
					t.Fatal(err)
				}
			}

			tabs := state.deck.Workspaces(nil)
			if len(tabs) != 2 {
				t.Fatalf("got %d workspace tabs, want 2", len(tabs))
			}

			// Click inside the active terminal and confirm it receives input.
			x, y := tabHitCenter(t, view, state.activeTerminalFocusHit())
			if err := view.Click(x, y); err != nil {
				t.Fatal(err)
			}
			if got, want := view.Snapshot().Focused, state.activeTerminalFocusHit(); got != want {
				t.Fatalf("initial terminal focus = %v, want %v", got, want)
			}
			if err := view.Type("a"); err != nil {
				t.Fatal(err)
			}
			if got := secondShell.typed(); got != "a" {
				t.Fatalf("initial terminal input = %q, want %q", got, "a")
			}

			// Clicking the currently active tab must keep focus in its terminal.
			activeWorkspace := state.deck.ActiveWorkspace()
			tx, ty := tabHitCenter(t, view, hitTabList.At(int(activeWorkspace)))
			if err := view.Click(tx, ty); err != nil {
				t.Fatal(err)
			}
			if got, want := view.Snapshot().Focused, state.activeTerminalFocusHit(); got != want {
				t.Fatalf("focus after clicking current tab = %v, want terminal %v", got, want)
			}
			if err := view.Type("b"); err != nil {
				t.Fatal(err)
			}
			if got := secondShell.typed(); got != "ab" {
				t.Fatalf("terminal input after clicking current tab = %q, want %q", got, "ab")
			}

			// Clicking the other tab activates it and focuses its terminal.
			otherWorkspace := tabs[0].ID
			if otherWorkspace == activeWorkspace {
				otherWorkspace = tabs[1].ID
			}
			ox, oy := tabHitCenter(t, view, hitTabList.At(int(otherWorkspace)))
			if err := view.Click(ox, oy); err != nil {
				t.Fatal(err)
			}
			if got, want := view.Snapshot().Focused, state.activeTerminalFocusHit(); got != want {
				t.Fatalf("focus after switching to other tab = %v, want terminal %v", got, want)
			}
			if err := view.Type("c"); err != nil {
				t.Fatal(err)
			}
			if got := firstShell.typed(); got != "c" {
				t.Fatalf("other terminal input = %q, want %q", got, "c")
			}

			// Clicking the newly active tab again must also keep focus in its terminal.
			ox, oy = tabHitCenter(t, view, hitTabList.At(int(otherWorkspace)))
			if err := view.Click(ox, oy); err != nil {
				t.Fatal(err)
			}
			if got, want := view.Snapshot().Focused, state.activeTerminalFocusHit(); got != want {
				t.Fatalf("focus after clicking newly active tab again = %v, want terminal %v", got, want)
			}
			if err := view.Type("d"); err != nil {
				t.Fatal(err)
			}
			if got := firstShell.typed(); got != "cd" {
				t.Fatalf("other terminal input after re-clicking tab = %q, want %q", got, "cd")
			}
		})
	}
}
