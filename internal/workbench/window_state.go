package workbench

import (
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// The window as the desktop sees it: where it is, and whether the window manager
// maximized or minimized it. Each window keeps its own place in its own record, so two
// windows of one process remember two places and a torn-off tab does not
// overwrite the window it came from.

const (
	// windowFrameSaveDelay is how long a window drag waits for more movement
	// before the frame is written. A drag reports every intermediate position.
	windowFrameSaveDelay = 400 * time.Millisecond
)

type windowChrome struct {
	remember          bool
	frame             gfx.Rect
	hasFrame          bool
	maximized         bool
	minimized         bool
	saveTimer         *time.Timer
	fullscreen        bool
	fullscreenSession uint32
	setFullscreen     func(bool) error
	minimize          func() error
	// monitors lists this computer's displays and setFullscreenAll makes the
	// window cover all of them, nil where the window cannot. spanMonitors are
	// the displays the fullscreen window was asked to cover, empty when it
	// covers one.
	monitors               func() ([]app.Monitor, error)
	setFullscreenAll       func(bool) error
	setFullscreenOnMonitor func(string) error
	spanMonitors           []app.Monitor
}

// WindowVisible reports whether the desktop shows this window. A window that
// never told its state about a desktop (a test, or before it opened) counts as
// visible, which is enough for choosing where a question is shown.
func (state *State) WindowVisible() bool {
	return state.windowVisible == nil || state.windowVisible()
}

// RestoredWindowFrame is where the last first window was, if a previous run
// saved it. The window opens there and at that size.
func (state *State) RestoredWindowFrame() (gfx.Rect, bool) {
	return state.winChrome.frame, state.winChrome.hasFrame
}

// RestoredWindowMaximized reports whether the last run left this window
// maximized. When true, the window opens maximized while keeping its restored
// frame as the bounds to return to on unmaximize.
func (state *State) RestoredWindowMaximized() bool {
	return state.winChrome.maximized
}

// restoreWindowFrame takes the frame a saved state carries. It is this window's
// own, read from the record it saved, so it is kept here and not shared. A
// frame too small to be a real workbench window is ignored: an older build
// could save the small off-screen rectangle Windows reports while a window is
// minimized, and restoring it would put the next window in a corner at a size
// the user never chose.
func (state *State) restoreWindowFrame(frame gfx.Rect) {
	if !usableWindowFrame(frame) {
		return
	}
	state.winChrome.frame, state.winChrome.hasFrame = frame, true
}

// usableWindowFrame reports whether a frame can be a window the user chose.
// The minimum is the window's own, so anything smaller is a transient
// rectangle from the window manager rather than a frame worth remembering.
func usableWindowFrame(frame gfx.Rect) bool {
	return frame.Width >= MinimumWindowWidth && frame.Height >= MinimumWindowHeight
}

func (state *State) restoreWindowMaximized(maximized bool) {
	state.winChrome.maximized = maximized
}

// NoteWindowFrame records where the window is, as Viva reports every move and
// size change, and saves it once the drag settles. Windows that do not remember
// their frame ignore it. A frame below the window's minimum is ignored too: the
// window manager reports the small iconic rectangle while a window is
// minimized, and some platforms send its move before the minimize callback, so
// it must not replace the last usable frame.
func (state *State) NoteWindowFrame(frame gfx.Rect) {
	if !state.winChrome.remember || state.closed || state.winChrome.fullscreen || state.winChrome.fullscreenSession != 0 {
		return
	}
	if !usableWindowFrame(frame) {
		return
	}
	if state.winChrome.hasFrame && state.winChrome.frame == frame {
		return
	}
	state.winChrome.frame, state.winChrome.hasFrame = frame, true
	state.scheduleWindowFrameSave()
}

// SetWindowMaximized records whether the window manager has the window
// maximized and saves it once the change settles. Windows that do not remember
// their frame ignore it.
func (state *State) SetWindowMaximized(maximized bool) {
	if !state.winChrome.remember || state.closed || state.winChrome.fullscreen || state.winChrome.fullscreenSession != 0 {
		return
	}
	if state.winChrome.maximized == maximized {
		return
	}
	state.winChrome.maximized = maximized
	state.scheduleWindowFrameSave()
}

// scheduleWindowFrameSave writes the frame after the window stops moving. The
// timer is the only one a still window does not hold.
func (state *State) scheduleWindowFrameSave() {
	if state.winChrome.saveTimer != nil {
		state.winChrome.saveTimer.Stop()
	}
	state.winChrome.saveTimer = time.AfterFunc(windowFrameSaveDelay, func() {
		state.aiPost(func(*State) {
			state.winChrome.saveTimer = nil
			if !state.closed {
				state.save()
			}
		})
	})
}

// closeWindowChrome stops the pending save and writes it now, so a quit in the
// middle of the delay keeps the place the window was.
func (state *State) closeWindowChrome() {
	if state.winChrome.saveTimer == nil {
		return
	}
	state.winChrome.saveTimer.Stop()
	state.winChrome.saveTimer = nil
	state.save()
}

// savedWindowFrame is the frame to write: this window's own, which is what its
// record holds. Two windows of one process save two places.
func (state *State) savedWindowFrame() (gfx.Rect, bool) {
	return state.winChrome.frame, state.winChrome.hasFrame
}

func (state *State) savedWindowMaximized() bool {
	return state.winChrome.maximized
}

// SetWindowMinimized records what the window manager did, and wakes the window
// so remote desktops stop asking for pictures nobody can see.
func (state *State) SetWindowMinimized(minimized bool) {
	if state.winChrome.minimized == minimized {
		return
	}
	state.winChrome.minimized = minimized
	if minimized {
		state.desktopBar.over = false
		state.desktopBar.drag = desktopBarDrag{}
		if session, ok := state.sessionByIDPointer(state.winChrome.fullscreenSession); ok && session.desk != nil {
			session.desk.dockMenu = false
		}
	} else {
		state.keepKeyboardOnDesktop()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// WindowMinimized reports whether the window manager has the window minimized.
func (state *State) WindowMinimized() bool {
	return state.winChrome.minimized
}
