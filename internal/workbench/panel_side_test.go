package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// setPanelSide docks panel at a side the way the user does: by choosing its edge.
func setPanelSide(t *testing.T, state *State, panel sidePanel, left bool) {
	t.Helper()
	edge := components.DockRight
	if left {
		edge = components.DockLeft
	}
	state.setPanelEdge(panel, edge)
	if state.panelOnLeft(panel) != left {
		t.Fatalf("panel %d is not at the left=%v side after it was docked there", panel, left)
	}
}

// A panel stands where it was docked, wherever its tool is: moving the tool
// between the rails and the bars leaves the panel on its edge.
func TestAPanelStaysOnItsEdgeWhereverItsToolIs(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, panel := range []sidePanel{sidePanelHosts, sidePanelFiles, sidePanelMonitor, sidePanelNotes, sidePanelAssistant} {
		group, key := panel.tool()
		if _, ok := toolbarSpecFor(group, key); !ok {
			t.Fatalf("panel %d names no tool %q", panel, key)
		}
		if state.panelOnLeft(panel) != panel.leftByDefault() {
			t.Fatalf("panel %d is not at its default side on a fresh start", panel)
		}
		for _, left := range []bool{true, false, true} {
			setPanelSide(t, state, panel, left)
			for _, zone := range []toolbarDockZone{toolbarDockLeftTop, toolbarDockSideTop, toolbarDockTop, toolbarDockBottom} {
				state.placePanelTools(group, []string{key}, zone)
				if state.panelOnLeft(panel) != left {
					t.Fatalf("panel %d moved with its tool to %q", panel, zone)
				}
			}
		}
	}
}

// By default the files panel's tools stand in the top bar, so the panel keeps
// its default side at the left, and the other session tools at the right. Put in
// a rail, the files tools stand opposite the session's tools: the terminal
// toolbar position mirrors the two, and a tool moved by hand keeps its place.
func TestTheFilesToolsStandOppositeTheSessionTools(t *testing.T) {
	state := newTestState(t, testOptions(t))
	side := func(key string) bool { return toolbarDockLeft(state.toolbarDockZoneFor(toolbarTerminal, key)) }
	for _, key := range []string{"files", "file-transfer"} {
		if got := state.toolbarDockZoneFor(toolbarTerminal, key); got != toolbarDockTop {
			t.Fatalf("%s starts in %s, want the top bar", key, got)
		}
	}
	if side("resources") || side("notes") || !state.panelOnLeft(sidePanelFiles) {
		t.Fatal("the other session tools are not at the right, or the files panel left its default side")
	}
	state.ensureToolbarDock()
	state.placePanelTools(toolbarTerminal, []string{"files", "file-transfer"}, state.railToolbarDockZoneFor(toolbarTerminal, "files"))
	for _, position := range []terminalToolbarPosition{terminalToolbarLeft, terminalToolbarLeft, terminalToolbarRight} {
		state.terminalToolbarPosition = position
		state.applyTerminalToolbarPosition()
		sessionLeft := position == terminalToolbarLeft
		if side("resources") != sessionLeft || side("files") == sessionLeft || side("file-transfer") == sessionLeft {
			t.Fatalf("position %v: resources left=%v, files left=%v", position, side("resources"), side("files"))
		}
	}
}

// Moving a panel leaves its tools where they are, and is what the next start
// shows.
func TestMovingAPanelLeavesItsToolsAndIsRemembered(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	before := state.toolbarDockZoneFor(toolbarTerminal, "files")
	state.flipPanelSide(sidePanelFiles)
	if state.panelOnLeft(sidePanelFiles) {
		t.Fatal("the files panel did not move to the right")
	}
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "files"); zone != before {
		t.Fatalf("the files tool moved from %q to %q with its panel", before, zone)
	}
	restarted := newTestState(t, state.options)
	if restarted.panelOnLeft(sidePanelFiles) {
		t.Fatal("the next start lost the files panel's side")
	}
	state.flipPanelSide(sidePanelFiles)
	if restarted = newTestState(t, state.options); !restarted.panelOnLeft(sidePanelFiles) {
		t.Fatal("the next start lost the files panel's return to the left")
	}
}

// A panel docked at the bottom is remembered with the height it was given.
func TestABottomPanelKeepsItsHeight(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setPanelEdge(sidePanelAssistant, components.DockBottom)
	state.panelDocks[sidePanelAssistant].height = 310
	state.save()
	restarted := newTestState(t, state.options)
	if restarted.panelEdge(sidePanelAssistant) != components.DockBottom || restarted.panelDocks[sidePanelAssistant].height != 310 {
		t.Fatalf("restored %+v", restarted.panelDocks[sidePanelAssistant])
	}
}

// A file from before panels had edges of their own keeps them where they were:
// the sides it held become edges, once, and the record that says so keeps a later
// start from reading the tools again.
func TestAStateFileFromBeforePanelEdgesKeepsThePanelsWhereTheyWere(t *testing.T) {
	_, options := newWorld(t)
	saved := savedState{
		Hosts: sampleHosts, SFTPPanelSide: "right",
		Toolbars: &savedToolbars{Position: "right"},
	}
	if err := saveState(options.StatePath, saved); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if state.panelOnLeft(sidePanelFiles) || state.panelOnLeft(sidePanelMonitor) {
		t.Fatal("the files panel left the right side it was set to, or the monitor moved")
	}
	// The user moves it now; a later start must not undo that.
	setPanelSide(t, state, sidePanelFiles, true)
	state.save()
	if restarted := newTestState(t, options); !restarted.panelOnLeft(sidePanelFiles) {
		t.Fatal("a later start migrated the panel sides again")
	}

	// The workspace on screen decides over the setting new workspaces took.
	direct := newTestState(t, testOptions(t))
	moved := direct.migratePanelDocks(savedState{
		Toolbars: &savedToolbars{},
		Deck: &layoutcore.DeckDTO{ActiveWorkspace: 2, Workspaces: []layoutcore.WorkspaceDTO{
			{ID: 1, Context: layoutcore.ContextStateDTO{Kind: layoutcore.ContextSFTP}},
			{ID: 2, Context: layoutcore.ContextStateDTO{Kind: layoutcore.ContextSFTP, Side: layoutcore.ContextRight, MonitorLeft: true}},
		}},
	})
	if !moved || direct.panelOnLeft(sidePanelFiles) || !direct.panelOnLeft(sidePanelMonitor) {
		t.Fatal("the active workspace's sides were not kept")
	}
	if direct.migratePanelDocks(savedState{PanelDocks: &savedPanelDocks{}, Toolbars: &savedToolbars{}, SFTPPanelSide: "right"}) {
		t.Fatal("a second migration ran")
	}
}

// A file written while panels followed their tools keeps each panel beside its
// tool, once.
func TestAFileFromWhenPanelsFollowedTheirToolsKeepsThemBesideTheirTools(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.placePanelTools(toolbarWindow, []string{"assistant"}, toolbarDockLeftTop)
	state.placePanelTools(toolbarTerminal, []string{"resources"}, toolbarDockLeftTop)
	if !state.migratePanelDocks(savedState{Toolbars: &savedToolbars{PanelSides: true}}) {
		t.Fatal("the panels were not docked")
	}
	if !state.panelOnLeft(sidePanelAssistant) || !state.panelOnLeft(sidePanelMonitor) || !state.panelOnLeft(sidePanelFiles) {
		t.Fatal("the panels did not stay beside their tools")
	}
}

// A computer that changed nothing has every panel at its default edge and
// records no migration.
func TestAFirstStartMigratesNothing(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if state.migratePanelDocks(savedState{}) {
		t.Fatal("a first start migrated panel edges")
	}
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if state.panelDocks[panel].set {
			t.Fatalf("panel %d has an edge of its own on a first start", panel)
		}
	}
}

// The panels that had one fixed side dock at either now. On both sides each
// stays inside the window, apart from the terminals and from the others, at the
// terminals' side its tool names.
func TestPanelsDockAtEitherSideWithoutOverlap(t *testing.T) {
	size := gfx.Size{Width: 2200, Height: 900}
	for _, left := range []bool{true, false} {
		t.Run(fmt.Sprintf("left=%v", left), func(t *testing.T) {
			state, _ := panelState(t, nil)
			for _, panel := range []sidePanel{sidePanelHosts, sidePanelAssistant, sidePanelNotes} {
				setPanelSide(t, state, panel, left)
			}
			state.Click(hitHostsPanel)
			state.Click(hitNotesPanel)
			state.setAIPanelOpen(true)
			paintAt(state, size)
			if state.ai.panel.mode != aiPanelDocked {
				t.Fatalf("the assistant is not docked: mode %v", state.ai.panel.mode)
			}
			terminals := state.workspacePixelBounds(size)
			panels := map[string]gfx.Rect{
				"hosts": state.hostsPanel.bounds, "assistant": state.ai.panel.rect, "notes": state.noteSidebarState().bounds,
			}
			for name, rect := range panels {
				if rect.Width <= 0 || rect.X < 0 || rect.X+rect.Width > size.Width {
					t.Fatalf("%s is outside the window: %+v", name, rect)
				}
				if left && rect.X+rect.Width > terminals.X || !left && rect.X < terminals.X+terminals.Width {
					t.Fatalf("%s %+v is not at the left=%v side of the terminals %+v", name, rect, left, terminals)
				}
				for other, next := range panels {
					if other != name && rect.X < next.X+next.Width && next.X < rect.X+rect.Width {
						t.Fatalf("%s %+v overlaps %s %+v", name, rect, other, next)
					}
				}
			}
		})
	}
}

// A divider widens its panel when it is dragged away from the panel's edge of
// the window, on either side.
func TestPanelDividersPullTowardTheTerminals(t *testing.T) {
	size := gfx.Size{Width: 2200, Height: 900}
	for _, left := range []bool{true, false} {
		state, _ := panelState(t, nil)
		setPanelSide(t, state, sidePanelAssistant, left)
		setPanelSide(t, state, sidePanelHosts, left)
		state.Click(hitHostsPanel)
		state.setAIPanelOpen(true)
		paintAt(state, size)
		toward := float32(60)
		if !left {
			toward = -toward
		}

		before := state.ai.panel.rect.Width
		edge := state.ai.panel.rect.X
		if left {
			edge += before
		}
		state.dockDividerPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Target: hitAIDivider, Button: gfx.PointerButtonPrimary, X: edge, Y: 300, Viewport: size})
		state.dockDividerPointer(gfx.PointerEvent{Kind: gfx.PointerMove, Captured: true, X: edge + toward, Y: 300, Viewport: size})
		state.dockDividerPointer(gfx.PointerEvent{Kind: gfx.PointerUp, X: edge + toward, Y: 300, Viewport: size})
		paintAt(state, size)
		if after := state.ai.panel.rect.Width; after <= before {
			t.Fatalf("left=%v: dragging the assistant's divider toward the terminals took it from %v to %v", left, before, after)
		}

		before = state.hostsPanel.bounds.Width
		edge = state.hostsPanel.bounds.X
		if left {
			edge += before
		}
		state.dockDividerPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Target: hitHostsPanelDivider, Button: gfx.PointerButtonPrimary, X: edge, Y: 300, Viewport: size})
		state.dockDividerPointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: edge + toward, Y: 300, Viewport: size})
		state.dockDividerPointer(gfx.PointerEvent{Kind: gfx.PointerUp, X: edge + toward, Y: 300, Viewport: size})
		paintAt(state, size)
		if after := state.hostsPanel.bounds.Width; after <= before {
			t.Fatalf("left=%v: dragging the hosts panel's divider toward the terminals took it from %v to %v", left, before, after)
		}
	}
}
