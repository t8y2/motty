//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/text"
)

// Shift-click in the document editor stretches the selection from its anchor
// to the clicked boundary, as it does in a desktop text editor.
func TestDocumentEditorShiftClickExtendsSelection(t *testing.T) {
	const source = "package main\n\nfunc calculateTotal() int {\n\treturn 42\n}\n"
	d := newCodeDocument(t, "main.go", source)
	view := openCodeDocumentWindow(t, d, 900, 600, 1)

	documentCaretAt(d, 2, 8)
	view.refresh(t)
	from, ok := d.ui.code.CaretBounds()
	if !ok {
		t.Fatal("caret bounds not visible at the selection start")
	}
	documentCaretAt(d, 2, 23)
	view.refresh(t)
	to, ok := d.ui.code.CaretBounds()
	if !ok {
		t.Fatal("caret bounds not visible at the shift-click point")
	}
	documentCaretAt(d, 2, 8)
	view.refresh(t)

	if err := view.Click(from.X+2, from.Y+from.Height/2); err != nil {
		t.Fatal(err)
	}
	anchor := d.editor.Caret()
	if got := d.editor.Selection(); got.Start != got.End || got.Start != anchor {
		t.Fatalf("click did not collapse the caret at the start: %+v (caret %d)", got, anchor)
	}

	if err := view.KeyDown("shift"); err != nil {
		t.Fatal(err)
	}
	if err := view.Click(to.X+2, to.Y+to.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.KeyUp("shift"); err != nil {
		t.Fatal(err)
	}

	want := text.Range{Start: anchor, End: d.editor.RuneIndex(text.OffsetAt(source, text.Position{Line: 2, Column: 23}))}
	if got := d.editor.Selection(); got != want {
		t.Fatalf("Shift-click selection = %+v, want %+v", got, want)
	}
	if d.editor.String() != source {
		t.Fatal("Shift-click changed the text")
	}
}
