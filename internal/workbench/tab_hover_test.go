package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

func tabHoverDriver(t *testing.T, state *State) *app.Driver {
	t.Helper()
	driver := desktopDriver(t, state)
	state.options.Now = driver.Now
	return driver
}

func moveToTabHit(t *testing.T, driver *app.Driver, id gfx.ID) {
	t.Helper()
	b := hitOf(t, driver, id).Bounds
	if err := driver.Move(b.X+b.Width/2, b.Y+b.Height/2); err != nil {
		t.Fatal(err)
	}
}

func advanceHover(t *testing.T, driver *app.Driver, delay time.Duration) {
	t.Helper()
	if err := driver.Advance(delay); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceTabHoverRestoresSplitFocusAfterDelay(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	openHostInSplit(t, state, 3, layoutcore.Horizontal)
	front := state.deck.ActivePane(id)
	state.activatePane(id, panes[1].ID)

	driver := tabHoverDriver(t, state)
	state.tabHoverDelayMS = 200
	moveToTabHit(t, driver, hitWorkspacePaneTabs.At(0))
	advanceHover(t, driver, 199*time.Millisecond)
	if got := state.deck.ActivePane(id); got != panes[1].ID {
		t.Fatalf("hover switched early to pane %d", got)
	}
	advanceHover(t, driver, 16*time.Millisecond)
	if got := state.deck.ActivePane(id); got != front {
		t.Fatalf("hover chose pane %d, want the split's last focused pane %d", got, front)
	}
}

func TestWorkspaceTabHover(t *testing.T) {
	for _, mode := range []string{"tabbed", "maximized"} {
		t.Run(mode, func(t *testing.T) {
			state, id := tabbedWorkspace(t, 0, 1)
			panes := state.deck.Panes(id, nil)
			state.activatePane(id, panes[0].ID)
			tab := hitWorkspacePaneTabs.At(1)
			button := hitPaneTabSwitchConnectionList.At(int(panes[1].SessionID))
			if mode == "maximized" {
				state.togglePaneMaximized(0)
				tab = hitWorkspaceFocusTab.At(int(panes[1].ID))
				button = hitFocusTabSwitchConnectionList.At(int(panes[1].SessionID))
			}
			driver := tabHoverDriver(t, state)
			check := func(step string, want layoutcore.PaneID) {
				t.Helper()
				advanceHover(t, driver, 250*time.Millisecond)
				if got := state.deck.ActivePane(id); got != want {
					t.Fatalf("%s: active pane = %d, want %d", step, got, want)
				}
			}

			moveToTabHit(t, driver, tab)
			check("disabled", panes[0].ID)
			state.tabHoverDelayMS = 200
			moveToTabHit(t, driver, button)
			moveToTabHit(t, driver, tab)
			advanceHover(t, driver, 100*time.Millisecond)
			moveToTabHit(t, driver, button)
			check("switch connection button", panes[0].ID)
			moveToTabHit(t, driver, tab)
			if err := driver.Key(gfx.KeyEscape, 0); err != nil {
				t.Fatal(err)
			}
			check("key during delay", panes[0].ID)
			moveToTabHit(t, driver, tab)
			if err := driver.Leave(); err != nil {
				t.Fatal(err)
			}
			check("pointer left", panes[0].ID)
			moveToTabHit(t, driver, tab)
			check("hover", panes[1].ID)
		})
	}
}

func TestWorkspaceTabHoverYieldsToTerminalText(t *testing.T) {
	state, first, second := paneTabsWorkspace(t)
	first.term.live, second.term.live = true, true
	firstShell, secondShell := &fakeShell{}, &fakeShell{}
	first.term.shell, second.term.shell = firstShell, secondShell
	driver := tabHoverDriver(t, state)
	state.tabHoverDelayMS = 200
	for _, input := range []func(string) error{driver.Compose, driver.Type} {
		moveToTabHit(t, driver, hitWorkspacePaneTabs.At(1))
		if err := input("a"); err != nil {
			t.Fatal(err)
		}
		advanceHover(t, driver, 250*time.Millisecond)
		if state.activeSessionID != first.ID {
			t.Fatal("hover took focus away from the terminal during text input")
		}
		if err := driver.Leave(); err != nil {
			t.Fatal(err)
		}
	}
	moveToTabHit(t, driver, hitWorkspacePaneTabs.At(1))
	advanceHover(t, driver, 250*time.Millisecond)
	if err := driver.Type("b"); err != nil {
		t.Fatal(err)
	}
	if firstShell.typed() != "a" || secondShell.typed() != "b" {
		t.Fatalf("typed into first %q, second %q", firstShell.typed(), secondShell.typed())
	}
}

// The platform can deliver these events without a preceding key.
func TestWorkspaceTabHoverYieldsToNativeInput(t *testing.T) {
	check := func(t *testing.T, state *State, driver *app.Driver, input *app.TextInput, event app.TextEvent) {
		t.Helper()
		if input == nil || input.OnEvent == nil {
			t.Fatal("missing native input")
		}
		before := state.activeSessionID
		state.tabHoverDelayMS = 200
		moveToTabHit(t, driver, hitWorkspacePaneTabs.At(1))
		if _, err := input.OnEvent(event); err != nil {
			t.Fatal(err)
		}
		advanceHover(t, driver, 250*time.Millisecond)
		if state.activeSessionID != before {
			t.Fatal("hover changed sessions during native input")
		}
	}

	compose := app.TextEvent{Kind: app.TextSetMarked, Text: "pin"}
	t.Run("find composition", func(t *testing.T) {
		state, first, _ := paneTabsWorkspace(t)
		first.term.live = true
		openFindForTest(t, state)
		driver := tabHoverDriver(t, state)
		check(t, state, driver, state.TerminalFindInput(app.TextInputContext{ID: hitTerminalFindField}), compose)
	})
	t.Run("assistant composition", func(t *testing.T) {
		state, first, _ := paneTabsWorkspace(t)
		first.term.live = true
		state.setAIPanelVisibility(true)
		driver := tabHoverDriver(t, state)
		check(t, state, driver, state.AIPanelInput(app.TextInputContext{ID: hitAIInput}), compose)
	})
	t.Run("paste without text", func(t *testing.T) {
		state, first, _ := paneTabsWorkspace(t)
		first.term.live = true
		driver := tabHoverDriver(t, state)
		input := state.TerminalInput(app.TextInputContext{ID: terminalOf(state, first), Terminal: true})
		check(t, state, driver, input, app.TextEvent{Kind: app.TextPasteNoText})
	})
}

func TestWorkspaceTabHoverYieldsToDesktopText(t *testing.T) {
	state, first, _ := paneTabsWorkspace(t)
	first.term.live = true
	first.desk = newDesktopView(newFollowingDesktop(800, 600, false), false)
	driver := tabHoverDriver(t, state)
	state.tabHoverDelayMS = 200
	moveToTabHit(t, driver, hitWorkspacePaneTabs.At(1))
	if err := driver.Type("a"); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, 250*time.Millisecond)
	if state.activeSessionID != first.ID {
		t.Fatal("hover took focus away from the desktop during text input")
	}
}

func TestWorkspaceTabHoverIgnoresFocusTabDrag(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	state.togglePaneMaximized(0)
	driver := tabHoverDriver(t, state)
	state.tabHoverDelayMS = 200
	b := hitOf(t, driver, hitWorkspaceFocusTab.At(int(panes[0].ID))).Bounds
	if err := driver.Press(b.X+b.Width/2, b.Y+b.Height/2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	moveToTabHit(t, driver, hitWorkspaceFocusTab.At(int(panes[1].ID)))
	advanceHover(t, driver, 250*time.Millisecond)
	if got := state.deck.ActivePane(id); got != panes[0].ID {
		t.Fatalf("drag switched to pane %d", got)
	}
}

func TestWorkspaceTabHoverYieldsToWindowTab(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	state.openSettings()
	state.activateWorkspace(id)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	driver := tabHoverDriver(t, state)
	state.tabHoverDelayMS = 200
	moveToTabHit(t, driver, hitWorkspacePaneTabs.At(1))
	advanceHover(t, driver, 100*time.Millisecond)
	moveToTabHit(t, driver, hitSettingsTab)
	advanceHover(t, driver, 150*time.Millisecond)
	if !state.terminalPage() || state.deck.ActivePane(id) != panes[0].ID {
		t.Fatal("crossing strips kept the old deadline")
	}
	advanceHover(t, driver, 100*time.Millisecond)
	if state.activeSection != sectionSettings || state.deck.ActivePane(id) != panes[0].ID {
		t.Fatal("only the settings tab should have activated")
	}
}

func TestWorkspaceTabHoverCancelsOnReorder(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1, 2)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	driver := tabHoverDriver(t, state)
	state.tabHoverDelayMS = 200
	moveToTabHit(t, driver, hitWorkspacePaneTabs.At(1))
	order := []layoutcore.PaneID{panes[0].ID, panes[2].ID, panes[1].ID}
	if err := state.deck.SetLayout(id, order, state.managedWorkspaceLayouts[id]); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, 250*time.Millisecond)
	if got := state.deck.ActivePane(id); got != panes[0].ID {
		t.Fatalf("stale hover activated pane %d after reorder", got)
	}
}
