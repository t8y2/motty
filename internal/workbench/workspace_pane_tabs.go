package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

// workspacePaneTabsHeight is the strip of tabs a tabbed workspace
// keeps above its terminal.
const workspacePaneTabsHeight = float32(36)

// workspacePaneTabWidth is how wide each tab is while the strip has room.
const workspacePaneTabWidth = float32(160)

var hitWorkspacePaneTabs = tree.Sub(workspaceHeaderHits, tree.Name("pane-tabs"))

// workspaceTabbed reports whether the workspace uses a strip of tabs.
func (state *State) workspaceTabbed(workspaceID layoutcore.WorkspaceID) bool {
	return state.managedWorkspaceLayouts[workspaceID].Tabbed()
}

// Each tab is a contiguous subtree. Cache its first pane alongside the
// workspace view, so a change of focus inside a split keeps the same label.
func (state *State) refreshWorkspacePaneTabs(id layoutcore.WorkspaceID) {
	indices := state.workspacePaneTabIndices[:0]
	state.workspacePaneTabActive = -1
	layout, _ := state.deck.Layout(id)
	var previous layoutcore.NodeID
	for i, pane := range state.panes {
		root := layout.TabRoot(layoutcore.SessionID(pane.ID))
		if i == 0 || previous != root {
			indices = append(indices, i)
			previous = root
		}
		if pane.Active {
			state.workspacePaneTabActive = indices[len(indices)-1]
		}
	}
	state.workspacePaneTabIndices = indices
}

func (state *State) declareWorkspacePaneTabs(frame gfx.Rect) {
	state.workspacePaneTabsBox = ui.Box{}
	workspaceID := state.deck.ActiveWorkspace()
	if state.deck.PaneMaximized(workspaceID) || !state.workspaceTabbed(workspaceID) || state.activeSection != sectionTerminal {
		return
	}
	active := state.workspacePaneTabActive
	if active < 0 {
		return
	}
	count := len(state.workspacePaneTabIndices)
	width := float32(count) * workspacePaneTabWidth
	width = min(width, max(frame.Width-20, 0))
	pal := state.pal
	strip := ui.Stack().Absolute().
		Left(frame.X).Top(frame.Y - workspacePaneTabsHeight).Width(frame.Width).Height(workspacePaneTabsHeight).
		Background(pal.workspace)
	strip.Draw(func(d *ui.DrawContext) {
		d.Canvas.Fill(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y + d.Rect.Height - 1, Width: d.Rect.Width, Height: 1}, pal.line)
	})
	strip.Children(func() {
		ui.Row().Fill().PadSides(3, 10, 4, 10).Items(ui.Start).Children(func() {
			// The tabs share the strip's width, underlined when chosen, and each
			// carries the switch button of the connection it names.
			for position, index := range state.workspacePaneTabIndices {
				state.declareWorkspacePaneTab(position, index, index == active, width/float32(count))
			}
		})
	})
}

// declareWorkspacePaneTab is one tab of the strip and, beside it rather than
// inside it, the switch button of the connection it names. Like a ui.Tabs strip,
// only the chosen tab and its button are Tab stops; the arrows move between the
// tabs (workspacePaneTabsKey).
func (state *State) declareWorkspacePaneTab(position, index int, selected bool, width float32) {
	pal := state.pal
	label, color := state.workspacePaneTabLabel(index), pal.muted
	if selected {
		color = pal.text
	}
	cell := ui.Row().Width(width).Height(workspacePaneTabsHeight - 7).Items(ui.Center)
	if selected {
		cell = cell.Draw(func(d *ui.DrawContext) {
			d.Canvas.Rounded(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y + d.Rect.Height + 1, Width: d.Rect.Width, Height: 2}, 1, pal.text)
		})
	}
	cell.Children(func() {
		ui.Row().Grow(1).MinWidth(0).FillHeight().PadX(10).Items(ui.Center).
			Radius(cornerPx(commandsChipRadius)).Hover(ui.Look{}.Background(withAlpha(pal.accent, .08))).
			HitWith(hitWorkspacePaneTabs.At(position), label, gfx.HitOptions{Role: gfx.RoleTab, Selected: selected, SkipTab: !selected}).
			Children(func() {
				ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).Grow(1).MinWidth(0).Ellipsis()
			})
		if session := state.workspacePaneTabSessionID(index); session != 0 {
			state.declareIconButtonWithOptions(hitPaneTabSwitchConnectionList.At(int(session)), iconSwitchConnection, state.messages.SwitchConnection, false, iconButtonQuiet, 14, gfx.HitOptions{SkipTab: !selected}).
				Size(barToolSize, barToolSize).Shrink(0).MarginSides(0, 4, 0, 0)
		}
	})
}

// paneTabsDoubleClick runs the General -> Double-click tab choice on the tab
// of a tabbed workspace under a primary press, before the click is delivered:
// the strip's tabs answer their own double click, as a window's tabs do. The
// strip above a maximized pane names its pane directly, so the two strips take
// different routes to the pane.
func (state *State) paneTabsDoubleClick(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary && event.Button != gfx.PointerButtonNone ||
		event.ClickCount != 2 || state.modal != modalNone || !state.terminalPage() || state.dialogOrMenuOpen() {
		return gfx.EventResult{}, false
	}
	workspaceID := state.deck.ActiveWorkspace()
	switch event.Target.Scope() {
	case hitWorkspaceFocusTab:
		if !state.deck.PaneMaximized(workspaceID) {
			return gfx.EventResult{}, false
		}
		pane, ok := state.deck.Pane(workspaceID, layoutcore.PaneID(item(event.Target)))
		if !ok {
			return gfx.EventResult{}, false
		}
		return state.paneTabDoubleClick(workspaceID, pane.ID), true
	case hitWorkspacePaneTabs:
		pane, ok := state.workspacePaneTabUnder(event)
		if !ok {
			// The workbench names the tabs itself until the page's Tabs has
			// painted; its scope then owns them (workspacePaneTabsHits).
			if state.deck.PaneMaximized(workspaceID) || !state.workspaceTabbed(workspaceID) {
				return gfx.EventResult{}, false
			}
			state.refreshWorkspaceViews()
			position := item(event.Target)
			if position < 0 || position >= len(state.workspacePaneTabIndices) {
				return gfx.EventResult{}, false
			}
			first := state.panes[state.workspacePaneTabIndices[position]]
			pane, ok = state.deck.Pane(workspaceID, layoutcore.PaneID(first.ID))
			if !ok {
				return gfx.EventResult{}, false
			}
		}
		return state.paneTabDoubleClick(workspaceID, pane.ID), true
	}
	return gfx.EventResult{}, false
}

// workspacePaneTabsKey is a ui.Tabs strip's keyboard for the tabs of a tabbed
// workspace: the arrows, Home and End move the focus and choose the tab it
// lands on.
func (state *State) workspacePaneTabsKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalNone || !state.terminalPage() || event.Target.Scope() != hitWorkspacePaneTabs || event.Release || event.Modifiers != 0 {
		return gfx.EventResult{}
	}
	state.refreshWorkspaceViews()
	if !state.workspaceViewTabbed {
		return gfx.EventResult{}
	}
	options := make([]components.TabOption, len(state.workspacePaneTabIndices))
	for position := range options {
		options[position].ID = hitWorkspacePaneTabs.At(position)
	}
	next, ok := components.TabsKeyDown(event.Target, options, components.TabsHorizontal, components.DirectionLTR, event.Key)
	if !ok {
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true, Activate: next}
}

// findWorkspacePaneTabsHits learns, after the page has painted, the scope the
// strip's tabs declared their hits in. The page names the Tabs itself, so its
// tabs are found as the tab hits inside the strip it laid out.
func (state *State) findWorkspacePaneTabsHits(canvas *gfx.Canvas) {
	state.workspacePaneTabsHits = 0
	if !state.workspacePaneTabsBox.Valid() {
		return
	}
	strip := state.workspacePaneTabsBox.Rect()
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && !hit.ID.IsZero() && pointInRect(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2, strip) {
			state.workspacePaneTabsHits = hit.ID.Scope()
			return
		}
	}
}

func (state *State) selectWorkspacePaneTab(index int) {
	id := state.deck.ActiveWorkspace()
	layout, ok := state.deck.Layout(id)
	if !ok || index < 0 || index >= len(state.panes) || index == state.workspacePaneTabActive {
		return
	}
	focus := layout.TabFocus(layoutcore.SessionID(state.panes[index].ID))
	state.activatePane(id, layoutcore.PaneID(focus))
}

// workspacePaneTabSessionID is the session a tab's switch button replaces: that
// of the pane the tab shows in front, which choosing the tab activates.
func (state *State) workspacePaneTabSessionID(index int) uint32 {
	layout, ok := state.deck.Layout(state.deck.ActiveWorkspace())
	if !ok || index < 0 || index >= len(state.panes) {
		return 0
	}
	focus := layoutcore.PaneID(layout.TabFocus(layoutcore.SessionID(state.panes[index].ID)))
	for _, pane := range state.panes {
		if pane.ID == focus {
			return pane.SessionID
		}
	}
	return state.panes[index].SessionID
}

func (state *State) workspacePaneTabLabel(index int) string {
	if index < 0 || index >= len(state.panes) {
		return ""
	}
	if session, ok := state.sessionByIDPointer(state.panes[index].SessionID); ok {
		return session.Title
	}
	return state.messages.LabelNewTab
}
