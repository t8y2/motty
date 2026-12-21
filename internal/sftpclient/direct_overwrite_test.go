package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// bastionNoRenameRemote wraps a real SFTP loopback remote and simulates an
// enterprise bastion/audit gateway (e.g. Huawei Cloud CBH) that rejects
// Rename and PosixRename requests while recording every open, chmod and remove.
type bastionNoRenameRemote struct {
	remote
	mu           sync.Mutex
	renameCalls  int
	opens        []openRecord
	chmods       []string
	removes      []string
	failSeekFrom int64 // when > 0, non-zero Seek on opened handles fails with an error
	onWrite      func()
	onClose      func()
}

type openRecord struct {
	path  string
	flags int
}

func (r *bastionNoRenameRemote) Rename(oldPath, newPath string) error {
	r.mu.Lock()
	r.renameCalls++
	r.mu.Unlock()
	return errors.New("bastion gateway: SSH_FXP_RENAME refused")
}

func (r *bastionNoRenameRemote) PosixRename(oldPath, newPath string) error {
	r.mu.Lock()
	r.renameCalls++
	r.mu.Unlock()
	return errors.New("bastion gateway: posix-rename@openssh.com refused")
}

func (r *bastionNoRenameRemote) OpenTransferFile(path string, flags int) (TransferFile, error) {
	r.mu.Lock()
	r.opens = append(r.opens, openRecord{path: path, flags: flags})
	failSeek := r.failSeekFrom
	onWrite := r.onWrite
	onClose := r.onClose
	r.mu.Unlock()
	file, err := r.remote.OpenTransferFile(path, flags)
	if err != nil || (failSeek <= 0 && onWrite == nil && onClose == nil) {
		return file, err
	}
	return &seekFailTransferFile{TransferFile: file, failAt: failSeek, onWrite: onWrite, onClose: onClose}, nil
}

func (r *bastionNoRenameRemote) Chmod(path string, mode os.FileMode) error {
	r.mu.Lock()
	r.chmods = append(r.chmods, path)
	r.mu.Unlock()
	return r.remote.Chmod(path, mode)
}

func (r *bastionNoRenameRemote) Remove(path string) error {
	r.mu.Lock()
	r.removes = append(r.removes, path)
	r.mu.Unlock()
	return r.remote.Remove(path)
}

func (r *bastionNoRenameRemote) snapshot() (renames int, opens []openRecord, chmods, removes []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.renameCalls, append([]openRecord(nil), r.opens...), append([]string(nil), r.chmods...), append([]string(nil), r.removes...)
}

type seekFailTransferFile struct {
	TransferFile
	failAt  int64
	onWrite func()
	onClose func()
}

func (f *seekFailTransferFile) Write(p []byte) (int, error) {
	n, err := f.TransferFile.Write(p)
	if err == nil && f.onWrite != nil {
		f.onWrite()
	}
	return n, err
}

func (f *seekFailTransferFile) Close() error {
	err := f.TransferFile.Close()
	if f.onClose != nil {
		f.onClose()
	}
	return err
}

func (f *seekFailTransferFile) Seek(offset int64, whence int) (int64, error) {
	if f.failAt > 0 && offset >= f.failAt {
		return 0, errors.New("bastion gateway: non-zero seek not supported")
	}
	return f.TransferFile.Seek(offset, whence)
}

func TestDirectOverwriteUploadsThroughNoRenameGateway(t *testing.T) {
	var gateway *bastionNoRenameRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &bastionNoRenameRemote{remote: base}
		return gateway
	})

	localDir := t.TempDir()
	srcPath := filepath.Join(localDir, "app.bin")
	payloadV1 := []byte("version-1-payload\n")
	if err := os.WriteFile(srcPath, payloadV1, 0o640); err != nil {
		t.Fatal(err)
	}

	// Default mode (directOverwrite == false) stages via .part and fails on rename.
	defaultRes := requireQueuedResult(t, worker.Upload(srcPath, "app.bin"), worker, OperationUpload)
	if defaultRes.Err == nil {
		t.Fatal("default staged upload unexpectedly succeeded on no-rename gateway")
	}
	if renames, _, _, _ := gateway.snapshot(); renames == 0 {
		t.Fatal("default staged upload did not attempt Rename/PosixRename")
	}
	// Clean up partial left by the failed default upload before switching modes.
	partials, err := filepath.Glob(filepath.Join(root, ".motty.*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range partials {
		_ = os.Remove(p)
	}

	// Reset counters and enable direct overwrite.
	gateway.mu.Lock()
	gateway.renameCalls = 0
	gateway.opens = nil
	gateway.chmods = nil
	gateway.removes = nil
	gateway.mu.Unlock()
	worker.SetDirectOverwrite(true)

	// 1. Fresh single-file upload creates the target directly without .part or Rename.
	res := requireQueuedResult(t, worker.Upload(srcPath, "app.bin"), worker, OperationUpload)
	if res.Err != nil || res.Bytes != int64(len(payloadV1)) {
		t.Fatalf("direct new upload = %+v", res)
	}
	if got, err := os.ReadFile(filepath.Join(root, "app.bin")); err != nil || !bytes.Equal(got, payloadV1) {
		t.Fatalf("uploaded content = %q, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(root, "app.bin"))
		if err != nil || info.Mode().Perm() != 0o640 {
			t.Fatalf("new file mode = %v, %v, want 0640", info.Mode().Perm(), err)
		}
	}

	// 2. Overwriting an existing file preserves inode & permissions and skips redundant Chmod.
	targetPath := filepath.Join(root, "app.bin")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(targetPath, 0o751); err != nil {
			t.Fatal(err)
		}
	}
	beforeInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	payloadV2 := []byte("version-2-shorter")
	modTime := time.Date(2025, 4, 5, 6, 7, 8, 0, time.UTC)
	if err := os.WriteFile(srcPath, payloadV2, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(srcPath, modTime, modTime); err != nil {
		t.Fatal(err)
	}

	gateway.mu.Lock()
	gateway.chmods = nil
	gateway.mu.Unlock()

	res = requireQueuedResult(t, worker.Upload(srcPath, "app.bin"), worker, OperationUpload)
	if res.Err != nil || res.Bytes != int64(len(payloadV2)) {
		t.Fatalf("direct overwrite = %+v", res)
	}
	afterInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeInfo, afterInfo) {
		t.Fatal("direct overwrite replaced target inode; want in-place truncation keeping original inode")
	}
	if got, err := os.ReadFile(targetPath); err != nil || !bytes.Equal(got, payloadV2) {
		t.Fatalf("overwritten content = %q, %v", got, err)
	}
	if afterInfo.ModTime().Unix() != modTime.Unix() {
		t.Fatalf("modTime = %v, want %v", afterInfo.ModTime(), modTime)
	}
	if runtime.GOOS != "windows" && afterInfo.Mode().Perm() != 0o751 {
		t.Fatalf("overwritten file mode = %o, want 751", afterInfo.Mode().Perm())
	}
	renames, opens, chmods, removes := gateway.snapshot()
	if renames != 0 {
		t.Fatalf("direct overwrite invoked Rename/PosixRename %d times, want 0", renames)
	}
	if len(chmods) != 0 {
		t.Fatalf("direct overwrite sent redundant Chmod on existing file: %v", chmods)
	}
	if len(removes) != 0 {
		t.Fatalf("direct overwrite called Remove: %v", removes)
	}
	for index, op := range opens {
		if strings.Contains(op.path, ".motty.") || strings.HasSuffix(op.path, ".part") {
			t.Fatalf("direct overwrite opened partial file %q", op.path)
		}
		wantFlags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if index == 0 {
			wantFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
		}
		if op.flags != wantFlags {
			t.Fatalf("open[%d] %q flags = %#x, want %#x", index, op.path, op.flags, wantFlags)
		}
	}
	if leftover, _ := filepath.Glob(filepath.Join(root, ".motty.*")); len(leftover) != 0 {
		t.Fatalf("partial files leaked: %v", leftover)
	}

	// 3. Directory recursive upload and content stream upload also avoid Rename/.part.
	treeDir := filepath.Join(localDir, "bundle")
	if err := os.MkdirAll(filepath.Join(treeDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(treeDir, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(treeDir, "sub", "b.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirID, queued := worker.QueueUpload(treeDir, "bundle", true, ExistingReplace)
	dirRes := queueResult(t, dirID, queued, worker)
	if dirRes.Err != nil || dirRes.Files != 2 {
		t.Fatalf("direct recursive upload = %+v", dirRes)
	}
	if got, err := os.ReadFile(filepath.Join(root, "bundle", "sub", "b.txt")); err != nil || string(got) != "beta" {
		t.Fatalf("bundle/sub/b.txt = %q, %v", got, err)
	}

	contentData := []byte("picked-stream-bytes")
	streamID, queued := worker.QueueUploadContent("picked.txt", "picked.txt", int64(len(contentData)), modTime, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(contentData)), nil
	}, ExistingReplace)
	streamRes := queueResult(t, streamID, queued, worker)
	if streamRes.Err != nil {
		t.Fatalf("direct content upload = %+v", streamRes)
	}
	if got, err := os.ReadFile(filepath.Join(root, "picked.txt")); err != nil || !bytes.Equal(got, contentData) {
		t.Fatalf("picked.txt = %q, %v", got, err)
	}
	if renames, _, _, _ := gateway.snapshot(); renames != 0 {
		t.Fatalf("direct uploads invoked Rename %d times, want 0", renames)
	}
}

func TestDirectOverwriteRespectsConflictSkipSymlinkAndResumePolicies(t *testing.T) {
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return &bastionNoRenameRemote{remote: base}
	})
	worker.SetDirectOverwrite(true)

	localDir := t.TempDir()
	srcPath := filepath.Join(localDir, "src.txt")
	if err := os.WriteFile(srcPath, []byte("new-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingPath := filepath.Join(root, "existing.txt")
	if err := os.WriteFile(existingPath, []byte("keep-original"), 0o644); err != nil {
		t.Fatal(err)
	}

	// ExistingFail must return ConflictError without truncating the destination.
	id, queued := worker.QueueUpload(srcPath, "existing.txt", false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, ErrDestinationExists) {
		t.Fatalf("ExistingFail err = %v, want ErrDestinationExists", res.Err)
	}
	if got, _ := os.ReadFile(existingPath); string(got) != "keep-original" {
		t.Fatalf("ExistingFail modified destination: %q", got)
	}

	// ExistingSkip must leave the destination untouched.
	id, queued = worker.QueueUpload(srcPath, "existing.txt", false, ExistingSkip)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil || res.Skipped.Files != 1 {
		t.Fatalf("ExistingSkip result = %+v", res)
	}
	if got, _ := os.ReadFile(existingPath); string(got) != "keep-original" {
		t.Fatalf("ExistingSkip modified destination: %q", got)
	}

	// ExistingResume in direct mode rewrites from offset 0 (no partial file exists).
	id, queued = worker.QueueUploadResume(srcPath, "existing.txt", 4, int64(len("new-content")), sourceModTime(t, srcPath))
	res = queueResult(t, id, queued, worker)
	if res.Err != nil || res.Resumed != 0 {
		t.Fatalf("direct ExistingResume = %+v, want nil err and Resumed=0", res)
	}
	if got, _ := os.ReadFile(existingPath); string(got) != "new-content" {
		t.Fatalf("direct ExistingResume content = %q", got)
	}

	// Destination directory must fail with ConflictError.
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	id, queued = worker.QueueUpload(srcPath, "adir", false, ExistingReplace)
	res = queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, ErrDestinationExists) {
		t.Fatalf("directory destination err = %v, want ErrDestinationExists", res.Err)
	}

	// Destination symlink must be rejected without modifying the symlink target.
	if runtime.GOOS != "windows" {
		secret := filepath.Join(root, "secret.txt")
		if err := os.WriteFile(secret, []byte("do-not-touch"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
			t.Fatal(err)
		}
		id, queued = worker.QueueUpload(srcPath, "link.txt", false, ExistingReplace)
		res = queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, ErrSymbolicLink) {
			t.Fatalf("symlink destination err = %v, want ErrSymbolicLink", res.Err)
		}
		if got, _ := os.ReadFile(secret); string(got) != "do-not-touch" {
			t.Fatalf("symlink target was modified: %q", got)
		}
	}
}

func TestDirectOverwriteCancelNeverRemovesTarget(t *testing.T) {
	var gateway *bastionNoRenameRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &bastionNoRenameRemote{remote: base}
		return gateway
	})
	worker.SetDirectOverwrite(true)

	targetPath := filepath.Join(root, "live.log")
	if err := os.WriteFile(targetPath, []byte("initial-log"), 0o644); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	const totalSize = 256 * 1024
	openSource := func() (io.ReadCloser, error) {
		return &blockingCancelReader{
			first:   bytes.Repeat([]byte("a"), 32*1024),
			started: started,
			release: release,
			once:    &once,
		}, nil
	}

	id, queued := worker.QueueUploadContent("live.log", "live.log", totalSize, time.Now(), openSource, ExistingReplace)
	if !queued {
		t.Fatal("upload was not queued")
	}
	<-started
	if !worker.CancelTransfer(id) {
		t.Fatal("CancelTransfer returned false")
	}
	close(release)

	res := queueResult(t, id, true, worker)
	if !errors.Is(res.Err, ErrCanceled) {
		t.Fatalf("canceled upload err = %v, want ErrCanceled", res.Err)
	}
	if _, err := os.Stat(targetPath); err != nil {
		t.Fatalf("target file disappeared after cancel: %v", err)
	}
	if _, _, _, removes := gateway.snapshot(); len(removes) != 0 {
		t.Fatalf("direct overwrite called Remove on cancel: %v", removes)
	}
}

type blockingCancelReader struct {
	first   []byte
	sent    bool
	started chan struct{}
	release chan struct{}
	once    *sync.Once
}

func (r *blockingCancelReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.first)
		r.once.Do(func() { close(r.started) })
		return n, nil
	}
	<-r.release
	return 0, io.EOF
}

func (r *blockingCancelReader) Close() error { return nil }

func TestDirectOverwritePauseResumeAndSeekFailure(t *testing.T) {
	firstWrite := make(chan struct{})
	releaseWrite := make(chan struct{})
	pausedClosed := make(chan struct{})
	var gateway *bastionNoRenameRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &bastionNoRenameRemote{
			remote:       base,
			failSeekFrom: 1,
			onWrite: func() {
				select {
				case <-firstWrite:
				default:
					close(firstWrite)
				}
				<-releaseWrite
			},
			onClose: func() {
				select {
				case <-pausedClosed:
				default:
					close(pausedClosed)
				}
			},
		}
		return gateway
	})
	worker.SetDirectOverwrite(true)

	localPath, _ := randomFile(t, 4<<20)
	targetPath := filepath.Join(root, "paused.bin")
	if err := os.WriteFile(targetPath, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueUpload(localPath, "paused.bin", false, ExistingReplace)
	if !queued {
		t.Fatal("upload not queued")
	}
	<-firstWrite
	if !worker.Pause(id) {
		t.Fatal("Pause returned false")
	}
	close(releaseWrite)
	// Wait until the paused upload has actually closed its handle before resuming.
	select {
	case <-pausedClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("paused upload did not close handle")
	}

	if !worker.Resume(id) {
		t.Fatal("Resume returned false")
	}
	res := queueResult(t, id, true, worker)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "direct overwrite cannot resume after pause") {
		t.Fatalf("expected clear seek-resume error, got %v", res.Err)
	}
	if _, _, _, removes := gateway.snapshot(); len(removes) != 0 {
		t.Fatalf("failed pause resume removed target: %v", removes)
	}
}

func TestDirectOverwriteDocumentSaveUsesInPlaceAndKeepsRevisionCheck(t *testing.T) {
	var gateway *bastionNoRenameRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &bastionNoRenameRemote{remote: base}
		return gateway
	})
	worker.SetDirectOverwrite(true)

	targetPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(targetPath, []byte("port: 8080\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatal(err)
	}

	opened := requireQueuedResult(t, worker.OpenText("config.yaml"), worker, OperationOpenText)
	if opened.Err != nil {
		t.Fatalf("OpenText err = %v", opened.Err)
	}

	saved := requireQueuedResult(t, worker.SaveText("config.yaml", "port: 9090\n", opened.Document.Revision, false), worker, OperationSaveText)
	if saved.Err != nil {
		t.Fatalf("SaveText in direct mode failed: %v", saved.Err)
	}
	if got, _ := os.ReadFile(targetPath); string(got) != "port: 9090\n" {
		t.Fatalf("saved content = %q", got)
	}
	afterInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeInfo, afterInfo) {
		t.Fatal("direct SaveText replaced target inode")
	}
	if renames, _, _, _ := gateway.snapshot(); renames != 0 {
		t.Fatalf("direct SaveText called Rename %d times", renames)
	}

	// Stale revision must still fail with ErrRemoteChanged without overwriting.
	stale := requireQueuedResult(t, worker.SaveText("config.yaml", "port: 1111\n", opened.Document.Revision, false), worker, OperationSaveText)
	if !errors.Is(stale.Err, ErrRemoteChanged) {
		t.Fatalf("stale SaveText err = %v, want ErrRemoteChanged", stale.Err)
	}
	if got, _ := os.ReadFile(targetPath); string(got) != "port: 9090\n" {
		t.Fatalf("stale SaveText overwrote file: %q", got)
	}

	// SaveDocument also succeeds without Rename.
	docOpen := requireQueuedResult(t, worker.OpenDocument("config.yaml", MaxEditFileBytes), worker, OperationOpenDocument)
	if docOpen.Err != nil {
		t.Fatalf("OpenDocument err = %v", docOpen.Err)
	}
	docSave := requireQueuedResult(t, worker.SaveDocument("config.yaml", []byte("port: 7070\n"), saved.Document.Revision, MaxEditFileBytes), worker, OperationSaveDocument)
	if docSave.Err != nil {
		t.Fatalf("SaveDocument in direct mode failed: %v", docSave.Err)
	}
	if got, _ := os.ReadFile(targetPath); string(got) != "port: 7070\n" {
		t.Fatalf("SaveDocument content = %q", got)
	}
	if renames, _, _, _ := gateway.snapshot(); renames != 0 {
		t.Fatalf("direct SaveDocument called Rename %d times", renames)
	}
}

type closeTrackingReadCloser struct {
	io.Reader
	closed bool
}

func (c *closeTrackingReadCloser) Close() error {
	c.closed = true
	return nil
}

func TestDirectOverwriteOpenSourceFailurePreservesExistingDestination(t *testing.T) {
	var gateway *bastionNoRenameRemote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &bastionNoRenameRemote{remote: base}
		return gateway
	})
	worker.SetDirectOverwrite(true)

	targetPath := filepath.Join(root, "important.conf")
	original := []byte("keep-every-byte-intact\n")
	if err := os.WriteFile(targetPath, original, 0o644); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(targetPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Content stream whose openSource fails must fail before opening/truncating remotePath.
	openErr := errors.New("source disappeared before read")
	id, queued := worker.QueueUploadContent("important.conf", "important.conf", 128, time.Now(), func() (io.ReadCloser, error) {
		return nil, openErr
	}, ExistingReplace)
	res := queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, openErr) {
		t.Fatalf("openSource failure err = %v, want %v", res.Err, openErr)
	}
	if got, err := os.ReadFile(targetPath); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("destination was truncated or altered after openSource failure: %q, %v", got, err)
	}
	afterInfo, err := os.Stat(targetPath)
	if err != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("destination inode changed after openSource failure: %v", err)
	}
	if _, opens, _, removes := gateway.snapshot(); len(opens) != 0 || len(removes) != 0 {
		t.Fatalf("destination should not have been opened or removed on openSource failure: opens=%+v removes=%v", opens, removes)
	}

	// 2. Unreadable local file (passes os.Lstat, fails os.Open) must preserve destination.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		unreadable := filepath.Join(t.TempDir(), "secret.conf")
		if err := os.WriteFile(unreadable, []byte("unreadable"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(unreadable, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

		id, queued = worker.QueueUpload(unreadable, "important.conf", false, ExistingReplace)
		res = queueResult(t, id, queued, worker)
		if res.Err == nil {
			t.Fatal("unreadable source upload unexpectedly succeeded")
		}
		if got, err := os.ReadFile(targetPath); err != nil || !bytes.Equal(got, original) {
			t.Fatalf("destination was truncated after unreadable local source: %q, %v", got, err)
		}
		if _, opens, _, _ := gateway.snapshot(); len(opens) != 0 {
			t.Fatalf("destination was opened despite unreadable local source: %+v", opens)
		}
	}

	// 3. When openSource succeeds but opening the remote destination fails, source is still closed.
	tracked := &closeTrackingReadCloser{Reader: bytes.NewReader([]byte("payload"))}
	id, queued = worker.QueueUploadContent("missing.conf", "no-such-dir/missing.conf", 7, time.Now(), func() (io.ReadCloser, error) {
		return tracked, nil
	}, ExistingReplace)
	res = queueResult(t, id, queued, worker)
	if res.Err == nil {
		t.Fatal("upload to missing remote directory unexpectedly succeeded")
	}
	if !tracked.closed {
		t.Fatal("source handle leaked when opening remote destination failed")
	}
}

// blindOnceNoRenameRemote returns os.ErrNotExist on the first Lstat for each
// configured path (simulating a destination created after Lstat/scan) while
// also refusing Rename/PosixRename like a restricted bastion gateway.
type blindOnceNoRenameRemote struct {
	bastionNoRenameRemote
	blindMu *sync.Mutex
	blind   map[string]int
}

func (r *blindOnceNoRenameRemote) Lstat(p string) (os.FileInfo, error) {
	r.blindMu.Lock()
	if n := r.blind[p]; n > 0 {
		r.blind[p] = n - 1
		r.blindMu.Unlock()
		return nil, os.ErrNotExist
	}
	r.blindMu.Unlock()
	return r.remote.Lstat(p)
}

func TestDirectOverwriteExclusiveCreateHandlesTOCTOUCollisions(t *testing.T) {
	var gateway *blindOnceNoRenameRemote
	var blindMu sync.Mutex
	blind := map[string]int{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &blindOnceNoRenameRemote{
			bastionNoRenameRemote: bastionNoRenameRemote{remote: base},
			blindMu:               &blindMu,
			blind:                 blind,
		}
		return gateway
	})
	worker.SetDirectOverwrite(true)

	setBlind := func(name string, n int) {
		blindMu.Lock()
		blind[name] = n
		blindMu.Unlock()
	}

	srcPath := filepath.Join(t.TempDir(), "new.txt")
	if err := os.WriteFile(srcPath, []byte("new-payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. ExistingFail: file appears after Lstat -> O_EXCL fails, file is NOT truncated, returns ErrDestinationExists.
	failTarget := filepath.Join(root, "raced-fail.txt")
	if err := os.WriteFile(failTarget, []byte("keep-fail-original"), 0o644); err != nil {
		t.Fatal(err)
	}
	setBlind("raced-fail.txt", 1)

	id, queued := worker.QueueUpload(srcPath, "raced-fail.txt", false, ExistingFail)
	res := queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, ErrDestinationExists) {
		t.Fatalf("TOCTOU ExistingFail err = %v, want ErrDestinationExists", res.Err)
	}
	if got, _ := os.ReadFile(failTarget); string(got) != "keep-fail-original" {
		t.Fatalf("TOCTOU ExistingFail truncated raced destination: %q", got)
	}

	// 2. ExistingSkip: file appears after Lstat -> O_EXCL fails, skipped without truncation.
	skipTarget := filepath.Join(root, "raced-skip.txt")
	if err := os.WriteFile(skipTarget, []byte("keep-skip-original"), 0o644); err != nil {
		t.Fatal(err)
	}
	setBlind("raced-skip.txt", 1)

	id, queued = worker.QueueUpload(srcPath, "raced-skip.txt", false, ExistingSkip)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil || res.Skipped.Files != 1 {
		t.Fatalf("TOCTOU ExistingSkip result = %+v, want skipped=1", res)
	}
	if got, _ := os.ReadFile(skipTarget); string(got) != "keep-skip-original" {
		t.Fatalf("TOCTOU ExistingSkip truncated raced destination: %q", got)
	}

	// 3. ExistingKeepBoth: numbered candidate appears between Lstat and Open ->
	// O_EXCL rejects it without truncation and uploadKeepBoth advances to "(2)".
	if err := os.WriteFile(filepath.Join(root, "copy.txt"), []byte("base"), 0o644); err != nil {
		t.Fatal(err)
	}
	copy1 := filepath.Join(root, "copy (1).txt")
	if err := os.WriteFile(copy1, []byte("keep-numbered-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	// uploadKeepBoth calls Lstat once, and uploadStreamWithOptions calls Lstat once.
	setBlind("copy (1).txt", 2)

	id, queued = worker.QueueUpload(srcPath, "copy.txt", false, ExistingKeepBoth)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil || res.Path != "copy (2).txt" {
		t.Fatalf("TOCTOU ExistingKeepBoth result = %+v, want copy (2).txt", res)
	}
	if got, _ := os.ReadFile(copy1); string(got) != "keep-numbered-1" {
		t.Fatalf("TOCTOU ExistingKeepBoth truncated raced copy (1).txt: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "copy (2).txt")); string(got) != "new-payload" {
		t.Fatalf("TOCTOU ExistingKeepBoth copy (2).txt = %q", got)
	}

	// 4. ExistingReplace: file appears after Lstat -> O_EXCL detects collision,
	// falls back to in-place truncation keeping original inode & permissions, zero Rename.
	replaceTarget := filepath.Join(root, "raced-replace.txt")
	if err := os.WriteFile(replaceTarget, []byte("old-longer-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(replaceTarget, 0o751); err != nil {
			t.Fatal(err)
		}
	}
	beforeInfo, err := os.Stat(replaceTarget)
	if err != nil {
		t.Fatal(err)
	}
	setBlind("raced-replace.txt", 1)

	id, queued = worker.QueueUpload(srcPath, "raced-replace.txt", false, ExistingReplace)
	res = queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("TOCTOU ExistingReplace err = %v", res.Err)
	}
	afterInfo, err := os.Stat(replaceTarget)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeInfo, afterInfo) {
		t.Fatal("TOCTOU ExistingReplace replaced inode instead of truncating in place")
	}
	if runtime.GOOS != "windows" && afterInfo.Mode().Perm() != 0o751 {
		t.Fatalf("TOCTOU ExistingReplace mode = %o, want 751", afterInfo.Mode().Perm())
	}
	if got, _ := os.ReadFile(replaceTarget); string(got) != "new-payload" {
		t.Fatalf("TOCTOU ExistingReplace content = %q", got)
	}

	// 5. Symlink appearing after Lstat must be rejected even under ExistingReplace.
	if runtime.GOOS != "windows" {
		secret := filepath.Join(root, "raced-secret.txt")
		if err := os.WriteFile(secret, []byte("untouched-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, filepath.Join(root, "raced-link.txt")); err != nil {
			t.Fatal(err)
		}
		setBlind("raced-link.txt", 1)

		id, queued = worker.QueueUpload(srcPath, "raced-link.txt", false, ExistingReplace)
		res = queueResult(t, id, queued, worker)
		if !errors.Is(res.Err, ErrSymbolicLink) {
			t.Fatalf("TOCTOU symlink err = %v, want ErrSymbolicLink", res.Err)
		}
		if got, _ := os.ReadFile(secret); string(got) != "untouched-secret" {
			t.Fatalf("TOCTOU symlink target was modified: %q", got)
		}
	}

	if renames, _, _, _ := gateway.snapshot(); renames != 0 {
		t.Fatalf("TOCTOU direct overwrite invoked Rename %d times, want 0", renames)
	}
}

func TestDirectOverwriteRemoteCopyKeepsStagingForHardLinks(t *testing.T) {
	var openedPaths []string
	var mu sync.Mutex
	var sharedRemote Remote
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		wrapped := &recordingTransferRemote{
			remote: base,
			onOpen: func(p string, flags int) {
				mu.Lock()
				openedPaths = append(openedPaths, p)
				mu.Unlock()
			},
		}
		sharedRemote = wrapped
		return wrapped
	})
	worker.SetDirectOverwrite(true)

	srcDir := filepath.Join(root, "src")
	dstDir := filepath.Join(root, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("precious-hardlink-content-must-not-be-truncated")
	srcFile := filepath.Join(srcDir, "shared.dat")
	dstFile := filepath.Join(dstDir, "shared.dat")
	if err := os.WriteFile(srcFile, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(srcFile, dstFile); err != nil {
		t.Skipf("hard links unsupported on this filesystem: %v", err)
	}

	// Trigger subsystem open once so sharedRemote is populated for QueueRemoteCopy.
	if res := requireQueuedResult(t, worker.List("src"), worker, OperationList); res.Err != nil {
		t.Fatalf("List src: %v", res.Err)
	}

	id, queued := worker.QueueRemoteCopy(RemoteCopyRequest{
		Source:      func() (Remote, error) { return &nonClosingRemote{Remote: sharedRemote}, nil },
		SourceRoot:  "src",
		Sources:     []string{"src/shared.dat"},
		Destination: "dst",
		Policy:      ExistingReplace,
	})
	res := queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("QueueRemoteCopy hard link failed: %v", res.Err)
	}
	if got, err := os.ReadFile(dstFile); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("destination hard link corrupted/truncated: %q, %v", got, err)
	}
	if got, err := os.ReadFile(srcFile); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("source hard link corrupted/truncated: %q, %v", got, err)
	}

	mu.Lock()
	defer mu.Unlock()
	staged := false
	for _, p := range openedPaths {
		if strings.Contains(p, ".motty.") && strings.HasSuffix(p, ".part") {
			staged = true
			break
		}
	}
	if !staged {
		t.Fatalf("remote copy did not use independent staging under direct mode: opens=%v", openedPaths)
	}
}

type recordingTransferRemote struct {
	remote
	onOpen func(path string, flags int)
}

func (r *recordingTransferRemote) OpenTransferFile(path string, flags int) (TransferFile, error) {
	if r.onOpen != nil {
		r.onOpen(path, flags)
	}
	return r.remote.OpenTransferFile(path, flags)
}

type nonClosingRemote struct {
	Remote
}

func (r *nonClosingRemote) Close() error { return nil }

func (r *nonClosingRemote) Lstat(p string) (os.FileInfo, error) {
	return r.Remote.(transferRemote).Lstat(p)
}
func (r *nonClosingRemote) OpenTransferFile(p string, flags int) (TransferFile, error) {
	return r.Remote.(transferRemote).OpenTransferFile(p, flags)
}
func (r *nonClosingRemote) Mkdir(p string) error {
	return r.Remote.(transferRemote).Mkdir(p)
}
func (r *nonClosingRemote) Rename(a, b string) error {
	return r.Remote.(transferRemote).Rename(a, b)
}
func (r *nonClosingRemote) PosixRename(a, b string) error {
	return r.Remote.(transferRemote).PosixRename(a, b)
}
func (r *nonClosingRemote) Remove(p string) error {
	return r.Remote.(transferRemote).Remove(p)
}
func (r *nonClosingRemote) Chmod(p string, m os.FileMode) error {
	return r.Remote.(transferRemote).Chmod(p, m)
}

func TestDirectOverwritePreservesIsolatedUploadStaging(t *testing.T) {
	var openedPaths []string
	var mu sync.Mutex
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return &recordingTransferRemote{
			remote: base,
			onOpen: func(p string, flags int) {
				mu.Lock()
				openedPaths = append(openedPaths, p)
				mu.Unlock()
			},
		}
	})
	worker.SetDirectOverwrite(true)

	targetPath := filepath.Join(root, "isolated.bin")
	if err := os.WriteFile(targetPath, []byte("original-isolated"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(t.TempDir(), "src.bin")
	if err := os.WriteFile(srcPath, []byte("replacement-isolated"), 0o644); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueIsolatedUpload(srcPath, "isolated.bin", ExistingReplace)
	res := queueResult(t, id, queued, worker)
	if res.Err != nil {
		t.Fatalf("QueueIsolatedUpload under direct mode failed: %v", res.Err)
	}
	if got, _ := os.ReadFile(targetPath); string(got) != "replacement-isolated" {
		t.Fatalf("isolated.bin = %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(openedPaths) != 1 || !strings.Contains(openedPaths[0], ".motty.") || openedPaths[0] == "isolated.bin" {
		t.Fatalf("QueueIsolatedUpload bypassed isolated staging under direct mode: opens=%v", openedPaths)
	}
}

// swapToSymlinkAfterReadDirRemote replaces a regular file with a symlink right
// after ReadDir caches it as a regular file, testing the pre-O_TRUNC Lstat
// recheck for cached directory-upload entries.
type swapToSymlinkAfterReadDirRemote struct {
	bastionNoRenameRemote
	once   sync.Once
	target string
	secret string
}

func (r *swapToSymlinkAfterReadDirRemote) ReadDir(p string) ([]os.FileInfo, error) {
	entries, err := r.remote.ReadDir(p)
	if err == nil && r.target != "" {
		r.once.Do(func() {
			_ = os.Remove(r.target)
			_ = os.Symlink(r.secret, r.target)
		})
	}
	return entries, err
}

func TestDirectOverwriteRechecksCachedDirectoryEntryBeforeTruncating(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}
	var gateway *swapToSymlinkAfterReadDirRemote
	var targetPath, secretPath string
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		gateway = &swapToSymlinkAfterReadDirRemote{
			bastionNoRenameRemote: bastionNoRenameRemote{remote: base},
			target:                targetPath,
			secret:                secretPath,
		}
		return gateway
	})
	worker.SetDirectOverwrite(true)

	remoteDir := filepath.Join(root, "deploy")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetPath = filepath.Join(remoteDir, "app.conf")
	secretPath = filepath.Join(root, "secret.conf")
	if err := os.WriteFile(targetPath, []byte("old-config"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretPath, []byte("must-stay-intact"), 0o600); err != nil {
		t.Fatal(err)
	}

	localDir := filepath.Join(t.TempDir(), "deploy")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "app.conf"), []byte("new-config"), 0o644); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueUpload(localDir, "deploy", true, ExistingReplace)
	res := queueResult(t, id, queued, worker)
	if !errors.Is(res.Err, ErrSymbolicLink) {
		t.Fatalf("directory upload after cached regular file became symlink: err = %v, want ErrSymbolicLink", res.Err)
	}
	if got, err := os.ReadFile(secretPath); err != nil || string(got) != "must-stay-intact" {
		t.Fatalf("symlink target was modified: %q, %v", got, err)
	}
	if _, opens, _, _ := gateway.snapshot(); len(opens) != 0 {
		t.Fatalf("destination should not have been opened once replaced by symlink: opens=%+v", opens)
	}
}

func TestDirectOverwriteRechecksContentDestinationAfterSourceOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote { return &bastionNoRenameRemote{remote: base} })
	worker.SetDirectOverwrite(true)
	target := filepath.Join(root, "target")
	other := filepath.Join(root, "other")
	for _, file := range []string{target, other} {
		if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, ok := worker.QueueUploadContent("content", "target", 3, time.Now(), func() (io.ReadCloser, error) {
		if err := os.Remove(target); err != nil {
			return nil, err
		}
		if err := os.Symlink(other, target); err != nil {
			return nil, err
		}
		return io.NopCloser(strings.NewReader("new")), nil
	}, ExistingReplace)
	if res := queueResult(t, id, ok, worker); !errors.Is(res.Err, ErrSymbolicLink) {
		t.Errorf("swapped target: got %v, want ErrSymbolicLink", res.Err)
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "original" {
		t.Fatalf("link target changed: %q, %v", got, err)
	}
}

func TestDirectOverwriteRejectsOverlapUntilResumeCompletes(t *testing.T) {
	started, release, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var firstWrite, firstClose sync.Once
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		return &bastionNoRenameRemote{remote: base, onWrite: func() { firstWrite.Do(func() { close(started); <-release }) }, onClose: func() { firstClose.Do(func() { close(closed) }) }}
	})
	worker.SetDirectOverwrite(true)
	worker.SetParallel(2)
	long, want := randomFile(t, 4<<20)
	short, second := randomFile(t, 71)
	id, ok := worker.QueueUpload(long, "same.bin", false, ExistingReplace)
	if !ok {
		t.Fatal("first upload not queued")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("write did not start")
	}
	paused := worker.Pause(id)
	close(release)
	if !paused {
		t.Fatal("pause failed")
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("paused handle still open")
	}
	other, ok := worker.QueueUpload(short, "./same.bin", false, ExistingReplace)
	if res := queueResult(t, other, ok, worker); !errors.Is(res.Err, errDirectUploadBusy) {
		t.Errorf("overlapping upload: got %v, want destination busy", res.Err)
	}
	if !worker.Resume(id) {
		t.Fatal("resume failed")
	}
	if res := queueResult(t, id, true, worker); res.Err != nil {
		t.Fatal(res.Err)
	}
	check := func(data []byte) {
		t.Helper()
		if got, err := os.ReadFile(filepath.Join(root, "same.bin")); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("wrong destination after upload: %d bytes, want %d, %v", len(got), len(data), err)
		}
	}
	check(want)
	retry, ok := worker.QueueUpload(short, "same.bin", false, ExistingReplace)
	if res := queueResult(t, retry, ok, worker); res.Err != nil {
		t.Fatal(res.Err)
	}
	check(second)
}
