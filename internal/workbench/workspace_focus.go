package workbench

import (
	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

var (
	hitPaneMaximize     = tree.ID(shellHits, "pane-maximize")
	hitPaneMaximizeList = tree.Sub(shellHits, tree.Name("pane-maximize-button"))
)

func (state *State) workspaceSinglePaneView(id layoutcore.WorkspaceID) bool {
	if state.deck.PaneMaximized(id) {
		return true
	}
	if !state.workspaceTabbed(id) {
		return false
	}
	layout, ok := state.deck.Layout(id)
	if !ok {
		return false
	}
	node, _ := layout.Node(layout.TabRoot(layoutcore.SessionID(state.deck.ActivePane(id))))
	return node.Kind == layoutcore.KindLeaf
}

func (state *State) paneVisible(id layoutcore.WorkspaceID, pane layoutcore.PaneID) bool {
	active := state.deck.ActivePane(id)
	if state.deck.PaneMaximized(id) {
		return pane == active
	}
	if !state.workspaceTabbed(id) {
		return true
	}
	layout, ok := state.deck.Layout(id)
	return ok && layout.TabRoot(layoutcore.SessionID(pane)) == layout.TabRoot(layoutcore.SessionID(active))
}

// setPaneMaximized 将显示目标与输入目标一起更新，然后保存完整窗口快照。
func (state *State) setPaneMaximized(id layoutcore.WorkspaceID, pane layoutcore.PaneID, enabled bool) {
	if len(state.deck.Panes(id, nil)) < 2 {
		return
	}
	previous := state.deck.ActivePane(id)
	if !state.activatePane(id, pane) {
		return
	}
	changed := state.deck.SetPaneMaximized(id, enabled)
	if !changed && previous == pane {
		return
	}
	state.cancelTabDrag()
	state.workspaceCardDrag = workspaceCardDrag{}
	state.paneSplitters = state.paneSplitters[:0]
	state.refreshWorkspaceViews()
	state.fitWorkspaceTerminals(id)
	state.fitSFTP(state.viewport)
	state.workspaceHeaderFocusPending = state.activePaneContentFocus()
	state.save()
}

func (state *State) togglePaneMaximized(pane layoutcore.PaneID) {
	if !state.terminalPage() {
		return
	}
	id := state.deck.ActiveWorkspace()
	if pane == 0 {
		pane = state.deck.ActivePane(id)
	}
	state.setPaneMaximized(id, pane, !state.deck.PaneMaximized(id))
}

// The top strip also gives a single terminal a way to open its first sibling.
func (state *State) showFocusTabs(id layoutcore.WorkspaceID) bool {
	if state.deck.PaneMaximized(id) {
		return true
	}
	if !state.terminalFocusTabsTop || state.workspaceManaged(id) {
		return false
	}
	layout, ok := state.deck.Layout(id)
	if !ok || layout.Len() != 1 {
		return false
	}
	pane, ok := state.deck.Pane(id, state.deck.ActivePane(id))
	if !ok {
		return false
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	return ok && session.desk == nil && !session.host.isDesktop() && !session.host.isWeb()
}

// Painting and drag hit testing share the same strip along the terminal edge.
func (state *State) workspaceFocusTabsBounds(id layoutcore.WorkspaceID, size gfx.Size) gfx.Rect {
	frame := state.workspacePixelBoundsFor(id, size)
	y := frame.Y + frame.Height
	if state.terminalFocusTabsTop {
		y = frame.Y - workspacePaneTabsHeight
	}
	return gfx.Rect{X: frame.X, Y: y, Width: frame.Width, Height: workspacePaneTabsHeight}
}

// 恢复页和空分屏没有终端输入控件，焦点应回到其主要内容动作。
func (state *State) activePaneContentFocus() gfx.ID {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		if state.focusTabs.emptyHosts[state.deck.ActiveWorkspace()] != nil {
			return hitFocusTabCreate
		}
		return hitNewTabLocal
	}
	if session.restored {
		return state.paneIdentity(session, hitConnRetry)
	}
	if session.desk != nil {
		return hitTerminalList.At(int(session.ID))
	}
	if state.showsProgress(session) {
		return state.paneIdentity(session, hitConnClose)
	}
	return state.activeTerminalFocusHit()
}
