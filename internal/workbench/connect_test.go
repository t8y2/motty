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

// The host search field accepts the same Unicode text through the native
// edit menu and the paste shortcut, without starting a connection.
func TestHostSearchClipboardPaste(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	driver := modalEventDriver(t, state)
	field := hitOf(t, driver, hitSearch).Bounds
	const value = "永中测试123"
	driver.SetClipboard(value)
	if err := driver.ClickButton(field.X+field.Width/2, field.Y+field.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if err := driver.ChooseTextMenu(app.TextMenuPaste); err != nil {
		t.Fatal(err)
	}
	if got := state.search.String(); got != value || driver.Snapshot().Focused != hitSearch {
		t.Fatalf("menu paste: search = %q, focus = %v", got, driver.Snapshot().Focused)
	}
	driver.SetClipboard("微软测试123")
	for _, key := range "av" {
		if handled, err := driver.Shortcut(key); err != nil || !handled {
			t.Fatalf("shortcut %c: handled=%v, err=%v", key, handled, err)
		}
	}
	if got := state.search.String(); got != "微软测试123" || len(state.sessions) != 0 {
		t.Fatalf("keyboard paste: search = %q, sessions = %d", got, len(state.sessions))
	}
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
