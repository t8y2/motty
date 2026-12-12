//go:build windows || darwin || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// The row the pointer or the keyboard is on is the picker's accent pill under
// its onAccent ink, the pair the flat list paints. The tree once filled that row
// with the component theme's neutral selection colour while the label kept the
// dark onAccent ink, so a hovered row read as an almost blank band. What matters
// is the pair, not either colour: the label has to stay readable on the row it
// is painted on.
func TestSnippetPickerSelectedRowKeepsItsLabelReadable(t *testing.T) {
	state := newTestState(t, testOptions(t))
	addTestSnippets(state, snippet{Name: "First", Command: "echo first"})
	state.openSnippetPicker()
	view := openPickerView(t, state, 1)
	row := dualHit(t, view, state.commandPalette.rowID(0))
	x, y := row.X+row.Width/2, row.Y+row.Height/2
	if err := view.Move(x, y); err != nil {
		t.Fatal(err)
	}
	snapshot := view.Snapshot()
	var ink, fill gfx.Color
	labelled, filled := false, false
	for _, text := range snapshot.Texts {
		if text.Value == "First" {
			ink, labelled = text.Style.Color, true
		}
	}
	// The last rounded rectangle over the row's middle is the one the row is
	// painted with; anything declared after it would cover the label as well.
	for _, primitive := range snapshot.Primitives {
		if primitive.Kind == app.RectanglePrimitive && primitive.Radius > 0 && pointInRect(x, y, primitive.Bounds) {
			fill, filled = primitive.Color, true
		}
	}
	if !labelled {
		t.Fatal("the row's label was not painted")
	}
	if !filled {
		t.Fatal("the selected row painted no fill")
	}
	if ratio := contrastRatio(rgb8(fill), rgb8(ink)); ratio < 4.5 {
		t.Fatalf("the selected row's label contrasts %.2f:1 with its fill (%v on %v)", ratio, rgb8(ink), rgb8(fill))
	}
}
