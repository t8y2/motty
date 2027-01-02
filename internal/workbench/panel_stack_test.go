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

func TestPanelStackHostsAboveFilesDragAndPaint(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	state.toggleHostsPanel()
	ws := state.deck.ActiveWorkspace()

	winBefore := state.windowDockPlan(size)
	wsBefore := state.workspaceDockPlan(ws, size)
	if !winBefore.docked(sidePanelHosts) || !wsBefore.docked(sidePanelFiles) {
		t.Fatalf("setup: hosts docked=%v files docked=%v, want both", winBefore.docked(sidePanelHosts), wsBefore.docked(sidePanelFiles))
	}
	hostsBefore := winBefore.rect(sidePanelHosts)
	filesBefore := wsBefore.rect(sidePanelFiles)
	if filesBefore.X < hostsBefore.Right() {
		t.Fatalf("setup: files %+v should stand beside hosts %+v", filesBefore, hostsBefore)
	}
	contentWidthBefore := wsBefore.content.Width

	// Drag Files header onto the lower half of Hosts (outside the 24px outer grip).
	dropAt := gfx.Point{X: hostsBefore.X + hostsBefore.Width/2, Y: hostsBefore.Y + hostsBefore.Height*0.75}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelFiles], X: filesBefore.X + filesBefore.Width/2, Y: filesBefore.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: dropAt.X, Y: dropAt.Y,
	})
	drag := state.panelDockDrag
	if !drag.stackOver || drag.stackPanel != sidePanelHosts || drag.stackAbove {
		t.Fatalf("stack preview = over %v target %v above %v, want hosts below", drag.stackOver, drag.stackPanel, drag.stackAbove)
	}
	preview := state.panelStackPreviewPlan(drag.panel, drag.stackPanel, drag.stackAbove)
	previewCol := state.panelStackColumnRect(preview, sidePanelHosts)
	if previewCol.Height < hostsBefore.Height-2 {
		t.Fatalf("preview column height = %v, want full height %v", previewCol.Height, hostsBefore.Height)
	}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: dropAt.X, Y: dropAt.Y,
	})

	if partner, ok := state.panelStackPartner(sidePanelHosts); !ok || partner != sidePanelFiles {
		t.Fatalf("hosts partner = %v ok=%v, want files", partner, ok)
	}
	if !state.panelDocks[sidePanelHosts].top || state.panelDocks[sidePanelFiles].top {
		t.Fatalf("order: hosts top=%v files top=%v, want hosts above files", state.panelDocks[sidePanelHosts].top, state.panelDocks[sidePanelFiles].top)
	}
	if state.windowDockPlan(size).docked(sidePanelHosts) {
		t.Fatal("cross-stacked hosts panel should be laid out in workspaceDockPlan, not windowDockPlan")
	}

	plan := state.workspaceDockPlan(ws, size)
	if !plan.docked(sidePanelHosts) || !plan.docked(sidePanelFiles) {
		t.Fatalf("after drop: hosts docked=%v files docked=%v, want both", plan.docked(sidePanelHosts), plan.docked(sidePanelFiles))
	}
	hosts, files := plan.rect(sidePanelHosts), plan.rect(sidePanelFiles)
	if hosts.X != files.X || hosts.Width != files.Width {
		t.Fatalf("stacked column rects differ: hosts=%+v files=%+v", hosts, files)
	}
	if hosts.Bottom() >= files.Y || plan.stackAt[sidePanelFiles].Height <= 0 {
		t.Fatalf("hosts should stand above files with a divider: hosts=%+v files=%+v gap=%+v", hosts, files, plan.stackAt[sidePanelFiles])
	}
	if plan.content.Width <= contentWidthBefore {
		t.Fatalf("stacked column did not free horizontal space: before=%v after=%v", contentWidthBefore, plan.content.Width)
	}
	if !state.hostsPanelVisible() || !state.filesPanelShown() {
		t.Fatalf("visibility: hosts=%v files=%v, want both", state.hostsPanelVisible(), state.filesPanelShown())
	}
	if !state.panelOutermost(sidePanelHosts, size) || !state.panelOutermost(sidePanelFiles, size) {
		t.Fatalf("outermost: hosts=%v files=%v, want both", state.panelOutermost(sidePanelHosts, size), state.panelOutermost(sidePanelFiles, size))
	}

	// Paint the stacked column and verify its controls and dividers are hit-testable.
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for _, id := range []gfx.ID{
		panelDockHandles[sidePanelHosts],
		panelDockHandles[sidePanelFiles],
		hitHostsPanelDivider,
		hitDockStackDivider.At(int(sidePanelFiles)),
	} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Fatalf("painted stacked column is missing control %v", id)
		}
	}
	if state.hostsPanel.bounds != hosts || state.contextRect != files {
		t.Fatalf("painted bounds mismatch: hosts=%+v (want %+v) files=%+v (want %+v)", state.hostsPanel.bounds, hosts, state.contextRect, files)
	}

	// Drag the horizontal divider down to make Hosts taller than Files.
	gap := plan.stackAt[sidePanelFiles]
	beforeH := hosts.Height
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: hitDockStackDivider.At(int(sidePanelFiles)), X: gap.X + gap.Width/2, Y: gap.Y + gap.Height/2, Viewport: size,
	})
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: gap.X + gap.Width/2, Y: gap.Y + 80, Viewport: size,
	})
	state.dockDividerPointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: gap.X + gap.Width/2, Y: gap.Y + 80, Viewport: size,
	})
	plan = state.workspaceDockPlan(ws, size)
	if got := plan.rect(sidePanelHosts).Height; got <= beforeH {
		t.Fatalf("hosts height = %v after dragging stack divider down, want > %v", got, beforeH)
	}

	// Resize the shared column narrower and wider via the top panel's vertical divider.
	state.setPanelExtent(sidePanelHosts, 280, size)
	plan = state.workspaceDockPlan(ws, size)
	if plan.rect(sidePanelHosts).Width != 280 || plan.rect(sidePanelFiles).Width != 280 {
		t.Fatalf("shrunk column widths: hosts=%v files=%v, want 280", plan.rect(sidePanelHosts).Width, plan.rect(sidePanelFiles).Width)
	}
	state.setPanelExtent(sidePanelHosts, 400, size)
	plan = state.workspaceDockPlan(ws, size)
	if plan.rect(sidePanelHosts).Width != 400 || plan.rect(sidePanelFiles).Width != 400 {
		t.Fatalf("widened column widths: hosts=%v files=%v, want 400", plan.rect(sidePanelHosts).Width, plan.rect(sidePanelFiles).Width)
	}

	// Persistence round-trip preserves the cross-level stack and anchor.
	saved := state.savedPanelDocks()
	if saved.Hosts.Stack != "files" || saved.Files.Stack != "hosts" || !saved.Hosts.StackTop || saved.Files.StackTop || !saved.Hosts.StackAnchor {
		t.Fatalf("saved stack = hosts:%+v files:%+v", saved.Hosts, saved.Files)
	}
	reloaded, _, _, _ := openTestSFTP(t)
	reloaded.Resize(size)
	reloaded.toggleHostsPanel()
	reloaded.restorePanelDocks(saved)
	if partner, ok := reloaded.panelStackPartner(sidePanelHosts); !ok || partner != sidePanelFiles {
		t.Fatalf("restored hosts partner = %v ok=%v, want files", partner, ok)
	}
	if !reloaded.panelDocks[sidePanelHosts].top || !reloaded.panelDocks[sidePanelHosts].anchor {
		t.Fatalf("restored hosts dock = %+v, want top and anchor", reloaded.panelDocks[sidePanelHosts])
	}

	// Unstacking returns Hosts to windowDockPlan and moves Files to the right.
	state.setPanelEdge(sidePanelFiles, components.DockRight)
	if _, ok := state.panelStackPartner(sidePanelHosts); ok {
		t.Fatal("hosts stayed stacked after moving files to the right")
	}
	if !state.windowDockPlan(size).docked(sidePanelHosts) {
		t.Fatal("hosts did not return to windowDockPlan after unstacking")
	}
	if !state.workspaceDockPlan(ws, size).docked(sidePanelFiles) {
		t.Fatal("files is not docked on the right after unstacking")
	}
	_ = session
}

func TestPanelStackDragHostsOntoFilesUpperHalf(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	state.toggleHostsPanel()
	ws := state.deck.ActiveWorkspace()

	hostsBefore := state.windowDockPlan(size).rect(sidePanelHosts)
	filesBefore := state.workspaceDockPlan(ws, size).rect(sidePanelFiles)
	dropAt := gfx.Point{X: filesBefore.X + filesBefore.Width/2, Y: filesBefore.Y + filesBefore.Height*0.25}

	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		Target: panelDockHandles[sidePanelHosts], X: hostsBefore.X + hostsBefore.Width/2, Y: hostsBefore.Y + 10,
	})
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerMove, Button: gfx.PointerButtonPrimary,
		X: dropAt.X, Y: dropAt.Y,
	})
	if !state.panelDockDrag.stackOver || state.panelDockDrag.stackPanel != sidePanelFiles || !state.panelDockDrag.stackAbove {
		t.Fatalf("stack preview = over %v target %v above %v, want files above", state.panelDockDrag.stackOver, state.panelDockDrag.stackPanel, state.panelDockDrag.stackAbove)
	}
	state.dockHandlePointer(gfx.PointerEvent{
		Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary,
		X: dropAt.X, Y: dropAt.Y,
	})

	plan := state.workspaceDockPlan(ws, size)
	hosts, files := plan.rect(sidePanelHosts), plan.rect(sidePanelFiles)
	if !plan.docked(sidePanelHosts) || !plan.docked(sidePanelFiles) {
		t.Fatalf("after drop: hosts docked=%v files docked=%v, want both", plan.docked(sidePanelHosts), plan.docked(sidePanelFiles))
	}
	if hosts.X != files.X || hosts.Width != files.Width || hosts.Bottom() >= files.Y {
		t.Fatalf("expected hosts above files in one column: hosts=%+v files=%+v", hosts, files)
	}
}

func TestPanelStackHostsWithFilesClosedKeepsHostsFullHeight(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	state.toggleHostsPanel()
	ws := state.deck.ActiveWorkspace()
	state.setPanelStack(sidePanelFiles, sidePanelHosts, false)

	stacked := state.workspaceDockPlan(ws, size)
	stackedHeight := stacked.rect(sidePanelHosts).Height

	state.collapseFilesPanel()
	if !state.hostsPanelVisible() {
		t.Fatal("hosts panel disappeared when its stacked files partner closed")
	}
	solo := state.workspaceDockPlan(ws, size)
	if solo.rect(sidePanelHosts).Height <= stackedHeight+100 {
		t.Fatalf("solo hosts height = %v, want full height > %v", solo.rect(sidePanelHosts).Height, stackedHeight+100)
	}
	if solo.stackAt[sidePanelFiles].Height != 0 {
		t.Fatalf("unexpected stack divider while files is closed: %+v", solo.stackAt[sidePanelFiles])
	}

	// Reopening files restores the stacked layout automatically.
	state.showFilesPanel(session)
	restored := state.workspaceDockPlan(ws, size)
	if !restored.docked(sidePanelHosts) || !restored.docked(sidePanelFiles) {
		t.Fatalf("reopened stack: hosts=%v files=%v, want both", restored.docked(sidePanelHosts), restored.docked(sidePanelFiles))
	}
	if restored.rect(sidePanelHosts).Bottom() >= restored.rect(sidePanelFiles).Y {
		t.Fatalf("reopened stack did not place hosts above files: hosts=%+v files=%+v", restored.rect(sidePanelHosts), restored.rect(sidePanelFiles))
	}
}

func TestPanelStackCrossLevelSkipsRDPHostsOverlay(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	state.toggleHostsPanel()
	state.setPanelStack(sidePanelFiles, sidePanelHosts, false)

	state.sessions[0].host.Protocol = protocolRDP
	state.rdpFloatingHosts = true
	if !state.rdpWorkspaceHostsOverlay() {
		t.Fatal("test setup: expected RDP hosts overlay")
	}
	winPlan := state.windowDockPlan(size)
	if !winPlan.docked(sidePanelHosts) {
		t.Fatal("cross-stacked hosts should float in windowDockPlan while RDP overlay is active")
	}
	hosts := winPlan.rect(sidePanelHosts)
	if _, _, ok := state.panelStackDropAt(sidePanelFiles, gfx.Point{X: hosts.X + hosts.Width/2, Y: hosts.Y + 20}); ok {
		t.Fatal("the RDP floating hosts overlay accepted a files stack target")
	}
}

func TestPanelStackMuxWithWorkspacePanel(t *testing.T) {
	state, _ := panelState(t, nil)
	ws := state.deck.ActiveWorkspace()
	state.mux.open = true
	state.clickNotes(hitNotesPanel)
	state.setPanelStack(sidePanelMux, sidePanelNotes, true)

	plan := state.workspaceDockPlan(ws, state.viewport)
	if !plan.docked(sidePanelMux) || !plan.docked(sidePanelNotes) {
		t.Fatalf("mux docked=%v notes docked=%v, want both stacked", plan.docked(sidePanelMux), plan.docked(sidePanelNotes))
	}
	if !state.muxPanelVisible() {
		t.Fatal("muxPanelVisible() returned false for cross-stacked mux panel")
	}
	bounds, ok := state.muxPanelBounds()
	if !ok || bounds != plan.rect(sidePanelMux) {
		t.Fatalf("muxPanelBounds = %+v ok=%v, want %+v", bounds, ok, plan.rect(sidePanelMux))
	}
	if plan.rect(sidePanelMux).Bottom() >= plan.rect(sidePanelNotes).Y {
		t.Fatalf("expected mux above notes: mux=%+v notes=%+v", plan.rect(sidePanelMux), plan.rect(sidePanelNotes))
	}
}
