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

// A path deeper than the tree supports must not expose move commands during a copy.
func TestFlatCopyToOnlyOffersDestinations(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Group = "a/b/c/d/e/f/g/h/i"
	state.hostDataChanged()
	state.hostActionIDs = []uint32{state.hosts[0].ID}
	state.openCopyHostGroupMenu()
	canvas, _ := paintedTexts(state)
	if state.moveGroupTree() != nil || !state.hostGroupCopy {
		t.Fatal("expected the flat copy picker")
	}
	for _, id := range []gfx.ID{hitHostGroupNone, hitHostGroupNew} {
		if _, ok := hitByID(canvas, id); ok {
			t.Fatalf("copy picker offered %s", tree.Text(id))
		}
	}
	hostMoveGroupChoice(t, state, "Network")
}
