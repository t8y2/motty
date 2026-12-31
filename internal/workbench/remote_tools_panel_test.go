package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
)

func TestRemoteToolsDefaultSeparateWindowAndLegacyConfig(t *testing.T) {
	t.Run("DefaultOpensSeparateWindows", func(t *testing.T) {
		withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
			state, _, fake, _ := liveSession(t)
			server := &remoteServer{}
			fake.runCommand = server.run
			useTestApplication(state, application)
			source, _ := state.sessionByIDPointer(state.activeSessionID)

			if state.moduleWindowMode(moduleProcesses) != moduleModeWindow {
				t.Fatalf("Processes default = %v, want moduleModeWindow", state.moduleWindowMode(moduleProcesses))
			}
			if state.moduleWindowMode(moduleContainers) != moduleModeWindow {
				t.Fatalf("Containers default = %v, want moduleModeWindow", state.moduleWindowMode(moduleContainers))
			}

			state.openProcessToolsWindow(source)
			state.openContainerToolsWindow(source)
			if len(state.remoteWindows) != 2 || len(host.windows) != 2 {
				t.Fatalf("expected 2 standalone windows (remoteWindows=%d host=%d)", len(state.remoteWindows), len(host.windows))
			}
			if state.dockedRemoteToolForSession(source, remoteModeProcesses) != nil ||
				state.dockedRemoteToolForSession(source, remoteModeContainers) != nil {
				t.Fatal("Processes and Containers must not dock into main window by default")
			}
			for _, look := range []appearance{appearanceDark, appearanceLight} {
				state.setAppearance(look)
				for _, window := range host.windows {
					cfg := window.config
					var canvas gfx.Canvas
					cfg.Paint(&canvas, gfx.Size{Width: float32(cfg.Width), Height: float32(cfg.Height)})
					if cfg.WindowBorderColor == nil {
						t.Fatalf("%s has no window border callback", cfg.Title)
					}
					if got, want := cfg.WindowBorderColor(), state.WindowBorderColor(); got != want {
						t.Fatalf("%s in %s mode: border %v, want main window border %v", cfg.Title, look, got, want)
					}
				}
			}
		})
	})

	t.Run("LegacySavedConfigPreservesSeparateWindowDefaults", func(t *testing.T) {
		dir := testProfileDir(t)
		statePath := filepath.Join(dir, "state.json")
		dummyOpen := func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) { return nil, nil }
		state := newTestState(t, Options{
			StatePath:         statePath,
			KnownHostsPath:    filepath.Join(dir, "known_hosts"),
			OpenContentWindow: dummyOpen,
		})
		state.restoreModuleWindows(&savedModuleWindows{
			SFTPWorkspace: "window",
			MonitorPanel:  "main",
		})
		if state.moduleWindowMode(moduleSFTPWorkspace) != moduleModeWindow {
			t.Fatal("legacy sftpWorkspace=window must be preserved")
		}
		if state.moduleWindowMode(moduleProcesses) != moduleModeWindow || state.moduleWindowMode(moduleContainers) != moduleModeWindow {
			t.Fatal("omitted processes/containers keys in legacy config must default to moduleModeWindow")
		}
		state.setModuleWindowMode(moduleProcesses, moduleModeMain)
		state.setPanelEdge(sidePanelProcesses, components.DockRight)
		state.remotePanelWidth[remotePanelSlot(sidePanelProcesses)] = 640
		state.save()

		reloaded := newTestState(t, Options{
			StatePath:         statePath,
			KnownHostsPath:    filepath.Join(dir, "known_hosts"),
			OpenContentWindow: dummyOpen,
		})
		if reloaded.moduleWindowMode(moduleProcesses) != moduleModeMain {
			t.Fatal("reloaded processes=main override must persist")
		}
		if reloaded.moduleWindowMode(moduleContainers) != moduleModeWindow {
			t.Fatal("reloaded containers must stay moduleModeWindow")
		}
		if reloaded.panelEdge(sidePanelProcesses) != components.DockRight {
			t.Fatalf("reloaded processes panel edge = %v, want DockRight", reloaded.panelEdge(sidePanelProcesses))
		}
		if reloaded.remotePanelWidth[remotePanelSlot(sidePanelProcesses)] != 640 {
			t.Fatalf("reloaded processes panel width = %v, want 640", reloaded.remotePanelWidth[remotePanelSlot(sidePanelProcesses)])
		}
		if reloaded.panelEdge(sidePanelContainers) != components.DockBottom {
			t.Fatalf("default containers panel edge = %v, want DockBottom", reloaded.panelEdge(sidePanelContainers))
		}
	})

	t.Run("TerminalOnlyAndNilHostFallbacks", func(t *testing.T) {
		withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
			state, _, fake, _ := liveSession(t)
			server := &remoteServer{}
			fake.runCommand = server.run
			useTestApplication(state, application)
			state.terminalOnly = true
			state.setModuleWindowMode(moduleProcesses, moduleModeMain)
			source, _ := state.sessionByIDPointer(state.activeSessionID)

			state.openProcessToolsWindow(source)
			if len(state.remoteWindows) != 1 || state.remoteWindows[0].inMainPanel || len(host.windows) != 1 {
				t.Fatal("terminalOnly must always open standalone window")
			}
		})

		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		state.options.OpenContentWindow = nil
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		state.openProcessToolsWindow(source)
		if state.modal != modalRemoteTools {
			t.Fatalf("modal = %v, want modalRemoteTools when OpenContentWindow is nil", state.modal)
		}
	})
}

func TestRemoteToolsPanelStackPersistence(t *testing.T) {
	state := &State{}
	state.restorePanelDocks(&savedPanelDocks{
		Processes: savedPanelDock{
			Edge: "right", Stack: "containers", StackTop: true, StackShare: 0.4, Width: 640,
		},
		Containers: savedPanelDock{
			Edge: "right", Stack: "processes", StackShare: 0.4,
		},
	})
	data, err := json.Marshal(state.savedPanelDocks())
	if err != nil {
		t.Fatal(err)
	}
	var saved savedPanelDocks
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	reloaded := &State{}
	reloaded.restorePanelDocks(&saved)
	if partner, ok := reloaded.panelStackPartner(sidePanelProcesses); !ok || partner != sidePanelContainers {
		t.Fatalf("processes/containers stack lost after reload: partner=%v valid=%v", partner, ok)
	}
	if reloaded.remotePanelWidth[remotePanelSlot(sidePanelProcesses)] != 640 ||
		reloaded.panelStackShare(sidePanelProcesses) != 0.4 || !reloaded.panelDocks[sidePanelProcesses].top {
		t.Fatal("reloading the stack must preserve its width, share and order")
	}

	// Stacking a remote panel with sidePanelHistory must also round-trip cleanly.
	withHistory := &State{}
	withHistory.restorePanelDocks(&savedPanelDocks{
		Processes: savedPanelDock{
			Edge: "right", Stack: "history", StackTop: true, StackShare: 0.45, Width: 560,
		},
		History: savedPanelDock{
			Edge: "right", Stack: "processes", StackShare: 0.45,
		},
	})
	histData, err := json.Marshal(withHistory.savedPanelDocks())
	if err != nil {
		t.Fatal(err)
	}
	var histSaved savedPanelDocks
	if err := json.Unmarshal(histData, &histSaved); err != nil {
		t.Fatal(err)
	}
	histReloaded := &State{}
	histReloaded.restorePanelDocks(&histSaved)
	if partner, ok := histReloaded.panelStackPartner(sidePanelProcesses); !ok || partner != sidePanelHistory {
		t.Fatalf("processes/history stack lost after reload: partner=%v valid=%v", partner, ok)
	}
	if partner, ok := histReloaded.panelStackPartner(sidePanelHistory); !ok || partner != sidePanelProcesses {
		t.Fatalf("history/processes stack lost after reload: partner=%v valid=%v", partner, ok)
	}
}

func TestRemoteToolsSidePanelBidirectionalDockDragAndToggle(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		previews := &[]*fakeDragPreviewHandle{}
		state.options.OpenContentWindow = application.OpenContentWindow
		state.options.Post = func(fn func()) { application.Delivery().Post(fn) }
		state.options.OpenDragPreview = func(size gfx.Size, origin gfx.Point, paint func(*gfx.Canvas, gfx.Size)) (DragPreview, error) {
			var c gfx.Canvas
			if paint != nil {
				paint(&c, size)
			}
			handle := &fakeDragPreviewHandle{moves: []gfx.Point{origin}}
			*previews = append(*previews, handle)
			return handle, nil
		}
		state.viewport = gfx.Size{Width: 1400, Height: 900}
		state.SetWindow(
			func() (gfx.Rect, bool) { return gfx.Rect{X: 100, Y: 100, Width: 1400, Height: 900}, true },
			func() bool { return true },
		)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		ws := state.deck.ActiveWorkspace()

		// 1. Default open -> standalone window with unified single titlebar.
		state.openProcessToolsWindow(source)
		w := state.remoteWindows[0]
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.procs) > 0 })
		procCount := len(w.ui.remote.procs)
		w.ui.remote.searches[remoteProcesses].queryEditor().Insert("nginx")

		win0 := host.windows[len(host.windows)-1]
		var standaloneCanvas gfx.Canvas
		win0.config.Paint(&standaloneCanvas, gfx.Size{Width: 1100, Height: 780})
		if _, ok := standaloneCanvas.HitBounds(hitRemoteToolsDetachedChip); !ok {
			t.Fatal("standalone window missing draggable titlebar chip hit")
		}
		if _, ok := standaloneCanvas.HitBounds(hitRemoteToolsTitlebarDock); !ok {
			t.Fatal("standalone window missing titlebar dock-back hit")
		}

		// 2. Click titlebar Dock-Back button via real headless.Session -> docks into bottom workspace panel without losing state.
		standaloneView, err := headless.Open(w.config(), nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open standalone: %v", err)
		}
		standaloneView.Frame()
		if err := standaloneView.ClickLabel(state.messages.ModuleWindows.DockBack); err != nil {
			standaloneView.Close()
			t.Fatalf("click titlebar dock-back: %v", err)
		}
		standaloneView.Close()

		if !win0.done || w.closed || !w.inMainPanel || w.window != nil {
			t.Fatalf("dock-back state mismatch: winDone=%v closed=%v inMainPanel=%v window=%v", win0.done, w.closed, w.inMainPanel, w.window != nil)
		}
		if state.activeSection != sectionTerminal {
			t.Fatalf("activeSection = %v, want sectionTerminal", state.activeSection)
		}
		if state.panelEdge(sidePanelProcesses) != components.DockBottom {
			t.Fatalf("default docked Processes edge = %v, want DockBottom", state.panelEdge(sidePanelProcesses))
		}
		plan := state.workspaceDockPlan(ws, state.viewport)
		if !plan.docked(sidePanelProcesses) || plan.rect(sidePanelProcesses).Height <= 0 {
			t.Fatalf("docked Processes panel missing from workspaceDockPlan: %+v", plan.at[sidePanelProcesses])
		}
		if len(w.ui.remote.procs) != procCount || w.ui.remote.searches[remoteProcesses].queryEditor().String() != "nginx" {
			t.Fatalf("dock-back lost live state: procs=%d query=%q", len(w.ui.remote.procs), w.ui.remote.searches[remoteProcesses].queryEditor().String())
		}

		// 3. Paint main window: verify docked panel header has dock handle, Close, and NO pop-out icon or standalone titlebar.
		var mainCanvas gfx.Canvas
		state.Paint(&mainCanvas, state.viewport)
		if _, ok := mainCanvas.HitBounds(panelDockHandles[sidePanelProcesses]); !ok {
			t.Fatal("docked Processes panel missing header dock handle")
		}
		if _, ok := mainCanvas.HitBounds(hitRemoteProcessesClose); !ok {
			t.Fatal("docked Processes panel missing header close button")
		}
		if _, ok := mainCanvas.HitBounds(hitRemoteToolsDetachedChip); ok {
			t.Fatal("docked Processes panel must not render standalone titlebar chip")
		}

		// 4. Drag docked panel header to Right edge inside main window -> re-docks to Right!
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: panelDockHandles[sidePanelProcesses], X: 600, Y: 580, ScreenX: 700, ScreenY: 680,
		})
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: 1320, Y: 450, ScreenX: 1420, ScreenY: 550,
		})
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: 1320, Y: 450, ScreenX: 1420, ScreenY: 550,
		})
		if state.panelEdge(sidePanelProcesses) != components.DockRight {
			t.Fatalf("after dragging header to right, edge = %v, want DockRight", state.panelEdge(sidePanelProcesses))
		}

		// 5. Drag docked panel header OUTSIDE main window -> opens ghost preview -> pops out at drop point!
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: panelDockHandles[sidePanelProcesses], X: 1100, Y: 60, ScreenX: 1200, ScreenY: 160,
		})
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: 1520, Y: 80, ScreenX: 1620, ScreenY: 180,
		})
		if len(*previews) == 0 || (*previews)[len(*previews)-1].closed {
			t.Fatal("expected ghost preview when dragging docked Processes header outside main window")
		}
		state.dockHandlePointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: 1520, Y: 80, ScreenX: 1620, ScreenY: 180,
		})
		if w.inMainPanel || w.window == nil || w.closed {
			t.Fatal("releasing docked Processes header outside main window should pop it out")
		}
		if state.workspaceDockPlan(ws, state.viewport).docked(sidePanelProcesses) {
			t.Fatal("popped-out Processes panel must free main-window dock space")
		}
		if len(w.ui.remote.procs) != procCount || w.ui.remote.searches[remoteProcesses].queryEditor().String() != "nginx" {
			t.Fatal("pop-out lost live state")
		}

		// 6. Drag standalone titlebar chip onto main window's LEFT edge -> highlights Left edge -> docks onto Left!
		win1 := host.windows[len(host.windows)-1]
		win1.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: hitRemoteToolsDetachedChip, X: 40, Y: 18, ScreenX: 1600, ScreenY: 180,
		})
		win1.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: -1400, Y: 300, ScreenX: 150, ScreenY: 450, // local X=50 inside main window (frame X=100) -> Left dock zone!
		})
		if !state.moduleWindows.foreign.active || !state.moduleWindows.foreign.hasEdge || state.moduleWindows.foreign.edge != components.DockLeft {
			t.Fatalf("expected foreignModuleDrag Left edge preview; got %+v", state.moduleWindows.foreign)
		}
		win1.config.OnPointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: -1400, Y: 300, ScreenX: 150, ScreenY: 450,
		})
		if !w.inMainPanel || state.panelEdge(sidePanelProcesses) != components.DockLeft {
			t.Fatalf("dropping chip on Left edge should dock Processes to Left (inMainPanel=%v edge=%v)", w.inMainPanel, state.panelEdge(sidePanelProcesses))
		}

		// 7. Right-click header menu -> Pop out works; then dock back: explicit open keeps panel open,
		// while clicking the toolbar button toggles docked panel closed (matching Monitor!).
		state.panelDockMenu = panelDockMenu{open: true, panel: sidePanelProcesses}
		state.choosePanelDockMenu(hitPanelDockPopOut)
		if w.inMainPanel {
			t.Fatal("choosePanelDockMenu(hitPanelDockPopOut) should pop out docked Processes panel")
		}
		state.dockRemoteToolToPanel(w, nil)
		if !w.inMainPanel {
			t.Fatal("expected Processes docked back")
		}
		state.openProcessToolsWindow(source)
		if w.closed || !w.inMainPanel {
			t.Fatal("explicit openProcessToolsWindow (context menu / command palette) must keep docked panel open")
		}
		state.click(hitProcessToolsOpen, true)
		if !w.closed || len(state.remoteWindows) != 0 {
			t.Fatal("re-clicking Processes toolbar button while docked must toggle panel closed (matching Monitor)")
		}
	})
}

func TestRemoteToolsDualDockedPanelsCoexistAndIsolateEvents(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		useTestApplication(state, application)
		state.viewport = gfx.Size{Width: 1440, Height: 900}
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true

		// Open both Processes (Bottom) and Containers (Right) docked simultaneously in main window!
		state.openProcessToolsWindow(source)
		procWin := state.remoteWindows[0]
		host.until(t, func() bool { return !procWin.ui.remote.loading && len(procWin.ui.remote.procs) > 0 })
		state.dockRemoteToolToPanel(procWin, nil)

		state.openContainerToolsWindow(source)
		contWin := state.remoteWindows[1]
		host.until(t, func() bool { return !contWin.ui.remote.loading && len(contWin.ui.remote.containers) > 0 })
		right := components.DockRight
		state.dockRemoteToolToPanel(contWin, &right)

		mainView, err := headless.Open(state.WindowConfig(app.Config{
			Title:     "Motty",
			Width:     1440,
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
		defer mainView.Close()
		mainView.Frame()

		// Both panels have distinct search IDs and distinct Part scopes without colliding!
		var c gfx.Canvas
		state.Paint(&c, state.viewport)
		if _, ok := c.HitBounds(hitRemoteSearch); !ok {
			t.Fatal("docked Processes panel missing hitRemoteSearch")
		}
		if _, ok := c.HitBounds(hitRemoteContainersSearch); !ok {
			t.Fatal("docked Containers panel missing distinct hitRemoteContainersSearch")
		}
		if !state.shortcutTextInput(hitRemoteSearch) || !state.shortcutTextInput(hitRemoteContainersSearch) {
			t.Fatal("shortcutTextInput must recognize both docked search boxes")
		}

		// Find one real auto-ID list row inside each panel.
		var procRow, contRow gfx.Hit
		for _, hit := range c.Hits() {
			if !hit.ID.IsZero() && !hit.Block && hit.Role == gfx.RoleOption {
				if tree.Within(hit.ID.Scope(), remoteProcessesPanelScope()) && procRow.ID.IsZero() {
					procRow = hit
				}
				if tree.Within(hit.ID.Scope(), remoteContainersPanelScope()) && contRow.ID.IsZero() {
					contRow = hit
				}
			}
		}
		if procRow.ID.IsZero() || contRow.ID.IsZero() {
			t.Fatalf("missing auto-ID list rows in dual docked panels (proc=%v cont=%v)", procRow.ID, contRow.ID)
		}

		// Ctrl+F in Processes focuses hitRemoteSearch; Ctrl+F in Containers focuses hitRemoteContainersSearch!
		findChord := state.shortcuts.chords.Chord(shortcutFind)
		if res := state.Shortcut(gfx.KeyEvent{Text: string(findChord.Char), Modifiers: findChord.Modifiers, Target: procRow.ID}); !res.Handled || res.Focus != hitRemoteSearch {
			t.Fatalf("Ctrl+F in Processes row = %+v, want Focus=hitRemoteSearch", res)
		}
		if res := state.Shortcut(gfx.KeyEvent{Text: string(findChord.Char), Modifiers: findChord.Modifiers, Target: contRow.ID}); !res.Handled || res.Focus != hitRemoteContainersSearch {
			t.Fatalf("Ctrl+F in Containers row = %+v, want Focus=hitRemoteContainersSearch", res)
		}
		if source.term.find.open {
			t.Fatal("Ctrl+F inside docked panels must not open terminal Find")
		}

		// Ctrl+F in the adjacent terminal STILL opens Terminal Find normally!
		if res := state.Shortcut(gfx.KeyEvent{Text: string(findChord.Char), Modifiers: findChord.Modifiers, Target: state.activeTerminalFocusHit()}); !res.Handled || !source.term.find.open {
			t.Fatalf("Ctrl+F in terminal failed while panels docked: res=%+v findOpen=%v", res, source.term.find.open)
		}
		source.term.find.open = false

		// Ctrl+V on non-input table row in docked panel must NOT paste into adjacent SSH terminal!
		pastedToTerminal := false
		state.options.ClipboardText = func() (string, error) {
			pastedToTerminal = true
			return "rm -rf /\n", nil
		}
		pasteChord := state.shortcuts.chords.Chord(shortcutPaste)
		if res := state.Shortcut(gfx.KeyEvent{Text: string(pasteChord.Char), Modifiers: pasteChord.Modifiers, Target: procRow.ID}); !res.Handled {
			t.Fatal("Ctrl+V on non-input Processes row must be swallowed")
		}
		if pastedToTerminal {
			t.Fatal("Ctrl+V in docked panel leaked into adjacent SSH terminal!")
		}

		// Escape clears search query and bare Escape does NOT close the docked panel.
		procWin.ui.remote.searches[remoteProcesses].queryEditor().Insert("nginx")
		procWin.ui.rebuildRemoteRows()
		if res := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: procRow.ID}); !res.Handled {
			t.Fatal("Escape should clear active search query in docked panel")
		}
		if procWin.ui.remote.searches[remoteProcesses].queryEditor().String() != "" {
			t.Fatal("Escape did not clear search query")
		}
		state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: procRow.ID})
		if procWin.closed || !procWin.inMainPanel {
			t.Fatal("bare Escape must not close a docked remote tools panel")
		}

		// Sub-dialog blocks Ctrl+W, AI background scroll, and tab hover.
		procWin.ui.remote.processDetails.open = true
		if !state.aiBackgroundScrollBlocked() {
			t.Fatal("aiBackgroundScrollBlocked must be true while docked panel detail dialog is open")
		}
		state.tabHoverDelayMS = 100
		if state.tabHoverAllowed() {
			t.Fatal("tabHoverAllowed must be false while docked panel detail dialog is open")
		}
		closeChord := state.shortcuts.chords.Chord(shortcutCloseTab)
		state.Shortcut(gfx.KeyEvent{Text: string(closeChord.Char), Modifiers: closeChord.Modifiers, Target: hitRemoteProcessesClose})
		if len(state.sessions) == 0 || procWin.closed {
			t.Fatal("Ctrl+W closed terminal/panel while docked sub-dialog was open")
		}
		procWin.ui.remote.processDetails.open = false

		// Auto-refresh clock re-anchors across host switches.
		procWin.ui.remote.auto.enabled = true
		procWin.ui.remote.auto.interval = 5 * time.Second
		procWin.ui.remote.auto.started = 600 * time.Second
		procWin.ui.remote.auto.next = 605 * time.Second
		state.popOutRemoteToolPanelAt(procWin, nil)
		var sc gfx.Canvas
		procWin.paint(&sc, gfx.Size{Width: 1100, Height: 780})
		if procWin.ui.remote.auto.next > procWin.ui.remote.auto.now+procWin.ui.remote.auto.period() {
			t.Fatalf("auto-refresh did not re-anchor after pop-out: now=%v next=%v", procWin.ui.remote.auto.now, procWin.ui.remote.auto.next)
		}

		// Pop-out error rolls back cleanly.
		state.dockRemoteToolToPanel(procWin, nil)
		savedOpen := state.options.OpenContentWindow
		state.options.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) {
			return nil, errors.New("boom")
		}
		if state.popOutRemoteToolPanelAt(procWin, nil) {
			t.Fatal("popOutRemoteToolPanelAt must return false on error")
		}
		if !procWin.inMainPanel || procWin.closed {
			t.Fatal("pop-out failure must roll back cleanly")
		}
		state.options.OpenContentWindow = savedOpen

		// SSH disconnect closes docked panels and frees dock space.
		source.phase = sshconn.PhaseClosed
		state.syncRemoteToolsWindows()
		if !procWin.closed || !contWin.closed || len(state.remoteWindows) != 0 {
			t.Fatal("SSH disconnect must close all remote tools panels")
		}
	})
}

func TestDockedContainersPanelShellExitReturnsToTerminalWorkspace(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		world, options := newSharingWorld(t)
		options.OpenContentWindow = application.OpenContentWindow
		options.Post = func(fn func()) { application.Delivery().Post(fn) }
		state := newTestState(t, options)
		original := world.connectFirst(t, state)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true
		sourceWS := state.deck.ActiveWorkspace()
		server := &remoteServer{}
		original.mu.Lock()
		original.runCommand = server.run
		original.mu.Unlock()

		state.openContainerToolsWindow(source)
		w := state.remoteWindows[0]
		state.dockRemoteToolToPanel(w, nil)
		host.until(t, func() bool { return !w.ui.remote.loading && len(w.ui.remote.containers) > 0 })
		state.containerShellMode = containerShellBash
		selectRemoteToolsWindowRow(w, 0)
		w.act(hitRemoteShell)
		host.until(t, func() bool { return !w.ui.remote.loading && len(state.sessions) == 2 })

		shell := &state.sessions[1]
		if shell.containerTools != w {
			t.Fatal("container shell did not record docked Containers panel")
		}
		state.closeEndedSession(shell.ID)
		if state.activeSection != sectionTerminal || state.deck.ActiveWorkspace() != sourceWS {
			t.Fatalf("exiting container shell should return to docked Containers workspace (section=%v ws=%v want=%v)",
				state.activeSection, state.deck.ActiveWorkspace(), sourceWS)
		}
		if state.activeDockedRemoteTool(remoteModeContainers) != w {
			t.Fatal("docked Containers panel should be visible after container shell exits")
		}
	})
}

func TestRemoteToolsSidePanelVisualAuditCapture(t *testing.T) {
	visualDir := os.Getenv("MOTTY_REMOTE_TOOLS_VISUAL_DIR")
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		useTestApplication(state, application)
		state.animationsOff = true
		state.viewport = gfx.Size{Width: 1400, Height: 900}
		source, _ := state.sessionByIDPointer(state.activeSessionID)

		if visualDir != "" {
			_ = os.MkdirAll(visualDir, 0o755)
		}

		mainView, err := headless.Open(state.WindowConfig(app.Config{
			Title:     "Motty",
			Width:     1400,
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

		// 1. Standalone Processes window -> capture, then dock at Bottom (default) -> capture.
		state.openProcessToolsWindow(source)
		procWin := state.remoteWindows[len(state.remoteWindows)-1]
		host.until(t, func() bool { return !procWin.ui.remote.loading && len(procWin.ui.remote.procs) > 0 })
		procCfg := procWin.config()
		procCfg.OnClosed = nil
		procView, err := headless.Open(procCfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open standalone Processes: %v", err)
		}
		procView.Frame()
		if visualDir != "" {
			_ = procView.Screenshot(filepath.Join(visualDir, "23-standalone-processes.png"))
		}
		procView.Close()

		state.dockRemoteToolToPanel(procWin, nil)
		mainView.Frame()
		if err := mainView.Expect("text", procWin.ui.remote.procs[0].Command); err != nil {
			t.Fatalf("docked bottom Processes missing rows: %v", err)
		}
		if visualDir != "" {
			_ = mainView.Screenshot(filepath.Join(visualDir, "20-docked-processes-bottom.png"))
		}

		// 2. Move Processes to Right edge (just like Monitor) -> capture.
		state.setPanelEdge(sidePanelProcesses, components.DockRight)
		mainView.Frame()
		if visualDir != "" {
			_ = mainView.Screenshot(filepath.Join(visualDir, "22-docked-processes-right.png"))
		}
		procWin.dispose()

		// 3. Standalone Containers window -> capture, then dock at Bottom (default) -> capture.
		state.openContainerToolsWindow(source)
		contWin := state.remoteWindows[len(state.remoteWindows)-1]
		host.until(t, func() bool { return !contWin.ui.remote.loading && len(contWin.ui.remote.containers) > 0 })
		contCfg := contWin.config()
		contCfg.OnClosed = nil
		contView, err := headless.Open(contCfg, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatalf("headless.Open standalone Containers: %v", err)
		}
		contView.Frame()
		if visualDir != "" {
			_ = contView.Screenshot(filepath.Join(visualDir, "24-standalone-containers.png"))
		}
		contView.Close()

		state.dockRemoteToolToPanel(contWin, nil)
		mainView.Frame()
		if err := mainView.Expect("text", contWin.ui.remote.containers[0].Name); err != nil {
			t.Fatalf("docked bottom Containers missing rows: %v", err)
		}
		if visualDir != "" {
			_ = mainView.Screenshot(filepath.Join(visualDir, "21-docked-containers-bottom.png"))
		}
	})
}

func TestRemoteToolsSidePanelReviewRegressions(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		useTestApplication(state, application)
		state.viewport = gfx.Size{Width: 1440, Height: 900}
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		source.term.live = true

		state.openProcessToolsWindow(source)
		procWin := state.remoteWindows[0]
		host.until(t, func() bool { return !procWin.ui.remote.loading && len(procWin.ui.remote.procs) > 0 })
		state.dockRemoteToolToPanel(procWin, nil)

		state.openContainerToolsWindow(source)
		contWin := state.remoteWindows[1]
		host.until(t, func() bool { return !contWin.ui.remote.loading && len(contWin.ui.remote.containers) > 0 })
		right := components.DockRight
		state.dockRemoteToolToPanel(contWin, &right)

		var c gfx.Canvas
		state.Paint(&c, state.viewport)

		// P1-2: Distinct snapshot status IDs when both panels are docked.
		if _, ok := c.HitBounds(hitRemoteSnapshotStatus); !ok {
			t.Fatal("docked Processes panel missing hitRemoteSnapshotStatus")
		}
		if _, ok := c.HitBounds(hitRemoteContainersSnapshotStatus); !ok {
			t.Fatal("docked Containers panel missing distinct hitRemoteContainersSnapshotStatus")
		}

		// P0-2: Wheel over docked panel header/non-list area stays handled and does NOT leak to terminal.
		procRect := state.remotePanelRects[0]
		if res := state.Scroll(gfx.ScrollEvent{X: procRect.X + 20, Y: procRect.Y + 10, DeltaY: -60}); !res.Handled {
			t.Fatal("State.Scroll over docked panel header must be handled")
		}

		// P2-1 & Pullfrog: auto.open on Processes must not shadow modal on Containers in either helper.
		procWin.ui.remote.auto.open = true
		contWin.ui.remote.diskUsage.open = true
		if got := state.dockedRemoteToolWithModal(); got != contWin {
			t.Fatalf("dockedRemoteToolWithModal = %v, want contWin (auto.open must not shadow sibling modal)", got)
		}
		if got := state.dockedRemoteToolWithOverlay(); got != contWin {
			t.Fatalf("dockedRemoteToolWithOverlay = %v, want contWin (modal must take priority over sibling popup)", got)
		}

		// P1-1: Disk usage prune phrase field gets hitRemoteDiskPrunePhrase and lets Ctrl+V/Ctrl+A through to ui.Field.
		contWin.ui.remote.diskUsage.selected = 0
		var modalCanvas gfx.Canvas
		state.Paint(&modalCanvas, state.viewport)
		if !state.remoteToolPanelOwns(contWin, hitRemoteDiskPrunePhrase) {
			t.Fatal("hitRemoteDiskPrunePhrase must be owned by docked Containers panel while diskUsage dialog is open")
		}
		contWin.ui.remote.diskUsage.open = false
		procWin.ui.remote.auto.open = false

		// P2-4 & Pullfrog: Explicit open keeps docked Containers open, while clicking Containers toolbar button
		// even on non-default Images sub-tab toggles docked Containers closed immediately.
		contWin.ui.remote.tab = remoteImages
		state.click(hitContainerToolsOpenOnly, true)
		if contWin.closed || !contWin.inMainPanel {
			t.Fatal("explicit command-palette open must not close already-docked Containers panel")
		}
		state.click(hitContainerToolsOpen, true)
		if !contWin.closed {
			t.Fatal("re-clicking Containers toolbar button on non-default Images tab must toggle docked panel closed")
		}

		// Pullfrog P1: Ctrl/Cmd+W while focus is inside docked Processes panel closes ONLY that panel,
		// leaving the underlying SSH session open and returning focus to the terminal.
		closeChord := state.shortcuts.chords.Chord(shortcutCloseTab)
		if res := state.Shortcut(gfx.KeyEvent{Text: string(closeChord.Char), Modifiers: closeChord.Modifiers, Target: hitRemoteSearch}); !res.Handled {
			t.Fatal("Ctrl/Cmd+W on focused docked panel must be handled")
		}
		if !procWin.closed {
			t.Fatal("Ctrl/Cmd+W on focused docked panel must close that panel")
		}
		if len(state.sessions) == 0 || state.sessions[0].ID != source.ID {
			t.Fatal("Ctrl/Cmd+W on focused docked panel must NOT close the underlying SSH terminal session")
		}

		// P2-3: Disposing a docked panel cancels active panelDockDrag & panelDockMenu.
		state.openProcessToolsWindow(source)
		procWinDrag := state.remoteWindows[len(state.remoteWindows)-1]
		state.dockRemoteToolToPanel(procWinDrag, nil)
		state.panelDockDrag = panelDockDrag{pressed: true, active: true, panel: sidePanelProcesses}
		state.panelDockMenu = panelDockMenu{open: true, panel: sidePanelProcesses}
		procWinDrag.dispose()
		if state.panelDockDrag.pressed || state.panelDockMenu.open {
			t.Fatal("disposing docked panel must cancel active panelDockDrag and close panelDockMenu")
		}

		// P0-1: Drawer fallback mode (narrow viewport with Right dock) preserves ui.Part scope for auto-ID rows.
		state.openProcessToolsWindow(source)
		procWin2 := state.remoteWindows[0]
		host.until(t, func() bool { return !procWin2.ui.remote.loading && len(procWin2.ui.remote.procs) > 0 })
		state.dockRemoteToolToPanel(procWin2, &right)
		state.viewport = gfx.Size{Width: 780, Height: 700} // < contextDrawerAt -> drawer mode
		var drawerCanvas gfx.Canvas
		state.Paint(&drawerCanvas, state.viewport)
		foundDrawerRow := false
		for _, hit := range drawerCanvas.Hits() {
			if !hit.ID.IsZero() && !hit.Block && hit.Role == gfx.RoleOption &&
				tree.Within(hit.ID.Scope(), remoteProcessesPanelScope()) {
				foundDrawerRow = true
				break
			}
		}
		if !foundDrawerRow {
			t.Fatal("drawer fallback mode lost remoteProcessesPanelScope on list rows (P0-1)")
		}

		// P1-3: Opening a second remote panel in narrow drawer mode keeps both instances alive
		// (only showing the newly opened one as the single modal drawer) without cancelling ctx.
		state.openContainerToolsWindow(source)
		contWin2 := state.remoteWindows[len(state.remoteWindows)-1]
		state.dockRemoteToolToPanel(contWin2, &right)
		if procWin2.closed || contWin2.closed || procWin2.ctx.Err() != nil {
			t.Fatalf("narrow drawer arbitration must preserve both instances: procClosed=%v contClosed=%v ctxErr=%v",
				procWin2.closed, contWin2.closed, procWin2.ctx.Err())
		}
		var narrowBothCanvas gfx.Canvas
		state.Paint(&narrowBothCanvas, state.viewport)
		backdrops := 0
		for _, hit := range narrowBothCanvas.Hits() {
			if hit.Backdrop {
				backdrops++
			}
		}
		if backdrops != 1 {
			t.Fatalf("narrow viewport with Processes + Containers painted %d modal drawer backdrops, want 1", backdrops)
		}
		if _, ok := hitByID(&narrowBothCanvas, hitRemoteContainersClose); !ok {
			t.Fatal("expected Containers to claim the single narrow drawer slot")
		}
		if _, ok := hitByID(&narrowBothCanvas, hitRemoteProcessesClose); ok {
			t.Fatal("hidden Processes panel must not render a second drawer")
		}

		// P1-4: closeTerminalOnlyPanels closes docked remote tool panels.
		state.viewport = gfx.Size{Width: 1600, Height: 900}
		state.closeTerminalOnlyPanels()
		if !procWin2.closed || !contWin2.closed || len(state.remoteWindows) != 0 {
			t.Fatal("closeTerminalOnlyPanels must dispose docked remote tools panels")
		}
	})
}

func TestRemoteToolsDrawerPreservesInFlightActionsSFTPCoexistenceAndPopOut(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		server := &remoteServer{}
		fake.runCommand = server.run
		useTestApplication(state, application)
		source, _ := state.sessionByIDPointer(state.activeSessionID)
		state.viewport = gfx.Size{Width: 1600, Height: 900}
		right := components.DockRight
		state.setPanelEdge(sidePanelMonitor, right)
		state.setPanelEdge(sidePanelFiles, right)
		state.setPanelEdge(sidePanelProcesses, right)
		state.setPanelEdge(sidePanelContainers, right)

		countBackdrops := func(c *gfx.Canvas) int {
			n := 0
			for _, hit := range c.Hits() {
				if hit.Backdrop {
					n++
				}
			}
			return n
		}

		// 1. Narrowing a wide window hides colliding remote tool drawers WITHOUT disposing
		// the tool instance or cancelling its context, preserves in-flight action feedback,
		// and automatically reveals the panel again once space returns.
		state.openMonitor(state.deck.ActiveWorkspace())
		if !state.monitorShown(state.deck.ActiveWorkspace()) {
			t.Fatal("expected Monitor to open on wide viewport")
		}
		state.openProcessToolsWindow(source)
		procWin := state.remoteWindows[len(state.remoteWindows)-1]
		host.until(t, func() bool { return !procWin.ui.remote.loading && len(procWin.ui.remote.procs) > 0 })
		state.dockRemoteToolToPanel(procWin, &right)
		// Launch a real in-flight runRemoteAction on procWin that blocks until released.
		actionStarted := make(chan struct{})
		releaseAction := make(chan struct{})
		actionCancelled := make(chan error, 1)
		procWin.ui.runRemoteAction("stopped 2/2 processes", func(ctx context.Context, _ remotetools.Runner) error {
			close(actionStarted)
			select {
			case <-ctx.Done():
				actionCancelled <- ctx.Err()
				return ctx.Err()
			case <-releaseAction:
				actionCancelled <- nil
				return nil
			}
		}, "proc:101", "proc:102")
		<-actionStarted

		// Narrow the window passively (keep == 0): Monitor stays open, only one drawer shows,
		// and procWin remains alive with its context and in-flight action intact.
		narrow := gfx.Size{Width: 780, Height: 700}
		state.Resize(narrow)
		if !state.monitorShown(state.deck.ActiveWorkspace()) {
			t.Fatal("Monitor should remain open on passive narrow resize")
		}
		if procWin.closed || !procWin.inMainPanel {
			t.Fatal("narrowing the window must not dispose a docked remote tool instance")
		}
		if procWin.ctx.Err() != nil {
			t.Fatalf("narrowing the window cancelled remote tool context: %v", procWin.ctx.Err())
		}
		var narrowMonitorCanvas gfx.Canvas
		state.Paint(&narrowMonitorCanvas, narrow)
		if got := countBackdrops(&narrowMonitorCanvas); got != 1 {
			t.Fatalf("Monitor + Processes at narrow width painted %d drawer backdrops, want 1", got)
		}

		// Let the in-flight remote action complete while Processes is hidden behind Monitor's drawer.
		close(releaseAction)
		if err := <-actionCancelled; err != nil {
			t.Fatalf("in-flight remote action was cancelled by narrow resize: %v", err)
		}
		host.until(t, func() bool {
			return len(procWin.ui.remote.pendingActions) == 0 && !procWin.ui.remote.loading && strings.Contains(procWin.ui.remote.status, "stopped 2/2 processes")
		})

		// Clicking the hidden Processes toolbar button promotes it to the active drawer instead of disposing it.
		state.click(hitProcessToolsOpen, true)
		if procWin.closed || !procWin.inMainPanel {
			t.Fatal("clicking toolbar button of a narrow-hidden Processes panel must promote it, not dispose it")
		}
		var promotedCanvas gfx.Canvas
		state.Paint(&promotedCanvas, narrow)
		if got := countBackdrops(&promotedCanvas); got != 1 {
			t.Fatalf("promoted Processes drawer painted %d backdrops, want 1", got)
		}
		if _, ok := hitByID(&promotedCanvas, hitRemoteProcessesClose); !ok {
			t.Fatal("promoted Processes drawer did not render")
		}
		if _, ok := hitByID(&promotedCanvas, hitMonitorClose); ok {
			t.Fatal("Monitor drawer must yield while Processes is the active narrow drawer")
		}

		// Restoring wide viewport shows both Monitor and Processes side by side with the preserved result.
		wide := gfx.Size{Width: 1800, Height: 900}
		state.Resize(wide)
		var wideCanvas gfx.Canvas
		state.Paint(&wideCanvas, wide)
		if got := countBackdrops(&wideCanvas); got != 0 {
			t.Fatalf("wide viewport should dock panels without modal drawer backdrops, got %d", got)
		}
		if _, ok := hitByID(&wideCanvas, hitMonitorClose); !ok {
			t.Fatal("Monitor did not reappear after restoring wide viewport")
		}
		if _, ok := hitByID(&wideCanvas, hitRemoteProcessesClose); !ok {
			t.Fatal("Processes did not reappear after restoring wide viewport")
		}
		if !strings.Contains(procWin.ui.remote.status, "stopped 2/2 processes") {
			t.Fatalf("preserved remote tool status = %q, want substring %q", procWin.ui.remote.status, "stopped 2/2 processes")
		}

		// 2. SFTP (Files) and Processes/Containers share the unified single-drawer rule at narrow widths.
		state.closeMonitor()
		state.showFilesPanel(source)
		if !state.filesPanelShown() {
			t.Fatal("expected SFTP files panel to open")
		}
		state.Resize(narrow)
		var filesAndProcCanvas gfx.Canvas
		state.Paint(&filesAndProcCanvas, narrow)
		if got := countBackdrops(&filesAndProcCanvas); got != 1 {
			t.Fatalf("SFTP + Processes at narrow width painted %d drawer backdrops, want 1", got)
		}
		if !state.contextDrawerOpen || state.remotePanelDrawerOpen[0] {
			t.Fatalf("expected SFTP to own the narrow drawer after showFilesPanel: filesDrawer=%v procDrawer=%v",
				state.contextDrawerOpen, state.remotePanelDrawerOpen[0])
		}
		if procWin.closed || procWin.ctx.Err() != nil {
			t.Fatal("SFTP taking the narrow drawer must keep Processes instance alive")
		}

		// Promoting Processes takes the single drawer cleanly without stacking over SFTP.
		state.click(hitProcessToolsOpen, true)
		var procOverFilesCanvas gfx.Canvas
		state.Paint(&procOverFilesCanvas, narrow)
		if got := countBackdrops(&procOverFilesCanvas); got != 1 {
			t.Fatalf("Processes promoted over SFTP painted %d drawer backdrops, want 1", got)
		}
		if state.contextDrawerOpen || !state.remotePanelDrawerOpen[0] {
			t.Fatalf("expected Processes to own the narrow drawer over SFTP: filesDrawer=%v procDrawer=%v",
				state.contextDrawerOpen, state.remotePanelDrawerOpen[0])
		}

		// 3. In narrow drawer mode, the remote tool header still exposes its dock handle for
		// both context-menu pop-out and drag-out to a standalone window.
		handleHit, ok := hitByID(&procOverFilesCanvas, panelDockHandles[sidePanelProcesses])
		if !ok || handleHit.Bounds.Width <= 0 || handleHit.Bounds.Height <= 0 {
			t.Fatalf("drawer mode Processes header missing dock handle hit: ok=%v bounds=%+v", ok, handleHit.Bounds)
		}
		if _, ok := hitByID(&procOverFilesCanvas, hitRemoteProcessesClose); !ok {
			t.Fatal("drawer mode Processes header missing close button hit")
		}
		// 3a. Secondary-click drawer titlebar -> panelDockMenu paints above drawer -> click Pop out item!
		res := state.Pointer(gfx.PointerEvent{
			Kind:   gfx.PointerDown,
			Button: gfx.PointerButtonSecondary,
			Target: panelDockHandles[sidePanelProcesses],
			X:      handleHit.Bounds.X + 40,
			Y:      handleHit.Bounds.Y + handleHit.Bounds.Height/2,
		})
		if !res.Handled || !state.panelDockMenu.open || state.panelDockMenu.panel != sidePanelProcesses {
			t.Fatalf("secondary-click on drawer header did not open panelDockMenu: handled=%v menu=%+v", res.Handled, state.panelDockMenu)
		}
		var menuCanvas gfx.Canvas
		state.Paint(&menuCanvas, narrow)
		foundPopOutItem := false
		for _, hit := range menuCanvas.Hits() {
			if hit.Label == state.messages.ModuleWindows.PopOut && !hit.Disabled {
				foundPopOutItem = true
				break
			}
		}
		if !foundPopOutItem {
			t.Fatalf("panelDockMenu opened from narrow drawer did not paint enabled %q item", state.messages.ModuleWindows.PopOut)
		}
		state.choosePanelDockMenu(hitPanelDockPopOut)
		state.panelDockMenu.open = false
		if procWin.closed || procWin.inMainPanel || procWin.window == nil {
			t.Fatalf("pop-out from narrow drawer menu failed: closed=%v inMain=%v win=%v", procWin.closed, procWin.inMainPanel, procWin.window != nil)
		}
		if !strings.Contains(procWin.ui.remote.status, "stopped 2/2 processes") {
			t.Fatalf("pop-out from drawer lost live status: %q", procWin.ui.remote.status)
		}

		// 3b. Verify SFTP + Containers narrow drawer coexistence and direct drag-out pop-out from drawer!
		state.openContainerToolsWindow(source)
		contWin := state.remoteWindows[len(state.remoteWindows)-1]
		state.dockRemoteToolToPanel(contWin, &right)
		var contOverFilesCanvas gfx.Canvas
		state.Paint(&contOverFilesCanvas, narrow)
		if got := countBackdrops(&contOverFilesCanvas); got != 1 {
			t.Fatalf("SFTP + Containers at narrow width painted %d drawer backdrops, want 1", got)
		}
		if state.contextDrawerOpen || !state.remotePanelDrawerOpen[1] {
			t.Fatalf("expected Containers to own the narrow drawer over SFTP: filesDrawer=%v contDrawer=%v",
				state.contextDrawerOpen, state.remotePanelDrawerOpen[1])
		}
		contHandle, ok := hitByID(&contOverFilesCanvas, panelDockHandles[sidePanelContainers])
		if !ok {
			t.Fatal("drawer mode Containers missing dock handle hit")
		}
		cx, cy := contHandle.Bounds.X+40, contHandle.Bounds.Y+contHandle.Bounds.Height/2
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
			Target: panelDockHandles[sidePanelContainers], X: cx, Y: cy, ScreenX: cx + 100, ScreenY: cy + 100,
		})
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
			X: narrow.Width + 120, Y: cy, ScreenX: narrow.Width + 220, ScreenY: cy + 100,
		})
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
			X: narrow.Width + 120, Y: cy, ScreenX: narrow.Width + 220, ScreenY: cy + 100,
		})
		if contWin.closed || contWin.inMainPanel || contWin.window == nil {
			t.Fatalf("dragging drawer titlebar outside window did not pop out Containers: closed=%v inMain=%v win=%v",
				contWin.closed, contWin.inMainPanel, contWin.window != nil)
		}
		// After Containers pops out, SFTP drawer automatically reclaims the single narrow drawer slot.
		var afterPopCanvas gfx.Canvas
		state.Paint(&afterPopCanvas, narrow)
		if !state.contextDrawerOpen || countBackdrops(&afterPopCanvas) != 1 {
			t.Fatalf("SFTP did not reclaim narrow drawer after Containers popped out: filesDrawer=%v backdrops=%d",
				state.contextDrawerOpen, countBackdrops(&afterPopCanvas))
		}
	})
}
