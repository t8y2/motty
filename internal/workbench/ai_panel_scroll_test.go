package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestAIConversationKeyboardAndContentDrag(t *testing.T) {
	state, _ := panelState(t, nil)
	state.setAIPanelVisibility(true)
	state.ai.input.Insert("first draft line\nsecond draft line")
	for row := range 6 {
		state.ai.items = append(state.ai.items, aiItem{
			kind: aiAssistant,
			text: fmt.Sprintf("Answer %d\n\n", row+1) + strings.Repeat("One more line of output.\n", 35),
		})
	}
	state.ai.panel.scrollToEnd = true
	view := openWorkbenchHeadless(t, state)
	rest := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	offset := func() float32 { return aiListScroll(t, state).Offset }
	key := func(key gfx.Key) { rest(view.Driver().Key(key, 0)) }

	last := len(state.ai.items) - 1
	clickSnapshotHit(t, view, hitAIAnswerText.At(last))
	before := offset()
	key(gfx.KeyUp)
	oneLine := before - offset()
	if oneLine <= 0 {
		t.Fatalf("Up did not scroll a focused answer: %v -> %v", before, offset())
	}
	key(gfx.KeyDown)
	if offset() <= before-oneLine {
		t.Fatal("Down did not scroll a focused answer")
	}
	before = offset()
	key(gfx.KeyPageUp)
	if before-offset() <= oneLine {
		t.Fatal("Page Up did not move farther than Up")
	}
	before = offset()
	key(gfx.KeyPageDown)
	if offset()-before <= oneLine {
		t.Fatal("Page Down did not move farther than Down")
	}

	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAIMessageViewport)
	if !ok {
		t.Fatal("conversation viewport is missing")
	}
	x, y := hit.Bounds.X+aiPad/2, hit.Bounds.Y+hit.Bounds.Height/3
	rest(view.Move(x, y))
	if snapshot := view.Snapshot(); snapshot.Hovered != hitAIMessageViewport || snapshot.Cursor != app.CursorGrab {
		t.Fatalf("the conversation gutter is not a grab surface: hit=%v cursor=%v", snapshot.Hovered, snapshot.Cursor)
	}
	before = offset()
	rest(view.Press(x, y))
	if snapshot := view.Snapshot(); snapshot.Focused != hitAIMessageViewport || snapshot.Cursor != app.CursorGrabbing || offset() != before {
		t.Fatalf("press did not grab the viewport in place: focus=%v cursor=%v offset=%v", snapshot.Focused, snapshot.Cursor, offset())
	}
	// Cross from the gutter into the answers without turning the drag into a
	// text selection or losing the captured viewport.
	rest(view.Move(hit.Bounds.X+hit.Bounds.Width/2, y+hit.Bounds.Height/4))
	if offset() >= before || !aiListScroll(t, state).ContentDragging() || state.ai.panel.hasAITextSelection() {
		t.Fatalf("drag did not pan the conversation: %v -> %v", before, offset())
	}
	rest(view.Release(hit.Bounds.X+hit.Bounds.Width/2, y+hit.Bounds.Height/4))
	if aiListScroll(t, state).ContentDragging() {
		t.Fatal("release did not end the content drag")
	}
	before = offset()
	key(gfx.KeyPageDown)
	if offset() <= before {
		t.Fatal("the focused viewport did not accept paging after the drag")
	}

	clickSnapshotHit(t, view, hitAIInput)
	before = offset()
	key(gfx.KeyUp)
	key(gfx.KeyPageUp)
	if offset() != before {
		t.Fatal("editing keys in the composer moved the conversation")
	}
}
