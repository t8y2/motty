package workbench

import (
	"crypto/sha256"
	"strings"
	"time"

	"motty/internal/desktop"
)

const desktopPasteTimeout = 5 * time.Second

// A VNC copy or the local text already present when sharing is turned on
// must not follow the user to another desktop. Only the event loop touches
// this state. The clipboard watcher just signals a possible change.
type desktopClipboardHold struct {
	digest   [sha256.Size]byte
	sequence uint32
	unread   bool
}

func (state *State) desktopTextHold() *desktopClipboardHold {
	if group := state.options.Group; group != nil {
		return &group.clipboardHold
	}
	return &state.clipboardHold
}

// desktopImageReceive remembers a remote picture copy in flight when the user
// left the application. The server may finish sending a picture it announced
// while the desktop had the keyboard after the window loses focus: copying a
// large screenshot on the server and switching to a local application to paste
// it would otherwise lose the picture. A picture announced while the desktop
// was already unfocused is dropped.
type desktopImageReceive struct {
	away      bool
	departure desktopClipboardCopy
}

func (r *desktopImageReceive) revoke() {
	r.away = false
	r.departure = desktopClipboardCopy{}
}

func clipboardTextDigest(text string) [sha256.Size]byte {
	// A platform can return different line endings from those written.
	return sha256.Sum256([]byte(strings.ReplaceAll(text, "\r\n", "\n")))
}

func (state *State) holdDesktopText(text string, err error) {
	hold := state.desktopTextHold()
	*hold = desktopClipboardHold{unread: err != nil}
	if err == nil && text != "" {
		hold.digest = clipboardTextDigest(text)
		if state.options.ClipboardSequence != nil {
			hold.sequence = state.options.ClipboardSequence()
		}
	}
}

func (state *State) desktopSequenceChanged(hold *desktopClipboardHold) bool {
	if hold.sequence == 0 || state.options.ClipboardSequence == nil {
		return false
	}
	sequence := state.options.ClipboardSequence()
	return sequence != 0 && sequence != hold.sequence
}

// desktopTextForOffer returns the text and whether to skip this offer.
// Explicit paste reads the clipboard directly.
// A delayed watcher callback may describe the copy made with sharing off.
// Only a new system sequence or a change of text releases that copy.
func (state *State) desktopTextForOffer() (text string, held bool) {
	hold := state.desktopTextHold()
	// Sample before reading so a concurrent copy cannot release older text.
	changed := state.desktopSequenceChanged(hold)
	text, err := state.options.ClipboardText()
	if err != nil {
		return "", false
	}
	if *hold == (desktopClipboardHold{}) {
		return text, false
	}
	if hold.unread {
		// Sharing stopped or the clipboard was busy on resume. Use the
		// first successful read as the baseline without sending it.
		state.holdDesktopText(text, nil)
		return "", text != ""
	}
	if text != "" && !changed && hold.digest == clipboardTextDigest(text) {
		return "", true
	}
	*hold = desktopClipboardHold{}
	return text, false
}

// Two visible windows must never both share the clipboard.
func (state *State) desktopHasInput(view *desktopView) bool {
	return !view.readOnly && !state.windowInactive && state.selectedDesktop(view)
}

// selectedDesktop keeps all keyboard ownership checks except window activation.
func (state *State) selectedDesktop(view *desktopView) bool {
	if !state.desktopHoldsTheKeyboard() {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	return ok && session.desk == view
}

func (state *State) ownsDesktopClipboard(view *desktopView) bool {
	return !view.readOnly && view.clipboard && state.desktopHasInput(view)
}

// desktopClipboardWrite records a remote text or picture write that Motty
// performed on the local clipboard for an RDP session. Platforms such as
// Windows deliver WM_CLIPBOARDUPDATE asynchronously, so the notification for
// our own write may arrive during the next remote copy.
type desktopClipboardWrite struct {
	generation uint64 // immediately before writing
	sequence   uint32 // native sequence returned by the write itself
}

func (state *State) writeDesktopClipboardText(text string) (uint32, error) {
	if write := state.options.SetClipboardTextWithSequence; write != nil {
		return write(text)
	}
	return 0, state.options.SetClipboardText(text)
}

func (state *State) writeDesktopClipboardImage(png []byte) (uint32, error) {
	if write := state.options.SetClipboardImageWithSequence; write != nil {
		return write(png)
	}
	return 0, state.options.SetClipboardImage(png)
}

func (state *State) recordDesktopClipboardWrite(view *desktopView, generation uint64, sequence uint32) {
	if !view.isRDP() || !state.ownsDesktopClipboard(view) || sequence == 0 || state.options.ClipboardSequence == nil {
		view.writtenClip = desktopClipboardWrite{}
		return
	}
	view.writtenClip = desktopClipboardWrite{generation: generation, sequence: sequence}
}

// rdpClipboardSequenceChanged reports whether the native clipboard has moved
// away from the last RDP write even before an OS notification arrives.
func (state *State) rdpClipboardSequenceChanged(view *desktopView) bool {
	if view.writtenClip.sequence == 0 || state.options.ClipboardSequence == nil {
		return false
	}
	sequence := state.options.ClipboardSequence()
	return sequence != 0 && sequence != view.writtenClip.sequence
}

// clipboardWriteCurrent reports whether generation is the single delayed
// notification for the verified RDP write Motty just made to this computer's
// clipboard. A missing, zero, or changed native sequence fails closed.
func (state *State) clipboardWriteCurrent(view *desktopView, generation uint64) bool {
	w := view.writtenClip
	if w.sequence == 0 || !view.isRDP() || view.ended || !state.ownsDesktopClipboard(view) ||
		generation != w.generation+1 || state.options.ClipboardSequence == nil {
		return false
	}
	sequence := state.options.ClipboardSequence()
	return sequence != 0 && sequence == w.sequence
}

// A notification may refer to the text we just put on the clipboard.
// A matching protected copy can still accept the next VNC update. A real
// local change, a busy clipboard or another notification takes priority.
func (state *State) canReceiveDesktopText(view *desktopView) bool {
	if !state.ownsDesktopClipboard(view) {
		return false
	}
	generation := state.clipboardGeneration.Load()
	hold := state.desktopTextHold()
	if view.sharedGeneration == generation {
		// On Windows the system can already have a new local copy
		// before the watcher reports it.
		if view.isVNC() && state.desktopSequenceChanged(hold) {
			state.clipboardDirty.Store(true)
			return false
		}
		if view.isRDP() && state.rdpClipboardSequenceChanged(view) {
			state.clipboardDirty.Store(true)
			return false
		}
		return true
	}
	if view.isRDP() {
		return view.writtenClip.generation == view.sharedGeneration && state.clipboardWriteCurrent(view, generation)
	}
	if !view.isVNC() || hold.unread || *hold == (desktopClipboardHold{}) {
		return false
	}
	_, held := state.desktopTextForOffer()
	return held && generation == state.clipboardGeneration.Load()
}

// canReceiveDesktopImage reports whether a remote picture may be put on this
// computer's clipboard. Besides a focused desktop, a picture the server
// announced while the desktop owned the keyboard may finish after the user
// leaves for another application; a picture announced while it was already
// unfocused is dropped.
func (state *State) canReceiveDesktopImage(view *desktopView) bool {
	if state.canReceiveDesktopText(view) {
		return true
	}
	if !view.clipboard || view.readOnly || view.ended || !state.selectedDesktop(view) {
		return false
	}
	receive := &view.imageReceive
	return receive.away && state.desktopClipboardCopy(view) == receive.departure
}

// syncImageReceiveFocus notes the clipboard state when the user leaves the
// application with a remote picture copy in flight. Only a picture the server
// announced while the desktop owned the keyboard may cross the focus change.
func (state *State) syncImageReceiveFocus(view *desktopView, active bool) {
	receive := &view.imageReceive
	if active {
		receive.revoke()
		return
	}
	copy := state.desktopClipboardCopy(view)
	receive.away = state.windowInactive && view.shareActive && !view.ended && !view.readOnly &&
		view.clipboard && state.selectedDesktop(view) && copy.version != 0
	if receive.away {
		receive.departure = copy
		return
	}
	receive.revoke()
}

// RDP keeps its channel and last offer on focus changes. VNC withdraws
// the text an inactive session could still serve to a clipboard request.
func (state *State) syncDesktopSharing(view *desktopView) {
	focused := state.desktopHasInput(view)
	if focused && !view.clipboard && view.isVNC() {
		// A saved host may already have sharing off. Do not read the
		// clipboard here. Protect it when a desktop next shares it.
		*state.desktopTextHold() = desktopClipboardHold{unread: true}
	}
	active := focused && view.clipboard && !view.readOnly
	if view.shareKnown && active == view.shareActive {
		return
	}
	generation := state.clipboardGeneration.Load()
	hold := state.desktopTextHold()
	protected := *hold != (desktopClipboardHold{})
	changed := view.shareKnown && view.sharedGeneration != generation
	if !active && view.shareKnown && view.shareActive && !protected && view.isVNC() {
		view.inactiveClipboard = desktopClipboardHold{}
		view.inactiveClipboardKnown = false
		if state.options.ClipboardSequence != nil {
			view.inactiveClipboard.sequence = state.options.ClipboardSequence()
		}
		if text, err := state.options.ClipboardText(); err == nil {
			view.inactiveClipboard.digest = clipboardTextDigest(text)
			view.inactiveClipboardKnown = true
		}
	}
	state.syncFileReceiveFocus(view, active)
	state.syncImageReceiveFocus(view, active)
	view.writtenClip = desktopClipboardWrite{}
	view.shareKnown = true
	view.shareActive = active
	if !active {
		view.files.revokePaste()
	}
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
	held := false
	localPending := false
	if view.isVNC() {
		view.sentClip = ""
		// When a local copy is protected or has just changed, do not
		// request the server's old clipboard on activation.
		keepLocal := false
		if active {
			var text string
			text, held = state.desktopTextForOffer()
			if view.inactiveClipboardKnown {
				changed = changed || clipboardTextDigest(text) != view.inactiveClipboard.digest ||
					view.inactiveClipboard.sequence != 0 && state.options.ClipboardSequence != nil &&
						state.options.ClipboardSequence() != view.inactiveClipboard.sequence
			}
			localPending = (changed || protected) && text != "" && !held
			keepLocal = localPending || text != "" && held || *hold != (desktopClipboardHold{})
		}
		desktop.SetClipboardSharing(view.session, active, keepLocal)
	}
	if !localPending {
		view.sharedGeneration = generation
	}
	if active {
		view.inactiveClipboard = desktopClipboardHold{}
		view.inactiveClipboardKnown = false
	}
	if !active {
		if !view.files.receive.away {
			state.dropPendingRemoteFiles(view)
		}
	} else if !held || localPending {
		state.clipboardDirty.Store(true)
	}
}

func (state *State) cancelDesktopPaste(view *desktopView) {
	view.files.crossHostPaste = nil
	state.resetDesktopPastePhase(view)
}

// resetDesktopPastePhase moves between source, preparation and acknowledgement
// waits without dropping the cross-host paste's destination version.
func (state *State) resetDesktopPastePhase(view *desktopView) {
	view.files.pasteAfter = false
	view.files.pastePreparing = false
	if view.pasteStop != nil {
		view.pasteStop()
		view.pasteStop = nil
	}
	view.pasteDeadline = time.Time{}
	view.pasteVersion = 0
}

func (view *desktopView) pasteTargetCurrent(status desktop.ClipboardOfferStatus) bool {
	paste := view.files.crossHostPaste
	return paste == nil || paste.targetVersion == status.RemoteVersion
}

func (state *State) queueDesktopPaste(view *desktopView) {
	if !state.ownsDesktopClipboard(view) {
		state.cancelDesktopPaste(view)
		return
	}
	confirmer, ok := view.session.(desktop.ClipboardConfirmer)
	if !ok {
		state.cancelDesktopPaste(view)
		view.pasteChord()
		return
	}
	status := confirmer.ClipboardOfferStatus()
	if !status.Ready || status.Rejected || !view.pasteTargetCurrent(status) {
		state.cancelDesktopPaste(view)
		return
	}
	if !status.Pending {
		// Nothing of ours awaits the server: a normal paste uses the remote
		// clipboard as it is. A cross-host paste has also verified its target.
		state.cancelDesktopPaste(view)
		view.pasteChord()
		return
	}
	state.resetDesktopPastePhase(view)
	view.pasteVersion = status.Version
	view.pasteGeneration = state.clipboardGeneration.Load()
	view.pasteDeadline = time.Now().Add(desktopPasteTimeout)
	view.pasteStop = state.scheduleWake(desktopPasteTimeout)
	state.finishDesktopPaste(view)
}

// The pasteboard can change before its notification, and a notification
// after Paste can describe the very copy being pasted. Check the native
// sequence at the point of use, falling back to notifications without one.
func (state *State) pasteClipboardCurrent(view *desktopView) bool {
	if view.pasteSequence != 0 {
		return state.options.ClipboardSequence() == view.pasteSequence
	}
	return view.pasteGeneration == state.clipboardGeneration.Load()
}

func (state *State) finishDesktopPaste(view *desktopView) {
	if paste := view.files.crossHostPaste; paste != nil && (paste.source != nil || view.files.pasteAfter) {
		status := view.session.(desktop.ClipboardConfirmer).ClipboardOfferStatus()
		if !state.ownsDesktopClipboard(view) || !view.pasteTargetCurrent(status) {
			state.cancelDesktopPaste(view)
			return
		}
		if paste.source != nil {
			if !paste.source.receive.away || time.Now().After(view.pasteDeadline) {
				state.cancelDesktopPaste(view)
			} else if !state.pasteClipboardCurrent(view) {
				// The native clipboard can change before the watcher wakes us.
				state.clipboardDirty.Store(true)
			}
			return
		}
	}
	if view.files.pasteAfter {
		drop := !state.ownsDesktopClipboard(view)
		if !drop && view.files.pastePreparing {
			// Files copied in another remote desktop may take as long as the
			// transfer needs; only the clipboard changing or leaving ends it.
			if _, seq, ok := state.livePromisedFiles(); !ok || promiseFilesKey(seq) != view.files.sentKey {
				drop = true
			}
		} else if !drop && (time.Now().After(view.pasteDeadline) ||
			view.pasteSequence == 0 && !state.pasteClipboardCurrent(view)) {
			drop = true
		}
		if drop {
			state.cancelDesktopPaste(view)
		}
		return
	}
	if view.pasteDeadline.IsZero() {
		return
	}
	status := view.session.(desktop.ClipboardConfirmer).ClipboardOfferStatus()
	if !view.pasteTargetCurrent(status) {
		state.cancelDesktopPaste(view)
		return
	}
	if time.Now().After(view.pasteDeadline) || !status.Ready || status.Rejected {
		// The remote may not hold the offer: the next paste makes it again.
		state.cancelDesktopPaste(view)
		view.sentClip, view.sentImage = "", imageDigest{}
		view.files.sentKey, view.files.offeredKey = "", ""
		return
	}
	// A newer copy on either side, or the user moving away, ends the wait. The
	// remote's own copy is newer than ours, so ours is not offered again.
	if !state.ownsDesktopClipboard(view) || status.Version != view.pasteVersion ||
		(status.Accepted || view.pasteSequence == 0) && !state.pasteClipboardCurrent(view) {
		state.cancelDesktopPaste(view)
		return
	}
	if status.Accepted {
		state.cancelDesktopPaste(view)
		view.pasteChord()
	}
}
