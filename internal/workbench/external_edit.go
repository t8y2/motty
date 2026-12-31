package workbench

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

// Editing a remote text file in the system's editor. The file is read through
// the panel's SFTP worker (the same bounded UTF-8 read the built-in editor
// uses), written to a private temporary folder and opened with the system. While
// the edit is open, the system's notification for its private folder
// (app.WatchDirectory) says when the editor wrote the file; the file is read off
// the window thread, and once it has stayed the same for a quiet period it is
// sent back with the content-identity check the built-in editor uses, so a file
// that changed on the server in the meantime is never replaced unasked. Nothing
// runs while the file is left alone: no timer, no polling. The temporary folder
// goes with the edit.

var (
	hitSFTPEditExternal = tree.ID(sftpHits, "sftp-edit-external")
)

const (
	// defaultEditQuietPeriod is how long a changed file must stay as it is
	// before it is sent: an editor's save is a burst of writes and renames, and
	// the copy is sent once, after the burst.
	defaultEditQuietPeriod = 300 * time.Millisecond
	// editUnwatchedLook is how often a file is looked at when its folder cannot
	// be watched, the one case left that has to look without being told.
	editUnwatchedLook = time.Second
)

var externalEditBOM = []byte{0xef, 0xbb, 0xbf}

// textReadRefused reports that the text read declined the file itself, rather
// than failing to reach it: its bytes are not UTF-8 text, or it is past the text
// limit. Such a file can still go to the system's editor as bytes.
func textReadRefused(err error) bool {
	return errors.Is(err, sftpclient.ErrUnsupportedEncoding) || errors.Is(err, sftpclient.ErrEditFileTooLarge)
}

// externalEditLimit is the largest local copy an edit sends back.
func externalEditLimit(binary bool) int {
	if binary {
		return sftpclient.MaxExternalEditBytes
	}
	return sftpclient.MaxEditFileBytes
}

// externalEdit is one remote file open in the system's editor.
type externalEdit struct {
	origin    *sftpWindow
	originTab *sftpPaneTab
	view      *sftpView
	id        uint32
	session   uint32
	remote    string
	name      string
	dir       string
	local     string

	// revision and bom are what the server's copy was when last read or sent.
	revision sftpclient.Revision
	bom      bool
	// binary says the file is not UTF-8 text (a spreadsheet, say) and travels as
	// bytes within sftpclient.MaxExternalEditBytes, with no text checks.
	binary bool
	// synced is the content of the local file the server has.
	synced [sha256.Size]byte

	// seen is the file's size, time and digest as last looked at; dirty says it differs
	// from synced and is sent once it stops changing.
	seenSize int64
	seenTime time.Time
	seenSum  [sha256.Size]byte
	dirty    bool
	// saving says a send is on its way; worker is the panel worker it was given
	// to, so a connection that ends mid-send cannot leave saving set forever and
	// every later save skipped.
	saving bool
	worker *sftpclient.Worker
	// sending is the content being sent, which becomes synced when it lands.
	sending [sha256.Size]byte
	// conflicted says the server's copy changed under a send; asking says the
	// user is being asked what to do about it.
	conflicted, asking bool
	// reloadSum is the digest of the local copy the user agreed to discard by
	// choosing to load the server's version; reloadBound says that snapshot
	// was captured, with the size and time recorded alongside. A save that
	// lands while the server's copy is being read makes the file newer than
	// that agreement, and the replacement must then leave it alone and ask
	// again. When the content could not be read at the moment of the choice,
	// reloadSummed is false and the size and time alone say which copy that
	// is.
	reloadSum    [sha256.Size]byte
	reloadSize   int64
	reloadTime   time.Time
	reloadSummed bool
	reloadBound  bool
	// kept is the content digest the user kept over a conflict; waiting for new save.
	kept           [sha256.Size]byte
	forceSend      bool
	retryAt        time.Time
	retryWait      time.Duration
	badFile        bool
	invalid        bool
	remoteDiverged bool

	// watch reports the editor's writes to the edit's private folder;
	// unwatched says it could not be opened, and the file is then looked at on a
	// timer instead.
	watch     *app.DirectoryWatch
	unwatched bool
	// lookAt is when the file is next read, zero for not until the folder
	// reports a write; lookStop cancels the wake asked for it. looking says a
	// read is on its way, and lookAgain that a write came in meanwhile.
	// lookGeneration invalidates a read whose bytes predate a copy replaced by
	// the server's version, so its late answer cannot overwrite newer state.
	lookAt             time.Time
	lookStop           func()
	looking, lookAgain bool
	lookGeneration     uint64
}

type externalEdits struct {
	list []externalEdit
	next uint32
	// opening is the read that starts an edit, or, with replace set, the one that
	// refreshes the revision of an edit the user chose to send over a conflict,
	// or, with refresh set, the one that brings an idle copy up to date, or,
	// with reload set, the one that loads the server's version over a
	// conflicting copy. worker is what it was asked of, so a read whose
	// connection ended cannot keep every later edit of the run waiting for an
	// answer.
	opening struct {
		editor    fileEditor
		origin    *sftpWindow
		originTab *sftpPaneTab
		view      *sftpView
		active    bool
		session   uint32
		remote    string
		replace   uint32
		// refresh is the edit already open whose copy the read brings up to date
		// before the editor is shown it again.
		refresh uint32
		// reload is the conflicting edit whose local copy the read replaces with
		// the server's current version, discarding the local changes.
		reload uint32
		// binary says the text read was refused and the file is being read as bytes.
		binary bool
		worker *sftpclient.Worker
		// Paths from the same menu selection, captured before the user can navigate away.
		remaining []string
	}
	// names is the buffer the folders' changes are read into.
	names []string
}

// safeLocalName keeps what a remote name may be as a local file name; see
// sftpclient.SafeLocalName, which the transfer worker also uses for the
// children of a downloaded folder.
func safeLocalName(remote string) string {
	return sftpclient.SafeLocalName(remote)
}

func (state *State) editByID(id uint32) *externalEdit {
	for index := range state.edits.list {
		if state.edits.list[index].id == id {
			return &state.edits.list[index]
		}
	}
	return nil
}

func (state *State) editForRemoteView(view *sftpView, session uint32, remote string) *externalEdit {
	for index := range state.edits.list {
		edit := &state.edits.list[index]
		if edit.remote != remote {
			continue
		}
		if view != nil && edit.view != nil {
			if edit.view == view {
				return edit
			}
			continue
		}
		if edit.session == session {
			return edit
		}
	}
	return nil
}

func (state *State) editForRemote(session uint32, remote string) *externalEdit {
	return state.editForRemoteView(nil, session, remote)
}

func (folder *sftpFolder) selectedFilesOnly() bool {
	found := false
	for i := range folder.rows {
		row := folder.rows[i]
		if !row.selected {
			continue
		}
		if row.entry.IsDir() {
			return false
		}
		found = true
	}
	return found
}

// startExternalEdit snapshots the editor and selected paths before the asynchronous reads.
func (state *State) startExternalEdit(session *Session, view *sftpView) {
	if view == nil || view.local || view.worker == nil || view.busy || !view.sftpFolder.selectedFilesOnly() || !state.externalEditReady() {
		return
	}
	state.startExternalEditNow(session, view)
}

func (state *State) startExternalEditNow(session *Session, view *sftpView) {
	var paths []string
	for i := range view.rows {
		row := view.rows[i]
		if row.selected {
			paths = append(paths, path.Join(view.path, row.entry.Name))
		}
	}
	state.edits.opening.editor = state.configuredFileEditor()
	state.openNextExternalEdit(session, view, paths)
}

// Use one worker read at a time, including a possible binary retry for that file.
func (state *State) openNextExternalEdit(session *Session, view *sftpView, paths []string) {
	for index, remote := range paths {
		view.errorText = ""
		state.edits.opening.remaining = paths[index+1:]
		if !state.openExternalEditFile(session, view, remote) {
			state.edits.opening.remaining = nil
			return
		}
		if state.edits.opening.active {
			return
		}
	}
	state.edits.opening.remaining = nil
}

// Preserve a file's error when opening the next file replaces the status line.
func (state *State) externalOpenError(view *sftpView, name, message string) {
	view.errorText = message
	if len(state.edits.opening.remaining) > 0 {
		state.fileOpenNotice(view.detached, name, message, components.ToastError)
	}
}

// A worker that refuses the read cannot accept the rest of the selection either.
func (state *State) openExternalEditFile(session *Session, view *sftpView, remote string) bool {
	existing := state.editForRemoteView(view, session.ID, remote)
	if existing != nil && !externalEditCopyExists(existing) {
		// The copy was deleted under the editor. There is nothing left to keep
		// or to bring up to date: forget the edit and read the file anew.
		state.removeExternalEdit(existing.id)
		existing = nil
	}
	if existing != nil && !externalEditIdle(existing) {
		// Already open and the copy is not what the server has, or a send is
		// still on its way: bring the editor back to the copy rather than
		// replace it. When a save from that copy never reached the server, say
		// so: what the editor shows is then not what the server has.
		state.openExistingExternalEdit(existing, view, path.Base(remote))
		return true
	}
	if !view.worker.OpenText(remote) {
		view.errorText = state.messages.SFTPUnavailable
		return false
	}
	opening := &state.edits.opening
	opening.active, opening.session, opening.remote, opening.replace, opening.refresh, opening.reload = true, session.ID, remote, 0, 0, 0
	if existing != nil {
		// The copy is what the server had when it was made; the server may have
		// moved on since, so asking again reads it again.
		opening.refresh = existing.id
	}
	opening.binary = false
	opening.origin = view.detached
	opening.originTab = view.paneTab
	opening.view = view
	opening.worker = view.worker
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPEditOpeningFmt, path.Base(remote))}
	view.errorText = ""
	return true
}

// openExistingExternalEdit hands the editor the copy an edit already holds,
// warning first when that copy has content the server does not.
func (state *State) openExistingExternalEdit(edit *externalEdit, view *sftpView, name string) {
	if externalEditHeldLocally(edit) {
		message := fmt.Sprintf(state.messages.Tools.ExtEditUnsentFmt, edit.name)
		view.errorText = message
		state.fileOpenNotice(view.detached, edit.name, message, components.ToastWarning)
	}
	if err := state.openWithEditor(state.edits.opening.editor, edit.local, view.detached); err != nil {
		state.externalOpenError(view, name, fmt.Sprintf(state.messages.Tools.ExtEditOpenFailedFmt, name, err))
	}
}

// externalEditCopyExists reports whether the edit's local file is still there.
func externalEditCopyExists(edit *externalEdit) bool {
	_, err := os.Lstat(edit.local)
	return err == nil
}

// externalEditIdle reports whether nothing of the edit is in flight or ahead of
// the server, so its copy can be replaced by the server's current file without
// losing anything: no unseen write, no send, no conflict, no refused content.
func externalEditIdle(edit *externalEdit) bool {
	switch {
	case edit.saving, edit.dirty, edit.forceSend, edit.conflicted, edit.asking,
		edit.invalid, edit.badFile, edit.remoteDiverged, edit.looking, !edit.lookAt.IsZero():
		return false
	}
	return !externalEditHeldLocally(edit)
}

// removeExternalEdit ends one edit and removes its temporary folder.
func (state *State) removeExternalEdit(id uint32) {
	index := slices.IndexFunc(state.edits.list, func(edit externalEdit) bool { return edit.id == id })
	if index < 0 {
		return
	}
	closeExternalEdit(&state.edits.list[index])
	_ = os.RemoveAll(state.edits.list[index].dir)
	state.edits.list = slices.Delete(state.edits.list, index, index+1)
}

// refreshExternalEdit takes the server's current file for an edit that is
// being opened again. The copy is rewritten only while it is still idle, and
// the digest the server has is moved first, so the write it makes is not taken
// for a save of the editor's.
func (state *State) refreshExternalEdit(view *sftpView, id uint32, content []byte, revision sftpclient.Revision, binary bool) {
	edit := state.editByID(id)
	if edit == nil {
		return
	}
	if !externalEditIdle(edit) {
		state.openExistingExternalEdit(edit, view, edit.name)
		return
	}
	sum := sha256.Sum256(content)
	if sum != edit.synced {
		if err := os.WriteFile(edit.local, content, 0o600); err != nil {
			state.externalOpenError(view, edit.name, fmt.Sprintf(state.messages.Tools.ExtEditOpenFailedFmt, edit.name, err))
			return
		}
		edit.synced, edit.seenSum = sum, sum
		if info, err := os.Stat(edit.local); err == nil {
			edit.seenSize, edit.seenTime = info.Size(), info.ModTime()
		}
		edit.kept = [sha256.Size]byte{}
	}
	edit.revision, edit.binary = revision, binary
	edit.bom = !binary && bytes.HasPrefix(content, externalEditBOM)
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.Tools.ExtEditOpenedFmt, edit.name)}
	view.errorText = ""
	if err := state.openWithEditor(state.edits.opening.editor, edit.local, view.detached); err != nil {
		state.externalOpenError(view, edit.name, fmt.Sprintf(state.messages.Tools.ExtEditOpenFailedFmt, edit.name, err))
	}
}

// externalEditReady reports whether a new edit may start. A read whose worker
// ended without an answer is dropped here: its result is published nowhere, so
// it would otherwise block every later edit for the rest of the app run.
func (state *State) externalEditReady() bool {
	opening := &state.edits.opening
	if !opening.active {
		return true
	}
	if opening.worker == nil {
		return false
	}
	select {
	case <-opening.worker.Done():
		state.clearExternalEditOpening()
		return true
	default:
		return false
	}
}

// clearExternalEditOpening abandons a read whose worker ended before answering.
// Conflict actions that were waiting for its revision go back to the conflict
// state so the dialog can be offered again instead of leaving asking set.
func (state *State) clearExternalEditOpening() {
	opening := &state.edits.opening
	for _, id := range []uint32{opening.replace, opening.reload} {
		if id == 0 {
			continue
		}
		if edit := state.editByID(id); edit != nil {
			edit.asking, edit.conflicted = false, true
		}
	}
	opening.active, opening.worker = false, nil
	opening.remaining = nil
	opening.replace, opening.refresh, opening.reload = 0, 0, 0
}

// externalEditResult takes the worker results that belong to an external edit.
// It reports whether it did.
func (state *State) externalEditResult(session *Session, view *sftpView, result sftpclient.Result) bool {
	m := state.messages.Tools
	opening := &state.edits.opening
	switch result.Operation {
	case sftpclient.OperationOpenText, sftpclient.OperationOpenBinary:
		// The session and the path are the identity of the read; the window it
		// was asked from only decides where the answer is shown, so a tab moving
		// between windows while the file is read cannot lose the answer.
		if !opening.active || opening.session != session.ID || opening.remote != result.Path ||
			(opening.view != nil && opening.view != view) ||
			opening.binary != (result.Operation == sftpclient.OperationOpenBinary) {
			return false
		}
		// A file the text read refuses (not UTF-8, or past the text limit) is read
		// again as bytes and handed to the same editor.
		if !opening.binary && textReadRefused(result.Err) && opening.worker != nil && opening.worker.OpenBinary(result.Path) {
			opening.binary = true
			return true
		}
		replace, refresh, reload, binary := opening.replace, opening.refresh, opening.reload, opening.binary
		opening.active, opening.replace, opening.refresh, opening.reload, opening.binary, opening.worker = false, 0, 0, 0, false, nil
		opening.originTab, opening.view = nil, nil
		if remaining := opening.remaining; len(remaining) != 0 {
			defer state.openNextExternalEdit(session, view, remaining)
		}
		if result.Err != nil {
			for _, id := range []uint32{replace, reload} {
				if id == 0 {
					continue
				}
				if edit := state.editByID(id); edit != nil {
					edit.asking, edit.conflicted = false, true
				}
			}
			state.externalOpenError(view, path.Base(result.Path), fmt.Sprintf(state.messages.SFTPErrorFmt, result.Err))
			return true
		}
		revision, bom := result.Document.Revision, result.Document.UTF8BOM
		if binary {
			revision = sftpclient.NewRevision(result.Data, result.EndpointIdentity)
			revision.Epoch = result.ClientEpoch
			bom = false
		}
		if replace != 0 {
			if edit := state.editByID(replace); edit != nil {
				edit.revision, edit.bom, edit.asking = revision, bom, false
				edit.forceSend, edit.dirty = true, true
				edit.retryAt, edit.retryWait = time.Time{}, 0
				state.lookAtExternalEdit(edit, 0)
			}
			return true
		}
		content := result.Data
		if !binary {
			content = make([]byte, 0, len(result.Document.Text)+3)
			if bom {
				content = append(content, externalEditBOM...)
			}
			content = append(content, result.Document.Text...)
		}
		if refresh != 0 {
			state.refreshExternalEdit(view, refresh, content, revision, binary)
			return true
		}
		if reload != 0 {
			state.reloadedExternalEdit(view, reload, content, revision, binary)
			return true
		}
		state.openDownloadedEdit(session, view, result.Path, content, revision, binary)
		return true
	case sftpclient.OperationSaveText, sftpclient.OperationSaveBinary:
		edit := state.editForRemoteView(view, session.ID, result.Path)
		if edit == nil || !edit.saving || edit.binary != (result.Operation == sftpclient.OperationSaveBinary) {
			return false
		}
		edit.saving, edit.worker = false, nil
		switch {
		case result.Err == nil:
			edit.revision, edit.bom, edit.synced = result.Document.Revision, result.Document.UTF8BOM, edit.sending
			if edit.binary {
				edit.revision = sftpclient.NewRevision(result.Data, result.EndpointIdentity)
				edit.revision.Epoch = result.ClientEpoch
				edit.bom = false
			}
			edit.dirty = edit.seenSum != edit.synced
			edit.forceSend = false
			edit.remoteDiverged = false
			edit.retryAt, edit.retryWait = time.Time{}, 0
			if edit.origin != nil {
				view.refreshAfterTransfers = true
			}
			view.status = sftpStatus{text: fmt.Sprintf(m.ExtEditSentFmt, edit.name)}
			view.errorText = ""
			state.fileOpenNotice(view.detached, edit.name, view.status.text, components.ToastSuccess)
			state.refreshSFTPAfterRemoteSave(view, result.Path)
			if edit.dirty {
				// The editor wrote again while this one was on its way.
				state.lookAtExternalEdit(edit, 0)
			}
		case errors.Is(result.Err, sftpclient.ErrRemoteChanged):
			edit.conflicted, edit.dirty = true, false
			edit.remoteDiverged = true
			state.notifyInactiveFileNotice(state.fileNoticeWindowInactive(view.detached), edit.name, state.messages.FileWindow.RemoteChanged)
		default:
			firstFailure := edit.retryWait == 0
			edit.forceSend = true
			state.retryExternalEdit(edit)
			view.errorText = fmt.Sprintf(m.ExtEditSendFailedFmt, edit.name, result.Err)
			if firstFailure {
				state.fileOpenNotice(view.detached, edit.name, view.errorText, components.ToastError)
			}
		}
		return true
	}
	return false
}

// openDownloadedEdit writes content, the remote file's bytes, to a private
// temporary file and opens it in the requested editor.
func (state *State) openDownloadedEdit(session *Session, view *sftpView, remote string, content []byte, revision sftpclient.Revision, binary bool) {
	m := state.messages.Tools
	name := safeLocalName(remote)
	dir, err := os.MkdirTemp("", "motty-edit-")
	if err != nil {
		state.externalOpenError(view, name, fmt.Sprintf(m.ExtEditOpenFailedFmt, name, err))
		return
	}
	local := filepath.Join(dir, name)
	if err := os.WriteFile(local, content, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		state.externalOpenError(view, name, fmt.Sprintf(m.ExtEditOpenFailedFmt, name, err))
		return
	}
	info, err := os.Stat(local)
	if err == nil {
		err = state.openWithEditor(state.edits.opening.editor, local, view.detached)
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		if isExecutablePathError(err) {
			state.externalOpenError(view, name, m.ExtEditRefused)
		} else {
			state.externalOpenError(view, name, fmt.Sprintf(m.ExtEditOpenFailedFmt, name, err))
		}
		return
	}
	state.edits.next++
	state.edits.list = append(state.edits.list, externalEdit{
		origin: view.detached, originTab: view.paneTab, view: view,
		id: state.edits.next, session: session.ID, remote: remote, name: name, dir: dir, local: local,
		revision: revision, bom: !binary && bytes.HasPrefix(content, externalEditBOM), binary: binary, synced: sha256.Sum256(content),
		seenSize: info.Size(), seenTime: info.ModTime(), seenSum: sha256.Sum256(content),
	})
	view.status = sftpStatus{text: fmt.Sprintf(m.ExtEditOpenedFmt, name)}
	view.errorText = ""
	state.watchExternalEdit(&state.edits.list[len(state.edits.list)-1])
}

// watchExternalEdit opens the notification for the edit's private folder, which
// holds the one file. The wake runs Wake on the window's loop, hidden or not.
func (state *State) watchExternalEdit(edit *externalEdit) {
	if edit.watch != nil || edit.unwatched {
		return
	}
	watch, err := app.WatchDirectory(edit.dir, state.postWake)
	if err != nil {
		edit.unwatched = true
		state.lookAtExternalEdit(edit, editUnwatchedLook)
		return
	}
	edit.watch = watch
}

// lookAtExternalEdit asks for the edit's file to be read after delay, or sooner
// if a read was already asked for sooner.
func (state *State) lookAtExternalEdit(edit *externalEdit, delay time.Duration) {
	due := time.Now().Add(delay)
	if !edit.lookAt.IsZero() && !due.Before(edit.lookAt) {
		return
	}
	edit.lookAt = due
	if edit.lookStop != nil {
		edit.lookStop()
	}
	edit.lookStop = state.scheduleWake(delay)
}

// pumpExternalEdits reads what the folders reported, settles sends whose worker
// ended, and starts the reads that are due. Wake calls it.
func (state *State) pumpExternalEdits() {
	now := time.Now()
	state.externalEditReady()
	for index := range state.edits.list {
		edit := &state.edits.list[index]
		state.watchExternalEdit(edit)
		if edit.watch != nil {
			changes := edit.watch.Changes(state.edits.names)
			state.edits.names = changes.Names[:0]
			name := filepath.Base(edit.local)
			written := changes.Resync || slices.ContainsFunc(changes.Names, func(changed string) bool { return sameFileName(changed, name) })
			if changes.Resync {
				// Events were lost or the folder itself changed: watch it anew.
				edit.watch.Close()
				edit.watch = nil
				state.watchExternalEdit(edit)
			}
			if written {
				state.lookAtExternalEdit(edit, 0)
			}
		}
		if edit.saving && edit.worker != nil {
			select {
			case <-edit.worker.Done():
				state.lookAtExternalEdit(edit, 0)
			default:
			}
		}
		if !edit.lookAt.IsZero() && !now.Before(edit.lookAt) {
			state.startExternalEditLook(edit)
		}
	}
	state.askExternalConflict()
}

// startExternalEditLook reads the edit's file on a goroutine; the answer comes
// back to the window thread. A write reported while it reads asks for one more.
func (state *State) startExternalEditLook(edit *externalEdit) {
	edit.lookAt = time.Time{}
	if edit.lookStop != nil {
		edit.lookStop()
		edit.lookStop = nil
	}
	if edit.looking {
		edit.lookAgain = true
		return
	}
	edit.looking = true
	edit.lookGeneration++
	file := externalEditFile{id: edit.id, path: edit.local, limit: externalEditLimit(edit.binary), generation: edit.lookGeneration}
	go func() {
		file.data, file.info, file.err = readExternalEditFile(file.path, file.limit)
		state.aiPost(func(state *State) { state.finishExternalEditLook(file) })
	}()
}

func (state *State) finishExternalEditLook(file externalEditFile) {
	edit := state.editByID(file.id)
	if edit == nil || edit.local != file.path || edit.lookGeneration != file.generation {
		return
	}
	edit.looking = false
	state.pollExternalEdits([]externalEditFile{file})
	if edit = state.editByID(file.id); edit == nil {
		return
	}
	switch {
	case edit.lookAgain:
		edit.lookAgain = false
		state.lookAtExternalEdit(edit, 0)
	case edit.unwatched:
		state.lookAtExternalEdit(edit, editUnwatchedLook)
	}
}

// closeExternalEdit lets go of what an edit holds besides its folder.
func closeExternalEdit(edit *externalEdit) {
	if edit.watch != nil {
		edit.watch.Close()
		edit.watch = nil
	}
	if edit.lookStop != nil {
		edit.lookStop()
		edit.lookStop = nil
	}
}

type externalEditFile struct {
	id         uint32
	path       string
	limit      int
	generation uint64
	data       []byte
	info       os.FileInfo
	err        error
}

func readExternalEditFile(path string, limit int) ([]byte, os.FileInfo, error) {
	entry, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, nil, sftpclient.ErrNotRegularFile
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, sftpclient.ErrNotRegularFile
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > limit {
		return nil, nil, sftpclient.ErrEditFileTooLarge
	}
	return data, info, nil
}

func (state *State) pollExternalEdits(files []externalEditFile) {
	for _, file := range files {
		edit := state.editByID(file.id)
		if edit == nil || edit.local != file.path {
			continue
		}
		if edit.saving {
			state.settleExternalSend(edit)
		}
		if edit.conflicted || edit.asking {
			continue
		}
		if file.err != nil {
			if (errors.Is(file.err, sftpclient.ErrEditFileTooLarge) || errors.Is(file.err, sftpclient.ErrNotRegularFile)) && !edit.badFile {
				edit.badFile, edit.dirty = true, true
				state.reportExternalEdit(edit, state.externalEditBadText(edit))
			}
			continue
		}
		edit.badFile = false
		currentSum := sha256.Sum256(file.data)
		if currentSum == edit.synced && !edit.forceSend && !edit.saving && !edit.remoteDiverged {
			edit.dirty = false
			edit.kept = [sha256.Size]byte{}
			edit.seenSum = currentSum
			edit.seenSize, edit.seenTime = file.info.Size(), file.info.ModTime()
			continue
		}
		if edit.kept == currentSum {
			continue
		}
		changed := file.info.Size() != edit.seenSize || !file.info.ModTime().Equal(edit.seenTime) || edit.seenSum != currentSum
		if edit.invalid && !changed {
			continue
		}
		pending := edit.dirty || edit.forceSend || currentSum != edit.synced
		switch {
		case changed:
			edit.seenSize, edit.seenTime = file.info.Size(), file.info.ModTime()
			edit.seenSum = currentSum
			edit.dirty = true
			edit.kept = [sha256.Size]byte{}
			edit.invalid = false
			edit.retryAt, edit.retryWait = time.Time{}, 0
			// Sent once it has stayed like this for the quiet period.
			state.lookAtExternalEdit(edit, state.options.EditQuietPeriod)
		case pending && !edit.saving && !time.Now().Before(edit.retryAt):
			state.sendExternalEdit(edit, file.data)
		case pending && !edit.saving:
			state.lookAtExternalEdit(edit, time.Until(edit.retryAt))
		}
	}
	state.askExternalConflict()
}

// settleExternalSend gives up on a save whose worker ended before answering.
// The worker publishes nothing once it is closed, so saving would otherwise stay
// set and the edit would never be sent again; the file is looked at once more
// instead, which sends it on the same pass.
func (state *State) settleExternalSend(edit *externalEdit) {
	if edit.worker == nil {
		return
	}
	select {
	case <-edit.worker.Done():
		edit.saving, edit.worker = false, nil
		edit.dirty, edit.forceSend = true, true
	default:
	}
}

// externalEditHeldLocally reports whether the local copy holds content the
// server does not have and nothing is on its way to it. Comparing the bytes is
// what makes this true after a save the server refused to take, and after a
// save no look recognised.
func externalEditHeldLocally(edit *externalEdit) bool {
	if edit.saving {
		return false // a save is still on its way
	}
	if edit.remoteDiverged {
		return true
	}
	data, _, err := readExternalEditFile(edit.local, externalEditLimit(edit.binary))
	if err != nil {
		return errors.Is(err, sftpclient.ErrEditFileTooLarge)
	}
	return sha256.Sum256(data) != edit.synced
}

// sendExternalEdit sends the file's current content back, when it is new text.
// Every way of not sending is reported: a copy the server never received must
// not look like a save.
func (state *State) sendExternalEdit(edit *externalEdit, data []byte) {
	m := state.messages.Tools
	var session *Session
	var ok bool
	var view *sftpView
	switch {
	case edit.originTab != nil:
		session, ok = &edit.originTab.session, !edit.originTab.closed
		view = edit.originTab.view
	default:
		session, ok = state.sessionByIDPointer(edit.session)
		if ok {
			view = session.files
		}
	}
	if !ok {
		firstFailure := edit.retryWait == 0
		state.retryExternalEdit(edit)
		if firstFailure {
			state.reportExternalEdit(edit, fmt.Sprintf(m.ExtEditGoneFmt, edit.name))
		}
		return
	}
	sum := sha256.Sum256(data)
	if sum == edit.synced && !edit.forceSend && !edit.remoteDiverged {
		return
	}
	bom := !edit.binary && bytes.HasPrefix(data, externalEditBOM)
	body := data
	if bom {
		body = data[len(externalEditBOM):]
	}
	if len(data) > externalEditLimit(edit.binary) || !edit.binary && (!utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0) {
		edit.invalid, edit.dirty = true, true
		state.reportExternalEdit(edit, state.externalEditBadText(edit))
		return
	}
	if edit.originTab != nil {
		if (view == nil || view.worker == nil) && edit.originTab.connected() {
			edit.originTab.startBrowser()
			view = edit.originTab.view
		}
	} else if session.files == nil || session.files.worker == nil {
		state.openSFTP(session)
		view = session.files
	}
	if view == nil || view.worker == nil || !state.saveExternalEdit(view.worker, edit, body, bom) {
		firstFailure := edit.retryWait == 0
		state.retryExternalEdit(edit)
		if firstFailure {
			state.reportExternalEdit(edit, fmt.Sprintf(m.ExtEditSendFailedFmt, edit.name, state.messages.SFTPUnavailable))
		}
		return
	}
	edit.saving, edit.sending, edit.worker = true, sum, view.worker
}

func (state *State) saveExternalEdit(worker *sftpclient.Worker, edit *externalEdit, body []byte, bom bool) bool {
	if edit.binary {
		return worker.SaveBinary(edit.remote, body, edit.revision)
	}
	return worker.SaveText(edit.remote, string(body), edit.revision, bom)
}

// externalEditBadText says why the local copy was not sent back.
func (state *State) externalEditBadText(edit *externalEdit) string {
	if edit.binary {
		return fmt.Sprintf(state.messages.Tools.ExtEditTooLargeFmt, edit.name)
	}
	return fmt.Sprintf(state.messages.Tools.ExtEditBadFmt, edit.name)
}

func (state *State) retryExternalEdit(edit *externalEdit) {
	edit.dirty = true
	if edit.retryWait == 0 {
		edit.retryWait = time.Second
	} else if edit.retryWait < 30*time.Second {
		edit.retryWait *= 2
		if edit.retryWait > 30*time.Second {
			edit.retryWait = 30 * time.Second
		}
	}
	edit.retryAt = time.Now().Add(edit.retryWait)
	state.lookAtExternalEdit(edit, edit.retryWait)
}

// reportExternalEdit says a save did not reach the server, where the user can
// see it, and leaves the editor and the local copy alone: the user decides
// whether to fix the cause and save again.
func (state *State) reportExternalEdit(edit *externalEdit, detail string) {
	if session, ok := state.sessionByIDPointer(edit.session); ok && session.files != nil {
		session.files.errorText = detail
		session.files.invalidateDetached()
	}
	state.fileOpenNotice(edit.origin, edit.name, detail, components.ToastError)
}

// askExternalConflict asks about one edit whose send found the server's copy
// changed. Replacing reads the server's file again to take its identity and then
// sends; keeping leaves the local file as it is until the next save.
func (state *State) askExternalConflict() {
	if state.modal != modalNone {
		return
	}
	for index := range state.edits.list {
		edit := &state.edits.list[index]
		if !edit.conflicted || edit.asking {
			continue
		}
		edit.asking = true
		id, m := edit.id, state.messages.Tools
		if edit.origin != nil {
			edit.origin.externalConflict = id
			edit.origin.reveal()
			return
		}
		state.openForm(formDialog{
			title: m.ExtEditConflictTitle, description: fmt.Sprintf(m.ExtEditConflictDescriptionFmt, edit.name),
			submit: m.ExtEditReplace, danger: true,
			initial:     hitFormCancel,
			cancelLabel: m.ExtEditKeepLocal,
			altLabel:    m.ExtEditReloadServer,
			alt: func(state *State) {
				if problem := state.reloadOverConflict(id); problem != "" {
					if edit := state.editByID(id); edit != nil {
						edit.asking, edit.conflicted = false, true
					}
					state.fileOpenNotice(nil, m.ExtEditConflictTitle, problem, components.ToastWarning)
				}
			},
			run: func(state *State, _ *formDialog) string {
				return state.replaceOverConflict(id)
			},
			cancel: func(state *State) { state.keepAfterConflict(id) },
		})
		return
	}
}

// keepAfterConflict leaves the local file alone; the next save asks again.
func (state *State) keepAfterConflict(id uint32) {
	if edit := state.editByID(id); edit != nil {
		edit.asking, edit.conflicted = false, false
		if data, _, err := readExternalEditFile(edit.local, externalEditLimit(edit.binary)); err == nil {
			edit.kept = sha256.Sum256(data)
		}
		if info, err := os.Stat(edit.local); err == nil {
			edit.seenSize, edit.seenTime = info.Size(), info.ModTime()
		}
	}
}

func (state *State) openExternalEditRead(worker *sftpclient.Worker, edit *externalEdit) bool {
	if edit.binary {
		return worker.OpenBinary(edit.remote)
	}
	return worker.OpenText(edit.remote)
}

func (state *State) replaceOverConflict(id uint32) string {
	edit := state.editByID(id)
	if edit == nil {
		return ""
	}
	var view *sftpView
	var ok bool
	if edit.originTab != nil {
		ok = !edit.originTab.closed
		view = edit.originTab.view
	} else if session, found := state.sessionByIDPointer(edit.session); found {
		ok = true
		view = session.files
	}
	if !ok || view == nil || view.worker == nil {
		return state.messages.SFTPUnavailable
	}
	if !state.externalEditReady() {
		return state.messages.Tools.ExtEditReplaceBusy
	}
	if !state.openExternalEditRead(view.worker, edit) {
		return state.messages.SFTPUnavailable
	}
	state.edits.opening.active, state.edits.opening.session, state.edits.opening.remote, state.edits.opening.replace = true, edit.session, edit.remote, id
	state.edits.opening.refresh, state.edits.opening.reload = 0, 0
	state.edits.opening.binary = edit.binary
	state.edits.opening.origin = edit.origin
	state.edits.opening.originTab = edit.originTab
	state.edits.opening.view = view
	state.edits.opening.worker = view.worker
	edit.asking, edit.conflicted = true, false
	if info, err := os.Stat(edit.local); err == nil {
		edit.seenSize, edit.seenTime = info.Size(), info.ModTime()
	}
	return ""
}

// reloadOverConflict reads the server's current copy and replaces the local
// copy with it, discarding the edits that conflicted. The editor is opened on
// the refreshed copy again.
func (state *State) reloadOverConflict(id uint32) string {
	edit := state.editByID(id)
	if edit == nil {
		return ""
	}
	var view *sftpView
	var ok bool
	if edit.originTab != nil {
		ok = !edit.originTab.closed
		view = edit.originTab.view
	} else if session, found := state.sessionByIDPointer(edit.session); found {
		ok = true
		view = session.files
	}
	if !ok || view == nil || view.worker == nil {
		return state.messages.SFTPUnavailable
	}
	if !state.externalEditReady() {
		return state.messages.Tools.ExtEditReplaceBusy
	}
	if !state.openExternalEditRead(view.worker, edit) {
		return state.messages.SFTPUnavailable
	}
	state.edits.opening.active, state.edits.opening.session, state.edits.opening.remote, state.edits.opening.replace = true, edit.session, edit.remote, 0
	state.edits.opening.editor = state.configuredFileEditor()
	state.edits.opening.refresh, state.edits.opening.reload = 0, id
	state.edits.opening.binary = edit.binary
	state.edits.opening.origin = edit.origin
	state.edits.opening.originTab = edit.originTab
	state.edits.opening.view = view
	state.edits.opening.worker = view.worker
	// Snapshot the copy the user agreed to discard before anything is set to
	// waiting, so the binding is complete the moment the reload is in flight.
	// The read of the server's copy takes a while, and a save that lands
	// meanwhile must survive it. The stat goes first, the content second:
	// a save in flight can make either observation, and binding to the older
	// one means the settling pass sees the newer save as a change — the same
	// stat-first order there keeps that check closest to the replacement.
	// When the content cannot be read (a save holds the file), the size and
	// time alone still bind the copy, and a later save changes them.
	edit.reloadBound = true
	info, err := os.Stat(edit.local)
	if err != nil {
		edit.reloadSum, edit.reloadSize = [sha256.Size]byte{}, 0
		edit.reloadTime, edit.reloadSummed = time.Time{}, false
	} else {
		edit.reloadSize, edit.reloadTime = info.Size(), info.ModTime()
	}
	if data, _, err := readExternalEditFile(edit.local, externalEditLimit(edit.binary)); err == nil {
		edit.reloadSum, edit.reloadSummed = sha256.Sum256(data), true
	} else {
		edit.reloadSum, edit.reloadSummed = [sha256.Size]byte{}, false
	}
	edit.asking, edit.conflicted = true, false
	if info != nil {
		edit.seenSize, edit.seenTime = info.Size(), info.ModTime()
	}
	return ""
}

// reloadedExternalEdit overwrites the local copy with the server's version
// after a conflict, clearing the state that held the discarded edits, and
// opens the refreshed copy in the system editor.
func (state *State) reloadedExternalEdit(view *sftpView, id uint32, content []byte, revision sftpclient.Revision, binary bool) {
	edit := state.editByID(id)
	if edit == nil || view == nil {
		return
	}
	// The user agreed to discard the copy as it was when the reload was
	// asked for, not whatever the editor saved while the server's copy was
	// being read. The stat says whether the copy still is that copy; when it
	// was readable at the moment of the choice, the content must match too,
	// which catches a replacement that kept the size and time. A copy that
	// changed goes back to the conflict state, which the next pass offers
	// again, so the newer save is decided about, not lost.
	if edit.reloadBound {
		info, err := os.Stat(edit.local)
		if err != nil || info.Size() != edit.reloadSize || !info.ModTime().Equal(edit.reloadTime) {
			edit.reloadSum, edit.reloadSummed = [sha256.Size]byte{}, false
			edit.reloadSize, edit.reloadTime, edit.reloadBound = 0, time.Time{}, false
			edit.asking, edit.conflicted = false, true
			state.fileOpenNotice(view.detached, edit.name,
				fmt.Sprintf(state.messages.Tools.ExtEditReloadChangedFmt, edit.name), components.ToastWarning)
			return
		}
		if edit.reloadSummed {
			data, _, err := readExternalEditFile(edit.local, externalEditLimit(edit.binary))
			if err != nil || sha256.Sum256(data) != edit.reloadSum {
				edit.reloadSum, edit.reloadSummed = [sha256.Size]byte{}, false
				edit.reloadSize, edit.reloadTime, edit.reloadBound = 0, time.Time{}, false
				edit.asking, edit.conflicted = false, true
				state.fileOpenNotice(view.detached, edit.name,
					fmt.Sprintf(state.messages.Tools.ExtEditReloadChangedFmt, edit.name), components.ToastWarning)
				return
			}
		}
	}
	edit.reloadSum, edit.reloadSummed = [sha256.Size]byte{}, false
	edit.reloadSize, edit.reloadTime, edit.reloadBound = 0, time.Time{}, false
	sum := sha256.Sum256(content)
	// Replace the copy atomically: a failed write must leave the conflicting
	// local edits in place for Keep/Replace rather than truncating them.
	if err := writePrivateAtomic(edit.local, content); err != nil {
		edit.asking, edit.conflicted = false, true
		state.externalOpenError(view, edit.name, fmt.Sprintf(state.messages.Tools.ExtEditReloadWriteFailedFmt, edit.name, err))
		return
	}
	edit.revision, edit.binary, edit.bom = revision, binary, !binary && bytes.HasPrefix(content, externalEditBOM)
	edit.synced, edit.seenSum = sum, sum
	if info, err := os.Stat(edit.local); err == nil {
		edit.seenSize, edit.seenTime = info.Size(), info.ModTime()
	}
	edit.dirty, edit.forceSend, edit.conflicted, edit.asking, edit.remoteDiverged = false, false, false, false, false
	edit.kept = [sha256.Size]byte{}
	edit.invalid, edit.badFile = false, false
	edit.retryAt, edit.retryWait = time.Time{}, 0
	// A look started before this replacement may still return the old edits;
	// bump the generation so that answer is ignored.
	edit.lookGeneration++
	edit.looking, edit.lookAgain = false, false
	view.status = sftpStatus{text: fmt.Sprintf(state.messages.Tools.ExtEditReloadedFmt, edit.name)}
	view.errorText = ""
	// Writing the copy wakes the directory watch; read the settled file on
	// the next pass so it is not mistaken for a new edit.
	state.lookAtExternalEdit(edit, 0)
	if err := state.openWithEditor(state.edits.opening.editor, edit.local, view.detached); err != nil {
		state.externalOpenError(view, edit.name, fmt.Sprintf(state.messages.Tools.ExtEditOpenFailedFmt, edit.name, err))
	}
}

// dropExternalEdits ends the edits of a session (all of them for 0) and removes
// their temporary files.
func (state *State) dropExternalEdits(session uint32) {
	kept := state.edits.list[:0]
	for _, edit := range state.edits.list {
		if session == 0 || edit.session == session {
			closeExternalEdit(&edit)
			_ = os.RemoveAll(edit.dir)
			continue
		}
		kept = append(kept, edit)
	}
	clear(state.edits.list[len(kept):])
	state.edits.list = kept
	if state.edits.opening.active && (session == 0 || state.edits.opening.session == session) {
		state.edits.opening.active, state.edits.opening.worker = false, nil
		state.edits.opening.remaining = nil
	}
}

func isExecutablePathError(err error) bool { return errors.Is(err, app.ErrExecutablePath) }

func (state *State) dropTabExternalEdits(tab *sftpPaneTab) {
	if tab == nil {
		return
	}
	kept := state.edits.list[:0]
	for _, edit := range state.edits.list {
		if edit.originTab == tab || (tab.view != nil && edit.view == tab.view) {
			closeExternalEdit(&edit)
			_ = os.RemoveAll(edit.dir)
			continue
		}
		kept = append(kept, edit)
	}
	clear(state.edits.list[len(kept):])
	state.edits.list = kept
	if state.edits.opening.originTab == tab || (tab.view != nil && state.edits.opening.view == tab.view) {
		state.edits.opening.active, state.edits.opening.worker = false, nil
		state.edits.opening.remaining = nil
		state.edits.opening.origin = nil
		state.edits.opening.originTab = nil
		state.edits.opening.view = nil
	}
}
