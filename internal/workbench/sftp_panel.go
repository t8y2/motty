package workbench

import (
	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

var hitSFTPPanelSide = tree.ID(sftpHits, "panel-side")

// hitSFTPDetachPanel opens the full file manager from the docked panel's title
// row. The rail's hitSFTPDetach runs the same action, but one identity names one
// painted control, so the panel has its own: the rail's placement is checked
// against the panel's rectangle, and a shared name would read as a misplaced
// rail.
var hitSFTPDetachPanel = tree.ID(sftpHits, "detach-panel")

// Defaults initialize a workspace once. Selecting a tab, reconnecting or adding
// a split must not overwrite the presentation already chosen for it.
// A cold application restore deliberately starts from the configured defaults.
func (state *State) initializeSFTPPanel(id layoutcore.WorkspaceID, restoring bool) {
	context, ok := state.deck.Context(id)
	if !ok || context.Kind != layoutcore.ContextNone && (!restoring || context.Kind != layoutcore.ContextSFTP) {
		return
	}
	pane, _ := state.deck.Pane(id, state.deck.ActivePane(id))
	session, capable := state.sessionByIDPointer(uint32(pane.SessionID))
	capable = capable && session.canBrowseFiles()
	if !capable && context.Kind == layoutcore.ContextNone {
		return // an empty tab can initialize when a file-capable host is bound
	}
	context.Kind, context.Open = layoutcore.ContextSFTP, capable && state.sftpPanelAutoOpen
	if !restoring {
		if state.sftpPanelWidth > 0 {
			context.Width = state.sftpPanelWidth
		}
		if state.monitorWidth > 0 {
			context.MonitorWidth = state.monitorWidth
		}
	}
	_ = state.deck.SetContext(id, context)
}

func (state *State) sftpPanelMoveAction() (uint8, string) {
	return state.panelMoveAction(sidePanelFiles)
}

// toggleSFTPPanelSide moves the files panel to the other side, by moving the
// tools that open it (panel_side.go).
func (state *State) toggleSFTPPanelSide() {
	id := state.deck.ActiveWorkspace()
	context, ok := state.deck.Context(id)
	if !ok || !context.Open || context.Kind != layoutcore.ContextSFTP {
		return
	}
	state.draggedContextDivider = false
	state.contextRect = gfx.Rect{}
	state.movePanelSide(sidePanelFiles) // refits every workspace and saves
}

// contextPanelLayout is the geometry the docked files panel and its divider
// share: the workspace the panel sits in, its width and the widths it may take.
func (state *State) contextPanelLayout(size gfx.Size, context layoutcore.ContextState) (base gfx.Rect, width, minimum, maximum float32) {
	base = state.baseWorkspacePixelBounds(size)
	width = state.contextPanelWidth(base, context)
	minimum = state.contextPanelExtent(base, layoutcore.MinContextWidth)
	maximum = state.contextPanelExtent(base, layoutcore.MaxContextWidth)
	// The assistant and the monitor dock nearer the window's edges, each on its
	// own side; the files panel takes the room between them.
	workspace := state.deck.ActiveWorkspace()
	for _, outer := range [...]struct {
		panel   sidePanel
		reserve float32
	}{{sidePanelAssistant, state.aiReserve(workspace, size)}, {sidePanelMonitor, state.independentMonitorReserve(workspace, size)}} {
		if state.panelOnLeft(outer.panel) {
			base.X += outer.reserve
		}
		base.Width -= outer.reserve
	}
	return base, width, minimum, maximum
}

// contextPanelRect is where the docked panel sits in base, and handleX is the
// one-pixel divider between it and the workspace.
func contextPanelRect(base gfx.Rect, width float32, side layoutcore.ContextSide) (panel gfx.Rect, handleX float32) {
	panel = gfx.Rect{X: base.X, Y: base.Y, Width: width, Height: base.Height}
	handleX = base.X + width
	if side == layoutcore.ContextRight {
		panel.X = base.X + base.Width - width
		handleX = base.X + base.Width - 1 - width
	}
	return panel, handleX
}
