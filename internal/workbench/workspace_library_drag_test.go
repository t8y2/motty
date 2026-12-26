package workbench

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestWorkspaceLibraryDragReordersSavedTemplates(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	for _, name := range []string{"Frontend", "Backend", "Staging"} {
		template, err := NewWorkspaceTemplate(name, []string{workspaceLocalTerminalRef}, DefaultWorkspaceLayout(1))
		if err != nil {
			t.Fatal(err)
		}
		state.templates = append(state.templates, template)
	}
	state.selectedWorkspaceTemplateID = state.templates[1].ID
	state.workspaceLibraryExpanded = true
	state.setActiveSection(sectionWorkspaces)
	if !state.saveResult() {
		t.Fatal("could not save templates")
	}
	view := openWorkbenchHeadless(t, state)
	start := dualHit(t, view, hitWorkspaceTemplateRowList.At(0))
	end := dualHit(t, view, hitWorkspaceTemplateRowList.At(2))
	x, top, bottom := start.X+60, start.Y+start.Height/4, end.Y+end.Height*3/4
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(s *State, want ...string) {
		t.Helper()
		var names []string
		for _, template := range s.templates {
			names = append(names, template.Name)
		}
		if !slices.Equal(names, want) {
			t.Fatalf("workspace order = %q, want %q", names, want)
		}
	}
	must(view.Press(x, top))
	must(view.Move(x, bottom))
	must(view.Release(x, bottom))
	must(view.Rest())
	check(state, "Backend", "Staging", "Frontend")
	if !state.workspaceLibraryExpanded || state.selectedWorkspaceTemplateID != state.templates[0].ID {
		t.Fatal("drag changed the expanded workspace")
	}
	state.keepWindows = keepWindowsNever
	if !state.saveResult() {
		t.Fatal("could not save a subsequent preference change")
	}
	check(newTestState(t, options), "Backend", "Staging", "Frontend")

	// A cancelled drag and a failed save both leave the list alone.
	must(view.Press(x, bottom))
	must(view.Move(x, top))
	must(view.Keys("Escape"))
	must(view.Release(x, top))
	check(state, "Backend", "Staging", "Frontend")
	// Opening a dialog mid-drag gives Escape to the dialog.
	must(view.Press(x, bottom))
	must(view.Move(x, top))
	if !state.workspaceLibraryDrag.Dragging() {
		t.Fatal("header drag did not start")
	}
	state.openCommandPalette()
	must(view.Frame())
	if state.workspaceLibraryDrag.Dragging() {
		t.Fatal("header drag survived opening the command palette")
	}
	must(view.Keys("Escape"))
	must(view.Release(x, top))
	if state.modal != modalNone {
		t.Fatal("Escape did not dismiss the command palette")
	}
	check(state, "Backend", "Staging", "Frontend")

	state.pauseSave++
	must(view.Press(x, bottom))
	must(view.Move(x, top))
	must(view.Release(x, top))
	state.pauseSave--
	check(state, "Backend", "Staging", "Frontend")

	must(view.Press(x, bottom))
	must(view.Move(x, top))
	must(view.Release(x, top))
	check(state, "Frontend", "Backend", "Staging")
	check(newTestState(t, options), "Frontend", "Backend", "Staging")
}

func TestWorkspaceLibraryDragScrollsPastVisibleRows(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for i := range 13 {
		template, err := NewWorkspaceTemplate(fmt.Sprintf("Workspace %d", i), []string{workspaceLocalTerminalRef}, DefaultWorkspaceLayout(1))
		if err != nil {
			t.Fatal(err)
		}
		state.templates = append(state.templates, template)
	}
	state.setActiveSection(sectionWorkspaces)
	if !state.saveResult() {
		t.Fatal("could not save templates")
	}
	view := openWorkbenchHeadless(t, state)
	start := dualHit(t, view, hitWorkspaceTemplateRowList.At(0))
	x, bottom := start.X+60, state.workspaceLibraryBounds.Y+state.workspaceLibraryBounds.Height-5
	if err := view.Press(x, start.Y+20); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, bottom); err != nil {
		t.Fatal(err)
	}
	if err := view.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, bottom); err != nil {
		t.Fatal(err)
	}
	if state.templates[12].Name != "Workspace 0" {
		t.Fatalf("drop at bottom left %q last at offset %v", state.templates[12].Name, state.workspaceLibraryScroll)
	}
}
