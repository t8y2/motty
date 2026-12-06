package workbench

import (
	"slices"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"

	layoutcore "motty/internal/workspace"
)

// flipPanelSide docks the panel to the other of the left and right edges, as a
// user does with the panel's menu or by dragging its header.
func (state *State) flipPanelSide(panel sidePanel) {
	edge := components.DockLeft
	if state.panelEdge(panel) == components.DockLeft {
		edge = components.DockRight
	}
	state.setPanelEdge(panel, edge)
}

// placePanelTools puts the tools of a group into a toolbar zone, ahead of what is
// there and in their order; it does not save.
func (state *State) placePanelTools(group toolbarGroup, keys []string, zone toolbarDockZone) {
	state.ensureToolbarDock()
	dock := state.toolbars.dock
	moved := make([]toolbarDockEntry, 0, len(keys))
	for _, key := range keys {
		index := slices.IndexFunc(dock, func(entry toolbarDockEntry) bool { return entry.Group == group && entry.Key == key })
		if index < 0 {
			continue
		}
		entry := dock[index]
		entry.Zone = zone
		moved = append(moved, entry)
		dock = slices.Delete(dock, index, index+1)
	}
	at := slices.IndexFunc(dock, func(entry toolbarDockEntry) bool { return entry.Zone == zone })
	if at < 0 {
		at = len(dock)
	}
	state.toolbars.dock = slices.Insert(dock, at, moved...)
}

// resizeMonitor sizes the docked monitor as dragging its divider does.
func (state *State) resizeMonitor(width float32) {
	state.setPanelExtent(sidePanelMonitor, width, state.viewport)
}

// monitorDividerX is where the monitor's divider line is.
func (state *State) monitorDividerX() float32 {
	plan := state.workspaceDockPlan(state.deck.ActiveWorkspace(), state.viewport)
	return plan.at[sidePanelMonitor].Divider.X
}

// dragContextDivider sizes the files panel to the pointer, as dragging its
// divider does.
func (state *State) dragContextDivider(event gfx.PointerEvent) {
	placement := state.workspaceDockPlan(state.deck.ActiveWorkspace(), event.Viewport).at[sidePanelFiles]
	extent := event.X - placement.Panel.X
	if state.panelEdge(sidePanelFiles) == components.DockRight {
		extent = placement.Panel.Right() - event.X
	}
	state.setPanelExtent(sidePanelFiles, extent, event.Viewport)
}

// aiReserve is the width the docked assistant takes from the panes of the
// workspace, its divider included, or zero while it is not docked.
func (state *State) aiReserve(workspace layoutcore.WorkspaceID, size gfx.Size) float32 {
	if !state.aiPanelVisible() {
		return 0
	}
	if placement := state.workspaceDockPlan(workspace, size).at[sidePanelAssistant]; placement.Docked {
		return placement.Panel.Width + dockGap
	}
	return 0
}

// independentMonitorReserve is the same for the docked monitor.
func (state *State) independentMonitorReserve(workspace layoutcore.WorkspaceID, size gfx.Size) float32 {
	if !state.monitorShown(workspace) {
		return 0
	}
	if placement := state.workspaceDockPlan(workspace, size).at[sidePanelMonitor]; placement.Docked {
		return placement.Panel.Width + dockGap
	}
	return 0
}
