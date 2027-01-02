package workbench

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

// hitToolbarLatency is the dockable latency readout. It is a terminal toolbar
// entry so its position and order travel with the other tools; the value it
// shows still comes from the connection, not from the layout.
var latencyHits = tree.Feature("latency")
var hitToolbarLatency = tree.ID(latencyHits, "toolbar-latency")

const latencyProbeInterval = 3 * time.Second

// latencyProbeTimeout is how long one probe waits. The request queues behind
// the data a transfer already has in flight, so it needs more than the default
// two seconds to get a reading while an upload fills the link.
const latencyProbeTimeout = 3500 * time.Millisecond

// latencyStaleAfter is how long the last reading stays on screen without a new
// one. Probes that time out give no sample; showing the last number forever
// would claim a round trip the connection no longer has.
const latencyStaleAfter = 4 * latencyProbeInterval

// A Session moves when the window grows or compacts its slice of tabs. A ping
// must publish to the same connection even if another tab now occupies its slot.
type sessionLatency struct {
	rttMs        int64
	rttSampledAt int64 // Unix nanoseconds of the last successful sample
	rttAvailable int32
	rttMeasuring int32
	rttBroken    int32
	retired      atomic.Bool
	cancelPing   context.CancelFunc // owned by the window thread
}

// wantLatencyProbe records a session Paint saw that may need a sample and
// keeps the refresh frame coming; the request itself is sent from Wake.
func (state *State) wantLatencyProbe(session *Session, canvas *gfx.Canvas) {
	if !state.latencyWanted(session) || session == nil || session.isLocal() || session.phase != sshconn.PhaseConnected {
		return
	}
	if _, ok := session.conn.(pinger); !ok {
		return
	}
	// The in-flight probe owns the next wake. Once its interval has elapsed,
	// requesting an immediate frame here would spin until the reply or timeout.
	// Broken connections stay idle until reconnect resets their probe state.
	if latency := session.sessionLatency; latency != nil &&
		(atomic.LoadInt32(&latency.rttMeasuring) != 0 || atomic.LoadInt32(&latency.rttBroken) == 1) {
		return
	}
	state.latencyProbe = append(state.latencyProbe, session.ID)
	if canvas == nil {
		return
	}
	// Probe on the next frame when there is no sample yet, otherwise when the
	// current one is old enough to refresh.
	delay := latencyProbeInterval - time.Since(session.rttLastPing)
	if delay < 0 || session.rttLastPing.IsZero() {
		delay = 0
	}
	canvas.RequestFrameIn(delay)
}

// probeLatency starts the requests Paint asked for. Wake runs on the window
// thread before a repaint, so the network call is not made from Paint.
func (state *State) probeLatency() {
	for _, id := range state.latencyProbe {
		if session, ok := state.sessionByIDPointer(id); ok {
			state.maybeProbeLatency(session)
		}
	}
	state.latencyProbe = state.latencyProbe[:0]
}

// maybeProbeLatency starts one asynchronous ping when the latency display is
// enabled and the previous sample is old enough. The ping runs on its own
// goroutine and publishes through the session's atomics.
func (state *State) maybeProbeLatency(session *Session) {
	if !state.latencyWanted(session) || session == nil || session.isLocal() || session.phase != sshconn.PhaseConnected {
		return
	}
	pinger, ok := session.conn.(pinger)
	if !ok {
		return
	}
	if session.sessionLatency == nil {
		session.sessionLatency = &sessionLatency{}
	}
	latency := session.sessionLatency
	if atomic.LoadInt32(&latency.rttBroken) == 1 {
		return
	}
	now := time.Now()
	if now.Sub(session.rttLastPing) < latencyProbeInterval {
		return
	}
	if !atomic.CompareAndSwapInt32(&latency.rttMeasuring, 0, 1) {
		return
	}
	session.rttLastPing = now
	ctx, cancel := context.WithTimeout(context.Background(), latencyProbeTimeout)
	latency.cancelPing = cancel
	notify := state.notifyFor(session)
	go func() {
		defer cancel()
		defer func() {
			atomic.StoreInt32(&latency.rttMeasuring, 0)
			if !latency.retired.Load() {
				// Wake after releasing the probe slot on every outcome, including
				// a timeout with no sample. Paint can then schedule the next probe.
				notify()
			}
		}()
		rtt, err := pinger.Ping(ctx)
		if latency.retired.Load() {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, sshconn.ErrPingPending) {
			// No sample this round. The request cannot be canceled and Ping
			// sends no second one until it is answered, so the next interval
			// probes again without piling anything up. Drop a reading that has
			// gone stale rather than keep showing it.
			if atomic.LoadInt32(&latency.rttAvailable) == 1 &&
				time.Since(time.Unix(0, atomic.LoadInt64(&latency.rttSampledAt))) > latencyStaleAfter {
				atomic.StoreInt32(&latency.rttAvailable, 0)
			}
			return
		}
		if err != nil {
			atomic.StoreInt32(&latency.rttBroken, 1)
			atomic.StoreInt32(&latency.rttAvailable, 0)
			return
		}
		ms := rtt.Milliseconds()
		if ms < 1 && rtt > 0 {
			ms = 1
		}
		atomic.StoreInt64(&latency.rttMs, ms)
		atomic.StoreInt64(&latency.rttSampledAt, time.Now().UnixNano())
		atomic.StoreInt32(&latency.rttAvailable, 1)
	}()
}

// stopLatency releases this tab's wait. The SSH client still owns any global
// request on the wire until its reply arrives or the transport closes.
func (session *Session) stopLatency() {
	if session.sessionLatency != nil && session.cancelPing != nil {
		session.retired.Store(true)
		session.cancelPing()
	}
}

// resetLatency leaves any late reply with the previous connection's state.
func (session *Session) resetLatency() {
	session.stopLatency()
	if session.sessionLatency != nil {
		session.sessionLatency = &sessionLatency{}
	}
	session.rttLastPing = time.Time{}
}

// latencyWanted reports whether RTT is sampled: the latency readout's own
// switch or the single-terminal PING metric.
func (state *State) latencyWanted(session *Session) bool {
	return state.terminalShowLatency || state.connectionStatsBarShown(session)
}

// latencyInfo returns the latency text and status color (<100ms green, <200ms yellow, >=200ms red).
func (state *State) latencyInfo(session *Session) (text string, color gfx.Color, ok bool) {
	if !state.terminalShowLatency {
		return "", gfx.Color{}, false
	}
	ms, ok := state.latencySampleAvailable(session)
	if !ok {
		return "", gfx.Color{}, false
	}
	text = fmt.Sprintf("RTT %dms", ms)
	return text, state.latencyColor(ms), true
}

// latencySampleAvailable reports a fresh reading without tying it to the
// latency badge's preference. The connection bar uses it for its PING figure
// when only resource metrics are enabled.
func (state *State) latencySampleAvailable(session *Session) (int64, bool) {
	if session == nil || session.isLocal() || session.phase != sshconn.PhaseConnected || session.sessionLatency == nil {
		return 0, false
	}
	ms := atomic.LoadInt64(&session.sessionLatency.rttMs)
	return ms, atomic.LoadInt32(&session.sessionLatency.rttAvailable) == 1 && ms >= 0
}

// latencyAvailable is the allocation-free presence check used while deciding
// whether the shared side rail needs to reserve space.
func (state *State) latencyAvailable(session *Session) bool {
	_, ok := state.latencySampleAvailable(session)
	return state.terminalShowLatency && ok
}

func (state *State) latencyColor(ms int64) gfx.Color {
	switch {
	case ms < 100:
		return state.pal.success
	case ms < 200:
		return state.pal.warning
	default:
		return state.pal.danger
	}
}

// declareLatencyTag renders the latency badge in the bar.
func (state *State) declareLatencyTag(session *Session) {
	latencyText, latencyColor, ok := state.latencyInfo(session)
	if !ok {
		return
	}
	canvas := ui.Canvas()
	textWidth := canvas.TextWidthWeight(latencyText, metrics.FontSizeS, gfx.WeightMedium) + 2
	ui.Row().PadSides(2, 6, 2, 6).MarginSides(0, 8, 0, 0).Items(ui.Center).
		Background(withAlpha(latencyColor, 0.14)).Radius(cornerPx(4)).Children(func() {
		ui.Text(latencyText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).
			Color(latencyColor).LineHeight(16).Width(textWidth)
	})
}
