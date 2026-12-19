package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestTabTypingPulseFadesOutWithinItsSpan(t *testing.T) {
	if pulse := tabTypingPulse(-time.Millisecond); pulse != 0 {
		t.Fatalf("pulse before the keystroke = %v, want 0", pulse)
	}
	if pulse := tabTypingPulse(0); pulse != 1 {
		t.Fatalf("pulse at the keystroke = %v, want 1", pulse)
	}
	if pulse := tabTypingPulse(tabTypingPulseSpan); pulse != 0 {
		t.Fatalf("pulse after the span = %v, want 0", pulse)
	}
	if pulse := tabTypingPulse(tabTypingPulseSpan + time.Millisecond); pulse != 0 {
		t.Fatalf("pulse long after the span = %v, want 0", pulse)
	}
	previous := tabTypingPulse(0)
	for elapsed := tabTypingPulseStep; elapsed < tabTypingPulseSpan; elapsed += tabTypingPulseStep {
		pulse := tabTypingPulse(elapsed)
		if pulse <= 0 || pulse >= previous {
			t.Fatalf("pulse at %v = %v, want positive and below %v", elapsed, pulse, previous)
		}
		previous = pulse
	}
}

func TestTypingPulsesTheOpenTabLightAndThenSettles(t *testing.T) {
	state, _, _, _ := liveSession(t)
	now := time.Duration(0)
	state.options.Now = func() time.Duration { return now }

	if canvas, _ := paintedTexts(state); func() bool { _, ok := canvas.NextFrame(); return ok }() {
		t.Fatal("an idle connected terminal asks for animation frames")
	}

	key(state, 0, gfx.KeyEvent{Text: "l"})
	session := &state.sessions[0]
	if !session.term.tabTypedSeen || session.term.tabTypedAt != now {
		t.Fatalf("typing was not recorded: seen=%v at=%v", session.term.tabTypedSeen, session.term.tabTypedAt)
	}
	now += 40 * time.Millisecond
	canvas, _ := paintedTexts(state)
	delay, ok := canvas.NextFrame()
	if !ok {
		t.Fatal("typing did not request the next pulse frame")
	}
	if delay <= 0 || delay > tabTypingPulseStep {
		t.Fatalf("pulse next frame in %v, want within %v", delay, tabTypingPulseStep)
	}

	now = tabTypingPulseSpan
	if canvas, _ := paintedTexts(state); func() bool { _, ok := canvas.NextFrame(); return ok }() {
		t.Fatal("the settled light keeps asking for frames")
	}

	// A held key repeats, which sends its bytes but does not restart the pulse.
	now = 2 * tabTypingPulseSpan
	before := session.term.tabTypedAt
	key(state, 0, gfx.KeyEvent{Text: "l", Repeat: true})
	if session.term.tabTypedAt != before {
		t.Fatal("a held-key repeat restarted the light pulse")
	}

	// Reduced motion keeps the light steady and asks for no frames.
	var calm gfx.Canvas
	calm.SetReduceMotion(true)
	state.noteTabTyping(session)
	if pulse := state.tabTypingLightPulse(&calm, session); pulse != 0 {
		t.Fatalf("reduced motion pulse = %v, want 0", pulse)
	}
	if _, ok := calm.NextFrame(); ok {
		t.Fatal("reduced motion asks for pulse frames")
	}
}

func TestTypingPulseRequestsItsOwnRepaint(t *testing.T) {
	state, _, _, _ := liveSession(t)
	now := time.Duration(0)
	state.options.Now = func() time.Duration { return now }

	if result := key(state, 0, gfx.KeyEvent{Text: "l"}); !result.Handled || !result.Repaint {
		t.Fatalf("typed key result = %+v, want handled repaint for the pulse", result)
	}
	if result := key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter}); !result.Handled || !result.Repaint {
		t.Fatalf("enter result = %+v, want handled repaint for the pulse", result)
	}
	session := &state.sessions[0]
	if redraw := state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"}); !redraw.Redraw {
		t.Fatal("committed text did not ask for the pulse frame")
	}
}
