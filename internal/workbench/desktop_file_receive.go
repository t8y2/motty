package workbench

import (
	"fmt"
	"time"

	"motty/internal/desktop"
)

// The server announces a copy before it answers the list request. On a
// clipboard without file promises the user may have switched to the file
// manager by the time the list, or the last byte, arrives. Keep authority
// for that copy only. Never give a background desktop general clipboard access.
// Pictures use the same snapshot of the announcement and local clipboard.
type desktopClipboardCopy struct {
	first      uint64 // first format announcement in this selection
	version    uint64 // announcement version, not the file list's read handle
	generation uint64 // local clipboard notifications
	sequence   uint32 // native changes, including while notifications are suspended
}

type desktopFileReceive struct {
	// A notification for files we put on the clipboard may arrive during
	// the next copy. Only this desktop can recognize its own write.
	written desktopFileWrite
	// A copy shortcut can precede the server announcement by a round trip.
	request  desktopClipboardCopy
	deadline time.Time
	// away is set when leaving the foreground with a copy in flight; that copy
	// may finish until a local copy, releasing the keyboard or disabling
	// sharing revokes it.
	away        bool
	departure   desktopClipboardCopy
	departed    time.Time
	ignored     uint64
	accepted    desktopClipboardCopy
	downloading bool
}

type desktopFileWrite struct {
	generation uint64 // immediately before writing
	sequence   uint32 // native sequence immediately after writing
	promise    uint64 // zero for downloaded paths
}

// A cross-host paste keeps the destination's remote clipboard version until
// the paste is sent. The source is kept only until its write is verified.
type desktopFilePaste struct {
	source        *desktopFiles
	copy          desktopClipboardCopy
	targetVersion uint64
}

func (state *State) waitForDesktopFileCopy(view *desktopView) bool {
	target, ok := view.session.(desktop.ClipboardConfirmer)
	if !ok || view.pasteSequence == 0 || view.files.remote == nil {
		return false
	}
	windows := []*State{state}
	if group := state.options.Group; group != nil {
		windows = group.windows()
	}
	var latest *desktopFilePaste
	for _, window := range windows {
		for i := range window.sessions {
			source := window.sessions[i].desk
			if source == nil || source == view || !source.files.receive.away || !source.isRDP() {
				continue
			}
			r := &source.files.receive
			if r.departure.sequence != view.pasteSequence || !window.fileReceiveTarget(source) {
				continue
			}
			confirmer, ok := source.session.(desktop.ClipboardConfirmer)
			if !ok {
				continue
			}
			status := confirmer.ClipboardOfferStatus()
			// A repeated announcement can arrive between two status calls.
			// Read the formats and their versions from the same snapshot.
			copy := desktopClipboardCopy{
				first: status.FileOfferStart, version: status.Version,
				generation: window.clipboardGeneration.Load(), sequence: view.pasteSequence,
			}
			if !window.permitsFileCopy(source, copy, false) {
				continue
			}
			// The wire request ends before descriptor decoding and the next
			// Wake. Follow the announcement until we actually take the list.
			awaitingList := status.HasFiles && copy.version != r.accepted.version && !r.ignores(copy)
			// A local copy can supersede an accepted list before focus leaves
			// the source, even when the watcher has not reported it yet.
			receiving := copy == r.accepted && (r.downloading || source.files.hasPending)
			if !awaitingList && !receiving {
				continue
			}
			// Several windows can have unfinished copies of the same native
			// sequence. Prefer the one the user most recently left.
			if latest == nil || r.departed.After(latest.source.receive.departed) {
				latest = &desktopFilePaste{source: &source.files, copy: copy}
			}
		}
	}
	if latest == nil {
		return false
	}
	latest.targetVersion = target.ClipboardOfferStatus().RemoteVersion
	view.files.crossHostPaste = latest
	view.pasteDeadline = time.Now().Add(desktopPasteTimeout)
	view.pasteStop = state.scheduleWake(desktopPasteTimeout)
	return true
}

// Resume only after offerClipboard has invalidated old reads and started the
// new offer. Starting it earlier can invalidate that very offer on RDP.
func (state *State) finishDesktopFileCopyPaste(view *desktopView, wait *desktopFilePaste) {
	sequence := state.options.ClipboardSequence()
	if sequence == view.pasteSequence {
		return
	}
	status := view.session.(desktop.ClipboardConfirmer).ClipboardOfferStatus()
	r := &wait.source.receive
	// Windows may repeat the format list before answering the request.
	if !state.ownsDesktopClipboard(view) || !r.away || time.Now().After(view.pasteDeadline) || !view.pasteTargetCurrent(status) ||
		sequence == 0 || sequence != r.written.sequence || r.accepted.first != wait.copy.first ||
		r.accepted.sequence != wait.copy.sequence || r.accepted.generation != wait.copy.generation ||
		view.files.sentKey == "" || view.files.sentKey != wait.source.sentKey {
		state.cancelDesktopPaste(view)
		return
	}
	wait.source = nil
	view.pasteSequence = sequence
	state.pressPasteWhenOffered(view, r.written.promise != 0)
}

func (state *State) desktopClipboardCopy(view *desktopView) desktopClipboardCopy {
	copy := desktopClipboardCopy{generation: state.clipboardGeneration.Load()}
	if source, ok := view.session.(desktop.FileAnnouncements); ok {
		copy.first, copy.version = source.ClipboardFileVersions()
	} else if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok {
		copy.version = confirmer.ClipboardOfferStatus().Version
		copy.first = copy.version
	}
	if sequence := state.options.ClipboardSequence; sequence != nil {
		copy.sequence = sequence()
	}
	return copy
}

// Allow just the first notification of a verified file write while its
// originating desktop still owns the clipboard. Even copying the same files
// again locally changes the native sequence.
func (state *State) fileGenerationCurrent(view *desktopView, copy desktopClipboardCopy, generation uint64) bool {
	if copy.generation == generation {
		return true
	}
	w := view.files.receive.written
	if generation != w.generation || copy.generation != generation+1 || w.sequence == 0 ||
		copy.sequence != w.sequence || !view.isRDP() || view.ended || !state.ownsDesktopClipboard(view) {
		return false
	}
	if w.promise != 0 {
		seq, _, live := state.promisedFileClipboard().live()
		return live && seq == w.promise
	}
	return true
}

// A delayed notification may arrive while the server is still answering
// the next file list request. Preserve only that request.
func (state *State) keepPendingFileList(view *desktopView, confirmer desktop.ClipboardConfirmer) bool {
	if view.files.receive.written.sequence == 0 {
		return false
	}
	status := confirmer.ClipboardOfferStatus()
	if !status.FileListPending {
		return false
	}
	copy := state.desktopClipboardCopy(view)
	return copy.version == status.Version && state.fileGenerationCurrent(view, copy, view.sharedGeneration)
}

func (state *State) fileCopyCurrent(view *desktopView, copy desktopClipboardCopy) bool {
	if !view.clipboard || view.ended || view.readOnly {
		return false
	}
	current := state.desktopClipboardCopy(view)
	return current.version == copy.version && current.first == copy.first && current.sequence == copy.sequence &&
		state.fileGenerationCurrent(view, current, copy.generation)
}

func (state *State) expectDesktopCopy(view *desktopView) {
	if !state.ownsDesktopClipboard(view) || view.files.remote == nil {
		return
	}
	r := &view.files.receive
	r.request = state.desktopClipboardCopy(view)
	r.deadline = time.Now().Add(desktopPasteTimeout)
}

// Only the first selection after the shortcut may cross a focus change.
// A single selection can span several announcements before its list arrives.
func (state *State) permitsFileCopy(view *desktopView, copy desktopClipboardCopy, focused bool) bool {
	r := &view.files.receive
	if !r.deadline.IsZero() && copy.first != 0 && copy.first <= r.request.version+1 && r.request.version < copy.version {
		// If the announcement arrived before focus was lost it is already
		// identified. Otherwise bound the wait for the response to the key.
		return copy.sequence == r.request.sequence && state.fileGenerationCurrent(view, copy, r.request.generation) &&
			(focused || copy == r.departure || time.Now().Before(r.deadline))
	}
	return focused || copy == r.departure || (copy.first != 0 && copy.first == r.departure.first &&
		copy.sequence == r.departure.sequence && copy.generation == r.departure.generation)
}

func (state *State) syncFileReceiveFocus(view *desktopView, active bool) {
	if view.files.remote == nil || !view.shareKnown || !view.clipboard || view.readOnly {
		return
	}
	r := &view.files.receive
	r.written = desktopFileWrite{}
	copy := state.desktopClipboardCopy(view)
	if !active {
		// Losing the foreground — another application, another tab or another
		// window — leaves only the copy that was already the user's to finish.
		// A released keyboard or a changed local clipboard still revokes it.
		r.away = view.shareActive && !view.ended && !view.released &&
			(copy.version != 0 || !r.deadline.IsZero()) &&
			copy.sequence != 0 && view.sharedGeneration == copy.generation
		if r.away {
			r.departure = copy
			r.departed = time.Now()
		} else {
			r.revoke()
		}
		return
	}
	// Returning must not legitimize a list announced by a background session.
	if !r.away || !state.permitsFileCopy(view, copy, false) {
		r.ignored = copy.version
	}
	r.away = false
}

func (r *desktopFileReceive) revoke() {
	r.away = false
	r.deadline = time.Time{}
	r.ignored = r.accepted.version
}

// All windows in a group run on the same event loop. An authorized file copy
// in one window finishes after another window takes the foreground, like one
// that continues after switching to another application; a local copy made in
// that window changes the clipboard and revokes it. Pictures keep their own
// foreground rule.
func (state *State) activateFileClipboard() {
	// Observe the version at activation, before input can start a new copy.
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.desk != nil && session.desk.files.remote != nil {
		state.syncDesktopSharing(session.desk)
	}
	if group := state.options.Group; group != nil {
		for _, other := range group.windows() {
			if other == state {
				continue
			}
			for i := range other.sessions {
				if view := other.sessions[i].desk; view != nil && view.imageReceive.away {
					view.imageReceive.revoke()
				}
			}
		}
	}
}

func (state *State) fileReceiveTarget(view *desktopView) bool {
	if !view.clipboard || view.ended || view.readOnly {
		return false
	}
	return (state.selectedDesktop(view) && !state.windowInactive) || view.files.receive.away
}

func (r *desktopFileReceive) ignores(copy desktopClipboardCopy) bool {
	return r.ignored != 0 && copy.first != 0 && copy.first <= r.ignored && r.ignored <= copy.version
}

func (state *State) acceptFileList(view *desktopView) bool {
	r := &view.files.receive
	copy := state.desktopClipboardCopy(view)
	if !state.fileReceiveTarget(view) || !state.fileGenerationCurrent(view, copy, view.sharedGeneration) || r.ignores(copy) {
		return false
	}
	focused := state.selectedDesktop(view) && !state.windowInactive
	if !state.permitsFileCopy(view, copy, focused) {
		return false
	}
	if r.away {
		// A shortcut sent just before leaving now has an actual announcement.
		// Keep that version if the user returns while its bytes are in flight.
		r.departure = copy
	}
	r.deadline = time.Time{}
	r.accepted = copy
	r.downloading = false
	return true
}

func (state *State) downloadDesktopFiles(view *desktopView, lister desktop.FileLister, version uint64) {
	if err := lister.DownloadRemoteFileList(version); err != nil {
		state.status = fmt.Sprintf(state.messages.Tools.DesktopFilesReceiveFailedFmt, err)
		return
	}
	view.files.receive.downloading = true
}

func (state *State) finishFileReceive(view *desktopView) bool {
	r := &view.files.receive
	if !r.downloading {
		// Backends without deferred lists can only deliver in the foreground.
		_, deferred := view.session.(desktop.FileLister)
		return !deferred && state.ownsDesktopClipboard(view)
	}
	r.downloading = false
	return state.fileReceiveTarget(view) && (r.accepted.version == 0 || r.accepted.version != r.ignored) &&
		state.fileCopyCurrent(view, r.accepted)
}
