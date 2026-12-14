package workbench

import (
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

// rightRailTools lists the catalog tools the last paint placed on the right
// rail, in the order the rail shows them.
func rightRailTools(state *State) []string {
	var keys []string
	for _, hit := range state.toolbarDock.hits[:state.toolbarDock.count] {
		if entry, ok := toolbarDockIdentity(hit.tool.id); ok && toolbarDockVertical(hit.zone) && !toolbarDockLeft(hit.zone) {
			keys = append(keys, entry.Key)
		}
	}
	return keys
}

// #2921: with every terminal toolbar entry enabled, the right rail of a
// workspace showed only a few tools while a standalone terminal showed them all.
func TestWorkspaceRailShowsTheEnabledTerminalToolbarTools(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.activeSection = sectionTerminal
	state.terminalToolbarPosition = terminalToolbarRight
	state.openToolbarSettings(toolbarTerminal)
	state.clickToolbarSettings(hitToolbarEnableAll)
	state.closeModal()
	size := gfx.Size{Width: 1200, Height: 800}
	state.Resize(size)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	standalone := rightRailTools(state)
	for _, key := range []string{"record", "split-horizontal", "encoding"} {
		if !slices.Contains(standalone, key) {
			t.Fatalf("the standalone terminal does not show %q on its rail: %v", key, standalone)
		}
	}

	// The same session, in a workspace tab.
	workspaceID := state.deck.ActiveWorkspace()
	state.managedWorkspaceLayouts = map[layoutcore.WorkspaceID]layoutcore.LayoutSpec{workspaceID: layoutcore.GridSpec(1)}
	state.Resize(size)
	canvas.Reset()
	state.Paint(&canvas, size)
	if workspace := rightRailTools(state); !slices.Equal(workspace, standalone) {
		t.Fatalf("the workspace rail does not follow the terminal toolbar settings:\n got %v\nwant %v", workspace, standalone)
	}
}
