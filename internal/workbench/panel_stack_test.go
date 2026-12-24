package workbench

import (
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

func TestPanelStackDragSplitsColumnTopBottom(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelNotes, components.DockRight)

	plan := state.workspaceDockPlan(ws, state.viewport)
	if !plan.docked(sidePanelMonitor) || !plan.docked(sidePanelNotes) {
		t.Fatalf("monitor docked=%v notes docked=%v, want both", plan.docked(sidePanelMonitor), plan.docked(sidePanelNotes))
	}
	monitor := plan.rect(sidePanelMonitor)
	center := gfx.Point{X: monitor.X + monitor.Width/2, Y: monitor.Y + monitor.Height/2}

	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelNotes], X: monitor.X + monitor.Width/2, Y: monitor.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: center.X, Y: center.Y,
	})
	if !state.panelDockDrag.stackOver || state.panelDockDrag.stackPanel != sidePanelMonitor {
		t.Fatalf("stack preview = over %v target %v, want monitor", state.panelDockDrag.stackOver, state.panelDockDrag.stackPanel)
	}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: center.X, Y: center.Y,
	})

	partner, ok := state.panelStackPartner(sidePanelNotes)
	if !ok || partner != sidePanelMonitor {
		t.Fatalf("notes partner = %v ok=%v, want monitor", partner, ok)
	}
	if got := state.panelEdge(sidePanelNotes); got != components.DockLeft {
		t.Fatalf("notes edge = %v, want left", got)
	}
	plan = state.workspaceDockPlan(ws, state.viewport)
	top, bottom := plan.rect(sidePanelMonitor), plan.rect(sidePanelNotes)
	if top.X != bottom.X || top.Width != bottom.Width {
		t.Fatalf("stacked column rects differ: top=%+v bottom=%+v", top, bottom)
	}
	if top.Bottom() >= bottom.Y || plan.stackAt[sidePanelNotes].Height <= 0 {
		t.Fatalf("stacked halves do not split the column: top=%+v bottom=%+v gap=%+v", top, bottom, plan.stackAt[sidePanelNotes])
	}

	saved := state.savedPanelDocks()
	if saved.Notes.Stack != "monitor" || saved.Monitor.Stack != "notes" {
		t.Fatalf("saved stacks = notes %q monitor %q", saved.Notes.Stack, saved.Monitor.Stack)
	}
}

func TestPanelStackPreviewColumnIsTheWholeColumn(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelNotes, components.DockRight)

	plan := state.workspaceDockPlan(ws, state.viewport)
	monitor := plan.rect(sidePanelMonitor)
	center := gfx.Point{X: monitor.X + monitor.Width/2, Y: monitor.Y + monitor.Height/2}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelNotes], X: monitor.X + monitor.Width/2, Y: monitor.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, X: center.X, Y: center.Y})
	drag := state.panelDockDrag
	if !drag.stackOver || drag.stackPanel != sidePanelMonitor {
		t.Fatalf("stack preview = over %v target %v, want monitor", drag.stackOver, drag.stackPanel)
	}
	preview := state.panelStackPreviewPlan(drag.panel, drag.stackPanel, drag.stackAbove)
	column := state.panelStackColumnRect(preview, drag.stackPanel)
	if column.Height < monitor.Height-2 {
		t.Fatalf("preview column height = %v, want the whole column %v", column.Height, monitor.Height)
	}
	moved := preview.rect(drag.panel)
	if moved.Height < column.Height*0.5-2 || moved.Height > column.Height*0.5+2 {
		t.Fatalf("previewed half height = %v, want half of column %v", moved.Height, column.Height)
	}
	state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: center.X, Y: center.Y})
	plan = state.workspaceDockPlan(ws, state.viewport)
	top, bottom := plan.rect(sidePanelMonitor), plan.rect(sidePanelNotes)
	if top.Height < bottom.Height-2 || bottom.Height < top.Height-2 {
		t.Fatalf("dropped halves differ: monitor=%v notes=%v", top.Height, bottom.Height)
	}
	if top.Height < column.Height*0.5-2 || top.Height > column.Height*0.5+2 {
		t.Fatalf("dropped half height = %v, want half of column %v", top.Height, column.Height)
	}
}

func TestPanelStackDividerResizesShares(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelStack(sidePanelNotes, sidePanelMonitor, false)

	plan := state.workspaceDockPlan(ws, state.viewport)
	gap := plan.stackAt[sidePanelNotes]
	if gap.Height <= 0 {
		t.Fatalf("stack gap = %+v, want a horizontal divider", gap)
	}
	before := plan.rect(sidePanelMonitor).Height
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: hitDockStackDivider.At(int(sidePanelNotes)), X: gap.X + gap.Width/2, Y: gap.Y + gap.Height/2, Viewport: state.viewport,
	})
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: gap.X + gap.Width/2, Y: gap.Y + 100, Viewport: state.viewport,
	})
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: gap.X + gap.Width/2, Y: gap.Y + 100, Viewport: state.viewport,
	})
	plan = state.workspaceDockPlan(ws, state.viewport)
	after := plan.rect(sidePanelMonitor).Height
	if after <= before {
		t.Fatalf("top panel height = %v after dragging divider down, want > %v", after, before)
	}
	if partner, ok := state.panelStackPartner(sidePanelNotes); !ok || partner != sidePanelMonitor {
		t.Fatalf("stack broke after resizing: partner=%v ok=%v", partner, ok)
	}
}

func TestPanelStackKeepsTargetColumn(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 2400, 900)
	state.setAIPanelOpen(false)
	showFilesAt(t, state, session, 440)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelFiles, components.DockRight)
	id := state.deck.ActiveWorkspace()

	plan := state.workspaceDockPlan(id, size)
	for _, panel := range []sidePanel{sidePanelMonitor, sidePanelFiles, sidePanelNotes} {
		if !plan.docked(panel) {
			t.Fatalf("test setup: panel %d is not docked: %+v", panel, plan.at[panel])
		}
	}
	monitor, notes := plan.rect(sidePanelMonitor), plan.rect(sidePanelNotes)
	center := gfx.Point{X: notes.X + notes.Width/2, Y: notes.Y + notes.Height/2}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelMonitor], X: monitor.X + monitor.Width/2, Y: monitor.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, X: center.X, Y: center.Y})
	if !state.panelDockDrag.stackOver || state.panelDockDrag.stackPanel != sidePanelNotes {
		t.Fatalf("stack preview = over %v target %v, want notes", state.panelDockDrag.stackOver, state.panelDockDrag.stackPanel)
	}
	state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: center.X, Y: center.Y})

	if partner, ok := state.panelStackPartner(sidePanelMonitor); !ok || partner != sidePanelNotes {
		t.Fatalf("monitor partner = %v ok=%v, want notes", partner, ok)
	}
	plan = state.workspaceDockPlan(id, size)
	stack, files := plan.rect(sidePanelNotes), plan.rect(sidePanelFiles)
	if stack.X >= files.X {
		t.Fatalf("stacked column x=%v is not inside the target notes column before files x=%v", stack.X, files.X)
	}
	if !state.panelOutermost(sidePanelFiles, size) || state.panelOutermost(sidePanelNotes, size) {
		t.Fatal("panelOutermost disagrees with the stacked column order")
	}
}

func TestPanelStackDividerSharesOuterEdgeWithPartner(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelNotes, components.DockRight)
	state.setPanelStack(sidePanelNotes, sidePanelMonitor, false)
	if !state.panelOutermost(sidePanelNotes, state.viewport) {
		t.Fatal("the lower panel of an outermost stack has no outer edge")
	}
}

func TestPanelStackBottomDropStillDocksBottom(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelNotes, components.DockRight)
	plan := state.workspaceDockPlan(ws, state.viewport)
	monitor, notes := plan.rect(sidePanelMonitor), plan.rect(sidePanelNotes)
	at := gfx.Point{X: monitor.X + monitor.Width/2, Y: state.viewport.Height - 20}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelNotes], X: notes.X + notes.Width/2, Y: notes.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary, X: at.X, Y: at.Y})
	if state.panelDockDrag.stackOver || !state.panelDockDrag.over || state.panelDockDrag.edge != components.DockBottom {
		t.Fatalf("bottom-zone drag = stack %v over %v edge %v, want bottom edge dock", state.panelDockDrag.stackOver, state.panelDockDrag.over, state.panelDockDrag.edge)
	}
	state.dockHandlePointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: at.X, Y: at.Y})
	if got := state.panelEdge(sidePanelNotes); got != components.DockBottom {
		t.Fatalf("notes edge = %v, want bottom", got)
	}
	if _, ok := state.panelStackPartner(sidePanelNotes); ok {
		t.Fatal("notes was stacked by a bottom-edge drop")
	}
}

func TestPanelStackReleaseRecomputesTargetAtFinalPoint(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelEdge(sidePanelNotes, components.DockRight)
	plan := state.workspaceDockPlan(ws, state.viewport)
	monitor, notes := plan.rect(sidePanelMonitor), plan.rect(sidePanelNotes)
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelNotes], X: notes.X + notes.Width/2, Y: notes.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: monitor.X + monitor.Width/2, Y: monitor.Y + monitor.Height/2,
	})
	if !state.panelDockDrag.stackOver {
		t.Fatal("test setup: drag did not preview a stack")
	}
	content := plan.content
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: content.X + content.Width/2, Y: content.Y + content.Height/2,
	})
	if _, ok := state.panelStackPartner(sidePanelNotes); ok {
		t.Fatal("releasing over the terminal stacked at the stale preview target")
	}
}

func TestPanelStackDividerKeyboardResizes(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.setPanelEdge(sidePanelMonitor, components.DockLeft)
	state.openMonitor(ws)
	state.clickNotes(hitNotesPanel)
	state.setPanelStack(sidePanelNotes, sidePanelMonitor, false)
	target := hitDockStackDivider.At(int(sidePanelNotes))
	before := state.workspaceDockPlan(ws, state.viewport).rect(sidePanelMonitor).Height
	if result, handled := state.dockDividerKey(gfx.KeyEvent{Target: target, Key: gfx.KeyDown}); !handled || !result.Handled {
		t.Fatal("KeyDown on the stacked divider was not handled")
	}
	after := state.workspaceDockPlan(ws, state.viewport).rect(sidePanelMonitor).Height
	if after <= before {
		t.Fatalf("top panel height = %v after KeyDown, want > %v", after, before)
	}
	state.dockDividerKey(gfx.KeyEvent{Target: target, Key: gfx.KeyHome})
	home := state.workspaceDockPlan(ws, state.viewport).rect(sidePanelMonitor).Height
	state.dockDividerKey(gfx.KeyEvent{Target: target, Key: gfx.KeyEnd})
	end := state.workspaceDockPlan(ws, state.viewport).rect(sidePanelMonitor).Height
	if home >= end {
		t.Fatalf("Home top height %v is not below End %v", home, end)
	}
}

func TestStackDockSpecMergesConstraints(t *testing.T) {
	top := components.DockPanel{Edge: components.DockRight, Extent: 300, Min: 100, Rank: 3, Keep: 200}
	bottom := components.DockPanel{Edge: components.DockRight, Extent: 420, Min: 320, Rank: 1, Keep: 260}
	got := stackDockSpec(top, bottom)
	if got.Extent < 420 || got.Min < 320 || got.Rank > 1 || got.Keep < 260 {
		t.Fatalf("merged stack spec = %+v, want extent>=420 min>=320 rank<=1 keep>=260", got)
	}
}

func TestWindowStackHostsAndMuxAtNarrowFrame(t *testing.T) {
	state, _ := panelState(t, nil)
	state.hostsPanel.open, state.mux.open = true, true
	state.setPanelStack(sidePanelMux, sidePanelHosts, false)
	size := gfx.Size{Width: 1000, Height: 900}
	state.Resize(size)
	plan := state.windowDockPlan(size)
	if !plan.docked(sidePanelHosts) || !plan.docked(sidePanelMux) {
		t.Fatalf("hosts docked=%v mux docked=%v at frame width %v, want both in one stacked column", plan.docked(sidePanelHosts), plan.docked(sidePanelMux), state.toolbarDockFrame(size, true).Width)
	}
	hosts, mux := plan.rect(sidePanelHosts), plan.rect(sidePanelMux)
	if hosts.X != mux.X || hosts.Width != mux.Width {
		t.Fatalf("stacked window panels differ: hosts=%+v mux=%+v", hosts, mux)
	}
}

func TestPanelStackDropSkipsRDPHostsOverlay(t *testing.T) {
	state, _ := panelState(t, nil)
	if len(state.sessions) == 0 {
		t.Fatal("test setup: no session")
	}
	state.sessions[0].host.Protocol = protocolRDP
	state.rdpFloatingHosts = true
	state.hostsPanel.open, state.mux.open = true, true
	size := state.viewport
	plan := state.windowDockPlan(size)
	hosts := plan.rect(sidePanelHosts)
	if !state.rdpWorkspaceHostsOverlay() || !plan.docked(sidePanelHosts) || hosts.Width <= 0 {
		t.Fatalf("test setup: overlay=%v hosts docked=%v rect=%+v", state.rdpWorkspaceHostsOverlay(), plan.docked(sidePanelHosts), hosts)
	}
	if _, _, ok := state.panelStackDropAt(sidePanelMux, gfx.Point{X: hosts.X + hosts.Width/2, Y: hosts.Y + 20}); ok {
		t.Fatal("the RDP floating hosts overlay accepted a hosts/mux stack target")
	}
}

func TestRestorePanelDocksRejectsBrokenStacks(t *testing.T) {
	state, _ := panelState(t, nil)
	saved := &savedPanelDocks{
		Notes:   savedPanelDock{Edge: "right", Stack: "monitor", StackTop: true, StackShare: 2},
		Monitor: savedPanelDock{Edge: "right", Stack: "files", StackTop: false, StackShare: 0.3},
		Files:   savedPanelDock{Edge: "right", Stack: "notes", StackTop: true},
	}
	state.restorePanelDocks(saved)
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if _, ok := state.panelStackPartner(panel); ok {
			t.Fatalf("panel %d kept a malformed stack", panel)
		}
	}
	saved = &savedPanelDocks{
		Notes:     savedPanelDock{Edge: "right", Stack: "monitor", StackTop: false, StackShare: 2},
		Monitor:   savedPanelDock{Edge: "right", Stack: "notes", StackTop: true},
		Assistant: savedPanelDock{Edge: "right", Stack: "notes", StackAnchor: true},
	}
	state.restorePanelDocks(saved)
	if partner, ok := state.panelStackPartner(sidePanelNotes); !ok || partner != sidePanelMonitor {
		t.Fatalf("mutual stack lost: partner=%v ok=%v", partner, ok)
	}
	if state.panelDocks[sidePanelNotes].share != 0.85 || state.panelDocks[sidePanelMonitor].share != 0.85 {
		t.Fatalf("shares notes=%v monitor=%v, want both clamped to 0.85", state.panelDocks[sidePanelNotes].share, state.panelDocks[sidePanelMonitor].share)
	}
	if state.panelDocks[sidePanelNotes].top || !state.panelDocks[sidePanelMonitor].top {
		t.Fatalf("tops notes=%v monitor=%v, want monitor top", state.panelDocks[sidePanelNotes].top, state.panelDocks[sidePanelMonitor].top)
	}
	if state.panelDocks[sidePanelAssistant].anchor {
		t.Fatal("a non-mutual panel kept its stack anchor")
	}
}
