package workbench

import (
	"slices"
	"testing"

	"motty/internal/sshconn"
)

func TestForwardListDragKeepsTheRunningForward(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connectToHost(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	addForwardRule(t, state, "Orders", freePort(t), "orders.test", 5432)
	addForwardRule(t, state, "Reports", 18081, "reports.test", 8080)
	addForwardRule(t, state, "Search", 19201, "search.test", 9200)
	id := state.forwards[0].ID
	state.Click(hitForwardRowToggleList.At(int(id)))
	runner := state.forwards[0].runner
	if runner == nil {
		t.Fatal("forward did not start")
	}
	view := openWorkbenchHeadless(t, state)
	start := findPaintedText(t, view, "Orders")
	end := findPaintedText(t, view, "Search")
	x, y := start.X+15, start.Y+8
	drop := end.Y + end.Height - 2
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Click(x, y))
	if state.selectedForwardID != id || state.forwards[0].runner != runner {
		t.Fatal("single click did not just select the row")
	}
	must(view.Press(x, y))
	must(view.Move(x, y+12))
	must(view.Move(x, drop))
	must(view.Frame())
	must(view.Release(x, drop))
	must(view.Rest())
	if state.forwards[2].ID != id || state.forwards[2].runner != runner || state.selectedForwardID != id || state.forwards[0].Label != "Reports" {
		t.Fatalf("after drag: %q %q %q, selected %d", state.forwards[0].Label, state.forwards[1].Label, state.forwards[2].Label, state.selectedForwardID)
	}
	// The next double-click must still target Orders at its new position.
	moved := findPaintedText(t, view, "Orders")
	must(view.DoubleClick(moved.X+15, moved.Y+8))
	must(view.Rest())
	for i := range state.forwards {
		if state.forwardActive(&state.forwards[i]) {
			t.Fatalf("%s active after double-clicking the moved Orders row", state.forwards[i].Label)
		}
	}

	// The record key changes with the port. The edited row keeps its place.
	state.Click(hitForwardRowEditList.At(int(state.forwards[0].ID)))
	replaceForwardField(state, hitForwardDialogLocalPort, "18082")
	state.Click(hitForwardDialogSubmit)
	reopened := newTestState(t, options)
	if reopened.forwards[2].ID != id || reopened.forwards[0].Label != "Reports" || reopened.forwards[0].LocalPort != 18082 {
		t.Fatal("forward order was lost on reload")
	}
}

func TestForwardListDragCancelsWhenMCPRemovesAnEarlierRule(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	for i, name := range []string{"Alpha", "Bravo", "Charlie", "Delta"} {
		addForwardRule(t, state, name, uint16(18080+i), "example.test", 8080)
	}
	view := openWorkbenchHeadless(t, state)
	start := findPaintedText(t, view, "Bravo")
	end := findPaintedText(t, view, "Delta")
	x, y := start.X+15, start.Y+8
	drop := end.Y + end.Height - 2
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(view.Press(x, y))
	must(view.Move(x, y+12))
	must(view.Move(x, drop))
	must(view.Frame())
	// Bravo's old row now holds Charlie. Releasing must not move it.
	_, err := state.desktopMCPRemoveForward(state.forwards[0])
	must(err)
	must(view.Frame())
	must(view.Release(x, drop))
	must(view.Rest())
	check := func(where string, s *State) {
		t.Helper()
		var names []string
		for _, f := range s.forwards {
			names = append(names, f.Label)
		}
		if !slices.Equal(names, []string{"Bravo", "Charlie", "Delta"}) {
			t.Errorf("%s: order after removing Alpha = %v, want [Bravo Charlie Delta]", where, names)
		}
	}
	check("after drop", state)
	check("after reload", newTestState(t, options))
}

func TestForwardListDoubleClickTogglesOnlyThatRow(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connectToHost(t, state, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	addForwardRule(t, state, "Dashboard", freePort(t), "dashboard.test", 8443)
	addForwardRule(t, state, "Reports", 18081, "reports.test", 8080)
	view := openWorkbenchHeadless(t, state)
	row := findPaintedText(t, view, "Dashboard")
	toggle := func() {
		t.Helper()
		if err := view.DoubleClick(row.X+10, row.Y+8); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	toggle()
	if state.forwards[0].runner == nil || state.forwardActive(&state.forwards[1]) {
		t.Fatal("double-click did not start just the first row")
	}
	// A list submission from the keyboard is not a pointer double-click.
	if err := view.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.forwards[0].runner == nil {
		t.Fatal("Enter stopped a running forward")
	}
	toggle()
	if state.forwardActive(&state.forwards[0]) || state.forwardActive(&state.forwards[1]) {
		t.Fatal("double-click did not stop the first row")
	}
}

func TestForwardListKeyboardAndDuplicateEndpoints(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	addForwardRule(t, state, "First", 18200, "same.test", 8080)
	addForwardRule(t, state, "Other", 18300, "other.test", 8080)
	addForwardRule(t, state, "Second", 18200, "same.test", 8080)
	view := openWorkbenchHeadless(t, state)
	row := findPaintedText(t, view, "First")
	if err := view.Click(row.X+10, row.Y+8); err != nil {
		t.Fatal(err)
	}
	if err := view.Keys("Down"); err != nil {
		t.Fatal(err)
	}
	if state.selectedForwardID != state.forwards[1].ID {
		t.Fatalf("Down selected %v", state.selectedForwardID)
	}
	state.reorderForward([]int{2}, 0)
	restored := newTestState(t, options)
	if restored.forwards[0].Label != "Second" || restored.forwards[1].Label != "First" || restored.forwards[2].Label != "Other" {
		t.Fatalf("duplicate endpoints: %q %q %q", restored.forwards[0].Label, restored.forwards[1].Label, restored.forwards[2].Label)
	}
}
