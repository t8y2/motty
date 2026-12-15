package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalContextMenuGroupsSecondaryActions(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term == nil {
		t.Fatal("the test host did not open a terminal")
	}
	size := gfx.Size{Width: 1280, Height: 900}
	driver := paneDriver(t, state, size)
	row := func(label string) (gfx.Hit, bool) {
		hits := driver.Snapshot().Hits
		for i := len(hits) - 1; i >= 0; i-- {
			if hit := hits[i]; hit.Role == gfx.RoleMenuItem && hit.Label == label && !hit.Offscreen {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	target := hitOf(t, driver, terminalOf(state, session)).Bounds
	open := func() {
		t.Helper()
		if err := driver.ClickButton(target.X+80, target.Y+70, gfx.PointerButtonSecondary); err != nil {
			t.Fatal(err)
		}
		if !state.terminalMenu.open {
			t.Fatal("right-click did not open the terminal menu")
		}
	}
	click := func(label string) {
		t.Helper()
		hit, found := row(label)
		if !found {
			t.Fatalf("no menu item %q", label)
		}
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	open()
	m := state.messages
	for _, label := range []string{m.MenuCopy, m.MenuPaste, m.MenuSelectAll, m.MenuClearScreen, m.SFTPFiles, m.Tools.XYMenu} {
		if _, found := row(label); !found {
			t.Errorf("missing common action %q in the top-level menu", label)
		}
	}
	for _, label := range []string{m.PaneSplitHorizontal, m.Tools.MenuGutterNumbers, m.Tools.MenuSaveOutput, m.AIPanel.MenuExplainOutput} {
		if _, found := row(label); found {
			t.Errorf("secondary action %q is still in the top-level menu", label)
		}
	}
	if t.Failed() {
		return
	}

	display, found := row(m.MenuTerminalDisplay)
	if !found {
		t.Fatal("no Terminal Display submenu")
	}
	if err := driver.Move(display.Bounds.X+display.Bounds.Width/2, display.Bounds.Y+display.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Advance(200 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	numbers := state.terminalGutter.numbers()
	click(m.Tools.MenuGutterNumbers)
	if state.terminalGutter.numbers() == numbers || state.terminalMenu.open {
		t.Fatal("selecting line numbers did not toggle them and close the menu")
	}

	open()
	click(m.MenuTerminalSplit)
	right, found := row(m.PaneSplitHorizontal)
	if !found {
		t.Fatal("Split Right is not in the Split submenu")
	}
	click(m.PaneSplitOtherHost)
	nested, found := row(m.PaneSplitHorizontal)
	if !found || nested.ID == right.ID {
		t.Fatal("Split to Another Host did not expose its nested direction choices")
	}
}
