package workbench

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"

	"motty/internal/desktop"
)

var hitSettingsRDPConfirmFiles = tree.ID(settingsHits, "rdp-confirm-files")

// Files go from this computer to a remote desktop through the remote clipboard:
// the user copies files here (or drops them on the picture) and pastes them in
// the remote system, which then reads them from this computer (RDP's clipboard
// file transfer). The list is made off the goroutine that paints, because it
// walks folders, and what happened is shown when the result is picked up.

// desktopFiles is a desktop session's side of that transfer.
type desktopFiles struct {
	receive        desktopFileReceive
	crossHostPaste *desktopFilePaste
	upload         *guestUpload
	paste          *guestPaste
	// remote is the session when its protocol can take files, nil for one that
	// cannot (VNC).
	remote desktop.FileClipboard
	epoch  atomic.Uint64
	// sentKey says what was last offered or refused, so the same copied files
	// are not offered again by every click; it is empty while the clipboard holds
	// no files, so copying them again offers them again.
	sentKey string
	// offeredKey names the last successful offer. A remembered refusal must
	// never authorize a paste of what the remote clipboard held before it.
	offeredKey string
	// dropped says the remote clipboard holds files the user dropped on the
	// picture, which the local clipboard has not been changed since: a paste
	// shortcut pastes those. pasteAfter says a paste was asked for while the files
	// were still being offered, and goes to the remote once they are.
	// pastePreparing marks a paste waiting for an offer of files promised by
	// another remote desktop, which the target may not have taken yet.
	dropped, pasteAfter, pastePreparing bool

	// The progress card covers both incoming copies and outgoing drops.
	progress     desktop.FileProgress
	transferring bool
	progressText transferText

	// promised says the remote clipboard's files are on this computer's
	// clipboard as promises, promiseVersion names the remote list they read,
	// and promiseSeq names the promise last made. promiseReleased is the
	// platform's release callback, which may run on any goroutine: it holds the
	// seq of the promise the clipboard no longer has.
	promised        bool
	promiseVersion  uint64
	promiseSeq      uint64
	promiseReleased atomic.Uint64

	// pending is the remote clipboard's file list that is too large to be saved
	// without asking, while hasPending: the server keeps its data until the user
	// receives the files or leaves them.
	pending    pendingRemoteFiles
	hasPending bool

	mu      sync.Mutex
	running bool
	queued  *fileOfferRequest // the latest request made while another was running
	results []fileOfferResult // finished, not yet shown
}

// fileOfferRequest is files to offer: the copied files the clipboard sync found
// (key is their filesKey), or files the user dropped on the picture (no key), whose
// outcome is told with a notice.
type fileOfferRequest struct {
	epoch       uint64
	paths       []string
	image       []byte
	imageDigest imageDigest
	key         string
	explicit    bool
	dropped     bool
	// promise names files copied by another remote desktop that the local
	// clipboard holds as promises; they are offered by their Open, which reads
	// the source only when the target pastes them.
	promise *promisedFileRequest
}

type promisedFileRequest struct {
	holder *desktopPromisedClipboard
	seq    uint64
}

type fileOfferResult struct {
	request        fileOfferRequest
	offer          desktop.FileOffer
	err            error
	fallbackImage  bool
	fallbackFailed bool
}

// desktopClipboardImageCache keeps the decoded PNG and digest read alongside
// copied files for the current clipboard revision so repeated syncs (such as
// pointer-down clicks) do not re-encode CF_DIB to PNG on the window thread.
// Touched only on the event-loop goroutine.
type desktopClipboardImageCache struct {
	valid      bool
	generation uint64
	sequence   uint32
	png        []byte
	digest     imageDigest
	hasImage   bool
}

func retryableFileOfferError(err error) bool {
	return errors.Is(err, desktop.ErrClipboardNotReady) || errors.Is(err, desktop.ErrClipboardOff)
}

// busy reports whether an offer is being made or its outcome is waiting to be shown.
func (files *desktopFiles) busy() bool {
	files.mu.Lock()
	defer files.mu.Unlock()
	return files.running || len(files.results) > 0
}

// filesKey identifies a list of copied files by their paths and what the top
// level of it was last changed at, so that a file edited since it was offered
// is offered again: its old list would be refused when the remote pastes it.
func filesKey(paths []string) string {
	var key strings.Builder
	for _, path := range paths {
		key.WriteString(path)
		if info, err := os.Stat(path); err == nil {
			key.WriteByte('\x00')
			key.WriteString(strconv.FormatInt(info.Size(), 10))
			key.WriteByte('\x00')
			key.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 10))
		}
		key.WriteByte('\n')
	}
	return key.String()
}

func clipboardFilesKey(paths []string, digest imageDigest, hasImage bool) string {
	key := filesKey(paths)
	if !hasImage {
		return key
	}
	return fmt.Sprintf("%s\x00img:%x", key, digest)
}

func (state *State) cachedClipboardImage() (png []byte, digest imageDigest, hasImage bool) {
	gen := state.clipboardGeneration.Load()
	var seq uint32
	if state.options.ClipboardSequence != nil {
		seq = state.options.ClipboardSequence()
	}
	cache := &state.clipboardImageCache
	if gen == 0 && seq == 0 {
		// Without a clipboard watcher event or OS sequence number, we cannot
		// tell whether the clipboard changed since the last read.
		*cache = desktopClipboardImageCache{}
		return state.clipboardImage()
	}
	if cache.valid && cache.generation == gen && cache.sequence == seq {
		return cache.png, cache.digest, cache.hasImage
	}
	var err error
	png, digest, hasImage, err = state.readClipboardImage()
	if err != nil && !errors.Is(err, app.ErrNoImage) && !errors.Is(err, app.ErrTooLarge) {
		*cache = desktopClipboardImageCache{}
		return png, digest, hasImage
	}
	*cache = desktopClipboardImageCache{
		valid:      true,
		generation: gen,
		sequence:   seq,
		png:        png,
		digest:     digest,
		hasImage:   hasImage,
	}
	return png, digest, hasImage
}

func (state *State) clipboardFilesCanOfferImage() bool {
	if state.options.ClipboardFilesImage != nil {
		return state.options.ClipboardFilesImage()
	}
	return runtime.GOOS != "darwin"
}

func (state *State) clipboardFilesAndImage(view *desktopView, paths []string) (png []byte, digest imageDigest, hasImage bool, key string) {
	if _, ok := view.files.remote.(desktop.FileImageClipboard); ok && state.clipboardFilesCanOfferImage() {
		png, digest, hasImage = state.cachedClipboardImage()
	}
	return png, digest, hasImage, clipboardFilesKey(paths, digest, hasImage)
}

// syncClipboardFiles offers the files the system clipboard holds to the remote
// and reports whether it holds any. Those files stand for the clipboard: a file
// manager also leaves the files' names there as text, which must not be sent
// instead of them. When the clipboard also holds a picture (as many screenshot
// tools leave both a temp file and bitmap data), both are offered together when
// the platform and backend support it. Finder also advertises file icons as
// images, so macOS offers only the files.
func (state *State) syncClipboardFiles(view *desktopView) bool {
	if view.readOnly {
		return false
	}
	paths, err := state.options.ClipboardFiles()
	if err == nil && len(paths) > 0 {
		png, digest, _, key := state.clipboardFilesAndImage(view, paths)
		if key == view.files.sentKey {
			return true
		}
		view.files.sentKey, view.files.dropped = key, false
		// The files replace what the remote clipboard held, so the next text or
		// picture is offered again even when it is the same as before the files.
		view.sentClip, view.sentImage = "", imageDigest{}
		state.offerDesktopFiles(view, fileOfferRequest{paths: paths, image: png, imageDigest: digest, key: key})
		return true
	}
	state.clipboardImageCache = desktopClipboardImageCache{}
	// Promised files from another remote desktop still stand for the clipboard
	// and are offered to a desktop in front at once, so its own paste is
	// available; their bytes are read from the source when it pastes them.
	if holder, seq, ok := state.livePromisedFiles(); ok {
		state.offerPromisedFiles(view, holder, seq)
		return true
	}
	view.files.sentKey = ""
	return false
}

// offerPromisedFiles gives the files promised to the local clipboard to view,
// once for as long as the clipboard holds this promise. Their contents are
// read from the source desktop only when the target pastes them.
func (state *State) offerPromisedFiles(view *desktopView, holder *desktopPromisedClipboard, seq uint64) {
	files := &view.files
	key := promiseFilesKey(seq)
	if key == files.sentKey {
		return
	}
	files.sentKey, files.dropped = key, false
	// The files replace what the remote clipboard held, so the next text or
	// picture is offered again even when it is the same as before the files.
	view.sentClip, view.sentImage = "", imageDigest{}
	state.offerDesktopFiles(view, fileOfferRequest{key: key, promise: &promisedFileRequest{holder: holder, seq: seq}})
}

// dropDesktopFiles offers files the user dropped on the picture. The local
// clipboard is taken as already seen, so the next click does not replace what
// was just dropped with a clipboard the user copied before: that changes the
// remote only once the user copies something new.
func (state *State) dropDesktopFiles(view *desktopView, paths []string) {
	if view.readOnly {
		return
	}
	if guest, ok := view.session.(desktop.GuestFiles); ok {
		if !view.ended {
			state.sendGuestFiles(view, guest, paths)
		}
		return
	}
	if text, err := state.options.ClipboardText(); err == nil {
		view.sentClip = text
	}
	var digest imageDigest
	var hasImage, readImage bool
	if copied, err := state.options.ClipboardFiles(); err == nil && len(copied) > 0 {
		_, digest, hasImage, view.files.sentKey = state.clipboardFilesAndImage(view, copied)
		_, readImage = view.files.remote.(desktop.FileImageClipboard)
		// Do not read a file icon as a standalone picture either.
		readImage = readImage || !state.clipboardFilesCanOfferImage()
	} else {
		view.files.sentKey = ""
	}
	// A picture the clipboard holds is taken as already seen too: the text path
	// above remembers the clipboard's words, but a clipboard of a picture and no
	// words has none to remember.
	if view.sentClip == "" {
		if readImage {
			if hasImage {
				view.sentImage = digest
			} else {
				view.sentImage = imageDigest{}
			}
		} else {
			_, view.sentImage, _ = state.clipboardImage()
		}
	}
	view.files.dropped = false
	// No key: what the clipboard sync last saw stays what it saw, so a click does
	// not offer the clipboard's own files over the dropped ones.
	state.offerDesktopFiles(view, fileOfferRequest{paths: paths, explicit: true, dropped: true})
}

// pasteFiles handles a paste shortcut when files are what should be pasted: the
// system clipboard holds files, or the files the user dropped are still the
// remote clipboard. The remote pastes them itself, so the shortcut becomes the
// remote's own: Ctrl+V, pressed once the files are on the remote clipboard. It
// reports false when the paste is a paste of text.
func (state *State) pasteFiles(view *desktopView) bool {
	files := &view.files
	if files.remote == nil || !view.clipboard || view.ended || view.readOnly {
		return false
	}
	if paths, err := state.options.ClipboardFiles(); err == nil && len(paths) > 0 {
		png, digest, _, key := state.clipboardFilesAndImage(view, paths)
		if key != files.sentKey {
			files.sentKey, files.dropped = key, false
			view.sentClip, view.sentImage = "", imageDigest{}
			state.offerDesktopFiles(view, fileOfferRequest{paths: paths, image: png, imageDigest: digest, key: key})
		}
		return state.pressPasteWhenOffered(view, false)
	}
	if holder, seq, ok := state.livePromisedFiles(); ok {
		state.offerPromisedFiles(view, holder, seq)
		return state.pressPasteWhenOffered(view, true)
	}
	if files.dropped {
		if text, _ := state.options.ClipboardText(); text == view.sentClip {
			return state.pressPasteWhenOffered(view, false)
		}
		files.dropped = false
	}
	return false
}

// pressPasteWhenOffered presses the remote's paste chord now, or after the offer
// that is still being made. waitingPromise marks an offer of files copied in
// another remote desktop, which the target may not have taken yet, so the wait
// has no paste timeout.
func (state *State) pressPasteWhenOffered(view *desktopView, waitingPromise bool) bool {
	if view.files.busy() {
		state.resetDesktopPastePhase(view)
		view.files.pasteAfter = true
		view.files.pastePreparing = waitingPromise
		if !waitingPromise {
			view.pasteDeadline = time.Now().Add(desktopPasteTimeout)
			view.pasteStop = state.scheduleWake(desktopPasteTimeout)
		}
		view.pasteGeneration = state.clipboardGeneration.Load()
		return true
	}
	if view.files.dropped || view.files.sentKey == view.files.offeredKey && view.files.sentKey != "" {
		state.queueDesktopPaste(view)
	} else {
		state.cancelDesktopPaste(view)
	}
	return true
}

// pasteChord presses the remote's paste chord and lets go of it: Command+V on
// a macOS desktop, Ctrl+V elsewhere.
func (view *desktopView) pasteChord() {
	if remotePastesWithCommand(view) {
		view.tap([]desktop.Key{desktop.KeyMeta}, desktop.KeyEvent{Rune: 'v'})
		return
	}
	view.remoteControlChord('v', false)
}

// offerDesktopFiles makes the list of files and gives it to the remote on a
// goroutine of its own. A request made while one is running replaces any waiting.
func (state *State) offerDesktopFiles(view *desktopView, request fileOfferRequest) {
	files := &view.files
	if view.readOnly {
		return
	}
	if files.remote == nil || view.ended || !view.clipboard {
		if request.explicit {
			message := state.messages.Tools.DesktopFilesUnsupported
			if files.remote != nil && !view.clipboard {
				message = state.messages.Tools.DesktopFilesClipboardOff
			}
			state.fileOpenNotice(nil, state.messages.Tools.DesktopFilesTitle, message, components.ToastWarning)
		}
		return
	}
	request.epoch = files.epoch.Load()
	files.mu.Lock()
	if files.running {
		files.queued = &request
		files.mu.Unlock()
		return
	}
	files.running = true
	files.mu.Unlock()
	remote, invalidate := files.remote, state.options.Invalidate
	go func() {
		for {
			var offer desktop.FileOffer
			var err error
			var fallbackImage, fallbackFailed bool
			if request.epoch != files.epoch.Load() {
				err = desktop.ErrClipboardOff
			} else if request.promise != nil {
				if promised, ok := request.promise.holder.promised(request.promise.seq); ok {
					offer, err = remote.SetClipboardFileSources(promiseFileSources(promised))
				} else {
					err = errPromiseGone
				}
			} else if len(request.image) > 0 {
				if both, ok := remote.(desktop.FileImageClipboard); ok {
					offer, err = both.SetClipboardFilesWithImage(request.paths, request.image)
					if err != nil && request.epoch == files.epoch.Load() && !retryableFileOfferError(err) && !request.explicit {
						// Run the image fallback inside the serialized worker
						// and skip it if a newer offer (such as a file drop)
						// has already superseded this failed one.
						files.mu.Lock()
						superseded := files.queued != nil
						files.mu.Unlock()
						if !superseded {
							if imgClip, ok := remote.(desktop.ImageClipboard); ok {
								if imgErr := imgClip.SetClipboardImage(request.image); imgErr == nil {
									fallbackImage = true
								} else {
									fallbackFailed = true
								}
							}
						}
					}
				} else {
					offer, err = remote.SetClipboardFiles(request.paths)
				}
			} else {
				offer, err = remote.SetClipboardFiles(request.paths)
			}
			if request.epoch != files.epoch.Load() {
				err = desktop.ErrClipboardOff
				fallbackImage, fallbackFailed = false, false
			}
			files.mu.Lock()
			files.results = append(files.results, fileOfferResult{
				request:        request,
				offer:          offer,
				err:            err,
				fallbackImage:  fallbackImage,
				fallbackFailed: fallbackFailed,
			})
			next := files.queued
			files.queued = nil
			if next == nil {
				files.running = false
			}
			files.mu.Unlock()
			if invalidate != nil {
				invalidate()
			}
			if next == nil {
				return
			}
			request = *next
		}
	}()
}

// finishFileOffers shows the outcome of the offers that have finished. A drop
// says what happened with a notice; copied files that the clipboard sync offered
// say it on the status line, and fail silently, since the user only copied.
func (state *State) finishFileOffers(view *desktopView) {
	files := &view.files
	files.mu.Lock()
	results := files.results
	files.results = nil
	files.mu.Unlock()
	pasted := false
	for _, result := range results {
		if result.request.epoch != files.epoch.Load() {
			continue
		}
		if result.request.key != "" && result.request.key != files.sentKey {
			continue
		}
		if errors.Is(result.err, errPromiseGone) {
			files.offeredKey = ""
			if result.request.key == files.sentKey {
				files.sentKey = ""
			}
			continue
		}
		retryable := retryableFileOfferError(result.err)
		if !view.clipboard {
			files.sentKey, files.dropped = "", false
		} else {
			if result.request.key != "" && !retryable {
				files.sentKey = result.request.key
			}
			if result.err == nil {
				files.dropped = result.request.dropped
				files.offeredKey = result.request.key
				pasted = true
			} else if result.request.dropped {
				files.dropped = false
			}
			if retryable && !result.request.explicit {
				files.sentKey = "" // the channel is still starting or was off: offer again at the next sync
			}
		}
		if result.err != nil {
			files.offeredKey = ""
			if result.fallbackImage && view.clipboard {
				view.sentImage = result.request.imageDigest
				view.sentClip = ""
				// Mark this key offered so a repeated Ctrl+V pastes the
				// image fallback without re-trying the failed file offer.
				files.offeredKey = result.request.key
				pasted = true
				continue
			}
			if result.fallbackFailed && view.clipboard {
				// Both the dual offer and the image fallback failed; clear
				// sentKey so a later sync or paste retries instead of being
				// stuck treating the clipboard as already offered.
				files.sentKey = ""
				view.sentImage = imageDigest{}
			}
			state.status = state.desktopFilesError(result.err, result.offer)
			if result.request.explicit {
				state.fileOpenNotice(nil, state.messages.Tools.DesktopFilesTitle, state.desktopFilesError(result.err, result.offer), components.ToastError)
			}
			continue
		}
		if !view.clipboard {
			continue
		}
		text := state.desktopFilesOffered(result.offer)
		if result.request.explicit {
			state.fileOpenNotice(nil, state.messages.Tools.DesktopFilesTitle, text, components.ToastSuccess)
		} else {
			state.status = text
		}
	}
	if files.pasteAfter && len(results) > 0 && !files.busy() {
		ready := pasted || files.offeredKey != "" && files.offeredKey == files.sentKey
		if ready && state.ownsDesktopClipboard(view) {
			var current bool
			if files.pastePreparing {
				_, seq, ok := state.livePromisedFiles()
				current = ok && promiseFilesKey(seq) == files.sentKey
			} else {
				current = state.pasteClipboardCurrent(view)
			}
			if current {
				state.queueDesktopPaste(view)
				return
			}
		}
		state.cancelDesktopPaste(view)
	}
}

func (view *desktopView) transferringFiles() bool {
	return view != nil && !view.ended && view.files.transferring
}

// pumpReceivingFiles reads how far the files the remote copied have been saved.
func (state *State) pumpReceivingFiles(view *desktopView, receiver desktop.FileReceiver) {
	progress, ok := receiver.ReceivingFiles()
	files := &view.files
	if ok == files.transferring && progress == files.progress {
		return
	}
	files.progress, files.transferring = progress, ok
	state.reportTransferProgress()
}

func (state *State) declareDesktopFileCard(session *Session, slot int) {
	files := &session.desk.files
	progress := files.progress
	title := state.messages.Tools.TransferReceiveTitle
	if files.upload != nil {
		title = state.messages.Tools.TransferSendTitle
	}
	state.declareProgressCard(slot, progressCard{
		title: title, address: session.Address, name: progress.Name,
		line: files.progressText.format(progress.Done, progress.Size), fraction: progressFraction(progress.Done, progress.Size),
		cancel: hitDesktopFileCancelFor.At(int(session.ID)),
	})
}

// clickDesktopFileCancel is the cancel of that card, or the dismiss of the
// card of files waiting to be received: the files are not saved and this
// computer's clipboard keeps what it held.
func (state *State) clickDesktopFileCancel(id gfx.ID) bool {
	n, ok := id.In(hitDesktopFileCancelFor)
	if !ok || n <= 0 {
		return false
	}
	session, ok := state.sessionByIDPointer(uint32(n))
	if ok && session.desk.pendingRemoteFiles() {
		state.dropPendingRemoteFiles(session.desk)
		return true
	}
	if !ok || !session.desk.transferringFiles() {
		return true
	}
	if job := session.desk.files.upload; job != nil {
		job.cancel()
		return true
	}
	if receiver, ok := session.desk.session.(desktop.FileReceiver); ok {
		receiver.CancelReceivingFiles()
	}
	session.desk.files.transferring = false
	state.status = state.messages.Tools.TransferCancelled
	state.reportTransferProgress()
	return true
}

// receiveDesktopFiles puts files the remote copied on this computer's
// clipboard. The files stand for the clipboard from then on: the sync that
// offers the local clipboard to the remote must not send them back.
func (state *State) receiveDesktopFiles(view *desktopView, files desktop.ReceivedFiles) {
	m := state.messages.Tools
	if len(files.Paths) == 0 {
		if files.Err != nil {
			state.status = fmt.Sprintf(m.DesktopFilesReceiveFailedFmt, files.Err)
		}
		return
	}
	if state.options.SetClipboardFiles == nil {
		return
	}
	// Publish immediately after checking the clipboard sequence. Walking
	// metadata for a large selection before the write can take long enough
	// for the user to make another copy.
	r := &view.files.receive
	view.writtenClip = desktopClipboardWrite{}
	r.written = desktopFileWrite{generation: state.clipboardGeneration.Load()}
	if err := state.options.SetClipboardFiles(files.Paths); err != nil {
		state.status = fmt.Sprintf(m.DesktopFilesReceiveFailedFmt, err)
		return
	}
	var sequence uint32
	if state.options.ClipboardSequence != nil {
		sequence = state.options.ClipboardSequence()
	}
	view.files.dropped = false
	state.clipboardImageCache = desktopClipboardImageCache{}
	// Remember what the system clipboard now reports, not only the paths that
	// were put there: a platform may normalize them (a resolved symlink, for
	// one), and the next sync compares against that same report.
	paths := files.Paths
	if copied, err := state.options.ClipboardFiles(); err == nil && len(copied) > 0 {
		paths = copied
		if sequence != 0 && sequence != r.accepted.sequence && sameStagedFiles(files.Paths, copied) {
			r.written.sequence = sequence
		}
	}
	view.files.sentKey = filesKey(paths)
	view.files.offeredKey = view.files.sentKey
	if text, err := state.options.ClipboardText(); err == nil {
		view.sentClip = text
	}
	text := fmt.Sprintf(m.DesktopFilesReceivedFmt, files.Files+files.Folders, formatBytes(int64(files.Bytes)))
	if files.Skipped > 0 {
		text += " " + fmt.Sprintf(m.DesktopFilesReceivedSkippedFmt, files.Skipped)
	}
	state.status = text
}

// File URLs can resolve a symlink in the temporary directory. Resolve only
// our own staging directory, once, and compare the reported paths literally.
func sameStagedFiles(staged, reported []string) bool {
	if slices.Equal(staged, reported) {
		return true
	}
	if len(staged) != len(reported) || filepath.Base(staged[0]) != filepath.Base(reported[0]) {
		return false
	}
	dir := filepath.Dir(staged[0])
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || resolved == dir {
		return false
	}
	for i, path := range staged {
		if filepath.Dir(path) != dir || reported[i] != filepath.Join(resolved, filepath.Base(path)) {
			return false
		}
	}
	return true
}

// A promise changes the local clipboard immediately. When confirmation is
// required, use the same receive and focus checks as a manual download.
func (state *State) clipboardFilePromises(view *desktopView) bool {
	if state.rdpConfirmFiles && view.isRDP() {
		return false
	}
	if state.options.ClipboardFilePromises != nil {
		return state.options.ClipboardFilePromises()
	}
	return app.Supports(app.CapabilityClipboardFilePromise)
}

// autoReceiveBytes is the most the files a remote desktop copied may add up to
// for them to be saved at once on a computer whose clipboard cannot hold
// promised files: a copy there is not a paste, so anything larger waits until
// the user says to receive it.
const autoReceiveBytes = 64 << 20

// pendingRemoteFiles is a remote file list waiting for the user's answer.
type pendingRemoteFiles struct {
	version uint64
	// count is the files and folders in the list; bytes their total size, which
	// is only meaningful while sizeKnown.
	count     int
	bytes     int64
	sizeKnown bool
}

// pumpDesktopFileList takes the file list the remote system put on its
// clipboard. Where this computer's clipboard can hold promised files they go
// there, so copying files in the remote session transfers nothing until they
// are pasted here; when the clipboard no longer holds that promise, the
// server's data is let go. Elsewhere the files cannot be read at a paste, so a
// small list is saved at once and a large one waits to be received.
func (state *State) pumpDesktopFileList(view *desktopView, lister desktop.FileLister) {
	files := &view.files
	if version := files.promiseReleased.Swap(0); version != 0 && files.promised && version == files.promiseSeq {
		files.promised = false
		lister.ReleaseRemoteFileList(files.promiseVersion)
		if key := promiseFilesKey(version); files.sentKey == key {
			files.sentKey, files.offeredKey = "", ""
		}
	}
	list, ok := lister.RemoteFileList()
	if !ok {
		return
	}
	files.hasPending = false
	if !state.acceptFileList(view) {
		lister.ReleaseRemoteFileList(list.Version)
		return
	}
	if list.Err != nil {
		state.status = fmt.Sprintf(state.messages.Tools.DesktopFilesReceiveFailedFmt, list.Err)
		lister.ReleaseRemoteFileList(list.Version)
		return
	}
	if state.clipboardFilePromises(view) {
		state.promiseDesktopFiles(view, lister, list)
		return
	}
	pending := summarizeRemoteFiles(list)
	if !(state.rdpConfirmFiles && view.isRDP()) && pending.sizeKnown && pending.bytes <= autoReceiveBytes {
		state.downloadDesktopFiles(view, lister, list.Version)
		return
	}
	files.pending, files.hasPending = pending, true
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// summarizeRemoteFiles counts what a remote file list holds. A server that did
// not say how large a file is leaves the total unknown.
func summarizeRemoteFiles(list desktop.ClipboardFileList) pendingRemoteFiles {
	pending := pendingRemoteFiles{version: list.Version, count: len(list.Files), sizeKnown: true}
	for _, file := range list.Files {
		switch {
		case file.Dir:
		case file.Size < 0:
			pending.sizeKnown = false
		default:
			pending.bytes += file.Size
		}
	}
	return pending
}

// pendingRemoteFiles reports whether the session has a remote file list that
// waits for the user, which a card shows.
func (view *desktopView) pendingRemoteFiles() bool {
	return view != nil && !view.ended && view.files.hasPending && !view.files.transferring
}

// dropPendingRemoteFiles forgets the waiting list and lets the server's data
// go, because the remote clipboard now holds something else or the user left
// the files.
func (state *State) dropPendingRemoteFiles(view *desktopView) {
	files := &view.files
	if !files.hasPending {
		return
	}
	files.hasPending = false
	if lister, ok := view.session.(desktop.FileLister); ok {
		lister.ReleaseRemoteFileList(files.pending.version)
	}
}

// declareDesktopPendingCard is the card of files the remote copied that are
// waiting to be received: what they are, and the button that saves them.
func (state *State) declareDesktopPendingCard(session *Session, slot int) {
	m := state.messages.Tools
	pending := session.desk.files.pending
	name := fmt.Sprintf(m.DesktopFilesPendingUnknownFmt, pending.count)
	if pending.sizeKnown {
		name = fmt.Sprintf(m.DesktopFilesPendingFmt, pending.count, formatBytes(pending.bytes))
	}
	state.declareProgressCard(slot, progressCard{
		title: m.DesktopFilesTitle, address: session.Address, name: name,
		cancel:      hitDesktopFileCancelFor.At(int(session.ID)),
		accept:      hitDesktopReceiveAcceptFor.At(int(session.ID)),
		acceptLabel: m.DesktopFilesReceive,
	})
}

// clickDesktopReceiveAccept is the card's receive button: the waiting files are
// saved and put on this computer's clipboard, with the progress card showing
// how far they are.
func (state *State) clickDesktopReceiveAccept(id gfx.ID) bool {
	n, ok := id.In(hitDesktopReceiveAcceptFor)
	if !ok || n <= 0 {
		return false
	}
	session, ok := state.sessionByIDPointer(uint32(n))
	if !ok || !session.desk.pendingRemoteFiles() {
		return true
	}
	files := &session.desk.files
	files.hasPending = false
	lister, ok := session.desk.session.(desktop.FileLister)
	if !ok {
		return true
	}
	if !state.ownsDesktopClipboard(session.desk) || !state.fileCopyCurrent(session.desk, files.receive.accepted) {
		lister.ReleaseRemoteFileList(files.pending.version)
		return true
	}
	state.downloadDesktopFiles(session.desk, lister, files.pending.version)
	return true
}

// promiseDesktopFiles puts the remote list on the local clipboard as a promise.
// A tree the platform cannot describe (too many entries, a name the shell
// refuses) is downloaded instead, so the files still reach this computer.
func (state *State) promiseDesktopFiles(view *desktopView, lister desktop.FileLister, list desktop.ClipboardFileList) {
	promises, err := desktopFilePromises(lister, list.Version, list.Files)
	if err == nil {
		files := &view.files
		holder := state.promisedFileClipboard()
		seq := holder.nextSeq()
		var released atomic.Bool
		onRelease := func() {
			released.Store(true)
			files.promiseReleased.Store(seq)
			holder.release(seq)
			if state.options.Invalidate != nil {
				state.options.Invalidate()
			}
		}
		r := &files.receive
		r.written = desktopFileWrite{generation: state.clipboardGeneration.Load(), promise: seq}
		if setErr := state.options.SetClipboardFilePromises(promises, onRelease); setErr == nil {
			var clipboardSeq uint32
			if state.options.ClipboardSequence != nil {
				clipboardSeq = state.options.ClipboardSequence()
			}
			holder.install(seq, promises, clipboardSeq)
			if released.Load() {
				holder.release(seq)
			}
			if clipboardSeq != r.accepted.sequence {
				r.written.sequence = clipboardSeq
			}
			files.promised, files.promiseVersion, files.promiseSeq = true, list.Version, seq
			key := promiseFilesKey(seq)
			files.sentKey, files.offeredKey, files.dropped = key, key, false
			view.sentClip, view.sentImage = "", imageDigest{}
			state.clipboardImageCache = desktopClipboardImageCache{}
			return
		} else {
			err = setErr
		}
	}
	state.downloadDesktopFiles(view, lister, list.Version)
}

// desktopFilePromises turns the remote's flat list into the promise tree the
// clipboard takes: folders with their children, and each file opening the
// server's bytes a range at a time when a paste reads it.
func desktopFilePromises(lister desktop.FileLister, version uint64, entries []desktop.FileListing) ([]app.FilePromise, error) {
	if len(entries) > app.MaxDragFiles {
		return nil, fmt.Errorf("%d files and folders", len(entries))
	}
	type node struct {
		name     string
		index    int
		file     bool
		size     int64
		children map[string]*node
		order    []string
	}
	root := &node{index: -1, children: make(map[string]*node)}
	for index, entry := range entries {
		parts, ok := promiseNameParts(entry.Name)
		if !ok {
			return nil, fmt.Errorf("the remote name %q cannot be one", entry.Name)
		}
		current := root
		for _, part := range parts[:len(parts)-1] {
			child := current.children[part]
			if child == nil {
				child = &node{name: part, index: -1, children: make(map[string]*node)}
				current.children[part] = child
				current.order = append(current.order, part)
			}
			if child.file {
				return nil, fmt.Errorf("the remote name %q is inside a file", entry.Name)
			}
			current = child
		}
		name := parts[len(parts)-1]
		child := current.children[name]
		if child == nil {
			child = &node{name: name, index: -1, children: make(map[string]*node)}
			current.children[name] = child
			current.order = append(current.order, name)
		}
		if entry.Dir {
			if child.file {
				return nil, fmt.Errorf("the remote list names %q as a file and a folder", entry.Name)
			}
			continue
		}
		if child.file || len(child.order) > 0 {
			return nil, fmt.Errorf("the remote list names %q twice", entry.Name)
		}
		child.file, child.index, child.size = true, index, entry.Size
	}
	var build func(order []string, children map[string]*node) []app.FilePromise
	build = func(order []string, children map[string]*node) []app.FilePromise {
		out := make([]app.FilePromise, 0, len(order))
		for _, name := range order {
			child := children[name]
			if child.file {
				out = append(out, app.FilePromise{
					Name: child.name, Size: child.size,
					Open: remoteFileOpener(lister, version, child.index, child.size),
				})
				continue
			}
			kids := build(child.order, child.children)
			out = append(out, app.FilePromise{Name: child.name, Directory: true, List: func() ([]app.FilePromise, error) {
				return kids, nil
			}})
		}
		return out
	}
	return build(root.order, root.children), nil
}

// promiseNameParts splits a descriptor's relative name into the one path
// component per level the clipboard's promise tree takes, refusing anything
// that could name a place outside it.
func promiseNameParts(name string) ([]string, bool) {
	name = strings.ReplaceAll(name, `\`, "/")
	if name == "" || strings.HasPrefix(name, "/") || strings.IndexByte(name, 0) >= 0 {
		return nil, false
	}
	parts := strings.Split(name, "/")
	if len(parts) > 32 {
		return nil, false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, false
		}
	}
	return parts, true
}

// remoteFileOpener is a file promise's Open: it reads the server's bytes when a
// paste asks for them, not before.
func remoteFileOpener(lister desktop.FileLister, version uint64, index int, size int64) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) {
		return &remoteFileReader{lister: lister, version: version, index: index, size: size}, nil
	}
}

// remoteFileReader reads one promised file from the server a range at a time.
// The clipboard asks for it in buffers of its own size; each Read returns what
// one request carries, which a reader may do as long as it makes progress.
type remoteFileReader struct {
	lister  desktop.FileLister
	version uint64
	index   int
	size    int64
	offset  int64
}

// maxReadRange bounds one request: MS-RDPECLIP carries at most 64 KiB of a
// file per message, and Windows asks for no more.
const maxReadRange = 64 << 10

func (reader *remoteFileReader) Read(p []byte) (int, error) {
	if reader.offset >= reader.size {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	length := int64(len(p))
	if length > maxReadRange {
		length = maxReadRange
	}
	if remaining := reader.size - reader.offset; length > remaining {
		length = remaining
	}
	data, err := reader.lister.ReadRemoteFile(reader.version, reader.index, reader.offset, int(length))
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, data)
	reader.offset += int64(n)
	return n, nil
}

func (reader *remoteFileReader) Close() error { return nil }

// desktopFilesOffered tells what was put on the remote clipboard, and what was left out.
func (state *State) desktopFilesOffered(offer desktop.FileOffer) string {
	m := state.messages.Tools
	text := fmt.Sprintf(m.DesktopFilesOfferedFmt, offer.Files+offer.Folders, formatBytes(int64(offer.Bytes)))
	if offer.Skipped > 0 {
		text += " " + fmt.Sprintf(m.DesktopFilesSkippedFmt, offer.Skipped, offer.FirstSkipped)
	}
	return text
}

// desktopFilesError says why files could not be offered.
func (state *State) desktopFilesError(err error, offer desktop.FileOffer) string {
	m := state.messages.Tools
	switch {
	case errors.Is(err, desktop.ErrFilesUnsupported):
		return m.DesktopFilesUnsupported
	case errors.Is(err, desktop.ErrClipboardOff):
		return m.DesktopFilesClipboardOff
	case errors.Is(err, desktop.ErrClipboardNotReady):
		return m.DesktopFilesNotReady
	case errors.Is(err, desktop.ErrNothingToOffer):
		return m.DesktopFilesNothing
	case errors.Is(err, desktop.ErrTooManyFiles):
		return fmt.Sprintf(m.DesktopFilesTooManyFmt, desktop.MaxOfferFiles)
	case errors.Is(err, desktop.ErrPathTooLong):
		return fmt.Sprintf(m.DesktopFilesPathTooLongFmt, offer.FirstSkipped)
	}
	return fmt.Sprintf(m.DesktopFilesFailedFmt, err)
}

// desktopDropAt is the desktop a file dropped at a window point would be offered
// to, with the pane it fills: the picture of a session that is showing.
func (state *State) desktopDropAt(x, y float32) (*Session, gfx.Rect, bool) {
	session, bounds, ok := state.paneAt(x, y)
	if !ok || session.desk == nil || session.desk.ended || session.desk.readOnly {
		return nil, gfx.Rect{}, false
	}
	return session, bounds, true
}
