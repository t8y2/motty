package workbench

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/document"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/filecontent"
	"motty/internal/sftpclient"
)

type fileWindowManager struct {
	mu              sync.Mutex
	closed          bool
	events          []fileDocumentEvent
	documents       map[string]*fileDocument // UI thread only
	window          *app.ContentWindow       // UI thread only
	nextWindowEpoch uint64                   // UI thread only; monotonic generation for popup windows
	windowEpoch     uint64                   // UI thread only; active popup window generation (0 when closed)
	order           []string                 // open tabs, UI thread only
	active          string                   // UI thread only
	// pending is the last document the user asked to open: a slow load that
	// finishes after another one must not take the visible tab back.
	pending        string // UI thread only
	windowInactive bool   // UI thread only; set by the standalone window's activation callbacks
	painting       bool   // UI thread only
	tabStrip       tabStrip
	tabs           fileWindowTabUI
	// page is the window's page, made on the first paint.
	page          *ui.Page // UI thread only
	closingAll    bool     // UI thread only
	closeQueue    []string // UI thread only
	closeDone     func()   // UI thread only
	chipDrag      detachedChipDrag
	pendingOrigin *gfx.Point
}
type fileDocumentEvent struct {
	document *fileDocument
	// worker is the worker that answered, when the answer came from one. A
	// document whose worker was replaced while the answer was in flight ignores
	// it: the new worker is asked again, and its answer is the live one.
	worker                       *sftpclient.Worker
	data                         []byte
	image                        *filecontent.Image
	decoded                      filecontent.Text
	diff                         components.CodeDiffResult
	diffRight                    string
	diffGeneration               uint64
	err                          error
	endpointID                   string
	clientEpoch                  uint64
	saved, reinterpret, compared bool
	diffTick, diffReady          bool
}

type fileComparison struct {
	active, loading, pending  bool
	conflict, saving, confirm bool
	oversized                 bool
	limitRejected             bool // Either copy prevented opening the comparison.
	baseline                  string
	// format is how the server's latest copy was encoded, which an upload keeps: the file may
	// have changed its line endings or BOM since it was opened.
	format        filecontent.Format
	revision      sftpclient.Revision
	result        components.CodeDiffResult
	computedValue string
	computedSet   bool
	generation    uint64
	timer         *time.Timer
	window        *app.ContentWindow
	ui            fileDocumentUI
}

const (
	fileDiffDebounce = 250 * time.Millisecond
	fileDiffMaxBytes = 512 << 10
	fileDiffMaxLines = 20_000
)

type fileDocument struct {
	owner                            *State
	note                             *noteWindow
	cacheKey, location, name, source string
	local                            bool
	inMainTab                        bool
	tabID                            uint32
	worker                           *sftpclient.Worker
	window                           *app.ContentWindow
	raw                              []byte
	revision                         sftpclient.Revision
	format                           filecontent.Format
	// sourceFormat is the format the bytes on disk or the server are known to
	// be in: the format last decoded from raw. The user's unsaved encoding and
	// line ending choices live in format; reading the original bytes again
	// (reload, comparison) decodes with sourceFormat, never with the save
	// choice.
	sourceFormat filecontent.Format
	// pendingFormat is the format the save in flight encoded the text with, so
	// the saved bytes are decoded with the encoding they were written in.
	pendingFormat filecontent.Format
	// formatDirty reports that the user changed the format the text saves in
	// (encoding or line endings) without changing the text itself, so the
	// document has something to save even when editor matches original.
	formatDirty       bool
	editor            text.Editor
	edit              documentEditing
	original, pending string
	image             *filecontent.Image
	// previewMB is the preview size this document was opened under. It is
	// captured when the file opens, so a later settings change does not resize
	// an open document.
	previewMB               int
	ready, busy, closed     bool
	saveInFlight            bool // a save of this document was sent and has not answered
	endpointID              string
	clientEpoch             uint64
	endpointStale           bool
	endpointWarning         bool    // A successful Save As dismisses the banner, not the stale state.
	status                  *string // Points into the owner's live catalog, never into a copy of it.
	problem                 string
	confirm                 string
	allowClose, afterClosed func()
	closeCanceled           func()
	closeAfter              bool
	confirmCloseAfter       bool
	notices                 fileNotices
	origin                  *sftpWindow
	originTab               *sftpPaneTab
	view                    *sftpView
	// hostEncoding is the remote charset of the host this document was opened
	// from, mapped to an encoding the file window can decode; empty is local
	// or unknown. It seeds the first decode until the user picks one.
	hostEncoding string
	// openingStatus is the panel status shown while the first read is on its
	// way: the window opens only once the file has arrived.
	openingStatus string
	ui            fileDocumentUI
	markdown      fileMarkdownState
	comparison    fileComparison
}

func (state *State) postFileEvent(event fileDocumentEvent) {
	m := &state.fileWindows
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.events = append(m.events, event)
	m.mu.Unlock()
	// A comparison's debounce timer posts from its own goroutine, possibly
	// into a state that was made without a redraw callback.
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// fileDocumentContainer names the container a view shows, empty for the host.
func (state *State) fileDocumentContainer(view *sftpView, session *Session) (string, string) {
	if view == nil || !view.container {
		return "", ""
	}
	if view.paneTab != nil && view.paneTab.container != nil {
		return view.paneTab.container.id, view.paneTab.container.name
	}
	if session != nil && session.files == view && session.filesContainer != nil {
		return session.filesContainer.id, session.filesContainer.name
	}
	return view.transferServer, view.transferServer
}

// beginDocumentOpen reuses an existing tab even after the limit is lowered.
// Files (including pending reads) and notes share the same budget in both windows.
func (state *State) beginDocumentOpen(key string, origin *sftpWindow) bool {
	m := &state.fileWindows
	if existing := m.documents[key]; existing != nil {
		if existing.inMainTab {
			state.activateDocumentTab(existing.tabID)
		} else {
			m.activate(key)
		}
		return false
	}
	limit := normalizeEditorTabLimit(state.editorTabLimit)
	if len(m.documents) >= limit {
		msg := state.messages.FileWindow
		state.fileOpenNotice(origin, msg.CannotOpen, fmt.Sprintf(msg.TooManyFmt, limit), components.ToastWarning)
		return false
	}
	if m.documents == nil {
		m.documents = make(map[string]*fileDocument)
	}
	return true
}

func (state *State) openFileWindow(view *sftpView, location string, local bool) {
	if state.options.OpenContentWindow == nil && state.terminalOnly {
		return
	}
	var session *Session
	for i := range state.sessions {
		if state.sessions[i].files == view {
			session = &state.sessions[i]
			break
		}
	}
	if view.paneTab != nil {
		session = &view.paneTab.session
	}
	if session == nil {
		return
	}
	limit := filePreviewBytes(state.filePreviewMB)
	if entry, ok := state.selectedSFTPEntry(view); ok && entry.Size > int64(limit) {
		state.fileOpenNotice(view.detached, state.messages.FileWindow.CannotOpen, previewLimitMessage(state.messages, state.filePreviewMB), components.ToastWarning)
		return
	}
	key := fmt.Sprintf("%d:%t:%s", session.ID, local, location)
	if view.paneTab != nil {
		key = fmt.Sprintf("tab:%d:%t:%s", view.paneTab.id, local, location)
	}
	containerID, containerName := state.fileDocumentContainer(view, session)
	if containerID != "" {
		key = "container:" + containerID + ":" + key
	}
	if !state.beginDocumentOpen(key, view.detached) {
		return
	}
	name := view.displayFilename(path.Base(location))
	source := session.Title
	if session.Address != "" && session.Address != session.Title {
		source += " (" + session.Address + ")"
	}
	if containerName != "" {
		source += " / " + containerName
	}
	if local {
		name = filepath.Base(location)
		source = state.messages.FileWindow.Local
	}
	d := &fileDocument{owner: state, cacheKey: key, location: location, name: name, source: source, local: local, view: view, previewMB: state.filePreviewMB, status: &state.messages.FileWindow.Loading}
	if !local {
		d.hostEncoding = fileEncodingForHost(session.host.Encoding)
	}
	d.origin = view.detached
	d.originTab = view.paneTab
	state.fileWindows.documents[key] = d
	state.fileWindows.pending = key
	if local {
		d.beginOpening()
		go func() {
			data, err := readLocalDocument(location, d.previewLimitBytes())
			event := decodeFileEvent(d, data, err)
			state.postFileEvent(event)
		}()
		return
	}
	if session.conn == nil || view.openFiles == nil {
		delete(state.fileWindows.documents, key)
		state.fileOpenNotice(view.detached, state.messages.FileWindow.CannotOpen, state.messages.SFTPUnavailable, components.ToastError)
		return
	}
	d.openRemoteWorker(view.acquireFiles())
	if !d.worker.OpenDocument(location, d.previewLimitBytes()) {
		delete(state.fileWindows.documents, key)
		d.worker.Close()
		state.fileOpenNotice(view.detached, state.messages.FileWindow.CannotOpen, state.messages.SFTPUnavailable, components.ToastError)
		return
	}
	d.beginOpening()
}

// beginOpening tells the panel the file is being read, as opening it in an
// external editor does.
func (d *fileDocument) beginOpening() {
	d.openingStatus = fmt.Sprintf(d.owner.messages.SFTPEditOpeningFmt, d.name)
	d.view.status = sftpStatus{text: d.openingStatus}
	d.view.errorText = ""
}

// endOpening takes that status away once the read has answered, unless the
// panel has said something else since.
func (d *fileDocument) endOpening() {
	if d.openingStatus != "" && d.view != nil && d.view.status.text == d.openingStatus {
		d.view.status = sftpStatus{}
	}
	d.openingStatus = ""
}

// sftpOpeningDocument reports whether a file view is still reading a file it
// asked the file window to open.
func (state *State) sftpOpeningDocument(view *sftpView) bool {
	for _, d := range state.fileWindows.documents {
		if d.view == view && d.openingStatus != "" && !d.closed {
			return true
		}
	}
	return false
}

// cancelSFTPDocumentOpen stops the reads a file view started for the file
// window; nothing opens when they would have answered.
func (state *State) cancelSFTPDocumentOpen(view *sftpView) {
	for _, d := range state.fileWindows.documents {
		if d.view == view && d.openingStatus != "" && !d.closed {
			state.fileWindows.forgetDocument(d)
		}
	}
}

func (d *fileDocument) openRemoteWorker(open func() (sftpclient.Remote, error)) {
	worker := sftpclient.NewWorker(open, func() {})
	d.worker = worker
	go func() {
		for result := range worker.Results() {
			if result.Operation == sftpclient.OperationOpenDocument {
				event := decodeFileEvent(d, result.Data, result.Err)
				event.worker = worker
				event.endpointID = result.EndpointIdentity
				event.clientEpoch = result.ClientEpoch
				d.owner.postFileEvent(event)
			}
			if result.Operation == sftpclient.OperationSaveDocument {
				d.owner.postFileEvent(fileDocumentEvent{document: d, worker: worker, data: result.Data, err: result.Err, endpointID: result.EndpointIdentity, clientEpoch: result.ClientEpoch, saved: true})
			}
			if result.Operation == sftpclient.OperationReadDocument {
				d.owner.postFileEvent(fileDocumentEvent{document: d, worker: worker, data: result.Data, err: result.Err, endpointID: result.EndpointIdentity, clientEpoch: result.ClientEpoch, compared: true})
			}
		}
	}()
}

// resetDocumentWorker points document at the worker open makes, and stops it
// waiting for answers the old worker will not give: the old worker's events are
// dropped, so a read it owed is asked of the new one, and a close the user asked
// for while it was busy goes on.
func (state *State) resetDocumentWorker(document *fileDocument, open func() (sftpclient.Remote, error)) {
	wasBusy := document.busy
	if document.worker != nil {
		document.worker.Close()
	}
	document.openRemoteWorker(open)
	document.busy = false
	document.saveInFlight = false
	document.comparison.loading = false
	// A comparison upload the old worker was writing will not report back, so the
	// comparison stops saying it is saving; its upload can be asked for again.
	document.comparison.saving = false
	if !document.ready {
		document.reload()
	} else if wasBusy {
		document.status = nil
	}
	if wasBusy {
		document.resumePendingClose()
	}
}

func (state *State) forgetSFTPDocumentAccess(view *sftpView) {
	message := state.messages.SFTPUnavailable
	for _, document := range state.fileWindows.documents {
		if document.view == view && !document.local && !document.closed && document.worker != nil {
			state.resetDocumentWorker(document, func() (sftpclient.Remote, error) { return nil, errors.New(message) })
		}
	}
}

func decodeFileEvent(document *fileDocument, data []byte, err error) fileDocumentEvent {
	event := fileDocumentEvent{document: document, data: data, err: err}
	if err != nil {
		return event
	}
	event.image, event.err = filecontent.DecodeImage(data, document.name)
	if event.err != nil || event.image != nil {
		return event
	}
	if filecontent.KnownBinary(data) {
		event.err = filecontent.ErrBinary
		return event
	}
	switch strings.ToLower(filepath.Ext(document.name)) {
	case ".bin", ".exe", ".dll", ".zip", ".gz", ".7z", ".pdf", ".db", ".sqlite", ".tar", ".rar", ".so", ".dylib", ".jar", ".mp3", ".mp4":
		event.err = filecontent.ErrBinary
		return event
	}
	event.decoded, event.err = filecontent.Decode(data, "", document.previewLimitBytes())
	if errors.Is(event.err, filecontent.ErrChooseEncoding) && document.hostEncoding != "" {
		// The host's remote charset is a better guess than asking the user:
		// a GBK host's files are in GBK. A decode that still fails keeps the
		// original error, so the manual choice is offered as before.
		if decoded, err := filecontent.Decode(data, document.hostEncoding, document.previewLimitBytes()); err == nil {
			event.decoded, event.err = decoded, nil
		}
	}
	return event
}

// fileEncodingForHost maps a host's remote charset to an encoding the file
// window can decode. GB2312 shares GBK's codec; UTF-8 is automatic already.
// A charset the file window cannot decode returns "", leaving its files to the
// automatic detection and the manual choice.
func fileEncodingForHost(name string) string {
	if name == "" || name == "UTF-8" {
		return ""
	}
	if name == "GB2312" {
		return "GBK"
	}
	for _, candidate := range filecontent.Encodings {
		if candidate == name {
			return name
		}
	}
	return ""
}

func (state *State) pumpFileWindows() {
	defer state.releaseClosedSFTPConnections()
	m := &state.fileWindows
	m.mu.Lock()
	events := m.events
	m.events = nil
	m.mu.Unlock()
	for _, event := range events {
		d := event.document
		if state.closed || d.closed {
			continue
		}
		if event.worker != nil && event.worker != d.worker {
			// The answer belongs to a worker the document no longer uses, as one
			// a container view left behind when it was reopened. Applying it would
			// report an old connection's result over the live one.
			continue
		}
		if event.saved || event.reinterpret || event.compared || event.diffTick || event.diffReady {
			d.apply(event)
			d.invalidateWindows()
			continue
		}
		d.endOpening()
		// Reload keeps an explicitly selected BOM-less encoding: the encoding
		// the file was last decoded with, not an unsaved save choice. A
		// server-side BOM is authoritative; undecodable replacement bytes
		// require a new choice.
		if (d.window != nil || d.inMainTab) && d.image == nil && event.image == nil && d.sourceFormat.Encoding != "" && !event.decoded.Format.BOM && (event.err == nil || errors.Is(event.err, filecontent.ErrChooseEncoding)) {
			event.decoded, event.err = filecontent.Decode(event.data, d.sourceFormat.Encoding, d.previewLimitBytes())
			if errors.Is(event.err, filecontent.ErrEncoding) {
				event.err = filecontent.ErrChooseEncoding
			}
		}
		if event.err != nil && !errors.Is(event.err, filecontent.ErrChooseEncoding) {
			if d.window != nil || d.inMainTab {
				failedClose := d.closeAfter
				d.busy = false
				d.closeAfter = false
				d.afterClosed = nil
				if failedClose {
					d.cancelFailedClose()
				}
				if errors.Is(event.err, sftpclient.ErrEndpointChanged) {
					d.markEndpointStale()
					d.notices.showLabel(d.name, &d.owner.messages.FileWindow.EndpointStale, components.ToastError)
					return
				}
				d.problem = d.fileProblem(event.err)
				d.notices.show(d.name, d.problem, components.ToastError)
				d.invalidateWindows()
				continue
			}
			state.fileOpenNotice(d.origin, state.messages.FileWindow.CannotOpen, d.name+": "+d.fileProblem(event.err), components.ToastWarning)
			delete(m.documents, d.cacheKey)
			d.closed = true
			if d.worker != nil {
				d.worker.Close()
			}
			continue
		}
		rev := sftpclient.NewRevision(event.data, event.endpointID)
		rev.Epoch = event.clientEpoch
		d.raw, d.revision, d.image = event.data, rev, event.image
		d.endpointID = event.endpointID
		d.clientEpoch = event.clientEpoch
		d.setText(event.decoded, event.err)
		if !d.inMainTab && !m.hasTab(d) {
			if !state.moduleDefaultDetached(moduleDocuments) && !state.terminalOnly {
				state.openDocumentInMainTab(d)
			} else if err := m.present(d); err != nil {
				state.fileOpenNotice(d.origin, state.messages.FileWindow.CannotOpen, err.Error(), components.ToastError)
				m.forgetDocument(d)
				continue
			}
		} else {
			d.invalidateWindows()
		}
		if d.closeAfter {
			d.closeAfter = false
			allow := d.allowClose
			d.allowClose = nil
			if allow == nil {
				if d.inMainTab {
					allow = func() { d.owner.removeDocumentTab(d) }
				} else if d.window != nil {
					allow = d.window.Close
				}
			}
			d.requestClose(allow)
		}
	}
}

// previewLimitMB is the size this document was opened under. A document built
// without one (a note window or a test) uses the default.
func (d *fileDocument) previewLimitMB() int {
	return normalizeFilePreviewMB(d.previewMB)
}

// previewLimitBytes is previewLimitMB in the bytes the reads enforce.
func (d *fileDocument) previewLimitBytes() int {
	return filePreviewBytes(d.previewMB)
}

func (d *fileDocument) fileProblem(err error) string {
	m := d.owner.messages.FileWindow
	switch {
	case errors.Is(err, sftpclient.ErrPreviewFileTooLarge), errors.Is(err, filecontent.ErrTooLarge):
		return previewLimitMessage(d.owner.messages, d.previewLimitMB())
	case errors.Is(err, filecontent.ErrImageTooLarge):
		return m.ImageTooLarge
	case errors.Is(err, filecontent.ErrBinary), errors.Is(err, filecontent.ErrUnsupportedImage), errors.Is(err, sftpclient.ErrNotRegularFile):
		return m.Unsupported
	case errors.Is(err, filecontent.ErrControlCharacter):
		return m.ControlCharacters
	case errors.Is(err, sftpclient.ErrEndpointChanged):
		return m.EndpointStale
	case errors.Is(err, sftpclient.ErrRemoteChanged):
		if d.local {
			return m.LocalChanged
		}
		return m.RemoteChanged
	case errors.Is(err, filecontent.ErrChooseEncoding):
		return m.ChooseEncoding
	case errors.Is(err, filecontent.ErrEncoding):
		return m.EncodingDecode
	default:
		return err.Error()
	}
}

func (d *fileDocument) clearEditProblem() {
	d.problem = ""
	d.comparison.limitRejected = false
}

func (d *fileDocument) setText(decoded filecontent.Text, err error) {
	d.resetMarkdown()
	d.busy = false
	d.clearEditProblem()
	d.ready = err == nil
	d.ui.promptEncoding = errors.Is(err, filecontent.ErrChooseEncoding)
	if d.ui.promptEncoding {
		d.format = filecontent.Format{}
		d.sourceFormat = filecontent.Format{}
		d.formatDirty = false
		d.original = ""
		d.editor = text.Editor{}
		d.ui.code = components.CodeEditor{}
		d.status = &d.owner.messages.FileWindow.ChooseEncoding
		return
	}
	if err != nil {
		d.problem = d.fileProblem(err)
		return
	}
	d.format, d.sourceFormat, d.original = cloneFileFormat(decoded.Format), cloneFileFormat(decoded.Format), decoded.Value
	d.formatDirty = false
	d.loadEditor(decoded.Value)
	d.status = &d.owner.messages.FileWindow.Ready
	if d.image != nil {
		d.status = &d.owner.messages.FileWindow.ReadOnly
	}
}

func (d *fileDocument) dirty() bool {
	return d.note == nil && d.image == nil && d.ready && (d.editor.String() != d.original || d.formatDirty)
}

func (d *fileDocument) markEndpointStale() {
	if d == nil || d.local || d.closed || d.endpointStale {
		return
	}
	d.endpointStale = true
	d.ui.saveMenuOpen = false
	if d.confirm == "save" || d.confirm == "reload" || d.confirm == "conflict" {
		d.confirm = ""
		d.confirmCloseAfter = false
	}
	if d.worker != nil {
		d.worker.Close()
		d.worker = nil
	}
	if d.comparison.active {
		d.resetComparison()
	}
	d.status = &d.owner.messages.FileWindow.EndpointStale
	d.clearEditProblem()
	d.endpointWarning = true
	d.notices.showLabel(d.name, d.status, components.ToastWarning)
	d.invalidateWindows()
}

func (d *fileDocument) saveAs(closeAfter bool) {
	if d.busy || !d.ready {
		return
	}
	m := d.owner.messages.FileWindow
	var data []byte
	if d.image != nil {
		data = d.raw
	} else {
		var err error
		data, err = filecontent.Encode(d.editor.String(), d.format, d.previewLimitBytes())
		if err != nil {
			d.problem = fmt.Sprintf(m.EncodingLoss, d.format.Encoding)
			if !errors.Is(err, filecontent.ErrEncoding) {
				d.problem = d.fileProblem(err)
			}
			d.notices.show(d.name, d.problem, components.ToastError)
			d.invalidateWindows()
			return
		}
	}
	chosen, err := d.owner.options.SaveFile(app.SaveFileOptions{
		Title:         m.SaveAs,
		SuggestedName: d.name,
	})
	if errors.Is(err, app.ErrCanceled) || (err == nil && chosen == "") {
		return
	}
	if err != nil {
		d.notices.show(d.name, d.owner.messages.ActionFeedback.FilePickerFailed, components.ToastError)
		d.invalidateWindows()
		return
	}
	if err := writePrivateAtomic(chosen, data); err != nil {
		d.notices.show(d.name, d.fileProblem(err), components.ToastError)
		d.invalidateWindows()
		return
	}
	d.confirm = ""
	d.confirmCloseAfter = false
	d.clearEditProblem()
	d.endpointWarning = false
	d.notices.show(d.name, fmt.Sprintf(m.SavedAsFmt, chosen), components.ToastSuccess)
	if closeAfter {
		d.closeAllowed()
		return
	}
	d.invalidateWindows()
}

func (d *fileDocument) requestSave(closeAfter bool) {
	if d.note != nil || d.busy || !d.ready || d.image != nil {
		return
	}
	if d.endpointStale {
		d.notices.showLabel(d.name, &d.owner.messages.FileWindow.EndpointStale, components.ToastWarning)
		d.invalidateWindows()
		return
	}
	if !d.local && d.view != nil && d.view.reverifyPending {
		return
	}
	d.ui.saveMenuOpen = false
	if d.comparison.active {
		if closeAfter {
			d.closeAfter = true
		}
		if d.comparison.window != nil {
			d.comparison.window.Show()
		}
		return
	}
	if !d.dirty() {
		if closeAfter {
			d.closeAllowed()
		}
		return
	}
	if d.local {
		d.saveDirect(closeAfter)
		return
	}
	d.confirm = "save"
	d.confirmCloseAfter = closeAfter
	if d.window != nil {
		d.window.Invalidate()
	}
}

func (d *fileDocument) saveDirect(closeAfter bool) {
	if d.busy || !d.ready || d.image != nil {
		return
	}
	if d.endpointStale {
		d.notices.showLabel(d.name, &d.owner.messages.FileWindow.EndpointStale, components.ToastWarning)
		d.invalidateWindows()
		return
	}
	if !d.local && (d.worker == nil || (d.view != nil && d.view.reverifyPending)) {
		return
	}
	if d.comparison.active {
		if closeAfter {
			d.closeAfter = true
		}
		if d.comparison.window != nil {
			d.comparison.window.Show()
		}
		return
	}
	if !d.dirty() {
		if closeAfter {
			d.closeAllowed()
		}
		return
	}
	data, err := filecontent.Encode(d.editor.String(), d.format, d.previewLimitBytes())
	if err != nil {
		d.afterClosed = nil
		if closeAfter {
			d.cancelFailedClose()
		}
		d.problem = fmt.Sprintf(d.owner.messages.FileWindow.EncodingLoss, d.format.Encoding)
		if !errors.Is(err, filecontent.ErrEncoding) {
			d.problem = d.fileProblem(err)
		}
		d.notices.show(d.name, d.problem, components.ToastError)
		return
	}
	d.pending = d.editor.String()
	d.pendingFormat = d.format
	d.busy = true
	d.saveInFlight = true
	d.closeAfter = closeAfter
	d.status = &d.owner.messages.FileWindow.Saving
	d.clearEditProblem()
	d.confirm = ""
	d.confirmCloseAfter = false
	if d.local {
		revision, location := d.revision, d.location
		go func() {
			err := saveLocalDocument(location, data, revision)
			d.owner.postFileEvent(fileDocumentEvent{document: d, data: data, err: err, saved: true})
		}()
	} else if !d.worker.SaveDocument(d.location, data, d.revision, d.previewLimitBytes()) {
		d.busy = false
		d.saveInFlight = false
		d.closeAfter = false
		d.afterClosed = nil
		d.cancelFailedClose()
		d.problem = d.owner.messages.SFTPUnavailable
		d.notices.show(d.name, d.problem, components.ToastError)
	}
	d.invalidateWindows()
}

func (d *fileDocument) apply(event fileDocumentEvent) {
	if event.compared {
		d.applyComparisonRead(event)
		return
	}
	if event.diffTick {
		d.startDiff(event.diffGeneration)
		return
	}
	if event.diffReady {
		d.finishDiff(event)
		return
	}
	d.busy = false
	d.saveInFlight = false
	if event.err != nil {
		failedClose := d.closeAfter
		d.closeAfter = false
		d.afterClosed = nil
		if failedClose {
			d.cancelFailedClose()
		}
		if errors.Is(event.err, sftpclient.ErrEndpointChanged) {
			d.markEndpointStale()
			d.notices.showLabel(d.name, &d.owner.messages.FileWindow.EndpointStale, components.ToastError)
			d.owner.notifyInactiveDocumentNotice(d, d.name, d.owner.messages.FileWindow.EndpointStale)
			return
		}
		if errors.Is(event.err, sftpclient.ErrRemoteChanged) {
			d.owner.notifyInactiveDocumentNotice(d, d.name, d.fileProblem(event.err))
			if d.comparison.saving {
				d.comparison.saving = false
				d.comparison.conflict = true
				d.status = &d.owner.messages.FileWindow.CompareConflict
				d.problem = *d.status
			} else {
				// Keep the editor's text and let the conflict dialog be the only
				// explanation; nothing was written to the server or local file.
				d.clearEditProblem()
				d.confirm = "conflict"
				if d.window != nil {
					d.window.Invalidate()
				}
			}
			return
		}
		d.problem = d.fileProblem(event.err)
		d.notices.show(d.name, d.problem, components.ToastError)
		d.owner.notifyInactiveDocumentNotice(d, d.name, d.problem)
		if d.comparison.saving {
			d.comparison.saving = false
			d.status = &d.owner.messages.FileWindow.CompareReady
		}
		return
	}
	if event.reinterpret {
		d.setText(event.decoded, nil)
		if d.closeAfter {
			d.closeAfter = false
			d.closeAllowed()
		}
		return
	}
	if event.endpointID != "" || event.clientEpoch != 0 {
		d.endpointID = event.endpointID
		d.clientEpoch = event.clientEpoch
	}
	rev := sftpclient.NewRevision(event.data, d.endpointID)
	rev.Epoch = d.clientEpoch
	d.raw, d.revision = event.data, rev
	// The saved bytes are decoded in the encoding the save wrote them in,
	// which for a comparison save may be the server copy's format.
	format := d.pendingFormat
	if format.Encoding == "" {
		format = d.format
	}
	decoded, err := filecontent.Decode(d.raw, format.Encoding, d.previewLimitBytes())
	if err != nil {
		d.problem = d.fileProblem(err)
		return
	}
	d.pendingFormat = filecontent.Format{}
	d.format, d.sourceFormat, d.original = cloneFileFormat(decoded.Format), cloneFileFormat(decoded.Format), d.pending
	d.formatDirty = false
	d.status = &d.owner.messages.FileWindow.Saved
	d.problem = ""
	d.notices.showLabel(d.name, d.status, components.ToastSuccess)
	d.owner.notifyInactiveDocumentNotice(d, d.name, *d.status)
	d.stopComparison()
	if !d.local {
		d.owner.refreshSFTPAfterRemoteSave(d.view, d.location)
	}
	if d.closeAfter {
		d.closeAllowed()
	}
}

// reload starts a fresh read of the local or server file. It reports whether
// the read started; a caller showing a confirmation keeps it open otherwise.
// A comparison is of the text as the server held it when it was read, so
// neither a reload nor a new encoding, which would replace the editor under
// it, is offered while one is open.
func (d *fileDocument) reload() bool {
	if d.busy || d.comparison.active || d.endpointStale || (!d.local && (d.worker == nil || (d.view != nil && d.view.reverifyPending))) {
		return false
	}
	d.busy = true
	d.status = &d.owner.messages.FileWindow.Loading
	d.clearEditProblem()
	if d.local {
		d.confirm = ""
		go func() {
			data, err := readLocalDocument(d.location, d.previewLimitBytes())
			d.owner.postFileEvent(decodeFileEvent(d, data, err))
		}()
		return true
	}
	if !d.worker.OpenDocument(d.location, d.previewLimitBytes()) {
		d.busy = false
		d.closeAfter = false
		d.afterClosed = nil
		d.cancelFailedClose()
		d.problem = d.owner.messages.SFTPUnavailable
		d.notices.show(d.name, d.problem, components.ToastError)
		return false
	}
	d.confirm = ""
	return true
}

func (d *fileDocument) cancelFailedClose() {
	d.closeAfter = false
	d.allowClose = nil
	cancel := d.closeCanceled
	d.closeCanceled = nil
	if cancel != nil {
		cancel()
	}
}

func (d *fileDocument) chooseEncoding(name string) {
	if d.busy || d.comparison.active {
		return
	}
	if !d.ready {
		// The bytes never decoded, so the pick is the encoding they are read
		// with; there is no text to keep yet.
		d.busy = true
		raw := d.raw
		go func() {
			decoded, err := filecontent.Decode(raw, name, d.previewLimitBytes())
			d.owner.postFileEvent(fileDocumentEvent{document: d, decoded: decoded, err: err, reinterpret: true})
		}()
		return
	}
	// A decoded document keeps its text: the pick is the encoding the next
	// save writes, never a reinterpretation that would garble the text.
	d.convertEncoding(name)
}

// convertEncoding changes the encoding the document saves in without touching
// its text. The BOM flag follows the source format: converting back to it
// restores the original BOM, and an encoding that has no byte order mark drops
// the flag, as Encode refuses a BOM it cannot write.
func (d *fileDocument) convertEncoding(name string) {
	if name == "" || name == "Auto" {
		name = "UTF-8"
	}
	if d.format.Encoding == name {
		return
	}
	d.format.Encoding = name
	hasBOM := d.format.BOM
	if d.sourceFormat.Encoding == name && d.sourceFormat.BOM {
		hasBOM = true
	}
	if hasBOM && !filecontent.SupportsBOM(name) {
		hasBOM = false
	}
	d.format.BOM = hasBOM
	d.syncFormatDirty()
	d.invalidateWindows()
}

// chooseLineEnding changes the line endings the document saves with: every
// break the text already has takes the picked ending, and new lines follow the
// format's default.
func (d *fileDocument) chooseLineEnding(ending string) {
	if d.busy || !d.ready || d.comparison.active {
		return
	}
	if ending != "\n" && ending != "\r\n" && ending != "\r" {
		return
	}
	if d.lineEndingState() == ending {
		return
	}
	d.format.LineEnding = ending
	breaks := strings.Count(d.editor.String(), "\n")
	d.format.Breaks = make([]string, breaks)
	for i := range d.format.Breaks {
		d.format.Breaks[i] = ending
	}
	d.syncFormatDirty()
	d.invalidateWindows()
}

// lineEndingState is the ending every break of the text shares, or "" when
// the breaks are mixed. A document without breaks reports its format's
// default ending.
func (d *fileDocument) lineEndingState() string {
	breaks := d.format.Breaks
	if len(breaks) == 0 {
		return d.format.LineEnding
	}
	for _, b := range breaks[1:] {
		if b != breaks[0] {
			return ""
		}
	}
	return breaks[0]
}

// syncFormatDirty recomputes formatDirty from the save format against the
// source format, so picking the original encoding and line ending again leaves
// nothing to save. The per-line breaks are compared as they are, so a mixed
// source the user left alone still counts as unchanged.
func (d *fileDocument) syncFormatDirty() {
	source := d.sourceFormat
	same := d.format.Encoding == source.Encoding && d.format.BOM == source.BOM &&
		d.format.LineEnding == source.LineEnding && slices.Equal(d.format.Breaks, source.Breaks)
	d.formatDirty = !same
}

// cloneFileFormat copies format so the source and save formats never share the
// per-line break list.
func cloneFileFormat(format filecontent.Format) filecontent.Format {
	format.Breaks = append([]string(nil), format.Breaks...)
	return format
}

func (d *fileDocument) closePending() bool {
	return d != nil && (d.closeAfter || d.confirm == "close" || d.confirmCloseAfter || d.allowClose != nil || d.afterClosed != nil)
}

func (d *fileDocument) requestClose(allow func()) {
	if d.note != nil {
		d.owner.save()
	}
	if d.busy {
		d.allowClose = allow
		d.closeAfter = true
		return
	}
	if d.dirty() {
		d.confirm = "close"
		d.confirmCloseAfter = false
		d.allowClose = allow
		if d.window != nil {
			d.window.Invalidate()
		}
		return
	}
	allow()
}
func (d *fileDocument) closeAllowed() {
	d.closeAfter = false
	d.closeCanceled = nil
	if d.allowClose != nil {
		allow := d.allowClose
		d.allowClose = nil
		allow()
	} else if d.window != nil {
		d.window.Close()
	}
}

func (d *fileDocument) dispose() {
	if d.closed {
		return
	}
	d.closed = true
	d.endOpening()
	if d.note != nil {
		n := &d.note.content
		n.captureNoteSelection()
		if n.owner == n {
			n.body.Unmark()
			n.title.Unmark()
			n.tags.Unmark()
			n.owner = nil
		}
		d.note.content.imageToken++
		if cancel := d.note.content.imageCancel; cancel != nil {
			cancel()
		}
		d.note.content.mermaid.close()
	}
	d.markdown.mermaid.close()

	d.closeCanceled = nil
	d.markdown.selection.EndDrag()
	d.markdown.scrollDragging = false
	d.markdown.scrollHovered = false
	d.stopComparison()
	if d.worker != nil {
		d.worker.Close()
	}
	if d.owner.fileWindows.documents[d.cacheKey] == d {
		delete(d.owner.fileWindows.documents, d.cacheKey)
	}
	if d.originTab != nil {
		d.originTab.releaseConnection()
	}
	if d.afterClosed != nil {
		next := d.afterClosed
		d.afterClosed = nil
		next()
	}
}

func (d *fileDocument) onClosed() {
	d.dispose()
}

// beginComparison opens the compare-and-save window or reports why it cannot.
// It reports whether the request was accepted, so a conflict dialog can stay
// visible when the action could not run.
func (d *fileDocument) beginComparison() bool {
	if d.owner.options.OpenContentWindow == nil {
		return false
	}
	if d.comparison.active {
		if d.comparison.window != nil {
			d.comparison.window.Show()
		}
		return true
	}
	if d.busy || !d.ready || d.image != nil || d.local || d.endpointStale || (d.view != nil && d.view.reverifyPending) {
		return false
	}
	if !fileDiffWithinLimit(d.editor.String()) {
		d.rejectComparisonLimit()
		return true
	}
	if d.worker == nil {
		return false
	}
	d.ui.saveMenuOpen = false
	d.stopComparison()
	d.comparison.ui = fileDocumentUI{}
	d.comparison.loading = true
	d.comparison.pending = false
	d.comparison.conflict = false
	d.comparison.saving = false
	d.comparison.confirm = false
	d.comparison.generation++
	d.busy = true
	d.problem = ""
	d.status = &d.owner.messages.FileWindow.Comparing
	if !d.worker.ReadDocument(d.location) {
		d.busy = false
		d.comparison.loading = false
		d.status = &d.owner.messages.SFTPUnavailable
		d.problem = *d.status
		d.notices.show(d.name, d.problem, components.ToastError)
		d.invalidateWindows()
		d.resumePendingClose()
		return false
	}
	return true
}

func (d *fileDocument) applyComparisonRead(event fileDocumentEvent) {
	d.busy = false
	c := &d.comparison
	c.loading = false
	if c.generation == 0 {
		return
	}
	if event.err != nil {
		if errors.Is(event.err, sftpclient.ErrEndpointChanged) {
			d.markEndpointStale()
			d.notices.showLabel(d.name, &d.owner.messages.FileWindow.EndpointStale, components.ToastError)
			return
		}
		d.problem = d.fileProblem(event.err)
		d.notices.show(d.name, d.problem, components.ToastError)
		if c.active {
			c.conflict = true
			d.status = &d.owner.messages.FileWindow.CompareConflict
		} else {
			d.status = &d.owner.messages.FileWindow.Ready
		}
		d.invalidateWindows()
		d.resumePendingClose()
		return
	}
	decoded, err := filecontent.Decode(event.data, "", d.previewLimitBytes())
	// The server's bytes are decoded with the encoding the file was last read
	// with, not with an unsaved save choice.
	if d.sourceFormat.Encoding != "" && !decoded.Format.BOM && (err == nil || errors.Is(err, filecontent.ErrChooseEncoding)) {
		decoded, err = filecontent.Decode(event.data, d.sourceFormat.Encoding, d.previewLimitBytes())
		if errors.Is(err, filecontent.ErrEncoding) {
			err = filecontent.ErrChooseEncoding
		}
	}
	if err != nil {
		d.problem = d.fileProblem(err)
		d.notices.show(d.name, d.problem, components.ToastError)
		if c.active {
			c.conflict = true
			d.status = &d.owner.messages.FileWindow.CompareConflict
		} else {
			d.status = &d.owner.messages.FileWindow.Ready
		}
		d.invalidateWindows()
		d.resumePendingClose()
		return
	}
	if !fileDiffWithinLimit(decoded.Value) {
		d.rejectComparisonLimit()
		d.resumePendingClose()
		return
	}
	c.active = true
	c.pending = true
	c.conflict = false
	c.oversized = false
	c.baseline, c.format = decoded.Value, decoded.Format
	crev := sftpclient.NewRevision(event.data, event.endpointID)
	crev.Epoch = event.clientEpoch
	c.revision = crev
	c.result = components.CodeDiffResult{Left: strings.Split(c.baseline, "\n")}
	c.computedValue = ""
	c.computedSet = false
	d.problem = ""
	d.status = &d.owner.messages.FileWindow.Comparing
	if err := d.openComparisonWindow(); err != nil {
		d.resetComparison()
		d.status = &d.owner.messages.FileWindow.Ready
		d.problem = err.Error()
		d.notices.show(d.name, d.problem, components.ToastError)
		d.invalidateWindows()
		d.resumePendingClose()
		return
	}
	d.scheduleDiff()
	d.invalidateWindows()
	d.resumePendingClose()
}

func fileDiffWithinLimit(value string) bool {
	lines := strings.Count(value, "\n")
	if lines == 0 || !strings.HasSuffix(value, "\n") {
		lines++
	}
	return len(value) <= fileDiffMaxBytes && lines <= fileDiffMaxLines
}

func (d *fileDocument) rejectComparisonLimit() {
	d.status = &d.owner.messages.FileWindow.Ready
	if d.comparison.active {
		d.problem = d.owner.messages.FileWindow.CompareLimit
		d.notices.show(d.name, d.problem, components.ToastWarning)
	} else {
		d.comparison.limitRejected = true
		d.notices.showLabel(d.name, &d.owner.messages.FileWindow.CompareLimit, components.ToastWarning)
	}
	d.invalidateWindows()
}

func (d *fileDocument) openComparisonWindow() error {
	if d.comparison.window != nil {
		d.comparison.window.Show()
		return nil
	}
	window, err := d.owner.options.OpenContentWindow(d.comparisonConfig(), nil)
	if err != nil {
		return err
	}
	d.comparison.window = window
	return nil
}

func (d *fileDocument) comparisonConfig() app.Config {
	base := app.Config{
		Title: fmt.Sprintf(d.owner.messages.FileWindow.CompareWindowTitle, d.name),
		Icon:  d.owner.WindowIcon(), Width: 1120, Height: 720, MinWidth: fileWindowMinWidth, MinHeight: fileWindowMinHeight, WindowMode: app.WindowCustomTitlebar, TitlebarHeight: standaloneTitlebarHeight, WindowControls: d.owner.WindowControlsStyle, ClearColor: windowClearColor(d.owner.Theme().Background), WindowBorderColor: d.owner.WindowBorderColor, Tree: Tree(),
		Paint: d.paintComparison, TextInput: d.comparisonTextInput, OnPointer: d.comparisonPointer,
		OnKey: d.comparisonKey, OnShortcut: d.comparisonShortcut, OnScroll: d.comparisonScroll,
		OnCloseRequest: d.requestComparisonClose, OnClosed: d.onComparisonClosed,
	}
	config := desktop.Configure(d.comparisonPage(), base)
	config.Paint = base.Paint
	return config
}

func (d *fileDocument) requestComparisonClose(allow func()) {
	if d.comparison.confirm {
		d.comparison.confirm = false
		d.comparison.ui.tooltip = components.HoverTooltip{}
		d.invalidateWindows()
		return
	}
	if d.busy || d.comparison.saving {
		return
	}
	d.resetComparison()
	d.status = &d.owner.messages.FileWindow.Ready
	d.problem = ""
	d.closeAfter = false
	d.allowClose = nil
	d.invalidateWindows()
	allow()
}

func (d *fileDocument) onComparisonClosed() {
	if d.comparison.window == nil {
		return
	}
	d.resetComparison()
	d.closeAfter = false
	d.allowClose = nil
	d.invalidateWindows()
}

func (d *fileDocument) isActive() bool {
	if d == nil || d.closed || d.owner == nil {
		return false
	}
	if d.inMainTab {
		return d.owner.activeDocumentTabWindow() == d
	}
	return d.owner.fileWindows.activeDocument() == d
}

func (d *fileDocument) invalidateWindows() {
	if d.window != nil {
		d.window.Invalidate()
	}
	if d.inMainTab && d.owner != nil && d.owner.options.Invalidate != nil {
		d.owner.options.Invalidate()
	}
	if d.comparison.window != nil {
		d.comparison.window.Invalidate()
	}
}

func (d *fileDocument) scheduleDiff() {
	c := &d.comparison
	if !c.active || c.loading || c.conflict {
		return
	}
	value := d.editor.String()
	if !fileDiffWithinLimit(value) {
		if c.timer != nil {
			c.timer.Stop()
			c.timer = nil
		}
		c.generation++
		c.pending = false
		if !c.oversized {
			d.notices.show(d.name, d.owner.messages.FileWindow.CompareLimit, components.ToastWarning)
		}
		c.oversized = true
		d.invalidateWindows()
		return
	}
	c.oversized = false
	if c.computedSet && value == c.computedValue {
		if c.timer != nil {
			c.timer.Stop()
			c.timer = nil
		}
		c.generation++
		c.pending = false
		d.invalidateWindows()
		return
	}
	if c.timer != nil {
		c.timer.Stop()
	}
	c.generation++
	generation := c.generation
	c.pending = true
	c.timer = time.AfterFunc(fileDiffDebounce, func() {
		d.owner.postFileEvent(fileDocumentEvent{document: d, diffTick: true, diffGeneration: generation})
	})
	d.invalidateWindows()
}

func (d *fileDocument) startDiff(generation uint64) {
	c := &d.comparison
	if !c.active || c.loading || c.conflict || generation != c.generation {
		return
	}
	c.timer = nil
	left, right := c.baseline, d.editor.String()
	if !fileDiffWithinLimit(right) {
		c.oversized = true
		c.pending = false
		d.invalidateWindows()
		return
	}
	go func() {
		result := components.DiffCodeLines(left, right)
		d.owner.postFileEvent(fileDocumentEvent{
			document: d, diff: result, diffRight: right, diffReady: true, diffGeneration: generation,
		})
	}()
}

func (d *fileDocument) finishDiff(event fileDocumentEvent) {
	c := &d.comparison
	if !c.active || c.loading || c.conflict || event.diffGeneration != c.generation {
		return
	}
	c.result = event.diff
	c.computedValue = event.diffRight
	c.computedSet = true
	c.pending = false
	c.timer = nil
	d.status = &d.owner.messages.FileWindow.CompareReady
	d.invalidateWindows()
}

func (d *fileDocument) stopComparison() {
	window := d.comparison.window
	d.resetComparison()
	if window != nil {
		window.Close()
	}
}

func (d *fileDocument) resetComparison() {
	c := &d.comparison
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.generation++
	c.active = false
	c.loading = false
	c.pending = false
	c.conflict = false
	c.saving = false
	c.confirm = false
	c.oversized = false
	c.limitRejected = false
	c.baseline, c.format = "", filecontent.Format{}
	c.revision = sftpclient.Revision{}
	c.result = components.CodeDiffResult{}
	c.computedValue = ""
	c.computedSet = false
	c.window = nil
}

func (d *fileDocument) resumePendingClose() {
	if !d.closeAfter || d.busy || d.comparison.saving {
		return
	}
	d.closeAfter = false
	allow := d.allowClose
	d.allowClose = nil
	if allow == nil && d.window != nil {
		allow = d.window.Close
	}
	if allow != nil {
		d.requestClose(allow)
	}
}

func (d *fileDocument) cancelComparison() {
	if d.busy || d.comparison.confirm {
		return
	}
	d.stopComparison()
	d.problem = ""
	d.status = &d.owner.messages.FileWindow.Ready
	d.closeAfter = false
	d.allowClose = nil
}

func (d *fileDocument) confirmComparisonUpload() {
	if !d.canUploadComparison() {
		return
	}
	d.comparison.confirm = true
	d.invalidateWindows()
}

func (d *fileDocument) canUploadComparison() bool {
	if d.endpointStale || (!d.local && (d.worker == nil || (d.view != nil && d.view.reverifyPending))) {
		return false
	}
	c := d.comparison
	return c.active && !c.loading && !c.pending && !c.conflict && !c.oversized && !c.saving &&
		c.result.Stats.Added+c.result.Stats.Removed > 0
}

// uploadFormat is the format a comparison upload writes: the picked format
// when the user changed the encoding or line endings locally, else the server
// copy's latest format.
func (d *fileDocument) uploadFormat() filecontent.Format {
	if d.formatDirty {
		return d.format
	}
	return d.comparison.format
}

func (d *fileDocument) uploadComparison() {
	if d.busy || !d.canUploadComparison() {
		return
	}
	// The server copy's format is kept unless the user picked an encoding or
	// line ending locally; then the picked format is what the upload writes.
	format := d.uploadFormat()
	data, err := filecontent.Encode(d.editor.String(), format, d.previewLimitBytes())
	if err != nil {
		d.problem = fmt.Sprintf(d.owner.messages.FileWindow.EncodingLoss, format.Encoding)
		if !errors.Is(err, filecontent.ErrEncoding) {
			d.problem = d.fileProblem(err)
		}
		d.notices.show(d.name, d.problem, components.ToastError)
		return
	}
	d.comparison.confirm = false
	d.pending = d.editor.String()
	d.pendingFormat = format
	d.busy = true
	d.comparison.saving = true
	d.status = &d.owner.messages.FileWindow.Uploading
	d.problem = ""
	if !d.worker.SaveDocument(d.location, data, d.comparison.revision, d.previewLimitBytes()) {
		d.busy = false
		d.comparison.saving = false
		d.problem = d.owner.messages.SFTPUnavailable
		d.notices.show(d.name, d.problem, components.ToastError)
	}
	d.invalidateWindows()
}

func (state *State) closeFileWindows() {
	m := &state.fileWindows
	m.mu.Lock()
	m.closed = true
	m.events = nil
	m.mu.Unlock()
	state.documentTabs = nil
	state.activeDocumentTab = 0
	m.forceClose()
}

// ConfirmDocumentClose serializes dirty-document confirmation before closing a
// source window or quitting. Cancel leaves the application and edits alive.
func (state *State) ConfirmDocumentClose(allow func()) bool {
	if state.appAccessBlocked() {
		dirty := state.hasUnsavedNotes()
		for _, d := range state.fileWindows.documents {
			if d != nil && (d.dirty() || d.busy) {
				dirty = true
				break
			}
		}
		if !dirty {
			return false
		}
		state.lockUI.error = state.messages.AppLock.UnlockToReview
		if state.options.Raise != nil {
			state.options.Raise()
		}
		state.afterProfileUnlock = func() {
			if !state.ConfirmDocumentClose(allow) {
				allow()
			}
		}
		state.invalidateWindow()
		return true
	}
	if state.confirmNoteClose(func() {
		if !state.ConfirmDocumentClose(allow) {
			allow()
		}
	}) {
		return true
	}
	m := &state.fileWindows
	for _, key := range m.order {
		d := m.documents[key]
		if d == nil {
			continue
		}
		if d.dirty() || d.busy {
			m.activate(d.cacheKey)
			d.afterClosed = func() {
				if !state.ConfirmDocumentClose(allow) {
					allow()
				}
			}
			d.requestClose(func() {
				m.forgetDocument(d)
			})
			d.closeCanceled = func() {
				d.afterClosed = nil
			}
			if m.window != nil {
				m.window.Show()
			}
			return true
		}
	}
	for _, d := range state.documentTabs {
		if d == nil || d.closed || !d.inMainTab {
			continue
		}
		if d.dirty() || d.busy {
			state.activateDocumentTab(d.tabID)
			d.afterClosed = func() {
				if !state.ConfirmDocumentClose(allow) {
					allow()
				}
			}
			d.requestClose(func() {
				state.removeDocumentTab(d)
			})
			d.closeCanceled = func() {
				d.afterClosed = nil
			}
			if state.options.Raise != nil {
				state.options.Raise()
			}
			return true
		}
	}
	return state.confirmSFTPWindows(func() {
		if !state.ConfirmDocumentClose(allow) {
			allow()
		}
	})
}

// notifyInactiveFileNotice mirrors a file notice through the system when the
// window that owns the notice is hidden behind another application, such as a
// full-screen external editor that saved the file back to the server.
func (state *State) notifyInactiveFileNotice(inactive bool, title, detail string) {
	if !inactive || state.notifyOff || state.appAccessBlocked() || detail == "" {
		return
	}
	_ = state.options.Notify(app.Notification{Title: title, Body: detail})
}

func (state *State) notifyInactiveDocumentNotice(d *fileDocument, title, detail string) {
	if d == nil || d.owner != state {
		return
	}
	inactive := state.windowInactive
	if !d.inMainTab {
		inactive = state.fileWindows.windowInactive
	}
	state.notifyInactiveFileNotice(inactive, title, detail)
}

func (state *State) fileNoticeWindowInactive(origin *sftpWindow) bool {
	if origin != nil && !origin.closed && origin.detached {
		return origin.detachedInactive
	}
	return state.windowInactive
}

func (state *State) fileOpenNotice(origin *sftpWindow, title, detail string, kind components.ToastType) {
	if origin != nil && !origin.closed {
		origin.notices.show(title, detail, kind)
		origin.invalidate()
	} else {
		state.fileNotices.show(title, detail, kind)
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}
	state.notifyInactiveFileNotice(state.fileNoticeWindowInactive(origin), title, detail)
}

func (state *State) fileOpenPathReason(origin *sftpWindow, title, format, location, reason string, kind components.ToastType) {
	if origin != nil && !origin.closed {
		origin.notices.showPathReason(title, format, location, reason, kind)
		origin.invalidate()
		return
	}
	state.fileNotices.showPathReason(title, format, location, reason, kind)
	state.options.Invalidate()
}

// localDocumentTarget resolves a local path to the file its document reads and
// saves. A symbolic link follows to its target, as a system editor does, so the
// link stays in place while the target is edited. A file that is gone since it
// was opened is left at its path for document.Save to report as changed.
func localDocumentTarget(location string) (string, error) {
	resolved, err := filepath.EvalSymlinks(location)
	if err == nil {
		return resolved, nil
	}
	info, lstatErr := os.Lstat(location)
	if lstatErr != nil {
		if errors.Is(lstatErr, os.ErrNotExist) {
			return location, nil
		}
		return "", lstatErr
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", err
	}
	// The link's target is missing (or its chain loops): follow the last link
	// text so Save reports the missing target as a change.
	target, linkErr := os.Readlink(location)
	if linkErr != nil {
		return "", linkErr
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(location), target)
	}
	return filepath.Clean(target), nil
}

func readLocalDocument(location string, limit int) ([]byte, error) {
	target, err := localDocumentTarget(location)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, filecontent.ErrBinary
	}
	if info.Size() > int64(limit) {
		return nil, sftpclient.ErrPreviewFileTooLarge
	}
	data, _, err := document.Read(target)
	if errors.Is(err, document.ErrNotRegular) {
		return nil, filecontent.ErrBinary
	}
	return data, err
}

func saveLocalDocument(location string, data []byte, revision sftpclient.Revision) error {
	target, err := localDocumentTarget(location)
	if err != nil {
		return err
	}
	_, err = document.Save(target, data, document.Revision(revision.Hash))
	switch {
	case errors.Is(err, document.ErrChanged):
		return sftpclient.ErrRemoteChanged
	case errors.Is(err, document.ErrNotRegular):
		return filecontent.ErrBinary
	}
	return err
}

// config is a document's own window. Its page routes the window's controls;
// Paint stays the document's, which paints the editor and its overlays after
// the page lays them out.
func (d *fileDocument) config() app.Config {
	base := app.Config{Title: d.name + " — " + d.source, Icon: d.owner.WindowIcon(), Width: 1000, Height: 760, MinWidth: fileWindowMinWidth, MinHeight: fileWindowMinHeight, WindowMode: app.WindowCustomTitlebar, TitlebarHeight: standaloneTitlebarHeight, WindowControls: d.owner.WindowControlsStyle, ClearColor: windowClearColor(d.owner.Theme().Background), WindowBorderColor: d.owner.WindowBorderColor, Tree: Tree(), Paint: d.paint, TextInput: d.textInput, OnPointer: d.pointer, OnKey: d.key, OnShortcut: d.shortcut, OnScroll: d.scroll, OnCloseRequest: d.requestClose, OnClosed: d.onClosed}
	config := desktop.Configure(d.windowPage(), base)
	config.Paint = base.Paint
	return config
}
