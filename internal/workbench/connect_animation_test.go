package workbench

import (
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
)

// paintedConnectingCard paints the window the way a frame clock does: the
// canvas reads the world's clock, so an animation's phase is where the wall
// clock says it should be at that moment.
func paintedConnectingCard(state *State, now *time.Duration) *gfx.Canvas {
	canvas := &gfx.Canvas{}
	canvas.SetClock(func() time.Duration { return *now })
	state.Paint(canvas, gfx.Size{Width: 1400, Height: 900})
	return canvas
}

// workingDotRects collects the rounded squares the working ellipsis paints:
// three dots one bouncingDotSize on a side, lifted by the animation.
func workingDotRects(canvas *gfx.Canvas) []gfx.Rectangle {
	var dots []gfx.Rectangle
	for _, rect := range canvas.Rectangles() {
		if rect.Radius == bouncingDotSize/2 && rect.Bounds.Width == bouncingDotSize && rect.Bounds.Height == bouncingDotSize {
			dots = append(dots, rect)
		}
	}
	return dots
}

// workingDotsMoved reports whether the ellipsis's dots stand somewhere else or
// shine differently, which is what one step of the animation does to them.
func workingDotsMoved(before, after []gfx.Rectangle) bool {
	if len(before) != len(after) {
		return true
	}
	for index, rect := range before {
		other := after[index]
		if rect.Bounds.Y != other.Bounds.Y || rect.Color.Alpha != other.Color.Alpha {
			return true
		}
	}
	return false
}

// waitForConnectBeat waits for the connecting card's animation to ask the
// window for the repaint numbered want.
func waitForConnectBeat(t *testing.T, beats *atomic.Int64, want int64) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if beats.Load() >= want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the connecting card asked for %d repaints, want %d by now", beats.Load(), want)
}

// connectCardWorld dials one host with a clock the test moves and an
// Invalidate the test counts: the wake-ups the connecting card asks for by
// itself, without a connection goroutine or a pointer move behind them.
func connectCardWorld(t testing.TB) (*State, *fakeConn, *atomic.Int64, *time.Duration) {
	known, options := newWorld(t)
	var now time.Duration
	options.Now = func() time.Duration { return now }
	var beats atomic.Int64
	options.Invalidate = func() { beats.Add(1) }
	state := newTestState(t, options)
	return state, connect(t, state, known), &beats, &now
}

// A connecting card that produces no traffic — a dial that is taking its time —
// still has to animate. Nothing the connection does repaints the window while
// it waits for the server, so the card's animation has to ask for the repaints
// itself, one beat at a time, for as long as it shows a working stage.
func TestTheConnectingCardAsksForItsOwnRepaints(t *testing.T) {
	state, _, beats, _ := connectCardWorld(t)

	canvas := paintedConnectingCard(state, new(time.Duration))
	if dots := workingDotRects(canvas); len(dots) != 3 {
		t.Fatalf("the connecting card paints %d working dots, want 3", len(dots))
	}

	// Each repaint arms the next beat, the way a window that paints on the
	// wake does. No traffic, no pointer, no status change: the beats are the
	// card's alone.
	for want := int64(1); want <= 3; want++ {
		waitForConnectBeat(t, beats, want)
		canvas = paintedConnectingCard(state, new(time.Duration))
		if _, ok := hitByID(canvas, hitConnClose); !ok {
			t.Fatal("the connecting card is not up any more")
		}
	}
}

// The dots the card paints stand where the wall clock says, not where the
// repaint count says: two paints half an animation period apart show the
// ellipsis at two different phases even though nothing else moved.
func TestTheConnectingCardPhaseFollowsTheWallClock(t *testing.T) {
	state, _, _, now := connectCardWorld(t)

	*now = connectionDotsPeriod / 4
	before := workingDotRects(paintedConnectingCard(state, now))
	if len(before) != 3 {
		t.Fatalf("the connecting card paints %d working dots, want 3", len(before))
	}
	*now += connectionDotsPeriod / 2
	after := workingDotRects(paintedConnectingCard(state, now))
	if !workingDotsMoved(before, after) {
		t.Fatal("the working dots stand still between two paints half a period apart")
	}
}

// Once the connection is over the card shows what became of it, and its
// animation is done: no more beats are asked for.
func TestTheConnectingCardStopsBeatingWhenItEnds(t *testing.T) {
	state, fake, beats, _ := connectCardWorld(t)

	paintedConnectingCard(state, new(time.Duration))
	waitForConnectBeat(t, beats, 1)

	fake.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseFailed; s.Err = sshconn.ErrAuthFailed })
	state.Wake()
	canvas := paintedConnectingCard(state, new(time.Duration))
	if dots := workingDotRects(canvas); len(dots) != 0 {
		t.Fatalf("a failed connection still paints %d working dots", len(dots))
	}
	paintedConnectingCard(state, new(time.Duration)) // the repaint the last working paint asked for
	// The card that no longer works does not ask again: after the repaints
	// above settled, the window is quiet until something real happens.
	time.Sleep(100 * time.Millisecond)
	quiet := beats.Load()
	time.Sleep(100 * time.Millisecond)
	if got := beats.Load(); got != quiet {
		t.Fatalf("a failed connection kept asking for repaints: %d more after %d", got-quiet, quiet)
	}
}
