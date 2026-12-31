package workbench

import (
	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// paneTitleMenuPointer opens the terminal menu for the connection named by a
// pane's own title: its bar in a split tab, its tab in a tabbed workspace, or
// its tab above a maximized pane. Each title resolves its session before the
// menu opens, so a background pane never reconnects the pane that happens to
// have focus. Only secondary presses are taken; a primary press on a bar or a
// tab stays the drag, rename and activation those already handle, and a press
// on a button in a bar goes to that button.
func (state *State) paneTitleMenuPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.dialogOrMenuOpen() || !state.terminalPage() {
		return gfx.EventResult{}, false
	}
	var sessionID uint32
	switch {
	case event.Target.Scope() == hitPaneActivateList:
		// The bar is part of the pane's own hit, so the press is placed by
		// position, as a drag of the bar is.
		_, session, ok := state.paneBarUnder(event)
		if !ok {
			return gfx.EventResult{}, false
		}
		sessionID = session.ID
	case event.Target.Scope() == hitWorkspaceFocusTab:
		if pane, ok := state.deck.Pane(state.deck.ActiveWorkspace(), layoutcore.PaneID(item(event.Target))); ok {
			sessionID = uint32(pane.SessionID)
		}
	default:
		pane, ok := state.workspacePaneTabUnder(event)
		if !ok {
			return gfx.EventResult{}, false
		}
		sessionID = uint32(pane.SessionID)
	}
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.term == nil || session.desk != nil {
		return gfx.EventResult{}, false
	}
	changed := state.activeSessionID != session.ID
	state.ActivatePane(session.ID)
	if changed {
		state.save()
	}
	state.openTerminalMenu(session)
	// The keyboard goes with the pane, as a press on its ground takes it: the
	// title is not focusable, so without this the keys would stay with the pane
	// that had them, behind the menu and after it closes.
	result := gfx.EventResult{Handled: true, Repaint: true}
	if target := state.paneGroundFocus(session); target.IsZero() {
		result.Blur = true
	} else {
		result.Focus = state.paneIdentity(session, target)
	}
	return result, true
}

// workspacePaneTabUnder finds the pane a tab of a tabbed workspace shows when
// event is on that tab: the pane its tab focus names, which selecting the tab
// would activate. Only a tab's own hit counts, never a control inside or over
// the strip: the tabs are the items of hitWorkspacePaneTabs when the workbench
// names them, or of the scope the page's Tabs declared them in.
func (state *State) workspacePaneTabUnder(event gfx.PointerEvent) (layoutcore.Pane, bool) {
	return state.workspacePaneTabByHit(event.Target)
}

func (state *State) workspacePaneTabByHit(target gfx.ID) (layoutcore.Pane, bool) {
	workspaceID := state.deck.ActiveWorkspace()
	scope := target.Scope()
	if target.IsZero() || scope != hitWorkspacePaneTabs && (scope == 0 || scope != state.workspacePaneTabsHits) ||
		state.deck.PaneMaximized(workspaceID) || !state.workspaceTabbed(workspaceID) {
		return layoutcore.Pane{}, false
	}
	state.refreshWorkspaceViews()
	position := item(target)
	layout, ok := state.deck.Layout(workspaceID)
	if !ok || position < 0 || position >= len(state.workspacePaneTabIndices) {
		return layoutcore.Pane{}, false
	}
	first := state.panes[state.workspacePaneTabIndices[position]]
	focus := layout.TabFocus(layoutcore.SessionID(first.ID))
	return state.deck.Pane(workspaceID, layoutcore.PaneID(focus))
}
