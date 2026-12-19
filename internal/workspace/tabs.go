package workspace

// TabRoot finds the subtree displayed with session in a tabbed layout.
// Unmarked splits only order the tabs. A leaf with no in-tab parent is
// a complete tab, including for layouts saved before tab splits existed.
func (layout *Layout) TabRoot(session SessionID) NodeID {
	return layout.tabRoot(layout.findSession(session))
}

func (layout *Layout) tabRoot(id NodeID) NodeID {
	for id != 0 {
		parent := layout.mustSlot(id).parent
		if parent == 0 || !layout.mustSlot(parent).inTab {
			break
		}
		id = parent
	}
	return id
}

// TabFocus returns the last focused leaf if it still belongs to this tab.
func (layout *Layout) TabFocus(fallback SessionID) SessionID {
	root := layout.TabRoot(fallback)
	if node, ok := layout.slot(root); ok && node.tabFocus != 0 && layout.TabRoot(node.tabFocus) == root {
		return node.tabFocus
	}
	return fallback
}

func (layout *Layout) hasTabFocus(session SessionID) bool {
	node, ok := layout.slot(layout.TabRoot(session))
	return ok && node.tabFocus == session
}

func (layout *Layout) rememberTabFocus(session SessionID) {
	if root := layout.TabRoot(session); root != 0 {
		if node := layout.mustSlot(root); node.inTab {
			node.tabFocus = session
		}
	}
}

// Stay beside the closed pane while its tab survives. Only restore a
// remembered focus when the last pane closes and another tab takes over.
func (layout *Layout) focusAfterClose(visual []SessionID, at int) SessionID {
	if len(visual) == 1 {
		return 0
	}
	root := layout.TabRoot(visual[at])
	if layout.mustSlot(root).inTab {
		if at+1 < len(visual) && layout.TabRoot(visual[at+1]) == root {
			return visual[at+1]
		}
		return visual[at-1]
	}
	if at+1 < len(visual) {
		return layout.TabFocus(visual[at+1])
	}
	return layout.TabFocus(visual[at-1])
}

// TabSpec preserves the tab boundaries and in-tab divider ratios. Keep the short
// preset representation for workspaces with one pane per tab.
func (layout *Layout) TabSpec() LayoutSpec {
	for _, node := range layout.slots {
		if node.inTab {
			spec := layout.spec(LayoutTabs)
			spec.Tree.balanceTabRows(spec.Tree.Root)
			return spec
		}
	}
	return LayoutSpec{Kind: LayoutTabs}
}

// Only the editor displays the splits between tabs. Give each tab one
// equal-height row, regardless of how often it has moved or been copied.
func (tree *DTO) balanceTabRows(id NodeID) int {
	node := &tree.Nodes[id-1]
	if node.Kind == KindLeaf || node.InTab {
		return 1
	}
	first := tree.balanceTabRows(node.First)
	total := first + tree.balanceTabRows(node.Second)
	node.Axis = Vertical
	node.Ratio = float32(first) / float32(total)
	return total
}

// ReorderTab moves the tab containing from before or after the tab containing
// to, in the direction of travel. Positions and the returned order are 1-based,
// as in MovePosition. Within a tab only the pane order changes.
func (spec LayoutSpec) ReorderTab(count, from, to int) (LayoutSpec, []int, error) {
	if !spec.Tabbed() || count < 1 || count > MaxPanes || from < 1 || from > count || to < 1 || to > count || from == to {
		return LayoutSpec{}, nil, ErrInvalidSpec
	}
	layout, err := NewLayout(sessionIDs(count), spec)
	if err != nil {
		return LayoutSpec{}, nil, err
	}
	source, target := layout.TabRoot(SessionID(from)), layout.TabRoot(SessionID(to))
	if source == target {
		order := layout.positionOrder()
		if from < to {
			copy(order[from-1:to-1], order[from:to])
		} else {
			copy(order[to:from], order[to-1:from-1])
		}
		order[to-1] = from
		return spec, order, nil
	}
	placement := Before
	if from < to {
		placement = After
	}
	if err := layout.moveSubtree(source, target, Vertical, .5, placement); err != nil {
		return LayoutSpec{}, nil, err
	}
	return layout.TabSpec(), layout.positionOrder(), nil
}
