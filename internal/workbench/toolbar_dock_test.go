package workbench

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/configstore"
	"motty/internal/i18n"
	layoutcore "motty/internal/workspace"
)

// This exercises the real pointer/click dispatcher and a local PTY. No SSH
// server, saved hosts, providers or synthetic terminal output are installed.
func toolbarDockView(t *testing.T) (*State, *headless.Session, Options) {
	return toolbarDockViewAtScale(t, 1.5)
}

func toolbarDockViewAtScale(t *testing.T, scale float64) (*State, *headless.Session, Options) {
	t.Helper()
	skipWithoutUnixShell(t)
	dir := testProfileDir(t)
	options := Options{StatePath: filepath.Join(dir, "state.json"), KnownHostsPath: filepath.Join(dir, "known_hosts")}
	state := newTestState(t, options)
	state.setLanguage(i18n.Chinese)
	state.Click(hitHostsLocalTerminal)
	state.Wake()
	if session, ok := state.sessionByIDPointer(state.activeSessionID); !ok || session.term == nil || session.term.shell == nil {
		t.Fatal("local PTY did not start")
	}
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	view, err := headless.Open(app.Config{Width: 1200, Height: 800, WindowMode: app.WindowCustomTitlebar, TitlebarHeight: TitlebarHeight, Tree: Tree(), Invalidator: &invalidator, OnWake: state.Wake, Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize}, nil, headless.Options{Scale: scale})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	return state, view, options
}

// dualChoiceHit finds a page Choice segment by its label in the last frame: the
// segments' identities belong to the page, so tests address them by what they say.
func dualChoiceHit(t *testing.T, view *headless.Session, label string) gfx.Hit {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.Label == label && hit.Role == gfx.RoleRadio && !hit.Block {
			return hit
		}
	}
	t.Fatalf("missing choice %q", label)
	return gfx.Hit{}
}

func TestToolbarDockSizesKeepMixedActionsReachableAcrossScales(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 1.75, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			state, view, options := toolbarDockViewAtScale(t, scale)
			state.moveToolbarDockTool(hitSFTPOpen, toolbarDockLeftTop, gfx.ID{}, true)
			state.moveToolbarDockTool(hitTheme, toolbarDockLeftBottom, gfx.ID{}, true)
			state.moveToolbarDockTool(hitConnExport, toolbarDockBottom, gfx.ID{}, true)
			state.moveToolbarDockTool(hitWindowSettings, toolbarDockBottomRight, gfx.ID{}, true)
			wantDock := state.toolbars.snapshot()
			for _, width := range []int{760, 1200} {
				previousButtonSize := float32(0)
				for size := terminalToolbarSmall; size <= terminalToolbarLarge; size++ {
					state.openToolbarSettings(toolbarTerminal)
					if err := view.Resize(width, 500); err != nil {
						t.Fatal(err)
					}
					click := func(id gfx.ID) {
						t.Helper()
						box := dualHit(t, view, id)
						if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
							t.Fatal(err)
						}
					}
					sizeLabels := [...]string{state.messages.SettingsToolbarSizeSmall, state.messages.SettingsToolbarSizeMedium, state.messages.SettingsToolbarSizeLarge}
					choice := dualChoiceHit(t, view, sizeLabels[size])
					if err := view.Click(choice.Bounds.X+choice.Bounds.Width/2, choice.Bounds.Y+choice.Bounds.Height/2); err != nil {
						t.Fatal(err)
					}
					if state.terminalToolbarSize != size {
						t.Fatalf("size selector did not apply %s", size.String())
					}
					click(hitToolbarSettingsClose)
					metrics := state.terminalToolbarMetrics()
					workspace := state.baseWorkspacePixelBounds(state.viewport)
					full := state.fullWorkspacePixelBounds(state.viewport)
					if workspace.Width != full.Width-2*metrics.railExtent || workspace.Height != full.Height-metrics.railExtent {
						t.Fatalf("size %s did not reserve both sides and bottom: %+v", size.String(), workspace)
					}
					for _, id := range []gfx.ID{hitSFTPOpen, hitTheme, hitConnExport, hitWindowSettings} {
						box := dualHit(t, view, id)
						if box.Width != metrics.toolSize || box.Height != metrics.toolSize {
							t.Fatalf("size %s control %v clipped or incorrectly sized: %+v", size.String(), id, box)
						}
						if overlap := intersectRect(box, workspace); overlap.Width > 0 && overlap.Height > 0 {
							t.Fatalf("size %s control %v overlaps terminal: %+v", size.String(), id, box)
						}
					}
					button := dualHit(t, view, hitSFTPOpen)
					if button.Width <= previousButtonSize {
						t.Fatal("larger toolbar setting did not enlarge its hit target")
					}
					previousButtonSize = button.Width
					for index := range state.sessions {
						session := &state.sessions[index]
						geometry := state.layoutForSession(session.ID)
						if cols, rows := session.term.screen.Size(); cols != geometry.cols || rows != geometry.rows {
							t.Fatalf("size %s PTY grid does not match reserved geometry", size.String())
						}
					}
					if !reflect.DeepEqual(state.toolbars.snapshot(), wantDock) {
						t.Fatal("resizing rewrote mixed-context placement or ordering")
					}
					restarted := newTestState(t, options)
					if restarted.terminalToolbarSize != size || !reflect.DeepEqual(restarted.toolbars.snapshot(), wantDock) {
						t.Fatal("size or mixed-context layout did not survive restart")
					}
				}
			}
			state.openToolbarSettings(toolbarTerminal)
			if err := view.Resize(760, 500); err != nil {
				t.Fatal(err)
			}
			large := dualChoiceHit(t, view, state.messages.SettingsToolbarSizeLarge)
			medium := dualChoiceHit(t, view, state.messages.SettingsToolbarSizeMedium)
			result := windowKeyRoutes(state, gfx.KeyEvent{Target: large.ID, Key: gfx.KeyLeft})
			if !result.Handled || result.Focus != medium.ID || result.Activate != medium.ID {
				t.Fatalf("size keyboard navigation failed: %+v", result)
			}
			var roveCanvas gfx.Canvas
			roveCanvas.BeginEventPass(result.Activate, gfx.ClickInfo{})
			state.Paint(&roveCanvas, gfx.Size{Width: 760, Height: 500})
			roveCanvas.EndEventPass()
			if state.terminalToolbarSize != terminalToolbarMedium {
				t.Fatalf("size keyboard navigation chose %s", state.terminalToolbarSize.String())
			}
			if err := view.Resize(760, 500); err != nil {
				t.Fatal(err)
			}
			box := dualHit(t, view, hitToolbarReset)
			if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
				t.Fatal(err)
			}
			if state.terminalToolbarSize != terminalToolbarSmall ||
				state.toolbarDockZoneFor(toolbarWindow, "theme") != toolbarDockLeftBottom ||
				state.toolbarDockZoneFor(toolbarWindow, "settings") != toolbarDockBottomRight {
				t.Fatal("terminal reset did not reset size or disturbed window placements")
			}
			state.closeModal()
			state.setTerminalToolbarSize(terminalToolbarLarge)
			state.toolbarDock.menu = true
			chooseMenu(t, state, hitToolbarDockReset)
			if state.terminalToolbarSize != terminalToolbarSmall {
				t.Fatal("dock menu reset retained a custom size")
			}
		})
	}
}

func TestToolbarDockHidesTerminalSideRailWithoutVisibleContent(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.activeSessionID = session.ID
	state.activeSection = sectionTerminal
	state.terminalShowLatency = false
	entries := state.toolbars.customize(toolbarTerminal)
	for index := range entries {
		entries[index].Enabled = false
	}

	size := gfx.Size{Width: 1200, Height: 800}
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarRight} {
		t.Run(position.String(), func(t *testing.T) {
			state.terminalToolbarPosition = position
			state.Resize(size)
			left := position == terminalToolbarLeft
			if reserve := state.toolbarDockSideReserveFor(left, true); reserve != 0 {
				t.Fatalf("empty %s rail reserved %.1f pixels", position, reserve)
			}
			full := state.fullWorkspacePixelBounds(size)
			workspace := state.baseWorkspacePixelBounds(size)
			if workspace != full {
				t.Fatalf("empty %s rail changed workspace: full=%+v workspace=%+v", position, full, workspace)
			}
		})
	}

	state.terminalShowLatency = true
	atomic.StoreInt32(&session.rttAvailable, 0)
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarRight} {
		state.terminalToolbarPosition = position
		state.Resize(size)
		for _, left := range []bool{false, true} {
			if reserve := state.toolbarDockSideReserveFor(left, true); reserve != 0 {
				t.Fatalf("latency enabled without RTT kept %s side left=%t open at %.1f", position, left, reserve)
			}
		}
	}
	atomic.StoreInt64(&session.rttMs, 42)
	atomic.StoreInt32(&session.rttAvailable, 1)
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarRight} {
		state.terminalToolbarPosition = position
		state.Resize(size)
		if _, _, ok := state.latencyInfo(session); !ok {
			t.Fatal("latency test requires a connected remote session with RTT")
		}
		primaryLeft := position == terminalToolbarLeft
		for _, left := range []bool{false, true} {
			want := float32(0)
			if left == primaryLeft {
				want = state.terminalToolbarMetrics().railExtent
			}
			if reserve := state.toolbarDockSideReserveFor(left, true); reserve != want {
				t.Fatalf("latency-only %s side left=%t reserve = %.1f, want %.1f", position, left, reserve, want)
			}
		}
	}
	state.terminalShowLatency = false
	for index := range entries {
		if entries[index].Key == "files" {
			entries[index].Enabled = true
		}
	}
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarRight} {
		state.terminalToolbarPosition = position
		// In a rail, the files tools stand opposite the session's (panel_side.go).
		state.moveToolbarDockTool(hitSFTPOpen, state.railToolbarDockZoneFor(toolbarTerminal, "files"), gfx.ID{}, false)
		state.Resize(size)
		left := toolbarDockLeft(state.toolbarDockZoneFor(toolbarTerminal, "files"))
		if left == (position == terminalToolbarLeft) {
			t.Fatalf("the Files action shares the %s session rail", position)
		}
		if reserve := state.toolbarDockSideReserveFor(left, true); reserve != state.terminalToolbarMetrics().railExtent {
			t.Fatalf("visible %s Files action did not reserve its rail: %.1f", position, reserve)
		}
	}

	state.moveToolbarDockTool(hitSFTPOpen, toolbarDockTop, gfx.ID{}, true)
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarRight} {
		state.terminalToolbarPosition = position
		state.Resize(size)
		for _, left := range []bool{false, true} {
			if reserve := state.toolbarDockSideReserveFor(left, true); reserve != 0 {
				t.Fatalf("moved-out %s side left=%t reserve = %.1f", position, left, reserve)
			}
		}
	}
}

func TestToolbarDockPresenceCheckDoesNotRecalculateManagedSplitBounds(t *testing.T) {
	state, _, _, _ := liveSession(t)
	workspaceID := state.deck.ActiveWorkspace()
	state.managedWorkspaceLayouts = map[layoutcore.WorkspaceID]layoutcore.LayoutSpec{workspaceID: layoutcore.GridSpec(1)}
	state.activeSection = sectionTerminal
	entries := state.toolbars.customize(toolbarTerminal)
	for index := range entries {
		entries[index].Enabled = false
	}
	state.Resize(gfx.Size{Width: 1200, Height: 800})
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarRight} {
		state.terminalToolbarPosition = position
		if reserve := state.toolbarDockSideReserveFor(position == terminalToolbarLeft, true); reserve != 0 {
			t.Fatalf("managed %s rail reserved %.1f pixels", position, reserve)
		}
	}
}

func TestToolbarDockPresenceCheckDoesNotAllocate(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.activeSection = sectionTerminal
	state.Resize(gfx.Size{Width: 1200, Height: 800})
	for _, latency := range []bool{false, true} {
		t.Run(fmt.Sprintf("latency=%t", latency), func(t *testing.T) {
			state.terminalShowLatency = latency
			atomic.StoreInt64(&session.rttMs, 42)
			if latency {
				atomic.StoreInt32(&session.rttAvailable, 1)
			} else {
				atomic.StoreInt32(&session.rttAvailable, 0)
			}
			allocations := testing.AllocsPerRun(100, func() {
				state.terminalToolbarShowsOnSide(session, true)
				state.terminalToolbarShowsOnSide(session, false)
			})
			if allocations != 0 {
				t.Fatalf("toolbar presence check allocated %.1f times", allocations)
			}
		})
	}
}

// The bottom and side strips are containers of the workbench page: the page
// lays their viewports out and the window paints the tools into them. The tools
// keep the identities the window names by hand, so a click delivered in a
// paint's event pass still reaches the action the window dispatches for the
// tool.
func TestToolbarDockStripsKeepTheWindowActions(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.activeSection = sectionTerminal
	size := gfx.Size{Width: 1200, Height: 800}
	state.moveToolbarDockTool(hitTheme, toolbarDockBottom, gfx.ID{}, true)
	state.moveToolbarDockTool(hitAIToggle, toolbarDockSideBottom, gfx.ID{}, true)
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	dock := &state.toolbarDock
	side := toolbarDockSideAt(false)
	// The page's declaration leaves the viewports the window paints into; a
	// strip with tools but no slots would paint them at the window's origin.
	if dock.bottomLeft.Rect().Width <= 0 || dock.bottomRight.Rect().Width < 0 {
		t.Fatalf("the workbench page did not declare the bottom strip: %+v", dock.bottomLeft.Rect())
	}
	if dock.sideScratch[side].top.Rect().Height <= 0 || dock.sideScratch[side].top.Rect().Width <= 0 {
		t.Fatalf("the workbench page did not declare the side rail: %+v", dock.sideScratch[side].top.Rect())
	}
	// The tools keep the identities the window names by hand; the window's dock
	// dispatcher still owns their press, arrow keys and the wheel it scrolls.
	if box, ok := hitByID(&canvas, hitTheme); !ok || box.Bounds.Y < size.Height-state.terminalToolbarMetrics().railExtent {
		t.Fatalf("bottom tool was not painted into the bottom strip: %+v, %t", box.Bounds, ok)
	}
	if box, ok := hitByID(&canvas, hitAIToggle); !ok || box.Bounds.X < size.Width/2 {
		t.Fatalf("side tool was not painted into the side rail: %+v, %t", box.Bounds, ok)
	}
	pass := func(target gfx.ID) {
		t.Helper()
		var event gfx.Canvas
		event.BeginEventPass(target, gfx.ClickInfo{})
		state.Paint(&event, size)
		event.EndEventPass()
		event.RunAfterPaint()
	}
	before := state.appearance
	pass(hitTheme)
	if state.appearance == before {
		t.Fatal("the event pass did not reach the bottom strip's theme action")
	}
	if state.aiPanelVisible() {
		t.Fatal("fixture opened the assistant before the side action")
	}
	pass(hitAIToggle)
	if !state.aiPanelVisible() {
		t.Fatal("the event pass did not reach the side strip's assistant action")
	}
	// The top strip has no page of its own: its tool stays the window's, and a
	// click on it in the event pass opens the command palette.
	pass(hitCommandPalette)
	if state.modal != modalCommandPalette {
		t.Fatal("the event pass did not reach the top strip's command palette action")
	}
}

func TestToolbarDockManagedCompactionUsesActualVisibleSide(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.activeSection = sectionTerminal
	state.terminalToolbarPosition = terminalToolbarLeft
	workspaceID := state.deck.ActiveWorkspace()
	state.managedWorkspaceLayouts = map[layoutcore.WorkspaceID]layoutcore.LayoutSpec{workspaceID: layoutcore.GridSpec(1)}
	size := gfx.Size{Width: 1200, Height: 800}
	entries := state.toolbars.customize(toolbarTerminal)
	for index := range entries {
		entries[index].Enabled = entries[index].Key == "export-log"
	}
	state.moveToolbarDockTool(hitConnExport, toolbarDockSideTop, gfx.ID{}, true)
	state.Resize(size)
	if reserve := state.toolbarDockSideReserveFor(true, true); reserve != state.terminalToolbarMetrics().railExtent {
		t.Fatalf("managed menu did not reserve the terminal default side: %.1f", reserve)
	}
	// #2921: the workspace rail follows the toolbar settings, so the enabled
	// action also keeps the side the reader placed it on.
	if reserve := state.toolbarDockSideReserveFor(false, true); reserve != state.terminalToolbarMetrics().railExtent {
		t.Fatalf("managed rail did not reserve the enabled action's configured side: %.1f", reserve)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if hit, ok := hitByID(&canvas, hitWorkspacePaneTools); !ok || hit.Bounds.X+hit.Bounds.Width > size.Width/2 {
		t.Fatalf("managed menu was not painted on the terminal default side: %+v, %t", hit.Bounds, ok)
	}
	if hit, ok := hitByID(&canvas, hitConnExport); !ok || hit.Bounds.X < size.Width/2 {
		t.Fatalf("enabled action was not painted on its configured side: %+v, %t", hit.Bounds, ok)
	}

	for index := range entries {
		entries[index].Enabled = entries[index].Key == "files"
	}
	state.moveToolbarDockTool(hitSFTPOpen, toolbarDockSideTop, gfx.ID{}, true)
	state.Resize(size)
	if reserve := state.toolbarDockSideReserveFor(true, true); reserve != 0 {
		t.Fatalf("compactable action reserved its old side: %.1f", reserve)
	}
	if reserve := state.toolbarDockSideReserveFor(false, true); reserve != state.terminalToolbarMetrics().railExtent {
		t.Fatalf("compactable action did not reserve its configured side: %.1f", reserve)
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if hit, ok := hitByID(&canvas, hitSFTPOpen); !ok || hit.Bounds.X < size.Width/2 {
		t.Fatalf("compactable action was not painted on its configured side: %+v, %t", hit.Bounds, ok)
	}
}

func TestToolbarDockClearsRailInputAfterLatencyOnlySideDisappears(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.activeSection = sectionTerminal
	state.terminalToolbarPosition = terminalToolbarRight
	state.terminalShowLatency = true
	entries := state.toolbars.customize(toolbarTerminal)
	for index := range entries {
		entries[index].Enabled = false
	}
	atomic.StoreInt64(&session.rttMs, 42)
	atomic.StoreInt32(&session.rttAvailable, 1)
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	rail := session.term.railBounds
	if rail.Width <= 0 || rail.Height <= 0 {
		t.Fatalf("latency-only rail did not reserve its painted bounds: %+v", rail)
	}

	atomic.StoreInt32(&session.rttAvailable, 0)
	state.Paint(&canvas, size)
	if reserve := state.toolbarDockSideReserveFor(false, true); reserve != 0 {
		t.Fatalf("latency-only rail retained %v pixels", reserve)
	}
	if session.term.railBounds != (gfx.Rect{}) || session.term.railViewport != (gfx.Rect{}) ||
		session.term.railContentExtent != 0 || session.term.railCount != 0 {
		t.Fatalf("hidden rail retained input state: bounds=%+v viewport=%+v extent=%v count=%d",
			session.term.railBounds, session.term.railViewport, session.term.railContentExtent, session.term.railCount)
	}
	event := gfx.ScrollEvent{X: rail.X + rail.Width/2, Y: rail.Y + rail.Height/2}
	if _, handled := state.scrollTerminalToolbar(session, event); handled {
		t.Fatal("hidden rail consumed wheel input over the expanded terminal")
	}
}

func TestToolbarDockIgnoresUnavailableToolsOnSide(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.activeSection = sectionTerminal
	entries := state.toolbars.customize(toolbarTerminal)
	for index := range entries {
		entries[index].Enabled = entries[index].Key == "broadcast"
	}
	state.moveToolbarDockTool(hitBroadcast, toolbarDockLeftTop, gfx.ID{}, true)
	state.terminalToolbarPosition = terminalToolbarRight
	state.Resize(gfx.Size{Width: 1200, Height: 800})

	for _, left := range []bool{false, true} {
		if reserve := state.toolbarDockSideReserveFor(left, true); reserve != 0 {
			t.Fatalf("unavailable broadcast action kept side left=%t open at %.1f", left, reserve)
		}
	}
}

func TestToolbarDockFormat21UpgradePreservesPlacementAndGuardsSize(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "state.json")
	options.Keystore = &memKeys{}
	saved := savedState{
		Version: stateFileVersion, HostCatalogVersion: hostCatalogSchemaVersion, ShortcutVersion: shortcutSchemaVersion,
		TerminalToolbarPosition: "left",
		Toolbars: &savedToolbars{Dock: []toolbarDockEntry{
			{toolbarTerminal, "files", toolbarDockLeftBottom},
			{toolbarWindow, "settings", toolbarDockBottomRight},
			{toolbarWindow, "theme", toolbarDockLeftBottom},
		}},
	}
	entries, local, _, err := splitState(saved, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(options.StatePath, 21)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}}); err != nil {
		store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if state.terminalToolbarSize != terminalToolbarSmall {
		t.Fatal("format 21 did not retain historical size")
	}
	for _, entry := range saved.Toolbars.Dock {
		if zone := state.toolbarDockZoneFor(entry.Group, entry.Key); zone != entry.Zone {
			t.Fatalf("format 21 placement lost for %s: %s", entry.Key, zone)
		}
	}
	want := state.toolbars.snapshot()
	state.setTerminalToolbarSize(terminalToolbarLarge)
	restarted := newTestState(t, options)
	if restarted.terminalToolbarSize != terminalToolbarLarge || !reflect.DeepEqual(restarted.toolbars.snapshot(), want) {
		t.Fatal("saving size discarded format-21 dock entries or their ordering")
	}
	if _, _, err := configstore.ReadOnly(options.StatePath, 21); !errors.Is(err, configstore.ErrTooNew) {
		t.Fatalf("format-21 writer can discard size: %v", err)
	}
}

func toolbarDockShot(t *testing.T, view *headless.Session, name string) {
	t.Helper()
	if dir := os.Getenv("MOTTY_TOOLBAR_DOCK_SCREENSHOT_DIR"); dir != "" {
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := view.Screenshot(filepath.Join(dir, name+".png")); err != nil && !errors.Is(err, headless.ErrNoRenderer) {
			t.Fatal(err)
		}
	}
}

func TestToolbarDockRealDragReorderAndRestart(t *testing.T) {
	state, view, options := toolbarDockView(t)
	toolbarDockShot(t, view, "01-default")
	drag := func(id gfx.ID, to gfx.Point) {
		t.Helper()
		box := dualHit(t, view, id)
		if err := view.Press(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Move(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
		if !state.toolbarDock.drag.active {
			t.Fatal("drag did not start")
		}
		if err := view.Release(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
	}
	before := state.appearance
	box := dualHit(t, view, hitTheme)
	if err := view.Press(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(1180, 700); err != nil {
		t.Fatal(err)
	}
	if state.toolbars.dock != nil {
		t.Fatal("drag modified saved layout before release")
	}
	toolbarDockShot(t, view, "02-drag-preview")
	if err := view.Release(1180, 700); err != nil {
		t.Fatal(err)
	}
	if state.appearance != before {
		t.Fatal("dropping theme also activated it")
	}
	if got := state.toolbarDockZoneFor(toolbarWindow, "theme"); got != toolbarDockSideBottom {
		t.Fatalf("theme zone = %q", got)
	}
	box = dualHit(t, view, hitTheme)
	if box.Y < 600 {
		t.Fatalf("lower group was not bottom aligned: %+v", box)
	}

	drag(hitAIToggle, gfx.Point{X: 1180, Y: 100})
	if state.aiPanelVisible() {
		t.Fatal("dragging AI also opened its panel")
	}
	if err := view.ClickLabel(state.messages.AIPanel.ToggleTip); err != nil {
		t.Fatal(err)
	}
	if !state.aiPanelVisible() {
		t.Fatal("relocated AI button did not open the panel")
	}
	toolbarDockShot(t, view, "03-side-actions")
	if err := view.ClickLabel(state.messages.AIPanel.ToggleTip); err != nil {
		t.Fatal(err)
	}
	// The trailing window controls occupy this corner on Windows/Linux. Drop
	// inside the toolbar actually painted by the current platform.
	top := state.toolbarDock.zones[0]
	drag(hitConnExport, gfx.Point{X: top.X + top.Width - 2, Y: top.Y + top.Height/2})
	if box := dualHit(t, view, hitConnExport); box.Y >= windowBarHeight {
		t.Fatal("terminal action did not move to top")
	}
	settings := dualHit(t, view, hitWindowSettings)
	drag(hitConnExport, gfx.Point{X: settings.X - 1, Y: 18})
	if box := dualHit(t, view, hitConnExport); box.X >= dualHit(t, view, hitWindowSettings).X {
		t.Fatal("top reorder failed")
	}

	want := state.toolbars.snapshot()
	reopened := newTestState(t, options)
	if !reflect.DeepEqual(reopened.toolbars.snapshot(), want) {
		t.Fatal("layout did not survive opening a new state")
	}
	// Global actions on the side stay available without an active terminal page.
	state.Click(hitHome)
	if err := view.Resize(int(state.viewport.Width), int(state.viewport.Height)); err != nil {
		t.Fatal(err)
	}
	if box := dualHit(t, view, hitTheme); box.X < 1100 || box.Y <= windowBarHeight {
		t.Fatal("section page lost the relocated global action")
	}
	toolbarDockShot(t, view, "04-section-actions")
}

func TestToolbarDockCancelMenuAndOverflow(t *testing.T) {
	state, view, _ := toolbarDockView(t)
	box := dualHit(t, view, hitTheme)
	x, y := box.X+box.Width/2, box.Y+box.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(1180, 700); err != nil {
		t.Fatal(err)
	}
	if err := view.Keys("Escape"); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(1180, 700); err != nil {
		t.Fatal(err)
	}
	if state.toolbars.dock != nil {
		t.Fatal("Escape committed a layout")
	}
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(500, 400); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(500, 400); err != nil {
		t.Fatal(err)
	}
	if state.toolbars.dock != nil {
		t.Fatal("invalid drop committed a layout")
	}
	if err := view.RightClick(x, y); err != nil {
		t.Fatal(err)
	}
	if !state.toolbarDock.menu {
		t.Fatal("right click did not open the layout menu")
	}
	toolbarDockShot(t, view, "05-context-menu")
	if err := view.ClickLabel(state.messages.Toolbars.MoveSideBottom); err != nil {
		t.Fatal(err)
	}
	box = dualHit(t, view, hitTheme)
	if err := view.RightClick(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.ClickLabel(state.messages.Toolbars.Hide); err != nil {
		t.Fatal(err)
	}
	if state.toolbarVisible(toolbarWindow, hitTheme) {
		t.Fatal("hide did not disable the tool")
	}
	state.openToolbarSettings(toolbarWindow)
	if err := view.Resize(int(state.viewport.Width), int(state.viewport.Height)); err != nil {
		t.Fatal(err)
	}
	toolbarDockShot(t, view, "06-settings")
	index := toolbarEntryIndex(toolbarWindow, "theme")
	box = dualHit(t, view, hitToolbarToggles.At(index))
	if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.toolbarVisible(toolbarWindow, hitTheme) {
		t.Fatal("settings did not restore hidden tool")
	}
	if err := view.ClickLabel(state.messages.Toolbars.Close); err != nil {
		t.Fatal(err)
	}

	for _, spec := range toolbarCatalog[toolbarTerminal] {
		state.moveToolbarDockTool(spec.id, toolbarDockTop, gfx.ID{}, true)
	}
	if err := view.Resize(640, 520); err != nil {
		t.Fatal(err)
	}
	box = dualHit(t, view, hitToolbarDockMore)
	if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
		t.Fatal(err)
	}
	toolbarDockShot(t, view, "07-overflow")
	if _, ok := view.Hit(state.messages.Toolbars.ResetLayout); !ok {
		t.Fatal("overflow menu lost layout controls")
	}
	if err := view.ClickLabel(state.messages.Toolbars.ResetLayout); err != nil {
		t.Fatal(err)
	}
	if state.toolbars.dock != nil {
		t.Fatal("restore defaults kept custom positions")
	}
}

func TestToolbarDockMovesLatencyReadoutAndPersists(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.terminalShowLatency = true
	state.terminalToolbarPosition = terminalToolbarRight
	state.activeSection = sectionTerminal
	atomic.StoreInt64(&session.rttMs, 42)
	atomic.StoreInt32(&session.rttAvailable, 1)
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)

	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	hit, ok := hitByID(&canvas, hitToolbarLatency)
	if !ok {
		t.Fatal("the latency readout was not painted")
	}
	if hit.Bounds.X < size.Width/2 {
		t.Fatalf("the default readout was not on the configured right rail: %+v", hit.Bounds)
	}
	found := false
	for _, text := range canvas.Texts() {
		// The titlebar slot may elide the "ms" suffix under a wider fallback
		// font; the reading itself must still be shown.
		if strings.Contains(text.Value, "42") {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the readout did not show its compact sample")
	}

	// It is a dock hit now, so the ordinary toolbar drag moves it.
	start := gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitToolbarLatency, X: start.X, Y: start.Y, Viewport: size})
	bottom := state.toolbarDockBottomBounds(size, true)
	to := gfx.Point{X: bottom.X + bottom.Width/4, Y: bottom.Y + bottom.Height/2}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: to.X, Y: to.Y, Viewport: size})
	if !state.toolbarDock.drag.active {
		t.Fatal("pressing the readout did not start a toolbar drag")
	}
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: to.X, Y: to.Y, Viewport: size})
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "latency"); zone != toolbarDockBottom {
		t.Fatalf("dropped readout zone = %s", zone)
	}

	canvas.Reset()
	state.Paint(&canvas, size)
	hit, ok = hitByID(&canvas, hitToolbarLatency)
	if !ok {
		t.Fatal("the moved readout was not painted")
	}
	if hit.Bounds.Y < size.Height-state.terminalToolbarMetrics().railExtent {
		t.Fatalf("the readout did not move to the bottom strip: %+v", hit.Bounds)
	}
	if reserve := state.toolbarDockBottomReserve(true); reserve != state.terminalToolbarMetrics().railExtent {
		t.Fatalf("the docked readout did not reserve its strip: %.1f", reserve)
	}
	geometry := state.layoutForSession(session.ID)
	if geometry.area.Y+geometry.area.Height > hit.Bounds.Y {
		t.Fatalf("terminal %+v overlaps the docked readout %+v", geometry.area, hit.Bounds)
	}

	state.save()
	restarted := newTestState(t, state.options)
	if !restarted.terminalShowLatency {
		t.Fatal("the Show latency preference did not survive restart")
	}
	if zone := restarted.toolbarDockZoneFor(toolbarTerminal, "latency"); zone != toolbarDockBottom {
		t.Fatalf("restart lost the readout zone: %s", zone)
	}
}

func TestToolbarDockLatencyReadoutReachesEveryZone(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.terminalShowLatency = true
	state.activeSection = sectionTerminal
	atomic.StoreInt64(&session.rttMs, 42)
	atomic.StoreInt32(&session.rttAvailable, 1)
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)

	for _, test := range []struct {
		zone  toolbarDockZone
		check func(gfx.Rect) bool
	}{
		{toolbarDockTop, func(b gfx.Rect) bool { return b.Y < windowBarHeight }},
		{toolbarDockLeftTop, func(b gfx.Rect) bool { return b.X < size.Width/2 }},
		{toolbarDockBottomRight, func(b gfx.Rect) bool {
			return b.Y >= size.Height-state.terminalToolbarMetrics().railExtent && b.X >= size.Width/2
		}},
	} {
		state.moveToolbarDockTool(hitToolbarLatency, test.zone, gfx.ID{}, true)
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		hit, ok := hitByID(&canvas, hitToolbarLatency)
		if !ok {
			t.Fatalf("zone %s did not paint the readout", test.zone)
		}
		if !test.check(hit.Bounds) {
			t.Fatalf("zone %s painted the readout at %+v", test.zone, hit.Bounds)
		}
		found := false
		var values []string
		for _, text := range canvas.Texts() {
			values = append(values, text.Value)
			// The slot may elide "ms" under a wider fallback font.
			if strings.Contains(text.Value, "42") {
				found = true
			}
		}
		if !found {
			t.Fatalf("zone %s lost the sample text: %q", test.zone, values)
		}
	}
}

func TestToolbarDockFirstMovePreservesExistingTopOrder(t *testing.T) {
	for _, method := range []string{"drag", "menu"} {
		t.Run(method, func(t *testing.T) {
			state, _, _, _ := liveSession(t)
			session := &state.sessions[0]
			state.terminalShowLatency = true
			state.terminalToolbarPosition = terminalToolbarRight
			state.activeSection = sectionTerminal
			atomic.StoreInt64(&session.rttMs, 42)
			atomic.StoreInt32(&session.rttAvailable, 1)
			size := gfx.Size{Width: 1200, Height: 800}
			state.Resize(size)

			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			if state.toolbars.dock != nil {
				t.Fatal("test requires the default dock layout")
			}
			topOrder := func() []string {
				var buffer [maxBarTools]barTool
				var keys []string
				for _, tool := range state.toolbarDockTools(toolbarDockTop, &buffer) {
					if entry, ok := toolbarDockIdentity(tool.id); ok && tool.id != hitToolbarLatency {
						keys = append(keys, entry.Key)
					}
				}
				return keys
			}
			before := topOrder()
			if !slices.Contains(before, "files") || !slices.Contains(before, "file-transfer") {
				t.Fatalf("test requires the Files tools in the top bar, got %v", before)
			}
			switch method {
			case "drag":
				hit, ok := hitByID(&canvas, hitToolbarLatency)
				if !ok {
					t.Fatal("the latency readout was not painted")
				}
				top := state.toolbarDock.zones[0]
				x, y := top.X+2, top.Y+top.Height/2
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Target: hitToolbarLatency,
					X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2, Viewport: size})
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: x, Y: y, Viewport: size})
				if !state.toolbarDock.drag.active {
					t.Fatal("the latency drag did not start")
				}
				state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: x, Y: y, Viewport: size})
			case "menu":
				state.toolbarDock.menuTool = hitToolbarLatency
				state.chooseToolbarDockMenu(hitToolbarDockTop)
			}
			if zone := state.toolbarDockZoneFor(toolbarTerminal, "latency"); zone != toolbarDockTop {
				t.Fatalf("latency moved to %q, want top", zone)
			}
			if after := topOrder(); !slices.Equal(before, after) {
				t.Errorf("unmoved top tools changed order: got %v, want %v", after, before)
			}
		})
	}
}

func TestToolbarDockTopLatencyHighRTTCompleteDisplay(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	state.terminalShowLatency = true
	state.activeSection = sectionTerminal
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	state.moveToolbarDockTool(hitToolbarLatency, toolbarDockTop, gfx.ID{}, true)

	for _, ms := range []int64{288, 1250} {
		atomic.StoreInt64(&session.rttMs, ms)
		atomic.StoreInt32(&session.rttAvailable, 1)

		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		hit, ok := hitByID(&canvas, hitToolbarLatency)
		if !ok {
			t.Fatalf("latency %dms did not paint the readout", ms)
		}
		if hit.Bounds.Width <= barButtonSize {
			t.Fatalf("latency %dms badge width %.1f was not widened beyond barButtonSize (%.1f)", ms, hit.Bounds.Width, barButtonSize)
		}
		wantText := fmt.Sprintf("%dms", ms)
		found := false
		var values []string
		for _, text := range canvas.Texts() {
			values = append(values, text.Value)
			if text.Value == wantText {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("latency %dms was not displayed completely, texts = %q, want %q", ms, values, wantText)
		}
	}
}

func TestToolbarLatencySwitchSharesTheSetting(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if state.terminalShowLatency {
		t.Fatal("latency should be off by default")
	}
	index := toolbarEntryIndex(toolbarTerminal, "latency")
	state.openToolbarSettings(toolbarTerminal)
	state.clickToolbarSettings(hitToolbarToggles.At(index))
	if !state.terminalShowLatency || !state.toolbarVisible(toolbarTerminal, hitToolbarLatency) {
		t.Fatal("the toolbar switch did not turn latency on")
	}
	state.clickToolbarSettings(hitToolbarToggles.At(index))
	if state.terminalShowLatency || state.toolbarVisible(toolbarTerminal, hitToolbarLatency) {
		t.Fatal("the toolbar switch did not turn latency off")
	}
	state.clickToolbarSettings(hitToolbarDisableAll)
	if state.terminalShowLatency {
		t.Fatal("disable all left the shared switch on")
	}
	state.clickToolbarSettings(hitToolbarEnableAll)
	if !state.terminalShowLatency {
		t.Fatal("enable all did not turn the shared switch on")
	}
	state.closeModal()

	// The Settings > Terminal row writes the same preference.
	state.Click(hitSettingsLatencyToggle)
	if state.terminalShowLatency || state.toolbarVisible(toolbarTerminal, hitToolbarLatency) {
		t.Fatal("the settings row did not turn the shared switch off")
	}
	if entries := state.toolbars.layouts[toolbarTerminal]; entries != nil {
		for _, entry := range entries {
			if entry.Key == "latency" && entry.Enabled {
				t.Fatal("the layout kept a stale latency switch")
			}
		}
	}
	state.Click(hitSettingsLatencyToggle)
	if !state.terminalShowLatency || !state.toolbarVisible(toolbarTerminal, hitToolbarLatency) {
		t.Fatal("the settings row did not turn the shared switch back on")
	}
}

func TestToolbarDockMovedActionFollowsTheActiveLocalSplit(t *testing.T) {
	state, view, _ := toolbarDockView(t)
	first := state.activeSessionID
	state.Click(hitHostsLocalTerminal)
	state.Wake()
	second := state.activeSessionID
	// Move the new terminal tab beside the first through the same docking path
	// used by tab dragging, then act on each pane with the relocated control.
	firstWorkspace, firstPane, _ := state.deck.PaneForSession(layoutcore.SessionID(first))
	secondWorkspace, _, _ := state.deck.PaneForSession(layoutcore.SessionID(second))
	state.activateWorkspace(firstWorkspace)
	if !state.dockWorkspace(secondWorkspace, firstPane, dockRight) {
		t.Fatal("could not dock real local terminals")
	}
	state.moveToolbarDockTool(hitTerminalRecord, toolbarDockTop, gfx.ID{}, true)
	for _, id := range []uint32{first, second} {
		state.ActivatePane(id)
		if err := view.Resize(int(state.viewport.Width), int(state.viewport.Height)); err != nil {
			t.Fatal(err)
		}
		box := dualHit(t, view, hitTerminalRecord)
		if err := view.Click(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		session, _ := state.sessionByIDPointer(id)
		if !session.term.recording.active {
			t.Fatalf("relocated action missed active session %d", id)
		}
	}
}

func TestToolbarDockVerticalTabsSideAndBottom(t *testing.T) {
	state, view, options := toolbarDockView(t)
	first := state.activeSessionID
	state.Click(hitHostsLocalTerminal)
	state.Wake()
	firstWorkspace, firstPane, _ := state.deck.PaneForSession(layoutcore.SessionID(first))
	secondWorkspace := state.deck.ActiveWorkspace()
	state.activateWorkspace(firstWorkspace)
	if !state.dockWorkspace(secondWorkspace, firstPane, dockRight) {
		t.Fatal("could not dock local terminals")
	}
	state.setTabOrientation(tabsVertical)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	drag := func(id gfx.ID, to gfx.Point) {
		t.Helper()
		box := dualHit(t, view, id)
		if err := view.Press(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Move(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
		if !state.toolbarDock.drag.active {
			t.Fatal("vertical mode did not start dragging")
		}
		if err := view.Release(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
	}
	drag(hitAIToggle, gfx.Point{X: 1180, Y: 200})
	drag(hitTheme, gfx.Point{X: 1180, Y: 650})
	drag(hitConnExport, gfx.Point{X: 500, Y: 788})
	drag(hitWindowSettings, gfx.Point{X: 650, Y: 788})
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-log"); zone != toolbarDockBottom {
		t.Fatalf("bottom drop = %s", zone)
	}
	if box := dualHit(t, view, hitConnExport); box.Y < 760 {
		t.Fatalf("bottom action geometry = %+v", box)
	}
	for _, pane := range state.panes {
		if pane.SessionID == 0 {
			continue
		}
		geometry := state.layoutForSession(pane.SessionID)
		if geometry.area.Y+geometry.area.Height > 760 || geometry.area.X < state.verticalTabsReserve(state.viewport) {
			t.Fatalf("terminal overlaps toolbars: %+v", geometry.area)
		}
	}
	if err := view.ClickLabel(state.messages.AIPanel.ToggleTip); err != nil {
		t.Fatal(err)
	}
	if state.ai.panel.rect.Y+state.ai.panel.rect.Height > 760 {
		t.Fatal("AI panel overlaps bottom actions")
	}
	toolbarDockShot(t, view, "08-vertical-side-bottom")
	// Horizontal bottom controls use Left/Right; vertical side controls retain
	// Up/Down. Home/End also reveal tools when the corresponding strip scrolls.
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: hitConnExport, Key: gfx.KeyRight})
	if result.Focus != hitWindowSettings || !result.Handled {
		t.Fatalf("bottom keyboard = %+v", result)
	}
	want := state.toolbars.snapshot()
	state.setTabOrientation(tabsHorizontal)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state.toolbars.snapshot(), want) {
		t.Fatal("tab orientation changed icon placement")
	}
	state.save()
	if _, _, err := configstore.ReadOnly(options.StatePath, 20); !errors.Is(err, configstore.ErrTooNew) {
		t.Fatalf("old writer can discard dock layout: %v", err)
	}
	reopened := newTestState(t, options)
	if !reflect.DeepEqual(reopened.toolbars.snapshot(), want) {
		t.Fatal("bottom layout did not survive restart")
	}
	state.setTabOrientation(tabsVertical)
	state.ai.open = false
	// Scroll a bottom strip that is deliberately narrower than its real actions.
	for _, spec := range toolbarCatalog[toolbarTerminal] {
		state.moveToolbarDockTool(spec.id, toolbarDockBottom, gfx.ID{}, true)
	}
	for _, spec := range toolbarCatalog[toolbarWindow] {
		state.moveToolbarDockTool(spec.id, toolbarDockBottom, gfx.ID{}, true)
	}
	if err := view.Resize(560, 420); err != nil {
		t.Fatal(err)
	}
	if err := view.Scroll(gfx.ScrollEvent{X: 400, Y: 400, DeltaY: 1000}); err != nil {
		t.Fatal(err)
	}
	if state.toolbarDock.bottomScroll[0] <= 0 {
		t.Fatal("bottom overflow did not scroll")
	}
	toolbarDockShot(t, view, "09-vertical-bottom-scroll")
}

func TestToolbarDockVerticalTabsIndependentLeftAndRight(t *testing.T) {
	state, view, options := toolbarDockView(t)
	state.setTabOrientation(tabsVertical)
	state.setTerminalToolbarPosition(terminalToolbarLeft)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	left := dualHit(t, view, hitPaneSplitHorizontal)
	if left.X != state.verticalTabsReserve(state.viewport)+4 {
		t.Fatalf("legacy left toolbar sits under vertical tabs: %+v", left)
	}
	drag := func(id gfx.ID, to gfx.Point) {
		t.Helper()
		box := dualHit(t, view, id)
		if err := view.Press(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Move(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
		if err := view.Release(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
	}
	drag(hitAIToggle, gfx.Point{X: 1180, Y: 120})
	if state.toolbarDockZoneFor(toolbarTerminal, "split-horizontal") != toolbarDockLeftTop {
		t.Fatal("first customized layout moved existing left terminal tools to right")
	}
	drag(hitSFTPOpen, gfx.Point{X: 1180, Y: 200})
	leftX := state.verticalTabsReserve(state.viewport) + 20
	drag(hitTheme, gfx.Point{X: leftX, Y: 700})
	drag(hitConnExport, gfx.Point{X: 500, Y: 790})
	left, right := dualHit(t, view, hitPaneSplitHorizontal), dualHit(t, view, hitSFTPOpen)
	if left.X != state.verticalTabsReserve(state.viewport)+4 || right.X != 1164 {
		t.Fatalf("independent sides: left=%+v right=%+v", left, right)
	}
	if theme := dualHit(t, view, hitTheme); theme.X != left.X || theme.Y < 650 {
		t.Fatalf("left lower group=%+v", theme)
	}
	if err := view.ClickLabel(state.messages.AIPanel.ToggleTip); err != nil {
		t.Fatal(err)
	}
	workspace := state.baseWorkspacePixelBounds(state.viewport)
	if workspace.X != state.verticalTabsReserve(state.viewport)+terminalToolRailExtent || workspace.X+workspace.Width != 1160 {
		t.Fatalf("workspace does not reserve both toolbars: %+v", workspace)
	}
	toolbarDockShot(t, view, "10-vertical-independent-left-right")
	state.setVerticalTabsAutoHide(true)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(900, 100); err != nil {
		t.Fatal(err)
	}
	if left := dualHit(t, view, hitPaneSplitHorizontal); left.X != state.verticalTabsReserve(state.viewport)+4 {
		t.Fatalf("collapsed tabs cover left tools: %+v", left)
	}
	geometry := state.layoutForSession(state.activeSessionID)
	if err := view.Move(10, 120); err != nil {
		t.Fatal(err)
	}
	if !state.verticalTabs.over {
		t.Fatal("vertical tabs did not expand")
	}
	if state.layoutForSession(state.activeSessionID).area != geometry.area {
		t.Fatal("hover expansion resized the terminal")
	}
	if err := view.Move(900, 100); err != nil {
		t.Fatal(err)
	}
	toolbarDockShot(t, view, "11-vertical-auto-hide-left-right")
	state.save()
	reopened := newTestState(t, options)
	if !reflect.DeepEqual(reopened.toolbars.snapshot(), state.toolbars.snapshot()) {
		t.Fatal("independent left/right positions were not restored")
	}
}

func TestToolbarDockTopLeftAndRightGroups(t *testing.T) {
	dir := testProfileDir(t)
	options := Options{StatePath: filepath.Join(dir, "state.json"), KnownHostsPath: filepath.Join(dir, "known_hosts")}
	state := newTestState(t, options)
	view, err := headless.Open(app.Config{Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize}, nil, headless.Options{ReferenceText: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	// A drag can target the empty left group before any layout has been saved.
	empty := state.toolbarDockDropZones()[toolbarDockZoneIndex(toolbarDockTopLeft)]
	theme := dualHit(t, view, hitTheme)
	if err := view.Press(theme.X+theme.Width/2, theme.Y+theme.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(empty.X+empty.Width/2, empty.Y+empty.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(empty.X+empty.Width/2, empty.Y+empty.Height/2); err != nil {
		t.Fatal(err)
	}
	if got := state.toolbarDockZoneFor(toolbarWindow, "theme"); got != toolbarDockTopLeft {
		t.Fatalf("drop selected %q, want top-left", got)
	}
	left, tabs, right := dualHit(t, view, hitTheme), dualHit(t, view, hitNewTab), dualHit(t, view, hitWindowSettings)
	if left.X+left.Width > tabs.X || tabs.X+tabs.Width > right.X {
		t.Fatalf("top groups overlap tab controls: left=%v tabs=%v right=%v", left, tabs, right)
	}
	if err := view.RightClick(right.X+right.Width/2, right.Y+right.Height/2); err != nil {
		t.Fatal(err)
	}
	first, ok := view.Hit(state.messages.Toolbars.MoveTopLeft)
	if !ok || first.Bounds.Y < TitlebarHeight {
		t.Fatalf("first move action overlaps the native title bar: %v", first.Bounds)
	}
	if err := view.ClickLabel(state.messages.Toolbars.MoveTopLeft); err != nil {
		t.Fatal(err)
	}
	state.save()
	reopened := newTestState(t, options)
	if reopened.toolbarDockZoneFor(toolbarWindow, "settings") != toolbarDockTopLeft || reopened.toolbarDockZoneFor(toolbarWindow, "hosts") != "top" {
		t.Fatal("saved top-left and legacy top positions did not round-trip")
	}
	// Both groups contribute hidden actions to the same menu.
	for index, spec := range toolbarCatalog[toolbarWindow] {
		if index%2 == 0 {
			state.moveToolbarDockTool(spec.id, toolbarDockTopLeft, gfx.ID{}, false)
		}
	}
	if err := view.Resize(380, 800); err != nil {
		t.Fatal(err)
	}
	more := dualHit(t, view, hitToolbarDockMore)
	if err := view.Click(more.X+more.Width/2, more.Y+more.Height/2); err != nil {
		t.Fatal(err)
	}
	for _, group := range []*toolbarDockTopGroup{&state.toolbarDock.topLeft, &state.toolbarDock.topRight} {
		if len(group.tools) <= group.visible {
			t.Fatal("expected overflow from both top groups")
		}
		for _, tool := range group.tools[group.visible:] {
			if _, ok := view.Hit(tool.hint); !ok {
				t.Errorf("missing overflow action %q", tool.hint)
			}
		}
	}
}

func TestToolbarDockBottomLeftAndRightGroups(t *testing.T) {
	state, view, options := toolbarDockView(t)
	state.setTabOrientation(tabsVertical)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	drag := func(id gfx.ID, to gfx.Point) {
		t.Helper()
		box := dualHit(t, view, id)
		if err := view.Press(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Move(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
		if err := view.Release(to.X, to.Y); err != nil {
			t.Fatal(err)
		}
	}
	drag(hitConnExport, gfx.Point{X: 400, Y: 788})
	drag(hitTheme, gfx.Point{X: 1100, Y: 788})
	if state.toolbarDockZoneFor(toolbarWindow, "theme") != toolbarDockBottomRight {
		t.Fatal("right half did not select the right bottom group")
	}
	if box := dualHit(t, view, hitWindowSettings); box.Width > 0 {
		if err := view.RightClick(box.X+box.Width/2, box.Y+box.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.ClickLabel(state.messages.Toolbars.MoveBottomRight); err != nil {
			t.Fatal(err)
		}
	}
	assertAnchors := func() {
		t.Helper()
		left, right := dualHit(t, view, hitConnExport), dualHit(t, view, hitWindowSettings)
		bounds := state.toolbarDockBottomBounds(state.viewport, false)
		if left.X != bounds.X+4 || right.X+right.Width != bounds.X+bounds.Width-4 {
			t.Fatalf("bottom groups do not anchor to opposite edges: left=%+v right=%+v bounds=%+v", left, right, bounds)
		}
		if left.X+left.Width >= dualHit(t, view, hitTheme).X {
			t.Fatal("bottom groups lost their empty middle")
		}
	}
	assertAnchors()
	theme := dualHit(t, view, hitTheme)
	drag(hitWindowSettings, gfx.Point{X: theme.X - 1, Y: 788})
	if dualHit(t, view, hitWindowSettings).X >= dualHit(t, view, hitTheme).X {
		t.Fatal("right group did not reorder")
	}
	toolbarDockShot(t, view, "13-bottom-left-right")
	// Move across the middle between the groups with the keyboard.
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: hitConnExport, Key: gfx.KeyRight})
	if !result.Handled || result.Focus != hitWindowSettings {
		t.Fatalf("bottom group keyboard traversal: %+v", result)
	}
	drag(hitWindowSettings, gfx.Point{X: 400, Y: 788})
	if state.toolbarDockZoneFor(toolbarWindow, "settings") != toolbarDockBottom {
		t.Fatal("crossing the middle did not move between bottom groups")
	}
	for _, orientation := range []tabOrientation{tabsHorizontal, tabsVertical} {
		state.setTabOrientation(orientation)
		if err := view.Resize(1000, 700); err != nil {
			t.Fatal(err)
		}
		box := dualHit(t, view, hitTheme)
		if box.X+box.Width != 996 || box.Y < 660 {
			t.Fatalf("right group did not follow resized edge: %+v", box)
		}
	}
	state.save()
	reopened := newTestState(t, options)
	if !reflect.DeepEqual(state.toolbars.snapshot(), reopened.toolbars.snapshot()) {
		t.Fatal("bottom groups did not survive restart")
	}
	// Both groups overflow independently in a narrow window.
	for _, spec := range toolbarCatalog[toolbarTerminal] {
		state.moveToolbarDockTool(spec.id, toolbarDockBottom, gfx.ID{}, true)
	}
	for _, spec := range toolbarCatalog[toolbarWindow] {
		state.moveToolbarDockTool(spec.id, toolbarDockBottomRight, gfx.ID{}, true)
	}
	if err := view.Resize(560, 420); err != nil {
		t.Fatal(err)
	}
	for i, viewport := range state.toolbarDock.bottomViewports {
		if err := view.Scroll(gfx.ScrollEvent{X: viewport.X + viewport.Width/2, Y: viewport.Y + 8, DeltaY: 1000}); err != nil {
			t.Fatal(err)
		}
		if state.toolbarDock.bottomScroll[i] <= 0 {
			t.Fatalf("bottom group %d could not scroll", i)
		}
	}
	toolbarDockShot(t, view, "14-bottom-groups-overflow")
}

// TestToolbarDockZoneSelectFitsEveryLabel keeps the dock zone dropdown wide
// enough for the longest zone name, in each language: a fixed width held the
// Chinese "顶部" and cut off the English "Bottom (right)".
func TestToolbarDockZoneSelectFitsEveryLabel(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		dir := testProfileDir(t)
		state := newTestState(t, Options{StatePath: filepath.Join(dir, "state.json"), KnownHostsPath: filepath.Join(dir, "known_hosts")})
		state.setLanguage(language)
		state.Click(hitHostsLocalTerminal)
		state.Wake()
		// Give the rows different zones so every label is painted.
		for i, spec := range toolbarCatalog[toolbarTerminal] {
			state.moveToolbarDockTool(spec.id, toolbarZoneChoices[i%len(toolbarZoneChoices)], gfx.ID{}, false)
		}
		state.openToolbarSettings(toolbarTerminal)
		view, err := headless.Open(app.Config{Width: 1200, Height: 800, Tree: Tree(), Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key, OnShortcut: state.Shortcut, OnScroll: state.Scroll, OnResize: state.Resize}, nil, headless.Options{ReferenceText: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			view.Close()
			t.Fatal(err)
		}
		labels := map[string]bool{}
		for _, zone := range toolbarZoneChoices {
			labels[state.toolbarDockZoneLabel(zone)] = true
		}
		for _, problem := range headless.CheckLayout(view.Snapshot()) {
			if labels[problem.Text] {
				t.Errorf("%s: %q is %s in its dropdown: %s", language, problem.Text, problem.Kind, problem.Detail)
			}
		}
		view.Close()
	}
}

func TestToolbarDockPresenceMatchesThePaintedTerminalTools(t *testing.T) {
	size := gfx.Size{Width: 1200, Height: 800}
	for _, spec := range toolbarCatalog[toolbarTerminal] {
		t.Run(spec.key, func(t *testing.T) {
			state, _, _, _ := liveSession(t)
			state.activeSection = sectionTerminal
			state.terminalToolbarPosition = terminalToolbarRight
			// The side rails are what this test reads, so the Files tools take one.
			state.moveToolbarDockTool(spec.id, state.railToolbarDockZoneFor(toolbarTerminal, spec.key), gfx.ID{}, false)
			entries := state.toolbars.customize(toolbarTerminal)
			for index := range entries {
				entries[index].Enabled = entries[index].Key == spec.key
			}
			state.Resize(size)
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			// 0 is the left side, 1 the right.
			var painted [2]bool
			for _, other := range toolbarCatalog[toolbarTerminal] {
				hit, ok := hitByID(&canvas, other.id)
				if !ok {
					continue
				}
				if hit.Bounds.X+hit.Bounds.Width/2 < size.Width/2 {
					painted[0] = true
				} else {
					painted[1] = true
				}
			}
			for _, side := range []struct {
				left bool
				at   int
			}{{true, 0}, {false, 1}} {
				reserved := state.toolbarDockSideReserveFor(side.left, true) > 0
				if reserved != painted[side.at] {
					t.Fatalf("%s: reserve(left=%v)=%v, painted=%v", spec.key, side.left, reserved, painted[side.at])
				}
			}
		})
	}
}

func TestToolbarDockDisabledToolMenuAndDrag(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	if len(session.term.recording.events) != 0 {
		t.Fatal("fixture should start without recording events")
	}
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)

	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	hit, ok := hitByID(&canvas, hitTerminalRecordingExport)
	if !ok {
		t.Fatal("export-recording is not painted")
	}
	if !hit.Disabled {
		t.Fatal("export-recording should be disabled when there are no recording events")
	}
	if initialZone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); initialZone != toolbarDockSideTop {
		t.Fatalf("export-recording initial zone = %s, want side-top", initialZone)
	}

	// 1. Right-click context menu on disabled export button.
	// Since the button is disabled, Viva's hit-tester skips it, so Target is 0.
	point := gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
	result := state.Pointer(gfx.PointerEvent{
		Kind:     gfx.PointerDown,
		Button:   gfx.PointerButtonSecondary,
		Target:   gfx.ID{},
		X:        point.X,
		Y:        point.Y,
		Viewport: size,
	})
	if !result.Handled {
		t.Fatal("secondary press on disabled tool was not handled")
	}
	if !state.toolbarDock.menu || state.toolbarDock.menuTool != hitTerminalRecordingExport {
		t.Fatalf("right-clicking disabled tool did not open its menu: menu=%v tool=%v", state.toolbarDock.menu, state.toolbarDock.menuTool)
	}
	state.toolbarDock.menu = false
	state.chooseToolbarDockMenu(hitToolbarDockTop)
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); zone != toolbarDockTop {
		t.Fatalf("moved zone = %s, want %s", zone, toolbarDockTop)
	}

	// 2. Drag-and-drop on disabled export button from top bar to bottom strip.
	canvas.Reset()
	state.Paint(&canvas, size)
	topHit, ok := hitByID(&canvas, hitTerminalRecordingExport)
	if !ok || topHit.Bounds.Y >= windowBarHeight {
		t.Fatalf("export button did not move to top bar: %+v", topHit)
	}
	if !topHit.Disabled {
		t.Fatal("moved export button should still be disabled")
	}

	start := gfx.Point{X: topHit.Bounds.X + topHit.Bounds.Width/2, Y: topHit.Bounds.Y + topHit.Bounds.Height/2}
	downResult := state.Pointer(gfx.PointerEvent{
		Kind:     gfx.PointerDown,
		Button:   gfx.PointerButtonPrimary,
		Target:   gfx.ID{},
		X:        start.X,
		Y:        start.Y,
		Viewport: size,
	})
	if !downResult.Handled {
		t.Fatal("primary press on disabled tool was not handled")
	}
	if !state.toolbarDock.drag.pressed {
		t.Fatal("primary press on disabled tool did not set drag.pressed")
	}

	bottom := state.toolbarDockBottomBounds(size, true)
	to := gfx.Point{X: bottom.X + bottom.Width/4, Y: bottom.Y + bottom.Height/2}
	state.Pointer(gfx.PointerEvent{
		Kind:     gfx.PointerMove,
		X:        to.X,
		Y:        to.Y,
		Viewport: size,
	})
	if !state.toolbarDock.drag.active {
		t.Fatal("dragging disabled tool did not become active")
	}
	upResult := state.Pointer(gfx.PointerEvent{
		Kind:     gfx.PointerUp,
		Button:   gfx.PointerButtonPrimary,
		X:        to.X,
		Y:        to.Y,
		Viewport: size,
	})
	if !upResult.Handled {
		t.Fatal("drop on bottom strip was not handled")
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); zone != toolbarDockBottom {
		t.Fatalf("dropped zone = %s, want %s", zone, toolbarDockBottom)
	}

	// 3. Simple click on disabled export button without drag.
	canvas.Reset()
	state.Paint(&canvas, size)
	bottomHit, ok := hitByID(&canvas, hitTerminalRecordingExport)
	if !ok || bottomHit.Bounds.Y < size.Height-state.terminalToolbarMetrics().railExtent {
		t.Fatalf("export button not found on bottom strip: %+v", bottomHit)
	}
	clickPoint := gfx.Point{X: bottomHit.Bounds.X + bottomHit.Bounds.Width/2, Y: bottomHit.Bounds.Y + bottomHit.Bounds.Height/2}
	state.Pointer(gfx.PointerEvent{
		Kind:     gfx.PointerDown,
		Button:   gfx.PointerButtonPrimary,
		Target:   gfx.ID{},
		X:        clickPoint.X,
		Y:        clickPoint.Y,
		Viewport: size,
	})
	clickUp := state.Pointer(gfx.PointerEvent{
		Kind:     gfx.PointerUp,
		Button:   gfx.PointerButtonPrimary,
		Target:   gfx.ID{},
		X:        clickPoint.X,
		Y:        clickPoint.Y,
		Viewport: size,
	})
	if !clickUp.Handled {
		t.Fatal("click release on disabled tool should be handled")
	}
	if state.toolbarDock.drag.active {
		t.Fatal("click should not activate drag")
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); zone != toolbarDockBottom {
		t.Fatalf("click changed zone to %s", zone)
	}
}

func TestToolbarDockTopDisabledToolWindowAndInteraction(t *testing.T) {
	now := time.Second
	state, _, _ := liveRecordingSession(t, &now)
	state.moveToolbarDockTool(hitTerminalRecordingExport, toolbarDockTop, gfx.ID{}, true)
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	view, err := headless.Open(app.Config{
		Width: 1200, Height: 800, WindowMode: app.WindowCustomTitlebar, TitlebarHeight: TitlebarHeight,
		Tree: Tree(), Invalidator: &invalidator, Paint: state.Paint, OnPointer: state.Pointer,
	}, nil, headless.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitTerminalRecordingExport)
	if !ok {
		t.Fatal("not painted")
	}
	pressKind := view.Driver().PressAt(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2)
	if pressKind == app.PressMove {
		t.Fatal("top disabled tool should not move the window")
	}

	x, y := hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := view.RightClick(x, y); err != nil {
		t.Fatal(err)
	}
	if !state.toolbarDock.menu || state.toolbarDock.menuTool != hitTerminalRecordingExport {
		t.Fatalf("right click did not open menu at top: menu=%v tool=%v", state.toolbarDock.menu, state.toolbarDock.menuTool)
	}
	if err := view.ClickLabel(state.messages.Toolbars.MoveSideTop); err != nil {
		t.Fatal(err)
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); zone != toolbarDockSideTop {
		t.Fatalf("moved zone = %s, want side-top", zone)
	}

	// Move back to top and test dragging.
	state.moveToolbarDockTool(hitTerminalRecordingExport, toolbarDockTop, gfx.ID{}, true)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	hit, ok = hitByIDSnapshot(view.Snapshot().Hits, hitTerminalRecordingExport)
	if !ok {
		t.Fatal("not painted at top")
	}
	x, y = hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(1180, 200); err != nil {
		t.Fatal(err)
	}
	if !state.toolbarDock.drag.active {
		t.Fatal("dragging from top bar did not start")
	}
	if err := view.Release(1180, 200); err != nil {
		t.Fatal(err)
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); zone != toolbarDockSideTop {
		t.Fatalf("dragged from top zone = %s, want side-top", zone)
	}

	// Test simple click at top bar without moving: should not move window, should not move tool.
	state.moveToolbarDockTool(hitTerminalRecordingExport, toolbarDockTop, gfx.ID{}, true)
	if err := view.Resize(1200, 800); err != nil {
		t.Fatal(err)
	}
	hit, ok = hitByIDSnapshot(view.Snapshot().Hits, hitTerminalRecordingExport)
	if !ok {
		t.Fatal("not painted at top")
	}
	x, y = hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2
	if err := view.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "export-recording"); zone != toolbarDockTop {
		t.Fatalf("click changed zone = %s", zone)
	}
}

// A press that carries a target of its own — an open menu's dismiss layer, one
// of its rows — must reach that control even where a disabled dock tool's
// bounds lie under it. The dock used to match such presses by position alone,
// so the menu never saw them and could not be dismissed from over the tool.
func TestToolbarDockDisabledToolYieldsToTargetedPresses(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)

	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	hit, ok := hitByID(&canvas, hitTerminalRecordingExport)
	if !ok || !hit.Disabled {
		t.Fatal("export-recording should be painted disabled")
	}
	point := gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}

	state.tabMenu.open = true
	// The menu is the page's now and dismisses itself in the paint that reads the
	// press; the dock must leave a press that names another control alone.
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary,
		Target: hitTabMenuDismiss, X: point.X, Y: point.Y, Viewport: size,
	})
	if state.toolbarDock.menu {
		t.Fatal("press on an open menu's dismiss layer opened the dock menu")
	}
	if state.toolbarDock.drag.pressed {
		t.Fatal("press on an open menu's dismiss layer armed a dock drag")
	}
}
