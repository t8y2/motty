package workbench

import (
	"slices"
	"testing"

	"motty/internal/term"
)

func TestRowPaddingKeepsCursorAndStyledBlanks(t *testing.T) {
	cells := make([]term.Cell, 120)
	cells[0].R = 'x'
	cells[3].R = 'z'
	cells[6].Attr = term.Underline
	cells[7].Attr = term.Strike
	for _, cursor := range []int{-1, 8, 79, 119} {
		var a, b rowCache
		var padded, short rowEntry
		a.build(&padded, term.Row{Cells: cells}, 120, cursor, cellSpan{}, &darkPalette, false, nil)
		b.build(&short, term.Row{Cells: cells[:8]}, 120, cursor, cellSpan{}, &darkPalette, false, nil)
		if padded.text != "x  z    " || padded.text != short.text || padded.usedCols != short.usedCols || !slices.Equal(padded.runs, short.runs) || !slices.Equal(padded.spans, short.spans) {
			t.Fatalf("cursor %d: padded=%+v short=%+v", cursor, padded, short)
		}
	}
}
