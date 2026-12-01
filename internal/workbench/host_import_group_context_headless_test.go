//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/sessionimport"
)

func TestImportedGroupsOfferContextActions(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	entries := make([]sessionimport.Entry, 5)
	for index := range entries {
		group := fmt.Sprintf("Group %d", index)
		if index == 0 {
			group = "自己"
		}
		entries[index] = sessionimport.Entry{
			Name: fmt.Sprintf("Host %d", index), Group: group,
			Host: fmt.Sprintf("host-%d.invalid", index), Protocol: sessionimport.SSH,
		}
	}
	if err := state.stageSessionImport(state.sessionImportPlan(sessionimport.Result{Entries: entries}), false); err != nil {
		t.Fatal(err)
	}
	for index := range state.hostGroups {
		state.hostGroups[index].Expanded = false
	}
	state.rebuildHostTreeRows()
	state.activeSection = sectionHosts
	state.hostView = hostViewGrid
	state.hostSide.open = false
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1210, Height: 605, Tree: Tree(), Paint: state.Paint,
		OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: func(context app.TextInputContext) *app.TextInput {
			if editor := state.EditorFor(context.ID); editor != nil {
				return &app.TextInput{Editor: editor}
			}
			return nil
		},
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	group, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostGroupOpenList.At(state.hostGroupIndex("自己")))
	if !ok {
		t.Fatal("imported root group is not visible")
	}
	if err := view.RightClick(group.Bounds.X+60, group.Bounds.Y+group.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.groupActions.open {
		t.Fatal("right-clicking an imported group did not open its actions")
	}
	if err := view.Keys("Escape"); err != nil {
		t.Fatal(err)
	}
	area := state.chrome.hostList
	at := gfx.Point{X: area.X + 100, Y: area.Y + area.Height - 15}
	if err := view.RightClick(at.X, at.Y); err != nil {
		t.Fatal(err)
	}
	if !state.hostBlankMenu.open {
		t.Fatal("right-clicking below imported groups did not open New Group")
	}
	row, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostBlankNewGroup)
	if !ok {
		t.Fatal("New Group is not visible in the blank-space menu")
	}
	if err := view.Click(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalMoveHostGroup || state.groupActions.op != hostGroupCreateRoot {
		t.Fatal("New Group did not open the root group editor")
	}
	field, ok := hitByIDSnapshot(view.Snapshot().Hits, hitMoveGroupField)
	if !ok {
		t.Fatal("the new group editor has no name field")
	}
	if err := view.Click(field.Bounds.X+field.Bounds.Width/2, field.Bounds.Y+field.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Type("New Group"); err != nil {
		t.Fatal(err)
	}
	submit, ok := hitByLabelSnapshot(view.Snapshot().Hits, state.messages.HostGroupActions.Create)
	if !ok {
		t.Fatalf("the new group editor has no %q button", state.messages.HostGroupActions.Create)
	}
	if err := view.Click(submit.Bounds.X+submit.Bounds.Width/2, submit.Bounds.Y+submit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.hostGroupIndex("New Group") < 0 {
		t.Fatalf("the new group was not created: modal=%v name=%q error=%q", state.modal, state.hostGroupEditor.String(), state.dialogError)
	}
	if restarted := newTestState(t, state.options); restarted.hostGroupIndex("New Group") < 0 {
		t.Fatal("the new group was not saved")
	}
}
