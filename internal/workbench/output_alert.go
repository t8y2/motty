package workbench

import (
	"math"
	"time"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

var hitSettingsOutputAlerts = tree.ID(settingsHits, "background-output-alerts")

type outputAlertKind uint8

const (
	outputAlertNone outputAlertKind = iota
	outputAlertQuiet
	outputAlertRunning
	outputAlertError
)

const outputQuietDelay = 2 * time.Second

// sweepBands is how many colors the running sweep uses across the title. Each
// color is one cached text layer, so the number is a cost, not a look: more
// bands only make the gradient smoother at the price of rasterizing more lines.
const sweepBands = 6

type terminalOutputAlert struct {
	kind            outputAlertKind
	lastOutput      time.Duration
	commandRunning  bool
	completionKnown bool
	// promptSeen says the shell has already shown a prompt in this session. The
	// integration reports a command start while it installs itself, before that
	// first prompt; counting it would turn the first prompt's status line into a
	// completion and paint green on a session that ran nothing.
	promptSeen bool
}

// terminalOnScreen reports whether the terminal pane is painted this frame:
// all panes of the active workspace count, including unfocused ones, while
// connection pages, fullscreen desktops and the settings page cover the rest.
func (state *State) terminalOnScreen(session *Session) bool {
	return state.desktopVisible(session) && session.term != nil &&
		!session.restored && !state.showsProgress(session) && session.desk == nil
}

// All panes of the active workspace count as viewed, including unfocused ones.
// Connection pages and fullscreen desktops do not expose the terminal underneath.
func (state *State) outputTerminalVisible(session *Session) bool {
	return state.terminalOnScreen(session) && session.term.live
}

// notificationTerminalVisible reports whether the user can see the terminal a
// notification came from: on screen, and not a pane that a maximized
// neighbour or another pane tab of a tabbed workspace hides. OSC 99 calls the
// rest "not visible to the user".
func (state *State) notificationTerminalVisible(session *Session) bool {
	if !state.outputTerminalVisible(session) {
		return false
	}
	workspace, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	return ok && state.paneVisible(workspace, pane)
}

func (state *State) clearOutputAlerts() {
	for i := range state.sessions {
		state.sessions[i].outputAlert.kind = outputAlertNone
	}
}

func (state *State) receiveBackgroundOutput(session *Session) {
	alert := &session.outputAlert
	if !state.backgroundOutputAlerts || state.outputTerminalVisible(session) {
		alert.kind = outputAlertNone
		return
	}
	alert.lastOutput = state.now()
	if alert.kind != outputAlertError {
		alert.kind = outputAlertRunning
	}
}

func (state *State) finishBackgroundCommand(session *Session, code int) {
	alert := &session.outputAlert
	running := alert.commandRunning
	alert.commandRunning, alert.completionKnown = false, true
	// The initial prompt also reports a status; it is not a completed command.
	if !running || !state.backgroundOutputAlerts || state.outputTerminalVisible(session) {
		return
	}
	if code != 0 {
		alert.kind = outputAlertError
	} else if alert.kind != outputAlertError && alert.kind != outputAlertNone {
		alert.kind = outputAlertQuiet
	}
}

// Only the silence deadline needs a wake when a title is not being painted.
// Animated frames are requested by visible titles alone.
func (state *State) refreshOutputAlerts(canvas *gfx.Canvas) {
	now := state.now()
	for i := range state.sessions {
		session := &state.sessions[i]
		alert := &session.outputAlert
		if !state.backgroundOutputAlerts || state.outputTerminalVisible(session) {
			alert.kind = outputAlertNone
		}
		if session.term != nil && session.term.ended {
			alert.commandRunning = false
		}
		if alert.kind != outputAlertRunning || alert.completionKnown && alert.commandRunning {
			continue
		}
		wait := outputQuietDelay - (now - alert.lastOutput)
		if wait <= 0 {
			alert.kind = outputAlertQuiet
		} else if canvas != nil {
			canvas.RequestFrameIn(wait)
		}
	}
}

func (state *State) workspaceOutputAlert(id layoutcore.WorkspaceID) outputAlertKind {
	if !state.backgroundOutputAlerts {
		return outputAlertNone
	}
	kind := outputAlertNone
	for i := range state.sessions {
		session := &state.sessions[i]
		owner, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
		if ok && owner == id && !state.outputTerminalVisible(session) {
			kind = max(kind, session.outputAlert.kind)
		}
	}
	return kind
}

// paintTabAlertTitle draws a tab's label over the declared title when its
// session has an OSC 7501 program status or an unseen background output alert.
// Working sweeps blue, done settles green, blocked pulses warning and error
// pulses danger; a background command's quiet and failed outputs keep their
// green and warning pulse.
func (state *State) paintTabAlertTitle(canvas *gfx.Canvas, tab *barTab, strip gfx.Rect) {
	bounds := tab.title.Rect()
	if bounds.Width <= 0 || bounds.Height <= 0 || bounds.X >= strip.X+strip.Width || bounds.X+bounds.Width <= strip.X || bounds.Y >= strip.Y+strip.Height || bounds.Y+bounds.Height <= strip.Y {
		return
	}
	// The alert inks were chosen against the tab's own fill. A coloured tab
	// therefore backs the title with the fill it would have without the tint, so
	// an unseen-output, running or failed command stays as readable as it is on
	// an uncoloured tab.
	if tabColored(tab.tint) {
		backing := tab.base
		if backing.Alpha == 0 {
			backing = state.pal.tab
		}
		canvas.Rounded(bounds, cornerPx(4), backing)
	}
	style := gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: state.pal.success}
	label := canvas.FitLine(tab.label, style.Size, style.Weight, bounds.Width)
	if tab.keepLabelEnd {
		label = elideTabLabel(tab.label, func(value string) bool {
			return canvas.TextWidthWeight(value, style.Size, style.Weight) <= bounds.Width
		})
	}
	blue, highlight := gfx.RGB24(0x75b8ff), gfx.RGB24(0xedfaff)
	if !state.pal.dark {
		blue, highlight = gfx.RGB24(0x2465a8), gfx.RGB24(0x659bd4)
	}
	pulse, sweep := false, false
	switch {
	case tab.program == programAlertBlocked:
		style.Color, pulse = state.pal.warning, true
	case tab.program == programAlertError:
		style.Color, pulse = state.pal.danger, true
	case tab.program == programAlertWorking:
		style.Color, sweep = blue, true
	case tab.program == programAlertDone:
		style.Color = state.pal.success
	case tab.program == programAlertUnread:
		// A missed notification waits for the user; it does not pulse, which
		// would repaint the window until the user came back.
		style.Color = state.pal.warning
	case tab.output == outputAlertRunning:
		style.Color, sweep = blue, true
	case tab.output == outputAlertError:
		style.Color, pulse = state.pal.warning, true
	}
	if canvas.ReduceMotion() || !pulse && !sweep {
		canvas.Label(label, bounds, style)
		return
	}
	canvas.RequestFrameIn(pulseStep)
	if pulse {
		phase := float64(canvas.Now()%(2400*time.Millisecond)) / float64(2400*time.Millisecond)
		style.Color.Alpha = .55 + .45*float32(.5-.5*math.Cos(2*math.Pi*phase))
		canvas.Label(label, bounds, style)
		return
	}
	// Clip repeated copies of the same shaped line: only the ink changes color,
	// never its position or glyph spacing. Narrow bands approximate a smooth gradient.
	width := min(bounds.Width, canvas.TextWidthWeight(label, style.Size, style.Weight))
	if width <= 0 {
		return
	}
	phase := float32(canvas.Now()%(1800*time.Millisecond)) / float32(1800*time.Millisecond)
	center, band := (phase*1.6-.3)*width, max(width*.24, 12)
	origin := canvas.LabelOrigin(label, bounds, style, gfx.AlignStart)
	// The sweep is drawn as flat runs of a fixed palette rather than one band per
	// three pixels: a text layer is cached by its color, so a distinct color per
	// band would rebuild the whole line's texture on every frame of the 1.8s
	// animation, for as long as a background command keeps running.
	level := func(x float32) int {
		distance := float32(math.Abs(float64((x + 1.5 - center) / band)))
		amount := max(1-distance, 0)
		amount = amount * amount * (3 - 2*amount)
		return int(math.Round(float64(amount) * sweepBands))
	}
	for x := float32(0); x < width; {
		step := level(x)
		end := x + 3
		for end < width && level(end) == step {
			end += 3
		}
		end = min(end, width)
		style.Color = blue.Mix(highlight, float32(step)/sweepBands)
		canvas.Clip(gfx.Rect{X: origin + x, Y: bounds.Y, Width: end - x, Height: bounds.Height})
		canvas.Label(label, bounds, style)
		canvas.Unclip()
		x = end
	}
}
