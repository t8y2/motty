package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func hostMoveGroupChoice(t *testing.T, state *State, value string) gfx.ID {
	t.Helper()
	canvas, _ := paintedTexts(state)
	for _, hit := range canvas.Hits() {
		if hit.ID.Scope() == hitHostGroupItemList && hit.Value == value && (hit.Role == gfx.RoleOption || hit.Role == gfx.RoleMenuItem) {
			return hit.ID
		}
	}
	t.Fatalf("no visible move-group choice for %q", value)
	return gfx.ID{}
}
