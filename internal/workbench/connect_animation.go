package workbench

import (
	"sync/atomic"
	"time"
)

// connectAnimationFrame is how often the connecting card's animation asks the
// window for a repaint of its own.
const connectAnimationFrame = 33 * time.Millisecond

// connectAnimationHeartbeat keeps the one timer the connecting card's
// animation runs between repaints.
//
// The card's phases — the ring around the machine badge, the streak on the
// rail, the working ellipsis — are read off the wall clock, but the repaints
// that move them used to ride on the frame chain alone: every animated paint
// asked for the next frame, and if the runtime lost one of those requests, the
// chain was broken and the card stood still until the pointer moved or the
// connection spoke. A dial that is taking its time produces neither, which is
// how the card could freeze on a platform whose present-paced frame scheduling
// drops such a request.
//
// The heartbeat asks for repaints on a cadence of its own instead: a repaint
// of a working card arms the next beat, and the beat wakes the window the same
// way a connection goroutine does. A silent dial now animates like a busy one,
// and a card that shows nothing working arms nothing, so an idle window still
// costs no timers.
type connectAnimationHeartbeat struct {
	armed atomic.Bool
}

// requestConnectAnimation arms one beat, when none is in flight. It runs on
// the window's paint thread and reads the wake-up there: the beat itself runs
// on its own timer and touches nothing but the flag, so it races with nothing
// that swaps the wake-up after this paint. At most one beat is in flight.
func (state *State) requestConnectAnimation() {
	invalidate := state.options.Invalidate
	if invalidate == nil {
		return
	}
	if !state.connectAnim.armed.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(connectAnimationFrame, func() {
		state.connectAnim.armed.Store(false)
		invalidate()
	})
}
