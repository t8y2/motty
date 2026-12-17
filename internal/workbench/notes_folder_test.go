package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestNotesLibraryFolderDoubleClick(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.setActiveSection(sectionNotes)
	n := &state.notes
	n.folders = []savedNoteFolder{{ID: "parent", Name: "Parent"}, {ID: "child", Name: "Child", Parent: "parent"}}
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() { state.Paint(&gfx.Canvas{}, size) }
	paint()
	click := func(count int) {
		var canvas gfx.Canvas
		canvas.BeginEventPass(n.page.tree.RowID(0), gfx.ClickInfo{Clicks: count})
		state.Paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		paint()
	}
	click(1)
	if n.folder != "parent" || n.view.expanded["parent"] {
		t.Fatal("a single click should only select the folder")
	}
	click(2)
	if !n.view.expanded["parent"] || len(n.view.treeScratch.rows) < 2 || n.view.treeScratch.rows[1].id != "child" {
		t.Fatal("double-click did not reveal the child folder")
	}
	click(1)
	click(2)
	if n.view.expanded["parent"] || len(n.view.treeScratch.rows) != 1 {
		t.Fatal("double-click did not collapse the folder")
	}
}
