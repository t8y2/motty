package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The process list refreshes every few seconds and sorts by CPU, so the row the
// user aims at moves: the list must keep naming it by its key, or a click
// reaches the row that took its place (#2750).
func TestRemoteProcessRowKeepsItsIdentityAcrossARefreshSort(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	rows := make([]remoteRow, 40)
	for index := range rows {
		rows[index] = remoteRow{
			key:        fmt.Sprintf("process-%02d", index),
			selectable: true,
			cells: [remoteMaxColumns]string{
				fmt.Sprint(3000 + index), "motty", "0.0", "0.0", "00:01", "",
				fmt.Sprintf("/tmp/motty-probe-%02d", index),
			},
		}
	}
	state.remote.rows = rows

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	list := &state.remote.lists[remoteProcesses]
	aimed := state.remote.rows[0].key
	id := list.RowID(0)
	if id.IsZero() {
		t.Fatal("the first row has no identity")
	}

	// The refresh sorts: five processes above the aimed one drop below it, and
	// others take their place.
	sorted := append([]remoteRow{}, rows[5:]...)
	sorted = append(sorted, rows[:5]...)
	state.remote.rows = sorted
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	moved := -1
	for index := range sorted {
		if list.RowID(index) == id {
			moved = index
			break
		}
	}
	if moved < 0 {
		t.Fatal("the row the click was aimed at has no identity after the sort")
	}
	if got := state.remote.rows[moved].key; got != aimed {
		t.Fatalf("the click reaches row %d, which is %q, not %q", moved, got, aimed)
	}
}

// A press on a row's checkbox or expand control carries the row's identity too:
// after a refresh moved the rows, it must still act on the row it was aimed at
// (#2750; the row's own press is fixed by the test above).
func TestRemoteRowCheckReachesTheRowItWasAimedAtAfterARefreshSort(t *testing.T) {
	state, _, _ := openRemoteToolsDialog(t)
	state.remote.tab = remoteProcesses
	rows := make([]remoteRow, 40)
	for index := range rows {
		rows[index] = remoteRow{
			key:        fmt.Sprintf("process-%02d", index),
			kind:       remoteRowNormal,
			selectable: true,
			cells: [remoteMaxColumns]string{
				fmt.Sprint(3000 + index), "motty", "0.0", "0.0", "00:01", "",
				fmt.Sprintf("/tmp/motty-probe-%02d", index),
			},
		}
	}
	state.remote.rows = rows
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	id := state.remote.rowCheckID(0)
	aimed := state.remote.rows[0].key

	sorted := append([]remoteRow{}, rows[5:]...)
	sorted = append(sorted, rows[:5]...)
	state.remote.rows = sorted
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	state.clickRemoteTools(id)
	if len(state.remote.checkedKeys) != 1 {
		t.Fatalf("the press checked %d rows, want 1", len(state.remote.checkedKeys))
	}
	for key := range state.remote.checkedKeys {
		if key != aimed {
			t.Fatalf("the press checked %q, not the row it was aimed at %q", key, aimed)
		}
	}
}
