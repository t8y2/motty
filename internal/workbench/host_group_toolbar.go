package workbench

var (
	hostGroupToolbarHits     = tree.Feature("host-group-toolbar")
	hitHostGroupsExpandAll   = tree.ID(hostGroupToolbarHits, "expand-all")
	hitHostGroupsCollapseAll = tree.ID(hostGroupToolbarHits, "collapse-all")
	// The group tree's header has controls of its own: the tree folds apart
	// from the list, so each view keeps the pair that moves its folds.
	hitHostSideExpandAll   = tree.ID(hostGroupToolbarHits, "side-expand-all")
	hitHostSideCollapseAll = tree.ID(hostGroupToolbarHits, "side-collapse-all")
)

// hostShownGroupIndexes lists the groups the side panel is showing right now:
// the tree view draws them as tree rows, the list and grid views as side rows,
// so a filtered view is described by whichever of the two it filled.
func (state *State) hostShownGroupIndexes() []int {
	seen := make(map[int]bool, len(state.hostGroups))
	shown := make([]int, 0, len(state.hostGroups))
	add := func(index int) {
		if index < 0 || index >= len(state.hostGroups) || seen[index] {
			return
		}
		seen[index] = true
		shown = append(shown, index)
	}
	for _, row := range state.hostTreeRows {
		if row.Kind == hostTreeGroup {
			add(row.GroupIndex)
		}
	}
	for i := range state.hostSideRows {
		add(state.hostSideGroup(i))
	}
	return shown
}

// hostSideExpansionActions says which of the tree header's expand-all and
// collapse-all would change the tree: they move its own folds, which only open
// and close its subgroups, and the list keeps the expansion it has.
func (state *State) hostSideExpansionActions() (expand, collapse bool) {
	for _, row := range state.hostSideRows {
		if row.Kind != hostSideRowGroup || !row.Branch {
			continue
		}
		if state.hostSideExpanded(state.hostGroups[row.GroupIndex]) {
			collapse = true
		} else {
			expand = true
		}
	}
	return expand, collapse
}

// hostGroupsExpansionActions says which of the list's expand-all and
// collapse-all would change the list or grid, whether or not the tree is beside
// it: the tree's folds are its own, so they never decide these.
func (state *State) hostGroupsExpansionActions() (expand, collapse bool) {
	// The group headers of the list and grid are the only place the controls
	// act in those views, so a flat list or a leaf filter offers nothing. A
	// protocol filter lists the groups it kept.
	if state.hostFilterOn || state.hostsFlat() {
		return false, false
	}
	// A protocol filter lists its own folds: what the controls would open and
	// close there is that view's state, not the catalog's. A text search keeps
	// its matches visible however the catalog is folded, so it is left alone.
	search := &state.hostSearchGroups
	byFilter := search.byProtocolFilter()
	count := func(open bool) {
		if open {
			collapse = true
		} else {
			expand = true
		}
	}
	if byFilter {
		// Only the groups the filter lists have a row to open or close; one it
		// left out would keep collapse-all enabled with nothing left to fold.
		for _, index := range state.hostShownGroupIndexes() {
			count(search.expanded(state.hostGroups[index]))
		}
		return expand, collapse
	}
	for _, group := range state.hostGroups {
		count(group.Expanded)
	}
	return expand, collapse
}

// hostGroupControlsOffered says whether the list's expand-all and collapse-all
// are on the page: over the list while its group headers show, with the tree
// beside it or not. The tree header's pair is offered whenever the tree is.
func (state *State) hostGroupControlsOffered() bool {
	return state.hasHostFilter() && !state.hostFilterOn
}

// setHostGroupFolds moves the expansion the list is showing: a protocol filter
// lists its own folds, and the catalog's expansion otherwise. The tree's folds
// move by setHostSideFolds alone. The hosts panel keeps its own path through
// setHostsPanelGroupsExpanded, which is the catalog's expansion too.
func (state *State) setHostGroupFolds(expanded bool) {
	if state.hostSearchGroups.byProtocolFilter() {
		state.setFilteredHostGroupsExpanded(expanded)
		return
	}
	state.setHostGroupsExpanded(expanded)
}

// setFilteredHostGroupsExpanded moves the folds of the tree a protocol filter is
// showing. They are temporary, like the single disclosure next to a group there,
// and are not saved with the catalog. A text search keeps its matches visible, so
// the toolbar routes it to the catalog instead.
func (state *State) setFilteredHostGroupsExpanded(expanded bool) {
	search := &state.hostSearchGroups
	changed := false
	if expanded {
		changed = len(search.folded) != 0
		search.folded = nil
	} else {
		if search.folded == nil {
			search.folded = make(map[string]bool)
		}
		// Only the groups this filter lists are folded: one it left out has no
		// row to close, and folding it would report a change nothing shows. The
		// unnamed group holds the hosts filed under no folder, and the single
		// disclosure folds it the same way, so the bulk control does too.
		for _, index := range state.hostShownGroupIndexes() {
			name := state.hostGroups[index].Name
			if search.folded[name] {
				continue
			}
			search.folded[name] = true
			changed = true
		}
	}
	if !changed {
		return
	}
	state.hostsScroll = 0
	state.rebuildHostTreeRows()
}

// setHostGroupsExpanded expands or collapses the catalog's groups and saves the
// layout, which is what the unfiltered tree and the hosts panel show.
func (state *State) setHostGroupsExpanded(expanded bool) {
	changed := false
	for index := range state.hostGroups {
		if state.hostGroups[index].Expanded != expanded {
			state.hostGroups[index].Expanded = expanded
			changed = true
		}
	}
	if !changed {
		return
	}
	state.hostsScroll = 0
	state.rebuildHostTreeRows()
	state.save()
}
