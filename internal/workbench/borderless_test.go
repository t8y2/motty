package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/term"
	layoutcore "motty/internal/workspace"
)

func TestBorderlessSettingIsDeviceLocalAndResets(t *testing.T) {
	options := testOptions(t)
	options.Group = NewGroup()
	state := newTestState(t, options)
	options.WindowID = 2
	peer := newTestState(t, options)
	if state.borderless.enabled {
		t.Fatal("enabled by default")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 8000})
	if _, ok := canvas.HitBounds(hitSettingsBorderless); !ok {
		t.Fatal("no switch in appearance settings")
	}
	state.Click(hitSettingsBorderless)
	if !state.borderless.enabled || !peer.borderless.enabled || state.windowChrome() != (app.WindowChrome{}) {
		t.Fatal("settings should change the preference, not hide their own controls")
	}
	state.borderless.pinned = true
	entries, _, _, err := splitState(state.snapshot(), newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range entries {
		if entry.ID == "borderless_mode" {
			if entry.Kind != kindDeviceSetting {
				t.Fatalf("borderless preference leaked into %q", entry.Kind)
			}
			found = true
		}
	}
	options.WindowID = 3
	restored := newTestState(t, options)
	if !found || !restored.borderless.enabled || restored.borderless.pinned || peer.borderless.pinned {
		t.Fatalf("device setting=%t restored=%+v", found, restored.borderless)
	}
	restored.restoreSettingsDefaults(settingsAppearance, settingsTabNone)
	options.Group = NewGroup()
	if restored.borderless.enabled || peer.borderless.enabled || newTestState(t, options).borderless.enabled {
		t.Fatal("appearance reset did not clear the preference")
	}
}

func TestBorderlessBarOverlaysTerminalAndRestoresDocks(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.setTabOrientation(tabsVertical)
	state.moveToolbarDockTool(hitTheme, toolbarDockBottom, gfx.ID{}, true)
	state.toggleHostsPanel()
	state.sessions[0].forwards = &sessionForwards{open: true}
	state.commands.shown = true
	state.commands.composer.open = true
	state.bg.set, state.bg.pix = true, []byte{40, 90, 160, 255}
	state.bg.width, state.bg.height, state.bg.id = 1, 1, 1<<62
	state.bg.visibility.Value = 50
	driver := tabHoverDriver(t, state)
	before := state.workspacePixelBounds(state.viewport)
	if !state.hostsPanelVisible() || before.Y != windowBarHeight || before.X == 0 || before.Height >= 900-windowBarHeight {
		t.Fatalf("expected side and bottom docks: %+v", before)
	}
	state.Click(hitBorderlessToggle)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	check := func(visible bool) {
		t.Helper()
		snap := driver.Snapshot()
		if snap.WindowChrome != (app.WindowChrome{HideControls: !visible, HideBorder: true}) {
			t.Fatalf("bar visible=%t chrome=%+v state=%+v", visible, snap.WindowChrome, state.borderless)
		}
		for _, id := range []gfx.ID{hitNewTab, hitBorderlessToggle, hitBorderlessPin, hitTabList.At(int(state.deck.ActiveWorkspace()))} {
			if _, ok := hitByIDInSnapshot(snap, id); ok != visible {
				t.Fatalf("bar visible=%t hit %v present=%t", visible, id, ok)
			}
		}
		if state.hostsPanelVisible() || state.verticalTabs.bounds.Width != 0 || state.commands.bar.Width != 0 || state.composerHeight(state.viewport) != 0 {
			t.Fatal("hidden panels still occupy space")
		}
		if bounds := state.workspacePixelBounds(state.viewport); bounds != state.windowRect() {
			t.Fatalf("terminal bounds = %+v, want %+v", bounds, state.windowRect())
		}
		grid := hitOf(t, driver, terminalHit(state, 0)).Bounds
		if grid != state.layout().area || grid.Y != 0 || grid.X != 0 || grid.Width != 1400 || state.sessionForwardPanelShown(&state.sessions[0]) {
			t.Fatalf("terminal hit = %+v", grid)
		}
		for _, image := range snap.Images {
			if image.Bitmap.ID == state.bg.id && image.Bounds.Y == 0 && image.Bounds.Width == 1400 && image.Bounds.Height == 900 {
				return
			}
		}
		t.Fatal("background does not cover the window")
	}
	check(false)
	if driver.PressAt(700, 2) != app.PressClient || driver.PressAt(1370, 18) != app.PressControl {
		t.Fatal("lost resize edge or terminal under former close button")
	}
	if err := driver.Press(500, 90, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(700, 10); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, time.Second)
	check(false)
	if err := driver.Release(700, 10, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	terminal := state.sessions[0].term
	terminal.selection.selectRange(term.Point{}, term.Point{Column: 2})
	geometry, resizes := state.terminalWindowLayout(state.activeSessionID), shell.resizeCount()
	if err := driver.Move(705, 10); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, borderlessRevealDelay-time.Millisecond)
	check(false)
	advanceHover(t, driver, time.Millisecond)
	check(true)
	plus := hitOf(t, driver, hitNewTab).Bounds
	if driver.PressAt(plus.Right()+10, 18) != app.PressMove {
		t.Fatal("no window move region beside the tabs")
	}
	clickPaintedHit(t, driver, hitBorderlessPin)
	if err := driver.Move(330, 140); err != nil {
		t.Fatal(err)
	}
	check(true)
	clickPaintedHit(t, driver, hitBorderlessPin)
	if err := driver.Move(330, 160); err != nil {
		t.Fatal(err)
	}
	check(false)
	if geometry != state.terminalWindowLayout(state.activeSessionID) || resizes != shell.resizeCount() || !terminal.selection.selected {
		t.Fatal("hover or pin changed the terminal grid, resized the shell or cleared the selection")
	}
	state.Click(hitShowBorderlessBar)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	check(true)
	clickPaintedHit(t, driver, hitBorderlessToggle)
	if state.borderless.enabled || driver.Snapshot().WindowChrome != (app.WindowChrome{}) || !state.hostsPanelVisible() || state.workspacePixelBounds(state.viewport) != before || state.tabOrientation != tabsVertical {
		t.Fatalf("layout not restored: before=%+v after=%+v", before, state.workspacePixelBounds(state.viewport))
	}
}

func TestBorderlessPaletteAndPageTransitions(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.terminalShortcutPriority = true
	driver := tabHoverDriver(t, state)
	state.setBorderless(true)
	for _, target := range []gfx.ID{hitShowBorderlessBar, hitHideBorderlessBar} {
		chord := state.shortcuts.chords.Chord(shortcutCommandPalette)
		if handled, err := driver.ShortcutChord(chord.Modifiers, rune(chord.Char)); err != nil || !handled {
			t.Fatalf("command palette shortcut: handled=%t err=%v", handled, err)
		}
		state.executeCommandPalette(commandPaletteRow(t, state, target))
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		if !state.borderlessActive() || driver.Snapshot().Focused != terminalHit(state, 0) {
			t.Fatal("command did not return to the terminal")
		}
	}
	if state.borderlessBarVisible() {
		t.Fatal("hide command did not hide bar")
	}
	state.toggleHostsPanel()
	if !state.hostsPanelVisible() {
		t.Fatal("cannot open the session manager on demand")
	}
	state.toggleHostsPanel()
	state.Click(hitHideBorderlessBar)
	state.Click(hitSettings)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.borderless.pinned || driver.Snapshot().WindowChrome != (app.WindowChrome{}) {
		t.Fatal("settings inherited transient chrome")
	}
	state.Resize(gfx.Size{Width: 1200, Height: 800})
	if grid := state.terminalWindowLayout(state.activeSessionID); grid.area.Y != 0 || grid.area.Width != 1200 {
		t.Fatalf("background grid inherited settings chrome: %+v", grid)
	}
	state.setActiveSection(sectionTerminal)
	if !state.windowChrome().HideControls {
		t.Fatal("returning to terminal lost the preference")
	}
	state.appProtection = &applicationProtection{}
	state.appProtection.locked.Store(true)
	if state.windowChrome() != (app.WindowChrome{}) {
		t.Fatal("lock screen inherited terminal chrome")
	}
	state.appProtection.locked.Store(false)
	state.elevated = true
	if state.borderlessActive() || state.canSetBorderless() {
		t.Fatal("administrator terminal inherited borderless mode")
	}
}

func TestBorderlessFindAndPanelActions(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setBorderless(true)
	driver := tabHoverDriver(t, state)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	state.Click(hitShowBorderlessBar)
	before := state.layout()
	session, _ := openFindForTest(t, state)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if hitOf(t, driver, hitTerminalFindField).Bounds.Y < windowBarHeight || state.layout() != before {
		t.Fatal("find is behind the pinned bar or changed the terminal grid")
	}
	state.closeTerminalFind(session)
	state.Click(hitToolbarDockMore)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	clickMenuRow(t, driver, state, state.messages.History.Title)
	if !state.historyPanelVisible() || state.workspacePixelBounds(state.viewport) == state.windowRect() {
		t.Fatal("hidden toolbar action did not open history")
	}
	if hitOf(t, driver, hitHistoryPanelClose).Bounds.Y < windowBarHeight {
		t.Fatal("history close button overlaps the window controls")
	}
	clickPaintedHit(t, driver, hitHistoryPanelClose)
	if state.historyPanelVisible() || state.layout() != before {
		t.Fatal("could not close history under the pinned bar")
	}
}

func TestBorderlessHoverMenuOpensHistoryAtMinimumSize(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setBorderless(true)
	driver := tabHoverDriver(t, state)
	if err := driver.Resize(MinimumWindowWidth, MinimumWindowHeight); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(MinimumWindowWidth/2, 10); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, borderlessRevealDelay)
	state.Click(hitToolbarDockMore)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Key(gfx.KeyEnd, 0); err != nil {
		t.Fatal(err)
	}
	clickMenuRow(t, driver, state, state.messages.History.Title)
	snap := driver.Snapshot()
	if !snap.WindowChrome.HideControls || snap.Focused != hitHistoryPanelSearch {
		t.Fatalf("after menu choice: chrome=%+v focus=%v", snap.WindowChrome, snap.Focused)
	}
}

func TestBorderlessPanelSurvivesSettingsWithoutResizingPTY(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.setBorderless(true)
	state.toggleHostsPanel()
	state.toggleHistoryPanel()
	state.toggleComposer()
	state.setCommandsPlacement(commandsPlacementSide)
	state.toggleCommandBarFromPicker()
	driver := tabHoverDriver(t, state)
	if !state.hostsPanelVisible() || !state.historyPanelVisible() || state.commands.bar.Width == 0 || state.composerHeight(state.viewport) == 0 {
		t.Fatal("expected docks on both sides and a draft below the terminal")
	}
	shell.say("abcde")
	state.Wake()
	terminal := state.sessions[0].term
	line := terminal.screen.LineNumber(0)
	terminal.selection.selectRange(term.Point{Line: line}, term.Point{Line: line, Column: 3})
	before, resizes := state.layout(), shell.resizeCount()
	state.Click(hitSettings)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.layout() != before {
		t.Fatal("background terminal lost its dock reservations")
	}
	state.activateWorkspace(state.deck.ActiveWorkspace())
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.layout() != before || shell.resizeCount() != resizes || !terminal.selection.selected {
		t.Fatal("settings round trip resized the PTY or lost the selection")
	}
}

func TestBorderlessSyncReturnsKeyboardFromHiddenComposer(t *testing.T) {
	options := testOptions(t)
	options.Group = NewGroup()
	origin := newTestState(t, options)
	options.WindowID = 2
	peer := newTestState(t, options)
	openHost(peer)
	setWorkspaceSessionsLive(peer)
	driver := tabHoverDriver(t, peer)
	peer.toggleComposer()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	input := hitComposeInput.At(int(peer.activeSessionID))
	if driver.Snapshot().Focused != input {
		t.Fatal("draft field did not receive focus")
	}
	if err := driver.Type("draft"); err != nil {
		t.Fatal(err)
	}
	if err := driver.DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	origin.Click(hitSettings)
	origin.Click(hitSettingsBorderless)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	if peer.EditorFor(input) != nil || driver.Snapshot().Focused != terminalHit(peer, 0) {
		t.Fatal("hidden composer did not return the keyboard to the terminal")
	}
	if err := driver.Type("text"); err != nil {
		t.Fatal(err)
	}
	terminal := peer.sessions[0].term
	if terminal.shell.(*fakeShell).typed() != "text" || terminal.draftField().Text() != "draft" {
		t.Fatal("typing missed the shell or changed the hidden draft")
	}
}

func TestBorderlessNoticesStayClickableWithoutMovingGrid(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	state.setBorderless(true)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	terminal := session.term
	terminal.commandReporting = true
	terminal.inputGuard.environment.Charset = "other"
	terminal.login.workspace, terminal.login.paused = "pwd", true
	driver := tabHoverDriver(t, state)
	before := state.layout()
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.layout() != before || hitOf(t, driver, state.activeTerminalFocusHit()).Bounds != before.area {
		t.Fatal("broadcast bar moved the terminal grid")
	}
	clickPaintedHit(t, driver, hitWorkspaceCommandCancel.At(int(session.ID)))
	clickPaintedHit(t, driver, hitInputLocaleDismiss)
	if terminal.login.workspace != "" || !terminal.inputGuard.dismissed {
		t.Fatal("broadcast bar blocked terminal notices")
	}
}

func TestBorderlessPaneSwitchingFromOverflow(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	setWorkspaceSessionsLive(state)
	state.setBorderless(true)
	state.Click(hitShowBorderlessBar)
	driver := tabHoverDriver(t, state)
	for _, maximized := range []bool{false, true} {
		if maximized {
			state.togglePaneMaximized(0)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
		}
		target := 1 - state.workspacePaneTabActive
		pane := state.panes[target].ID
		hit := hitWorkspacePaneTabs.At(target)
		if maximized {
			hit = hitWorkspaceFocusTab.At(int(pane))
		}
		if _, ok := hitByIDInSnapshot(driver.Snapshot(), hit); ok || state.workspacePixelBounds(state.viewport) != state.windowRect() {
			t.Fatal("pane strip still occupies terminal space")
		}
		state.Click(hitToolbarDockMore)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		if snapshotHasMenuRow(driver.Snapshot(), state.messages.WorkspacePaneTools) || !snapshotHasMenuRow(driver.Snapshot(), state.messages.History.Title) {
			t.Fatal("expected terminal actions directly in More, without the redundant submenu")
		}
		label := state.workspacePaneTabLabel(target)
		if maximized {
			label = state.workspaceFocusTabLabel(target, state.panes[target]).label
		}
		clickMenuRow(t, driver, state, label)
		if state.deck.ActivePane(id) != pane || !state.borderlessActive() {
			t.Fatal("could not reach a hidden pane tab")
		}
	}
}

func TestBorderlessSyncSuspendsSFTPDialogInput(t *testing.T) {
	world, options := newWorld(t)
	options.Group = NewGroup()
	origin := newTestState(t, options)
	options.WindowID = 2
	peer := newTestState(t, options)
	conn := connect(t, peer, world)
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	peer.Wake()
	shell := conn.shell(t)
	shell.say(strings.Repeat("line\r\n", 200))
	peer.Wake()
	conn.mu.Lock()
	conn.sftp = testSFTPRemote()
	conn.mu.Unlock()
	peer.Click(hitSFTPOpen)
	session := peer.contextSession()
	waitSFTP(t, peer, session, func(v *sftpView) bool { return !v.busy && len(v.rows) == 2 })
	driver := tabHoverDriver(t, peer)
	peer.Click(hitSFTPNewDirectory)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	hitOf(t, driver, hitSFTPDialogField)
	if err := driver.DeactivateWindow(); err != nil {
		t.Fatal(err)
	}
	origin.Click(hitSettings)
	origin.Click(hitSettingsBorderless)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.ActivateWindow(); err != nil {
		t.Fatal(err)
	}
	if !peer.borderlessActive() || peer.filesPanelShown() || peer.sftpFileDialogOpen() || driver.Snapshot().Focused != terminalHit(peer, 0) ||
		peer.EditorFor(hitSFTPDialogField) != nil || peer.SFTPInput(app.TextInputContext{ID: hitSFTPDialogField}) != nil {
		t.Fatal("invisible SFTP dialog retained input")
	}
	if err := driver.Scroll(gfx.ScrollEvent{X: 310, Y: 200, DeltaY: -3 * peer.cellHeight, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if session.term.screen.ViewOffset() != 3 {
		t.Fatal("wheel did not reach terminal scrollback")
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shell.typed(), "\x1b") || !session.files.dialogOpen() {
		t.Fatal("Escape dismissed the hidden dialog instead of reaching the shell")
	}
	peer.Click(hitSFTPOpen)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	hitOf(t, driver, hitSFTPDialogField)
}

func requireBorderlessHit(t *testing.T, driver *app.Driver, id gfx.ID) {
	t.Helper()
	r := hitOf(t, driver, id).Bounds
	if got, ok := driver.HitTest(r.X+r.Width/2, r.Y+r.Height/2); !ok || got != id {
		t.Fatalf("control %v at %+v blocked by %v", id, r, got)
	}
}

func TestBorderlessDrawerCloseClearsWindowButtons(t *testing.T) {
	for _, panel := range []struct {
		name        string
		open, close gfx.ID
	}{{"assistant", hitAIToggle, hitAIClose}, {"monitor", hitRemoteStats, hitMonitorClose}} {
		t.Run(panel.name, func(t *testing.T) {
			state, _, _ := twoLivePanes(t)
			state.setBorderless(true)
			state.Click(hitShowBorderlessBar)
			driver := tabHoverDriver(t, state)
			for _, width := range []int{720, 899, 900, 901} {
				if err := driver.Resize(width, 465); err != nil {
					t.Fatal(err)
				}
				before := state.layout()
				state.Click(panel.open)
				if err := driver.Paint(); err != nil {
					t.Fatal(err)
				}
				advanceHover(t, driver, time.Second)
				requireBorderlessHit(t, driver, panel.close)
				if width < 900 && state.layout() != before {
					t.Fatal("floating drawer resized the terminal")
				}
				clickPaintedHit(t, driver, panel.close)
				if state.aiPanelVisible() || state.monitorShown(state.deck.ActiveWorkspace()) {
					t.Fatalf("panel still open at width %d", width)
				}
			}
		})
	}
}

func TestBorderlessMixedWorkspaceKeepsItsOwnGrid(t *testing.T) {
	for _, orientation := range []tabOrientation{tabsHorizontal, tabsVertical} {
		t.Run(orientation.String(), func(t *testing.T) {
			state, _, _, _ := desktopNotesState(t)
			openHostInSplit(t, state, 2, layoutcore.Horizontal)
			mixed := state.deck.ActiveWorkspace()
			state.newHostSession(state.hosts[1])
			setWorkspaceSessionsLive(state)
			other := state.deck.ActiveWorkspace()
			state.activateWorkspace(mixed)
			state.setTabOrientation(orientation)
			state.setBorderless(true)
			driver := tabHoverDriver(t, state)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			terminal := state.sessions[1].term
			terminal.selection.selectRange(term.Point{}, term.Point{Column: 3})
			for _, id := range []layoutcore.WorkspaceID{other, mixed} {
				state.activateWorkspace(id)
				want := state.terminalWindowLayout(state.sessions[1].ID)
				beforeCols, beforeRows := terminal.screen.Size()
				wasSelected := terminal.selection.selected
				if err := driver.Paint(); err != nil {
					t.Fatal(err)
				}
				if c, r := terminal.screen.Size(); c != want.cols || r != want.rows {
					t.Fatalf("workspace %d: grid %dx%d, want its layout %dx%d", id, c, r, want.cols, want.rows)
				}
				if wasSelected && beforeCols == want.cols && beforeRows == want.rows && !terminal.selection.selected {
					t.Fatalf("workspace %d cleared a selection without changing its grid", id)
				}
				if state.borderlessActive() != (id == other) {
					t.Fatalf("workspace %d borderless active=%t", id, state.borderlessActive())
				}
			}
		})
	}
}

func TestBorderlessBroadcastKeepsTabAndPauseAccessible(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	ws := state.deck.ActiveWorkspace()
	state.sftpPinnedTab = true
	state.setTabBroadcast(ws, true)
	driver := tabHoverDriver(t, state)
	active := state.activeSessionID
	clickPaintedHit(t, driver, hitPaneBroadcastPauseList.At(int(active)))
	state.setBorderless(true)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{state.messages.Tools.BroadcastResume, state.messages.Tools.BroadcastPause} {
		paused := state.broadcastPausedSession(active)
		state.Click(hitToolbarDockMore)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		clickMenuRow(t, driver, state, action)
		if state.broadcastPausedSession(active) == paused || !state.tabBroadcasting(ws) {
			t.Fatalf("%s did not toggle just the active connection", action)
		}
		if state.borderlessBarVisible() {
			state.Click(hitHideBorderlessBar)
		}
	}
	for _, width := range []int{720, 759, 760, 761, 800, 900} {
		if err := driver.Resize(width, 465); err != nil {
			t.Fatal(err)
		}
		advanceHover(t, driver, time.Second)
		if state.tabStrip.area.Width < barTabMin {
			t.Fatalf("width %d leaves only %.1fpx for tabs", width, state.tabStrip.area.Width)
		}
		for _, id := range []gfx.ID{hitPinnedSFTP, hitTabList.At(int(ws)), hitTabCloseList.At(int(ws)), hitWorkspaceHeaderBroadcast} {
			requireBorderlessHit(t, driver, id)
		}
		if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitToolbarDockMore); !ok {
			t.Fatal("borderless More button is missing")
		}
	}
	state.newHostSession(state.hosts[0])
	setWorkspaceSessionsLive(state)
	state.activateWorkspace(ws)
	state.setLanguage(i18n.Russian)
	state.borderless.pinned = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if err := driver.Resize(720, 465); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, time.Second)
	for _, id := range []gfx.ID{hitTabList.At(int(ws)), hitTabCloseList.At(int(ws)), hitWorkspaceHeaderBroadcast} {
		requireBorderlessHit(t, driver, id)
	}
}

func TestBorderlessToolsStayWithTheirWorkspace(t *testing.T) {
	for _, tool := range []struct {
		name  string
		id    gfx.ID
		shown func(*State) bool
	}{
		{"notes", hitNotesPanel, (*State).notesPanelOpen},
		{"assistant", hitAIToggle, (*State).aiPanelVisible},
		{"files", hitSFTPOpen, (*State).filesPanelShown},
		{"logs", hitServerLogs, func(s *State) bool { return s.workspaceRemoteLogs(s.deck.ActiveWorkspace()) != nil }},
	} {
		t.Run(tool.name, func(t *testing.T) {
			state, _, _, _ := liveSession(t)
			a := state.deck.ActiveWorkspace()
			state.newHostSession(state.hosts[1])
			setWorkspaceSessionsLive(state)
			b := state.deck.ActiveWorkspace()
			driver := tabHoverDriver(t, state)
			state.Click(tool.id)
			if !tool.shown(state) {
				t.Fatal("could not open tool in normal mode")
			}
			state.setBorderless(true)
			state.activateWorkspace(a)
			state.Click(tool.id)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			before := state.layout()
			terminal := state.sessions[0].term
			terminal.selection.selectRange(term.Point{}, term.Point{Column: 3})
			state.activateWorkspace(b)
			if tool.shown(state) {
				t.Fatal("revealing A exposed B's old panel")
			}
			state.Click(tool.id)
			state.activateWorkspace(a)
			state.activateWorkspace(b)
			if !tool.shown(state) {
				t.Fatal("B lost its own panel")
			}
			state.Click(tool.id)
			if tool.shown(state) {
				t.Fatal("B did not close its panel")
			}
			state.activateWorkspace(a)
			if err := driver.Paint(); err != nil {
				t.Fatal(err)
			}
			if !tool.shown(state) || state.layout() != before || !terminal.selection.selected {
				t.Fatal("toggling B changed A's panel or grid")
			}
		})
	}
}

func TestBorderlessSplitForwardsAreIndependent(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	state.setBorderless(true)
	state.Click(hitShowBorderlessBar)
	driver := tabHoverDriver(t, state)
	open := func(session *Session) {
		t.Helper()
		clickPaintedHit(t, driver, terminalTestHit(state, session))
		state.Click(hitToolbarDockMore)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		clickMenuRow(t, driver, state, state.messages.ForwardTitle)
		clickMenuRow(t, driver, state, state.messages.ForwardSessionTitle)
		if !state.sessionForwardPanelShown(session) {
			t.Fatal("forward panel not visible")
		}
	}
	a, b := &state.sessions[0], &state.sessions[1]
	open(a)
	before := state.terminalWindowLayout(a.ID)
	a.term.selection.selectRange(term.Point{}, term.Point{Column: 3})
	open(b)
	if !state.sessionForwardPanelShown(a) || state.terminalWindowLayout(a.ID) != before || !a.term.selection.selected {
		t.Fatal("opening forwards on the right displaced the left panel")
	}
	state.setBorderless(false)
	state.setBorderless(true)
	if state.sessionForwardPanelShown(a) || state.sessionForwardPanelShown(b) || !a.forwards.open || !b.forwards.open {
		t.Fatal("re-entering borderless mode did not reset just the temporary reveals")
	}
}

func TestBorderlessVerticalCtrlTabReturnsFromSettings(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setTabOrientation(tabsVertical)
	state.setBorderless(true)
	state.terminalShortcutPriority = false
	state.shortcuts.chords.Set(shortcutNextTab, keymap.Chord{Modifiers: gfx.ModifierControl, Key: gfx.KeyTab})
	state.shortcuts.chords.Set(shortcutPreviousTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Key: gfx.KeyTab})
	driver := tabHoverDriver(t, state)
	state.Click(hitSettings)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if !state.settingsTabShown() || state.windowTabIndex(windowTab{kind: windowTabSettings}) != state.settingsTabPlace() {
		t.Fatal("settings tab is missing from the horizontal title bar")
	}
	for _, step := range []struct {
		mods    gfx.Modifiers
		section uint8
	}{
		{gfx.ModifierControl, sectionTerminal},
		{gfx.ModifierControl | gfx.ModifierShift, sectionSettings},
	} {
		if err := driver.Key(gfx.KeyTab, step.mods); err != nil {
			t.Fatal(err)
		}
		if state.activeSection != step.section {
			t.Fatalf("Ctrl+Tab modifiers %v reached section %d, want %d", step.mods, state.activeSection, step.section)
		}
	}
	if err := driver.Key(gfx.KeyTab, gfx.ModifierControl); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	snap := driver.Snapshot()
	if !state.settingsTabShown() || state.borderlessBarVisible() || !snap.WindowChrome.HideControls {
		t.Fatalf("hidden borderless bar state: settings=%t visible=%t chrome=%+v", state.settingsTabShown(), state.borderlessBarVisible(), snap.WindowChrome)
	}
	if _, ok := hitByIDInSnapshot(snap, hitSettingsTab); ok {
		t.Fatal("Settings tab painted while the borderless bar was hidden")
	}
	state.Click(hitShowBorderlessBar)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitSettingsTab); !ok {
		t.Fatal("revealing the borderless bar did not restore the Settings tab")
	}
	if err := driver.Key(gfx.KeyTab, gfx.ModifierControl|gfx.ModifierShift); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.activeSection != sectionSettings || state.windowChrome() != (app.WindowChrome{}) {
		t.Fatalf("Settings did not restore normal window controls: section=%d chrome=%+v", state.activeSection, state.windowChrome())
	}
}

func TestWindowBarPadsRespectTitlebarInsets(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.titlebarLeading, state.titlebarTrailing = 64, 48
	state.setBorderless(true)
	if left, right := state.windowBarLeftPad(), state.windowBarRightPad(); left != 64+barMargin || right != 48+barMargin {
		t.Fatalf("borderless bar pads = %.1f/%.1f, want %.1f/%.1f", left, right, 64+barMargin, 48+barMargin)
	}
	state.setBorderless(false)
	state.activeSection = sectionSettings
	state.settingsTab = true
	state.tabOrientation = tabsHorizontal
	if left, right := state.windowBarLeftPad(), state.windowBarRightPad(); left != 64+barMargin || right != 48+barMargin {
		t.Fatalf("Settings tab bar pads = %.1f/%.1f, want %.1f/%.1f", left, right, 64+barMargin, 48+barMargin)
	}
}

func TestBorderlessTabMenuDismissesHover(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setBorderless(true)
	driver := tabHoverDriver(t, state)
	if err := driver.Move(700, 10); err != nil {
		t.Fatal(err)
	}
	advanceHover(t, driver, borderlessRevealDelay)
	ws := state.deck.ActiveWorkspace()
	r := hitOf(t, driver, hitTabList.At(int(ws))).Bounds
	if err := driver.ClickButton(r.X+24, r.Y+r.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	clickMenuRow(t, driver, state, state.messages.MenuLockTab)
	advanceHover(t, driver, time.Second)
	if !state.deck.Locked(ws) || !driver.Snapshot().WindowChrome.HideControls {
		t.Fatal("title bar remained after choosing a tab menu action")
	}
}

func TestBorderlessTerminalOnlyBackgroundIgnoresCommands(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.setBorderless(true)
	state.setCommandsPlacement(commandsPlacementBottom)
	state.toggleCommandBarFromPicker()
	state.toggleComposer()
	state.setTerminalOnly(true)
	driver := tabHoverDriver(t, state)
	state.Click(hitSettings)
	if err := driver.Resize(1320, 800); err != nil {
		t.Fatal(err)
	}
	state.activateWorkspace(state.deck.ActiveWorkspace())
	before := state.layout()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if before.area.Height != 800 || state.layout() != before {
		t.Fatal("background grid reserved hidden command tools")
	}
}

func TestBorderlessRequiresEveryPaneToBeATerminal(t *testing.T) {
	state, _, _ := twoLivePanes(t)
	state.setBorderless(true)
	driver := tabHoverDriver(t, state)
	if !driver.Snapshot().WindowChrome.HideBorder || len(state.panes) != 2 {
		t.Fatal("split is not borderless")
	}
	for i := range state.sessions {
		if hitOf(t, driver, terminalHit(state, i)).Bounds.Y != 0 || state.terminalWindowLayout(state.sessions[i].ID).area.Y != 0 {
			t.Fatal("split still reserves a pane title")
		}
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	hitOf(t, driver, hitWorkspaceHeaderBroadcast)
	if driver.Snapshot().WindowChrome.HideControls {
		t.Fatal("broadcast warning disappeared with the toolbar")
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), false)
	other := &state.sessions[0]
	other.host.Protocol = protocolRDP
	if state.borderlessActive() {
		t.Fatal("mixed workspace lost desktop controls")
	}
	other.host.Protocol = protocolSSH
	other.restored = true
	if state.borderlessActive() {
		t.Fatal("restored pane lost controls")
	}
	other.restored = false
	id := state.deck.ActiveWorkspace()
	if _, err := state.deck.Unbind(id, state.deck.ActivePane(id)); err != nil || state.borderlessActive() {
		t.Fatalf("empty pane still borderless: %v", err)
	}
}
