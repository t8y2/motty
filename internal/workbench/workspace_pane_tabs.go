package workbench

import (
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
	state.workspacePaneTabChoice = active
	width := float32(len(state.workspacePaneTabIndices)) * workspacePaneTabWidth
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
			state.workspacePaneTabsBox = ui.Tabs(&state.workspacePaneTabChoice, state.workspacePaneTabIndices, state.workspacePaneTabLabel).
				Line().Width(width)
		})
	})
	if choice := state.workspacePaneTabChoice; choice != active {
		ui.After(func() { state.selectWorkspacePaneTab(choice) })
	}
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

func (state *State) workspacePaneTabLabel(index int) string {
	if index < 0 || index >= len(state.panes) {
		return ""
	}
	if session, ok := state.sessionByIDPointer(state.panes[index].SessionID); ok {
		return session.Title
	}
	return state.messages.LabelNewTab
}
