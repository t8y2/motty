package workbench

import (
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// A clipboard offer is a list of formats. RDP fetches the bytes on demand,
// so the point at which it is safe to press Ctrl+V is the server's acceptance
// of the list for this particular copy.
const clipboardPasteTimeout = 2 * time.Second

type desktopClipboard struct {
	suspended bool
	remote    bool // the current content came from this session
	pending   uint64
	deadline  time.Duration
	stopWake  func()
	failure   string
}

func (state *State) clipboardTarget(view *desktopView) bool {
	if view.ended || state.activeSection != sectionTerminal || state.winChrome.minimized || !state.WindowVisible() {
		return false
	}
	if view.isRDP() && (state.windowInactive || view.released || view.picking || state.modal != modalNone || state.appAccessBlocked()) {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.desk == view && (!view.isRDP() || state.desktopVisible(session))
}

func (state *State) acceptRemoteClipboard(view *desktopView) bool {
	if !view.isRDP() {
		return view.clipboard
	}
	if !view.clipboard || !state.clipboardTarget(view) || state.clipboardDirty.Load() {
		return false
	}
	// A remote file list or download may have finished after a newer local
	// copy was offered. Its wake need not coincide with the dirty bit.
	reporter, ok := view.session.(desktop.ClipboardReporter)
	return !ok || reporter.ClipboardStatus().Remote
}

// The inactive window may still receive clipboard notifications. Keep the
// dirty bit until focus returns, but never carry a keystroke across a switch.
func (state *State) updateClipboardFocus(view *desktopView) {
	if !view.clipboard || !view.isRDP() {
		return
	}
	suspended := !state.clipboardTarget(view)
	if suspended == view.clip.suspended {
		return
	}
	// Focus changes alone must not overwrite a remote screenshot or private
	// format with the last local text. Only a real local copy supersedes it.
	remote := view.clip.remote || (suspended && view.serverOwnsClipboard())
	view.clip.suspended = suspended
	view.invalidateClipboardOffer()
	view.clip.remote = remote
	view.resetFileOffers()
	if !remote {
		view.sentClip, view.sentImage = "", imageDigest{}
	}
	state.dropPendingRemoteFiles(view)
	if !suspended && !remote {
		state.ClipboardChanged()
	}
}

func (view *desktopView) cancelClipboardPaste() {
	if view.clip.stopWake != nil {
		view.clip.stopWake()
		view.clip.stopWake = nil
	}
	view.clip.pending = 0
	if request := view.files.current; request != nil {
		request.paste = false
	}
}

func (view *desktopView) invalidateClipboardOffer() {
	view.cancelClipboardPaste()
	view.clip.remote = false
	view.clip.failure = ""
	if session, ok := view.session.(desktop.ClipboardInvalidator); ok {
		session.InvalidateClipboard()
	}
}

func (view *desktopView) remoteClipboardChanged() {
	view.cancelClipboardPaste()
	view.resetFileOffers()
	view.sentClip, view.sentImage = "", imageDigest{}
	view.clip.failure = ""
	view.clip.remote = true
}

func (view *desktopView) currentClipboardOffer() bool {
	reporter, ok := view.session.(desktop.ClipboardReporter)
	if !ok || view.clip.remote {
		return true
	}
	status := reporter.ClipboardStatus()
	return status.Offered != 0 && status.Offered != status.Rejected
}

// An incoming format list is authoritative even before its text arrives.
// Screenshots and private formats may never appear on the local clipboard.
func (view *desktopView) serverOwnsClipboard() bool {
	if view.clip.remote {
		return true
	}
	reporter, ok := view.session.(desktop.ClipboardReporter)
	if !ok {
		return false
	}
	status := reporter.ClipboardStatus()
	return status.Remote && status.Offered == 0
}

func (state *State) useRemoteClipboard(view *desktopView) bool {
	return !view.clipboard || (!state.clipboardDirty.Load() && view.serverOwnsClipboard())
}

func (state *State) offerClipboardText(view *desktopView, text string) bool {
	if !view.clipboard || !state.clipboardTarget(view) {
		return false
	}
	if text == view.sentClip && !view.files.dropped && view.currentClipboardOffer() {
		return true
	}
	view.invalidateClipboardOffer()
	state.dropPendingRemoteFiles(view)
	if err := view.session.SetClipboard(text); err != nil {
		state.clipboardPasteFailed(view)
		return false
	}
	view.sentClip, view.sentImage = text, imageDigest{}
	view.files.dropped = false
	return true
}

func (state *State) clipboardPasteFailed(view *desktopView) {
	state.failClipboardOffer(view, state.messages.Desktop.StripClipboardFailed)
}

func (state *State) failClipboardOffer(view *desktopView, message string) {
	view.cancelClipboardPaste()
	view.resetFileOffers()
	view.sentClip, view.sentImage = "", imageDigest{}
	view.clip.remote = false
	view.clip.failure = message
	state.status = message
}

func (state *State) pasteOfferedClipboard(view *desktopView) {
	if !view.clipboard || !state.clipboardTarget(view) {
		return
	}
	reporter, ok := view.session.(desktop.ClipboardReporter)
	if !ok || view.clip.remote {
		view.pasteChord()
		return
	}
	status := reporter.ClipboardStatus()
	if status.Offered == 0 {
		state.clipboardPasteFailed(view)
		return
	}
	if view.clip.pending != status.Offered {
		view.cancelClipboardPaste()
		view.clip.pending = status.Offered
		view.clip.deadline = state.now() + clipboardPasteTimeout
		view.clip.stopWake = state.scheduleWake(clipboardPasteTimeout)
	}
	state.advanceClipboardPaste(view)
}

func (state *State) advanceClipboardPaste(view *desktopView) {
	reporter, ok := view.session.(desktop.ClipboardReporter)
	if !ok || !view.clipboard {
		return
	}
	status := reporter.ClipboardStatus()
	if status.Offered != 0 && status.Rejected == status.Offered {
		if view.clip.failure == "" {
			state.failClipboardOffer(view, state.messages.Desktop.StripClipboardRejected)
		}
		return
	}
	pending := view.clip.pending
	if pending == 0 {
		return
	}
	switch {
	case pending != status.Offered || !state.clipboardTarget(view):
		view.cancelClipboardPaste()
	case state.now() >= view.clip.deadline:
		state.failClipboardOffer(view, state.messages.Desktop.StripClipboardTimeout)
	case status.Ready && status.Accepted == pending && !state.clipboardDirty.Load():
		view.cancelClipboardPaste()
		view.pasteChord()
	}
}

func (state *State) clipboardLabel(view *desktopView) string {
	m := state.messages.Desktop
	switch {
	case !view.isRDP():
		return m.StripClipboard
	case !view.clipboard:
		return m.StripClipboardOff
	case view.clip.failure != "":
		return view.clip.failure
	case view.preparingFiles():
		return m.StripClipboardPreparing
	}
	if reporter, ok := view.session.(desktop.ClipboardReporter); ok {
		status := reporter.ClipboardStatus()
		switch {
		case !status.Ready:
			return m.StripClipboardConnecting
		case status.Offered != 0 && status.Rejected == status.Offered:
			return m.StripClipboardRejected
		case status.Offered != status.Accepted:
			return m.StripClipboardWaiting
		}
	}
	return m.StripClipboardReady
}

// The modifier may have gone down while another window had focus. Use a
// complete chord when necessary and suppress repeats of a consumed press.
func (state *State) desktopClipboardChord(view *desktopView, event gfx.KeyEvent) bool {
	if event.Release || !view.isRDP() {
		return false
	}
	insert := event.Modifiers == gfx.ModifierShift && event.Key == gfx.KeyInsert && view.clipboard
	if !insert && event.Modifiers != gfx.ModifierControl && !(event.Modifiers == gfx.ModifierMeta && state.desktopCommandAsCtrl(view)) {
		return false
	}
	paste := insert || strings.EqualFold(event.Text, "v")
	if !paste && !strings.EqualFold(event.Text, "c") {
		return false
	}
	if !event.Repeat && state.clipboardTarget(view) {
		view.desktopUserInput()
		if paste {
			if insert {
				// The local Shift+Insert paste alias must not turn into Ctrl+Shift+V.
				view.releaseRemoteModifier(desktop.KeyShift)
			}
			state.pasteDesktopFromClipboard(view)
		} else {
			view.cancelClipboardPaste()
			view.copyChord()
		}
	}
	return true
}
