package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/store"
)

func aiScrollbarPanel(t testing.TB) *State {
	t.Helper()
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	longConversation(state, 40)
	return state
}

func aiScrollEqual(a, b float32) bool {
	const tolerance = 0.001
	return a-b < tolerance && b-a < tolerance
}

// aiScrollbarCanvas paints the panel once so the bar is declared and the canvas
// listens for its pointer, which viva's scrollbar gesture needs before a wheel or
// a press can be delivered to it.
func aiScrollbarCanvas(state *State, at time.Duration, pressed gfx.ID) *gfx.Canvas {
	canvas := &gfx.Canvas{}
	canvas.SetClock(func() time.Duration { return at })
	canvas.SetInteraction(gfx.ID{}, pressed, gfx.ID{}, false)
	state.Paint(canvas, panelWide)
	return canvas
}

// aiScrollbarPress delivers one pointer event to the panel's bar, with the press
// held on bar so the gesture sees a press the runtime still reports.
func aiScrollbarPress(state *State, canvas *gfx.Canvas, pressed gfx.ID, event gfx.PointerEvent) *gfx.Canvas {
	canvas.DeliverPointer(event, panelWide, func(c *gfx.Canvas, size gfx.Size) {
		c.SetInteraction(gfx.ID{}, pressed, gfx.ID{}, false)
		state.Paint(c, size)
	})
	return canvas
}

// aiScrollbarFrame paints one frame of a press that is still held, so the
// gesture's own frame requests page the view again.
func aiScrollbarFrame(state *State, canvas *gfx.Canvas, at time.Duration, pressed gfx.ID) {
	canvas.Reset()
	canvas.BeginFrame()
	canvas.SetClock(func() time.Duration { return at })
	canvas.SetInteraction(gfx.ID{}, pressed, gfx.ID{}, false)
	state.Paint(canvas, panelWide)
	canvas.EndFrame()
}

func aiScrollbarEvent(state *State, target gfx.ID, kind gfx.PointerEventKind, y float32, captured bool) gfx.PointerEvent {
	geometry := state.ai.panel.scrollbar.geometry
	return gfx.PointerEvent{
		Kind: kind, Button: gfx.PointerButtonPrimary, Target: target,
		X: geometry.Track.X + geometry.Track.Width/2, Y: y,
		Viewport: panelWide, Captured: captured,
	}
}

func TestAIMessageScrollbarSemantics(t *testing.T) {
	state := aiScrollbarPanel(t)
	canvas, _ := paintAt(state, panelWide)
	bar := panelHit(t, canvas, hitAIMessageBar)
	if bar.Role != gfx.RoleSlider || bar.Label != state.messages.AIPanel.ScrollbarLabel || bar.Value != "100%" {
		t.Fatalf("message scrollbar semantics = %+v", bar)
	}
	geometry := state.ai.panel.scrollbar.geometry
	if geometry.MaxOffset <= 0 || geometry.Thumb.Height <= 0 {
		t.Fatalf("long conversation has no scrollbar: %+v", geometry)
	}
}

func TestAMessageScrollbarThumbDragMovesTheView(t *testing.T) {
	state := aiScrollbarPanel(t)
	canvas := aiScrollbarCanvas(state, 0, gfx.ID{})
	geometry := state.ai.panel.scrollbar.geometry
	atEnd := aiListScroll(t, state).Offset
	grab := geometry.Thumb.Y + geometry.Thumb.Height/2
	aiScrollbarPress(state, canvas, hitAIMessageBar, aiScrollbarEvent(state, hitAIMessageBar, gfx.PointerDown, grab, false))
	if !state.ai.panel.messageScroll.Dragging() {
		t.Fatal("a press on the thumb did not start the drag")
	}
	if aiListFollows(state) {
		t.Fatal("holding the thumb kept the live edge")
	}
	_ = atEnd
	aiScrollbarPress(state, canvas, hitAIMessageBar, aiScrollbarEvent(state, hitAIMessageBar, gfx.PointerMove, geometry.Track.Y, true))
	if got := aiListScroll(t, state).Offset; got != 0 {
		t.Fatalf("dragging the thumb to the top left the view at %v", got)
	}
	aiScrollbarPress(state, canvas, hitAIMessageBar, aiScrollbarEvent(state, hitAIMessageBar, gfx.PointerUp, geometry.Track.Y, true))
}

func TestAMessageScrollbarTrackPressPagesWhileItIsHeld(t *testing.T) {
	const start = 10 * time.Second
	state := aiScrollbarPanel(t)
	canvas := aiScrollbarCanvas(state, start, gfx.ID{})
	geometry := state.ai.panel.scrollbar.geometry
	aiListScroll(t, state).ScrollTo(0)
	aiScrollbarFrame(state, canvas, start, gfx.ID{})
	geometry = state.ai.panel.scrollbar.geometry
	thumb := geometry.Thumb
	below := geometry.Track.Y + geometry.Track.Height - 1
	if below <= thumb.Y+thumb.Height {
		t.Fatalf("the track has no room below the thumb: %+v", geometry)
	}
	aiScrollbarPress(state, canvas, hitAIMessageBar, aiScrollbarEvent(state, hitAIMessageBar, gfx.PointerDown, below, false))
	page := state.ai.panel.list.Height
	first := aiListScroll(t, state).Offset
	if first <= 0 || first > page {
		t.Fatalf("a press on the track paged to %v, want one page within %v", first, page)
	}
	// While the press is held the gesture pages again once its own delay passes,
	// and not before.
	aiScrollbarFrame(state, canvas, start+base.ScrollbarTrackDelay/2, hitAIMessageBar)
	if got := aiListScroll(t, state).Offset; !aiScrollEqual(got, first) {
		t.Fatalf("a frame before the delay moved the view from %v to %v", first, got)
	}
	aiScrollbarFrame(state, canvas, start+base.ScrollbarTrackDelay+base.ScrollbarTrackInterval, hitAIMessageBar)
	second := aiListScroll(t, state).Offset
	if second <= first {
		t.Fatalf("a held press did not page again: %v then %v", first, second)
	}
	// Letting the press go ends it: later frames do not move the view.
	aiScrollbarPress(state, canvas, gfx.ID{}, aiScrollbarEvent(state, hitAIMessageBar, gfx.PointerUp, below, true))
	aiScrollbarFrame(state, canvas, start+time.Hour, gfx.ID{})
	if got := aiListScroll(t, state).Offset; !aiScrollEqual(got, second) {
		t.Fatalf("a released press kept paging, from %v to %v", second, got)
	}
}

func TestAIScrollbarKeyboardAndAccessibleValue(t *testing.T) {
	state := aiScrollbarPanel(t)
	paintAt(state, panelWide)
	key := func(k gfx.Key) gfx.EventResult {
		return state.Key(gfx.KeyEvent{Key: k, Target: hitAIMessageBar})
	}
	if result := key(gfx.KeyHome); !result.Handled || aiListScroll(t, state).Offset != 0 {
		t.Fatalf("Home = %+v offset=%v", result, aiListScroll(t, state).Offset)
	}
	if result := key(gfx.KeyDown); !result.Handled || aiListScroll(t, state).Offset != 24 {
		t.Fatalf("Down = %+v offset=%v", result, aiListScroll(t, state).Offset)
	}
	if result := key(gfx.KeyPageDown); !result.Handled || !aiScrollEqual(aiListScroll(t, state).Offset, 24+gfx.ScrollPage(state.ai.panel.list.Height)) {
		t.Fatalf("PageDown = %+v offset=%v", result, aiListScroll(t, state).Offset)
	}
	if result := key(gfx.KeyEnd); !result.Handled || aiListScroll(t, state).Offset != state.ai.panel.maxScroll {
		t.Fatalf("End = %+v offset=%v", result, aiListScroll(t, state).Offset)
	}
	if result := key(gfx.KeyUp); !result.Handled || aiListScroll(t, state).Offset != state.ai.panel.maxScroll-24 {
		t.Fatalf("Up = %+v offset=%v", result, aiListScroll(t, state).Offset)
	}
	key(gfx.KeyHome)
	canvas, _ := paintAt(state, panelWide)
	if value := panelHit(t, canvas, hitAIMessageBar).Value; value != "0%" {
		t.Fatalf("scrollbar value at start = %q", value)
	}
}

func TestAIScrollbarZeroTravelKeepsItsOffset(t *testing.T) {
	geometry := components.MessageScrollerGeometry{
		Track: gfx.Rect{Height: 18}, Thumb: gfx.Rect{Height: 18}, Offset: 40, MaxOffset: 100,
	}
	if got := geometry.OffsetForThumb(100); got != 40 {
		t.Fatalf("zero-travel thumb moved offset to %v", got)
	}
}

func TestAIHistoryScrollbarDragsAndUsesKeyboard(t *testing.T) {
	state := aiScrollbarPanel(t)
	for index := 0; index < 40; index++ {
		state.ai.conversations = append(state.ai.conversations, store.Conversation{ID: int64(index + 1), Title: "conversation"})
	}
	state.ai.panel.history = true
	canvas, _ := paintAt(state, panelWide)
	bar := panelHit(t, canvas, hitAIHistoryBar)
	if bar.Role != gfx.RoleSlider || bar.Label != state.messages.AIPanel.HistoryScrollbarLabel || bar.Value != "0%" {
		t.Fatalf("history scrollbar semantics = %+v", bar)
	}
	geometry := state.ai.panel.scrollbar.geometry
	below := geometry.Track.Y + geometry.Track.Height - 1
	if below > geometry.Thumb.Y+geometry.Thumb.Height {
		canvas = aiScrollbarCanvas(state, 0, gfx.ID{})
		geometry = state.ai.panel.scrollbar.geometry
		below = geometry.Track.Y + geometry.Track.Height - 1
		aiScrollbarPress(state, canvas, hitAIHistoryBar, aiScrollbarEvent(state, hitAIHistoryBar, gfx.PointerDown, below, false))
		aiScrollbarPress(state, canvas, hitAIHistoryBar, aiScrollbarEvent(state, hitAIHistoryBar, gfx.PointerUp, below, true))
		if state.ai.panel.historyTop == 0 {
			t.Fatal("a press on the history track did not page the history")
		}
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyHome, Target: hitAIHistoryBar}); !result.Handled || state.ai.panel.historyTop != 0 {
		t.Fatalf("history Home = %+v offset=%v", result, state.ai.panel.historyTop)
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitAIHistoryBar}); !result.Handled || state.ai.panel.historyTop != 24 {
		t.Fatalf("history Down = %+v offset=%v", result, state.ai.panel.historyTop)
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnd, Target: hitAIHistoryBar}); !result.Handled || state.ai.panel.historyTop != state.ai.panel.maxTop {
		t.Fatalf("history End = %+v offset=%v", result, state.ai.panel.historyTop)
	}
}

func TestAIScrollbarThemeKeepsThumbVisible(t *testing.T) {
	state, _ := panelState(t, nil)
	for _, appearance := range []appearance{appearanceDark, appearanceLight} {
		state.setAppearance(appearance)
		theme := state.aiScrollbarTheme()
		// The thumb used to take the hairline border color, which is invisible
		// against the panel; it must differ from it and from the track, and the
		// hover state must be stronger than the resting one.
		if theme.Border == state.pal.line {
			t.Fatalf("%s resting thumb still uses the hairline color", appearance)
		}
		if theme.MutedForeground == theme.Border {
			t.Fatalf("%s hover thumb is not stronger than the resting one", appearance)
		}
		if state.Theme().Border != state.pal.line {
			t.Fatalf("%s scrollbar changed the global border color", appearance)
		}
	}
}

func TestAIMessageScrollbarNeedsOverflow(t *testing.T) {
	state, _ := panelState(t, nil)
	withModel(t, state)
	state.ai.open = true
	state.ai.items = []aiItem{{kind: aiAssistant, text: "short answer"}}
	canvas, _ := paintAt(state, panelWide)
	if _, ok := hitByID(canvas, hitAIMessageBar); ok {
		t.Fatal("a short conversation paints an interactive scrollbar")
	}
}
