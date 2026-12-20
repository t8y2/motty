package workbench

import (
	"time"

	"motty/internal/desktop"
)

const desktopPasteTimeout = 5 * time.Second

// ownsDesktopClipboard uses the same keyboard owner as desktop input, plus
// native window activation: two visible windows must never both share.
func (state *State) ownsDesktopClipboard(view *desktopView) bool {
	if state.windowInactive || !view.clipboard || !state.desktopHoldsTheKeyboard() {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.desk == view
}

// syncDesktopSharing follows which desktop the user works in. Only that one
// offers local copies and takes the remote's. The clipboard channel itself
// stays as the host's sharing switch left it: the remote keeps whatever was
// copied last, on either side, and losing focus must not replace it.
func (state *State) syncDesktopSharing(view *desktopView) {
	active := state.ownsDesktopClipboard(view)
	if view.shareKnown && active == view.shareActive {
		return
	}
	view.shareKnown = true
	view.shareActive = active
	view.sharedGeneration = state.clipboardGeneration.Load()
	state.cancelDesktopPaste(view)
	view.files.pasteAfter = false
	if view.files.busy() {
		// The offer being made is abandoned; make it again on return.
		view.files.sentKey = ""
	}
	view.files.epoch.Add(1)
	view.files.mu.Lock()
	view.files.queued = nil
	view.files.mu.Unlock()
	if active {
		state.clipboardDirty.Store(true)
	} else {
		state.dropPendingRemoteFiles(view)
	}
}

func (state *State) cancelDesktopPaste(view *desktopView) {
	view.files.pasteAfter = false
	if view.pasteStop != nil {
		view.pasteStop()
		view.pasteStop = nil
	}
	view.pasteDeadline = time.Time{}
	view.pasteVersion = 0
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
	if !status.Ready || status.Rejected {
		return
	}
	state.cancelDesktopPaste(view)
	if !status.Pending {
		// Nothing of ours awaits the server: the remote clipboard holds what
		// was offered and accepted, or what the remote copied since.
		view.pasteChord()
		return
	}
	view.pasteVersion = status.Version
	view.pasteGeneration = state.clipboardGeneration.Load()
	view.pasteDeadline = time.Now().Add(desktopPasteTimeout)
	view.pasteStop = state.scheduleWake(desktopPasteTimeout)
	state.finishDesktopPaste(view)
}

func (state *State) finishDesktopPaste(view *desktopView) {
	if view.pasteDeadline.IsZero() {
		return
	}
	if view.files.pasteAfter {
		if !state.ownsDesktopClipboard(view) || view.pasteGeneration != state.clipboardGeneration.Load() || time.Now().After(view.pasteDeadline) {
			view.files.pasteAfter = false
			state.cancelDesktopPaste(view)
		}
		return
	}
	status := view.session.(desktop.ClipboardConfirmer).ClipboardOfferStatus()
	if time.Now().After(view.pasteDeadline) || !status.Ready || status.Rejected {
		// The remote may not hold the offer: the next paste makes it again.
		state.cancelDesktopPaste(view)
		view.sentClip, view.sentImage = "", imageDigest{}
		view.files.sentKey, view.files.offeredKey = "", ""
		return
	}
	// A newer copy on either side, or the user moving away, ends the wait. The
	// remote's own copy is newer than ours, so ours is not offered again.
	if !state.ownsDesktopClipboard(view) || view.pasteGeneration != state.clipboardGeneration.Load() || status.Version != view.pasteVersion {
		state.cancelDesktopPaste(view)
		return
	}
	if status.Accepted {
		state.cancelDesktopPaste(view)
		view.pasteChord()
	}
}
