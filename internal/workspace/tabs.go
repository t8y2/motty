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

// TabSpec preserves the tab boundaries and divider ratios. Keep the short
// preset representation for workspaces with one pane per tab.
func (layout *Layout) TabSpec() LayoutSpec {
	for _, node := range layout.slots {
		if node.inTab {
			return layout.spec(LayoutTabs)
		}
	}
	return LayoutSpec{Kind: LayoutTabs}
}
