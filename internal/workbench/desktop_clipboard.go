package workbench

import (
	"crypto/sha256"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/desktop"
)

// File preparation has its own progress indicator. This deadline starts when
// the current offer is queued for confirmation, even during the handshake.
const desktopPasteTimeout = 2 * time.Second

type desktopClipboard struct {
	remote         bool
	remoteVersion  uint64
	echoGeneration uint64 // only the first notification of our own clipboard write
	echoText       [sha256.Size]byte
	failure        string
}

func (state *State) clipboardTarget(view *desktopView) bool {
	if state.windowInactive || view.ended || view.picking || state.appAccessBlocked() || !state.desktopHoldsTheKeyboard() {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.desk == view
}

func (state *State) ownsDesktopClipboard(view *desktopView) bool {
	return view.clipboard && state.clipboardTarget(view)
}

func (state *State) syncDesktopSharing(view *desktopView) {
	active := state.ownsDesktopClipboard(view)
	if view.shareKnown && active == view.shareActive {
		return
	}
	view.shareKnown = true
	view.shareActive = active
	view.cancelClipboardPaste()
	view.resetFileOffers()
	view.clip.failure = ""
	if !view.serverOwnsClipboard() {
		view.sentClip, view.sentImage = "", imageDigest{}
	}
	// Explorer takes focus before it opens a promised file. Only an explicit
	// switch-off should revoke that list while a paste is still possible.
	if pauser, ok := view.session.(desktop.ClipboardPauser); ok && !active && view.clipboard && view.files.promised {
		pauser.PauseClipboardSharing(view.files.promiseVersion)
	} else if sharer, ok := view.session.(desktop.ClipboardSharer); ok {
		sharer.SetClipboardSharing(active)
	}
	if active {
		state.clipboardDirty.Store(true)
	} else {
		state.dropPendingRemoteFiles(view)
	}
}

func (view *desktopView) cancelClipboardPaste() {
	view.files.pasteAfter = false
	if view.pasteStop != nil {
		view.pasteStop()
		view.pasteStop = nil
	}
	view.pasteDeadline = time.Time{}
	view.pasteVersion = 0
}

func (view *desktopView) invalidateClipboardOffer() {
	view.cancelClipboardPaste()
	view.clip = desktopClipboard{}
	if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok {
		confirmer.InvalidateClipboardReads()
	}
}

func (view *desktopView) remoteClipboardChanged() {
	view.cancelClipboardPaste()
	view.resetFileOffers()
	view.sentClip, view.sentImage = "", imageDigest{}
	view.clip.failure = ""
	view.clip.remote = true
}

// Keep the fingerprint separate from sentClip. A newer remote format can
// take ownership before the OS notifies us about the preceding write.
func (state *State) expectClipboardEcho(view *desktopView, text string) {
	view.clip.echoGeneration = state.clipboardGeneration.Load() + 1
	view.clip.echoText = sha256.Sum256([]byte(text))
	view.files.echoKey = ""
}

// A screenshot or a private format can change ownership without delivering
// any text. Never use the stale text in a native paste event as a new copy.
func (view *desktopView) observeRemoteCopy() {
	if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok {
		status := confirmer.ClipboardOfferStatus()
		if status.Remote && (!view.clip.remote || view.clip.remoteVersion != status.RemoteVersion) {
			view.remoteClipboardChanged()
			view.clip.remoteVersion = status.RemoteVersion
		}
	}
}

func (view *desktopView) serverOwnsClipboard() bool {
	if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok {
		return confirmer.ClipboardOfferStatus().Remote
	}
	return view.clip.remote
}

func (state *State) useRemoteClipboard(view *desktopView) bool {
	if !view.clipboard {
		return true
	}
	if !view.serverOwnsClipboard() {
		return false
	}
	// A paste can precede the wake for a clipboard notification. Check for
	// our own write before interpreting that notification as a local copy.
	generation := state.clipboardGeneration.Load()
	if generation != view.sharedGeneration && generation == view.clip.echoGeneration {
		state.syncClipboard(view)
	}
	return view.sharedGeneration == state.clipboardGeneration.Load() && view.serverOwnsClipboard()
}

func (state *State) acceptRemoteClipboard(view *desktopView) bool {
	if !state.ownsDesktopClipboard(view) || state.clipboardDirty.Load() || view.sharedGeneration != state.clipboardGeneration.Load() {
		return false
	}
	confirmer, ok := view.session.(desktop.ClipboardConfirmer)
	return !ok || confirmer.ClipboardOfferStatus().Remote
}

func (view *desktopView) currentClipboardOffer() bool {
	confirmer, ok := view.session.(desktop.ClipboardConfirmer)
	if !ok {
		return true
	}
	status := confirmer.ClipboardOfferStatus()
	return !status.Remote && status.Version != 0 && !status.Rejected
}

func (state *State) offerClipboardText(view *desktopView, text string) bool {
	if !state.ownsDesktopClipboard(view) {
		return false
	}
	if text == view.sentClip && view.files.drop == nil && view.currentClipboardOffer() {
		return true
	}
	view.invalidateClipboardOffer()
	state.dropPendingRemoteFiles(view)
	if err := view.session.SetClipboard(text); err != nil {
		state.clipboardPasteFailed(view)
		return false
	}
	view.sentClip, view.sentImage = text, imageDigest{}
	return true
}

func (state *State) clipboardPasteFailed(view *desktopView) {
	state.failClipboardOffer(view, state.messages.Desktop.StripClipboardFailed)
}

func (state *State) failClipboardOffer(view *desktopView, message string) {
	view.cancelClipboardPaste()
	view.failFileOffer()
	view.sentClip, view.sentImage = "", imageDigest{}
	view.clip.failure = message
	state.status = message
}

func (state *State) queueDesktopPaste(view *desktopView) {
	if !state.ownsDesktopClipboard(view) {
		return
	}
	confirmer, ok := view.session.(desktop.ClipboardConfirmer)
	if !ok {
		view.pasteChord()
		return
	}
	status := confirmer.ClipboardOfferStatus()
	if status.Rejected || status.Version == 0 {
		state.failClipboardOffer(view, state.messages.Desktop.StripClipboardRejected)
		return
	}
	if view.pasteVersion != status.Version {
		view.cancelClipboardPaste()
		view.pasteVersion = status.Version
		view.pasteGeneration = state.clipboardGeneration.Load()
		view.pasteDeadline = time.Now().Add(desktopPasteTimeout)
		view.pasteStop = state.scheduleWake(desktopPasteTimeout)
	}
	state.finishDesktopPaste(view)
}

func (state *State) finishDesktopPaste(view *desktopView) {
	confirmer, ok := view.session.(desktop.ClipboardConfirmer)
	if !ok || !view.clipboard {
		return
	}
	status := confirmer.ClipboardOfferStatus()
	if status.Rejected && view.clip.failure == "" {
		state.failClipboardOffer(view, state.messages.Desktop.StripClipboardRejected)
		return
	}
	if view.pasteDeadline.IsZero() {
		return
	}
	switch {
	case !state.ownsDesktopClipboard(view), view.pasteGeneration != state.clipboardGeneration.Load(), status.Version != view.pasteVersion, status.Remote:
		view.cancelClipboardPaste()
	case !time.Now().Before(view.pasteDeadline):
		state.failClipboardOffer(view, state.messages.Desktop.StripClipboardTimeout)
	case status.Ready && status.Accepted && !status.Rejected:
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
	case !state.ownsDesktopClipboard(view):
		return m.StripClipboardPaused
	case view.clip.failure != "":
		return view.clip.failure
	case view.files.busy():
		return m.StripClipboardPreparing
	}
	if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok {
		status := confirmer.ClipboardOfferStatus()
		switch {
		case !status.Ready:
			return m.StripClipboardConnecting
		case status.Rejected:
			return m.StripClipboardRejected
		case status.Pending && !status.Accepted:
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
			state.pasteDesktopFromClipboard(view)
		} else {
			view.cancelClipboardPaste()
			view.copyChord()
		}
	}
	return true
}
