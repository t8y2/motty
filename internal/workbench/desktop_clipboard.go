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
	view.files.epoch.Add(1)
	view.files.mu.Lock()
	view.files.queued = nil
	view.files.mu.Unlock()
	view.sentClip, view.sentImage = "", imageDigest{}
	view.files.sentKey, view.files.offeredKey, view.files.dropped = "", "", false
	if sharer, ok := view.session.(desktop.ClipboardSharer); ok {
		sharer.SetClipboardSharing(active)
	}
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
	if !status.Ready || status.Rejected || status.Version == 0 {
		return
	}
	state.cancelDesktopPaste(view)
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
	if !state.ownsDesktopClipboard(view) || view.pasteGeneration != state.clipboardGeneration.Load() ||
		time.Now().After(view.pasteDeadline) || status.Version != view.pasteVersion || !status.Ready || status.Rejected {
		state.cancelDesktopPaste(view)
		view.sentClip, view.sentImage = "", imageDigest{}
		view.files.sentKey, view.files.offeredKey = "", ""
		return
	}
	if status.Accepted {
		state.cancelDesktopPaste(view)
		view.pasteChord()
	}
}
