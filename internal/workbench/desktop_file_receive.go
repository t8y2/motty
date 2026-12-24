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
	// A copy shortcut can precede the server announcement by a round trip.
	request  desktopClipboardCopy
	deadline time.Time
	// away is set only on a transition from owning the keyboard to leaving
	// the application. A tab change or another window taking over revokes it.
	away        bool
	departure   desktopClipboardCopy
	ignored     uint64
	accepted    desktopClipboardCopy
	downloading bool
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

func (state *State) fileCopyCurrent(view *desktopView, copy desktopClipboardCopy) bool {
	return view.clipboard && !view.ended && !view.readOnly && state.desktopClipboardCopy(view) == copy
}

func (state *State) expectDesktopCopy(view *desktopView) {
	if !state.ownsDesktopClipboard(view) || view.files.remote == nil || state.clipboardFilePromises(view) {
		return
	}
	r := &view.files.receive
	r.request = state.desktopClipboardCopy(view)
	r.deadline = time.Now().Add(desktopPasteTimeout)
}

// Only the first selection after the shortcut may cross a focus change.
// A single selection can span several announcements before its list arrives.
func (r *desktopFileReceive) permits(copy desktopClipboardCopy, focused bool) bool {
	if !r.deadline.IsZero() && copy.first != 0 && copy.first <= r.request.version+1 && r.request.version < copy.version {
		// If the announcement arrived before focus was lost it is already
		// identified. Otherwise bound the wait for the response to the key.
		return copy.sequence == r.request.sequence && copy.generation == r.request.generation &&
			(focused || copy == r.departure || time.Now().Before(r.deadline))
	}
	return focused || copy == r.departure || (copy.first != 0 && copy.first == r.departure.first &&
		copy.sequence == r.departure.sequence && copy.generation == r.departure.generation)
}

func (state *State) syncFileReceiveFocus(view *desktopView, active bool) {
	if view.files.remote == nil || !view.shareKnown || !view.clipboard || view.readOnly || state.clipboardFilePromises(view) {
		return
	}
	r := &view.files.receive
	copy := state.desktopClipboardCopy(view)
	if !active {
		r.away = state.windowInactive && view.shareActive && !view.ended &&
			state.selectedDesktop(view) &&
			copy.sequence != 0 && copy.version != 0 &&
			view.sharedGeneration == copy.generation
		if r.away {
			r.departure = copy
		} else {
			r.revoke()
		}
		return
	}
	// Returning must not legitimize a list announced by a background session.
	if !r.away || !r.permits(copy, false) {
		r.ignored = copy.version
	}
	r.away = false
}

func (r *desktopFileReceive) revoke() {
	r.away = false
	r.deadline = time.Time{}
	r.ignored = r.accepted.version
}

// All windows in a group run on the same event loop. Switching to another
// application leaves no new owner here, switching windows does.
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
				view := other.sessions[i].desk
				if view == nil {
					continue
				}
				if view.files.receive.away {
					view.files.receive.revoke()
					other.dropPendingRemoteFiles(view)
				}
				if view.imageReceive.away {
					view.imageReceive.revoke()
				}
			}
		}
	}
}

func (state *State) fileReceiveTarget(view *desktopView) bool {
	return view.clipboard && !view.ended && !view.readOnly && state.selectedDesktop(view) &&
		(!state.windowInactive || view.files.receive.away)
}

func (state *State) acceptFileList(view *desktopView) bool {
	r := &view.files.receive
	copy := state.desktopClipboardCopy(view)
	if !state.fileReceiveTarget(view) || view.sharedGeneration != copy.generation ||
		(r.ignored != 0 && copy.first != 0 && copy.first <= r.ignored && r.ignored <= copy.version) {
		return false
	}
	if !r.permits(copy, !state.windowInactive) {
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
