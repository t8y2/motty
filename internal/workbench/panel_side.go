package workbench

import (
	"slices"

	layoutcore "motty/internal/workspace"
)

// A panel that a tool of the docks opens beside the content opens on the side
// that tool is on: a tool in the left rail opens its panel at the left, one in
// the right rail at the right. A tool in the top or bottom bar, or one hidden,
// leaves the panel at its own default side. The tool's place is the panel's only
// side: moving the panel moves the tool, so the two never disagree.

// sidePanel is a panel a dock tool opens beside the content.
type sidePanel uint8

const (
	sidePanelHosts sidePanel = iota
	sidePanelFiles
	sidePanelMonitor
	sidePanelNotes
	sidePanelAssistant
	sidePanelMux
)

// tool is the dock entry that opens the panel.
func (panel sidePanel) tool() (toolbarGroup, string) {
	switch panel {
	case sidePanelHosts:
		return toolbarWindow, "hosts"
	case sidePanelFiles:
		return toolbarTerminal, "files"
	case sidePanelMonitor:
		return toolbarTerminal, "resources"
	case sidePanelNotes:
		return toolbarTerminal, "notes"
	case sidePanelMux:
		return toolbarTerminal, "mux"
	}
	return toolbarWindow, "assistant"
}

// leftByDefault is the side the panel takes while its tool is in no side rail:
// the ways to hosts and files at the left, where a window's navigation is read
// first; the assistant, the monitor and the notes at the right.
func (panel sidePanel) leftByDefault() bool {
	return panel == sidePanelHosts || panel == sidePanelFiles
}

// panelOnLeft reports whether the panel opens at the left of the content.
func (state *State) panelOnLeft(panel sidePanel) bool {
	group, key := panel.tool()
	if zone := state.toolbarDockZoneFor(group, key); toolbarDockVertical(zone) {
		return toolbarDockLeft(zone)
	}
	return panel.leftByDefault()
}

// panelContextSide is panelOnLeft for the geometry of the files panel.
func (state *State) panelContextSide(panel sidePanel) layoutcore.ContextSide {
	if state.panelOnLeft(panel) {
		return layoutcore.ContextLeft
	}
	return layoutcore.ContextRight
}

// movePanelSide puts the panel on the other side by putting its tool, and the
// tools that go with it, at the top of the other side rail.
func (state *State) movePanelSide(panel sidePanel) {
	left := !state.panelOnLeft(panel)
	zone := toolbarDockSideTop
	if left {
		zone = toolbarDockLeftTop
	}
	group, key := panel.tool()
	state.placePanelTools(group, panelCompanions(key), zone)
	state.toolbarDockChanged()
}

// panelCompanions are the tools that move with a panel's own: the full file
// manager stands beside the files panel's tool.
func panelCompanions(key string) []string {
	if key == "files" {
		return []string{"files", "file-transfer"}
	}
	return []string{key}
}

// placePanelTools moves the tools into zone, ahead of what is there, keeping
// their order. It does not save; the caller does once.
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

// panelMoveAction is the icon and label of a panel header's move button.
func (state *State) panelMoveAction(panel sidePanel) (uint8, string) {
	if state.panelOnLeft(panel) {
		return iconChevronRight, state.messages.Tools.FilesMoveRight
	}
	return iconChevronLeft, state.messages.Tools.FilesMoveLeft
}

// migratePanelSides keeps the panels of a file from before they followed their
// tools where they were: the files panel and the monitor each had a side of
// their own, which their tools now take. The side of the active workspace is
// the one on screen, so it decides; the setting new workspaces took is the
// fallback. The other panels had one fixed side, and follow wherever the user
// had put their tools. It runs once for every device: the result is recorded
// with the tools' places, which are synced. It reports whether it moved or
// recorded anything, so the start saves. A file with no tools of its own and no
// side, a first start among them, is already as panels following their tools
// make it, and records nothing: a computer that changed nothing must not write
// a record that outranks another's.
func (state *State) migratePanelSides(saved savedState) bool {
	if state.toolbars.panelSides {
		return false
	}
	legacy := saved.Toolbars != nil || saved.SFTPPanelSide != ""
	filesLeft, monitorLeft := saved.SFTPPanelSide != "right", false
	if deck := saved.Deck; deck != nil {
		for _, workspace := range deck.Workspaces {
			if workspace.ID != deck.ActiveWorkspace {
				continue
			}
			if workspace.Context.Kind != layoutcore.ContextNone {
				filesLeft = workspace.Context.Side != layoutcore.ContextRight
			}
			monitorLeft = workspace.Context.MonitorLeft
			legacy = legacy || workspace.Context.Side != layoutcore.ContextLeft || monitorLeft
		}
	}
	if !legacy {
		return false
	}
	for _, keep := range [...]struct {
		panel sidePanel
		left  bool
	}{{sidePanelFiles, filesLeft}, {sidePanelMonitor, monitorLeft}} {
		if state.panelOnLeft(keep.panel) == keep.left {
			continue
		}
		zone := toolbarDockSideTop
		if keep.left {
			zone = toolbarDockLeftTop
		}
		group, key := keep.panel.tool()
		state.placePanelTools(group, panelCompanions(key), zone)
	}
	state.toolbars.panelSides = true
	state.refitToolbarDock()
	return true
}
