package workbench

import (
	"math"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

// lightKind is how a status light looks.
type lightKind uint8

const (
	lightIdle  lightKind = iota // a hollow ring: nothing is connected
	lightBusy                   // a halo that breathes: working on it
	lightOn                     // a solid dot: connected
	lightFault                  // a solid dot: failed
	lightWaiting
)

const (
	lightCore        = float32(7)
	lightHalo        = float32(15)
	compactLightHalo = float32(11)
	pulsePeriod      = 1400 * time.Millisecond
	// pulseStep is how often a breathing light is repainted: smooth enough for
	// a slow pulse, a sixth of the frames display cadence would spend.
	pulseStep = 50 * time.Millisecond

	// tabTypingPulseSpan is how long the open tab's light pulses after a
	// keystroke, and tabTypingPulseStep how often the fading halo is repainted.
	// One short decay per key lets continuous typing lay the pulses over each
	// other into a soft shimmer that follows the typing, and lets a pause settle
	// the light back to its steady green.
	tabTypingPulseSpan = 220 * time.Millisecond
	tabTypingPulseStep = 25 * time.Millisecond
	// tabTypingPulsePeak is the halo's greatest opacity: enough to catch the eye
	// beside the tab's title without outshining the dot itself.
	tabTypingPulsePeak = float32(.26)
)

// paintLight draws a status light centered on (x, y). behind is the color the
// light sits on, which an idle ring needs for its empty middle.
func paintLight(canvas *gfx.Canvas, x, y float32, kind lightKind, color, behind gfx.Color) {
	paintLightPulse(canvas, x, y, kind, color, behind, 0, lightHalo)
}

// paintLightPulse is paintLight with the one-shot typing pulse of an open tab's
// light: pulse is its strength, from 1 at the keystroke down to 0, and haloSize
// the diameter of the glow it makes. Only a steady connected light pulses; a
// breathing, waiting, faulted or ended light keeps its own look.
func paintLightPulse(canvas *gfx.Canvas, x, y float32, kind lightKind, color, behind gfx.Color, pulse, haloSize float32) {
	core := gfx.Rect{X: x - lightCore/2, Y: y - lightCore/2, Width: lightCore, Height: lightCore}
	if kind == lightIdle {
		canvas.RoundedBorder(core, lightCore/2, 1.5, color, behind)
		return
	}
	if kind != lightBusy {
		if kind == lightOn && pulse > 0 && haloSize > 0 {
			halo := color
			halo.Alpha *= tabTypingPulsePeak * min(max(pulse, 0), 1)
			canvas.Rounded(gfx.Rect{X: x - haloSize/2, Y: y - haloSize/2, Width: haloSize, Height: haloSize}, haloSize/2, halo)
		}
		canvas.Rounded(core, lightCore/2, color)
		return
	}
	alpha := float32(0.30)
	if !canvas.ReduceMotion() {
		phase := float64(canvas.Now()%pulsePeriod) / float64(pulsePeriod)
		alpha = 0.10 + 0.32*float32(0.5-0.5*math.Cos(2*math.Pi*phase))
		canvas.RequestFrameIn(pulseStep)
	}
	halo := color
	halo.Alpha *= alpha
	canvas.Rounded(gfx.Rect{X: x - lightHalo/2, Y: y - lightHalo/2, Width: lightHalo, Height: lightHalo}, lightHalo/2, halo)
	canvas.Rounded(core, lightCore/2, color)
}

// tabTypingPulse is the strength of a keystroke pulse after elapsed, from 1
// falling to 0 at the end of the span. The quadratic tail gives each key a
// quick warm-up and a soft fade.
func tabTypingPulse(elapsed time.Duration) float32 {
	if elapsed < 0 || elapsed >= tabTypingPulseSpan {
		return 0
	}
	remaining := 1 - float32(elapsed)/float32(tabTypingPulseSpan)
	return remaining * remaining
}

// noteTabTyping starts the open tab light's pulse for a key the user typed and
// reports whether it did, so the caller can ask for the frame that paints it
// even when the shell echoes nothing. Held-key repeats, releases and input the
// assistant sends do not call it.
func (state *State) noteTabTyping(session *Session) bool {
	if session == nil || session.term == nil {
		return false
	}
	session.term.tabTypedAt = state.now()
	session.term.tabTypedSeen = true
	return true
}

// tabTypingLightPulse is the strength of the open tab light's pulse for a
// connected session, asking for the next frame while it fades. Reduced motion
// keeps the light steady.
func (state *State) tabTypingLightPulse(canvas *gfx.Canvas, session *Session) float32 {
	t := session.term
	if t == nil || !t.tabTypedSeen || canvas.ReduceMotion() {
		return 0
	}
	elapsed := state.now() - t.tabTypedAt
	pulse := tabTypingPulse(elapsed)
	if pulse <= 0 {
		return 0
	}
	if remaining := tabTypingPulseSpan - elapsed; remaining < tabTypingPulseStep {
		canvas.RequestFrameIn(remaining)
	} else {
		canvas.RequestFrameIn(tabTypingPulseStep)
	}
	return pulse
}

// sessionLight is the light of a session: what state it is in, and its color.
func (state *State) sessionLight(session *Session) (lightKind, gfx.Color) {
	pal := state.pal
	switch {
	case session.term != nil && session.term.ended:
		return lightIdle, pal.faint
	case session.phase == sshconn.PhaseConnected:
		if session.shellPending() {
			if session.term.shell == nil {
				return lightBusy, pal.warning
			}
			return lightWaiting, pal.warning
		}
		return lightOn, pal.success
	case session.phase == sshconn.PhaseFailed:
		return lightFault, pal.danger
	case session.phase == sshconn.PhaseClosed:
		return lightIdle, pal.faint
	}
	return lightBusy, pal.warning
}

// hostLight is the light of a saved host: that of its session, or an idle ring
// when no connection has been made to it.
func (state *State) hostLight(host Host) (lightKind, gfx.Color) {
	best, bestColor := lightIdle, state.pal.faint
	for session := range state.connectionSessions() {
		if session.HostID != host.ID {
			continue
		}
		kind, color := state.sessionLight(session)
		switch kind {
		case lightOn:
			return kind, color
		case lightBusy:
			best, bestColor = kind, color
		case lightWaiting:
			if best != lightBusy {
				best, bestColor = kind, color
			}
		case lightFault:
			if best == lightIdle {
				best, bestColor = kind, color
			}
		}
	}
	return best, bestColor
}
