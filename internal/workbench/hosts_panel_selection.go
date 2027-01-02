package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hitHostsPanelConnect      = tree.ID(hostsPanelHits, "connect-selected")
	hitHostsPanelClear        = tree.ID(hostsPanelHits, "clear-selection")
	hitHostsPanelActions      = tree.ID(hostsPanelHits, "selected-actions")
	hitHostsPanelOpenTabs     = tree.ID(hostsPanelHits, "open-selected-tabs")
	hitHostsPanelEdit         = tree.ID(hostsPanelHits, "edit-selected")
	hitGroupSelectDescendants = tree.ID(hostsPanelHits, "select-descendants")
)

// Keep this selection separate from the catalog's batch edit/delete targets.
type hostsPanelBatch struct {
	anchor         uint32
	ids            []uint32
	group          string
	includesHidden bool
}

func (panel *hostsPanel) chooseOne(id uint32) {
	panel.selected = id
	panel.batch = hostsPanelBatch{anchor: id}
}

func (panel *hostsPanel) highlights(id uint32) bool {
	if len(panel.batch.ids) == 0 {
		return panel.selected == id
	}
	return slices.Contains(panel.batch.ids, id)
}

func (state *State) selectVisibleHostsPanelRows() {
	panel := &state.hostsPanel
	panel.batch.includesHidden = false
	panel.batch.ids = panel.batch.ids[:0]
	for _, row := range panel.rows {
		if row.Kind == hostTreeHost {
			panel.batch.ids = append(panel.batch.ids, state.hosts[row.HostIndex].ID)
		}
	}
	if len(panel.batch.ids) > 0 && !slices.Contains(panel.batch.ids, panel.batch.anchor) {
		panel.batch.anchor = panel.batch.ids[0]
	}
}

func (panel *hostsPanel) currentFilter() hostSearchGroups {
	raw := panel.search.Text()
	if !panel.stale && raw == "" && panel.groups.query == "" && panel.groups.kind == panel.kind &&
		panel.groups.connectedOnly == panel.connectedOnly {
		return panel.groups
	}
	query := strings.TrimSpace(strings.ToLower(raw))
	if query == panel.groups.query && panel.kind == panel.groups.kind && panel.connectedOnly == panel.groups.connectedOnly {
		return panel.groups
	}
	var filter hostSearchGroups
	filter.setConnectedOnly(panel.connectedOnly)
	filter.setQuery(raw, panel.kind, "")
	return filter
}

func (state *State) hostsPanelGroupHasMatches(group string) bool {
	group = normalizeHostGroupPath(group)
	filter := state.hostsPanel.currentFilter()
	for _, host := range state.hosts {
		if hostGroupWithin(normalizeHostGroupPath(host.Group), group) && state.hostsPanelHostMatches(&filter, host) {
			return true
		}
	}
	return false
}

func (state *State) selectHostsPanelGroup(group string) {
	panel := &state.hostsPanel
	group = normalizeHostGroupPath(group)
	ids := state.hostsPanelGroupIDs(group)
	if len(ids) == 0 {
		panel.chooseOne(0)
		return
	}
	panel.batch = hostsPanelBatch{group: group, ids: ids, includesHidden: true}
}

// hostsPanelGroupIDs lists the panel's visible hosts under group and its
// subgroups, in the order the panel shows them.
func (state *State) hostsPanelGroupIDs(group string) []uint32 {
	panel := &state.hostsPanel
	panel.groups.setExact(state.exactSearch)
	panel.groups.setConnectedOnly(panel.connectedOnly)
	panel.groups.setQuery(panel.search.Text(), panel.kind, "")
	group = normalizeHostGroupPath(group)
	indexes := make([]int, 0, len(state.hosts))
	for index, host := range state.hosts {
		if hostGroupWithin(normalizeHostGroupPath(host.Group), group) && state.hostsPanelHostMatches(&panel.groups, host) {
			indexes = append(indexes, index)
		}
	}
	if len(indexes) == 0 {
		return nil
	}
	state.sortHostIndexes(indexes)
	ids := make([]uint32, 0, len(indexes))
	if len(state.hostGroups) > 0 {
		rows := state.appendHostTreeRows(nil, indexes, &panel.groups, false, false, "", func(hostGroup) bool { return true }, false)
		for _, row := range rows {
			if row.Kind == hostTreeHost {
				ids = append(ids, state.hosts[row.HostIndex].ID)
			}
		}
	}
	if len(ids) == 0 {
		for _, index := range indexes {
			ids = append(ids, state.hosts[index].ID)
		}
	}
	return ids
}

func (panel *hostsPanel) selectedBatchFor(hostID uint32) []uint32 {
	if slices.Contains(panel.batch.ids, hostID) {
		return slices.Clone(panel.batch.ids)
	}
	return []uint32{hostID}
}

// Use the panel's displayed order, including rows outside the scroll viewport.
func (state *State) selectHostsPanelRow(target uint32, extend bool) {
	panel := &state.hostsPanel
	batch := &panel.batch
	if batch.includesHidden {
		batch.includesHidden = false
		state.pruneHostsPanelBatch()
	}
	if extend {
		from, to := -1, -1
		for index, row := range panel.rows {
			if row.Kind != hostTreeHost {
				continue
			}
			id := state.hosts[row.HostIndex].ID
			if id == batch.anchor {
				from = index
			}
			if id == target {
				to = index
			}
		}
		if to < 0 {
			return
		}
		if from < 0 {
			from, batch.anchor = to, target
		}
		batch.ids = batch.ids[:0]
		for _, row := range panel.rows[min(from, to) : max(from, to)+1] {
			if row.Kind == hostTreeHost {
				batch.ids = append(batch.ids, state.hosts[row.HostIndex].ID)
			}
		}
	} else {
		if len(batch.ids) == 0 && batch.anchor != 0 {
			batch.ids = append(batch.ids, batch.anchor)
		}
		if index := slices.Index(batch.ids, target); index >= 0 {
			batch.ids = slices.Delete(batch.ids, index, index+1)
		} else {
			batch.ids = append(batch.ids, target)
		}
		batch.anchor = target
	}
	panel.selected = target
	if len(batch.ids) == 0 {
		panel.chooseOne(0)
	}
}

// Hidden rows must not become invisible targets of "Connect selected".
func (state *State) pruneHostsPanelBatch() {
	panel := &state.hostsPanel
	if panel.batch.anchor == 0 && len(panel.batch.ids) == 0 {
		return
	}
	filter := panel.currentFilter()
	visible := make(map[uint32]bool, len(panel.rows))
	for _, row := range panel.rows {
		if row.Kind == hostTreeHost {
			visible[state.hosts[row.HostIndex].ID] = true
		}
	}
	if !visible[panel.batch.anchor] {
		panel.batch.anchor = 0
	}
	if len(panel.batch.ids) > 0 {
		batch := &panel.batch
		group := normalizeHostGroupPath(batch.group)
		batch.ids = slices.DeleteFunc(batch.ids, func(id uint32) bool {
			host, ok := state.hostByID(id)
			if !ok || !state.hostsPanelHostMatches(&filter, host) {
				return true
			}
			if visible[id] {
				return false
			}
			return !batch.includesHidden || !hostGroupWithin(normalizeHostGroupPath(host.Group), group)
		})
		if len(panel.batch.ids) == 0 {
			panel.chooseOne(0)
		}
	}
	if !visible[panel.selected] {
		panel.selected = 0
	}
}

func (state *State) declareHostsPanelActions() {
	m := state.messages
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitHostsPanelOpenTabs, Label: m.HostsPanel.OpenSelectedTabs})
	rows.add(components.ContextMenuItem{ID: hitHostsPanelConnect, Label: m.HostsPanel.ConnectSelected,
		Disabled: !state.selectedHostsWorkspaceEligible(state.hostsPanel.batch.ids)})
	if len(state.wakeableHosts(state.hostsPanel.batch.ids)) > 0 {
		rows.add(components.ContextMenuItem{ID: hitHostMenuWake, Label: m.WakeHost})
	}
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitHostsPanelEdit, Label: m.HostsPanel.EditSelected})
	rows.add(components.ContextMenuItem{ID: hitHostMenuSetJump, Label: m.HostMenuSetJump})
	rows.add(components.ContextMenuItem{ID: hitHostMenuMove, Label: m.MoveHostGroup})
	rows.add(components.ContextMenuItem{ID: hitHostMenuCopyTo, Label: m.CopyHostTo})
	rows.add(components.ContextMenuItem{ID: hitHostMenuDelete, Label: m.DeleteHost, Variant: components.ContextMenuItemDestructive})
	state.declareRowsMenu(&state.hostMenu.open, state.hostMenu.at, hitHostMenuDismiss, &rows, state.chooseHostsPanelAction)
}

func (state *State) chooseHostsPanelAction(id gfx.ID) {
	state.pruneHostsPanelBatch()
	selected := slices.Clone(state.hostsPanel.batch.ids)
	if len(selected) == 0 {
		return
	}
	switch id {
	case hitHostsPanelOpenTabs:
		state.openHostsInTabs(state.messages.HostsPanel.OpenSelectedTabs, selected)
	case hitHostsPanelConnect:
		state.openSelectedHostsWorkspace(selected)
	case hitHostMenuWake:
		state.wakeHosts(state.wakeableHosts(selected))
	case hitHostsPanelEdit:
		state.openHostsPanelBatchEdit(selected)
	case hitHostMenuSetJump:
		state.openProxyBatchAssignForSelectedHosts(selected)
	case hitHostMenuMove, hitHostMenuCopyTo:
		state.hostActionIDs = selected
		state.groupMenu = groupMenuAnchor{point: state.hostMenu.at, menu: true}
		if id == hitHostMenuMove {
			state.openMoveHostGroupMenu()
		} else {
			state.openCopyHostGroupMenu()
		}
		state.hostsPanel.batchGroupAction = true
	case hitHostMenuDelete:
		state.hostActionIDs = selected
		state.openDeleteCapturedHosts()
		if state.modal == modalDeleteHost {
			state.hostsPanel.batchDelete = true
		}
	}
}

func (state *State) openHostsInTabs(title string, ids []uint32) {
	var failures []string
	count := 0
	for _, id := range ids {
		host, ok := state.hostByID(id)
		if !ok {
			failures = append(failures, state.messages.NoMatches)
			continue
		}
		state.pendingWorkspace, state.pendingPane = 0, 0
		if host.isWeb() {
			state.openWebHost(host)
			count++
			continue
		}
		if session := state.newHostSession(host); session == nil {
			failures = append(failures, state.hostPrivacySemanticLabel(host))
		} else {
			count++
		}
	}
	state.showHostsPanelBatchResult(title, count, failures)
}

func (state *State) moveHostsPanelBatch(ids []uint32, group string) {
	state.hostActionIDs = ids
	state.hostGroupCopy = false
	state.hostsPanel.batchGroupAction = true
	state.applyHostGroup(group)
	state.hostsPanel.batchGroupAction = false
}

func (state *State) copyHostsPanelBatch(group string) bool {
	state.hostsPanel.batchGroupAction = false
	var failures []string
	count := 0
	for _, id := range slices.Clone(state.hostActionIDs) {
		host, ok := state.hostByID(id)
		if !ok {
			failures = append(failures, state.messages.HostSaveMissing)
			continue
		}
		if !state.duplicateHost(id, group) {
			failures = append(failures, state.hostPrivacySemanticLabel(host)+" — "+state.dialogError)
			state.closeModal()
			continue
		}
		count++
	}
	state.showHostsPanelBatchResult(state.messages.CopyHostTo, count, failures)
	return count > 0
}

func (state *State) hostsPanelBatchFailures(ids []uint32, reason string) []string {
	failures := make([]string, 0, len(ids))
	for _, id := range ids {
		if host, ok := state.hostByID(id); ok {
			failures = append(failures, state.hostPrivacySemanticLabel(host)+" — "+reason)
		} else {
			failures = append(failures, state.messages.HostSaveMissing)
		}
	}
	return failures
}

func (state *State) showHostsPanelBatchResult(title string, count int, failures []string) {
	message := fmt.Sprintf(state.messages.HostsPanel.BatchResultFmt, count, len(failures))
	if len(failures) > 0 {
		state.showActionWarning(title, message+"\n"+strings.Join(failures, "\n"))
		return
	}
	state.showActionInfo(title, message)
}

func (state *State) declareHostsPanelBatch() {
	panel := &state.hostsPanel
	m := state.messages
	count := fmt.Sprintf(m.HostSelectionFmt, len(panel.batch.ids))
	label := m.HostGroupActions.Actions
	ui.Row().Height(hostsPanelSearch).Shrink(0).FillWidth().PadSides(0, 6, 0, 8).Gap(4).Items(ui.Center).Children(func() {
		ui.Text(count).FontSize(metrics.FontSizeS).Grow(1).MinWidth(0).Ellipsis()
		actions := ui.Button(label).Hit(hitHostsPanelActions, label).Icon(lucideIcons[iconEllipsis]).
			IconOnly().Ghost().Size(28, 28).Tooltip(label)
		if actions.Clicked() {
			ui.After(func() {
				rect := actions.Rect()
				state.hostMenu = hostMenu{open: true, panelBatch: true, at: gfx.Point{X: rect.X, Y: rect.Bottom()}}
			})
		}
		if ui.Button(m.ProxyBatchUncheckAll).Hit(hitHostsPanelClear, m.ProxyBatchUncheckAll).Icon(lucideIcons[iconClose]).
			IconOnly().Ghost().Size(28, 28).Tooltip(m.ProxyBatchUncheckAll).Clicked() {
			ui.After(func() { panel.chooseOne(0) })
		}
	})
}
