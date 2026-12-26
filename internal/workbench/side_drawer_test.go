package workbench

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestSideDrawerDefaultsAndDisabledPreservesIndependentPanels(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	if state.sideDrawer.enabled {
		t.Fatal("unified side drawer should default to off")
	}
	if state.panelEdge(sidePanelDrawer) != components.DockRight {
		t.Fatalf("default drawer edge = %v, want DockRight", state.panelEdge(sidePanelDrawer))
	}
	if state.sideDrawer.defaultTab != drawerTabMonitor {
		t.Fatalf("default drawer tab = %v, want drawerTabMonitor", state.sideDrawer.defaultTab)
	}
	entries := state.sideDrawerEntries()
	if len(entries) != int(drawerTabCount) {
		t.Fatalf("default entries = %d, want %d", len(entries), drawerTabCount)
	}
	wantOrder := []string{"monitor", "files", "commands", "assistant", "notes"}
	for i, want := range wantOrder {
		if entries[i].Key != want || !entries[i].Enabled {
			t.Fatalf("entry %d = %+v, want key=%q enabled=true", i, entries[i], want)
		}
	}
}

func TestSideDrawerToggleAndSwitchAcrossAllTools(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setLanguage(i18n.Chinese)
	state.snippets.list = []snippet{{Name: "Check disk", Command: "df -h", Run: true}}
	state.setSideDrawerEnabled(true)

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)

	// Opening via the monitor toolbar button opens the unified drawer on Monitor.
	state.Click(hitRemoteStats)
	if !state.sideDrawerOpen() || !state.sideDrawerHosting(drawerTabMonitor) {
		t.Fatalf("expected unified drawer open on monitor: open=%v tab=%v", state.sideDrawerOpen(), state.sideDrawerTabFor(state.deck.ActiveWorkspace()))
	}
	if !state.monitorShown(state.deck.ActiveWorkspace()) || state.filesPanelShown() || state.aiPanelVisible() || state.notesPanelOpen() {
		t.Fatal("only monitor should report visible while monitor tab is active")
	}
	canvas, _ := paintAt(state, size)
	if _, ok := hitByID(canvas, hitSideDrawerClose); !ok {
		t.Fatal("drawer header close button was not painted")
	}
	if _, ok := hitByID(canvas, hitMonitorClose); ok {
		t.Fatal("duplicate monitor close button should be hidden inside unified drawer")
	}
	for _, tab := range sideDrawerTabChoices {
		if _, ok := hitByID(canvas, hitSideDrawerTab.At(int(tab))); !ok {
			t.Fatalf("drawer tab %q was not painted in header", tab.key())
		}
	}

	// Switch to Files via the drawer header tab.
	state.Click(hitSideDrawerTab.At(int(drawerTabFiles)))
	if !state.sideDrawerHosting(drawerTabFiles) || !state.filesPanelShown() || state.monitorShown(state.deck.ActiveWorkspace()) {
		t.Fatal("switching to Files tab failed")
	}
	canvas, _ = paintAt(state, size)
	if _, ok := hitByID(canvas, hitSFTPClose); ok {
		t.Fatal("duplicate SFTP close button should be hidden inside unified drawer")
	}

	// Switch to Scripts / Commands via the drawer header tab.
	state.Click(hitSideDrawerTab.At(int(drawerTabCommands)))
	if !state.sideDrawerHosting(drawerTabCommands) {
		t.Fatal("switching to Commands tab failed")
	}
	canvas, _ = paintAt(state, size)
	if _, ok := hitByID(canvas, hitCommandsTag.At(0)); !ok {
		t.Fatal("embedded scripts tab did not paint snippet chip")
	}
	if _, ok := hitByID(canvas, hitCommandsAdd); !ok {
		t.Fatal("embedded scripts tab did not paint add button")
	}

	// Switch to AI Assistant via the drawer header tab.
	state.Click(hitSideDrawerTab.At(int(drawerTabAssistant)))
	if !state.sideDrawerHosting(drawerTabAssistant) || !state.aiPanelVisible() {
		t.Fatal("switching to AI assistant tab failed")
	}
	canvas, _ = paintAt(state, size)
	if _, ok := hitByID(canvas, hitAIClose); ok {
		t.Fatal("duplicate AI close button should be hidden inside unified drawer")
	}

	// Switch to Notes via the drawer header tab.
	state.Click(hitSideDrawerTab.At(int(drawerTabNotes)))
	if !state.sideDrawerHosting(drawerTabNotes) || !state.notesPanelOpen() {
		t.Fatal("switching to Notes tab failed")
	}
	canvas, _ = paintAt(state, size)
	if _, ok := hitByID(canvas, hitNoteSideClose); ok {
		t.Fatal("duplicate notes close button should be hidden inside unified drawer")
	}

	// Clicking the active tool's toolbar button again closes the unified drawer.
	state.Click(hitNotesPanel)
	if state.sideDrawerOpen() {
		t.Fatal("clicking the active tool toggle should close the unified drawer")
	}
}

func TestSideDrawerCommandsEmbeddedRunsSnippet(t *testing.T) {
	state, shell := panelState(t, nil)
	state.snippets.list = []snippet{{Name: "List", Command: "ls -la", Run: true}}
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabCommands)

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	canvas, _ := paintAt(state, size)
	chip, ok := hitByID(canvas, hitCommandsTag.At(0))
	if !ok {
		t.Fatal("command chip was not painted inside unified drawer")
	}
	state.Click(chip.ID)
	if !strings.Contains(shell.typed(), "ls -la") {
		t.Fatalf("clicking embedded command chip wrote %q, want ls -la", shell.typed())
	}
}

func TestSideDrawerDockEdgesResizeAndPersistence(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabMonitor)

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	canvas, _ := paintAt(state, size)

	// Right-clicking the drawer header opens the dock edge menu and moves it to bottom.
	handle, ok := hitByID(canvas, panelDockHandles[sidePanelDrawer])
	if !ok {
		t.Fatal("unified drawer header dock handle was not painted")
	}
	res := state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: handle.ID, X: handle.Bounds.X + 120, Y: handle.Bounds.Y + 10, Viewport: size,
	})
	if !res.Handled || !state.panelDockMenu.open || state.panelDockMenu.panel != sidePanelDrawer {
		t.Fatalf("secondary press on drawer header did not open dock menu: %+v %+v", res, state.panelDockMenu)
	}
	state.choosePanelDockMenu(hitPanelDockBottom)
	if state.panelEdge(sidePanelDrawer) != components.DockBottom {
		t.Fatal("choosing bottom did not move unified drawer to DockBottom")
	}
	paintAt(state, size)
	if state.sideDrawer.rect.Bottom() < size.Height-1 || state.sideDrawer.rect.Width < size.Width/2 {
		t.Fatalf("bottom-docked drawer rect = %+v, want along bottom", state.sideDrawer.rect)
	}

	// Move to Left and resize width via setPanelExtent; verify persistence across restart.
	state.setPanelEdge(sidePanelDrawer, components.DockLeft)
	paintAt(state, size)
	if !state.setPanelExtent(sidePanelDrawer, 440, size) {
		t.Fatal("setPanelExtent did not update unified drawer width")
	}
	state.save()

	restarted := newTestState(t, state.options)
	if !restarted.sideDrawer.enabled {
		t.Fatal("side_drawer_enabled was not persisted")
	}
	if restarted.panelEdge(sidePanelDrawer) != components.DockLeft {
		t.Fatalf("restored drawer edge = %v, want DockLeft", restarted.panelEdge(sidePanelDrawer))
	}
	if restarted.sideDrawer.width != 440 {
		t.Fatalf("restored drawer width = %v, want 440", restarted.sideDrawer.width)
	}
}

func TestSideDrawerTabOverflowKeepsActiveVisible(t *testing.T) {
	all := []sideDrawerTab{drawerTabMonitor, drawerTabFiles, drawerTabCommands, drawerTabAssistant, drawerTabNotes}
	shown, overflow := fitSideDrawerTabs(all, drawerTabNotes, 220)
	if len(overflow) == 0 {
		t.Fatal("expected overflow at narrow drawer width")
	}
	if !slices.Contains(shown, drawerTabNotes) {
		t.Fatalf("active tab %v must stay visible: shown=%v overflow=%v", drawerTabNotes, shown, overflow)
	}
	if len(shown)+len(overflow) != len(all) {
		t.Fatalf("tab partition lost items: shown=%v overflow=%v", shown, overflow)
	}
}

func TestSideDrawerAutoOpenRemoteAndLocal(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.setSideDrawerEnabled(true)
	state.sideDrawer.autoOpenRemote = true
	state.sideDrawer.autoOpenLocal = false
	state.sideDrawer.defaultTab = drawerTabCommands

	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()

	ws := state.deck.ActiveWorkspace()
	if !state.sideDrawerOpenFor(ws) || state.sideDrawerTabFor(ws) != drawerTabCommands {
		t.Fatalf("remote session did not auto-open drawer on scripts: open=%v tab=%v",
			state.sideDrawerOpenFor(ws), state.sideDrawerTabFor(ws))
	}
}

func TestSideDrawerAutoOpenHonorsMonitorDefaultWhileConnecting(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	t.Cleanup(state.Close)

	state.setSideDrawerEnabled(true)
	state.sideDrawer.autoOpenRemote = true
	state.sideDrawer.defaultTab = drawerTabMonitor

	// Open a remote session before the SSH handshake finishes (not yet PhaseConnected).
	fake := connect(t, state, world)
	ws := state.deck.ActiveWorkspace()
	if !state.sideDrawerOpenFor(ws) || state.sideDrawerTabFor(ws) != drawerTabMonitor {
		t.Fatalf("connecting remote session fell back away from monitor: open=%v tab=%v",
			state.sideDrawerOpenFor(ws), state.sideDrawerTabFor(ws))
	}

	// Once connected, the monitor tab stays selected without switching to Files.
	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	if !state.sideDrawerOpenFor(ws) || state.sideDrawerTabFor(ws) != drawerTabMonitor {
		t.Fatalf("connected remote session switched away from monitor: open=%v tab=%v",
			state.sideDrawerOpenFor(ws), state.sideDrawerTabFor(ws))
	}
}

func TestSideDrawerSettingsCustomizationSearchAndReset(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.Chinese)

	// Settings Search finds the Side drawer group and rows.
	searchSettings(t, state, "抽屉")
	if !state.settingsSearching() || state.settings.count == 0 {
		t.Fatal("searching for 抽屉 found no Side drawer settings")
	}
	foundEnable := false
	for i := range state.settings.count {
		if state.settings.results[i].label == state.messages.SideDrawer.Enable && state.settings.results[i].category == settingsTerminal {
			foundEnable = true
			break
		}
	}
	if !foundEnable {
		t.Fatal("searching for 抽屉 did not return the Unified side drawer row under Terminal settings")
	}

	// Toggle unified side drawer and auto-open switches from Terminal settings.
	state.clearSettingsSearch()
	state.selectSettingsCategory(settingsTerminal)
	size := gfx.Size{Width: 1200, Height: 900}
	paintAt(state, size)
	state.Click(hitSettingsSideDrawerEnabled)
	state.Click(hitSettingsSideDrawerAutoOpen)
	state.Click(hitSettingsSideDrawerLocalAutoOpen)
	if !state.sideDrawer.enabled || !state.sideDrawer.autoOpenRemote || !state.sideDrawer.autoOpenLocal {
		t.Fatal("side drawer settings switches did not toggle state")
	}

	// Open tab customization modal, reorder, disable tabs, guard last enabled tab, and reset.
	state.Click(hitSideDrawerSettingsOpen)
	if state.modal != modalSideDrawerSettings {
		t.Fatalf("modal = %v, want modalSideDrawerSettings", state.modal)
	}
	canvas, _ := paintAt(state, size)
	rows := dialogRowHits(canvas.Hits())
	if len(rows) != int(drawerTabCount) {
		t.Fatalf("customization dialog painted %d rows, want %d", len(rows), drawerTabCount)
	}
	state.moveSideDrawerEntry(0, 3)
	if state.sideDrawerEntries()[0].Key != "files" {
		t.Fatalf("first tab after reorder = %q, want files", state.sideDrawerEntries()[0].Key)
	}

	// Disable four tabs; attempting to disable the fifth must be ignored.
	for _, tab := range []sideDrawerTab{drawerTabFiles, drawerTabCommands, drawerTabAssistant, drawerTabNotes} {
		state.Click(hitSideDrawerToggles.At(int(tab)))
	}
	enabled, _ := state.sideDrawerTabCounts()
	if enabled != 1 {
		t.Fatalf("enabled count = %d, want 1", enabled)
	}
	state.Click(hitSideDrawerToggles.At(int(drawerTabMonitor)))
	if enabled, _ = state.sideDrawerTabCounts(); enabled != 1 {
		t.Fatal("last enabled drawer tab must not be disabled")
	}

	// Persist and reload from disk.
	state.Click(hitSideDrawerSettingsClose)
	reloaded := newTestState(t, state.options)
	if !reloaded.sideDrawer.enabled || !reloaded.sideDrawer.autoOpenRemote || !reloaded.sideDrawer.autoOpenLocal {
		t.Fatal("reloaded state lost side drawer toggles")
	}
	if got, _ := reloaded.sideDrawerTabCounts(); got != 1 {
		t.Fatalf("reloaded enabled tab count = %d, want 1", got)
	}

	// Restore Terminal defaults resets all side drawer preferences and dock edge.
	state.setPanelEdge(sidePanelDrawer, components.DockLeft)
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if state.sideDrawer.enabled || state.sideDrawer.autoOpenRemote || state.sideDrawer.autoOpenLocal {
		t.Fatal("restoreSettingsDefaults(settingsTerminal) did not reset side drawer booleans")
	}
	if state.panelEdge(sidePanelDrawer) != components.DockRight {
		t.Fatalf("restoreSettingsDefaults(settingsTerminal) left drawer edge at %v, want DockRight", state.panelEdge(sidePanelDrawer))
	}
	if got, total := state.sideDrawerTabCounts(); got != total {
		t.Fatalf("restoreSettingsDefaults(settingsTerminal) left %d/%d tabs enabled", got, total)
	}
}

func TestSideDrawerNarrowOverlayAndHeaderMenus(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setLanguage(i18n.Chinese)
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabMonitor)

	// Narrow window (< contextDrawerAt) switches cleanly to overlay drawer mode.
	narrow := gfx.Size{Width: 760, Height: 640}
	state.Resize(narrow)
	canvas, _ := paintAt(state, narrow)
	if state.sideDrawer.docked {
		t.Fatal("narrow window should render unified drawer as overlay, not docked")
	}
	if state.sideDrawer.rect.Width <= 0 || state.sideDrawer.rect.Height <= 0 {
		t.Fatalf("overlay drawer had empty bounds: %+v", state.sideDrawer.rect)
	}
	if _, ok := hitByID(canvas, hitSideDrawerDock); !ok {
		t.Fatal("header dock-position button missing in overlay drawer")
	}
	// Clicking the header dock button toggles the dock menu open.
	state.Click(hitSideDrawerDock)
	if !state.sideDrawer.dockMenuOpen {
		t.Fatal("clicking hitSideDrawerDock did not open dock-position menu")
	}
	paintAt(state, narrow)

	// Clicking close dismisses the overlay drawer.
	state.Click(hitSideDrawerClose)
	if state.sideDrawerOpen() {
		t.Fatal("clicking hitSideDrawerClose did not close overlay drawer")
	}
}

func TestSideDrawerSettingsDialogMatchesToolbarDialog(t *testing.T) {
	size := gfx.Size{Width: 1200, Height: 900}
	paint := func(state *State) []gfx.Hit {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		return canvas.Hits()
	}

	drawer := newTestState(t, testOptions(t))
	drawer.setLanguage(i18n.Chinese)
	drawer.Click(hitSettings)
	drawer.selectSettingsCategory(settingsTerminal)
	drawer.Click(hitSideDrawerSettingsOpen)
	drawerHits := paint(drawer)
	drawerRows := dialogRowHits(drawerHits)
	if len(drawerRows) != int(drawerTabCount) {
		t.Fatalf("side drawer dialog painted %d rows, want %d", len(drawerRows), drawerTabCount)
	}

	for i, row := range drawerRows {
		if row.Bounds.Width <= 0 || row.Bounds.X != drawerRows[0].Bounds.X || row.Bounds.Width != drawerRows[0].Bounds.Width {
			t.Fatalf("side drawer row %d bounds %v do not align with first row %v", i, row.Bounds, drawerRows[0].Bounds)
		}
		if row.Bounds.Height != toolbarEntryHeight {
			t.Fatalf("side drawer row %d height = %g, want %g", i, row.Bounds.Height, toolbarEntryHeight)
		}
		if i > 0 && row.Bounds.Y < drawerRows[i-1].Bounds.Y+drawerRows[i-1].Bounds.Height {
			t.Fatalf("side drawer row %d overlaps previous row: %v vs %v", i, row.Bounds, drawerRows[i-1].Bounds)
		}
	}
	handle, ok := hitByIDSnapshot(drawerHits, hitSideDrawerHandles.At(0))
	if !ok || handle.Bounds.Width != 28 {
		t.Fatalf("side drawer row has no 28px drag handle: %v %v", handle.Bounds, ok)
	}
}

func TestSideDrawerAssistantLongConversationStaysBoundedAndStable(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabAssistant)

	// Populate a tall conversation (user + tool cards + long markdown answer)
	// that exceeds the drawer height, reproducing the AI nav-lane oscillation.
	state.ai.items = []aiItem{
		{kind: aiUser, text: "Check what kind of VPS this host is"},
		{kind: aiReasoning, text: "Inspecting OS release, hardware vendor, and virtualization info."},
		{
			kind:   aiTool,
			status: aiToolDone,
			call: llm.ToolCall{
				Name:      tools.NameTerminalExec,
				Arguments: `{"command":"uname -a; echo ---; cat /etc/os-release 2>/dev/null | head -n 8; echo ---; hostname; echo ---; nproc; free -h 2>/dev/null | head -n 3; echo ---; df -h / 2>/dev/null"}`,
			},
			result: "Linux debian 7.3.4+deb13-amd64 #1 SMP PREEMPT_DYNAMIC x86_64 GNU/Linux",
		},
		{kind: aiReasoning, text: "Checking systemd-detect-virt and DMI vendor files."},
		{
			kind:   aiTool,
			status: aiToolDone,
			call: llm.ToolCall{
				Name:      tools.NameTerminalExec,
				Arguments: `{"command":"systemd-detect-virt 2>/dev/null; echo ---; lscpu 2>/dev/null | grep -Ei 'model name|hypervisor|vendor|bogomips|flags' | head -n 5; echo ---; cat /sys/class/dmi/id/sys_vendor /sys/class/dmi/id/product_name /sys/class/dmi/id/bios_vendor 2>/dev/null"}`,
			},
			result: "none",
		},
		{
			kind:   aiTool,
			status: aiToolDone,
			call: llm.ToolCall{
				Name:      tools.NameTerminalExec,
				Arguments: `{"command":"cat /sys/class/dmi/id/board_vendor /sys/class/dmi/id/board_name 2>/dev/null; echo ---; uptime; echo ---; ip -br addr 2>/dev/null"}`,
			},
			result: "viewsonic",
		},
		{
			kind: aiAssistant,
			text: strings.Repeat("This is a bare-metal physical machine rather than a virtual private server.\n\n", 18),
		},
	}

	for _, size := range []gfx.Size{{Width: 1400, Height: 760}, {Width: 760, Height: 640}} {
		state.Resize(size)

		// Allow two initial frames for the navigation lane to settle.
		paintAt(state, size)
		paintAt(state, size)

		bodyRect := state.sideDrawer.bodyRect
		panel := &state.ai.panel
		if panel.composer.Height <= 0 || panel.composer.Bottom() > bodyRect.Bottom()+1 {
			t.Fatalf("size %+v: composer escaped drawer body: composer=%+v body=%+v", size, panel.composer, bodyRect)
		}
		if panel.list.Height <= 0 || panel.list.Bottom() > panel.composer.Y+1 {
			t.Fatalf("size %+v: message list overlapped or escaped composer: list=%+v composer=%+v body=%+v", size, panel.list, panel.composer, bodyRect)
		}
		if panel.maxScroll <= 0 {
			t.Fatalf("size %+v: expected scrollable overflow for long conversation, maxScroll=%v list=%+v", size, panel.maxScroll, panel.list)
		}

		settledLane := panel.navLane
		settledRowWidth := panel.rowWidth
		for frame := range 6 {
			paintAt(state, size)
			if panel.navLane != settledLane || panel.rowWidth != settledRowWidth {
				t.Fatalf("size %+v frame %d oscillated: lane=%v (want %v) rowWidth=%v (want %v) list=%+v",
					size, frame, panel.navLane, settledLane, panel.rowWidth, settledRowWidth, panel.list)
			}
		}
	}
}

func TestSideDrawerScriptsOverflowScrollsWithDefaultBottomBar(t *testing.T) {
	state, _ := panelState(t, nil)
	for i := range 32 {
		state.snippets.list = append(state.snippets.list, snippet{
			Name:    fmt.Sprintf("Script %02d", i+1),
			Command: fmt.Sprintf("echo %d", i+1),
			Run:     true,
		})
	}
	// Keep the default bottom command bar placement so paintCommandsDrawer
	// runs paintCommandsBar after the page's embedded drawer paint.
	state.commands.placement = commandsPlacementBottom
	state.commands.shown = false
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabCommands)

	size := gfx.Size{Width: 1400, Height: 520}
	state.Resize(size)
	paintAt(state, size)

	if state.commands.embeddedMaxOffset <= 0 || state.commands.embeddedBar.Height <= 0 {
		t.Fatalf("embedded scripts scroll bounds were lost after paint: bar=%+v maxOffset=%v",
			state.commands.embeddedBar, state.commands.embeddedMaxOffset)
	}
	bar := state.commands.embeddedBar
	res := state.Scroll(gfx.ScrollEvent{X: bar.X + 20, Y: bar.Y + 60, DeltaY: 2, Viewport: size})
	if !res.Handled || !res.Repaint || state.commands.embeddedOffset <= 0 {
		t.Fatalf("wheel over overflowing Scripts drawer did not scroll: res=%+v offset=%v max=%v",
			res, state.commands.embeddedOffset, state.commands.embeddedMaxOffset)
	}

	// Even when the bottom command bar is simultaneously visible, scrolling the
	// embedded drawer keeps its own bounds and offset independent of the strip.
	state.commands.shown = true
	state.commands.offset = 0
	paintAt(state, size)
	before := state.commands.embeddedOffset
	res = state.Scroll(gfx.ScrollEvent{X: bar.X + 20, Y: bar.Y + 60, DeltaY: 2, Viewport: size})
	if !res.Handled || state.commands.embeddedOffset <= before || state.commands.offset != 0 {
		t.Fatalf("simultaneous bottom bar interfered with embedded scripts scroll: res=%+v embedded=%v (before %v) bottom=%v",
			res, state.commands.embeddedOffset, before, state.commands.offset)
	}
}

func TestSideDrawerDisableModeDeactivatesMonitorAndTools(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	fake.streamCommand = streamReadings(statsReadings...)
	ws := state.deck.ActiveWorkspace()
	session := state.workspaceContextSession(ws)
	if session == nil {
		t.Fatal("expected connected session in active workspace")
	}

	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabMonitor)
	if !state.monitorShown(ws) || session.stats == nil || session.stats.worker == nil {
		t.Fatalf("expected active monitor sampling in unified drawer: shown=%v stats=%+v", state.monitorShown(ws), session.stats)
	}

	// Disable unified mode from Settings (just as a user does in the UI): the
	// drawer disappears and monitor sampling must stop immediately.
	state.setActiveSection(sectionSettings)
	state.setSideDrawerEnabled(false)
	if state.sideDrawerOpenFor(ws) || state.monitorShown(ws) {
		t.Fatalf("unified drawer or monitor stayed active after disabling: drawer=%v monitor=%v",
			state.sideDrawerOpenFor(ws), state.monitorShown(ws))
	}
	if session.stats != nil {
		t.Fatal("monitor sampling continued after disabling unified mode")
	}

	// Restore defaults on Terminal settings must also deactivate monitor
	// sampling when it turns unified mode back off.
	state.setActiveSection(sectionTerminal)
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabMonitor)
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("expected monitor sampling restarted in unified mode")
	}
	state.setActiveSection(sectionSettings)
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalBehavior)
	if state.sideDrawer.enabled || state.monitorShown(ws) || session.stats != nil {
		t.Fatalf("restoreSettingsDefaults left unified mode or monitor active: enabled=%v shown=%v stats=%v",
			state.sideDrawer.enabled, state.monitorShown(ws), session.stats)
	}

	// Enabling unified mode while independent Monitor and Assistant are both
	// open carries Assistant into the drawer, clears the superseded independent
	// Monitor flag, and stops its background sampling.
	state.setActiveSection(sectionTerminal)
	state.viewport = gfx.Size{Width: 1600, Height: 900}
	state.showMonitor()
	state.setAIPanelOpen(true)
	if session.stats == nil || !state.monitorShown(ws) || !state.aiPanelVisible() {
		t.Fatalf("expected both independent monitor and assistant active: stats=%v monitor=%v ai=%v",
			session.stats, state.monitorShown(ws), state.aiPanelVisible())
	}
	state.setSideDrawerEnabled(true)
	if !state.sideDrawerHosting(drawerTabAssistant) || !state.aiPanelVisible() {
		t.Fatalf("enabling unified mode did not carry assistant into drawer: hosting=%v visible=%v",
			state.sideDrawerHosting(drawerTabAssistant), state.aiPanelVisible())
	}
	if state.monitorShown(ws) || session.stats != nil {
		t.Fatalf("enabling unified mode left superseded independent monitor running: shown=%v stats=%v",
			state.monitorShown(ws), session.stats)
	}
	state.setSideDrawerEnabled(false)
}

func TestSideDrawerAssistantPageTransitionsKeepOpenStateReconciled(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	fake.streamCommand = streamReadings(statsReadings...)
	withModel(t, state)
	ws := state.deck.ActiveWorkspace()
	session := state.workspaceContextSession(ws)
	if session == nil {
		t.Fatal("expected connected session in active workspace")
	}

	state.setSideDrawerEnabled(true)

	// 1. Open Assistant inside the unified drawer on Terminal, switch to
	// Settings (must stay open), then close on Settings and return to Terminal
	// (must stay closed and not reopen).
	state.openSideDrawer(drawerTabAssistant)
	if !state.aiPanelVisible() || !state.ai.open || !state.sideDrawerHosting(drawerTabAssistant) {
		t.Fatalf("assistant not open in unified drawer: visible=%v open=%v hosting=%v",
			state.aiPanelVisible(), state.ai.open, state.sideDrawerHosting(drawerTabAssistant))
	}
	state.setActiveSection(sectionSettings)
	if !state.aiPanelVisible() {
		t.Fatal("assistant disappeared when leaving terminal page for Settings")
	}
	state.setAIPanelOpen(false)
	if state.aiPanelVisible() || state.ai.open {
		t.Fatal("closing assistant on Settings did not clear open state")
	}
	state.setActiveSection(sectionTerminal)
	if state.aiPanelVisible() || state.sideDrawerOpen() {
		t.Fatalf("assistant reopened on returning to terminal page: visible=%v drawerOpen=%v",
			state.aiPanelVisible(), state.sideDrawerOpen())
	}

	// 2. Open Monitor in unified drawer (sampling starts), switch to Settings,
	// open Assistant on Settings, and return to Terminal: Assistant must stay
	// visible in the unified drawer and Monitor sampling must stop.
	state.openSideDrawer(drawerTabMonitor)
	if session.stats == nil || session.stats.worker == nil || !state.monitorShown(ws) {
		t.Fatal("expected monitor sampling running before switching to Settings")
	}
	state.setActiveSection(sectionSettings)
	state.setAIPanelOpen(true)
	if !state.aiPanelVisible() {
		t.Fatal("opening assistant on Settings did not show it")
	}
	state.setActiveSection(sectionTerminal)
	if !state.aiPanelVisible() || !state.sideDrawerHosting(drawerTabAssistant) {
		t.Fatalf("assistant disappeared when entering terminal page: visible=%v open=%v tab=%v",
			state.aiPanelVisible(), state.sideDrawerOpen(), state.sideDrawerTabFor(ws))
	}
	if state.monitorShown(ws) || session.stats != nil {
		t.Fatalf("monitor sampling was not stopped when assistant replaced it: shown=%v stats=%v",
			state.monitorShown(ws), session.stats)
	}

	// 3. Switch drawer tab away from Assistant (to Monitor) on Terminal, then
	// leave for Settings: Assistant must not reopen outside the terminal page.
	state.openSideDrawer(drawerTabMonitor)
	if state.aiPanelVisible() || state.ai.open {
		t.Fatalf("switching away from assistant tab left ai.open true: visible=%v open=%v",
			state.aiPanelVisible(), state.ai.open)
	}
	state.setActiveSection(sectionSettings)
	if state.aiPanelVisible() {
		t.Fatal("assistant reopened on Settings after switching drawer tab away from Assistant")
	}
	state.setSideDrawerEnabled(false)
}

func TestSideDrawerRemoteFilesRestoresSuspendedWorkerAfterSettingsRoundTrip(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.setSideDrawerEnabled(true)
	if !state.sideDrawerHosting(drawerTabFiles) {
		t.Fatalf("expected active Files panel carried into unified drawer: open=%v tab=%v",
			state.sideDrawerOpen(), state.sideDrawerTabFor(state.deck.ActiveWorkspace()))
	}
	view := session.files
	rows := len(view.rows)
	if view == nil || view.worker == nil || rows == 0 {
		t.Fatalf("expected connected remote Files view in unified drawer: view=%v", view)
	}

	// 1. Round trip via openSettings -> closeSettingsTab.
	state.openSettings()
	if session.files != view || view.worker != nil {
		t.Fatalf("entering Settings did not suspend idle remote Files worker: sameView=%v worker=%v",
			session.files == view, view.worker)
	}
	state.closeSettingsTab()
	size := gfx.Size{Width: 1400, Height: 900}
	paintAt(state, size)
	if session.files != view || view.worker == nil || len(view.rows) != rows {
		t.Fatalf("returning from Settings via closeSettingsTab did not restore worker while keeping view: sameView=%v worker=%v rows=%d (want %d)",
			session.files == view, view.worker != nil, len(view.rows), rows)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.prefetching) == 0 })

	// 2. Round trip via openSettings -> activatePane, followed by remote folder navigation.
	state.openSettings()
	if session.files != view || view.worker != nil {
		t.Fatalf("second openSettings did not suspend worker: sameView=%v worker=%v",
			session.files == view, view.worker)
	}
	wsID := state.deck.ActiveWorkspace()
	paneID := state.deck.ActivePane(wsID)
	if !state.activatePane(wsID, paneID) {
		t.Fatal("activatePane failed when returning from Settings")
	}
	paintAt(state, size)
	if session.files != view || view.worker == nil {
		t.Fatalf("activatePane return did not restore remote Files worker: sameView=%v worker=%v",
			session.files == view, view.worker != nil)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && len(v.prefetching) == 0 })
	state.openSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return !v.busy && sftpRowIndexOrNegative(v, "guide.md") >= 0
	})
	if fake.canceled != 0 {
		t.Fatal("terminal SSH connection was unexpectedly canceled during Settings round trip")
	}
}

func TestSideDrawerScriptsVisibilitySwitchControlsDrawerWhenDockedSide(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openLocalTerminal()
	state.snippets.list = []snippet{{Name: "Check", Command: "echo ok", Run: true}}
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)

	// Enabling unified mode while the standalone side scripts bar is open carries
	// it into the unified drawer and clears the superseded standalone flag.
	state.commands.placement = commandsPlacementSide
	state.commands.shown = true
	state.setSideDrawerEnabled(true)
	if !state.sideDrawerHosting(drawerTabCommands) || state.commands.shown {
		t.Fatalf("enabling unified mode did not migrate side scripts bar: hosting=%v shown=%v",
			state.sideDrawerHosting(drawerTabCommands), state.commands.shown)
	}
	state.closeSideDrawer()

	// With side placement in unified mode, the snippet picker's visibility switch
	// toggles the unified drawer's Scripts tab instead of the hidden old sidebar.
	state.openSnippetPicker()
	canvas, _ := paintAt(state, size)
	toggleHit, ok := hitByID(canvas, hitCommandsBarToggle)
	if !ok || toggleHit.Checked {
		t.Fatalf("expected unchecked scripts switch when unified drawer is closed: ok=%v hit=%+v", ok, toggleHit)
	}

	state.Click(hitCommandsBarToggle)
	if state.modal != modalCommandPalette || !state.sideDrawerHosting(drawerTabCommands) || !state.commandBarSwitchChecked() {
		t.Fatalf("ticking scripts switch did not open unified drawer Scripts tab: modal=%v hosting=%v checked=%v",
			state.modal, state.sideDrawerHosting(drawerTabCommands), state.commandBarSwitchChecked())
	}
	canvas, _ = paintAt(state, size)
	if toggleHit, ok = hitByID(canvas, hitCommandsBarToggle); !ok || !toggleHit.Checked {
		t.Fatalf("expected checked scripts switch while unified drawer hosts Scripts: ok=%v hit=%+v", ok, toggleHit)
	}

	state.Click(hitCommandsBarToggle)
	if state.modal != modalCommandPalette || state.sideDrawerOpen() || state.commandBarSwitchChecked() {
		t.Fatalf("unticking scripts switch did not close unified drawer: modal=%v open=%v checked=%v",
			state.modal, state.sideDrawerOpen(), state.commandBarSwitchChecked())
	}
	state.dismissCommandPalette()

	// Switching placement between Bottom and Side while visible moves Scripts
	// between the bottom strip and the unified drawer seamlessly.
	state.commands.placement = commandsPlacementBottom
	state.commands.shown = true
	state.setCommandsPlacement(commandsPlacementSide)
	if state.commands.shown || !state.sideDrawerHosting(drawerTabCommands) {
		t.Fatalf("switching Bottom -> Side did not move Scripts to unified drawer: shown=%v hosting=%v",
			state.commands.shown, state.sideDrawerHosting(drawerTabCommands))
	}
	state.setCommandsPlacement(commandsPlacementBottom)
	if !state.commands.shown || state.sideDrawerOpen() {
		t.Fatalf("switching Side -> Bottom did not restore bottom bar and close drawer: shown=%v drawerOpen=%v",
			state.commands.shown, state.sideDrawerOpen())
	}
}

func TestSideDrawerScriptsRightClickMenuPreservesEditAndDeleteWhenBottomBarHidden(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.openLocalTerminal()
	state.snippets.list = []snippet{
		{recordID: "snip-1", Name: "First", Command: "echo first", Run: true},
		{recordID: "snip-2", Name: "Second", Command: "echo second", Run: true},
	}
	state.commands.placement = commandsPlacementBottom
	state.commands.shown = false
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabCommands)

	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	paintAt(state, size)

	// Right-click the second script chip in the drawer while the bottom bar is hidden.
	secondary := gfx.PointerEvent{
		Kind:     gfx.PointerDown,
		Button:   gfx.PointerButtonSecondary,
		Target:   hitCommandsTag.At(1),
		Viewport: size,
	}
	if got := pointer(state, secondary); !got.Handled || !state.snippetMenu.open || !state.snippetMenu.fromDrawer || state.snippetMenu.index != 1 {
		t.Fatalf("right-click on drawer script chip failed: handled=%v menu=%+v", got.Handled, state.snippetMenu)
	}
	// Paint a full frame to verify declareSnippetMenu keeps the menu open when commands.shown is false.
	paintAt(state, size)
	if !state.snippetMenu.open {
		t.Fatal("declareSnippetMenu closed drawer script menu while bottom bar was hidden")
	}

	// Edit from the drawer's context menu opens the Snippets inline editor on index 1.
	chooseMenu(t, state, hitSnippetMenuEdit)
	if state.activeSection != sectionSnippets || state.snippets.selected != 1 {
		t.Fatalf("edit from drawer menu: section=%d selected=%d, want sectionSnippets and 1",
			state.activeSection, state.snippets.selected)
	}

	// Return to Terminal, right-click again, choose Delete, and confirm deletion.
	state.setActiveSection(sectionTerminal)
	paintAt(state, size)
	if got := pointer(state, secondary); !got.Handled || !state.snippetMenu.open {
		t.Fatalf("second right-click on drawer script chip failed: handled=%v menu=%+v", got.Handled, state.snippetMenu)
	}
	chooseMenu(t, state, hitSnippetMenuDelete)
	if state.modal != modalSnippetDelete {
		t.Fatalf("delete from drawer menu opened modal %v, want modalSnippetDelete", state.modal)
	}
	state.Click(hitSnippetDeleteConfirm)
	if state.modal != modalNone || len(state.snippets.list) != 1 || state.snippets.list[0].Name != "First" {
		t.Fatalf("confirming delete from drawer menu left modal=%v snippets=%+v", state.modal, state.snippets.list)
	}

	// When both the bottom bar and the unified drawer's Scripts tab are visible,
	// right-clicking the bottom bar chip opens a bottom-bar menu (!fromDrawer),
	// whereas a drawer menu closes when the drawer switches away from Scripts.
	state.commands.shown = true
	paintAt(state, size)
	bottomBar := state.commands.bar
	bottomClick := gfx.PointerEvent{
		Kind:     gfx.PointerDown,
		Button:   gfx.PointerButtonSecondary,
		Target:   hitCommandsTag.At(0),
		X:        bottomBar.X + 90,
		Y:        bottomBar.Y + bottomBar.Height/2,
		Viewport: size,
	}
	if got := pointer(state, bottomClick); !got.Handled || !state.snippetMenu.open || state.snippetMenu.fromDrawer {
		t.Fatalf("bottom-bar right-click was stolen by embedded drawer: handled=%v menu=%+v", got.Handled, state.snippetMenu)
	}
	state.snippetMenu = snippetMenu{open: true, fromBar: true, fromDrawer: true, index: 0, recordID: state.snippets.list[0].recordID, at: gfx.Point{X: 900, Y: 200}}
	state.openSideDrawer(drawerTabNotes)
	paintAt(state, size)
	if state.snippetMenu.open {
		t.Fatal("drawer script context menu stayed open after switching drawer away from Scripts")
	}
}

func TestSideDrawerCoexistsWithHistoryPanel(t *testing.T) {
	state, _ := panelState(t, nil)
	state.options.HistoryPath = filepath.Join(t.TempDir(), "history.db")
	size := gfx.Size{Width: 1600, Height: 900}
	state.Resize(size)
	state.setSideDrawerEnabled(true)
	state.openSideDrawer(drawerTabMonitor)
	state.toggleHistoryPanel()

	id := state.deck.ActiveWorkspace()
	plan := state.workspaceDockPlan(id, size)
	if !plan.docked(sidePanelDrawer) || !plan.docked(sidePanelHistory) {
		t.Fatalf("drawer and history panel should dock together: drawer=%v history=%v",
			plan.docked(sidePanelDrawer), plan.docked(sidePanelHistory))
	}
	canvas, _ := paintAt(state, size)
	if _, ok := hitByID(canvas, panelDockHandles[sidePanelDrawer]); !ok {
		t.Fatal("unified side drawer handle not painted alongside history panel")
	}
	if _, ok := hitByID(canvas, panelDockHandles[sidePanelHistory]); !ok {
		t.Fatal("history panel handle not painted alongside unified side drawer")
	}

	// Closing the unified drawer leaves the history panel docked.
	state.closeSideDrawer()
	afterDrawerClose := state.workspaceDockPlan(id, size)
	if afterDrawerClose.docked(sidePanelDrawer) || !afterDrawerClose.docked(sidePanelHistory) {
		t.Fatalf("closing drawer should keep history panel docked: drawer=%v history=%v",
			afterDrawerClose.docked(sidePanelDrawer), afterDrawerClose.docked(sidePanelHistory))
	}

	// Reopening the drawer and closing history leaves the drawer docked.
	state.openSideDrawer(drawerTabMonitor)
	state.toggleHistoryPanel()
	afterHistoryClose := state.workspaceDockPlan(id, size)
	if !afterHistoryClose.docked(sidePanelDrawer) || afterHistoryClose.docked(sidePanelHistory) {
		t.Fatalf("closing history should keep drawer docked: drawer=%v history=%v",
			afterHistoryClose.docked(sidePanelDrawer), afterHistoryClose.docked(sidePanelHistory))
	}
}

func TestSideDrawerMigratesMonitorAutoOpenAndHidesLegacyToggle(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.monitorPanelAutoOpen = true
	state.save()

	// Legacy toggle is visible before enabling unified drawer.
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsConnection)
	size := gfx.Size{Width: 1400, Height: 1200}
	canvas, _ := paintAt(state, size)
	if _, ok := hitByID(canvas, hitSettingsMonitorAutoOpen); !ok {
		t.Fatal("legacy monitor auto-open toggle missing before enabling unified drawer")
	}

	// Enabling unified drawer migrates monitorPanelAutoOpen to autoOpenRemote.
	state.setSideDrawerEnabled(true)
	if !state.sideDrawer.autoOpenRemote {
		t.Fatal("enabling unified drawer did not migrate monitorPanelAutoOpen to autoOpenRemote")
	}
	if !state.monitorPanelAutoOpen {
		t.Fatal("migrating to unified drawer cleared legacy monitorPanelAutoOpen preference")
	}
	state.save()

	// Legacy toggle is hidden in Connection settings when unified drawer is enabled.
	state.selectSettingsCategory(settingsConnection)
	canvas, _ = paintAt(state, size)
	if _, ok := hitByID(canvas, hitSettingsMonitorAutoOpen); ok {
		t.Fatal("legacy monitor auto-open toggle should be hidden while unified drawer is enabled")
	}
	searchFound := false
	state.eachSettingsEntry(func(entry settingsEntry) {
		if entry.category == settingsConnection && entry.label == state.messages.SettingsMonitorAutoOpen {
			searchFound = true
		}
	})
	if searchFound {
		t.Fatal("legacy monitor auto-open row should not be indexed while unified drawer is enabled")
	}

	// Turning off the legacy toggle while unified mode is disabled also clears
	// the uncustomized drawer mirror so re-enabling unified mode respects it.
	state.setSideDrawerEnabled(false)
	state.selectSettingsCategory(settingsConnection)
	paintAt(state, size)
	state.Click(hitSettingsMonitorAutoOpen)
	if state.monitorPanelAutoOpen || state.sideDrawer.autoOpenRemote {
		t.Fatalf("turning off legacy monitor auto-open did not clear uncustomized mirror: legacy=%v drawer=%v",
			state.monitorPanelAutoOpen, state.sideDrawer.autoOpenRemote)
	}
	state.Click(hitSettingsMonitorAutoOpen)
	state.setSideDrawerEnabled(true)
	if !state.sideDrawer.autoOpenRemote {
		t.Fatal("re-enabling unified drawer after re-enabling legacy toggle did not migrate")
	}

	// Turning off drawer auto-open explicitly persists across reload and is not
	// overwritten by the legacy preference.
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	state.Click(hitSettingsSideDrawerAutoOpen)
	if state.sideDrawer.autoOpenRemote || !state.sideDrawer.autoOpenRemoteSet {
		t.Fatalf("explicitly disabling drawer auto-open failed: autoOpenRemote=%v set=%v",
			state.sideDrawer.autoOpenRemote, state.sideDrawer.autoOpenRemoteSet)
	}
	state.save()

	reloaded := newTestState(t, options)
	if !reloaded.sideDrawer.enabled || reloaded.sideDrawer.autoOpenRemote || !reloaded.sideDrawer.autoOpenRemoteSet {
		t.Fatalf("reloaded state did not preserve explicit drawer auto-open off: enabled=%v autoOpenRemote=%v set=%v",
			reloaded.sideDrawer.enabled, reloaded.sideDrawer.autoOpenRemote, reloaded.sideDrawer.autoOpenRemoteSet)
	}
	if !reloaded.monitorPanelAutoOpen {
		t.Fatal("reloaded state lost legacy monitorPanelAutoOpen preference")
	}
}

var statsReadings = []string{
	"gop-stats-v2 375 1000 131072 65536 8388608 5242880 1.00\n",
	"gop-stats-v2 750 2000 262144 131072 8388608 5242880 2.00\n",
}

func streamReadings(lines ...string) func(context.Context, string, int, func([]byte) bool) error {
	return func(ctx context.Context, _ string, _ int, line func([]byte) bool) error {
		for _, text := range lines {
			if !line([]byte(text)) {
				return nil
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

func dialogRowHits(hits []gfx.Hit) []gfx.Hit {
	var rows []gfx.Hit
	for _, hit := range hits {
		if hit.Role == gfx.RoleOption && !hit.Block {
			rows = append(rows, hit)
		}
	}
	return rows
}
