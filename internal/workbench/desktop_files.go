package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"

	"motty/internal/desktop"
)

// Files go from this computer to a remote desktop through the remote clipboard:
// the user copies files here (or drops them on the picture) and pastes them in
// the remote system, which then reads them from this computer (RDP's clipboard
// file transfer). The list is made off the goroutine that paints, because it
// walks folders, and what happened is shown when the result is picked up.

// desktopFiles is a desktop session's side of that transfer.
type desktopFiles struct {
	// remote is the session when its protocol can take files, nil for one that
	// cannot (VNC).
	remote desktop.FileClipboard
	// Only a successful offer can be reused by another paste. While a directory
	// is being walked, its key and any paste belong to that particular request.
	sentKey    string
	echoKey    string // a newer remote copy may have cleared sentKey before the local notification
	pasteAfter bool
	// A drop takes precedence until the local clipboard changes. Remember the
	// previous local content separately: it was never offered by the drop.
	drop *fileDrop

	// receiving is how far the files the remote copied have been saved, while
	// isReceiving; receiveText is its card's byte line.
	receiving   desktop.FileProgress
	isReceiving bool
	receiveText transferText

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

	// One worker at most. The window replaces current under mu; the worker
	// checks its identity before publishing a result or starting the next walk.
	mu      sync.Mutex
	running bool
	current *fileOfferRequest
	result  *fileOfferResult
}

type fileDrop struct {
	paths  []string
	before dropClipboard
	retry  bool
}

type dropClipboard struct {
	generation uint64
	key        string
	text       string
	image      imageDigest
}

type fileOfferRequest struct {
	ctx    context.Context
	cancel context.CancelFunc
	paths  []string
	key    string // empty for files dropped on the picture
}

type fileOfferResult struct {
	offer desktop.FileOffer
	err   error
}

// The window owns current. The worker only compares it under mu.
func (files *desktopFiles) busy() bool {
	return files.current != nil
}

// A slow walk may finish after the user has moved to another desktop. Cancel
// its paste as well, even if the result is already waiting on the window.
func (view *desktopView) cancelFileOffers() {
	files := &view.files
	files.mu.Lock()
	request := files.current
	files.current, files.result = nil, nil
	files.mu.Unlock()
	files.pasteAfter = false
	if request != nil {
		request.cancel()
	}
}

func (view *desktopView) resetFileOffers() {
	view.cancelFileOffers()
	view.files.sentKey = ""
	view.files.drop = nil
}

// A failed drop still takes precedence over the pre-drop clipboard. Retry
// only on an explicit paste, never on a click or a clipboard sync.
func (view *desktopView) failFileOffer() {
	view.files.sentKey = ""
	if drop := view.files.drop; drop != nil {
		drop.retry = true
	}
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

// syncClipboardFiles offers the files the system clipboard holds to the remote
// and reports whether it holds any. Those files stand for the clipboard: a file
// manager also leaves the files' names there as text, which must not be sent
// instead of them.
func (state *State) syncClipboardFiles(view *desktopView) bool {
	files := &view.files
	paths, err := state.options.ClipboardFiles()
	if !state.ownsDesktopClipboard(view) {
		return true // the clipboard read may have dispatched a focus change
	}
	if err != nil {
		paths = nil
	}
	key := filesKey(paths)
	generation := state.clipboardGeneration.Load()
	if key != "" && key == files.echoKey && generation != 0 && generation == view.clip.echoGeneration {
		files.echoKey = ""
		view.clip.echoGeneration = 0
		view.sharedGeneration = generation
		return true
	}
	if drop := files.drop; drop != nil && state.clipboardAtDrop(key) == drop.before {
		return true
	}
	if key == "" {
		if files.drop != nil || files.current != nil || files.sentKey != "" {
			view.resetFileOffers()
			view.invalidateClipboardOffer()
		}
		return false
	}
	if files.current != nil && files.current.key == key {
		return true
	}
	if key == files.sentKey && view.currentClipboardOffer() {
		return true
	}
	state.offerDesktopFiles(view, paths, key, nil)
	return true
}

func (state *State) clipboardAtDrop(key string) dropClipboard {
	original := dropClipboard{generation: state.clipboardGeneration.Load(), key: key}
	if key == "" {
		original.text, _ = state.options.ClipboardText()
		if original.text == "" {
			_, original.image, _ = state.clipboardImage()
		}
	}
	return original
}

// dropDesktopFiles offers files the user dropped on the picture. The local
// clipboard is taken as already seen, so the next click does not replace what
// was just dropped with a clipboard the user copied before: that changes the
// remote only once the user copies something new.
func (state *State) dropDesktopFiles(view *desktopView, paths []string) {
	if view.files.remote == nil || view.ended || !view.clipboard {
		message := state.messages.Tools.DesktopFilesUnsupported
		if view.files.remote != nil && !view.clipboard {
			message = state.messages.Tools.DesktopFilesClipboardOff
		}
		state.fileOpenNotice(nil, state.messages.Tools.DesktopFilesTitle, message, components.ToastWarning)
		return
	}
	state.syncDesktopSharing(view)
	if !state.ownsDesktopClipboard(view) {
		return
	}
	copied, _ := state.options.ClipboardFiles()
	drop := &fileDrop{paths: paths, before: state.clipboardAtDrop(filesKey(copied))}
	// A system clipboard read may dispatch a change of focus.
	if state.ownsDesktopClipboard(view) {
		state.offerDesktopFiles(view, paths, "", drop)
	}
}

// pasteFiles handles a paste shortcut when files are what should be pasted: the
// system clipboard holds files, or the files the user dropped are still the
// remote clipboard. The remote pastes them itself, so the shortcut becomes the
// remote's own: Ctrl+V, pressed once the files are on the remote clipboard. It
// reports false when the paste is a paste of text.
func (state *State) pasteFiles(view *desktopView) bool {
	if view.files.remote == nil || !view.clipboard || view.ended || !state.syncClipboardFiles(view) {
		return false
	}
	if !state.ownsDesktopClipboard(view) {
		return true
	}
	files := &view.files
	if drop := files.drop; drop != nil && !files.busy() && (drop.retry || !view.currentClipboardOffer()) {
		drop.retry = false
		state.offerDesktopFiles(view, drop.paths, "", drop)
	}
	if files.busy() {
		view.cancelClipboardPaste()
		files.pasteAfter = true
		view.pasteGeneration = state.clipboardGeneration.Load()
	} else if state.useRemoteClipboard(view) {
		view.pasteChord()
	} else {
		state.queueDesktopPaste(view)
	}
	return true
}

// pasteChord presses Ctrl+V on the remote side and lets go of it.
func (view *desktopView) pasteChord() {
	// Shift+Insert may still have Shift down when the server accepts the
	// offer. Lift it just for Ctrl+V, keeping the physical key tracked so
	// the next Shift+arrow or Shift+click still extends the selection.
	shift := desktop.KeyEvent{Key: desktop.KeyShift}
	held := view.remoteHolds(shift, -1)
	if held {
		_ = view.session.SendKey(shift)
	}
	view.remoteControlChord('v', false)
	if held {
		shift.Down = true
		_ = view.session.SendKey(shift)
	}
}

// offerDesktopFiles makes the list of files and gives it to the remote on a
// goroutine of its own. A request made while one is running replaces any waiting.
func (state *State) offerDesktopFiles(view *desktopView, paths []string, key string, drop *fileDrop) {
	files := &view.files
	view.resetFileOffers()
	view.invalidateClipboardOffer()
	state.dropPendingRemoteFiles(view)
	view.sentClip, view.sentImage = "", imageDigest{}
	files.drop = drop
	ctx, cancel := context.WithCancel(context.Background())
	request := &fileOfferRequest{ctx: ctx, cancel: cancel, paths: paths, key: key}
	files.mu.Lock()
	files.current = request
	if files.running {
		files.mu.Unlock()
		return
	}
	files.running = true
	files.mu.Unlock()
	remote, invalidate := files.remote, state.options.Invalidate
	go func() {
		for {
			var result fileOfferResult
			if sender, ok := remote.(desktop.ContextFileClipboard); ok {
				result.offer, result.err = sender.SetClipboardFilesContext(request.ctx, request.paths)
			} else if request.ctx.Err() == nil {
				result.offer, result.err = remote.SetClipboardFiles(request.paths)
			}
			files.mu.Lock()
			if files.current != nil && files.current != request {
				request = files.current
				files.mu.Unlock()
				continue
			}
			files.running = false
			if files.current == request {
				files.result = &result
			}
			files.mu.Unlock()
			if invalidate != nil {
				invalidate()
			}
			return
		}
	}()
}

// Only an offer which is still current can trigger its paste. Even a completed
// walk can be superseded between the worker's return and the next window wake.
func (state *State) finishFileOffers(view *desktopView) {
	files := &view.files
	files.mu.Lock()
	request, result := files.current, files.result
	if result == nil {
		files.mu.Unlock()
		return
	}
	files.current, files.result = nil, nil
	files.mu.Unlock()
	request.cancel()
	if !state.ownsDesktopClipboard(view) {
		view.resetFileOffers()
		return
	}
	if result.err != nil {
		if files.drop != nil {
			state.fileOpenNotice(nil, state.messages.Tools.DesktopFilesTitle, state.desktopFilesError(result.err, result.offer), components.ToastError)
		}
		state.clipboardPasteFailed(view)
		return
	}
	files.sentKey = request.key
	text := state.desktopFilesOffered(result.offer)
	if files.drop != nil {
		state.fileOpenNotice(nil, state.messages.Tools.DesktopFilesTitle, text, components.ToastSuccess)
	} else {
		state.status = text
	}
	if files.pasteAfter {
		files.pasteAfter = false
		if view.pasteGeneration == state.clipboardGeneration.Load() {
			state.queueDesktopPaste(view)
		}
	}
}

// receivingFiles reports whether the session is saving files its remote copied,
// which a progress card shows.
func (view *desktopView) receivingFiles() bool {
	return view != nil && !view.ended && view.files.isReceiving
}

// pumpReceivingFiles reads how far the files the remote copied have been saved.
func (state *State) pumpReceivingFiles(view *desktopView, receiver desktop.FileReceiver) {
	progress, ok := receiver.ReceivingFiles()
	files := &view.files
	if ok == files.isReceiving && progress == files.receiving {
		return
	}
	files.receiving, files.isReceiving = progress, ok
	state.reportTransferProgress()
}

// declareDesktopReceiveCard is the progress card of files the remote copied
// that are being saved here, before they are put on this computer's clipboard.
func (state *State) declareDesktopReceiveCard(session *Session, slot int) {
	files := &session.desk.files
	progress := files.receiving
	state.declareProgressCard(slot, progressCard{
		title: state.messages.Tools.TransferReceiveTitle, address: session.Address, name: progress.Name,
		line: files.receiveText.format(progress.Done, progress.Size), fraction: progressFraction(progress.Done, progress.Size),
		cancel: hitDesktopReceiveCancelFor.At(int(session.ID)),
	})
}

// clickDesktopReceiveCancel is the cancel of that card, or the dismiss of the
// card of files waiting to be received: the files are not saved and this
// computer's clipboard keeps what it held.
func (state *State) clickDesktopReceiveCancel(id gfx.ID) bool {
	n, ok := id.In(hitDesktopReceiveCancelFor)
	if !ok || n <= 0 {
		return false
	}
	session, ok := state.sessionByIDPointer(uint32(n))
	if ok && session.desk.pendingRemoteFiles() {
		state.dropPendingRemoteFiles(session.desk)
		return true
	}
	if !ok || !session.desk.receivingFiles() {
		return true
	}
	if receiver, ok := session.desk.session.(desktop.FileReceiver); ok {
		receiver.CancelReceivingFiles()
	}
	session.desk.files.isReceiving = false
	state.status = state.messages.Tools.TransferCancelled
	state.reportTransferProgress()
	return true
}

// receiveDesktopFiles puts files the remote copied on this computer's
// clipboard. The files stand for the clipboard from then on: the sync that
// offers the local clipboard to the remote must not send them back.
func (state *State) receiveDesktopFiles(view *desktopView, files desktop.ReceivedFiles) {
	m := state.messages.Tools
	if files.Err != nil || len(files.Paths) == 0 || state.options.SetClipboardFiles == nil {
		if files.Discard != nil {
			files.Discard()
		}
		if files.Err != nil {
			state.status = fmt.Sprintf(m.DesktopFilesReceiveFailedFmt, files.Err)
		}
		return
	}
	view.remoteClipboardChanged()
	state.expectClipboardEcho(view, "")
	if err := state.options.SetClipboardFiles(files.Paths); err != nil {
		view.clip.echoGeneration = 0
		if files.Discard != nil {
			files.Discard()
		}
		state.status = fmt.Sprintf(m.DesktopFilesReceiveFailedFmt, err)
		return
	}
	// Remember what the system clipboard now reports, not only the paths that
	// were put there: a platform may normalize them (a resolved symlink, for
	// one), and the next sync compares against that same report.
	view.files.sentKey = filesKey(files.Paths)
	if copied, err := state.options.ClipboardFiles(); err == nil && len(copied) > 0 {
		view.files.sentKey = filesKey(copied)
	}
	view.files.echoKey = view.files.sentKey
	if text, err := state.options.ClipboardText(); err == nil {
		view.sentClip = text
	}
	text := fmt.Sprintf(m.DesktopFilesReceivedFmt, files.Files+files.Folders, formatBytes(int64(files.Bytes)))
	if files.Skipped > 0 {
		text += " " + fmt.Sprintf(m.DesktopFilesReceivedSkippedFmt, files.Skipped)
	}
	state.status = text
}

// clipboardFilePromises reports whether the system clipboard can hold files
// whose content is read when the user pastes them.
func (state *State) clipboardFilePromises() bool {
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
	}
	list, ok := lister.RemoteFileList()
	if !ok {
		return
	}
	if !state.acceptRemoteClipboard(view) {
		lister.ReleaseRemoteFileList(list.Version)
		return
	}
	view.remoteClipboardChanged()
	files.hasPending = false
	if list.Err != nil {
		state.status = fmt.Sprintf(state.messages.Tools.DesktopFilesReceiveFailedFmt, list.Err)
		lister.ReleaseRemoteFileList(list.Version)
		return
	}
	if state.clipboardFilePromises() {
		state.promiseDesktopFiles(view, lister, list)
		return
	}
	pending := summarizeRemoteFiles(list)
	if pending.sizeKnown && pending.bytes <= autoReceiveBytes {
		if err := lister.DownloadRemoteFileList(list.Version); err != nil {
			state.status = fmt.Sprintf(state.messages.Tools.DesktopFilesReceiveFailedFmt, err)
		}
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
	return view != nil && !view.ended && view.files.hasPending && !view.files.isReceiving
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
		cancel:      hitDesktopReceiveCancelFor.At(int(session.ID)),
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
	if err := lister.DownloadRemoteFileList(files.pending.version); err != nil {
		state.status = fmt.Sprintf(state.messages.Tools.DesktopFilesReceiveFailedFmt, err)
	}
	return true
}

// promiseDesktopFiles puts the remote list on the local clipboard as a promise.
// A tree the platform cannot describe (too many entries, a name the shell
// refuses) is downloaded instead, so the files still reach this computer.
func (state *State) promiseDesktopFiles(view *desktopView, lister desktop.FileLister, list desktop.ClipboardFileList) {
	promises, err := desktopFilePromises(lister, list.Version, list.Files)
	if err == nil {
		files := &view.files
		files.promiseSeq++
		seq := files.promiseSeq
		released := func() {
			files.promiseReleased.Store(seq)
			if state.options.Invalidate != nil {
				state.options.Invalidate()
			}
		}
		if setErr := state.options.SetClipboardFilePromises(promises, released); setErr == nil {
			files.promised, files.promiseVersion = true, list.Version
			return
		} else {
			err = setErr
		}
	}
	if downloadErr := lister.DownloadRemoteFileList(list.Version); downloadErr != nil {
		state.status = fmt.Sprintf(state.messages.Tools.DesktopFilesReceiveFailedFmt, downloadErr)
	}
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
	if !ok || session.desk == nil || session.desk.ended {
		return nil, gfx.Rect{}, false
	}
	return session, bounds, true
}
