package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"

	layoutcore "motty/internal/workspace"
)

// dockPanelsFixture is a live terminal workspace with a files view ready and
// the assistant and monitor open at the widths the issue reported, before the
// files panel is shown.
func dockPanelsFixture(t testing.TB, width, height float32) (*State, *Session, gfx.Size) {
	t.Helper()
	state, session, _, _ := openTestSFTP(t)
	state.collapseFilesPanel()
	size := gfx.Size{Width: width, Height: height}
	state.Resize(size)
	state.setAIPanelOpen(true)
	session.stats = &remoteStatsView{state: remoteStatsUnsupported}
	state.showMonitor()
	state.resizeMonitor(437)
	id := state.deck.ActiveWorkspace()
	if !state.aiPanelVisible() || !state.monitorShown(id) || state.monitorDrawer(size) {
		t.Fatalf("fixture: assistant open=%v monitor open=%v drawer=%v", state.aiPanelVisible(), state.monitorShown(id), state.monitorDrawer(size))
	}
	if !state.monitorAndAICanCoexist(id, size) {
		t.Fatal("fixture: assistant and monitor do not coexist before files open")
	}
	return state, session, size
}

func showFilesAt(t testing.TB, state *State, session *Session, width float32) {
	t.Helper()
	id := state.deck.ActiveWorkspace()
	context, ok := state.deck.Context(id)
	if !ok {
		t.Fatal("workspace has no context")
	}
	context.Kind, context.Width = layoutcore.ContextSFTP, width
	if err := state.deck.SetContext(id, context); err != nil {
		t.Fatal(err)
	}
	state.showFilesPanel(session)
}

// TestOpeningFilesPanelReconcilesAssistantAndMonitor guards issue #3182: when
// the files panel opens in a window where the assistant, the monitor and the
// files panel no longer fit side by side, the assistant closes and the monitor
// and files panel dock. Before the fix the monitor fell back to a modal drawer
// over the window while the open files panel was not painted at all.
func TestOpeningFilesPanelReconcilesAssistantAndMonitor(t *testing.T) {
	t.Run("tight window closes the assistant", func(t *testing.T) {
		// 1280 wide leaves between 1200 and 1280 for the workspace: 440 files,
		// 380 assistant, 437 monitor and the minimum 240 terminal cannot all share it.
		state, session, size := dockPanelsFixture(t, 1280, 900)
		showFilesAt(t, state, session, 440)

		id := state.deck.ActiveWorkspace()
		if state.aiPanelVisible() {
			t.Fatal("assistant stayed open after the files panel left no room for all three")
		}
		if !state.monitorShown(id) || !state.filesPanelShown() {
			t.Fatalf("monitor open=%v files open=%v, want both", state.monitorShown(id), state.filesPanelShown())
		}
		plan := state.workspaceDockPlan(id, size)
		if !plan.docked(sidePanelFiles) || !plan.docked(sidePanelMonitor) {
			t.Fatalf("files docked=%v monitor docked=%v, want both docked", plan.docked(sidePanelFiles), plan.docked(sidePanelMonitor))
		}
		if state.monitorDrawer(size) {
			t.Fatal("monitor fell back to a drawer with room beside the files panel")
		}
		if plan.content.Width < minPaneWidth {
			t.Fatalf("terminal width %v below the minimum %v", plan.content.Width, minPaneWidth)
		}

		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		if _, ok := hitByID(&canvas, hitContextDivider); !ok {
			t.Fatal("the open files panel was not painted")
		}
		if _, ok := hitByID(&canvas, hitMonitorDivider); !ok {
			t.Fatal("the monitor was not painted as a docked panel")
		}
		if _, ok := hitByID(&canvas, hitAIClose); ok {
			t.Fatal("the closed assistant still painted its controls")
		}
		for _, hit := range canvas.Hits() {
			if hit.Backdrop {
				t.Fatalf("a drawer backdrop covered the workspace after the files panel opened: %+v", hit)
			}
		}
	})

	t.Run("wide window keeps all three", func(t *testing.T) {
		state, session, size := dockPanelsFixture(t, 2000, 900)
		showFilesAt(t, state, session, 440)

		id := state.deck.ActiveWorkspace()
		if !state.aiPanelVisible() || !state.monitorShown(id) || !state.filesPanelShown() {
			t.Fatalf("assistant open=%v monitor open=%v files open=%v, want all three", state.aiPanelVisible(), state.monitorShown(id), state.filesPanelShown())
		}
		plan := state.workspaceDockPlan(id, size)
		for _, panel := range []sidePanel{sidePanelAssistant, sidePanelMonitor, sidePanelFiles} {
			if !plan.docked(panel) {
				t.Fatalf("panel %d is not docked on the wide window", panel)
			}
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		for _, hit := range []gfx.ID{hitAIClose, hitMonitorClose, hitContextDivider} {
			if _, ok := hitByID(&canvas, hit); !ok {
				t.Fatalf("wide window is missing control %v", hit)
			}
		}
		for _, hit := range canvas.Hits() {
			if hit.Backdrop {
				t.Fatalf("a drawer backdrop covered the wide window: %+v", hit)
			}
		}
	})
}

// TestOpeningFilesPanelClosesMonitorThatCannotDockBesideIt covers the same
// rule without the assistant: the files panel the user opened stays visible,
// and a monitor that cannot dock beside it closes instead of turning into a
// modal drawer that hides the files panel.
func TestOpeningFilesPanelClosesMonitorThatCannotDockBesideIt(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.collapseFilesPanel()
	size := gfx.Size{Width: 900, Height: 900}
	state.Resize(size)
	session.stats = &remoteStatsView{state: remoteStatsUnsupported}
	state.showMonitor()
	id := state.deck.ActiveWorkspace()
	if !state.monitorShown(id) || state.monitorDrawer(size) {
		t.Fatal("test setup: monitor should dock alone")
	}

	showFilesAt(t, state, session, 600)

	if state.monitorShown(id) {
		t.Fatal("monitor stayed open where it cannot dock beside the files panel")
	}
	if !state.filesPanelShown() {
		t.Fatal("files panel did not stay open")
	}
	plan := state.workspaceDockPlan(id, size)
	if !plan.docked(sidePanelFiles) || plan.content.Width < minPaneWidth {
		t.Fatalf("files docked=%v terminal width=%v, want a docked files panel and usable terminal", plan.docked(sidePanelFiles), plan.content.Width)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitContextDivider); !ok {
		t.Fatal("the open files panel was not painted")
	}
	if _, ok := hitByID(&canvas, hitMonitorClose); ok {
		t.Fatal("the closed monitor still painted its controls")
	}
	for _, hit := range canvas.Hits() {
		if hit.Backdrop {
			t.Fatalf("a drawer backdrop covered the workspace after the files panel opened: %+v", hit)
		}
	}
}

// TestMovingAssistantToACrowdedEdgeKeepsItAndClosesMonitor checks that a panel
// move that refits the workspace keeps the panel the user moved and lets the
// conflicting monitor yield, rather than closing the moved assistant.
func TestMovingAssistantToACrowdedEdgeKeepsItAndClosesMonitor(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 1300, 900)
	state.setPanelEdge(sidePanelAssistant, components.DockBottom)
	showFilesAt(t, state, session, 440)
	id := state.deck.ActiveWorkspace()
	plan := state.workspaceDockPlan(id, size)
	if !plan.docked(sidePanelAssistant) || !plan.docked(sidePanelMonitor) || !plan.docked(sidePanelFiles) {
		t.Fatal("test setup: assistant, monitor and files should dock with the assistant at the bottom")
	}

	state.setPanelEdge(sidePanelAssistant, components.DockRight)

	if !state.aiPanelVisible() {
		t.Fatal("moving the assistant closed the assistant the user moved")
	}
	if state.monitorShown(id) {
		t.Fatal("monitor stayed open where it cannot dock beside the moved assistant and the files panel")
	}
	if !state.filesPanelShown() {
		t.Fatal("the files panel closed when the assistant moved")
	}
	plan = state.workspaceDockPlan(id, size)
	if !plan.docked(sidePanelAssistant) || !plan.docked(sidePanelFiles) || plan.content.Width < minPaneWidth {
		t.Fatalf("assistant docked=%v files docked=%v terminal width=%v", plan.docked(sidePanelAssistant), plan.docked(sidePanelFiles), plan.content.Width)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitAIClose); !ok {
		t.Fatal("the moved assistant was not painted")
	}
	if _, ok := hitByID(&canvas, hitMonitorClose); ok {
		t.Fatal("the closed monitor still painted its controls")
	}
	for _, hit := range canvas.Hits() {
		if hit.Backdrop {
			t.Fatalf("a drawer backdrop covered the workspace after the assistant moved: %+v", hit)
		}
	}
}

// TestNarrowWindowKeepsMonitorDrawerAndClosesAssistant re-establishes the
// earlier constraint this reconciliation rests on: narrowing a window where
// assistant and monitor are docked leaves the monitor as the single drawer and
// closes the assistant.
func TestNarrowWindowKeepsMonitorDrawerAndClosesAssistant(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.collapseFilesPanel()
	wide := gfx.Size{Width: 2000, Height: 900}
	state.Resize(wide)
	state.setAIPanelOpen(true)
	session.stats = &remoteStatsView{state: remoteStatsUnsupported}
	state.showMonitor()
	id := state.deck.ActiveWorkspace()
	if !state.aiPanelVisible() || !state.monitorShown(id) || state.monitorDrawer(wide) {
		t.Fatal("both panels should dock on the wide window")
	}

	narrow := gfx.Size{Width: 760, Height: 700}
	state.Resize(narrow)

	if state.aiPanelVisible() {
		t.Fatal("the assistant should close when the narrow window cannot dock both panels")
	}
	if !state.monitorShown(id) || !state.monitorDrawer(narrow) {
		t.Fatal("the monitor should be the drawer left after the resize")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, narrow)
	if _, ok := hitByID(&canvas, hitAIClose); ok {
		t.Fatal("the closed assistant still painted its controls")
	}
	if _, ok := hitByID(&canvas, hitMonitorClose); !ok {
		t.Fatal("the monitor drawer is missing")
	}
}
