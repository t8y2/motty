package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// setPanelSide docks panel at a side the way the user does: by putting the
// tools that open it in that side's rail.
func setPanelSide(t *testing.T, state *State, panel sidePanel, left bool) {
	t.Helper()
	zone := toolbarDockSideTop
	if left {
		zone = toolbarDockLeftTop
	}
	group, key := panel.tool()
	state.placePanelTools(group, panelCompanions(key), zone)
	state.refitToolbarDock()
	if state.panelOnLeft(panel) != left {
		t.Fatalf("panel %d is not at the left=%v side after its tools moved", panel, left)
	}
}

// Each panel opens beside its tool: in the left rail at the left, in the right
// rail at the right, and at its own side while the tool is in a bar.
func TestAPanelFollowsItsToolBetweenTheRails(t *testing.T) {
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
		}
		for _, zone := range []toolbarDockZone{toolbarDockTop, toolbarDockBottom} {
			state.placePanelTools(group, []string{key}, zone)
			if state.panelOnLeft(panel) != panel.leftByDefault() {
				t.Fatalf("panel %d with its tool in %q is not at its default side", panel, zone)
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
		if state.panelOnLeft(sidePanelFiles) == sessionLeft || state.panelOnLeft(sidePanelMonitor) != sessionLeft {
			t.Fatalf("position %v: the panels do not follow their tools", position)
		}
	}
}

// The header's move button moves the tools, and with them the panel, so the
// tool and the panel never disagree; the full file manager goes with the files
// panel's own tool.
func TestMovingAPanelMovesItsTools(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	state.Click(contextID(hitSFTPPanelSide))
	if state.panelOnLeft(sidePanelFiles) {
		t.Fatal("the files panel did not move to the right")
	}
	for _, key := range []string{"files", "file-transfer"} {
		if zone := state.toolbarDockZoneFor(toolbarTerminal, key); !toolbarDockVertical(zone) || toolbarDockLeft(zone) {
			t.Fatalf("%s is in %q after its panel moved right", key, zone)
		}
	}
	state.Click(contextID(hitSFTPPanelSide))
	if !state.panelOnLeft(sidePanelFiles) || !toolbarDockLeft(state.toolbarDockZoneFor(toolbarTerminal, "files")) {
		t.Fatal("the files panel and its tool did not come back to the left together")
	}
	restarted := newTestState(t, state.options)
	if !restarted.panelOnLeft(sidePanelFiles) {
		t.Fatal("the next start lost the files panel's side")
	}
}

// A file from before the panels followed their tools keeps them where they
// were: the sides it held move the tools there, once, and the record of it
// travels with the tools so no later start moves them again.
func TestAStateFileFromBeforePanelSidesKeepsThePanelsWhereTheyWere(t *testing.T) {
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
	if zone := state.toolbarDockZoneFor(toolbarTerminal, "files"); toolbarDockLeft(zone) {
		t.Fatalf("the files tool is in %q, not beside its panel", zone)
	}
	// The user moves it now; a later start must not undo that.
	setPanelSide(t, state, sidePanelFiles, true)
	state.save()
	if restarted := newTestState(t, options); !restarted.panelOnLeft(sidePanelFiles) {
		t.Fatal("a later start migrated the panel sides again")
	}

	// The workspace on screen decides over the setting new workspaces took.
	direct := newTestState(t, testOptions(t))
	moved := direct.migratePanelSides(savedState{
		Toolbars: &savedToolbars{},
		Deck: &layoutcore.DeckDTO{ActiveWorkspace: 2, Workspaces: []layoutcore.WorkspaceDTO{
			{ID: 1, Context: layoutcore.ContextStateDTO{Kind: layoutcore.ContextSFTP}},
			{ID: 2, Context: layoutcore.ContextStateDTO{Kind: layoutcore.ContextSFTP, Side: layoutcore.ContextRight, MonitorLeft: true}},
		}},
	})
	if !moved || direct.panelOnLeft(sidePanelFiles) || !direct.panelOnLeft(sidePanelMonitor) {
		t.Fatal("the active workspace's sides were not kept")
	}
	if direct.migratePanelSides(savedState{Toolbars: &savedToolbars{}, SFTPPanelSide: "right"}) {
		t.Fatal("a second migration ran")
	}
	if snapshot := direct.toolbars.snapshot(); snapshot == nil || !snapshot.PanelSides {
		t.Fatal("the tools' record does not say the panels follow them")
	}
}

// A computer that changed nothing writes no record of the tools: the migration
// has nothing to keep, and must not outrank another device's tools.
func TestAFirstStartRecordsNoTools(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	if state.migratePanelSides(savedState{}) {
		t.Fatal("a first start migrated panel sides")
	}
	if state.toolbars.dock != nil || state.toolbars.snapshot() != nil {
		t.Fatal("a first start made a record of the tools")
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
		state.aiPanelPointerGesture(gfx.PointerEvent{Kind: gfx.PointerDown, Target: hitAIDivider, Button: gfx.PointerButtonPrimary, X: edge, Y: 300, Viewport: size})
		state.aiPanelPointerGesture(gfx.PointerEvent{Kind: gfx.PointerMove, Captured: true, X: edge + toward, Y: 300, Viewport: size})
		state.aiPanelPointerGesture(gfx.PointerEvent{Kind: gfx.PointerUp, X: edge + toward, Y: 300, Viewport: size})
		paintAt(state, size)
		if after := state.ai.panel.rect.Width; after <= before {
			t.Fatalf("left=%v: dragging the assistant's divider toward the terminals took it from %v to %v", left, before, after)
		}

		before = state.hostsPanel.bounds.Width
		edge = state.hostsPanel.bounds.X
		if left {
			edge += before
		}
		state.hostsPanelPointer(gfx.PointerEvent{Kind: gfx.PointerDown, Target: hitHostsPanelDivider, Button: gfx.PointerButtonPrimary, X: edge, Y: 300, Viewport: size})
		state.hostsPanelPointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: edge + toward, Y: 300, Viewport: size})
		state.hostsPanelPointer(gfx.PointerEvent{Kind: gfx.PointerUp, X: edge + toward, Y: 300, Viewport: size})
		paintAt(state, size)
		if after := state.hostsPanel.bounds.Width; after <= before {
			t.Fatalf("left=%v: dragging the hosts panel's divider toward the terminals took it from %v to %v", left, before, after)
		}
	}
}
