package workbench

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/cmdhistory"
	layoutcore "motty/internal/workspace"
)

func TestHistoryPanelListsRunsAndFiltersByHost(t *testing.T) {
	state, _ := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	hostKey := historyKey(session)

	state.recordHistoryExecution(session, "ls -la", 0, false)
	state.recordHistoryExecution(session, "git status", 0, false)
	store := state.historyStore()
	if store == nil {
		t.Fatal("history store was not opened")
	}
	if err := store.RecordExecution(cmdhistory.Execution{
		ID: "other-host-run", Host: "other-host", Command: "uptime", At: time.Now().Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	state.toggleHistoryPanel()
	if !state.history.panel.open {
		t.Fatal("toggle did not open the history panel")
	}
	if !state.historyPanelVisible() {
		t.Fatal("history panel is not docked beside the terminal page")
	}
	if len(state.history.panel.entries) != 3 {
		t.Fatalf("panel entries = %d, want 3", len(state.history.panel.entries))
	}

	canvas, texts := paintedTexts(state)
	if !contains(texts, "ls -la") || !contains(texts, "git status") {
		t.Fatalf("history rows are not painted: %v", texts)
	}
	searchHit := false
	for _, hit := range canvas.Hits() {
		if hit.ID == hitHistoryPanelSearch {
			searchHit = true
			break
		}
	}
	if !searchHit {
		t.Fatal("history panel search box hit target not found")
	}

	state.history.panel.all = false
	state.history.panel.rankKey = ""
	state.rankHistoryPanel()
	if len(state.history.panel.ranked) != 2 {
		t.Fatalf("this-host rows = %d, want 2", len(state.history.panel.ranked))
	}
	for _, index := range state.history.panel.ranked {
		if state.history.panel.entries[index].Host != hostKey {
			t.Fatalf("this-host scope kept host %q, want %q", state.history.panel.entries[index].Host, hostKey)
		}
	}

	state.history.panel.all = true
	state.history.panel.rankKey = ""
	state.rankHistoryPanel()
	if len(state.history.panel.ranked) != 3 {
		t.Fatalf("all-host rows = %d, want 3", len(state.history.panel.ranked))
	}

	state.toggleHistoryPanel()
	if state.history.panel.open {
		t.Fatal("toggle did not close the history panel")
	}
}

func TestHistoryPanelRevealReportsMissingPosition(t *testing.T) {
	state, _ := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]

	state.recordHistoryExecution(session, "echo hi", 0, false)
	execution := state.history.panel.entries
	if len(execution) != 0 {
		t.Fatalf("closed panel should not cache rows, got %d", len(execution))
	}
	state.loadHistoryPanel()
	if len(state.history.panel.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(state.history.panel.entries))
	}
	run := state.history.panel.entries[0]
	state.revealHistoryExecution(run)
	if state.status != state.messages.History.StatusNoPosition {
		t.Fatalf("status = %q, want %q", state.status, state.messages.History.StatusNoPosition)
	}

	// A run with an anchor whose session has closed reports the session, not a
	// position, and does not panic.
	state.history.anchors = map[string]historyAnchor{run.ID: {owner: state, sessionID: 9999, logical: 1}}
	state.revealHistoryExecution(run)
	if state.status != state.messages.History.StatusSessionClosed {
		t.Fatalf("status = %q, want %q", state.status, state.messages.History.StatusSessionClosed)
	}
}

func TestHistoryPanelToolSitsInTerminalSideRail(t *testing.T) {
	group, key := sidePanelHistory.tool()
	if group != toolbarTerminal || key != "history" {
		t.Fatalf("history tool = group %d key %q, want terminal side rail", group, key)
	}
	if _, ok := toolbarSpecFor(toolbarWindow, "history"); ok {
		t.Fatal("history tool is still in the window toolbar catalog")
	}
	if _, ok := toolbarSpecFor(toolbarTerminal, "history"); !ok {
		t.Fatal("history tool is missing from the terminal toolbar catalog")
	}
	state, _ := panelState(t, nil)
	var scratch [maxBarTools]barTool
	found := false
	for _, tool := range state.activeTerminalTools(&state.sessions[0], &scratch) {
		if tool.id == hitHistoryOpen {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("active terminal rail does not list the history tool")
	}
}

func TestHistoryPanelRevealHighlightsLineUntilTyping(t *testing.T) {
	state, _ := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	logical, ok := session.term.screen.CurrentLogical()
	if !ok || logical == 0 {
		t.Skip("test terminal has no logical line under the cursor")
	}
	state.recordHistoryExecution(session, "echo hi", logical, true)
	state.loadHistoryPanel()
	if len(state.history.panel.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(state.history.panel.entries))
	}
	run := state.history.panel.entries[0]
	state.revealHistoryExecution(run)
	if session.term.historyHighlightLogical != logical || session.term.historyHighlightGen != session.term.screen.BufferGeneration() {
		t.Fatalf("highlight = logical %d gen %d, want %d gen %d",
			session.term.historyHighlightLogical, session.term.historyHighlightGen, logical, session.term.screen.BufferGeneration())
	}
	state.typed(session, []byte("x"))
	if session.term.historyHighlightLogical != 0 || session.term.historyHighlightGen != 0 {
		t.Fatalf("typing left the history highlight at %d/%d", session.term.historyHighlightLogical, session.term.historyHighlightGen)
	}
}

func TestHistoryPanelExecuteRecordsRun(t *testing.T) {
	state, shell := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	state.recordHistoryExecution(session, "echo hi", 0, false)
	state.loadHistoryPanel()
	if len(state.history.panel.entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(state.history.panel.entries))
	}
	state.executeHistoryExecution(state.history.panel.entries[0])
	if got := shell.typed(); !strings.Contains(got, "echo hi\r") {
		t.Fatalf("execute sent %q to the shell, want echo hi with Enter", got)
	}
	runs, err := state.historyStore().Executions(historyKey(session))
	if err != nil || len(runs) != 2 {
		t.Fatalf("executions after running a remembered command = %d, err = %v; want 2", len(runs), err)
	}
}

func TestHistoryPanelClickRevealsAndDoubleClickRuns(t *testing.T) {
	state, shell := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	state.recordHistoryExecution(session, "echo hi", 0, false)
	state.toggleHistoryPanel()

	canvas, _ := paintedTexts(state)
	scope := state.history.panel.rowScope
	rowID := gfx.ID{}
	for _, hit := range canvas.Hits() {
		if !hit.IsLabel && scope != 0 && hit.ID.Scope() == scope {
			rowID = hit.ID
			break
		}
	}
	if rowID.IsZero() {
		t.Fatal("history row hit target not found")
	}

	// A single click on a run with no live position reports that instead of
	// switching anywhere.
	var click gfx.Canvas
	click.BeginEventPass(rowID, gfx.ClickInfo{Clicks: 1})
	state.Paint(&click, gfx.Size{Width: 1400, Height: 900})
	click.EndEventPass()
	click.RunAfterPaint()
	if state.status != state.messages.History.StatusNoPosition {
		t.Fatalf("single click status = %q, want %q", state.status, state.messages.History.StatusNoPosition)
	}

	// A double click sends the command to the active terminal and presses Enter.
	var double gfx.Canvas
	double.BeginEventPass(rowID, gfx.ClickInfo{Clicks: 2})
	state.Paint(&double, gfx.Size{Width: 1400, Height: 900})
	double.EndEventPass()
	double.RunAfterPaint()
	if got := shell.typed(); !strings.Contains(got, "echo hi\r") {
		t.Fatalf("double click sent %q to the shell, want echo hi with Enter", got)
	}
}

func TestHistoryPanelKeyboardCopiesAndRemovesSelectedCommand(t *testing.T) {
	state, shell := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	hostKey := historyKey(session)
	state.recordHistoryExecution(session, "echo hi", 0, false)
	if err := state.historyStore().RecordExecution(cmdhistory.Execution{
		ID: "other-run", Host: "other-host", Command: "uptime", At: time.Now().Add(time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	state.toggleHistoryPanel()
	canvas, _ := paintedTexts(state)
	scope := state.history.panel.rowScope
	rowID := gfx.ID{}
	for _, hit := range canvas.Hits() {
		if !hit.IsLabel && scope != 0 && hit.ID.Scope() == scope {
			rowID = hit.ID
			break
		}
	}
	if rowID.IsZero() {
		t.Fatal("history row hit target not found")
	}

	// Shift+Enter fills the terminal line without running it.
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Modifiers: gfx.ModifierShift, Target: rowID})
	if got := shell.typed(); got != "echo hi" {
		t.Fatalf("Shift+Enter typed %q, want the command without Enter", got)
	}

	// Delete removes the command on its host only.
	state.Key(gfx.KeyEvent{Key: gfx.KeyDelete, Target: rowID})
	if want := fmt.Sprintf(state.messages.History.StatusRemovedFmt, "echo hi"); state.status != want {
		t.Fatalf("status after Delete = %q, want %q", state.status, want)
	}
	runs, err := state.historyStore().Executions(hostKey)
	if err != nil || len(runs) != 0 {
		t.Fatalf("this host still has %d runs after Delete, err = %v", len(runs), err)
	}
	other, err := state.historyStore().Executions("other-host")
	if err != nil || len(other) != 1 {
		t.Fatalf("another host lost its run: %d, err = %v", len(other), err)
	}
	if len(state.history.panel.entries) != 1 || state.history.panel.entries[0].Host != "other-host" {
		t.Fatalf("panel entries after Delete = %+v, want only the other host's run", state.history.panel.entries)
	}
}

func TestHistoryPanelThisHostScopeDoesNotShowEveryHost(t *testing.T) {
	state, _ := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	session.host.NoHistory = true
	if err := state.historyStore().RecordExecution(cmdhistory.Execution{
		ID: "other-run", Host: "other-host", Command: "uptime", At: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	state.toggleHistoryPanel()
	state.history.panel.all = false
	state.history.panel.rankKey = ""
	state.rankHistoryPanel()
	if len(state.history.panel.ranked) != 0 {
		t.Fatalf("this-host scope listed %d runs for a host that records no commands", len(state.history.panel.ranked))
	}
	_, texts := paintedTexts(state)
	if !contains(texts, state.messages.History.EmptyHostOff) {
		t.Fatalf("this-host empty state = %v, want %q", texts, state.messages.History.EmptyHostOff)
	}

	state.history.panel.all = true
	state.history.panel.rankKey = ""
	state.rankHistoryPanel()
	if len(state.history.panel.ranked) != 1 {
		t.Fatalf("all-hosts scope listed %d runs, want 1", len(state.history.panel.ranked))
	}
}

func TestHistoryPanelExecuteTargetsRunSessionAndClearsOldHighlight(t *testing.T) {
	state, shell := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	logical, ok := session.term.screen.CurrentLogical()
	if !ok {
		t.Skip("test terminal has no logical line under the cursor")
	}
	state.recordHistoryExecution(session, "echo hi", logical, true)
	state.loadHistoryPanel()
	run := state.history.panel.entries[0]

	// The run belongs to session's host, while another session is in front.
	other := Session{ID: 9999, term: &terminal{historyHighlightLogical: 7, historyHighlightGen: 9}}
	state.sessions = append(state.sessions, other)
	state.activeSessionID = other.ID
	state.executeHistoryExecution(run)
	if state.activeSessionID != session.ID {
		t.Fatalf("execute left active session %d, want the run's session %d", state.activeSessionID, session.ID)
	}
	if got := shell.typed(); !strings.Contains(got, "echo hi\r") {
		t.Fatalf("execute sent %q to the run's shell, want echo hi with Enter", got)
	}
	if other.term.historyHighlightLogical != 0 || other.term.historyHighlightGen != 0 {
		t.Fatalf("another session's highlight survived the jump: %d/%d", other.term.historyHighlightLogical, other.term.historyHighlightGen)
	}
}

func TestHistoryPanelRowMenuRunsAndRemovesCommand(t *testing.T) {
	state, shell := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	state.recordHistoryExecution(session, "echo hi", 0, false)
	state.toggleHistoryPanel()

	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 900})
	var row gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if !hit.IsLabel && hit.ID.Scope() == state.history.panel.rowScope && hit.Bounds.Width > 0 {
			row = hit
			break
		}
	}
	if row.ID.IsZero() {
		t.Fatal("history row hit target not found")
	}
	rightClickRow := func() {
		if err := driver.ClickButton(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
			t.Fatal(err)
		}
	}
	menuItem := func(label string) gfx.Hit {
		for _, hit := range driver.Snapshot().Hits {
			if hit.Role == gfx.RoleMenuItem && hit.Label == label {
				return hit
			}
		}
		t.Fatalf("history row menu has no %q item", label)
		return gfx.Hit{}
	}
	clickMenu := func(label string) {
		hit := menuItem(label)
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}

	// Clicking the row focuses it; Shift+F10 opens the same menu from the keyboard.
	if err := driver.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if driver.Snapshot().Focused != row.ID {
		t.Fatalf("row click left focus on %v, want the row %v", driver.Snapshot().Focused, row.ID)
	}
	if err := driver.Key(gfx.KeyF10, gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	menuItem(state.messages.History.Copy)
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}

	rightClickRow()
	clickMenu(state.messages.History.Execute)
	if got := shell.typed(); !strings.Contains(got, "echo hi\r") {
		t.Fatalf("menu Run sent %q to the shell, want echo hi with Enter", got)
	}

	// The row still shows the original run, plus the one just executed.
	rightClickRow()
	clickMenu(state.messages.History.Remove)
	runs, err := state.historyStore().Executions(historyKey(session))
	if err != nil || len(runs) != 0 {
		t.Fatalf("menu Remove left %d runs, err = %v", len(runs), err)
	}
}

func TestHistoryPanelKeyboardEnterRunsFocusedRow(t *testing.T) {
	state, shell := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.history.on = true
	session := &state.sessions[0]
	state.recordHistoryExecution(session, "echo hi", 0, false)
	state.toggleHistoryPanel()

	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 900})
	var row gfx.Hit
	for _, hit := range driver.Snapshot().Hits {
		if !hit.IsLabel && hit.ID.Scope() == state.history.panel.rowScope && hit.Bounds.Width > 0 {
			row = hit
			break
		}
	}
	if row.ID.IsZero() {
		t.Fatal("history row hit target not found")
	}
	if err := driver.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if got := shell.typed(); !strings.Contains(got, "echo hi\r") {
		t.Fatalf("Enter on the focused history row sent %q, want echo hi with Enter", got)
	}
}

func TestHistoryPanelHeaderIsDockable(t *testing.T) {
	state, _ := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	state.toggleHistoryPanel()
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, panelDockHandles[sidePanelHistory]); !ok {
		t.Fatal("history panel header did not paint its dock handle")
	}
	panel, ok := panelOfDockHandle(panelDockHandles[sidePanelHistory])
	if !ok || panel != sidePanelHistory {
		t.Fatalf("history dock handle maps to panel %v, ok=%v", panel, ok)
	}
}

func TestHistoryPanelDropsBeforeExistingPanelsWhenNarrow(t *testing.T) {
	state, _, size := dockPanelsFixture(t, 1280, 900)
	state.history.panel.open = true
	state.Resize(size)
	id := state.deck.ActiveWorkspace()
	plan := state.workspaceDockPlan(id, size)
	if !state.aiPanelVisible() || !state.monitorShown(id) {
		t.Fatalf("history squeeze closed an existing panel: assistant=%v monitor=%v", state.aiPanelVisible(), state.monitorShown(id))
	}
	if !plan.docked(sidePanelAssistant) || !plan.docked(sidePanelMonitor) {
		t.Fatalf("existing panels not docked: assistant=%v monitor=%v", plan.docked(sidePanelAssistant), plan.docked(sidePanelMonitor))
	}
	if plan.docked(sidePanelHistory) {
		t.Fatal("history panel took a place from the assistant or monitor in a narrow window")
	}
}

func TestHistoryPanelSkipsDesktopWorkspaces(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol hostProtocol
	}{{"VNC", protocolVNC}, {"RDP", protocolRDP}, {"SPICE", protocolSPICE}} {
		t.Run(tc.name, func(t *testing.T) {
			state, _ := panelState(t, nil)
			state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
			terminal := state.activeSessionID
			workspace := state.deck.ActiveWorkspace()
			state.toggleHistoryPanel()

			state.chooseHostSection()
			state.hosts[1].Protocol = tc.protocol
			state.Click(hitHostList.At(int(state.hosts[1].ID)))
			openHost(state)
			if state.deck.ActiveWorkspace() == workspace {
				t.Fatal("desktop did not open in a new workspace")
			}
			// The connection page already determines the initial desktop size.
			canvas, _ := paintAt(state, panelWide)
			if state.historyPanelVisible() || !state.workspaceDockPlan(workspace, panelWide).docked(sidePanelHistory) {
				t.Fatal("history should reserve room only in the background terminal")
			}
			for _, id := range []gfx.ID{hitHistoryPanelSearch, hitHistoryOpen, hitHistoryPanelDivider} {
				if _, ok := hitByID(canvas, id); ok {
					t.Fatalf("desktop exposes history control %v", id)
				}
			}
			state.rebuildCommandPalette()
			for _, entry := range state.commandPalette.entries {
				if entry.target == hitHistoryOpen {
					t.Fatal("desktop palette offers command history")
				}
			}
			if state.shortcut(gfx.KeyEvent{}, state.shortcuts.chords.Chord(shortcutHistory)).Handled {
				t.Fatal("desktop consumed the history shortcut")
			}
			if !state.RevealSession(terminal) || !state.historyPanelVisible() {
				t.Fatal("returning to the terminal lost its open history panel")
			}
		})
	}
}

func TestHistoryPanelKeepsMixedSplitStable(t *testing.T) {
	state, _, desk, size := desktopNotesState(t)
	desktopID := desk.ID
	state.history.panel.open = true
	if state.historyPanelVisible() {
		t.Fatal("live desktop reserved room for history")
	}
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	canvas, _ := paintAt(state, size)
	before := panelHit(t, canvas, hitHistoryPanelSearch)
	if !state.ActivatePane(desktopID) {
		t.Fatal("could not focus desktop")
	}
	canvas, _ = paintAt(state, size)
	after := panelHit(t, canvas, hitHistoryPanelSearch)
	if before.Bounds != after.Bounds {
		t.Fatal("moving focus to the desktop changed the history panel layout")
	}
}
