//go:build darwin || windows || linux

package workbench

import (
	"slices"
	"testing"
)

// TestTheSessionsPanelHeaderOpensANewGroup covers the header the session
// manager shows over the terminals: a list with no empty space left to press
// needs the group dialog without the blank menu (#1950).
func TestTheSessionsPanelHeaderOpensANewGroup(t *testing.T) {
	state := hostsPanelFixture(t)
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitHostsPanelNewGroup); !ok {
		t.Fatal("the session manager's header does not offer a new group")
	}
	state.Click(hitHostsPanelNewGroup)
	if state.modal != modalMoveHostGroup || state.groupActions.op != hostGroupCreateRoot {
		t.Fatalf("new group from the header: modal %v op %v", state.modal, state.groupActions.op)
	}
	state.hostGroupEditor.Insert("ops")
	state.Click(hitMoveGroupSubmit)
	if state.hostGroupIndex("ops") < 0 {
		t.Fatal("the group named from the header was not created")
	}
}

// TestTheCommandPaletteOpensANewGroup keeps the group dialog reachable from the
// keyboard, beside the command that adds a host.
func TestTheCommandPaletteOpensANewGroup(t *testing.T) {
	state := hostsPanelFixture(t)
	state.rebuildCommandPalette()
	entry := -1
	for index := range state.commandPalette.entries {
		if state.commandPalette.entries[index].target == hitNewHostGroup {
			entry = index
			break
		}
	}
	if entry < 0 {
		t.Fatal("the command palette does not offer a new group")
	}
	visible := slices.Index(state.commandPalette.visible, entry)
	if visible < 0 {
		t.Fatal("the new group command is not among the palette's rows")
	}
	state.executeCommandPalette(visible)
	if state.modal != modalMoveHostGroup || state.groupActions.op != hostGroupCreateRoot {
		t.Fatalf("new group from the palette: modal %v op %v", state.modal, state.groupActions.op)
	}
}
