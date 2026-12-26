package workbench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"motty/internal/remotestats"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

type fakeDragPreviewHandle struct {
	moves  []gfx.Point
	closed bool
}

func (p *fakeDragPreviewHandle) MoveTo(origin gfx.Point) {
	p.moves = append(p.moves, origin)
}

func (p *fakeDragPreviewHandle) Close() {
	p.closed = true
}

func newModuleWindowTestState(t *testing.T, application *app.Application) (*State, string, *[]*fakeDragPreviewHandle) {
	t.Helper()
	dir := testProfileDir(t)
	statePath := filepath.Join(dir, "state.json")
	previews := &[]*fakeDragPreviewHandle{}
	state := newTestState(t, Options{
		StatePath:         statePath,
		KnownHostsPath:    filepath.Join(dir, "known_hosts"),
		OpenContentWindow: application.OpenContentWindow,
		Post:              func(fn func()) { application.Delivery().Post(fn) },
		OpenDragPreview: func(size gfx.Size, origin gfx.Point, paint func(*gfx.Canvas, gfx.Size)) (DragPreview, error) {
			var c gfx.Canvas
			if paint != nil {
				paint(&c, size)
			}
			handle := &fakeDragPreviewHandle{moves: []gfx.Point{origin}}
			*previews = append(*previews, handle)
			return handle, nil
		},
	})
	state.viewport = gfx.Size{Width: 1400, Height: 900}
	state.SetWindow(
		func() (gfx.Rect, bool) { return gfx.Rect{X: 100, Y: 100, Width: 1400, Height: 900}, true },
		func() bool { return true },
	)
	return state, statePath, previews
}

func addConnectedTestSession(t *testing.T, state *State, id uint32, title, address string) (layoutcore.WorkspaceID, *Session) {
	t.Helper()
	host := Host{
		ID:      id,
		Label:   title,
		Address: address,
		User:    "root",
		Port:    22,
	}
	state.hosts = append(state.hosts, host)
	session := Session{
		ID:      id,
		HostID:  id,
		Title:   title,
		Address: address,
		host:    host,
		phase:   sshconn.PhaseConnected,
	}
	state.sessions = append(state.sessions, session)
	wsID, paneID, err := state.deck.Create(title)
	if err != nil {
		t.Fatalf("deck.Create: %v", err)
	}
	if err := state.deck.Bind(wsID, paneID, layoutcore.SessionID(id)); err != nil {
		t.Fatalf("deck.Bind: %v", err)
	}
	state.deck.ActivateWorkspace(wsID)
	state.deck.ActivatePane(wsID, paneID)
	state.activeSessionID = id
	state.activeSection = sectionTerminal
	state.rebuildTabOptions()
	state.syncActiveSession()
	return wsID, &state.sessions[len(state.sessions)-1]
}

func TestModuleWindowsSettingsPersistReloadResetAndSearch(t *testing.T) {
	dir := testProfileDir(t)
	statePath := filepath.Join(dir, "state.json")
	dummyOpen := func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }
	state := newTestState(t, Options{
		StatePath:         statePath,
		KnownHostsPath:    filepath.Join(dir, "known_hosts"),
		OpenContentWindow: dummyOpen,
	})

	// Default: Documents, Processes & Containers default to separate windows;
	// all other modules default to the main window.
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		want := m.defaultMode()
		if got := state.moduleWindowMode(m); got != want {
			t.Fatalf("module %d default mode = %v, want %v", m, got, want)
		}
		if got := state.moduleDefaultDetached(m); got != (want == moduleModeWindow) {
			t.Fatalf("module %d default detached = %v, want %v", m, got, want == moduleModeWindow)
		}
	}
	if !state.moduleDefaultDetached(moduleProcesses) || !state.moduleDefaultDetached(moduleContainers) {
		t.Fatal("Processes and Containers must default to separate windows")
	}

	// Configure several modules (including flipping Processes to main window) and save frames.
	state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
	state.setModuleWindowMode(moduleMonitorPanel, moduleModeWindow)
	state.setModuleWindowMode(moduleDocuments, moduleModeMain)
	state.setModuleWindowMode(moduleProcesses, moduleModeMain)
	state.rememberModuleWindowFrame(moduleMonitorPanel, gfx.Rect{X: 320, Y: 180, Width: 480, Height: 760})
	state.rememberModuleWindowFrame(moduleContainers, gfx.Rect{X: 160, Y: 120, Width: 1120, Height: 780})
	state.save()

	// Reload into a fresh State from the same store.
	reloaded := newTestState(t, Options{
		StatePath:         statePath,
		KnownHostsPath:    filepath.Join(dir, "known_hosts"),
		OpenContentWindow: dummyOpen,
	})

	if !reloaded.moduleDefaultDetached(moduleSFTPWorkspace) {
		t.Fatal("reloaded SFTP workspace should default to separate window")
	}
	if !reloaded.moduleDefaultDetached(moduleMonitorPanel) {
		t.Fatal("reloaded Monitor panel should default to separate window")
	}
	if reloaded.moduleDefaultDetached(moduleDocuments) {
		t.Fatal("reloaded Documents must preserve the main-window override")
	}
	if reloaded.moduleDefaultDetached(moduleNotesPanel) {
		t.Fatal("reloaded Notes panel should stay main window")
	}
	if reloaded.moduleDefaultDetached(moduleProcesses) {
		t.Fatal("reloaded Processes should preserve main window override")
	}
	if !reloaded.moduleDefaultDetached(moduleContainers) {
		t.Fatal("reloaded Containers should remain separate window")
	}
	w, h, origin := reloaded.detachedWindowBounds(moduleMonitorPanel, nil)
	if w != 480 || h != 760 || origin == nil || origin.X != 320 || origin.Y != 180 {
		t.Fatalf("restored monitor bounds = %dx%d@%v, want 480x760@(320,180)", w, h, origin)
	}
	cw, ch, corigin := reloaded.detachedWindowBounds(moduleContainers, nil)
	if cw != 1120 || ch != 780 || corigin == nil || corigin.X != 160 || corigin.Y != 120 {
		t.Fatalf("restored containers bounds = %dx%d@%v, want 1120x780@(160,120)", cw, ch, corigin)
	}

	// Verify settings search finds the single compact row plus all 8 module entries anchored to it.
	foundGroup := false
	foundRows := 0
	state.eachSettingsEntry(func(entry settingsEntry) {
		if entry.category == settingsGeneral && entry.label == state.messages.ModuleWindows.Group && strings.Contains(entry.search, "separate window") {
			foundGroup = true
		}
		if entry.category == settingsGeneral && entry.anchor == state.messages.ModuleWindows.Group && entry.label != state.messages.ModuleWindows.Group {
			foundRows++
		}
	})
	if !foundGroup {
		t.Fatal("settings search index missing ModuleWindows.Group")
	}
	if foundRows != int(detachableModuleCount) {
		t.Fatalf("settings search index module rows = %d, want %d", foundRows, detachableModuleCount)
	}

	// Restore General defaults resets every module back to its per-module default.
	state.openSettingsCategory(settingsGeneral)
	state.restoreSettingsDefaults(settingsGeneral, settingsTabNone)
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		if state.moduleWindowMode(m) != m.defaultMode() {
			t.Fatalf("after restore defaults, module %d mode = %v, want %v", m, state.moduleWindowMode(m), m.defaultMode())
		}
	}
}

func TestDocumentWindowLegacyPreferences(t *testing.T) {
	for _, test := range []struct {
		name, saved string
		want        moduleWindowMode
	}{
		{"no module preferences", "null", moduleModeWindow},
		{"missing editor preference", `{}`, moduleModeWindow},
		{"empty editor preference", `{"documents":""}`, moduleModeWindow},
		{"invalid editor preference", `{"documents":"invalid"}`, moduleModeWindow},
		{"explicit standalone", `{"documents":"window"}`, moduleModeWindow},
		{"explicit main window", `{"documents":"main"}`, moduleModeMain},
	} {
		t.Run(test.name, func(t *testing.T) {
			var saved *savedModuleWindows
			if err := json.Unmarshal([]byte(test.saved), &saved); err != nil {
				t.Fatal(err)
			}
			state := &State{}
			state.restoreModuleWindows(saved)
			if got := state.moduleWindowMode(moduleDocuments); got != test.want {
				t.Fatalf("restored editor mode = %v, want %v", got, test.want)
			}
			data, err := json.Marshal(state.savedModuleWindows())
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			state.restoreModuleWindows(saved)
			if got := state.moduleWindowMode(moduleDocuments); got != test.want {
				t.Fatalf("editor mode after JSON round trip = %v, want %v", got, test.want)
			}
		})
	}
}

func TestModuleWindowsSettingsHeadlessRenderAndLayout(t *testing.T) {
	dir := testProfileDir(t)
	dummyOpen := func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }
	state := newTestState(t, Options{
		StatePath:         filepath.Join(dir, "state.json"),
		KnownHostsPath:    filepath.Join(dir, "known_hosts"),
		OpenContentWindow: dummyOpen,
	})
	state.openSettingsCategory(settingsGeneral)

	session, err := headless.Open(state.WindowConfig(app.Config{
		Title:     "Motty Settings",
		Width:     1280,
		Height:    900,
		Tree:      Tree(),
		Paint:     state.Paint,
		OnPointer: state.Pointer,
		OnKey:     state.Key,
		OnScroll:  state.Scroll,
		OnResize:  state.Resize,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatalf("headless.Open: %v", err)
	}
	defer session.Close()

	// Scroll to bring the compact Module window behavior row into view (single row, not 8 expanded rows).
	scrollSettingsToRow(t, state, session, state.messages.ModuleWindows.Group)
	if err := session.Expect("text", state.messages.ModuleWindows.Group); err != nil {
		t.Fatalf("settings page missing compact row %q: %v", state.messages.ModuleWindows.Group, err)
	}
	wantSummary := fmt.Sprintf(state.messages.ModuleWindows.SummaryDetachedFmt, state.detachedModuleDefaultsCount(), int(detachableModuleCount))
	if err := session.Expect("text", wantSummary); err != nil {
		t.Fatalf("settings page missing summary %q: %v", wantSummary, err)
	}

	// Open the modal dialog and verify all 8 detachable modules render inside it.
	state.click(hitModuleWindowsSettingsOpen, true)
	if state.modal != modalModuleWindows {
		t.Fatalf("modal = %v, want modalModuleWindows", state.modal)
	}
	session.Frame()
	for m := detachableModule(0); m < detachableModuleCount; m++ {
		if err := session.Expect("text", state.moduleLabel(m)); err != nil {
			t.Fatalf("module windows dialog missing module %q: %v", state.moduleLabel(m), err)
		}
	}

	if err := session.Expect("text", state.messages.ModuleWindows.ResetDefaults); err != nil {
		t.Fatal(err)
	}
	// Toggle modes, click Restore defaults, and verify per-module defaults return & Escape closes the modal.
	state.setModuleWindowMode(moduleMonitorPanel, moduleModeWindow)
	state.setModuleWindowMode(moduleDocuments, moduleModeMain)
	state.setModuleWindowMode(moduleProcesses, moduleModeMain)
	state.click(hitModuleWindowsResetAll, true)
	if state.moduleWindowMode(moduleMonitorPanel) != moduleModeMain || state.moduleWindowMode(moduleDocuments) != moduleModeWindow {
		t.Fatal("restore defaults must return Monitor to main and editors to standalone")
	}
	if state.moduleWindowMode(moduleProcesses) != moduleModeWindow || state.moduleWindowMode(moduleContainers) != moduleModeWindow {
		t.Fatal("restore defaults button should return processes and containers to separate window")
	}
	if res := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape}); !res.Handled || state.modal != modalNone {
		t.Fatalf("Escape should close modalModuleWindows; handled=%v modal=%v", res.Handled, state.modal)
	}
}

func TestSFTPWorkspaceDragOutGhostDetachedAndChipDragBack(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, previews := newModuleWindowTestState(t, application)
		state.openPinnedSFTPTab()
		if state.activeSection != sectionSFTP {
			t.Fatalf("activeSection = %v, want sectionSFTP", state.activeSection)
		}
		if state.sftpWorkspaceDetached() {
			t.Fatal("default mode should keep SFTP workspace inside main window")
		}

		// 1. Drag pinned SFTP tab outside main window -> shows ghost preview -> releases to pop out.
		state.tabDragPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: hitPinnedSFTP, X: 140, Y: 18, ScreenX: 240, ScreenY: 118,
		})
		state.tabDragPointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: -40, Y: -30, ScreenX: 60, ScreenY: 70,
		})
		if len(*previews) != 1 || (*previews)[0].closed {
			t.Fatalf("expected active OpenDragPreview ghost when dragging pinned SFTP out; count=%d", len(*previews))
		}
		state.tabDragPointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: -40, Y: -30, ScreenX: 60, ScreenY: 70,
		})
		if !(*previews)[0].closed {
			t.Fatal("drag preview should close on PointerUp")
		}
		if !state.sftpWorkspaceDetached() {
			t.Fatal("releasing pinned SFTP outside main window should detach it")
		}
		if state.activeSection == sectionSFTP {
			t.Fatal("main window should leave sectionSFTP once detached")
		}
		if state.activeSFTPWindow() != nil {
			t.Fatal("activeSFTPWindow() must be nil while detached")
		}

		// 2. Paint the detached SFTP window and verify titlebar chip + dock button are present.
		if len(host.windows) == 0 {
			t.Fatal("expected a native ContentWindow to open for detached SFTP workspace")
		}
		win := host.windows[len(host.windows)-1]
		var detachedCanvas gfx.Canvas
		win.config.Paint(&detachedCanvas, gfx.Size{Width: 1160, Height: 740})
		if _, ok := detachedCanvas.HitBounds(hitSFTPDetachedChip); !ok {
			t.Fatal("detached SFTP window missing draggable titlebar chip hit")
		}
		if _, ok := detachedCanvas.HitBounds(hitSFTPDetachedDock); !ok {
			t.Fatal("detached SFTP window missing titlebar dock-back button hit")
		}
		if _, ok := detachedCanvas.HitBounds(hitSFTPDetachedPin); !ok {
			t.Fatal("detached SFTP window missing titlebar pin button hit")
		}

		// 3. Drag the titlebar chip over the main window (frame 100..1500, 100..1000) -> highlights main window -> docks back.
		win.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: hitSFTPDetachedChip, X: 40, Y: 18, ScreenX: 60, ScreenY: 70,
		})
		win.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: 200, Y: 120, ScreenX: 400, ScreenY: 130,
		})
		if !state.moduleWindows.foreign.active || state.moduleWindows.foreign.module != moduleSFTPWorkspace {
			t.Fatal("main window should show foreignModuleDrag feedback while chip hovers over it")
		}
		win.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: 200, Y: 120, ScreenX: 400, ScreenY: 130,
		})
		if state.sftpWorkspaceDetached() {
			t.Fatal("releasing chip over main window should dock SFTP workspace back")
		}
		if state.activeSection != sectionSFTP {
			t.Fatalf("after docking back, activeSection = %v, want sectionSFTP", state.activeSection)
		}
		if state.moduleWindows.foreign.active {
			t.Fatal("foreignModuleDrag feedback should clear after drop")
		}

		// 4. Configure default mode = separate window and click pinned tab -> opens directly as detached window.
		state.setActiveSection(sectionHosts)
		state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
		state.openPinnedSFTPTab()
		if !state.sftpWorkspaceDetached() {
			t.Fatal("with moduleModeWindow default, openPinnedSFTPTab should open directly as detached window")
		}

		// 5. Click titlebar dock-back icon through real page click -> returns to main window tab once.
		dockView, err := headless.Open(state.sftpWorkspace.detachedConfig(1160, 740, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached SFTP for dock click: %v", err)
		}
		dockView.Frame()
		if err := dockView.ClickLabel(state.messages.ModuleWindows.DockBack); err != nil {
			dockView.Close()
			t.Fatalf("click dock-back on detached SFTP: %v", err)
		}
		dockView.Close()
		if state.sftpWorkspaceDetached() || state.activeSection != sectionSFTP {
			t.Fatal("clicking titlebar dock-back icon should dock SFTP workspace into main window")
		}
	})
}

func TestSidePanelsDragOutFollowActiveSessionAndDockBackToEdge(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, previews := newModuleWindowTestState(t, application)
		ws1, s1 := addConnectedTestSession(t, state, 101, "prod-web-01", "10.0.0.1")
		ws2, s2 := addConnectedTestSession(t, state, 102, "prod-db-02", "10.0.0.2")
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		if state.activeSessionID != s1.ID {
			t.Fatalf("activeSessionID = %d, want %d", state.activeSessionID, s1.ID)
		}

		// Open all 4 detachable side panels in main window.
		state.showFilesPanel(s1)
		state.openMonitor(ws1)
		state.clickNotes(hitNotesPanel)
		state.setAIPanelOpen(true)

		// Verify dragging Monitor header out of main window opens ghost preview and detaches it.
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: panelDockHandles[sidePanelMonitor], X: 1200, Y: 60, ScreenX: 1300, ScreenY: 160,
		})
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: 1480, Y: 60, ScreenX: 1580, ScreenY: 160,
		})
		if len(*previews) == 0 || (*previews)[len(*previews)-1].closed {
			t.Fatal("expected ghost preview when dragging Monitor header outside main window")
		}
		// PointerExit must NOT cancel a detachable panel drag.
		state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerExit})
		if !state.panelDockDrag.pressed {
			t.Fatal("PointerExit should not cancel a detachable panel drag")
		}
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: 1480, Y: 60, ScreenX: 1580, ScreenY: 160,
		})
		if !state.sidePanelDetached(sidePanelMonitor) {
			t.Fatal("Monitor panel should detach after releasing outside main window")
		}

		// Verify detached Monitor frees main window dock space.
		plan := state.workspaceDockPlan(ws1, state.viewport)
		if plan.docked(sidePanelMonitor) {
			t.Fatal("detached Monitor panel must not occupy main window dock space")
		}

		// Verify detached Monitor stays bound to its session (prod-web-01) when switching tabs,
		// matching Processes and Containers per-session standalone windows.
		monWin := state.detachedPanelFor(sidePanelMonitor, s1.ID)
		if monWin == nil {
			t.Fatal("detached monitor window for s1 not found")
		}
		if got := monWin.subtitle(); got != "prod-web-01" {
			t.Fatalf("detached monitor subtitle = %q, want prod-web-01", got)
		}
		state.deck.ActivateWorkspace(ws2)
		state.syncActiveSession()
		if state.activeSessionID != s2.ID {
			t.Fatalf("activeSessionID = %d, want %d", state.activeSessionID, s2.ID)
		}
		if got := monWin.subtitle(); got != "prod-web-01" {
			t.Fatalf("detached monitor subtitle after tab switch = %q, want prod-web-01 (bound to s1)", got)
		}
		if state.sidePanelDetached(sidePanelMonitor) {
			t.Fatal("s2 must not appear detached while only s1 has a detached monitor window")
		}
		// Switch back to ws1 before painting all 4 detached panels for s1.
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()

		// Paint all 4 panels detached to verify zero panics, single unified titlebar (no duplicate inner close/header),
		// and valid titlebar controls.
		forbiddenInnerClose := map[sidePanel]gfx.ID{
			sidePanelFiles:     hitSFTPClose,
			sidePanelMonitor:   hitMonitorClose,
			sidePanelNotes:     hitNoteSideClose,
			sidePanelAssistant: hitAIClose,
		}
		for _, panel := range []sidePanel{sidePanelFiles, sidePanelMonitor, sidePanelNotes, sidePanelAssistant} {
			if !state.sidePanelDetached(panel) {
				if !state.detachSidePanelAt(panel, nil) {
					t.Fatalf("failed to detach sidePanel %d", panel)
				}
			}
			w := state.detachedPanelFor(panel, state.activeSessionID)
			var c gfx.Canvas
			w.paint(&c, gfx.Size{Width: 460, Height: 720})
			if _, ok := c.HitBounds(detachedPanelChipIDs[panel]); !ok {
				t.Fatalf("detached panel %d missing chip hit", panel)
			}
			if _, ok := c.HitBounds(detachedPanelDockIDs[panel]); !ok {
				t.Fatalf("detached panel %d missing dock-back button hit", panel)
			}
			if _, dup := c.HitBounds(forbiddenInnerClose[panel]); dup {
				t.Fatalf("detached panel %d still rendered duplicate inner close button %v", panel, forbiddenInnerClose[panel])
			}
		}
		// Verify detached AI window page scope is recognized by inAIPanel and detached Notes does not hijack sectionNotes.
		if aiWin := state.moduleWindows.panels[sidePanelAssistant]; aiWin == nil || !state.inAIPanel(tree.ID(tree.Sub(tree.Feature(aiWin.root), tree.Name(aiPanelPart)), "probe")) {
			t.Fatal("inAIPanel must recognize page-scoped hits inside detached assistant window")
		}
		state.setActiveSection(sectionNotes)
		if state.noteSidebarVisible() {
			t.Fatal("detached notes panel must not hijack main window sectionNotes")
		}
		state.setActiveSection(sectionTerminal)
		// Verify detached monitor actions still work even when main window switches away from sectionTerminal.
		state.setActiveSection(sectionHosts)
		monSession, _ := state.sessionByIDPointer(s1.ID)
		if monSession != nil && monSession.stats != nil {
			wasPaused := monSession.stats.panel.paused
			state.detachedPanelFor(sidePanelMonitor, s1.ID).click(hitMonitorPause)
			if monSession.stats.panel.paused == wasPaused {
				t.Fatal("clicking pause in detached monitor should work even when main window is on sectionHosts")
			}
			if state.activeSection != sectionHosts {
				t.Fatalf("activeSection = %v, want sectionHosts preserved", state.activeSection)
			}
		}
		state.setActiveSection(sectionTerminal)

		// Drag Monitor chip back to the LEFT edge of the main window (frame X=100..1500, Y=100..1000).
		monNative := host.windows[0]
		monNative.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: detachedPanelChipIDs[sidePanelMonitor], X: 40, Y: 18, ScreenX: 1580, ScreenY: 160,
		})
		monNative.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: -1200, Y: 300, ScreenX: 130, ScreenY: 450,
		})
		if !state.moduleWindows.foreign.active || !state.moduleWindows.foreign.hasEdge || state.moduleWindows.foreign.edge != components.DockLeft {
			t.Fatalf("expected DockLeft drop preview, got active=%v hasEdge=%v edge=%v",
				state.moduleWindows.foreign.active, state.moduleWindows.foreign.hasEdge, state.moduleWindows.foreign.edge)
		}
		monNative.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: -1200, Y: 300, ScreenX: 130, ScreenY: 450,
		})
		if state.sidePanelDetached(sidePanelMonitor) {
			t.Fatal("Monitor should be docked back into main window after chip drop")
		}
		if state.panelEdge(sidePanelMonitor) != components.DockLeft {
			t.Fatalf("Monitor dock edge = %v, want DockLeft", state.panelEdge(sidePanelMonitor))
		}
		if !state.monitorShown(state.deck.ActiveWorkspace()) {
			t.Fatal("Monitor should stay open in active workspace after docking back")
		}

		// Click dock-back icon on Files, Notes, Assistant through real headless page clicks to verify single-click dock-back.
		for _, panel := range []sidePanel{sidePanelFiles, sidePanelNotes, sidePanelAssistant} {
			w := state.detachedPanelFor(panel, state.activeSessionID)
			pView, err := headless.Open(w.config(460, 720, nil), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatalf("headless.Open panel %d for dock click: %v", panel, err)
			}
			pView.Frame()
			if err := pView.ClickLabel(state.messages.ModuleWindows.DockBack); err != nil {
				pView.Close()
				t.Fatalf("click dock-back on panel %d: %v", panel, err)
			}
			pView.Close()
			if state.sidePanelDetached(panel) {
				t.Fatalf("panel %d should be docked back after clicking titlebar dock button", panel)
			}
		}

		// Default separate window mode opens panels directly as detached windows.
		state.closeMonitor()
		state.setAIPanelOpen(false)
		state.setModuleWindowMode(moduleMonitorPanel, moduleModeWindow)
		state.setModuleWindowMode(moduleAssistantPanel, moduleModeWindow)
		state.openMonitor(state.deck.ActiveWorkspace())
		state.setAIPanelOpen(true)
		if !state.sidePanelDetached(sidePanelMonitor) {
			t.Fatal("Monitor should open directly in separate window when configured")
		}
		if !state.sidePanelDetached(sidePanelAssistant) {
			t.Fatal("AI assistant should open directly in separate window when configured")
		}

		// Closing a detached panel via OS close button closes the panel rather than forcing dock-back.
		var monitorNative *remoteNativeWindow
		wantPrefix := state.moduleLabel(moduleMonitorPanel)
		for i := len(host.windows) - 1; i >= 0; i-- {
			if !host.windows[i].done && strings.HasPrefix(host.windows[i].config.Title, wantPrefix) {
				monitorNative = host.windows[i]
				break
			}
		}
		if monitorNative == nil {
			t.Fatal("could not locate detached monitor native window")
		}
		monitorNative.Close()
		if state.sidePanelDetached(sidePanelMonitor) {
			t.Fatal("closing OS window should clear detached state")
		}
		if state.monitorShown(state.deck.ActiveWorkspace()) {
			t.Fatal("closing detached monitor OS window should close monitor panel")
		}
	})
}

func TestDocumentAndNoteEditorDefaultWindowDragOutAndChipDockBack(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, previews := newModuleWindowTestState(t, application)

		// New notes open in a standalone editor without changing preferences.
		note := savedNote{ID: "n1", Title: "Runbook", Body: "# Steps\nCheck disk"}
		state.notes.list = append(state.notes.list, note)
		state.openNoteWindow("n1")
		doc := state.fileWindows.documents["note:n1"]
		if doc == nil || doc.inMainTab || state.fileWindows.window == nil {
			t.Fatalf("default mode should open note in a standalone window; doc=%v inMainTab=%v section=%v",
				doc != nil, doc != nil && doc.inMainTab, state.activeSection)
		}
		state.moveDocumentToTab(doc)
		if !doc.inMainTab || state.activeSection != sectionDocument || state.fileWindows.window != nil {
			t.Fatal("docking the default standalone editor should host the note in main")
		}

		// Drag the main window document tab outside main window -> pops out with ghost preview.
		tabHit := documentTabID(doc.tabID)
		state.tabDragPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: tabHit, X: 260, Y: 18, ScreenX: 360, ScreenY: 118,
		})
		state.tabDragPointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: -30, Y: 20, ScreenX: 70, ScreenY: 120,
		})
		if len(*previews) == 0 || (*previews)[len(*previews)-1].closed {
			t.Fatal("expected ghost preview when dragging document tab outside main window")
		}
		state.tabDragPointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: -30, Y: 20, ScreenX: 70, ScreenY: 120,
		})
		if doc.inMainTab || state.fileWindows.window == nil {
			t.Fatal("releasing document tab outside main window should pop it into standalone window")
		}

		// Paint the detached note window and verify titlebar chip + dock-back button.
		docWin := host.windows[len(host.windows)-1]
		var c gfx.Canvas
		docWin.config.Paint(&c, gfx.Size{Width: 980, Height: 720})
		if _, ok := c.HitBounds(hitDocumentDetachedChip); !ok {
			t.Fatal("detached document window missing titlebar chip hit")
		}
		if _, ok := c.HitBounds(hitDocumentTitlebarDock); !ok {
			t.Fatal("detached document window missing titlebar dock-back hit")
		}
		if _, ok := c.HitBounds(hitDocumentTitlebarPin); !ok {
			t.Fatal("detached document window missing titlebar pin hit")
		}
		if _, dup := c.HitBounds(hitDocumentMoveToTab); dup {
			t.Fatal("detached document window should not render duplicate inner move-to-tab button")
		}

		// Drag titlebar chip back onto main window -> docks back into main window tab.
		docWin.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: hitDocumentDetachedChip, X: 40, Y: 18, ScreenX: 70, ScreenY: 120,
		})
		docWin.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: 300, Y: 40, ScreenX: 400, ScreenY: 140,
		})
		if !state.moduleWindows.foreign.active || state.moduleWindows.foreign.module != moduleDocuments {
			t.Fatal("main window should highlight drop strip when dragging document chip over it")
		}
		docWin.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: 300, Y: 40, ScreenX: 400, ScreenY: 140,
		})
		if !doc.inMainTab || state.activeSection != sectionDocument {
			t.Fatal("dropping document chip on main window should dock document back to main tab")
		}

		// Files also open directly in a standalone editor with untouched defaults.
		tmpFile := filepath.Join(t.TempDir(), "hello.txt")
		if err := os.WriteFile(tmpFile, []byte("hello motty"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, s1 := addConnectedTestSession(t, state, 201, "local", "127.0.0.1")
		s1.files = &sftpView{local: true, localOnly: true}
		state.openFileWindow(s1.files, tmpFile, true)
		host.until(t, func() bool {
			state.pumpFileWindows()
			return state.fileWindows.window != nil && len(state.fileWindows.order) == 1
		})
		opened := state.fileWindows.activeDocument()
		if opened == nil || opened.inMainTab {
			t.Fatal("with moduleModeWindow default, opened file should appear in standalone window")
		}
	})
}

func TestModuleWindowsEdgeCasesAndLifecycle(t *testing.T) {
	// 1. Headless fallback when OpenContentWindow == nil.
	t.Run("FallbackWithoutContentWindow", func(t *testing.T) {
		dir := testProfileDir(t)
		state := newTestState(t, Options{
			StatePath:      filepath.Join(dir, "state.json"),
			KnownHostsPath: filepath.Join(dir, "known_hosts"),
		})
		state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
		if state.moduleDefaultDetached(moduleSFTPWorkspace) {
			t.Fatal("moduleDefaultDetached must be false when OpenContentWindow is nil")
		}
		state.openPinnedSFTPTab()
		if state.sftpWorkspaceDetached() || state.activeSection != sectionSFTP {
			t.Fatal("SFTP workspace should fall back to main-window tab when OpenContentWindow is nil")
		}
	})

	// 2. Escape cancel, non-detachable panel, drop outside main window, context menus, close cascade.
	t.Run("CancelMenusAndCascadeClose", func(t *testing.T) {
		withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
			state, _, previews := newModuleWindowTestState(t, application)
			ws1, s1 := addConnectedTestSession(t, state, 301, "edge-host", "10.0.0.9")

			// Non-detachable panel (sidePanelHosts) cancels on PointerExit and never detaches.
			state.hostsPanel.open = true
			state.dockHandlePointer(gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
				Target: panelDockHandles[sidePanelHosts], X: 100, Y: 60, ScreenX: 200, ScreenY: 160,
			})
			state.dockHandlePointer(gfx.PointerEvent{
				Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
				X: -20, Y: 60, ScreenX: 80, ScreenY: 160,
			})
			state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerExit})
			if state.panelDockDrag.pressed {
				t.Fatal("non-detachable sidePanelHosts should cancel on PointerExit")
			}

			// Escape cancels an active panel drag-out and closes the ghost preview.
			state.openMonitor(ws1)
			state.dockHandlePointer(gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
				Target: panelDockHandles[sidePanelMonitor], X: 1200, Y: 60, ScreenX: 1300, ScreenY: 160,
			})
			state.dockHandlePointer(gfx.PointerEvent{
				Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
				X: 1520, Y: 60, ScreenX: 1620, ScreenY: 160,
			})
			if !state.cancelPanelDockDrag() {
				t.Fatal("expected cancelPanelDockDrag to report active cancellation")
			}
			if len(*previews) == 0 || !(*previews)[len(*previews)-1].closed {
				t.Fatal("cancelPanelDockDrag must close active ghost preview")
			}

			// Right-click panel dock menu -> hitPanelDockPopOut detaches the panel.
			state.panelDockMenu = panelDockMenu{open: true, panel: sidePanelMonitor}
			state.choosePanelDockMenu(hitPanelDockPopOut)
			if !state.sidePanelDetached(sidePanelMonitor) {
				t.Fatal("choosePanelDockMenu(hitPanelDockPopOut) should detach monitor panel")
			}

			// Dragging detached chip and releasing OUTSIDE main window keeps window detached.
			monNative := host.windows[len(host.windows)-1]
			monNative.config.OnPointer(gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
				Target: detachedPanelChipIDs[sidePanelMonitor], X: 40, Y: 18, ScreenX: 1600, ScreenY: 200,
			})
			monNative.config.OnPointer(gfx.PointerEvent{
				Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
				X: 100, Y: 100, ScreenX: 1700, ScreenY: 300,
			})
			if state.moduleWindows.foreign.active {
				t.Fatal("main window must not highlight while chip is outside main window bounds")
			}
			monNative.config.OnPointer(gfx.PointerEvent{
				Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
				X: 100, Y: 100, ScreenX: 1700, ScreenY: 300,
			})
			if !state.sidePanelDetached(sidePanelMonitor) {
				t.Fatal("releasing chip outside main window must keep monitor detached")
			}

			// Escape during chip drag cancels cleanly and clears main-window highlight.
			monNative.config.OnPointer(gfx.PointerEvent{
				Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
				Target: detachedPanelChipIDs[sidePanelMonitor], X: 40, Y: 18, ScreenX: 1600, ScreenY: 200,
			})
			monNative.config.OnPointer(gfx.PointerEvent{
				Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
				X: -1200, Y: 200, ScreenX: 200, ScreenY: 300,
			})
			if !state.moduleWindows.foreign.active {
				t.Fatal("expected foreignModuleDrag active while hovering main window")
			}
			monNative.config.OnKey(gfx.KeyEvent{Key: gfx.KeyEscape})
			if state.moduleWindows.foreign.active {
				t.Fatal("Escape during chip drag must clear foreignModuleDrag")
			}

			// Detach SFTP workspace and Files/Notes/AI panels, then verify State.Close closes all of them.
			state.detachSFTPWorkspaceAt(nil)
			state.showFilesPanel(s1)
			state.detachSidePanelAt(sidePanelFiles, nil)
			state.detachSidePanelAt(sidePanelNotes, nil)
			state.detachSidePanelAt(sidePanelAssistant, nil)
			if !state.sftpWorkspaceDetached() || !state.sidePanelDetached(sidePanelFiles) ||
				!state.sidePanelDetached(sidePanelNotes) || !state.sidePanelDetached(sidePanelAssistant) {
				t.Fatal("expected SFTP workspace and all 4 side panels detached before close cascade test")
			}
			state.Close()
			for _, w := range host.windows {
				if !w.done {
					t.Fatalf("detached window %q remained open after State.Close()", w.config.Title)
				}
			}
		})
	})
}

func TestDetachedModuleWindowsHeadlessLayoutAndVisualAudit(t *testing.T) {
	visualDir := os.Getenv("MOTTY_MODULE_VISUAL_DIR")
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		state.animationsOff = true
		ws1, s1 := addConnectedTestSession(t, state, 401, "prod-api-01", "192.168.10.21")
		state.notes.list = append(state.notes.list, savedNote{
			ID: "ops-1", Title: "Deploy Checklist", Body: "# Release\n1. Backup DB\n2. Rollout canary",
		})
		state.showFilesPanel(s1)
		state.openMonitor(ws1)
		// Populate live monitor stats so the visual audit inspects the single titlebar
		// with hoisted interval & pause controls directly above the monitor tabs.
		if s1.stats == nil {
			s1.stats = &remoteStatsView{}
		}
		s1.stats.state = remoteStatsReady
		s1.stats.panel.count = 1
		s1.stats.panel.interval = 2
		s1.stats.panel.sample = remotestats.Sample{
			CPUPercent:            4.5,
			MemoryUsedBytes:       1181116006,
			MemoryTotalBytes:      1932735283,
			ReceiveBytesPerSecond: 16998,
			SendBytesPerSecond:    491008,
			UptimeSeconds:         1290000,
			Cores: []remotestats.Core{
				{ID: "0", Percent: 4.0},
				{ID: "1", Percent: 5.0},
			},
		}
		state.formatMonitor(s1.stats)
		state.clickNotes(hitNotesPanel)
		state.setAIPanelOpen(true)

		// 1. Verify Settings -> General -> single compact Module window behavior row + modal dialog via headless.Session.
		state.setAIPanelOpen(false)
		state.openSettingsCategory(settingsGeneral)
		mainView, err := headless.Open(state.WindowConfig(app.Config{
			Title:     "Motty Settings",
			Width:     1280,
			Height:    900,
			Tree:      Tree(),
			Paint:     state.Paint,
			OnPointer: state.Pointer,
			OnKey:     state.Key,
			OnScroll:  state.Scroll,
			OnResize:  state.Resize,
		}), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open main: %v", err)
		}
		defer mainView.Close()
		scrollSettingsToRow(t, state, mainView, state.messages.ModuleWindows.Group)
		if err := mainView.Expect("text", state.messages.ModuleWindows.Group); err != nil {
			t.Fatalf("settings missing compact module row: %v", err)
		}
		if visualDir != "" {
			_ = os.MkdirAll(visualDir, 0o755)
			if err := mainView.Screenshot(filepath.Join(visualDir, "01-settings-module-windows.png")); err != nil {
				t.Logf("settings screenshot skipped: %v", err)
			}
		}
		// Open the Module window behavior modal dialog and capture screenshot.
		state.click(hitModuleWindowsSettingsOpen, true)
		mainView.Frame()
		if err := mainView.Expect("text", state.messages.ModuleWindows.SFTPWorkspace); err != nil {
			t.Fatalf("module windows dialog missing SFTP workspace: %v", err)
		}
		if visualDir != "" {
			if err := mainView.Screenshot(filepath.Join(visualDir, "01b-settings-module-dialog.png")); err != nil {
				t.Logf("settings modal screenshot skipped: %v", err)
			}
		}
		state.closeModal()
		state.setAIPanelOpen(true)

		// 2. Open detached SFTP Workspace and verify layout via headless.Session.
		state.setActiveSection(sectionTerminal)
		if !state.detachSFTPWorkspaceAt(nil) {
			t.Fatal("failed to detach SFTP workspace")
		}
		sftpCfg := state.sftpWorkspace.detachedConfig(1160, 740, nil)
		sftpView, err := headless.Open(sftpCfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached SFTP: %v", err)
		}
		defer sftpView.Close()
		sftpView.Frame()
		if err := sftpView.Expect("text", state.messages.SFTPWindow.Title); err != nil {
			t.Fatalf("detached SFTP window missing title: %v", err)
		}
		if visualDir != "" {
			if err := sftpView.Screenshot(filepath.Join(visualDir, "02-detached-sftp-workspace.png")); err != nil {
				t.Logf("sftp screenshot skipped: %v", err)
			}
		}
		// Clicking Dock-Back through the real desktop.Configure headless session must not recurse and must dock cleanly.
		if err := sftpView.ClickLabel(state.messages.ModuleWindows.DockBack); err != nil {
			t.Fatalf("headless click dock-back on detached SFTP failed: %v", err)
		}
		if state.sftpWorkspaceDetached() || state.activeSection != sectionSFTP {
			t.Fatal("headless click on detached SFTP dock-back button should dock back into main window")
		}

		// 3. Open detached Monitor, Notes, Files, and AI panels and verify via headless.Session.
		panelShots := map[sidePanel]string{
			sidePanelMonitor:   "03-detached-monitor.png",
			sidePanelNotes:     "04-detached-notes.png",
			sidePanelFiles:     "05-detached-files.png",
			sidePanelAssistant: "06-detached-ai-assistant.png",
		}
		for _, panel := range []sidePanel{sidePanelMonitor, sidePanelNotes, sidePanelFiles, sidePanelAssistant} {
			if !state.detachSidePanelAt(panel, nil) {
				t.Fatalf("failed to detach panel %d", panel)
			}
			w := state.detachedPanelFor(panel, state.activeSessionID)
			width, height := w.module.defaultSize()
			pView, err := headless.Open(w.config(width, height, nil), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatalf("headless.Open detached panel %d: %v", panel, err)
			}
			pView.Frame()
			if err := pView.Expect("text", state.moduleLabel(w.module)); err != nil {
				pView.Close()
				t.Fatalf("detached panel %d missing title %q: %v", panel, state.moduleLabel(w.module), err)
			}
			if visualDir != "" {
				if err := pView.Screenshot(filepath.Join(visualDir, panelShots[panel])); err != nil {
					t.Logf("panel %d screenshot skipped: %v", panel, err)
				}
			}
			pView.Close()
		}
		_ = host
	})
}

func TestModuleWindowsReviewRegressions(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		ws1, s1 := addConnectedTestSession(t, state, 501, "rev-host", "10.0.1.5")
		s1.stats = &remoteStatsView{state: remoteStatsReady}
		s1.stats.panel.count = 1
		s1.stats.panel.interval = 2
		state.openMonitor(ws1)
		state.showFilesPanel(s1)
		state.clickNotes(hitNotesPanel)
		state.setAIPanelOpen(true)

		for _, panel := range []sidePanel{sidePanelMonitor, sidePanelFiles, sidePanelNotes, sidePanelAssistant} {
			if !state.detachSidePanelAt(panel, nil) {
				t.Fatalf("failed to detach panel %d", panel)
			}
		}

		// B-2: Main-window modal must NOT freeze detached panels and detached Notes pointer must NOT write main s.notes.view.pointer.
		state.modal = modalNewHost
		state.notes.view.pointer = gfx.Point{X: 11, Y: 22}
		state.notes.view.pointerValid = false
		notesWin := state.moduleWindows.panels[sidePanelNotes]
		notesWin.bodyPointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 250, Y: 320})
		if state.notes.view.pointer.X != 11 || state.notes.view.pointer.Y != 22 || state.notes.view.pointerValid {
			t.Fatalf("detached notes pointer polluted main notes state: pointer=%v valid=%v", state.notes.view.pointer, state.notes.view.pointerValid)
		}
		monWin := state.detachedPanelFor(sidePanelMonitor, s1.ID)
		wasPaused := s1.stats.panel.paused
		monWin.click(hitMonitorPause)
		if s1.stats.panel.paused == wasPaused {
			t.Fatal("main-window modal must not block detached monitor click")
		}
		state.modal = modalNone

		// B-3 & AI scratch isolation: Painting detached Monitor/Files/AI must not hijack main-window scroll,
		// and painting the main window must not wipe detached AI panel geometry.
		var c gfx.Canvas
		monWin.paint(&c, gfx.Size{Width: 460, Height: 740})
		if _, handled := state.scrollMonitor(gfx.ScrollEvent{X: 100, Y: 200, DeltaY: 60}); handled {
			t.Fatal("main-window scrollMonitor must ignore detached monitorRect")
		}
		aiWin := state.moduleWindows.panels[sidePanelAssistant]
		c.Reset()
		aiWin.paint(&c, gfx.Size{Width: 480, Height: 760})
		aiRectBefore := state.ai.panel.rect
		if aiRectBefore.Width <= 0 || aiRectBefore.Height <= 0 {
			t.Fatalf("detached AI paint should record non-empty panel.rect, got %+v", aiRectBefore)
		}
		c.Reset()
		state.Paint(&c, gfx.Size{Width: 1400, Height: 900})
		if state.ai.panel.rect != aiRectBefore {
			t.Fatalf("main-window Paint cleared detached AI panel.rect: got %+v, want %+v", state.ai.panel.rect, aiRectBefore)
		}
		if _, handled := state.aiPanelScroll(gfx.ScrollEvent{X: 100, Y: 200, DeltaY: 40}); handled {
			t.Fatal("main-window aiPanelScroll must ignore detached assistant window")
		}

		// B-4: Direct d.click(hitDocumentTitlebarDock) must be a no-op (single dispatch owned by declareDetachedTitlebar).
		state.notes.list = append(state.notes.list, savedNote{ID: "rev-n1", Title: "Note", Body: "body"})
		state.setModuleWindowMode(moduleDocuments, moduleModeWindow)
		state.openNoteWindow("rev-n1")
		doc := state.fileWindows.documents["note:rev-n1"]
		if doc == nil || doc.inMainTab {
			t.Fatal("expected standalone document before B-4 guard check")
		}
		doc.click(hitDocumentTitlebarDock)
		if doc.inMainTab {
			t.Fatal("d.click(hitDocumentTitlebarDock) should not double-dispatch dock-back")
		}

		// B-5: withDetachedContext preserves explicit setActiveSection(sectionTerminal) and restores on panic.
		state.setActiveSection(sectionHosts)
		monWin.withDetachedContext(true, func() {
			state.setActiveSection(sectionTerminal)
		})
		if state.activeSection != sectionTerminal {
			t.Fatalf("explicit setActiveSection(sectionTerminal) was rolled back: got %v", state.activeSection)
		}
		state.setActiveSection(sectionHosts)
		func() {
			defer func() { _ = recover() }()
			monWin.withDetachedContext(true, func() {
				panic("simulated handler panic")
			})
		}()
		if state.activeSection != sectionHosts || state.moduleWindows.detachedInput {
			t.Fatalf("panic inside withDetachedContext leaked state: section=%v detachedInput=%v",
				state.activeSection, state.moduleWindows.detachedInput)
		}

		// Frame validation & off-screen clamping.
		if _, ok := validateModuleFrame(moduleMonitorPanel, gfx.Rect{X: float32(math.NaN()), Y: 0, Width: 500, Height: 600}); ok {
			t.Fatal("validateModuleFrame must reject NaN coordinates")
		}
		if _, ok := validateModuleFrame(moduleMonitorPanel, gfx.Rect{X: 0, Y: 0, Width: 100, Height: 600}); ok {
			t.Fatal("validateModuleFrame must reject widths below minSize")
		}
		if _, ok := validateModuleFrame(moduleMonitorPanel, gfx.Rect{X: 0, Y: 0, Width: 99999, Height: 600}); ok {
			t.Fatal("validateModuleFrame must reject absurdly large dimensions")
		}
		state.rememberModuleWindowFrame(moduleMonitorPanel, gfx.Rect{X: 12000, Y: 12000, Width: 500, Height: 700})
		_, _, origin := state.detachedWindowBounds(moduleMonitorPanel, nil)
		if origin == nil || origin.X > 1000 || origin.Y > 1000 {
			t.Fatalf("far off-screen saved origin should clamp near main window, got %+v", origin)
		}

		// Dragging panel header outside main window then returning INSIDE before release must NOT detach.
		state.dockSidePanelToMain(sidePanelMonitor, nil)
		state.setActiveSection(sectionTerminal)
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: panelDockHandles[sidePanelMonitor], X: 1200, Y: 60, ScreenX: 1300, ScreenY: 160,
		})
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: 1520, Y: 60, ScreenX: 1620, ScreenY: 160,
		})
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: 1200, Y: 60, ScreenX: 1300, ScreenY: 160,
		})
		if state.sidePanelDetached(sidePanelMonitor) {
			t.Fatal("releasing panel drag back inside main window must not detach")
		}

		// findDockTargetWindow ignores hidden owner and non-owning Group members.
		other, _, _ := newModuleWindowTestState(t, application)
		other.SetWindow(
			func() (gfx.Rect, bool) { return gfx.Rect{X: 2000, Y: 100, Width: 1400, Height: 900}, true },
			func() bool { return true },
		)
		group := &Group{members: []*State{state, other}}
		state.options.Group = group
		other.options.Group = group
		if got := findDockTargetWindow(state, gfx.Point{X: 2400, Y: 300}); got != nil {
			t.Fatal("findDockTargetWindow must not target a non-owning Group window")
		}
		state.SetWindow(
			func() (gfx.Rect, bool) { return gfx.Rect{X: 100, Y: 100, Width: 1400, Height: 900}, true },
			func() bool { return false },
		)
		if got := findDockTargetWindow(state, gfx.Point{X: 400, Y: 300}); got != nil {
			t.Fatal("findDockTargetWindow must ignore hidden/minimized owner window")
		}

		// requestDetachedClose re-entrancy must not overwrite pending allowClose.
		state.detachSFTPWorkspaceAt(nil)
		sftpWin := state.sftpWorkspace
		sftpWin.closeConfirm = true
		firstAllowCalled := false
		sftpWin.allowClose = func() { firstAllowCalled = true }
		sftpWin.requestDetachedClose(func() {})
		sftpWin.allowClose()
		if !firstAllowCalled {
			t.Fatal("re-entrant requestDetachedClose must not clobber existing allowClose")
		}
		_ = host
	})
}

func TestDetachedPanelsKeepInputAndDeferredActionsScoped(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		state.animationsOff = true
		ws1, s1 := addConnectedTestSession(t, state, 601, "scope-host", "10.0.2.5")
		state.setActiveSection(sectionTerminal)

		// A detached notes sidebar must not claim the main window's pointer or
		// wheel while the main window shows the terminal.
		state.notes.list = append(state.notes.list, savedNote{ID: "scope-n1", Title: "Scope", Body: "body"})
		state.clickNotes(hitNotesPanel)
		if !state.detachSidePanelAt(sidePanelNotes, nil) {
			t.Fatal("failed to detach notes sidebar")
		}
		notesWin := state.moduleWindows.panels[sidePanelNotes]
		if notesWin == nil {
			t.Fatal("detached notes window was not recorded")
		}
		var canvas gfx.Canvas
		notesWin.paint(&canvas, gfx.Size{Width: 420, Height: 640})
		sidebar := state.noteSidebarState()
		sidebar.content.view.pointer = gfx.Point{X: 17, Y: 29}
		sidebar.content.view.pointerValid = true
		sidebar.content.sourceBounds = gfx.Rect{X: 0, Y: 0, Width: 400, Height: 600}
		sidebar.bounds = gfx.Rect{X: 0, Y: 0, Width: 420, Height: 640}
		state.notes.view.pointer = gfx.Point{X: 5, Y: 7}
		state.notes.view.pointerValid = true
		if state.noteSidebarVisible() {
			t.Fatal("detached notes sidebar must not be visible in the main window")
		}
		state.notesPointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 60, Y: 80})
		if sidebar.content.view.pointer != (gfx.Point{X: 17, Y: 29}) || !sidebar.content.view.pointerValid {
			t.Fatalf("main-window pointer moved the detached notes sidebar: pointer=%v valid=%v",
				sidebar.content.view.pointer, sidebar.content.view.pointerValid)
		}
		if state.notes.view.pointer != (gfx.Point{X: 5, Y: 7}) || !state.notes.view.pointerValid {
			t.Fatalf("main-window pointer moved the hidden notes library: pointer=%v valid=%v",
				state.notes.view.pointer, state.notes.view.pointerValid)
		}
		if result := state.notesScroll(gfx.ScrollEvent{X: 60, Y: 80, DeltaY: 40}); result.Handled {
			t.Fatal("main-window wheel was handled by the detached notes sidebar")
		}
		if result := notesWin.bodyPointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 33, Y: 44}); !result.Repaint {
			t.Fatal("detached notes window did not accept its own pointer move")
		}
		if sidebar.content.view.pointer != (gfx.Point{X: 33, Y: 44}) || !sidebar.content.view.pointerValid {
			t.Fatalf("detached notes pointer = %v valid=%v, want (33,44) true",
				sidebar.content.view.pointer, sidebar.content.view.pointerValid)
		}
		state.setActiveSection(sectionNotes)
		if !state.notesVisible() {
			t.Fatal("main notes library must stay interactive while the sidebar is detached")
		}
		state.setActiveSection(sectionTerminal)

		// A detached monitor titlebar menu choice must still run as the detached
		// window's action when the main window is on another section with a modal open.
		s1.stats = &remoteStatsView{state: remoteStatsReady}
		s1.stats.panel.count = 1
		s1.stats.panel.interval = 2
		s1.stats.panel.paused = true
		state.openMonitor(ws1)
		if !state.detachSidePanelAt(sidePanelMonitor, nil) {
			t.Fatal("failed to detach monitor panel")
		}
		monWin := state.detachedPanelFor(sidePanelMonitor, s1.ID)
		if monWin == nil {
			t.Fatal("detached monitor window was not recorded")
		}
		width, height := monWin.module.defaultSize()
		monView, err := headless.Open(monWin.config(width, height, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached monitor: %v", err)
		}
		defer monView.Close()
		if err := monView.Frame(); err != nil {
			t.Fatal(err)
		}
		monWin.click(hitMonitorInterval)
		if err := monView.Frame(); err != nil {
			t.Fatal(err)
		}
		state.setActiveSection(sectionHosts)
		state.modal = modalNewHost
		intervalRow, ok := snapshotMenuHit(monView, state.messages.Monitor.IntervalLabels[0])
		if !ok || intervalRow.Disabled {
			t.Fatal("monitor interval menu has no enabled 1 second row")
		}
		if err := monView.Click(intervalRow.Bounds.X+intervalRow.Bounds.Width/2, intervalRow.Bounds.Y+intervalRow.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if s1.stats.panel.interval != 1 {
			t.Fatalf("monitor interval = %d, want 1 after choosing the detached titlebar menu", s1.stats.panel.interval)
		}
		if state.modal != modalNewHost {
			t.Fatalf("monitor menu choice changed the main modal: got %v, want modalNewHost", state.modal)
		}
		if state.activeSection != sectionHosts {
			t.Fatalf("monitor menu choice changed main section: got %v, want sectionHosts", state.activeSection)
		}
		state.modal = modalNone
		state.setActiveSection(sectionTerminal)

		// The detached files panel menu anchors at its own window's pointer and
		// its rows run as the detached window's action while the main window is elsewhere.
		s1.files = &sftpView{}
		state.showFilesPanel(s1)
		if !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("failed to detach files panel")
		}
		filesWin := state.detachedPanelFor(sidePanelFiles, s1.ID)
		if filesWin == nil {
			t.Fatal("detached files window was not recorded")
		}
		state.terminalMenu.pointer = gfx.Point{X: 1, Y: 2}
		filesWin.bodyPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
			Target: hitSFTPListBackground, X: 123, Y: 234,
		})
		if !state.sftpMenu.open {
			t.Fatal("secondary press in detached files panel did not open its menu")
		}
		if state.sftpMenu.at != (gfx.Point{X: 123, Y: 234}) {
			t.Fatalf("detached files menu anchor = %v, want the pressed point (123,234)", state.sftpMenu.at)
		}
		filesWidth, filesHeight := filesWin.module.defaultSize()
		filesView, err := headless.Open(filesWin.config(filesWidth, filesHeight, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached files: %v", err)
		}
		defer filesView.Close()
		if err := filesView.Frame(); err != nil {
			t.Fatal(err)
		}
		folderRow, ok := snapshotMenuHit(filesView, state.messages.SFTPNewDirectory)
		if !ok || folderRow.Disabled {
			t.Fatal("detached files menu has no enabled new folder row")
		}
		state.setActiveSection(sectionHosts)
		state.modal = modalNewHost
		if err := filesView.Click(folderRow.Bounds.X+folderRow.Bounds.Width/2, folderRow.Bounds.Y+folderRow.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if s1.files.dialog != sftpDialogCreateDirectory {
			t.Fatalf("detached files menu action did not open the new folder dialog: dialog=%v", s1.files.dialog)
		}
		if state.modal != modalNewHost {
			t.Fatalf("files menu choice changed the main modal: got %v, want modalNewHost", state.modal)
		}
		if state.activeSection != sectionHosts {
			t.Fatalf("files menu choice changed main section: got %v, want sectionHosts", state.activeSection)
		}
		state.modal = modalNone
		_ = host
	})
}

func TestDetachedFilesSelectAllFromListBackground(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, _ *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		t.Cleanup(state.Close)
		_, session := addConnectedTestSession(t, state, 608, "files-host", "10.0.2.8")

		dir := t.TempDir()
		for _, name := range []string{"alpha.txt", "beta.txt", "gamma.txt"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		session.files = &sftpView{local: true, localOnly: true}
		if err := state.listLocal(session.files, dir); err != nil {
			t.Fatal(err)
		}
		state.showFilesPanel(session)
		if !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("failed to detach files panel")
		}
		filesWin := state.detachedPanelFor(sidePanelFiles, session.ID)
		if filesWin == nil {
			t.Fatal("detached files window was not recorded")
		}

		width, height := filesWin.module.defaultSize()
		view, err := headless.Open(filesWin.config(width, height, nil), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open detached files: %v", err)
		}
		defer view.Close()
		if err := view.Frame(); err != nil {
			t.Fatal(err)
		}
		background, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSFTPListBackground)
		if !ok {
			t.Fatal("detached file list background is not painted")
		}
		x := background.Bounds.X + background.Bounds.Width/2
		y := background.Bounds.Y + background.Bounds.Height - 2
		if err := view.Driver().Click(x, y); err != nil {
			t.Fatal(err)
		}
		if focused := view.Snapshot().Focused; focused != hitSFTPListBackground {
			t.Fatalf("clicking detached list blank space focused %v, want list background", focused)
		}
		if handled, err := view.Driver().ShortcutChord(keymap.Primary, 'a'); !handled || err != nil {
			t.Fatalf("Primary+A from detached list background: handled=%v err=%v", handled, err)
		}
		folder := session.files.active()
		if got, want := folder.selection.Len(), len(folder.shownRows()); got != want {
			t.Fatalf("Primary+A from detached list background selected %d of %d rows", got, want)
		}
	})
}

// scrollSettingsToRow scrolls the settings page until a row of that name is in
// its view, wherever the page's sections put it.
func scrollSettingsToRow(t *testing.T, state *State, view *headless.Session, label string) {
	t.Helper()
	for offset := float32(0); offset < 6000; offset += 200 {
		state.settingsScroll = offset
		state.settings.pageMotion = gfx.Motion{}
		view.Frame()
		page := state.settings.declared.scroll.Rect()
		for _, text := range view.Snapshot().Texts {
			if text.Value == label && text.Bounds.Y >= page.Y && text.Bounds.Y+text.Bounds.Height <= page.Y+page.Height {
				return
			}
		}
	}
	t.Fatalf("the page paints no %q", label)
}

func TestSFTPDetachedHidesTopTabAndOpensLocalOnEmptyEntry(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		viewport := gfx.Size{Width: 1280, Height: 800}
		paintMain := func() *gfx.Canvas {
			var canvas gfx.Canvas
			state.Paint(&canvas, viewport)
			return &canvas
		}

		// 1. Default-shown top tab + Window mode: top tab stays visible as an entry
		// while detached window is closed; clicking it opens the detached window with
		// Local on the left and immediately hides the main-window top tab in both
		// horizontal and vertical tab orientations.
		state.sftpPinnedTab = true
		state.setModuleWindowMode(moduleSFTPWorkspace, moduleModeWindow)
		state.chrome.geometry.valid = false
		if !state.pinnedSFTPTabVisible() {
			t.Fatal("default-shown pinned SFTP tab should be visible before detaching")
		}
		if _, ok := paintMain().HitBounds(hitPinnedSFTP); !ok {
			t.Fatal("hitPinnedSFTP should be painted before detached window opens")
		}

		state.Click(hitPinnedSFTP)
		if !state.sftpWorkspaceDetached() {
			t.Fatal("clicking pinned SFTP tab in moduleModeWindow did not open detached window")
		}
		if state.pinnedSFTPTabVisible() {
			t.Fatal("pinnedSFTPTabVisible() must be false while detached window is open")
		}
		for _, orient := range []tabOrientation{tabsHorizontal, tabsVertical} {
			state.setTabOrientation(orient)
			if _, ok := paintMain().HitBounds(hitPinnedSFTP); ok {
				t.Fatalf("orientation %v: hitPinnedSFTP still painted while detached window is open", orient)
			}
		}
		state.setTabOrientation(tabsHorizontal)
		w := state.sftpWorkspace
		if len(w.panes[0].tabs) != 1 || !w.panes[0].tabs[0].isLocal() || len(w.panes[1].tabs) != 0 {
			t.Fatalf("first detached open should have Local on left + empty right; got left=%d right=%d",
				len(w.panes[0].tabs), len(w.panes[1].tabs))
		}

		// Ctrl+Tab skips the hidden top-bar SFTP tab while detached.
		ws1, s1 := addConnectedTestSession(t, state, 501, "prod-a", "10.0.1.1")
		s1.conn = &fakeConn{}
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		state.setActiveSection(sectionTerminal)
		if state.cycleWindowTabs(1) && state.activeSection == sectionSFTP {
			t.Fatal("cycleWindowTabs entered sectionSFTP while detached window was open")
		}

		// Docking back restores the top-bar tab and switches main window to sectionSFTP.
		state.dockSFTPWorkspaceToMain(true)
		if state.sftpWorkspaceDetached() || !state.pinnedSFTPTabVisible() || state.activeSection != sectionSFTP {
			t.Fatalf("after docking back: detached=%v visible=%v section=%v",
				state.sftpWorkspaceDetached(), state.pinnedSFTPTabVisible(), state.activeSection)
		}
		if _, ok := paintMain().HitBounds(hitPinnedSFTP); !ok {
			t.Fatal("hitPinnedSFTP missing after docking SFTP workspace back to main")
		}

		// Closing all sub-tabs in main window leaves workspace empty, and re-entering
		// from either terminal or host card in window mode opens Local on the left +
		// target host on the right inside a detached window without occupying top bar.
		state.sftpPinnedTab = false
		state.closeAllSFTPTabs()
		if state.pinnedSFTPCount() != 0 || state.pinnedSFTPTabVisible() {
			t.Fatalf("after closeAllSFTPTabs: count=%d visible=%v", state.pinnedSFTPCount(), state.pinnedSFTPTabVisible())
		}

		state.openSFTPWindow(s1)
		if !state.sftpWorkspaceDetached() {
			t.Fatal("openSFTPWindow in moduleModeWindow did not open detached window")
		}
		if state.pinnedSFTPTabVisible() || state.activeSection == sectionSFTP {
			t.Fatalf("openSFTPWindow in window mode occupied main top bar: visible=%v section=%v",
				state.pinnedSFTPTabVisible(), state.activeSection)
		}
		if len(w.panes[0].tabs) != 1 || !w.panes[0].tabs[0].isLocal() ||
			len(w.panes[1].tabs) != 1 || w.panes[1].tabs[0].sourceSessionID != s1.ID {
			t.Fatalf("re-entering empty workspace via terminal should open Local(L)+Session(R); got left=%d right=%d",
				len(w.panes[0].tabs), len(w.panes[1].tabs))
		}

		// Closing the detached window directly keeps top bar hidden when default-shown is off
		// and workspace was never revealed in main window.
		win := host.windows[len(host.windows)-1]
		win.Close()
		if state.sftpWorkspaceDetached() || state.pinnedSFTPTabVisible() {
			t.Fatalf("after closing detached window: detached=%v visible=%v", state.sftpWorkspaceDetached(), state.pinnedSFTPTabVisible())
		}

		// Remove left Local tab while keeping right remote tab (user chose remote-only layout).
		// Opening a second host via host card must respect window mode AND must NOT force Local back.
		w.removePaneTab(w.panes[0].tabs[0], false)
		hostB := Host{ID: 502, CatalogID: "h-502", Label: "prod-b", Protocol: protocolSSH, Address: "10.0.1.2", Port: 22, User: "root"}
		state.hosts = append(state.hosts, hostB)
		state.options.Dial = func(sshconn.Config) Connection { return &fakeConn{} }
		state.openHostSFTPWindow(hostB)
		if !state.sftpWorkspaceDetached() {
			t.Fatal("openHostSFTPWindow in moduleModeWindow did not open detached window")
		}
		if state.pinnedSFTPTabVisible() || state.activeSection == sectionSFTP {
			t.Fatalf("openHostSFTPWindow in window mode occupied main top bar: visible=%v section=%v",
				state.pinnedSFTPTabVisible(), state.activeSection)
		}
		if len(w.panes[0].tabs) != 1 || w.panes[0].tabs[0].hostID != hostB.ID || w.panes[0].tabs[0].isLocal() {
			t.Fatalf("non-empty remote layout should not force Local back; left tabs=%d hostID=%d",
				len(w.panes[0].tabs), w.panes[0].tabs[0].hostID)
		}

		// Active transfer confirmation during app close keeps detached window active
		// instead of switching the main window to a blank sectionSFTP.
		w.panes[0].tabs[0].view.extracting = true
		state.setActiveSection(sectionTerminal)
		if !state.confirmSFTPWindows(func() {}) {
			t.Fatal("confirmSFTPWindows should block close while detached tab has active work")
		}
		if state.activeSection != sectionTerminal || !w.closeConfirm {
			t.Fatalf("confirmSFTPWindows while detached changed main section=%v closeConfirm=%v", state.activeSection, w.closeConfirm)
		}
		w.clearCloseConfirm()
		w.panes[0].tabs[0].view.extracting = false

		// Closing every sub-tab and re-entering via host card opens Local on left + host on right.
		for _, tab := range w.allTabs() {
			w.removePaneTab(tab, false)
		}
		// Closing an empty detached window does not prompt for confirmation.
		emptyAllowCalled := false
		w.requestDetachedClose(func() { emptyAllowCalled = true })
		if !emptyAllowCalled || w.closeConfirm {
			t.Fatalf("empty detached window should close without confirmation: allow=%v confirm=%v", emptyAllowCalled, w.closeConfirm)
		}

		state.openHostSFTPWindow(hostB)
		if len(w.panes[0].tabs) != 1 || !w.panes[0].tabs[0].isLocal() ||
			len(w.panes[1].tabs) != 1 || w.panes[1].tabs[0].hostID != hostB.ID {
			t.Fatalf("empty re-entry via host card should open Local(L)+Host(R); got left=%d right=%d",
				len(w.panes[0].tabs), len(w.panes[1].tabs))
		}

		// Closing a non-empty detached window via its close button prompts for
		// confirmation; canceling preserves tabs, confirming closes all tabs and allows close.
		nonEmptyAllow := false
		w.requestDetachedClose(func() { nonEmptyAllow = true })
		if !w.closeConfirm || nonEmptyAllow {
			t.Fatalf("non-empty detached close must ask for confirmation: confirm=%v allow=%v", w.closeConfirm, nonEmptyAllow)
		}
		if w.closeConfirmTitle != state.messages.SFTPWindow.CloseWindowTitle {
			t.Fatalf("detached close confirm title = %q, want %q", w.closeConfirmTitle, state.messages.SFTPWindow.CloseWindowTitle)
		}
		w.click(hitSFTPWindowCloseCancel)
		if w.closeConfirm || w.totalTabCount() != 2 {
			t.Fatalf("canceling detached close should preserve tabs: confirm=%v count=%d", w.closeConfirm, w.totalTabCount())
		}
		w.fileProperties.open = true
		w.sudoSFTPOpen = true
		w.requestDetachedClose(func() { nonEmptyAllow = true })
		w.click(hitSFTPWindowCloseConfirm)
		if w.closeConfirm || !nonEmptyAllow || w.totalTabCount() != 0 || w.fileProperties.open || w.sudoSFTPOpen {
			t.Fatalf("confirming detached close should close all tabs and workspace dialogs: confirm=%v allow=%v count=%d props=%v sudo=%v",
				w.closeConfirm, nonEmptyAllow, w.totalTabCount(), w.fileProperties.open, w.sudoSFTPOpen)
		}
	})
}

func TestPerSessionDetachedMonitorAndFilesWindows(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, _ := newModuleWindowTestState(t, application)
		ws1, _ := addConnectedTestSession(t, state, 701, "prod-web-01", "10.0.1.1")
		ws2, _ := addConnectedTestSession(t, state, 702, "prod-db-02", "10.0.1.2")
		s1, ok1 := state.sessionByIDPointer(701)
		s2, ok2 := state.sessionByIDPointer(702)
		if !ok1 || !ok2 {
			t.Fatal("failed to resolve test sessions")
		}

		s1.conn = &fakeConn{}
		s1.term = newTerminal(80, 24)
		s1.term.live = true
		s1.stats = &remoteStatsView{state: remoteStatsReady}
		s1.stats.panel.count = 1
		s1.stats.panel.interval = 2
		s1.stats.panel.paused = false
		s1.files = &sftpView{}

		s2.conn = &fakeConn{}
		s2.term = newTerminal(80, 24)
		s2.term.live = true
		s2.stats = &remoteStatsView{state: remoteStatsReady}
		s2.stats.panel.count = 1
		s2.stats.panel.interval = 5
		s2.stats.panel.paused = false
		s2.files = &sftpView{}

		// Open Monitor & Files on both workspaces.
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		state.openMonitor(ws1)
		state.showFilesPanel(s1)

		state.deck.ActivateWorkspace(ws2)
		state.syncActiveSession()
		state.openMonitor(ws2)
		state.showFilesPanel(s2)

		// 1. Detach Monitor & Files on s1 only: s1's dock frees space while s2 stays docked in main window!
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		if !state.detachSidePanelAt(sidePanelMonitor, nil) || !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("failed to detach s1 monitor/files")
		}
		mon1 := state.detachedPanelFor(sidePanelMonitor, s1.ID)
		files1 := state.detachedPanelFor(sidePanelFiles, s1.ID)
		if mon1 == nil || files1 == nil {
			t.Fatal("missing detached monitor/files windows for s1")
		}
		if mon1.subtitle() != "prod-web-01" || files1.subtitle() != "prod-web-01" {
			t.Fatalf("s1 subtitles = (%q, %q), want prod-web-01", mon1.subtitle(), files1.subtitle())
		}
		if state.workspaceDockPlan(ws1, state.viewport).docked(sidePanelMonitor) {
			t.Fatal("ws1 should free Monitor dock space while s1 Monitor is detached")
		}
		if !state.workspaceDockPlan(ws2, state.viewport).docked(sidePanelMonitor) {
			t.Fatal("ws2 must keep its own docked Monitor while only s1 Monitor is detached")
		}
		if !state.workspaceDockPlan(ws2, state.viewport).docked(sidePanelFiles) {
			t.Fatal("ws2 must keep its own docked Files panel while only s1 Files is detached")
		}

		// 2. Switch to ws2 and detach s2's Monitor & Files too -> 4 independent windows coexist!
		state.deck.ActivateWorkspace(ws2)
		state.syncActiveSession()
		if !state.detachSidePanelAt(sidePanelMonitor, nil) || !state.detachSidePanelAt(sidePanelFiles, nil) {
			t.Fatal("failed to detach s2 monitor/files")
		}
		mon2 := state.detachedPanelFor(sidePanelMonitor, s2.ID)
		files2 := state.detachedPanelFor(sidePanelFiles, s2.ID)
		if mon2 == nil || files2 == nil || mon2 == mon1 || files2 == files1 {
			t.Fatal("s2 must get its own independent detached Monitor and Files windows")
		}
		if mon1.subtitle() != "prod-web-01" || mon2.subtitle() != "prod-db-02" {
			t.Fatalf("subtitles drifted: mon1=%q mon2=%q", mon1.subtitle(), mon2.subtitle())
		}

		// 3. Clicking pause in s1's detached Monitor while ws2 is active mutates ONLY s1, NOT s2!
		mon1.click(hitMonitorPause)
		if !s1.stats.panel.paused {
			t.Fatal("clicking pause on s1 detached monitor did not pause s1")
		}
		if s2.stats.panel.paused {
			t.Fatal("clicking pause on s1 detached monitor polluted s2!")
		}
		if state.activeSessionID != s2.ID {
			t.Fatalf("clicking s1 detached monitor changed activeSessionID to %d, want %d", state.activeSessionID, s2.ID)
		}

		// 4. Opening interval menu on s1's Monitor does NOT paint on s2's Monitor.
		mon1.click(hitMonitorInterval)
		if !state.monitorMenu || state.monitorMenuSession != s1.ID {
			t.Fatalf("monitorMenu open=%v session=%d, want true/%d", state.monitorMenu, state.monitorMenuSession, s1.ID)
		}
		var c2 gfx.Canvas
		mon2.paint(&c2, gfx.Size{Width: 460, Height: 740})
		if _, leaked := c2.HitBounds(hitMonitorEvery1); leaked {
			t.Fatal("s1's monitor interval menu leaked into s2's detached monitor window")
		}
		// 4b. Regression: each detached monitor owns its own interval menu;
		// clicking the interval on s2 opens s2's menu instead of closing s1's,
		// and a key in s2 neither closes s1's menu nor gets swallowed by it.
		mon2.click(hitMonitorInterval)
		if !state.monitorMenu || state.monitorMenuSession != s2.ID {
			t.Fatalf("clicking interval on s2 while s1 menu open = %v/%d, want true/%d", state.monitorMenu, state.monitorMenuSession, s2.ID)
		}
		state.monitorMenu = true
		state.monitorMenuSession = s1.ID
		if res := mon2.bodyKey(gfx.KeyEvent{Key: gfx.KeyEscape}); res.Handled || !state.monitorMenu || state.monitorMenuSession != s1.ID {
			t.Fatalf("key in s2 closed or swallowed s1's monitor menu: handled=%v menu=%v session=%d", res.Handled, state.monitorMenu, state.monitorMenuSession)
		}
		state.monitorMenu = false

		// 5. Clicking hitRemoteStats / hitSFTPOpen on ws2 raises s2's detached window instead of closing it!
		var mon2Native, files2Native *remoteNativeWindow
		for _, nw := range host.windows {
			if nw.done {
				continue
			}
			switch nw.config.Title {
			case state.moduleLabel(moduleMonitorPanel) + " · prod-db-02":
				mon2Native = nw
			case state.moduleLabel(moduleFilesPanel) + " · prod-db-02":
				files2Native = nw
			}
		}
		if mon2Native == nil || files2Native == nil {
			t.Fatal("missing s2 native monitor/files windows with per-session title")
		}
		showsBefore := mon2Native.shows
		state.click(hitRemoteStats, true)
		if !state.sidePanelDetachedForSession(sidePanelMonitor, s2.ID) || mon2Native.shows != showsBefore+1 {
			t.Fatalf("clicking hitRemoteStats with detached monitor should raise it (detached=%v shows=%d->%d)",
				state.sidePanelDetachedForSession(sidePanelMonitor, s2.ID), showsBefore, mon2Native.shows)
		}
		fileShowsBefore := files2Native.shows
		state.click(hitSFTPOpen, true)
		if !state.sidePanelDetachedForSession(sidePanelFiles, s2.ID) || files2Native.shows != fileShowsBefore+1 {
			t.Fatalf("clicking hitSFTPOpen with detached files window should raise it (detached=%v shows=%d->%d)",
				state.sidePanelDetachedForSession(sidePanelFiles, s2.ID), fileShowsBefore, files2Native.shows)
		}

		// 6. Docking s1's detached Monitor back while ws2 is active switches to ws1 and docks Monitor on the dropped edge!
		left := components.DockLeft
		state.dockDetachedPanelWindow(mon1, &left)
		if state.sidePanelDetachedForSession(sidePanelMonitor, s1.ID) {
			t.Fatal("s1 monitor should be docked back")
		}
		if !state.sidePanelDetachedForSession(sidePanelMonitor, s2.ID) {
			t.Fatal("docking s1 monitor must leave s2 monitor detached")
		}
		if state.activeSessionID != s1.ID || state.deck.ActiveWorkspace() != ws1 {
			t.Fatalf("docking s1 monitor back should activate s1/ws1; got session=%d ws=%v", state.activeSessionID, state.deck.ActiveWorkspace())
		}
		if state.panelEdge(sidePanelMonitor) != components.DockLeft {
			t.Fatalf("dock edge = %v, want DockLeft", state.panelEdge(sidePanelMonitor))
		}

		// 7. Regression: opening SFTP context menu or SFTP dialog in s1's detached Files window
		// must survive main-window repaints on s2 and must not block main-window scrolling.
		state.deck.ActivateWorkspace(ws2)
		state.syncActiveSession()
		s1.files.dialog = sftpDialogCreateDirectory
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		if state.sftpFileDialogOpen() {
			t.Fatal("detached Files dialog on s1 must not report sftpFileDialogOpen() for the main window")
		}
		s1.files.dialog = sftpDialogNone
		state.deck.ActivateWorkspace(ws2)
		state.syncActiveSession()

		state.sftpMenu = sftpMenu{open: true, session: s1.ID, at: gfx.Point{X: 80, Y: 90}}
		var mainCanvas gfx.Canvas
		state.Paint(&mainCanvas, state.viewport)
		if !state.sftpMenu.open || state.sftpMenu.session != s1.ID {
			t.Fatal("main window Paint on ws2 must not clear s1 detached Files context menu")
		}
		var files2Canvas gfx.Canvas
		files2.paint(&files2Canvas, gfx.Size{Width: 460, Height: 740})
		if !state.sftpMenu.open || state.sftpMenu.session != s1.ID {
			t.Fatal("painting s2 detached Files window must not clear s1 detached Files context menu")
		}
		state.sftpMenu.open = false

		// 8. Regression: Monitor Process Details opened from s2's detached Monitor must not
		// block main-window keyboard/shortcuts while s1 is active, and must still handle
		// Escape inside s2's detached Monitor window.
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		state.remote.session = s2.ID
		state.remote.processDetails.open = true
		state.remote.processDetails.fromMonitor = true
		if state.monitorProcessDetailsOpen() {
			t.Fatal("detached Monitor Process Details on s2 must not report open on the main window")
		}
		if _, handled := state.remoteProcessDetailsKey(gfx.KeyEvent{Key: gfx.KeyEscape}); handled {
			t.Fatal("main-window key routing must not swallow keys for s2's detached Monitor Process Details")
		}
		if res := mon2.bodyKey(gfx.KeyEvent{Key: gfx.KeyEscape}); !res.Handled || state.remote.processDetails.open {
			t.Fatalf("Escape in s2's detached Monitor must close its Process Details (handled=%v open=%v)", res.Handled, state.remote.processDetails.open)
		}

		// 9. Regression: pressing Escape in s1's detached Files window while ws2 has a docked Files
		// panel closes ONLY s1's detached Files window and preserves ws2's docked Files panel.
		state.dockDetachedPanelWindow(files2, nil) // ws2 active & docked Files open
		if !state.filesPanelShown() || state.sidePanelDetachedForSession(sidePanelFiles, s2.ID) {
			t.Fatal("expected ws2 Files panel to be docked in main window")
		}
		files1.bodyKey(gfx.KeyEvent{Key: gfx.KeyEscape})
		if state.sidePanelDetachedForSession(sidePanelFiles, s1.ID) {
			t.Fatal("Escape in s1 detached Files window should close s1 detached Files window")
		}
		if !state.filesPanelShown() {
			t.Fatal("Escape in s1 detached Files window must not close ws2's docked Files panel")
		}
		// Re-detach s1 Files for step 10+ checks and refresh handle.
		state.detachSidePanelForSessionAt(sidePanelFiles, s1.ID, nil)
		files1 = state.detachedPanelFor(sidePanelFiles, s1.ID)
		if files1 == nil {
			t.Fatal("failed to re-detach s1 Files window")
		}

		// 10. Regression: file drop over s1 detached Files titlebar must not leak to main-window terminalDrop.
		state.terminalDrop = terminalDrop{}
		files1.fileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: 20, Y: 10})
		if state.terminalDrop.session != 0 {
			t.Fatalf("detached Files drag over titlebar leaked to main terminalDrop: %+v", state.terminalDrop)
		}

		// 11. Regression (P1): Painting detached Monitor & Files windows for s1 while ws2 is active
		// with docked Monitor/Files must execute draw callbacks inside s1's detached context without
		// clobbering main-window monitorRect / contextPanelMode / chrome.sftpPanel.
		state.deck.ActivateWorkspace(ws2)
		state.syncActiveSession()
		s2.files.path = "/srv/s2"
		s1.files.path = "/srv/s1"
		var mainPaint gfx.Canvas
		state.Paint(&mainPaint, state.viewport)
		savedMainMonitorRect := state.monitorRect
		savedMainContextMode := state.contextPanelMode
		savedMainSFTPView := state.chrome.sftpPanel.view

		var files1Paint gfx.Canvas
		files1.paint(&files1Paint, gfx.Size{Width: 460, Height: 740})
		if state.contextPanelMode != savedMainContextMode {
			t.Fatalf("detached Files paint clobbered main contextPanelMode: got %v, want %v", state.contextPanelMode, savedMainContextMode)
		}
		if state.chrome.sftpPanel.view != savedMainSFTPView {
			t.Fatal("detached Files paint clobbered main chrome.sftpPanel.view")
		}
		if files1.sftpPanel.view.Value() != s1.files {
			t.Fatal("detached Files paint did not record s1's view into files1.sftpPanel scratch")
		}

		var mon2Paint gfx.Canvas
		mon2.paint(&mon2Paint, gfx.Size{Width: 460, Height: 740})
		if state.monitorRect != savedMainMonitorRect {
			t.Fatalf("detached Monitor paint clobbered main monitorRect: got %+v, want %+v", state.monitorRect, savedMainMonitorRect)
		}
		if mon2.bodyRect.Height <= 0 {
			t.Fatalf("detached Monitor paint did not record bodyRect: %+v", mon2.bodyRect)
		}

		// 12. Regression: closeMonitor on ws1 must not clear s2's open monitorMenu or process details.
		state.deck.ActivateWorkspace(ws1)
		state.syncActiveSession()
		state.monitorMenu = true
		state.monitorMenuSession = s2.ID
		state.remote.session = s2.ID
		state.remote.processDetails.open = true
		state.remote.processDetails.fromMonitor = true
		state.closeMonitor()
		if !state.monitorMenu || state.monitorMenuSession != s2.ID {
			t.Fatal("closeMonitor on s1 must not dismiss s2's monitorMenu")
		}
		if !state.remote.processDetails.open {
			t.Fatal("closeMonitor on s1 must not dismiss s2's monitor process details")
		}
		state.monitorMenu = false
		state.closeRemoteProcessDetails()

		// 12b. Regression: a Files context menu of a docked panel closes when
		// the main window switches to another session; only a detached Files
		// window keeps its menu open across the switch.
		state.sftpMenu = sftpMenu{open: true, session: s2.ID, at: gfx.Point{X: 80, Y: 90}}
		var switchedCanvas gfx.Canvas
		state.Paint(&switchedCanvas, state.viewport)
		if state.sftpMenu.open {
			t.Fatal("SFTP menu of a docked Files panel stayed open after the main window switched sessions")
		}

		// 13. Closing s2's session closes s2's detached Monitor & Files windows, leaving s1's detached Files window alive!
		state.detachSidePanelForSessionAt(sidePanelFiles, s2.ID, nil)
		state.closeSession(s2.ID)
		if state.sidePanelDetachedForSession(sidePanelMonitor, s2.ID) || state.sidePanelDetachedForSession(sidePanelFiles, s2.ID) {
			t.Fatal("closing s2 must close all detached panels bound to s2")
		}
		if !state.sidePanelDetachedForSession(sidePanelFiles, s1.ID) {
			t.Fatal("closing s2 must keep s1's detached Files window open")
		}

		// 14. Regression: closeTerminalOnlyPanels closes detached windows and clears background MonitorOpen/stats.
		state.openMonitor(ws1)
		state.detachSidePanelForSessionAt(sidePanelMonitor, s1.ID, nil)
		state.closeTerminalOnlyPanels()
		if state.sidePanelDetachedForSession(sidePanelMonitor, s1.ID) || state.sidePanelDetachedForSession(sidePanelFiles, s1.ID) {
			t.Fatal("closeTerminalOnlyPanels must close all per-session detached windows")
		}
		if ctx, ok := state.deck.Context(ws1); ok && (ctx.MonitorOpen || ctx.Open) {
			t.Fatalf("closeTerminalOnlyPanels left ws1 context flags open: MonitorOpen=%v Open=%v", ctx.MonitorOpen, ctx.Open)
		}
		if s1.stats != nil {
			t.Fatal("closeTerminalOnlyPanels must stop remote stats for closed detached Monitor")
		}
	})
}
