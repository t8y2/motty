package workbench

import (
	"github.com/vivaui/viva/text"
)

// locateHostInTree shows host in the host tree the window has: the session
// manager panel beside the terminals, opened when the terminal page can show
// it, or the hosts page's list otherwise. The host's groups are opened and the
// searches and filters that would hide it are cleared, so its row is on show
// and selected.
func (state *State) locateHostInTree(host Host) {
	if state.hostsPanelRevealable() {
		if !state.hostsPanel.open || state.panelHidden(sidePanelHosts) {
			state.toggleHostsPanel()
		}
		state.revealHostInHostsPanel(host)
		state.save()
		return
	}
	state.locateHostOnHostsPage(host)
}

// hostsPanelRevealable reports whether the session manager panel is the host
// tree the window can show: the terminal page is in front and the window is
// wide enough for the panel to be docked beside it.
func (state *State) hostsPanelRevealable() bool {
	return state.terminalPage() && state.toolbarDockFrame(state.viewport, true).Width >= hostsPanelMinFrame
}

// revealHostInHostsPanel selects host in the session manager's tree: the
// panel's search, connection-type and connected-only filters are cleared, the
// groups above it opened, and its row scrolled into view and focused at the
// next paint.
func (state *State) revealHostInHostsPanel(host Host) {
	panel := &state.hostsPanel
	panel.search.SetText("")
	panel.kind = connectionAll
	panel.connectedOnly = false
	state.openHostGroups(host)
	panel.stale = true
	state.rebuildHostsPanelRows()
	panel.chooseOne(host.ID)
	panel.reveal = host.ID
	state.selectedHostID = host.ID
}

// locateHostOnHostsPage shows host selected in the hosts page's list: the
// page's search, protocol and tag filters, group filter and group folds give
// way to it, and its row is scrolled into view and focused by the next paint.
func (state *State) locateHostOnHostsPage(host Host) {
	state.hostSelections = nil
	state.search = text.Editor{}
	state.hostSearchType = connectionAll
	state.hostSearchTag = ""
	state.openHostGroups(host)
	state.setHostFilter(false, "")
	state.selectedHostID = host.ID
	state.syncVisible()
	state.hostRevealID = host.ID
	state.setActiveSection(sectionHosts)
	state.save()
}

// openHostGroups opens every group that holds host, from the top of the tree
// down to the host's own folder.
func (state *State) openHostGroups(host Host) {
	group := normalizeHostGroupPath(host.Group)
	for index := range state.hostGroups {
		if hostGroupWithin(group, state.hostGroups[index].Name) {
			state.hostGroups[index].Expanded = true
		}
	}
}

// hostsPanelRowIndex is the panel row showing host, or -1 while a closed group
// keeps it out of the rows.
func (state *State) hostsPanelRowIndex(hostID uint32) int {
	for index, entry := range state.hostsPanel.rows {
		if entry.Kind == hostTreeHost && entry.HostIndex < len(state.hosts) && state.hosts[entry.HostIndex].ID == hostID {
			return index
		}
	}
	return -1
}
