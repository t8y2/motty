package workbench

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/term"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
)

type workbenchSFTPRemote struct {
	mu           sync.Mutex
	cwd          string
	entries      map[string][]os.FileInfo
	files        map[string][]byte
	closed       bool
	uploadClosed bool
	reads        []string          // every folder listed, in order
	readDelay    time.Duration     // how long a listing takes
	linkDelay    time.Duration     // how long resolving one link takes
	links        map[string]string // symbolic links: path to target
	renameErrAt  map[string]error  // refuses a particular rename source
	replaceErr   map[string]error  // refuses every rename onto a particular path
	removeErr    error             // refuses every removal while set
	removeErrAt  map[string]error  // refuses a particular path
	unreadable   map[string]bool   // folders whose listing is refused
	missing      map[string]bool   // folders that no longer exist
	onRead       func(dir string)  // runs before a folder is listed, outside the lock
	// removeGate, while set, holds every removal until it is closed, so a
	// test can look at the panel while a deletion is still on the server.
	removeGate chan struct{}
	removeHeld int // removals that reached the gate
}

// holdRemoval waits on the removal gate, outside the lock.
func (remote *workbenchSFTPRemote) holdRemoval() {
	remote.mu.Lock()
	gate := remote.removeGate
	if gate != nil {
		remote.removeHeld++
	}
	remote.mu.Unlock()
	if gate != nil {
		<-gate
	}
}

func (remote *workbenchSFTPRemote) Symlink(target, link string) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.links == nil {
		remote.links = map[string]string{}
	}
	remote.links[link] = target
	remote.putEntryLocked(path.Dir(link), workbenchFileInfo{name: path.Base(link), mode: os.ModeSymlink | 0o777, when: time.Unix(1_700_002_000, 0)})
	return nil
}

func (remote *workbenchSFTPRemote) ReadLink(link string) (string, error) {
	remote.mu.Lock()
	target, ok := remote.links[link]
	delay := remote.linkDelay
	remote.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if ok {
		return target, nil
	}
	return "", os.ErrNotExist
}

func (remote *workbenchSFTPRemote) Stat(name string) (os.FileInfo, error) {
	remote.mu.Lock()
	target, link := remote.links[name]
	remote.mu.Unlock()
	if link {
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(name), target)
		}
		return remote.Stat(target)
	}
	return remote.Lstat(name)
}

func (remote *workbenchSFTPRemote) Getwd() (string, error) { return remote.cwd, nil }
func (remote *workbenchSFTPRemote) ReadDir(path string) ([]os.FileInfo, error) {
	remote.mu.Lock()
	remote.reads = append(remote.reads, path)
	delay, onRead := remote.readDelay, remote.onRead
	remote.mu.Unlock()
	if onRead != nil {
		onRead(path)
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if remote.missing[path] {
		return nil, os.ErrNotExist
	}
	if remote.unreadable[path] {
		return nil, os.ErrPermission
	}

	return append([]os.FileInfo(nil), remote.entries[path]...), nil
}

// readCount is how many times a folder has been listed.
func (remote *workbenchSFTPRemote) readCount(path string) int {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	count := 0
	for _, read := range remote.reads {
		if read == path {
			count++
		}
	}
	return count
}
func (remote *workbenchSFTPRemote) Open(path string) (io.ReadCloser, error) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	content, ok := remote.files[path]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

type workbenchUploadWriter struct {
	remote *workbenchSFTPRemote
	path   string
	bytes.Buffer
}

type workbenchTransferFile struct {
	remote *workbenchSFTPRemote
	path   string
	data   []byte
	offset int64
	write  bool
	closed bool
}

func (file *workbenchTransferFile) Read(destination []byte) (int, error) {
	if file.offset >= int64(len(file.data)) {
		return 0, io.EOF
	}
	count := copy(destination, file.data[file.offset:])
	file.offset += int64(count)
	return count, nil
}

func (file *workbenchTransferFile) Write(source []byte) (int, error) {
	if !file.write {
		return 0, os.ErrPermission
	}
	end := file.offset + int64(len(source))
	if end > int64(len(file.data)) {
		file.data = append(file.data, make([]byte, end-int64(len(file.data)))...)
	}
	copy(file.data[file.offset:end], source)
	file.offset = end
	return len(source), nil
}

func (file *workbenchTransferFile) Seek(offset int64, whence int) (int64, error) {
	next := offset
	switch whence {
	case io.SeekCurrent:
		next = file.offset + offset
	case io.SeekEnd:
		next = int64(len(file.data)) + offset
	}
	if next < 0 {
		return 0, os.ErrInvalid
	}
	file.offset = next
	return next, nil
}

func (file *workbenchTransferFile) Close() error {
	if file.closed {
		return nil
	}
	file.closed = true
	if file.write {
		return file.persist()
	}
	return nil
}

func (file *workbenchTransferFile) Stat() (os.FileInfo, error) {
	return workbenchFileInfo{name: path.Base(file.path), size: int64(len(file.data)), mode: 0o644, when: time.Unix(1_700_001_000, 0)}, nil
}

func (file *workbenchTransferFile) Sync() error {
	if file.write {
		return file.persist()
	}
	return nil
}

func (file *workbenchTransferFile) Truncate(size int64) error {
	if !file.write || size < 0 {
		return os.ErrPermission
	}
	if size < int64(len(file.data)) {
		file.data = file.data[:size]
	} else if size > int64(len(file.data)) {
		file.data = append(file.data, make([]byte, size-int64(len(file.data)))...)
	}
	if file.offset > size {
		file.offset = size
	}
	return nil
}

func (file *workbenchTransferFile) persist() error {
	file.remote.mu.Lock()
	defer file.remote.mu.Unlock()
	parent := path.Dir(file.path)
	if _, ok := file.remote.entries[parent]; !ok {
		return os.ErrNotExist
	}
	content := append([]byte(nil), file.data...)
	file.remote.files[file.path] = content
	file.remote.putEntryLocked(parent, workbenchFileInfo{name: path.Base(file.path), size: int64(len(content)), mode: 0o644, when: time.Unix(1_700_001_000, 0)})
	file.remote.uploadClosed = true
	return nil
}

func (writer *workbenchUploadWriter) Close() error {
	writer.remote.mu.Lock()
	defer writer.remote.mu.Unlock()
	parent := path.Dir(writer.path)
	if _, ok := writer.remote.entries[parent]; !ok {
		return os.ErrNotExist
	}
	content := append([]byte(nil), writer.Bytes()...)
	writer.remote.files[writer.path] = content
	writer.remote.putEntryLocked(parent, workbenchFileInfo{name: path.Base(writer.path), size: int64(len(content)), mode: 0o644, when: time.Unix(1_700_001_000, 0)})
	writer.remote.uploadClosed = true
	return nil
}

func (remote *workbenchSFTPRemote) Create(remotePath string) (io.WriteCloser, error) {
	return &workbenchUploadWriter{remote: remote, path: remotePath}, nil
}

func (remote *workbenchSFTPRemote) OpenTransferFile(remotePath string, flags int) (sftpclient.TransferFile, error) {
	remote.mu.Lock()
	content, exists := remote.files[remotePath]
	remote.mu.Unlock()
	if flags&os.O_EXCL != 0 && exists {
		return nil, os.ErrExist
	}
	if flags == os.O_RDONLY && !exists {
		return nil, os.ErrNotExist
	}
	return &workbenchTransferFile{
		remote: remote, path: remotePath, data: append([]byte(nil), content...), write: flags != os.O_RDONLY,
	}, nil
}

func (remote *workbenchSFTPRemote) Lstat(remotePath string) (os.FileInfo, error) {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if children, ok := remote.entries[remotePath]; ok {
		_ = children
		return workbenchFileInfo{name: path.Base(remotePath), mode: os.ModeDir | 0o755, when: time.Unix(1_700_001_100, 0)}, nil
	}
	for _, item := range remote.entries[path.Dir(remotePath)] {
		if item.Name() == path.Base(remotePath) {
			return item, nil
		}
	}
	return nil, os.ErrNotExist
}

func (remote *workbenchSFTPRemote) PosixRename(oldPath, newPath string) error {
	return remote.Rename(oldPath, newPath)
}

func (remote *workbenchSFTPRemote) Mkdir(remotePath string) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if _, ok := remote.entries[remotePath]; ok {
		return os.ErrExist
	}
	parent := path.Dir(remotePath)
	if _, ok := remote.entries[parent]; !ok {
		return os.ErrNotExist
	}
	remote.entries[remotePath] = []os.FileInfo{}
	remote.putEntryLocked(parent, workbenchFileInfo{name: path.Base(remotePath), mode: os.ModeDir | 0o755, when: time.Unix(1_700_001_100, 0)})
	return nil
}

func (remote *workbenchSFTPRemote) Rename(oldPath, newPath string) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if err := remote.renameErrAt[oldPath]; err != nil {
		return err
	}
	if err := remote.replaceErr[newPath]; err != nil {
		return err
	}
	entry, ok := remote.removeEntryLocked(path.Dir(oldPath), path.Base(oldPath))
	if !ok {
		return os.ErrNotExist
	}
	if _, ok := remote.entries[path.Dir(newPath)]; !ok {
		remote.putEntryLocked(path.Dir(oldPath), entry)
		return os.ErrNotExist
	}
	entry.name = path.Base(newPath)
	remote.putEntryLocked(path.Dir(newPath), entry)
	if content, ok := remote.files[oldPath]; ok {
		delete(remote.files, oldPath)
		remote.files[newPath] = content
	}
	if children, ok := remote.entries[oldPath]; ok {
		delete(remote.entries, oldPath)
		remote.entries[newPath] = children
	}
	return nil
}

func (remote *workbenchSFTPRemote) Remove(remotePath string) error {
	remote.holdRemoval()
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if err := remote.removeErrAt[remotePath]; err != nil {
		return err
	}
	if remote.removeErr != nil {
		return remote.removeErr
	}
	if _, ok := remote.links[remotePath]; ok {

		delete(remote.links, remotePath)
		remote.removeEntryLocked(path.Dir(remotePath), path.Base(remotePath))
		return nil
	}
	if _, ok := remote.files[remotePath]; !ok {
		return os.ErrNotExist
	}
	delete(remote.files, remotePath)
	remote.removeEntryLocked(path.Dir(remotePath), path.Base(remotePath))
	return nil
}

func (remote *workbenchSFTPRemote) RemoveDirectory(remotePath string) error {
	remote.holdRemoval()
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if err := remote.removeErrAt[remotePath]; err != nil {
		return err
	}
	if remote.removeErr != nil {
		return remote.removeErr
	}
	children, ok := remote.entries[remotePath]
	if !ok {
		return os.ErrNotExist
	}
	if len(children) != 0 {
		return errors.New("directory not empty")
	}
	delete(remote.entries, remotePath)
	remote.removeEntryLocked(path.Dir(remotePath), path.Base(remotePath))
	return nil
}

func (remote *workbenchSFTPRemote) Chmod(remotePath string, mode os.FileMode) error {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	parent, name := path.Dir(remotePath), path.Base(remotePath)
	entries := remote.entries[parent]
	for index, item := range entries {
		if item.Name() != name {
			continue
		}
		info := item.(workbenchFileInfo)
		info.mode = info.mode.Type() | mode.Perm()
		entries[index] = info
		return nil
	}
	return os.ErrNotExist
}

func (remote *workbenchSFTPRemote) putEntryLocked(parent string, next workbenchFileInfo) {
	entries := remote.entries[parent]
	for index, item := range entries {
		if item.Name() == next.name {
			entries[index] = next
			remote.entries[parent] = entries
			return
		}
	}
	remote.entries[parent] = append(entries, next)
}

func (remote *workbenchSFTPRemote) removeEntryLocked(parent, name string) (workbenchFileInfo, bool) {
	entries := remote.entries[parent]
	for index, item := range entries {
		if item.Name() != name {
			continue
		}
		info := item.(workbenchFileInfo)
		remote.entries[parent] = append(entries[:index], entries[index+1:]...)
		return info, true
	}
	return workbenchFileInfo{}, false
}
func (remote *workbenchSFTPRemote) Close() error {
	remote.mu.Lock()
	remote.closed = true
	remote.mu.Unlock()
	return nil
}

// isClosed reports whether Close has run. Close may run on another goroutine,
// such as a worker's detached close, so the flag is read under the lock.
func (remote *workbenchSFTPRemote) isClosed() bool {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	return remote.closed
}

// Share lets a document pool serve this backend to many documents at once, as
// the real SFTP backend does: a lease closes without closing the fixture, and
// the fixture closes with the last one.
func (remote *workbenchSFTPRemote) Share(pool *sftpclient.Shared) sftpclient.Remote {
	return &sharedWorkbenchSFTPRemote{workbenchSFTPRemote: remote, pool: pool}
}

type sharedWorkbenchSFTPRemote struct {
	*workbenchSFTPRemote
	pool *sftpclient.Shared
}

func (remote *sharedWorkbenchSFTPRemote) Close() error { return remote.pool.Release() }

type workbenchFileInfo struct {
	name string
	size int64
	mode os.FileMode
	when time.Time
}

func (info workbenchFileInfo) Name() string       { return info.name }
func (info workbenchFileInfo) Size() int64        { return info.size }
func (info workbenchFileInfo) Mode() os.FileMode  { return info.mode }
func (info workbenchFileInfo) ModTime() time.Time { return info.when }
func (info workbenchFileInfo) IsDir() bool        { return info.mode.IsDir() }
func (info workbenchFileInfo) Sys() any           { return nil }

func testSFTPRemote() *workbenchSFTPRemote {
	return &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {
				workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644, when: time.Unix(1_700_000_000, 0)},
				workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_100, 0)},
			},
			"/home/test/docs": {
				workbenchFileInfo{name: "guide.md", size: 7, mode: 0o644, when: time.Unix(1_700_000_200, 0)},
			},
		},
		files: map[string][]byte{
			"/home/test/notes.txt":     []byte("hello world"),
			"/home/test/docs/guide.md": []byte("guide\n"),
		},
	}
}

func openTestSFTP(t testing.TB) (*State, *Session, *fakeConn, *workbenchSFTPRemote) {
	t.Helper()
	state, _, fake, _ := liveSession(t)
	remote := testSFTPRemote()
	fake.mu.Lock()
	fake.sftp = remote
	fake.mu.Unlock()
	state.Click(hitSFTPOpen)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 2 })
	t.Cleanup(func() { state.closeSFTP(session) })
	return state, session, fake, remote
}

func waitSFTP(t testing.TB, state *State, session *Session, ready func(*sftpView) bool) {
	t.Helper()
	deadline := time.Now().Add(waitBudget())
	for time.Now().Before(deadline) {
		state.Wake()
		if session.files != nil && ready(session.files) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	if session.files == nil {
		t.Fatal("SFTP state did not settle: no file view")
	}
	t.Fatalf("SFTP state did not settle: path=%q rows=%d busy=%t operation=%v status=%q error=%q waiting=%q prefetching=%d",
		session.files.path, len(session.files.rows), session.files.busy, session.files.operation,
		session.files.status.text, session.files.errorText, session.files.waiting, len(session.files.prefetching))
}

func sftpRowIndex(t testing.TB, view *sftpView, name string) int {
	t.Helper()
	for index := range view.rows {
		if view.rows[index].entry.Name == name {
			return index
		}
	}
	t.Fatalf("SFTP row %q not found in %+v", name, view.rows)
	return -1
}

func clickSFTPRow(t testing.TB, state *State, view *sftpView, name string) gfx.ID {
	t.Helper()
	index := sftpRowIndex(t, view, name)
	id := hitSFTPEntryList.At(index - view.first)
	state.Click(id)
	return id
}

// sftpListRowID is the window identity of a painted row of the folder's Viva
// List. The List names its rows itself, so a test that finds one in a painted
// snapshot asks the last paint for it.
func sftpListRowID(t testing.TB, folder *sftpFolder, index int) gfx.ID {
	t.Helper()
	if folder.listRowsScope.IsZero() {
		t.Fatal("the file list has not been painted")
	}
	return contextID(folder.listRowsScope.At(index))
}

func replaceSFTPDialogText(t testing.TB, state *State, value string) {
	t.Helper()
	editor := state.EditorFor(hitSFTPDialogField)
	if editor == nil {
		t.Fatal("SFTP dialog field has no editor")
	}
	editor.SetSelection(text.Range{End: editor.RuneCount()})
	editor.Insert(value)
}

func TestSFTPBrowseAndDownload(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.sftpDownloadDirectory = ""
	if view.path != "/home/test" || view.rows[0].entry.Name != "docs" || view.rows[1].entry.Name != "notes.txt" {
		t.Fatalf("initial listing = %q %+v", view.path, view.rows)
	}

	rowID := clickSFTPRow(t, state, view, "docs")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: rowID}); !result.Handled || !result.Repaint {
		t.Fatalf("open directory key result = %+v", result)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	if len(view.rows) != 1 || view.rows[0].entry.Name != "guide.md" {
		t.Fatalf("docs listing = %+v", view.rows)
	}
	state.Click(hitSFTPUp)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })

	target := filepath.Join(t.TempDir(), "notes.txt")
	var requested app.SaveFileOptions
	state.options.SaveFile = func(options app.SaveFileOptions) (string, error) {
		requested = options
		return target, nil
	}
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) {
		t.Fatal("unexpected OpenDirectory for single-file download")
		return "", app.ErrCanceled
	}
	pressSFTPRow(state, view, 1, 0)
	state.Click(hitSFTPDownload)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "hello world" {
		t.Fatalf("download = %q, %v", content, err)
	}
	if requested.SuggestedName != "notes.txt" || requested.DefaultExtension != "txt" {
		t.Fatalf("save options = %+v", requested)
	}
}

func TestSFTPUploadUsesOpenFilesAndRefreshesDirectory(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	localPath := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(localPath, []byte("uploaded payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	var requested app.OpenFileOptions
	state.options.OpenFiles = func(options app.OpenFileOptions) ([]string, error) {
		requested = options
		return []string{localPath}, nil
	}

	state.Click(hitSFTPUpload)
	if session.files.busy || !strings.Contains(session.files.status.text, "upload.bin") {
		t.Fatalf("upload did not enter queue: %+v", session.files)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "upload.bin") >= 0
	})
	if requested.Title != state.messages.SFTPUploadTitle || !requested.AllowMultiple {
		t.Fatalf("open file options = %+v", requested)
	}
	remote.mu.Lock()
	content := append([]byte(nil), remote.files["/home/test/upload.bin"]...)
	closed := remote.uploadClosed
	remote.mu.Unlock()
	if string(content) != "uploaded payload" || !closed {
		t.Fatalf("uploaded content = %q, closed = %v", content, closed)
	}
	if !strings.Contains(session.files.status.text, "/home/test/upload.bin") {
		t.Fatalf("upload completion status = %q", session.files.status.text)
	}
}

func TestSFTPUploadPickerStartsInLastSelectedDirectory(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	directory := t.TempDir()
	source := filepath.Join(directory, "source.txt")
	if err := os.WriteFile(source, []byte("upload"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(options app.OpenFileOptions) ([]string, error) {
		if options.InitialDirectory != "" {
			t.Fatalf("first upload starts in %q, want the native default", options.InitialDirectory)
		}
		return []string{source}, nil
	}
	state.Click(hitSFTPUpload)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "source.txt") >= 0
	})

	browsing := t.TempDir()
	state.rememberSFTPLastLocal(session.host, session.Address, browsing)
	restarted := newTestState(t, state.options)
	state.sftpLastDirs = restarted.sftpLastDirs
	if got := state.lastSFTPLocalDir(session.host, session.Address); !sameLocalFolder(got, browsing) {
		t.Fatalf("local browsing directory after upload = %q, want %q", got, browsing)
	}
	unrelated := Host{CatalogID: "unrelated", Protocol: protocolSSH}
	if got := state.lastSFTPUploadDir(unrelated, "other:22"); got != "" {
		t.Fatalf("unrelated host starts in %q, want the native default", got)
	}
	pickerCalled := false
	state.options.OpenDirectories = func(options app.OpenDirectoryOptions) ([]string, error) {
		pickerCalled = true
		if !sameLocalFolder(options.InitialDirectory, directory) {
			t.Fatalf("folder upload starts in %q, want %q", options.InitialDirectory, directory)
		}
		return nil, app.ErrCanceled
	}
	state.Click(hitSFTPUploadDirectory)
	if !pickerCalled {
		t.Fatal("folder upload picker was not opened")
	}
	if got := state.lastSFTPUploadDir(session.host, session.Address); !sameLocalFolder(got, directory) {
		t.Fatalf("canceled picker changed the remembered directory to %q", got)
	}

	if err := os.RemoveAll(directory); err != nil {
		t.Fatal(err)
	}
	pickerCalled = false
	state.options.OpenFiles = func(options app.OpenFileOptions) ([]string, error) {
		pickerCalled = true
		if options.InitialDirectory != "" {
			t.Fatalf("picker starts in the removed directory %q", options.InitialDirectory)
		}
		return nil, app.ErrCanceled
	}
	state.Click(hitSFTPUpload)
	if !pickerCalled {
		t.Fatal("file upload picker was not opened after the previous directory was removed")
	}
}

func TestSFTPMultiSelectDownloadsFilesAndDirectories(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.sftpDownloadDirectory = ""
	destination := t.TempDir()
	state.options.OpenDirectory = func(options app.OpenDirectoryOptions) (string, error) {
		if options.Title != state.messages.SFTPDownloadDirectoryTitle {
			t.Fatalf("directory title = %q", options.Title)
		}
		return destination, nil
	}
	clickSFTPRow(t, state, view, "docs")
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPDownload)
	if len(view.transfers) != 2 || view.busy {
		t.Fatalf("queued transfers = %+v, busy = %t", view.transfers, view.busy)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 2 && view.transfers[0].State == sftpclient.TransferCompleted && view.transfers[1].State == sftpclient.TransferCompleted
	})
	if content, err := os.ReadFile(filepath.Join(destination, "notes.txt")); err != nil || string(content) != "hello world" {
		t.Fatalf("notes download = %q, %v", content, err)
	}
	if content, err := os.ReadFile(filepath.Join(destination, "docs", "guide.md")); err != nil || string(content) != "guide\n" {
		t.Fatalf("directory download = %q, %v", content, err)
	}
}

func TestSFTPUploadsMultipleFilesAndDirectories(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	first := filepath.Join(t.TempDir(), "first.txt")
	second := filepath.Join(t.TempDir(), "second.txt")
	if err := os.WriteFile(first, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenFiles = func(options app.OpenFileOptions) ([]string, error) {
		if !options.AllowMultiple {
			t.Fatal("multi-file upload did not request multiple selection")
		}
		return []string{first, second}, nil
	}
	state.Click(hitSFTPUpload)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 2 && view.transfers[0].State == sftpclient.TransferCompleted && view.transfers[1].State == sftpclient.TransferCompleted && !view.busy
	})

	directory := filepath.Join(t.TempDir(), "bundle")
	if err := os.MkdirAll(filepath.Join(directory, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "nested", "data.bin"), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(directory), "项目 B")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "other.txt"), []byte("second folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.OpenDirectories = func(options app.OpenDirectoryOptions) ([]string, error) {
		if options.Title != state.messages.SFTPUploadDirectoryTitle {
			t.Fatalf("upload directory title = %q", options.Title)
		}
		return []string{directory, other}, nil
	}
	state.Click(hitSFTPUploadDirectory)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return len(view.transfers) == 4 && view.transfers[2].State == sftpclient.TransferCompleted &&
			view.transfers[3].State == sftpclient.TransferCompleted && !view.busy
	})
	remote.mu.Lock()
	firstContent := string(remote.files["/home/test/first.txt"])
	secondContent := string(remote.files["/home/test/second.txt"])
	nestedContent := string(remote.files["/home/test/bundle/nested/data.bin"])
	otherContent := string(remote.files["/home/test/项目 B/other.txt"])
	remote.mu.Unlock()
	if firstContent != "first" || secondContent != "second" || nestedContent != "nested" {
		t.Fatalf("uploaded contents = %q, %q, %q", firstContent, secondContent, nestedContent)
	}
	if otherContent != "second folder" {
		t.Fatalf("second folder content = %q", otherContent)
	}
}

func TestSFTPUploadConflictOffersBulkChoicesOnlyForABatch(t *testing.T) {
	t.Run("single file", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		local := filepath.Join(t.TempDir(), "notes.txt")
		if err := os.WriteFile(local, []byte("updated\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{local}, nil }
		state.Click(hitSFTPUpload)
		waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
		canvas, texts := paintedTexts(state)
		if !hasHit(canvas, hitTransferConflictCancel) || !hasHit(canvas, hitTransferConflictReplace) || !hasHit(canvas, hitTransferConflictKeepBoth) {
			t.Fatalf("single conflict actions = %v, want cancel, replace and keep both", canvas.Hits())
		}
		if hasHit(canvas, hitTransferConflictSkipAll) || hasHit(canvas, hitTransferConflictReplaceAll) {
			t.Fatal("a single conflict must not offer bulk choices")
		}
		joined := strings.Join(texts, " ")
		if !strings.Contains(joined, "notes.txt already exists") || strings.Contains(joined, "may also conflict") || strings.Contains(joined, "Pending conflicts") {
			t.Fatalf("single conflict texts = %q", joined)
		}
	})

	for _, name := range []string{"docs", "notes.txt"} {
		t.Run("folder onto "+name, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			local := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(local, 0o755); err != nil {
				t.Fatal(err)
			}
			state.options.OpenDirectories = func(app.OpenDirectoryOptions) ([]string, error) { return []string{local}, nil }
			state.Click(hitSFTPUploadDirectory)
			waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
			canvas, texts := paintedTexts(state)
			joined := strings.Join(texts, " ")
			m := state.messages.Transfers
			if name == "docs" {
				if !strings.Contains(joined, m.FolderConflictTitle) || !strings.Contains(joined, fmt.Sprintf(m.FolderMergeFmt, name)) ||
					!strings.Contains(joined, m.MergeAndReplace) || hasHit(canvas, hitTransferConflictKeepBoth) ||
					hasHit(canvas, hitTransferConflictSkipAll) || hasHit(canvas, hitTransferConflictReplaceAll) {
					t.Fatalf("single folder conflict: %q", joined)
				}
			} else if strings.Contains(joined, m.MergeAndReplace) || strings.Contains(joined, m.FolderConflictTitle) {
				t.Fatalf("a folder cannot be merged into a file: %q", joined)
			}
			state.Click(hitTransferConflictCancel)
		})
	}

	t.Run("upload batch", func(t *testing.T) {
		state, session, _, remote := openTestSFTP(t)
		view := session.files
		root := t.TempDir()
		docs, other := filepath.Join(root, "docs"), filepath.Join(root, "other")
		for _, dir := range []string{docs, other} {
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(docs, "guide.md"), []byte("EDIT!\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := remote.Mkdir("/home/test/other"); err != nil {
			t.Fatal(err)
		}
		view.worker.SetParallel(1)
		state.options.OpenDirectories = func(app.OpenDirectoryOptions) ([]string, error) { return []string{other, docs}, nil }
		remote.mu.Lock()
		state.Click(hitSFTPUploadDirectory)
		count := len(state.transfers.entries)
		paused := count >= 2 && view.worker.Pause(state.transfers.entries[count-1].snapshot.ID)
		remote.mu.Unlock()
		if !paused {
			t.Fatal("could not hold the second upload")
		}
		waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
		canvas, texts := paintedTexts(state)
		if !hasHit(canvas, hitTransferConflictSkipAll) || !hasHit(canvas, hitTransferConflictReplaceAll) {
			t.Fatalf("batch conflict actions = %v, want bulk choices", canvas.Hits())
		}
		joined := strings.Join(texts, " ")
		if !strings.Contains(joined, state.messages.Transfers.MergeAndReplace) || !strings.Contains(joined, "1 more in this upload") {
			t.Fatalf("batch conflict texts = %q", joined)
		}

		// With longer translations the first button used to spill out of
		// the left side of the dialog. Its row must fit inside the header.
		state.language, state.messages = i18n.Russian, i18n.For(i18n.Russian)
		canvas, _ = paintedTexts(state)
		cancel, ok := hitByID(canvas, hitTransferConflictCancel)
		if !ok {
			t.Fatal("missing cancel button")
		}
		var header gfx.Rect
		for _, text := range canvas.Texts() {
			if text.Value == state.messages.Transfers.FolderConflictTitle {
				header = text.Bounds
				break
			}
		}
		if header.Width == 0 || cancel.Bounds.X < header.X {
			t.Fatalf("cancel button outside folder prompt: button=%v header=%v", cancel.Bounds, header)
		}
		state.Click(hitTransferConflictCancel)
	})
}

func TestSFTPFolderReuploadReportsSkippedFiles(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	root := t.TempDir()
	docs, other := filepath.Join(root, "docs"), filepath.Join(root, "other")
	for _, dir := range []string{docs, other} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := remote.Mkdir("/home/test/other"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "guide.md"), []byte("EDIT!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pick := []string{other, docs}
	state.options.OpenDirectories = func(app.OpenDirectoryOptions) ([]string, error) { return pick, nil }
	// Keep docs queued until the first folder's conflict has been answered.
	view.worker.SetParallel(1)
	remote.mu.Lock()
	state.Click(hitSFTPUploadDirectory)
	paused := len(view.transfers) == 2 && view.worker.Pause(view.transfers[1].ID)
	remote.mu.Unlock()
	if !paused {
		t.Fatal("could not hold the second upload")
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
	if len(view.conflictPrompt.targets) != 1 || len(view.conflictPrompt.pending) != 1 {
		t.Fatalf("expected one conflict and one pending upload: %+v", view.conflictPrompt)
	}
	state.Click(hitTransferConflictSkipAll)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return !v.busy && state.transfers.entries[0].snapshot.State == sftpclient.TransferCompleted
	})
	if !view.worker.Resume(state.transfers.entries[1].snapshot.ID) {
		t.Fatal("could not resume the second upload")
	}
	m := state.messages.Transfers
	check := func(index, wantFiles int, wantStatus, wantSize string) {
		t.Helper()
		waitSFTP(t, state, session, func(v *sftpView) bool {
			if state.transferConflictView() != nil {
				t.Fatal("unexpected additional conflict prompt")
			}
			return !v.busy && state.transfers.entries[index].snapshot.State == sftpclient.TransferCompleted &&
				strings.Contains(v.status.text, "/home/test/docs")
		})
		entry := &state.transfers.entries[index]
		if entry.status != wantStatus || entry.size != wantSize || entry.amount != wantSize || !strings.Contains(view.status.text, wantStatus) {
			t.Errorf("center = %q %q, panel = %q, want %q %q", entry.status, entry.size, view.status.text, wantStatus, wantSize)
		}
		if entry.snapshot.Files.Len() != wantFiles {
			t.Fatalf("got %d details, want %d", entry.snapshot.Files.Len(), wantFiles)
		}
		for i := 0; i < entry.snapshot.Files.Len(); i++ {
			file, _ := entry.snapshot.Files.At(i)
			want := m.Completed
			if file.Path == "guide.md" {
				want = m.Skipped
			}
			if label := state.transferFileLabel(entry, file); label != want {
				t.Errorf("%s marked %q, want %q", file.Path, label, want)
			}
		}
		remote.mu.Lock()
		defer remote.mu.Unlock()
		if got := string(remote.files["/home/test/docs/guide.md"]); got != "guide\n" {
			t.Errorf("skipped guide was overwritten: %q", got)
		}
		if wantFiles == 2 && string(remote.files["/home/test/docs/new.txt"]) != "new" {
			t.Error("missing new file")
		}
	}
	check(1, 1, m.Skipped, "0 B")

	// Each subsequent batch needs a fresh choice, including a mixed merge.
	pick = []string{docs}
	if err := os.WriteFile(filepath.Join(docs, "new.txt"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSFTPUploadDirectory)
	waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
	state.Click(hitTransferConflictSkipAll)
	check(2, 2, fmt.Sprintf(m.UploadMixedFmt, 1, 1), "3 B")
	state.Click(hitSFTPUploadDirectory)
	waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
	state.Click(hitTransferConflictReplace)
	waitSFTP(t, state, session, func(v *sftpView) bool {
		return !v.busy && state.transfers.entries[3].snapshot.State == sftpclient.TransferCompleted
	})
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if got := string(remote.files["/home/test/docs/guide.md"]); got != "EDIT!\n" {
		t.Errorf("replacement = %q", got)
	}
}

func TestSFTPUploadKeepsAnErrorWhenAnotherFolderIsQueued(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	view.adoptSFTPFilenameEncoding("GBK")
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "📁"), filepath.Join(dir, "docs-batch")}
	for _, name := range paths {
		if err := os.Mkdir(name, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	state.options.OpenDirectories = func(app.OpenDirectoryOptions) ([]string, error) { return paths, nil }
	state.Click(hitSFTPUploadDirectory)
	if len(view.transfers) != 1 || !strings.Contains(view.errorText, "📁") {
		t.Fatalf("queued %d transfers, error = %q", len(view.transfers), view.errorText)
	}
}

// Opening the source is after the worker's initial destination check.
type changingDownloadRemote struct {
	*workbenchSFTPRemote
	change func() error
}

func (r *changingDownloadRemote) OpenTransferFile(name string, flags int) (sftpclient.TransferFile, error) {
	if r.change != nil {
		err := r.change()
		r.change = nil
		if err != nil {
			return nil, err
		}
	}
	return r.workbenchSFTPRemote.OpenTransferFile(name, flags)
}

// Exercise the picked-file policy on every platform without a native picker.
// The local file disappears after approval, while the worker reads the source.
func TestSFTPPickedDownloadRemovedDuringTransfer(t *testing.T) {
	for _, choice := range []string{"cancel", "skip", "recreate", "occupied again"} {
		t.Run(choice, func(t *testing.T) {
			state, session, _, remote := openTestSFTP(t)
			view := session.files
			dst := filepath.Join(t.TempDir(), "custom.txt")
			if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			source := &changingDownloadRemote{workbenchSFTPRemote: remote, change: func() error { return os.Remove(dst) }}
			view.worker.Close()
			view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return source, nil }, nil)
			state.queueSFTPDownloads(view, []sftpDownloadRequest{{
				view: view, remoteDir: view.path, entry: sftpclient.Entry{Name: "notes.txt"},
				localPath: dst, target: &sftpclient.DownloadTarget{},
			}})
			state.Click(hitSFTPDialogReplace)
			waitConflict := func() {
				t.Helper()
				waitSFTP(t, state, session, func(v *sftpView) bool { return state.transferConflictView() == v })
			}
			waitConflict()
			canvas, texts := paintedTexts(state)
			m := state.messages.Transfers
			if !contains(texts, m.DestinationRemoved) || !contains(texts, fmt.Sprintf(m.RecreateFmt, filepath.Base(dst))) ||
				!contains(texts, m.Recreate) || !hasHit(canvas, hitTransferConflictCancel) {
				t.Fatalf("unexpected prompt for a deleted file: %v", texts)
			}
			switch choice {
			case "cancel":
				state.Click(hitTransferConflictCancel)
				if _, err := os.Lstat(dst); !os.IsNotExist(err) || state.transferConflictView() != nil {
					t.Fatalf("cancel should leave the destination absent: %v", err)
				}
			case "skip":
				state.Click(hitTransferConflictCancel)
				state.transfers.open, state.transfers.compact = true, false
				skip := hitTransfersSkip.At(state.transfers.entries[0].id)
				canvas, _ := paintedTexts(state)
				if !hasHit(canvas, skip) {
					t.Fatal("missing skip action")
				}
				state.Click(skip)
				// The worker wakes the view once for the final snapshot and
				// again when it publishes the result that sets the status.
				waitSFTP(t, state, session, func(v *sftpView) bool {
					return (v.transfers[0].State == sftpclient.TransferCompleted && v.status.text == m.Skipped) ||
						state.transferConflictView() != nil
				})
				entry := state.transfers.entries[0]
				if view.status.text != m.Skipped || entry.status != m.Skipped || transferCanReveal(entry.snapshot) || state.transferConflictView() != nil {
					t.Fatalf("skip: status=%q row=%q conflict=%v", view.status.text, entry.status, entry.snapshot.Conflict)
				}
				if _, err := os.Lstat(dst); !os.IsNotExist(err) {
					t.Fatalf("skip should leave the destination absent: %v", err)
				}
			case "recreate":
				state.Click(hitTransferConflictReplace)
				waitSFTP(t, state, session, func(v *sftpView) bool {
					return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
				})
				if got, err := os.ReadFile(dst); err != nil || string(got) != "hello world" {
					t.Fatalf("recreated file = %q, %v", got, err)
				}
			case "occupied again":
				if err := os.WriteFile(dst, []byte("another file"), 0600); err != nil {
					t.Fatal(err)
				}
				state.Click(hitTransferConflictReplace)
				waitConflict()
				_, texts = paintedTexts(state)
				if !contains(texts, state.messages.Transfers.ConflictTitle) {
					t.Fatalf("expected a fresh overwrite decision: %v", texts)
				}
				if got, err := os.ReadFile(dst); err != nil || string(got) != "another file" {
					t.Fatalf("recreation replaced a new file: %q, %v", got, err)
				}
			}
		})
	}
}

// Supply the Windows Save As selection directly so other platforms can
// exercise the same decisions with real links, without a native picker.
func TestSFTPSaveAsFileSymlink(t *testing.T) {
	for _, choice := range []string{"keep both", "cancel", "replace", "link takes numbered copy"} {
		t.Run(choice, func(t *testing.T) {
			dir := t.TempDir()
			original := filepath.Join(dir, "source.txt")
			picked := filepath.Join(dir, "report.txt")
			first := filepath.Join(dir, "report (1).txt")
			second := filepath.Join(dir, "report (2).txt")
			if err := os.WriteFile(original, []byte("local"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(original, picked); err != nil {
				if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) { // ERROR_PRIVILEGE_NOT_HELD
					t.Skipf("cannot create a symlink: %v", err)
				}
				t.Fatal(err)
			}
			state, session, _, remote := openTestSFTP(t)
			view := session.files
			if choice == "link takes numbered copy" {
				source := &changingDownloadRemote{workbenchSFTPRemote: remote, change: func() error { return os.Symlink(original, first) }}
				view.worker.Close()
				view.worker = sftpclient.NewWorker(func() (sftpclient.Remote, error) { return source, nil }, nil)
			}
			state.queueSFTPDownloads(view, []sftpDownloadRequest{{
				view: view, remoteDir: view.path, entry: sftpclient.Entry{Name: "notes.txt"},
				localPath: picked, target: &sftpclient.DownloadTarget{},
			}})
			canvas, _ := paintedTexts(state)
			if !hasHit(canvas, hitSFTPDialogCancel) || !hasHit(canvas, hitSFTPDialogReplace) || !hasHit(canvas, hitSFTPDialogSubmit) {
				t.Fatalf("missing conflict choices: %q", view.errorText)
			}
			checkLink := func(name string) {
				t.Helper()
				if got, err := os.Readlink(name); err != nil || got != original {
					t.Fatalf("link = %q, %v", got, err)
				}
			}
			checkFile := func(name, want string) {
				t.Helper()
				if got, err := os.ReadFile(name); err != nil || string(got) != want {
					t.Fatalf("%s = %q, %v", name, got, err)
				}
			}
			switch choice {
			case "keep both":
				// Another file claims (1) while the prompt is open.
				if err := os.WriteFile(first, []byte("taken"), 0600); err != nil {
					t.Fatal(err)
				}
				state.Click(hitSFTPDialogSubmit)
				waitSFTP(t, state, session, func(v *sftpView) bool {
					return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
				})
				checkFile(first, "taken")
				checkFile(second, "hello world")
			case "cancel", "replace":
				want := ""
				if choice == "cancel" {
					state.Click(hitSFTPDialogCancel)
				} else {
					state.Click(hitSFTPDialogReplace)
					want = fmt.Sprintf(state.messages.SFTPErrorFmt, state.messages.SFTPErrDownloadSymlink)
				}
				if _, err := os.Lstat(first); !os.IsNotExist(err) || len(view.transfers) != 0 || view.errorText != want {
					t.Fatalf("unexpected transfer or error: %v %q", view.transfers, view.errorText)
				}
			case "link takes numbered copy":
				state.Click(hitSFTPDialogSubmit)
				msg := state.messages.SFTPErrDownloadSymlink
				wantError := fmt.Sprintf(state.messages.SFTPErrorFmt, msg)
				waitSFTP(t, state, session, func(v *sftpView) bool {
					return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferFailed && v.errorText == wantError
				})
				checkLink(first)
				if view.errorText != wantError || state.transfers.entries[0].snapshot.Error != msg {
					t.Fatalf("panel %q, row %q", view.errorText, state.transfers.entries[0].snapshot.Error)
				}
			}
			checkLink(picked)
			checkFile(original, "local")
			if view.dialog != sftpDialogNone || state.transferConflictView() != nil {
				t.Fatal("unexpected second prompt")
			}
		})
	}
}

func TestSFTPSaveAsKeepsBothWithoutANativeOverwritePrompt(t *testing.T) {
	for _, directory := range []string{"", "invalid-relative-directory"} {
		t.Run("directory="+directory, func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			view := session.files
			state.sftpDownloadDirectory = directory
			dir := t.TempDir()
			target := filepath.Join(dir, "chosen.txt")
			if err := os.WriteFile(target, []byte("local"), 0o600); err != nil {
				t.Fatal(err)
			}
			var picker app.SaveFileOptions
			state.options.SaveFile = func(options app.SaveFileOptions) (string, error) {
				picker = options
				return target, nil
			}
			clickSFTPRow(t, state, view, "notes.txt")
			state.Click(hitSFTPDownload)
			if picker.ApplicationHandlesOverwrite != (runtime.GOOS == "windows") ||
				view.dialog != sftpDialogDownloadConflict || view.downloadConflictName != "chosen.txt" || len(view.transfers) != 0 {
				t.Fatalf("picker=%+v dialog=%v conflict=%q transfers=%v", picker, view.dialog, view.downloadConflictName, view.transfers)
			}
			state.Click(hitSFTPDialogSubmit)
			waitSFTP(t, state, session, func(v *sftpView) bool {
				return len(v.transfers) == 1 && v.transfers[0].State == sftpclient.TransferCompleted
			})
			if data, err := os.ReadFile(target); err != nil || string(data) != "local" {
				t.Fatalf("original = %q, %v", data, err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, "chosen (1).txt")); err != nil || string(data) != "hello world" {
				t.Fatalf("numbered copy = %q, %v", data, err)
			}
		})
	}
}

func TestSFTPOverwriteRequiresConfirmationThenReplaces(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	state.sftpDownloadDirectory = ""
	target := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(target, []byte("do not replace yet"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return target, nil }
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPDownload)
	if view.dialog != sftpDialogDownloadConflict || len(view.transfers) != 0 {
		t.Fatalf("expected the conflict prompt first: dialog=%v transfers=%+v", view.dialog, view.transfers)
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "do not replace yet" {
		t.Fatalf("destination changed before confirmation: %q, %v", content, err)
	}
	state.Click(hitSFTPDialogReplace)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.dialog == sftpDialogNone && len(view.transfers) == 1 && view.transfers[0].State == sftpclient.TransferCompleted
	})
	if content, err := os.ReadFile(target); err != nil || string(content) != "hello world" {
		t.Fatalf("confirmed replacement = %q, %v", content, err)
	}
}

func sftpRowIndexOrNegative(view *sftpView, name string) int {
	for index := range view.rows {
		if view.rows[index].entry.Name == name {
			return index
		}
	}
	return -1
}

func TestSFTPCreateRenameChmodAndRefresh(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files

	state.Click(hitSFTPNewDirectory)
	if view.dialog != sftpDialogCreateDirectory || state.EditorFor(hitSFTPDialogField) == nil {
		t.Fatalf("create dialog = %+v", view)
	}
	replaceSFTPDialogText(t, state, "drafts")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSFTPDialogField}); !result.Handled {
		t.Fatalf("create Enter = %+v", result)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "drafts") >= 0
	})
	remote.mu.Lock()
	_, directoryCreated := remote.entries["/home/test/drafts"]
	remote.mu.Unlock()
	if !directoryCreated {
		t.Fatal("directory was not created")
	}

	state.Click(hitSFTPNewFile)
	if view.dialog != sftpDialogCreateFile || state.EditorFor(hitSFTPDialogField) == nil {
		t.Fatalf("create file dialog = %+v", view)
	}
	replaceSFTPDialogText(t, state, "todo.txt")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSFTPDialogField}); !result.Handled {
		t.Fatalf("create file Enter = %+v", result)
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "todo.txt") >= 0
	})
	remote.mu.Lock()
	_, fileCreated := remote.files["/home/test/todo.txt"]
	remote.mu.Unlock()
	if !fileCreated {
		t.Fatal("file was not created")
	}

	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPRename)
	if view.dialog != sftpDialogNone || view.rename == nil || view.rename.editor.String() != "notes.txt" {
		t.Fatal("rename did not open the inline name field")
	}
	enter := gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSFTPInlineRename}
	notices := len(state.fileNotices.items)
	state.Key(enter)
	if view.rename != nil || view.busy || len(state.fileNotices.items) != notices {
		t.Fatal("unchanged rename queued work or announced a result")
	}
	state.Click(hitSFTPRename)
	view.rename.field.SetText("docs/renamed.txt")
	state.Key(enter)
	if view.rename == nil || !view.rename.field.Invalid || view.busy {
		t.Fatal("rename accepted a path or discarded the invalid draft")
	}
	view.rename.field.SetText("renamed.txt")
	state.Key(enter)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "renamed.txt") >= 0
	})
	remote.mu.Lock()
	_, renamed := remote.files["/home/test/renamed.txt"]
	_, oldRemains := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if !renamed || oldRemains {
		t.Fatalf("rename state: renamed=%v old=%v", renamed, oldRemains)
	}
	last := state.fileNotices.items[len(state.fileNotices.items)-1]
	if last.kind != components.ToastSuccess || !strings.Contains(last.detail, "renamed.txt") {
		t.Fatalf("rename success toast = %+v", last)
	}

	state.Click(hitSFTPChmod)
	if view.dialogEditor.String() != "644" {
		t.Fatalf("chmod initial value = %q", view.dialogEditor.String())
	}
	replaceSFTPDialogText(t, state, "888")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogChmod || view.dialogError != state.messages.SFTPErrModeInvalid {
		t.Fatalf("invalid chmod dialog = %+v", view)
	}
	replaceSFTPDialogText(t, state, "600")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		index := sftpRowIndexOrNegative(view, "renamed.txt")
		return !view.busy && index >= 0 && view.rows[index].entry.Mode.Perm() == 0o600
	})
	if !strings.Contains(view.status.text, "600") {
		t.Fatalf("chmod completion status = %q", view.status.text)
	}

	clickSFTPRow(t, state, view, "renamed.txt")
	state.Click(hitSFTPChmod)
	if view.dialogEditor.String() != "600" {
		t.Fatalf("chmod reopen value = %q", view.dialogEditor.String())
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	var boxes [9]gfx.Rect
	for index := 0; index < 9; index++ {
		hit, ok := hitByID(&canvas, hitSFTPChmodBits.At(index))
		if !ok {
			t.Fatalf("permission checkbox %d is not painted", index)
		}

		if want := index < 2; hit.Checked != want {
			t.Fatalf("permission checkbox %d checked = %v, want %v for 600", index, hit.Checked, want)
		}
		boxes[index] = hit.Bounds
	}

	for first := 0; first < 9; first++ {
		for second := first + 1; second < 9; second++ {
			a, b := boxes[first], boxes[second]
			if a.X < b.X+b.Width && b.X < a.X+a.Width && a.Y < b.Y+b.Height && b.Y < a.Y+a.Height {
				t.Fatalf("permission checkboxes %d and %d overlap: %+v %+v", first, second, a, b)
			}
		}
	}

	replaceSFTPDialogText(t, state, "")
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for index := 0; index < 9; index++ {
		hit, ok := hitByID(&canvas, hitSFTPChmodBits.At(index))
		if !ok || !hit.Disabled {
			t.Fatalf("permission checkbox %d enabled with an empty field: %+v %t", index, hit, ok)
		}
	}
	replaceSFTPDialogText(t, state, "600")

	state.Click(hitSFTPChmodBits.At(4))
	if view.dialogEditor.String() != "620" {
		t.Fatalf("after group-write tap = %q, want 620", view.dialogEditor.String())
	}

	state.Click(hitSFTPChmodBits.At(4))
	if view.dialogEditor.String() != "600" {
		t.Fatalf("after second tap = %q, want 600", view.dialogEditor.String())
	}

	replaceSFTPDialogText(t, state, "700")
	state.Click(hitSFTPChmodBits.At(2))
	if view.dialogEditor.String() != "600" {
		t.Fatalf("after owner-exec tap on 700 = %q, want 600", view.dialogEditor.String())
	}
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		index := sftpRowIndexOrNegative(view, "renamed.txt")
		return !view.busy && index >= 0 && view.rows[index].entry.Mode.Perm() == 0o600
	})
	clickSFTPRow(t, state, view, "renamed.txt")
	state.Click(hitSFTPMove)
	if view.dialog != sftpDialogMove || view.dialogEditor.String() != "/home/test" {
		t.Fatalf("move dialog = dialog %d, value %q", view.dialog, view.dialogEditor.String())
	}
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogMove || view.dialogError != state.messages.SFTPErrMoveSame {
		t.Fatalf("move to the current folder was accepted: dialog=%d error=%q", view.dialog, view.dialogError)
	}
	replaceSFTPDialogText(t, state, "docs")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "renamed.txt") < 0
	})
	remote.mu.Lock()
	_, moved := remote.files["/home/test/docs/renamed.txt"]
	_, oldLocation := remote.files["/home/test/renamed.txt"]
	remote.mu.Unlock()
	if !moved || oldLocation {
		t.Fatalf("move state: moved=%v old=%v", moved, oldLocation)
	}
}

func TestSFTPPanelF5RefreshesCurrentFolder(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	view := session.files
	shell := fake.shell(t)
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyF5})
	if !strings.HasSuffix(shell.typed(), "\x1b[15~") {
		t.Fatal("F5 did not reach the focused terminal with the file panel open")
	}
	remote.mu.Lock()
	remote.entries[view.path] = []os.FileInfo{workbenchFileInfo{name: "new.txt", mode: 0o644}}
	remote.mu.Unlock()

	view.listRowsScope = tree.Sub(sftpHits, tree.Name("test-rows"))
	if !state.Key(gfx.KeyEvent{Target: view.listRowsScope.At(0), Key: gfx.KeyF5}).Handled {
		t.Fatal("F5 on the file list did not refresh")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "new.txt") >= 0
	})
}

func TestSFTPPanelF5OnlyRefreshesTheFocusedList(t *testing.T) {
	state, view := parentKeyPanel(t)
	view.local, view.localOnly = true, true
	dir := t.TempDir()
	if err := state.listLocal(view, dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, event := range []gfx.KeyEvent{
		{Target: hitSFTPPath, Key: gfx.KeyF5},
		{Target: hitSFTPFilter, Key: gfx.KeyF5},
		{Target: hitSFTPListBackground, Key: gfx.KeyF5, Modifiers: gfx.ModifierControl},
		{Target: hitSFTPListBackground, Key: gfx.KeyF5, Repeat: true},
		{Target: hitSFTPListBackground, Key: gfx.KeyF5, Release: true},
	} {
		state.Key(event)
	}
	f5 := gfx.KeyEvent{Target: hitSFTPListBackground, Key: gfx.KeyF5}
	view.localBusy = true
	state.Key(f5)
	view.localBusy = false
	if len(view.lfolder.rows) != 0 {
		t.Fatal("refreshed from a field, modified/repeated key, release or busy list")
	}
	if !state.Key(f5).Handled || sftpRowNameIndex(view.lfolder.rows, "new") < 0 {
		t.Fatal("F5 on an empty local list did not show the new directory")
	}
}

func TestSFTPContextMenuRefreshRelistsTheFolder(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "arrived.bin", size: 4, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
	remote.mu.Unlock()
	if sftpRowIndexOrNegative(view, "arrived.bin") >= 0 {
		t.Fatal("fixture file was listed before the refresh")
	}
	rowEnabled := func(want keymap.Chord) bool {
		rows := state.sftpMenuRows(session, view)
		for i := range rows.count {
			entry := rows.entry(i)
			if !entry.separator && entry.item.ID == hitSFTPMenuRefresh {
				if entry.chord != want {
					t.Errorf("file panel refresh shortcut = %v, want %v", entry.chord, want)
				}
				return !entry.item.Disabled
			}
		}
		return false
	}
	f5 := keymap.Chord{Key: gfx.KeyF5}
	if !rowEnabled(f5) {
		t.Fatal("background menu has no enabled refresh action")
	}
	clickSFTPRow(t, state, view, "notes.txt")
	if !rowEnabled(f5) {
		t.Fatal("entry menu has no enabled refresh action")
	}
	state.snippets.list = []snippet{{Name: "Demo", Command: "echo demo", Run: true, Shortcut: f5}}
	if !rowEnabled(keymap.Chord{}) {
		t.Fatal("binding F5 to a snippet disabled the refresh action")
	}
	state.snippets.list = nil
	state.shortcuts.bind(shortcutFind, f5)
	if !rowEnabled(keymap.Chord{}) {
		t.Fatal("binding F5 to Find disabled the refresh action")
	}
	state.chooseSFTPMenu(hitSFTPMenuRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "arrived.bin") >= 0
	})
}

func TestRemoteRenameAcceptsOnlyBaseNames(t *testing.T) {
	for _, value := range []string{"renamed.txt", "配置.yaml", ".env", "with space"} {
		if !validRemoteBaseName(value) {
			t.Errorf("valid base name %q was rejected", value)
		}
	}
	for _, value := range []string{"", ".", "..", "folder/file", `folder\file`, "nul\x00name"} {
		if validRemoteBaseName(value) {
			t.Errorf("path-like name %q was accepted", value)
		}
	}
}

func TestRemoteMoveRejectsItsOwnDirectory(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPMove)
	replaceSFTPDialogText(t, state, "docs")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogMove || view.dialogError != state.messages.SFTPErrMoveInside {
		t.Fatalf("moving a folder into itself = dialog %d, error %q", view.dialog, view.dialogError)
	}
	replaceSFTPDialogText(t, state, "/home/test/docs/deep")
	state.Click(hitSFTPDialogSubmit)
	if view.dialog != sftpDialogMove || view.dialogError != state.messages.SFTPErrMoveInside {
		t.Fatalf("moving a folder into its descendant = dialog %d, error %q", view.dialog, view.dialogError)
	}
}

func TestSFTPMultiDeleteConfirmsSelectionAndRemovesFilesAndFolders(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	clickSFTPRow(t, state, view, "docs")
	if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuDelete] {
		t.Fatal("multi-selection has no delete action")
	}
	state.Click(hitSFTPDelete)
	if view.dialog != sftpDialogDelete || len(view.dialogEntries) != 2 {
		t.Fatalf("delete confirmation lost the selection: dialog=%v entries=%v", view.dialog, view.dialogEntries)
	}
	state.Click(hitSFTPDialogCancel)
	remote.mu.Lock()
	_, untouched := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if !untouched || view.dialog != sftpDialogNone {
		t.Fatal("canceling the multi-delete changed files")
	}
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "notes.txt") < 0 && sftpRowIndexOrNegative(view, "docs") < 0
	})
	remote.mu.Lock()
	_, fileLeft := remote.files["/home/test/notes.txt"]
	_, childLeft := remote.files["/home/test/docs/guide.md"]
	remote.mu.Unlock()
	if fileLeft || childLeft {
		t.Fatalf("confirmed selection remains: file=%v child=%v", fileLeft, childLeft)
	}
}

func TestSFTPMultiDeleteStopsAfterFailureAndRefreshes(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPDelete)
	remote.mu.Lock()
	remote.removeErrAt = map[string]error{"/home/test/notes.txt": os.ErrPermission}
	remote.mu.Unlock()
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && !view.deletingRemote() && view.dialog == sftpDialogNone && len(view.deleteRemaining) == 0 && sftpRowIndexOrNegative(view, "notes.txt") >= 0
	})
	remote.mu.Lock()
	_, untouched := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if !untouched || sftpRowIndexOrNegative(view, "docs") >= 0 || len(state.fileNotices.items) == 0 ||
		!strings.Contains(state.fileNotices.items[0].detail, "/home/test/notes.txt") {
		t.Fatal("failure deleted another selected item or lacked partial-failure notice")
	}
}

func TestSFTPDeleteRequiresConfirmationAndDistinguishesDirectories(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files

	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPDelete)
	if view.dialog != sftpDialogDelete || view.dialogEntry.IsDir() {
		t.Fatalf("file delete dialog = %+v", view)
	}
	var dialogCanvas gfx.Canvas
	state.Paint(&dialogCanvas, gfx.Size{Width: 1400, Height: 900})
	if dialogCanvas.InitialFocus() != hitSFTPDialogCancel || dialogCanvas.TrappedFocusScope() != dialogScope {
		t.Fatalf("delete dialog focus=%d scope=%d", dialogCanvas.InitialFocus(), dialogCanvas.TrappedFocusScope())
	}
	remote.mu.Lock()
	_, existsBeforeConfirm := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if !existsBeforeConfirm {
		t.Fatal("one click deleted the file")
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape}); !result.Handled || view.dialog != sftpDialogNone {
		t.Fatalf("delete Escape = %+v dialog=%d", result, view.dialog)
	}
	remote.mu.Lock()
	_, existsAfterCancel := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if !existsAfterCancel {
		t.Fatal("cancel deleted the file")
	}

	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "notes.txt") < 0
	})
	remote.mu.Lock()
	_, fileRemains := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if fileRemains {
		t.Fatal("confirmed file delete did not remove the file")
	}

	state.Click(hitSFTPNewDirectory)
	replaceSFTPDialogText(t, state, "empty")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "empty") >= 0
	})
	// Creating a folder reveals it, so the new row is already selected.
	state.Click(hitSFTPDelete)
	if !view.dialogEntry.IsDir() {
		t.Fatal("directory delete did not retain entry type")
	}
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "empty") < 0
	})
	remote.mu.Lock()
	_, directoryRemains := remote.entries["/home/test/empty"]
	remote.mu.Unlock()
	if directoryRemains {
		t.Fatal("confirmed empty-directory delete did not remove it")
	}
}

func TestSFTPWriteErrorsRemainVisible(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	state.Click(hitSFTPNewDirectory)
	replaceSFTPDialogText(t, state, "docs")
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.errorText != "" })
	if !strings.Contains(view.errorText, state.messages.SFTPErrDirectoryExists) {
		t.Fatalf("create error = %q, want containing %q", view.errorText, state.messages.SFTPErrDirectoryExists)
	}

	remote.mu.Lock()
	remote.removeErr = os.ErrPermission
	remote.mu.Unlock()
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && len(state.fileNotices.items) > 0
	})
	remote.mu.Lock()
	_, stillExists := remote.entries["/home/test/docs"]
	remote.mu.Unlock()
	if !stillExists || sftpRowIndexOrNegative(view, "docs") < 0 {
		t.Fatalf("refused delete: exists=%v rows=%v", stillExists, rowNames(view.rows))
	}

	if len(state.fileNotices.items) != 1 || state.fileNotices.items[0].kind != components.ToastError ||
		!strings.Contains(state.fileNotices.items[0].detail, state.messages.SFTPDeleteSelectionPartial) {
		t.Fatalf("refused delete: notices=%+v", state.fileNotices.items)
	}
}

// A folder is deleted with everything in it: SFTP's own remove refuses a folder
// that is not empty, so the panel walks the tree. What a link inside points at is
// left alone.
func TestSFTPDeletingAFolderTakesItsContents(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	remote.mu.Lock()
	remote.entries["/home/test/docs"] = append(remote.entries["/home/test/docs"],
		workbenchFileInfo{name: "deep", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_400, 0)},
		workbenchFileInfo{name: "outside", mode: os.ModeSymlink | 0o777, when: time.Unix(1_700_000_600, 0)},
	)
	remote.entries["/home/test/docs/deep"] = []os.FileInfo{
		workbenchFileInfo{name: "inner.txt", size: 3, mode: 0o644, when: time.Unix(1_700_000_500, 0)},
	}
	remote.files["/home/test/docs/deep/inner.txt"] = []byte("in\n")
	if remote.links == nil {
		remote.links = map[string]string{}
	}
	remote.links["/home/test/docs/outside"] = "/home/test/notes.txt"
	remote.mu.Unlock()

	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPDelete)
	if view.dialog != sftpDialogDelete || !view.dialogEntry.IsDir() {
		t.Fatalf("folder delete dialog = %+v", view)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})

	want := fmt.Sprintf(state.messages.SFTPDeleteFolderContentsFmt, "docs")
	var said strings.Builder
	for _, painted := range canvas.Texts() {
		said.WriteString(painted.Value)
		said.WriteString(" ")
	}
	if !strings.Contains(said.String(), want) {
		t.Fatalf("the confirmation does not say the contents go too: %q in %q", want, said.String())
	}

	state.Click(hitSFTPDialogSubmit)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "docs") < 0
	})
	remote.mu.Lock()
	_, folder := remote.entries["/home/test/docs"]
	_, nested := remote.entries["/home/test/docs/deep"]
	_, inner := remote.files["/home/test/docs/deep/inner.txt"]
	_, link := remote.links["/home/test/docs/outside"]
	notes := remote.files["/home/test/notes.txt"]
	remote.mu.Unlock()
	if folder || nested || inner || link {
		t.Fatalf("the folder's contents remain: folder=%v nested=%v file=%v link=%v", folder, nested, inner, link)
	}
	if len(notes) == 0 {
		t.Fatal("the link's target was deleted with the folder")
	}
}

func TestSFTPWorkerStartsOnlyWhenFilesPageOpens(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	state.Wake()
	fake.mu.Lock()
	opens := fake.sftpOpens
	fake.mu.Unlock()
	if opens != 0 {
		t.Fatalf("idle terminal opened %d SFTP subsystems", opens)
	}
}

func TestSFTPSaveCancelDoesNotTransfer(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.sftpDownloadDirectory = ""
	state.options.SaveFile = func(app.SaveFileOptions) (string, error) { return "", app.ErrCanceled }
	state.Click(hitSFTPEntryList.At(1))
	state.Click(hitSFTPDownload)
	if session.files.busy || session.files.status.text != state.messages.SFTPSaveCanceled {
		t.Fatalf("view after cancel = %+v", session.files)
	}
}

// Leaving the terminal for another page suspends the panel's worker: the
// connection and its subsystem go, the view and its listing stay for the
// return.
func TestLeavingSFTPSuspendsItsWorker(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	worker := session.files.worker
	state.Click(hitHosts)
	if session.files != view {
		t.Fatal("SFTP page dropped the panel's view")
	}
	if view.worker != nil {
		t.Fatal("SFTP worker stayed attached")
	}
	select {
	case <-worker.Done():
	case <-time.After(time.Second):
		t.Fatal("SFTP worker did not stop")
	}
	waitFor(t, state, func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return remote.closed
	})
}

func sftpTestEntries(count int) []sftpclient.Entry {
	entries := make([]sftpclient.Entry, count)
	for i := range entries {
		entries[i] = sftpclient.Entry{Name: fmt.Sprintf("file-%03d.txt", i), Mode: 0o644}
	}
	return entries
}

func TestSFTPPanelCountLocale(t *testing.T) {
	state := newTestState(t, testOptions(t))
	view := &sftpView{}
	en, ru := i18n.For(i18n.English), i18n.For(i18n.Russian)
	check := func(want string) {
		t.Helper()
		if got := state.sftpPanelStatus(view, view.deletingRemote()); got != want {
			t.Fatalf("panel status = %q, want %q", got, want)
		}
	}
	for _, tc := range []struct {
		count                  int
		approximate, container bool
		english, russian       string
	}{
		{0, false, false, en.SFTPItemsFmt, ru.SFTPItemsFmt},
		{1, false, false, en.SFTPItemsFmt, ru.SFTPItemsFmt},
		{3, true, false, en.SCPItemsFmt, ru.SCPItemsFmt},
		{3, true, true, en.SFTPWindow.ContainerItemsFmt, ru.SFTPWindow.ContainerItemsFmt},
	} {
		state.language, state.messages = i18n.English, en
		view.approximate, view.container = tc.approximate, tc.container
		view.rows = make([]*sftpRow, tc.count)
		state.refreshSFTPFilterStatus(view, view.active())
		check(fmt.Sprintf(tc.english, tc.count))
		state.language, state.messages = i18n.Russian, ru
		check(fmt.Sprintf(tc.russian, tc.count))
	}
	view.approximate, view.container = true, true
	view.rows = []*sftpRow{{}, {selected: true}, {}}
	state.afterSFTPListChoice(view, view.active())
	check(fmt.Sprintf(ru.SFTPItemsFmt, 1))
	view.deleteTotal, view.deleteStatus = 1, "deleting"
	state.language, state.messages = i18n.English, en
	check("deleting")
	view.errorText = "failed"
	check("failed")
	view.errorText, view.deleteTotal = "", 0
	check(fmt.Sprintf(en.SFTPItemsFmt, 1))
	if !view.rows[1].selected || view.navigationID != 0 {
		t.Fatal("language change disturbed the selected row or started navigation")
	}
}

func TestSFTPPanelCountAfterSave(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	state.language, state.messages = i18n.English, i18n.For(i18n.English)
	state.listSFTP(view, view.path)
	view.rows[0].selected = true
	state.afterSFTPListChoice(view, view.active())
	state.refreshSFTPAfterRemoteSave(view, path.Join(view.path, "saved"))
	idle := func(v *sftpView) bool { return !v.busy && len(v.prefetching) == 0 }
	waitSFTP(t, state, session, idle)

	// A changed re-read must retain the saved count even if it was painted
	// in a different language while the request was in flight.
	remote.mu.Lock()
	remote.entries[view.path] = append(remote.entries[view.path], workbenchFileInfo{name: "saved", mode: 0o644})
	remote.mu.Unlock()
	state.refreshSFTPAfterRemoteSave(view, path.Join(view.path, "saved"))
	state.language, state.messages = i18n.Russian, i18n.For(i18n.Russian)
	want := fmt.Sprintf(state.messages.SFTPItemsFmt, 1)
	if got := state.sftpPanelStatus(view, false); got != want {
		t.Fatalf("before re-read: got %q, want %q", got, want)
	}
	waitSFTP(t, state, session, idle)
	if got := state.sftpPanelStatus(view, false); got != want || len(view.rows) != 3 {
		t.Fatalf("after re-read: %d rows, status %q, want 3 rows and %q", len(view.rows), got, want)
	}

	state.language, state.messages = i18n.English, i18n.For(i18n.English)
	want = fmt.Sprintf(state.messages.SFTPItemsFmt, 1)
	view.localBusy = true
	state.finishLocalChmod(view, localChmodResult{firstErr: errors.New(want)})
	state.language, state.messages = i18n.Russian, i18n.For(i18n.Russian)
	if got := state.sftpPanelStatus(view, false); got != want {
		t.Fatalf("literal error changed from %q to %q", want, got)
	}
	view.detached = &sftpWindow{}
	view.setItemCountStatus(sftpItems, 3)
	if view.status.text != want {
		t.Fatalf("detached listing replaced feedback with %q", view.status.text)
	}
	view.startListingStatus("loading")
	view.setItemCountStatus(sftpItems, 3)
	view.detached = nil
	if got := state.sftpPanelStatus(view, false); got != "" {
		t.Fatalf("cleared status = %q", got)
	}
}

// The list scrolls like everything in Viva: a positive delta reveals rows below.
// A wheel over the terminal beside the panel is the terminal's, not the list's.
func TestSFTPListScrollsDownWithPositiveDeltaOnlyOverThePanel(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	entries := sftpTestEntries(100)
	view.setListingRows(prepareSFTPRows(nil, entries))
	view.filterRows(view.sortOrder, true, sftpFilterPlace{})
	view.first = 0
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if view.visibleRows <= 0 || view.visibleRows >= len(view.rows) {
		t.Fatalf("visible rows = %d of %d", view.visibleRows, len(view.rows))
	}
	panel := state.contextRect
	if panel.Width == 0 {
		t.Fatal("the paint reported no files panel")
	}

	// Over empty space of the panel the wheel event names no control; over a
	// row or a button it names that control. Both must reach the list. The List
	// scrolls by pixels, so a sub-row delta moves the view and the first row is
	// the row the offset falls in.
	var over gfx.ID
	scroll := func(x, delta float32) {
		state.Scroll(gfx.ScrollEvent{X: x, Y: panel.Y + 100, DeltaY: delta, Precise: true, Viewport: size, Target: over})
	}
	scroll(panel.X+panel.Width/2, 3*sftpRowHeight)
	if view.first != 3 {
		t.Fatalf("a positive wheel moved the first row to %d, want 3", view.first)
	}
	scroll(panel.X+panel.Width/2, -sftpRowHeight)
	if view.first != 2 {
		t.Fatalf("a negative wheel moved the first row to %d, want 2", view.first)
	}
	before := view.scrollOffset
	scroll(panel.X+panel.Width/2, sftpRowHeight/3)
	if view.first != 2 || view.scrollOffset != before+sftpRowHeight/3 {
		t.Fatalf("a third of a row did not move the pixel offset: %f -> %f", before, view.scrollOffset)
	}
	scroll(panel.X+panel.Width/2, 2*sftpRowHeight/3+1)
	if view.first != 3 {
		t.Fatalf("the rest of a row did not reach row 3: first = %d", view.first)
	}
	over = contextID(hitSFTPEntryList.At(0))
	before = view.scrollOffset
	scroll(panel.X+panel.Width/2, -sftpRowHeight)
	if view.first != 2 || view.scrollOffset != before-sftpRowHeight {
		t.Fatalf("a wheel over a row moved the list to first=%d offset=%f", view.first, view.scrollOffset)
	}
	over = gfx.ID{}
	before = view.scrollOffset
	scroll(panel.X+panel.Width+200, 5*sftpRowHeight)
	if view.scrollOffset != before {
		t.Fatalf("a wheel over the terminal moved the file list: %f -> %f", before, view.scrollOffset)
	}
	scroll(panel.X+panel.Width/2, 1000*sftpRowHeight)
	state.Paint(&canvas, size)
	if view.first != int(view.scrollOffset/sftpRowHeight) || view.listScroll == nil || view.scrollOffset != view.listScroll.Max() {
		t.Fatalf("scrolling far down left offset %f first %d", view.scrollOffset, view.first)
	}

	state.Paint(&canvas, size)
	bottomOffset := view.scrollOffset
	bottomFirst := view.first
	if bottomOffset == float32(bottomFirst)*sftpRowHeight {

		t.Fatalf("the fixture's bottom offset %f is row aligned", bottomOffset)
	}
	for i := 0; i < 10; i++ {
		res := state.Scroll(gfx.ScrollEvent{X: panel.X + panel.Width/2, Y: panel.Y + 100, DeltaY: sftpRowHeight, Viewport: size})
		if res.Repaint {
			t.Fatalf("scroll at bottom requested repaint on iteration %d", i)
		}
		state.Paint(&canvas, size)
		if view.scrollOffset != bottomOffset || view.first != bottomFirst {
			t.Fatalf("scroll at bottom jittered: offset %f -> %f, first %d -> %d", bottomOffset, view.scrollOffset, bottomFirst, view.first)
		}
	}

	upRes := state.Scroll(gfx.ScrollEvent{X: panel.X + panel.Width/2, Y: panel.Y + 100, DeltaY: -sftpRowHeight, Viewport: size})
	if !upRes.Repaint {
		t.Fatal("scrolling upward from bottom did not request repaint")
	}
	if view.first >= bottomFirst && view.scrollOffset >= bottomOffset {
		t.Fatalf("scrolling upward from bottom did not decrease position: offset=%f first=%d", view.scrollOffset, view.first)
	}
}

func TestSFTPListKeepsEachTabScrollPosition(t *testing.T) {
	state := newTestState(t, testOptions(t))
	for _, c := range state.sftpColumns.entries {
		state.sftpColumns.setEnabled(c.Key, true)
	}
	state.sftpColumnWidthsChosen = true
	state.sftpColumnDraggedWidths[sftpColumnModified] = 450
	entries := sftpTestEntries(100)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() {
		state.Paint(&canvas, size)
		state.Paint(&canvas, size)
	}
	checkReturn := func(view *sftpView, offset, x float32) {
		t.Helper()
		for frame := 1; frame <= 2; frame++ {
			state.Paint(&canvas, size)
			start, end := view.list.Visible()
			top := int(offset / sftpRowHeight)
			if start > top || end < top || view.scrollOffset != offset || view.scrollX != x {
				t.Errorf("frame %d: rows [%d, %d], offsets (%v, %v), want row %d at (%v, %v)", frame, start, end, view.scrollX, view.scrollOffset, top, x, offset)
			}
		}
	}
	scroll := func(view *sftpView, offset, x float32) {
		t.Helper()
		panel := state.contextRect
		state.Scroll(gfx.ScrollEvent{X: panel.X + 40, Y: panel.Y + 100, DeltaY: offset, DeltaX: x, Precise: true, Viewport: size})
		paint()
		if view.scrollOffset != offset {
			t.Fatalf("scrolled to %v, want %v", view.scrollOffset, offset)
		}
	}

	first, a := addConnectedTestSession(t, state, 201, "one", "one.example.com")
	firstView := &sftpView{}
	a.files = firstView
	state.showFilesPanel(a)
	state.showSFTPListing(firstView, "/srv", entries)
	paint()
	const firstOffset = 42*sftpRowHeight + 7
	scroll(firstView, firstOffset, 63)

	// A document tab removes the files panel from the page altogether.
	state.openDocumentInMainTab(&fileDocument{owner: state, cacheKey: "file", name: "file.txt"})
	paint()
	state.activateWorkspace(first)
	checkReturn(firstView, firstOffset, 63)

	// Two terminals can have the same folder open at different positions.
	second, b := addConnectedTestSession(t, state, 202, "two", "two.example.com")
	secondView := &sftpView{}
	b.files = secondView
	state.showFilesPanel(b)
	state.showSFTPListing(secondView, "/srv", entries)
	checkReturn(secondView, 0, 0)
	secondOffset := secondView.listScroll.Max()
	scroll(secondView, secondOffset, 0)

	// A background reread updates metadata without navigating to a new folder.
	entries[0].Size++
	state.updateSFTPRows(firstView, entries)
	state.activateWorkspace(first)
	checkReturn(firstView, firstOffset, 63)
	state.activateWorkspace(second)
	checkReturn(secondView, secondOffset, 0)
	state.activateWorkspace(first)
	paint()
	firstView.listScroll.ScrollTo(firstView.listScroll.Max())
	paint()
	state.showSFTPListing(secondView, "/another", entries[:1])
	state.activateWorkspace(second)
	checkReturn(secondView, 0, 0)

	// The short list cannot scroll. A reread in the hidden long list still
	// needs to reveal the same file after an earlier row disappears.
	top := firstView.rows[firstView.first].entry.Name
	wantOffset := float32(firstView.first-1) * sftpRowHeight
	state.updateSFTPRows(firstView, entries[1:])
	state.activateWorkspace(first)
	checkReturn(firstView, wantOffset, 63)
	if got := firstView.rows[firstView.first].entry.Name; got != top {
		t.Errorf("returning from a short list: top file = %q, want %q", got, top)
	}
}

func TestSFTPListRestorationDoesNotOverrideWheel(t *testing.T) {
	state := newTestState(t, testOptions(t))
	tab, session := addConnectedTestSession(t, state, 201, "one", "one.example.com")
	view := &sftpView{}
	session.files = view
	state.showFilesPanel(session)
	entries := sftpTestEntries(50)
	state.showSFTPListing(view, "/srv", entries)
	var canvas gfx.Canvas
	size := gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight}
	paint := func() { state.Paint(&canvas, size) }
	paint()
	state.setPanelEdge(sidePanelFiles, components.DockBottom)
	state.setPanelExtent(sidePanelFiles, 320, size)
	paint()
	paint()
	view.listScroll.ScrollTo(7)
	paint()
	state.openDocumentInMainTab(&fileDocument{owner: state, cacheKey: "file", name: "file.txt"})
	paint()
	state.activateWorkspace(tab)
	paint()
	if view.scrollOffset != 7 {
		t.Fatalf("first frame offset = %v, want 7", view.scrollOffset)
	}
	rows := state.chrome.sftpPanel.listRows
	state.Scroll(gfx.ScrollEvent{X: rows.X + 40, Y: rows.Y + 10, DeltaY: 120, Precise: true, Viewport: size})
	paint()
	paint()
	if view.scrollOffset != 127 {
		t.Fatalf("offset after immediate wheel = %v, want 127", view.scrollOffset)
	}
}

// A drag released inside a row keeps the offset it left, and scrolling up from
// there returns the list to its top instead of stalling on whole rows.
func TestSFTPDragReleaseKeepsASubRowOffsetAndWheelUpReturnsToTheTop(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	entries := sftpTestEntries(100)
	view.setListingRows(prepareSFTPRows(nil, entries))
	view.filterRows(view.sortOrder, true, sftpFilterPlace{})
	view.first = 0
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	panel := state.contextRect
	if panel.Width == 0 {
		t.Fatal("the paint reported no files panel")
	}
	folder := view.active()

	folder.listScroll.ScrollTo(17)
	state.Paint(&canvas, size)
	if folder.scrollOffset != 17 {
		t.Fatalf("a sub-row offset was rounded to %f, want 17", folder.scrollOffset)
	}
	if folder.first != 0 {
		t.Fatalf("a sub-row offset put the first row at %d, want 0", folder.first)
	}

	up := state.Scroll(gfx.ScrollEvent{X: panel.X + panel.Width/2, Y: panel.Y + 100, DeltaY: -sftpRowHeight, Viewport: size})
	if !up.Repaint {
		t.Fatal("scrolling up from a sub-row offset did not request repaint")
	}
	state.Paint(&canvas, size)
	if folder.scrollOffset != 0 || folder.first != 0 {
		t.Fatalf("scrolling up left the list at offset %f, first %d, want 0/0", folder.scrollOffset, folder.first)
	}
}

// A files panel that was open when the app last quit comes back with its list:
// the panel follows the session, so once that session is connected the list is
// opened for it without another click.
func TestOpenFilesPanelListsAConnectedSessionWithoutAClick(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	state.closeSFTP(session)
	if session.files != nil {
		t.Fatal("the list survived closeSFTP")
	}
	state.syncActiveSession()
	if session.files == nil {
		t.Fatal("an open files panel did not start listing the connected session")
	}
	state.closeSFTP(session)
}

func TestInfoBarOffersSplitsBesideTheTools(t *testing.T) {
	state, _, _, _ := liveSession(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, id := range []gfx.ID{hitPaneSplitHorizontal, hitPaneSplitVertical} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Fatalf("no split button %d in the bar", id)
		}
	}
	before := len(state.deck.Panes(state.deck.ActiveWorkspace(), nil))
	state.Click(hitPaneSplitHorizontal)
	if got := len(state.deck.Panes(state.deck.ActiveWorkspace(), nil)); got != before+1 {
		t.Fatalf("panes = %d, want %d after the split button", got, before+1)
	}
}

func pressSFTPMiddleRow(state *State, index, clicks int) {
	state.Pointer(gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonMiddle, ClickCount: clicks,
		Target: contextID(hitSFTPEntryList.At(index)),
	})
}

func middleClickSFTPRow(t *testing.T, driver *app.Driver, view *sftpView, name string) gfx.Point {
	t.Helper()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	row := sftpListRowID(t, view.active(), sftpRowIndex(t, view, name))
	bounds := hitOf(t, driver, row).Bounds
	at := gfx.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height/2}
	if err := driver.ClickButton(at.X, at.Y, gfx.PointerButtonMiddle); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestSFTPMiddleClickTypesOnlyTheClickedPath(t *testing.T) {
	state, session, conn, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "docs")
	clickSFTPRow(t, state, view, "notes.txt")
	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 900})
	middleClickSFTPRow(t, driver, view, "notes.txt")
	if driver.Snapshot().Focused != terminalOf(state, session) {
		t.Fatal("typing did not return to the terminal")
	}
	if selectedSFTPCount(view) != 2 {
		t.Fatalf("middle click changed the selection to %v", selectedRows(view))
	}

	// The narrow window's drawer must release the keyboard as well.
	if err := driver.Resize(800, 700); err != nil {
		t.Fatal(err)
	}
	middleClickSFTPRow(t, driver, view, "docs")
	if err := driver.Type("abc"); err != nil {
		t.Fatal(err)
	}
	if got := conn.shell(t).typed(); got != "/home/test/notes.txt /home/test/docs abc" {
		t.Fatalf("shell received %q", got)
	}
}

func TestSFTPMiddleClickInDrawerDoesNotPasteOnTheNextPress(t *testing.T) {
	state, session, conn, _ := openTestSFTP(t)
	state.options.ClipboardText = func() (string, error) { return "paste", nil }
	state.options.PrimarySelection = state.options.ClipboardText
	driver := paneDriver(t, state, gfx.Size{Width: 800, Height: 700})
	at := middleClickSFTPRow(t, driver, session.files, "docs")
	if err := driver.PressCount(at.X, at.Y, gfx.PointerButtonMiddle, 2); err != nil {
		t.Fatal(err)
	}
	if err := driver.ReleaseCount(at.X, at.Y, gfx.PointerButtonMiddle, 2); err != nil {
		t.Fatal(err)
	}
	if got := conn.shell(t).typed(); got != "/home/test/docs " {
		t.Fatalf("double middle click typed %q", got)
	}
	if err := driver.ClickButton(at.X, at.Y, gfx.PointerButtonMiddle); err != nil {
		t.Fatal(err)
	}
	if got := conn.shell(t).typed(); got != "/home/test/docs paste" {
		t.Fatalf("a new middle click in the terminal typed %q", got)
	}
}

func TestSFTPMiddleClickInDrawerKeepsBackgroundDeletionRunning(t *testing.T) {
	state, session, conn, remote := openTestSFTP(t)
	view := session.files
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	remote.mu.Lock()
	remote.removeGate = gate
	remote.mu.Unlock()
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPDelete)
	state.Click(hitSFTPDialogSubmit)
	waitUntil(t, state, "removing the file inside docs", func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return remote.removeHeld > 0
	})

	driver := paneDriver(t, state, gfx.Size{Width: 800, Height: 700})
	middleClickSFTPRow(t, driver, view, "notes.txt")
	release()
	if got := conn.shell(t).typed(); got != "/home/test/notes.txt " {
		t.Fatalf("middle click typed %q", got)
	}
	waitUntil(t, state, "finishing deletion", func() bool { return !view.deletingRemote() })
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if _, left := remote.entries["/home/test/docs"]; left {
		t.Fatal("closing the drawer interrupted deletion of docs")
	}
}

func TestSFTPMiddleClickIncludesSubfoldersInSearchResults(t *testing.T) {
	state, session, conn, _ := openTestSFTP(t)
	state.Click(hitSFTPFilterToggle)
	state.Click(hitSFTPSearchToggle)
	replaceSFTPFilter(t, state, session, false, "guide")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.searching() && len(view.shownRows()) == 1
	})
	pressSFTPMiddleRow(state, 0, 2)
	if got := conn.shell(t).typed(); got != "/home/test/docs/guide.md " {
		t.Fatalf("middle click on a search result typed %q", got)
	}
	if !session.files.searching() {
		t.Fatal("a second middle click left the search")
	}
}

func TestSFTPMiddleClickPreservesMixedFilenameEncodings(t *testing.T) {
	state, session, conn, remote := openTestSFTP(t)
	state.Click(hitSFTPClose)
	if !state.setSessionEncoding(session, "GBK") {
		t.Fatal("could not set the terminal encoding")
	}
	// Both names read as 中文.txt, but they address different files.
	const utf8Name, gbkName = "中文.txt", "\xd6\xd0\xce\xc4.txt"
	remote.mu.Lock()
	remote.entries["/home/test"] = []os.FileInfo{
		workbenchFileInfo{name: utf8Name, mode: 0o644},
		workbenchFileInfo{name: gbkName, mode: 0o644},
	}
	remote.mu.Unlock()
	state.Click(hitSFTPOpen)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 2 })
	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 900})
	middleClickSFTPRow(t, driver, session.files, utf8Name)
	// The second path waits for the prompt. A change to the terminal's
	// encoding in the meantime must not change which file it addresses.
	session.term.injection.awaitPrompt = true
	session.term.injection.awaitSince = state.now()
	middleClickSFTPRow(t, driver, session.files, gbkName)
	if got := conn.shell(t).typed(); got != "/home/test/"+utf8Name+" " {
		t.Fatalf("before the prompt the shell received %q", got)
	}
	if !state.setSessionEncoding(session, "UTF-8") {
		t.Fatal("could not switch back to UTF-8")
	}
	session.term.flushInjectionInput()
	if got := conn.shell(t).typed(); got != "/home/test/"+utf8Name+" /home/test/"+gbkName+" " {
		t.Fatalf("middle clicks typed %q", got)
	}
}

func TestSFTPMiddleClickDoesNotSendLocalPathsToTheServer(t *testing.T) {
	state, session, conn, _ := openTestSFTP(t)
	dir := localFixture(t)
	view := openLocalPane(t, state, session, dir)
	pressSFTPMiddleRow(state, 0, 2)
	if got := conn.shell(t).typed(); got != "" || view.lfolder.path != dir {
		t.Fatalf("middle click typed %q and left the panel at %q", got, view.lfolder.path)
	}
}

// Double-clicking a folder in the list enters it, and double-clicking a file
// opens it in the editor; a single click only selects.
func TestSFTPDoubleClickEntersFoldersAndOpensFiles(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	folder, file := -1, -1
	for index := range view.rows {
		if view.rows[index].entry.IsDir() {
			folder = index
		} else {
			file = index
		}
	}
	if folder < 0 || file < 0 {
		t.Fatalf("rows = %+v", view.rows)
	}
	press := func(index, clicks int) {
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks,
			Target: contextID(hitSFTPEntryList.At(index - view.first)),
		})
	}

	press(folder, 1)
	if view.path != "/home/test" || view.busy {
		t.Fatalf("a single click navigated: path=%q busy=%v", view.path, view.busy)
	}
	press(folder, 2)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })

	state.Click(hitSFTPUp)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })
	press(file, 2)
	var opened *fileDocument
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if len(state.documentTabs) == 1 && !state.documentTabs[0].busy {
			opened = state.documentTabs[0]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if opened == nil || opened.name != "notes.txt" || opened.editor.String() != "hello world" {
		t.Fatalf("opened document = %+v", opened)
	}
}

// Entering a folder costs a round trip to the server. The click that selects a
// folder starts reading it, so the double-click that follows finds the listing
// done or under way instead of starting it; a folder seen before comes back at
// once, and refresh reads again.
func TestSFTPEnteringAFolderUsesWhatTheFirstClickStarted(t *testing.T) {
	for _, completed := range []bool{false, true} {
		name := "prefetch_in_flight"
		if completed {
			name = "prefetch_completed"
		}
		t.Run(name, func(t *testing.T) {
			const directory = "/home/test/docs"
			state, session, _, remote := openTestSFTP(t)
			view := session.files
			reads := make(chan chan struct{}, 1)
			stop := make(chan struct{})

			t.Cleanup(func() { close(stop) })
			remote.mu.Lock()
			remote.onRead = func(dir string) {
				if dir != directory {
					return
				}
				release := make(chan struct{})
				select {
				case reads <- release:
				case <-stop:
					return
				}
				select {
				case <-release:
				case <-stop:
				}
			}
			remote.mu.Unlock()
			nextRead := func() chan struct{} {
				t.Helper()
				var release chan struct{}
				waitSFTP(t, state, session, func(*sftpView) bool {
					select {
					case release = <-reads:
						return true
					default:
						return false
					}
				})
				return release
			}
			assertShown := func() {
				t.Helper()
				if view.path != directory || view.busy || view.waiting != "" {
					t.Fatalf("folder not shown: path=%q busy=%v waiting=%q", view.path, view.busy, view.waiting)
				}
				if len(view.rows) != 1 || view.rows[0].entry.Name != "guide.md" {
					t.Fatalf("folder rows = %+v, want guide.md", view.rows)
				}
			}
			waitAccepted := func(id uint64) {
				t.Helper()
				waitSFTP(t, state, session, func(view *sftpView) bool {
					_, inFlight := view.prefetching[directory]
					return !inFlight && view.acceptedListID == id && !view.busy && view.path == directory
				})
				assertShown()
			}
			docs := sftpRowIndex(t, view, "docs")
			target := contextID(hitSFTPEntryList.At(docs - view.first))
			press := func(clicks int) {

				result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: clicks, Target: target})
				if !result.Handled {
					state.Click(target)
				}
			}

			press(1)
			firstRead := nextRead()
			firstID := view.prefetching[directory]
			if firstID == 0 || view.path != "/home/test" || view.busy || remote.readCount(directory) != 1 {
				t.Fatalf("single click did not prefetch without entering: id=%d path=%q busy=%v reads=%d", firstID, view.path, view.busy, remote.readCount(directory))
			}
			if completed {
				close(firstRead)
				waitSFTP(t, state, session, func(view *sftpView) bool {
					_, inFlight := view.prefetching[directory]
					_, remembered := view.listing(directory)
					return !inFlight && remembered
				})
				press(2)
				assertShown()
				reread := nextRead()
				id := view.prefetching[directory]
				assertShown()
				if remote.readCount(directory) != 2 {
					t.Fatal("entering the prefetched folder did not start exactly one background reread")
				}
				close(reread)
				waitAccepted(id)
			} else {
				press(2)
				if !view.busy || view.waiting != directory || view.waitingID != firstID || view.prefetching[directory] != firstID {
					t.Fatalf("double-click did not join the first read: busy=%v waiting=%q id=%d, want %d", view.busy, view.waiting, view.waitingID, firstID)
				}
				close(firstRead)
				waitAccepted(firstID)
				if remote.readCount(directory) != 1 {
					t.Fatal("double-click listed the folder again instead of joining the first read")
				}
			}

			state.Click(hitSFTPUp)
			waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })
			before := remote.readCount(directory)
			press(2)
			assertShown()
			reread := nextRead()
			rereadID := view.prefetching[directory]
			assertShown()
			if remote.readCount(directory) != before+1 {
				t.Fatal("entering a remembered folder did not start exactly one background reread")
			}
			close(reread)
			waitAccepted(rereadID)

			before = remote.readCount(directory)
			state.Click(hitSFTPRefresh)
			if !view.busy {
				t.Fatal("refresh did not wait for a new listing")
			}
			refreshID := view.navigation.id
			refresh := nextRead()
			if !view.busy || remote.readCount(directory) != before+1 {
				t.Fatal("refresh did not start exactly one new listing")
			}
			close(refresh)
			waitAccepted(refreshID)
			if remote.readCount(directory) != before+1 {
				t.Fatal("refresh listed the folder more than once")
			}
		})
	}
}

// A folder that changed on the server shows its new contents once the quiet
// re-read arrives, without losing the selection.
func TestSFTPRememberedFolderIsCorrectedByItsReread(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	docs := sftpRowIndex(t, view, "docs")
	enter := func() {
		state.Pointer(gfx.PointerEvent{
			Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, ClickCount: 2,
			Target: contextID(hitSFTPEntryList.At(docs - view.first)),
		})
	}
	enter()
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
	state.Click(hitSFTPUp)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test" })

	remote.mu.Lock()
	remote.entries["/home/test/docs"] = append(remote.entries["/home/test/docs"],
		workbenchFileInfo{name: "new.md", size: 3, mode: 0o644, when: time.Unix(1_700_000_300, 0)})
	remote.mu.Unlock()

	enter()
	if len(view.rows) != 1 {
		t.Fatalf("the remembered folder shows %d rows, want the earlier 1", len(view.rows))
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return len(view.rows) == 2 })
	if sftpRowIndex(t, view, "new.md") < 0 {
		t.Fatal("the new file never appeared")
	}
}

func TestSFTPLinksFillInAfterTheListingIsShown(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.linkDelay = 40 * time.Millisecond
	remote.mu.Unlock()
	if err := remote.Symlink("notes.txt", "/home/test/latest"); err != nil {
		t.Fatal(err)
	}
	if err := remote.Symlink("docs", "/home/test/zzz-docs"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSFTPRefresh)

	waitSFTP(t, state, session, func(view *sftpView) bool {
		for _, row := range view.rows {
			if row.entry.Name == "latest" {
				return row.entry.LinkTarget == ""
			}
		}
		return false
	})

	waitSFTP(t, state, session, func(view *sftpView) bool {
		latest, folderLink := false, false
		for _, row := range view.rows {
			switch row.entry.Name {
			case "latest":
				latest = row.entry.LinkTarget == "notes.txt" && !row.entry.LinkDir
			case "zzz-docs":
				folderLink = row.entry.LinkTarget == "docs" && row.entry.LinkDir
			}
		}
		return latest && folderLink
	})
	if got := strings.Join(rowNames(session.files.rows), ","); got != "docs,zzz-docs,latest,notes.txt" {
		t.Fatalf("rows after the links resolved = %s", got)
	}
}

func TestSFTPListingComparisonKeepsTheResolvedOrder(t *testing.T) {
	when := time.Unix(1_700_000_000, 0)
	rows := []sftpRow{
		{entry: sftpclient.Entry{Name: "docs", Mode: os.ModeDir | 0o755, ModTime: when}},
		{entry: sftpclient.Entry{Name: "zzz-docs", Mode: os.ModeSymlink | 0o777, LinkTarget: "docs", LinkDir: true, ModTime: when}},
		{entry: sftpclient.Entry{Name: "notes.txt", Size: 11, Mode: 0o644, ModTime: when}},
	}
	unresolved := []sftpclient.Entry{
		{Name: "docs", Mode: os.ModeDir | 0o755, ModTime: when},
		{Name: "notes.txt", Size: 11, Mode: 0o644, ModTime: when},
		{Name: "zzz-docs", Mode: os.ModeSymlink | 0o777, ModTime: when},
	}
	if !sameSFTPListing(rows, unresolved) {
		t.Fatal("a listing ordered before its links resolved was treated as different")
	}
	unresolved[1].Size = 12
	if sameSFTPListing(rows, unresolved) {
		t.Fatal("a folder that changed was treated as the same listing")
	}
}

func TestSFTPListingCacheHasAByteBudget(t *testing.T) {
	view := &sftpView{listingLimitBytes: 1000}
	listing := func(name string) []sftpclient.Entry {
		return []sftpclient.Entry{{Name: strings.Repeat(name, 300)}}
	}
	view.remember("/old", listing("a"))
	view.remember("/new", listing("b"))
	view.remember("/newest", listing("c"))
	if _, ok := view.listing("/old"); ok {
		t.Fatal("the oldest listing was not evicted")
	}
	if _, ok := view.listing("/new"); !ok {
		t.Fatal("the second listing was evicted before the budget required it")
	}
	if _, ok := view.listing("/newest"); !ok {
		t.Fatal("the newest listing is missing")
	}
	if view.listingBytes > view.listingLimitBytes {
		t.Fatalf("listing bytes = %d, limit %d", view.listingBytes, view.listingLimitBytes)
	}
	before := view.listingBytes
	view.remember("/huge", []sftpclient.Entry{{Name: strings.Repeat("x", 2000)}})
	if _, ok := view.listing("/huge"); ok {
		t.Fatal("a listing larger than the budget was cached")
	}
	if view.listingBytes != before {
		t.Fatalf("the refused listing changed the budget: %d -> %d", before, view.listingBytes)
	}
	view.forgetListings()
	if view.listingBytes != 0 || len(view.listings) != 0 {
		t.Fatalf("forget left %d listings and %d bytes", len(view.listings), view.listingBytes)
	}
}

func TestALargeRemoteListingIsPreparedInTheBackground(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	for index := 0; index < sftpPrepInlineEntries+88; index++ {
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{
			name: fmt.Sprintf("bulk-%05d.txt", index), size: 1, mode: 0o644, when: time.Unix(1_700_000_000, 0),
		})
	}
	remote.mu.Unlock()
	state.Click(hitSFTPRefresh)
	want := 2 + sftpPrepInlineEntries + 88
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == want })
	if got := viewRowNamed(t, session.files, "bulk-00000.txt"); got != "bulk-00000.txt" {
		t.Fatalf("row = %q", got)
	}
}

func viewRowNamed(t *testing.T, view *sftpView, name string) string {
	t.Helper()
	for _, row := range view.rows {
		if row.entry.Name == name {
			return row.entry.Name
		}
	}
	t.Fatalf("no row %q in %d rows", name, len(view.rows))
	return ""
}

func TestAnOvertakenRemoteListingIsDropped(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	for index := 0; index < sftpPrepInlineEntries+88; index++ {
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{
			name: fmt.Sprintf("bulk-%05d.txt", index), size: 1, mode: 0o644, when: time.Unix(1_700_000_000, 0),
		})
	}
	remote.mu.Unlock()
	view := session.files
	state.Click(hitSFTPRefresh)

	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	clickSFTPRow(t, state, view, "docs")
	state.Click(hitSFTPOpenEntry)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.path == "/home/test/docs" && len(view.rows) == 1
	})
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		state.Wake()
		time.Sleep(time.Millisecond)
		if view.path != "/home/test/docs" || len(view.rows) != 1 {
			t.Fatalf("the overtaken listing landed: %q with %d rows", view.path, len(view.rows))
		}
	}
}

func TestALargeLinkedListingResolvesAfterItIsShown(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.linkDelay = 10 * time.Millisecond
	for index := 0; index < sftpPrepInlineEntries+88; index++ {
		remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{
			name: fmt.Sprintf("bulk-%05d.txt", index), size: 1, mode: 0o644, when: time.Unix(1_700_000_000, 0),
		})
	}
	remote.mu.Unlock()
	if err := remote.Symlink("notes.txt", "/home/test/latest"); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSFTPRefresh)
	want := 3 + sftpPrepInlineEntries + 88
	waitSFTP(t, state, session, func(view *sftpView) bool {
		if len(view.rows) != want {
			return false
		}
		for _, row := range view.rows {
			if row.entry.Name == "latest" {
				return row.entry.LinkTarget == "notes.txt" && !row.entry.LinkDir
			}
		}
		return false
	})
}

// The terminal pane is painted shifted by the files panel, so a wheel over its
// left part lands on window coordinates that are also inside the panel's
// width. That wheel is the terminal's: the panel only owns what is over it.
func TestTheWheelOverTheTerminalBesideTheFilesPanelScrollsTheTerminal(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	shell := fake.shell(t)
	var output strings.Builder
	for line := 1; line <= 200; line++ {
		output.WriteString("line\r\n")
	}
	shell.say(output.String())
	state.Wake()
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	panel := state.contextRect
	if panel.Width == 0 {
		t.Fatal("the paint reported no files panel")
	}
	rows := len(session.files.rows)
	first := session.files.first
	over := pagedIdentity(state, session, terminalTestHit(state, session))
	x, y := panel.X+panel.Width+panel.Width/2, panel.Y+200
	result := state.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: -3 * state.cellHeight, Precise: true, Viewport: size, Target: over})
	if got := session.term.screen.ViewOffset(); got != 3 || !result.Repaint {
		t.Fatalf("a wheel over the terminal beside the panel: offset %d, %+v", got, result)
	}
	if session.files.first != first || len(session.files.rows) != rows {
		t.Fatal("the wheel over the terminal moved the file list")
	}
}

// TestSFTPChmodGridTransitionsThroughTheEventPass drives the permission grid
// through the driver's real pointer event pass, not the test-only Click: the
// dialog body is a page now, and its hand-painted checkbox hits must still
// reach the central dispatcher and flip one bit of the octal field.
func TestSFTPChmodGridTransitionsThroughTheEventPass(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files
	clickSFTPRow(t, state, view, "notes.txt")
	state.Click(hitSFTPChmod)
	if view.dialog != sftpDialogChmod || view.dialogEditor.String() != "644" {
		t.Fatalf("chmod dialog = %d, value %q", view.dialog, view.dialogEditor.String())
	}
	driver := modalEventDriver(t, state)
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), hitSFTPChmodBits.At(4)); !ok {
		t.Fatal("the permission grid is not painted")
	}

	clickPaintedHit(t, driver, hitSFTPChmodBits.At(4))
	if got := view.dialogEditor.String(); got != "664" {
		t.Fatalf("after group-write click = %q, want 664", got)
	}
	if hit, ok := hitByIDInSnapshot(driver.Snapshot(), hitSFTPChmodBits.At(4)); !ok || !hit.Checked {
		t.Fatalf("group-write box after the click = %+v, painted %v", hit, ok)
	}
	clickPaintedHit(t, driver, hitSFTPChmodBits.At(4))
	if got := view.dialogEditor.String(); got != "644" {
		t.Fatalf("after second click = %q, want 644", got)
	}

	replaceSFTPDialogText(t, state, "700")
	clickPaintedHit(t, driver, hitSFTPChmodBits.At(2))
	if got := view.dialogEditor.String(); got != "600" {
		t.Fatalf("after owner-exec click on 700 = %q, want 600", got)
	}
}

func TestSFTPLocateFromTerminalToolbarAndBackgroundMenu(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	view := session.files

	// 1. Toolbar catalog and label include the new action.
	if spec, ok := toolbarSpecFor(toolbarSFTP, "locate-from-terminal"); !ok || spec.id != hitSFTPLocateFromTerminal {
		t.Fatalf("toolbarSFTP missing locate-from-terminal spec: ok=%v spec=%+v", ok, spec)
	}
	if label := state.toolbarLabel(hitSFTPLocateFromTerminal); label == "" {
		t.Fatal("toolbarLabel(hitSFTPLocateFromTerminal) is empty")
	}

	// 2. Before the terminal reports a directory, the action is present on blank
	// background right-click but disabled; never shown on selected rows.
	view.sftpFolder.clearSelection()
	findMenuRow := func(rows menuRows, id gfx.ID) (components.ContextMenuItem, bool) {
		for i := range rows.count {
			entry := rows.entry(i)
			if !entry.separator && entry.item.ID == id {
				return entry.item, true
			}
		}
		return components.ContextMenuItem{}, false
	}
	if item, ok := findMenuRow(state.sftpMenuRows(session, view), hitSFTPMenuLocateFromTerminal); !ok || !item.Disabled {
		t.Fatalf("expected disabled locate-from-terminal menu item before CWD report: ok=%v item=%+v", ok, item)
	}
	clickSFTPRow(t, state, view, "notes.txt")
	if _, ok := findMenuRow(state.sftpMenuRows(session, view), hitSFTPMenuLocateFromTerminal); ok {
		t.Fatal("locate-from-terminal should not appear in selected-file context menu")
	}
	view.sftpFolder.clearSelection()

	// 3. Even with automatic follow disabled, clicking the toolbar button jumps
	// the remote file panel to the terminal's reported directory and records history.
	state.sftpFollowOff = true
	state.sftpTerminalFollow = true
	state.recordTerminalDirectory(session.ID, term.Cwd{Path: "/home/test/docs"}, false)
	if view.path != "/home/test" {
		t.Fatalf("follow-off should keep view at /home/test, got %q", view.path)
	}
	if item, ok := findMenuRow(state.sftpMenuRows(session, view), hitSFTPMenuLocateFromTerminal); !ok || item.Disabled {
		t.Fatalf("expected enabled locate-from-terminal menu item after CWD report: ok=%v item=%+v", ok, item)
	}
	state.Click(hitSFTPLocateFromTerminal)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	if view.terminalPath != "" {
		t.Fatalf("locating files from terminal must not queue reverse terminal cd: %q", view.terminalPath)
	}
	if back, ok := view.sftpFolder.historyTarget(-1); !ok || view.sftpFolder.history.entries[back].path != "/home/test" {
		t.Fatalf("expected previous folder in history, got index=%d (ok=%v)", back, ok)
	}

	// 4. After manually browsing away while follow is ON, the background context
	// menu action jumps back to the terminal's current directory.
	state.sftpFollowOff = false
	state.navigateSFTPDirectory(view, "/home/test")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test" })
	view.sftpFolder.clearSelection()
	state.chooseSFTPMenu(hitSFTPMenuLocateFromTerminal)
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })

	// 5. On an SSH session's local pane toggle, locate-from-terminal is hidden.
	view.local = true
	view.lfolder.clearSelection()
	if _, ok := findMenuRow(state.sftpMenuRows(session, view), hitSFTPMenuLocateFromTerminal); ok {
		t.Fatal("locate-from-terminal should not appear on an SSH session's local pane")
	}
	view.local = false

	// 6. Dual-pane SFTP workspace must NOT show the background menu item.
	state.openSFTPWindow(session)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy
	})
	rt := w.testRemoteTab()
	rt.view.sftpFolder.clearSelection()
	if _, ok := findMenuRow(state.sftpMenuRows(&rt.session, rt.view), hitSFTPMenuLocateFromTerminal); ok {
		t.Fatal("dual-pane SFTP workspace should not show locate-from-terminal in context menu")
	}
}

func TestSFTPLocateTerminalBackgroundMenu(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	shell := fake.shell(t)
	view := session.files
	row := func() (components.ContextMenuItem, bool) {
		rows := state.sftpMenuRows(session, view)
		for i := range rows.count {
			entry := rows.entry(i)
			if !entry.separator && entry.item.ID == hitSFTPMenuLocateTerminal {
				return entry.item, true
			}
		}
		return components.ContextMenuItem{}, false
	}
	view.sftpFolder.clearSelection()
	if item, ok := row(); !ok || item.Disabled || item.Label != state.messages.Tools.FilesLocateTerminal {
		t.Fatalf("remote background locate = %+v, present %v", item, ok)
	}
	if action, ok := sftpMenuAction(hitSFTPMenuLocateTerminal); !ok || action != hitSFTPLocateTerminal {
		t.Fatalf("menu action = %v, present %v", action, ok)
	}
	clickSFTPRow(t, state, view, "notes.txt")
	if _, ok := row(); ok {
		t.Fatal("locate should not appear on a selected file")
	}
	view.sftpFolder.clearSelection()
	view.local = true
	if _, ok := row(); ok {
		t.Fatal("locate should not appear on an SSH session's local pane")
	}
	view.local = false
	session.host.System = sshconn.SystemWindows
	if item, ok := row(); !ok || !item.Disabled {
		t.Fatalf("Windows host locate = %+v, present %v", item, ok)
	}
	session.host.System = sshconn.SystemUnknown
	state.sftpFollowOff = true
	state.sftpTerminalFollow = false
	state.navigateSFTPDirectory(view, "/home/test/docs")
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy && v.path == "/home/test/docs" })
	view.sftpFolder.clearSelection()
	seedIdlePrompt(t, state, session, shell)
	reads := remote.readCount(view.path)
	state.sftpMenu = sftpMenu{open: true, session: session.ID, at: gfx.Point{X: 100, Y: 100}}
	clickPageMenuRow(t, state, state.messages.Tools.FilesLocateTerminal)
	if got := folderSyncInput(shell); got != "" {
		t.Fatalf("cd ran before fresh validation: %q", got)
	}
	waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy })
	if got := folderSyncInput(shell); got != "builtin cd -- '/home/test/docs'\r" {
		t.Fatalf("terminal input = %q", got)
	}
	if remote.readCount(view.path) != reads+1 || view.terminalPath != "" || state.sftpTerminalFollow || !state.sftpFollowOff {
		t.Fatal("menu did not perform a single fresh locate without changing follow settings")
	}
	if state.sftpMenu.open {
		t.Fatal("choosing locate left the context menu open")
	}

	// The terminal worker still owns its view. Use a separate workspace view.
	state.openSFTPWindow(session)
	tab := state.sftpWorkspace.testRemoteTab()
	waitSFTPWorkspace(t, state, func() bool { return tab.ready() && !tab.view.busy })
	tab.view.sftpFolder.clearSelection()
	if sftpMenuRowIDs(state.sftpMenuRows(&tab.session, tab.view))[hitSFTPMenuLocateTerminal] {
		t.Fatal("locate should not appear in a detached file window")
	}
}

func TestSFTPLocateTerminalAfterErasingInput(t *testing.T) {
	for _, tc := range []struct {
		name, initialEcho string
		keys, output      []string
		wantLocate        bool
	}{
		{"backspace", "x", []string{"\x7f"}, []string{"\b \b"}, true},
		{"ctrl-u", "x", []string{"\x15"}, []string{"\b\x1b[K"}, true},
		{"delayed separate echoes", "", []string{"\x7f"}, []string{"x", "\b \b"}, true},
		{"delayed one write", "", []string{"\x15"}, []string{"x\b\x1b[K"}, true},
		{"redraw only", "", []string{"\x7f"}, []string{"\r\x1b[Kuser@host:~$ "}, false},
		{"other text", "", []string{"\x15"}, []string{"y\b \b"}, false},
		{"right prompt", "", []string{"\x7f"}, []string{"\x1b[20Cx\x1b[21D\x1b[K"}, false},
		{"right prompt before backspace", "\x1b[20Cx\x1b[21D", []string{"\x7f"}, []string{"\x1b[K"}, false},
		{"unrelated text before ctrl-u", "y", []string{"\x15"}, []string{"\b\x1b[K"}, false},
		{"second edit needs its own echo", "x", []string{"\x7f", "z", "\x7f"}, []string{"\b \b"}, false},
		{"new typing before erase echo", "x", []string{"\x7f", "z"}, []string{"\b \b"}, false},
		{"ctrl-u with a suffix", "x", []string{"\x1b[D", "\x15"}, []string{"\b"}, false},
		{"history recall", "x", []string{"\x1b[A", "\x15"}, []string{"\b\x1b[K"}, false},
		{"changed prompt", "x", []string{"\x7f"}, []string{"\r\x1b[2KNOT-A-PROMPT!"}, false},
		// Restore the cursor to the empty first row while a second edit row remains.
		{"lower edit row", "x", []string{"\x15"}, []string{"\x1b[?2004h\b\x1b[K\x1b7\r\nsuffix\x1b8"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, fake, _ := openTestSFTP(t)
			shell := fake.shell(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			seedIdlePrompt(t, state, session, shell)
			state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
			if tc.initialEcho != "" {
				shell.say(tc.initialEcho)
				state.Wake()
			}
			state.Click(hitSFTPLocateTerminal)
			if session.files.busy || folderSyncInput(shell) != "x" {
				t.Fatal("locate accepted an unfinished command")
			}
			for _, key := range tc.keys {
				if !state.typed(session, []byte(key)) {
					t.Fatalf("shell rejected %q", key)
				}
			}
			before := folderSyncInput(shell)
			for _, output := range tc.output {
				now += time.Second
				state.Click(hitSFTPLocateTerminal)
				if session.files.busy || folderSyncInput(shell) != before {
					t.Fatal("locate accepted an unacknowledged erase")
				}
				shell.say(output)
				state.Wake()
			}
			if state.terminalLocateReady(session) {
				t.Fatal("locate accepted before the prompt settled")
			}
			now += time.Second
			if state.terminalDirectoryReady(session) || state.terminalExecuteReady(session) {
				t.Fatal("erasing text must not arm automatic following or file execution")
			}
			state.Click(hitSFTPLocateTerminal)
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy })
			want := ""
			if tc.wantLocate {
				want = "builtin cd -- '/home/test'\r"
			}
			if got := strings.TrimPrefix(folderSyncInput(shell), before); got != want {
				t.Fatalf("locate after edit sent %q, want %q", got, want)
			}
		})
	}
}

func TestSFTPLocateWithRightPrompt(t *testing.T) {
	// Zsh writes the right prompt up to the penultimate column.
	const right = "\x1b7\x1b[999C\x1b[5DRIGHT\x1b8"
	for _, tc := range []struct {
		name, echo, erase, output string
		want                      bool
	}{
		{"backspace", "x", "\x7f", "\b \b", true},
		{"delayed ctrl-u", "", "\x15", "x\b \b", true},
		{"redraw only", "", "\x7f", right, false},
		{"wrong echo", "y", "\x7f", "\b \b", false},
		{"changed right", "x", "\x7f", "\b \b" + strings.Replace(right, "RIGHT", "OTHER", 1), false},
		{"missing right", "x", "\x7f", "\b\x1b[K", false},
		{"remaining text", "x", "\x7f", "\bZ\b", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, fake, _ := openTestSFTP(t)
			shell := fake.shell(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			seedIdlePrompt(t, state, session, shell)
			shell.say(right)
			state.Wake()
			state.typed(session, []byte("x"))
			if tc.echo != "" {
				shell.say(tc.echo)
				state.Wake()
			}
			state.typed(session, []byte(tc.erase))
			shell.say(tc.output)
			state.Wake()
			now += time.Second
			if state.terminalDirectoryReady(session) || state.terminalExecuteReady(session) {
				t.Fatal("erasing enabled an automatic action")
			}
			if got := state.terminalLocateReady(session); got != tc.want {
				t.Fatalf("ready = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSFTPLocateAfterZLELineInit(t *testing.T) {
	// When the theme replaces PS1, Zsh's zle-line-init sends the input
	// marker after both sides of the prompt have already been painted.
	const right = "\x1b7\x1b[999C\x1b[5DRIGHT\x1b8"
	for _, tc := range []struct {
		name, suffix string
		want         bool
	}{
		{"first prompt", right, true},
		{"changed theme", right, true},
		{"prefilled input", "\x1b7pending\x1b8" + right, false},
		{"short suffix", "\x1b7\x1b[5Ctext\x1b8", false},
		{"new input marker", right, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, session, fake, _ := openTestSFTP(t)
			shell := fake.shell(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			if tc.name == "changed theme" {
				seedIdlePrompt(t, state, session, shell)
			}
			ready := folderSyncMarker(session, "B")
			shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") +
				"\r\x1b[2Ktheme% " + tc.suffix + ready)
			state.Wake()
			if session.term.pasteInputEmpty() {
				t.Fatal("an existing suffix must still block queued paste")
			}
			state.typed(session, []byte("x"))
			shell.say("x")
			state.Wake()
			state.typed(session, []byte("\x7f"))
			shell.say("\b \b")
			state.Wake()
			if tc.name == "new input marker" {
				shell.say(ready)
				state.Wake()
			}
			now += time.Second
			if got := state.terminalLocateReady(session); got != tc.want {
				t.Fatalf("ready = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSFTPLocateWaitsForErasedPrompt(t *testing.T) {
	for _, change := range []string{
		"none", "moved window", "resize redraw", "new input", "queued output", "new prompt", "new listing",
		"switch tab", "path edit", "menu", "bookmarks", "drop",
	} {
		t.Run(change, func(t *testing.T) {
			state, session, fake, remote := openTestSFTP(t)
			shell := fake.shell(t)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			seedIdlePrompt(t, state, session, shell)
			state.typed(session, []byte("x"))
			shell.say("x")
			state.Wake()
			state.typed(session, []byte("\x15"))
			shell.say("\b\x1b[K")
			state.Wake()
			switch change {
			case "moved window":
				now = 0 // The destination window's clock just started.
				state.configureTerminal(session)
			case "resize redraw":
				size := state.viewport
				size.Width -= 100
				state.Resize(size)
				shell.say("\r\x1b[2Kuser@host:~$ " + folderSyncMarker(session, "B"))
				state.Wake()
			}
			// The web event loop schedules timers in whole milliseconds.
			now += 100*time.Millisecond + 500*time.Microsecond
			var retry func()
			state.options.PostAfter = func(delay time.Duration, fn func()) func() {
				if delay != aiPromptQuiet-100*time.Millisecond {
					t.Fatalf("unexpected delay %v", delay)
				}
				retry = fn
				return func() {}
			}
			before := folderSyncInput(shell)
			state.Click(hitSFTPLocateTerminal)
			if retry == nil || session.files.busy || folderSyncInput(shell) != before {
				t.Fatal("quick locate did not wait for the quiet deadline")
			}
			switch change {
			case "new input":
				state.typed(session, []byte("z"))
			case "queued output":
				shell.say("z")
			case "new prompt":
				shell.say(folderSyncMarker(session, "A") + "other$ " + folderSyncMarker(session, "B"))
				state.Wake()
			case "new listing":
				state.refreshSFTPDirectory(session.files, session.files.path)
				waitSFTP(t, state, session, func(v *sftpView) bool { return len(v.prefetching) == 0 })
			case "switch tab":
				state.activeSessionID = 0
			case "path edit":
				session.files.pathEditing = true
			case "menu":
				state.sftpMenu = sftpMenu{open: true, session: session.ID}
			case "bookmarks":
				session.files.bookmarksOpen = true
			case "drop":
				session.files.dropping = true
			}
			before = folderSyncInput(shell)
			reads := remote.readCount(session.files.path)
			now += aiPromptQuiet - 100*time.Millisecond
			retry()
			waitSFTP(t, state, session, func(v *sftpView) bool { return !v.busy })
			if change == "none" || change == "moved window" || change == "resize redraw" {
				before += "builtin cd -- '/home/test'\r"
				reads++
			}
			if folderSyncInput(shell) != before || remote.readCount(session.files.path) != reads {
				t.Fatalf("input %q, reads %d, want %q and %d", folderSyncInput(shell), remote.readCount(session.files.path), before, reads)
			}
		})
	}
}

func TestSFTPLocateFromLocalTerminal(t *testing.T) {
	firstDir := t.TempDir()
	secondDir := t.TempDir()
	t.Setenv("HOME", firstDir)
	t.Setenv("USERPROFILE", firstDir)
	state := newTestState(t, testOptions(t))
	closeShells(t, state)
	state.options.Invalidate = func() {}
	state.Click(hitHostsLocalTerminal)
	state.Wake()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no local session opened")
	}
	state.Click(hitSFTPOpen)
	view := session.files
	if view == nil || !view.localOnly {
		t.Fatalf("expected localOnly files view, got %+v", view)
	}
	if err := state.listLocal(view, firstDir); err != nil {
		t.Fatal(err)
	}
	state.sftpFollowOff = true
	state.recordTerminalDirectory(session.ID, term.Cwd{Path: secondDir}, false)
	if !sameLocalFolder(view.lfolder.path, firstDir) {
		t.Fatalf("follow-off moved local view unexpectedly: %q", view.lfolder.path)
	}
	view.lfolder.clearSelection()
	if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuLocateFromTerminal] {
		t.Fatal("local terminal files background menu missing locate-from-terminal")
	}
	state.Click(hitSFTPLocateFromTerminal)
	if !sameLocalFolder(view.lfolder.path, secondDir) {
		t.Fatalf("locate-from-terminal did not move local panel: got %q want %q", view.lfolder.path, secondDir)
	}
}
