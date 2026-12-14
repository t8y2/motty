package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	layoutcore "motty/internal/workspace"
)

// A terminal-only window has only terminals to show: the new-tab button starts
// a local shell, a page of host management gives way to the tab in front, and
// the keys of the panels it leaves out reach the terminal instead.
func TestTerminalOnlyWindowShowsOnlyTerminals(t *testing.T) {
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.setTerminalOnly(true)

	state.Click(hitNewTab)
	if state.modal != modalNone || len(state.sessions) != 1 || !state.sessions[0].isLocal() {
		t.Fatalf("new tab: modal %v, %d sessions; want one local terminal and no picker", state.modal, len(state.sessions))
	}
	if !state.terminalPage() {
		t.Fatalf("new tab left section %d in front, want the terminal", state.activeSection)
	}
	for _, section := range []uint8{sectionHosts, sectionKeys, sectionForwards, sectionNotes, sectionWorkspaces} {
		state.setActiveSection(section)
		if !state.terminalPage() {
			t.Fatalf("section %d was shown in the terminal-only window", section)
		}
	}
	if result := state.executeShortcut(shortcutHostsPanel); result.Handled || state.hostsPanel.open {
		t.Fatalf("hosts panel shortcut: %+v, panel open %v; want it left to the terminal", result, state.hostsPanel.open)
	}
	if state.toolbarVisible(toolbarTerminal, hitSFTPOpen) || state.toolbarVisible(toolbarWindow, hitHostsPanel) {
		t.Fatal("a tool of a left-out panel is in the terminal-only window")
	}
	for _, id := range []gfx.ID{hitAIToggle, hitTerminalOnlyToggle, hitWindowSettings} {
		if !state.toolbarVisible(toolbarWindow, id) {
			t.Fatalf("the terminal-only window lost window tool %v", id)
		}
	}

	// Turning the mode off gives the window back as it was.
	state.setTerminalOnly(false)
	state.setActiveSection(sectionKeys)
	if state.activeSection != sectionKeys || !state.toolbarVisible(toolbarTerminal, hitSFTPOpen) {
		t.Fatalf("full window: section %d, files tool %v", state.activeSection, state.toolbarVisible(toolbarTerminal, hitSFTPOpen))
	}
}

// Closing the last tab of a terminal-only window closes the window, as in a
// terminal application, instead of leaving the hosts page behind.
func TestClosingTheLastTerminalOnlyTabClosesTheWindow(t *testing.T) {
	closed := 0
	options := testOptions(t)
	options.CloseWindow = func() { closed++ }
	state := newTestState(t, options)
	closeShells(t, state)
	state.closeConfirmOff = true
	state.setTerminalOnly(true)
	state.openLocalTerminal()

	state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "w", Key: gfx.Key('w')})
	if len(state.sessions) != 0 {
		t.Fatalf("%d sessions left after closing the only tab", len(state.sessions))
	}
	if closed != 1 {
		t.Fatalf("window close requests = %d, want 1", closed)
	}
}

// With a status-area icon, closing the last tab hides the window instead of
// closing it; brought back from the icon or the Dock, it opens on a terminal
// rather than an empty window, and a window that still has its tab gets no
// second one.
func TestHiddenTerminalOnlyWindowComesBackOnATerminal(t *testing.T) {
	options := testOptions(t)
	options.CloseWindow = func() {} // hidden to the status area, as cmd/motty does
	state := newTestState(t, options)
	closeShells(t, state)
	state.closeConfirmOff = true
	state.setTerminalOnly(true)
	state.openLocalTerminal()
	state.WindowShown()
	if len(state.sessions) != 1 {
		t.Fatalf("showing a window with a tab left %d sessions, want 1", len(state.sessions))
	}

	state.Shortcut(gfx.KeyEvent{Modifiers: keymap.Primary, Text: "w", Key: gfx.Key('w')})
	if len(state.sessions) != 0 {
		t.Fatalf("%d sessions left after closing the only tab", len(state.sessions))
	}
	state.WindowShown()
	if len(state.sessions) != 1 || !state.sessions[0].isLocal() || !state.terminalPage() {
		t.Fatalf("shown again with %d sessions on section %d, want a local terminal in front", len(state.sessions), state.activeSection)
	}
}

// The mode outlives the app, and a reopened window with no tab to restore
// opens on a local terminal rather than the hosts page.
func TestTerminalOnlyWindowOpensOnATerminal(t *testing.T) {
	options := testOptions(t)
	first := newTestState(t, options)
	first.setTerminalOnly(true)
	first.save()

	again := newTestState(t, options)
	closeShells(t, again)
	again.PrepareInitialLocalSessions()
	if !again.terminalOnly {
		t.Fatal("the terminal-only interface did not outlive the app")
	}
	if len(again.sessions) != 1 || !again.sessions[0].isLocal() || !again.terminalPage() {
		t.Fatalf("reopened with %d sessions on section %d, want a local terminal in front", len(again.sessions), again.activeSection)
	}
}

// Going local-terminal only hides much of the window at once, so the switch
// asks first and changes nothing until confirmed; going back does not ask.
func TestSwitchingToTerminalOnlyAsksFirst(t *testing.T) {
	state := newTestState(t, testOptions(t))
	closeShells(t, state)

	state.Click(hitTerminalOnlyToggle)
	if state.terminalOnly || state.modal != modalForm {
		t.Fatalf("switch: terminal only %v, modal %v; want a question and no change yet", state.terminalOnly, state.modal)
	}
	state.submitForm()
	if !state.terminalOnly || state.modal != modalNone || !state.terminalPage() {
		t.Fatalf("confirmed: terminal only %v, modal %v, terminal page %v", state.terminalOnly, state.modal, state.terminalPage())
	}

	state.Click(hitTerminalOnlyToggle)
	if state.terminalOnly || state.modal != modalNone {
		t.Fatalf("switch back: terminal only %v, modal %v; want the full window at once", state.terminalOnly, state.modal)
	}
}

// In a terminal-only window, the terminal context menu still offers splits of
// the local shell, while hiding "Split to Another Host" and restoring it once
// the user returns to the full interface.
func TestTerminalOnlyContextMenuHidesSplitToOtherHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.openLocalTerminal()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no active local terminal session")
	}
	viewport := gfx.Size{Width: 1400, Height: 1000}
	hasMenuLabel := func(canvas *gfx.Canvas, label string) bool {
		for _, hit := range canvas.Hits() {
			if hit.Label == label {
				return true
			}
		}
		return false
	}
	openMenu := func() *gfx.Canvas {
		state.terminalMenu.open = false
		var canvas gfx.Canvas
		state.Paint(&canvas, viewport)
		rightClick(state, session, 400, 260)
		canvas = gfx.Canvas{}
		state.Paint(&canvas, viewport)
		return &canvas
	}

	fullCanvas := openMenu()
	if !hasMenuLabel(fullCanvas, state.messages.PaneSplitOtherHost) {
		t.Fatalf("full interface menu is missing %q", state.messages.PaneSplitOtherHost)
	}

	state.setTerminalOnly(true)
	onlyCanvas := openMenu()
	for _, id := range []gfx.ID{hitTerminalMenuSplitRight, hitTerminalMenuSplitDown} {
		if _, ok := hitByID(onlyCanvas, id); !ok {
			t.Fatalf("terminal-only menu lost split item %v", id)
		}
	}
	if hasMenuLabel(onlyCanvas, state.messages.PaneSplitOtherHost) {
		t.Fatalf("terminal-only menu still exposes %q", state.messages.PaneSplitOtherHost)
	}
	if _, ok := hitByID(onlyCanvas, hitTerminalMenuFiles); ok {
		t.Fatal("terminal-only menu still exposes the files panel item")
	}

	state.setTerminalOnly(false)
	restoredCanvas := openMenu()
	if !hasMenuLabel(restoredCanvas, state.messages.PaneSplitOtherHost) {
		t.Fatalf("restored full interface menu is missing %q", state.messages.PaneSplitOtherHost)
	}
}

// An empty split pane already open when entering terminal-only mode keeps the
// Local Terminal action and omits saved remote hosts, Add Host, and the
// unreachable All hosts button until the full interface is restored.
func TestTerminalOnlyEmptyPaneShowsOnlyLocalTerminal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if len(state.hosts) == 0 {
		t.Fatal("test fixture has no saved hosts")
	}
	closeShells(t, state)
	state.openLocalTerminal()
	state.splitToOtherHost(layoutcore.Horizontal)

	viewport := gfx.Size{Width: 1400, Height: 900}
	state.setTerminalOnly(true)
	var onlyCanvas gfx.Canvas
	state.Paint(&onlyCanvas, viewport)
	if _, ok := hitByID(&onlyCanvas, hitNewTabLocal); !ok {
		t.Fatal("terminal-only empty pane lost the Local Terminal row")
	}
	for _, forbidden := range []struct {
		name string
		id   gfx.ID
	}{
		{"saved host row", hitNewTabHostList.At(0)},
		{"saved host edit button", hitNewTabHostEdit.At(0)},
		{"Add Host button", hitNewTabHostNew},
		{"All hosts button", hitPaneChooseHost},
	} {
		if _, ok := hitByID(&onlyCanvas, forbidden.id); ok {
			t.Fatalf("terminal-only empty pane still exposes %s", forbidden.name)
		}
	}

	// Returning to the full interface restores host selection on the same pane.
	state.setTerminalOnly(false)
	var fullCanvas gfx.Canvas
	state.Paint(&fullCanvas, viewport)
	for _, restored := range []struct {
		name string
		id   gfx.ID
	}{
		{"saved host row", hitNewTabHostList.At(0)},
		{"Add Host button", hitNewTabHostNew},
		{"All hosts button", hitPaneChooseHost},
	} {
		if _, ok := hitByID(&fullCanvas, restored.id); !ok {
			t.Fatalf("restored full interface empty pane is missing %s", restored.name)
		}
	}

	// Clicking Local Terminal on the empty pane in terminal-only mode still
	// fills the pane with a local shell.
	state.setTerminalOnly(true)
	newTabClick(t, state, hitNewTabLocal)
	if len(state.sessions) != 2 || !state.sessions[1].isLocal() {
		t.Fatalf("sessions after Local Terminal click = %d, want 2 local sessions", len(state.sessions))
	}
}
