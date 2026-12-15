package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func typeSearch(state *State, value string) {
	app.TextEvent{Kind: app.TextInsert, Text: value}.Apply(state.EditorFor(hitSearch))
	state.syncVisible()
}

func connectHit(t *testing.T, state *State) gfx.Hit {
	t.Helper()
	canvas, _ := paintedTexts(state)
	hit, ok := hitByID(canvas, hitConnect)
	if !ok {
		t.Fatal("no Connect button")
	}
	return hit
}

func doubleClick(state *State, target gfx.ID) gfx.EventResult {
	return pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2, Target: target})
}

// clickInEventPass delivers a press on id in the event pass of a paint, where
// the page's in-place action reads see it, as the runtime does.
func clickInEventPass(t testing.TB, state *State, size gfx.Size, id gfx.ID) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(id, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}
