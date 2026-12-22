package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

func queueResult(t *testing.T, id uint64, queued bool, worker *Worker) Result {
	t.Helper()
	if !queued || id == 0 {
		t.Fatal("transfer was not queued")
	}
	result := waitResult(t, worker)
	if result.TransferID != id {
		t.Fatalf("result transfer = %d, want %d", result.TransferID, id)
	}
	return result
}

// linkRecorder keeps the target text of every link the worker asks a server
// for. The in-process test server joins a relative target to its own folder,
// which OpenSSH does not, so what the server stored cannot show what was sent.
type linkRecorder struct {
	remote
	mu   sync.Mutex
	sent map[string]string
}

func (recorder *linkRecorder) Symlink(target, link string) error {
	recorder.mu.Lock()
	recorder.sent[link] = target
	recorder.mu.Unlock()
	return recorder.remote.Symlink(target, link)
}

// makeAppTree builds a folder in the shape of a macOS .app bundle and returns
// the links in it, by path relative to the folder, with their target text.
func makeAppTree(t *testing.T, base string) map[string]string {
	t.Helper()
	versions := filepath.Join(base, "Contents", "Frameworks", "X.framework", "Versions")
	if err := os.MkdirAll(filepath.Join(versions, "A"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versions, "A", "X"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"Contents/Frameworks/X.framework/Versions/Current": "A",
		"Contents/up":             "../..",
		"Contents/Frameworks/abs": "/etc/hosts",
		"Contents/dangling":       "missing",
	}
	for link, target := range links {
		linkPath := filepath.Join(base, filepath.FromSlash(link))
		if err := os.Symlink(target, linkPath); err != nil {
			if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
				t.Skipf("Windows account lacks symbolic-link privilege: %v", err)
			}
			t.Fatal(err)
		}

		storedTarget, err := os.Readlink(linkPath)
		if err != nil {
			t.Fatal(err)
		}
		links[link] = storedTarget
	}
	return links
}

type traversalRemote struct {
	infos []os.FileInfo
}

func (remote *traversalRemote) Getwd() (string, error)                { return "/", nil }
func (remote *traversalRemote) ReadDir(string) ([]os.FileInfo, error) { return remote.infos, nil }
func (remote *traversalRemote) Open(string) (io.ReadCloser, error)    { return nil, os.ErrNotExist }
func (remote *traversalRemote) Close() error                          { return nil }
func (remote *traversalRemote) Lstat(name string) (os.FileInfo, error) {
	if name == "/root" {
		return fakeInfo{name: "root", mode: os.ModeDir | 0o755}, nil
	}
	return nil, os.ErrNotExist
}
func (remote *traversalRemote) OpenTransferFile(string, int) (TransferFile, error) {
	return nil, os.ErrNotExist
}
func (remote *traversalRemote) Mkdir(string) error               { return nil }
func (remote *traversalRemote) Rename(string, string) error      { return nil }
func (remote *traversalRemote) PosixRename(string, string) error { return nil }
func (remote *traversalRemote) Remove(string) error              { return nil }
func (remote *traversalRemote) Chmod(string, os.FileMode) error  { return nil }

// asideRemote is a server whose posix-rename is refused, the way gateways that
// proxy it as a plain rename refuse it, and whose rename never replaces.
type asideRemote struct {
	*traversalRemote
	files map[string]string
	// failInto makes the rename onto this name fail once the old file left it.
	failInto string
	// failRestore makes moving the old file back fail too.
	failRestore bool
	// refusal, when set, is the error those failing renames answer with.
	refusal error
}

func (remote *asideRemote) PosixRename(string, string) error {
	return &sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)}
}

func (remote *asideRemote) Rename(oldPath, newPath string) error {
	content, ok := remote.files[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	if _, taken := remote.files[newPath]; taken {
		return &sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)}
	}
	if newPath == remote.failInto && (oldPath == ".part" || remote.failRestore) {
		if remote.refusal != nil {
			return remote.refusal
		}
		return &sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)}
	}
	delete(remote.files, oldPath)
	remote.files[newPath] = content
	return nil
}

func (remote *asideRemote) Remove(name string) error {
	delete(remote.files, name)
	return nil
}

// advertisedAsideRemote advertises posix-rename and answers it with code.
type advertisedAsideRemote struct {
	*asideRemote
	code uint32
}

func (remote *advertisedAsideRemote) HasExtension(name string) (string, bool) {
	return "1", name == posixRenameExtension
}

func (remote *advertisedAsideRemote) PosixRename(string, string) error {
	return &sftp.StatusError{Code: remote.code}
}

type extensionRenameRemote struct {
	*traversalRemote
	advertised  bool
	posixCalls  int
	renameCalls int
	removeCalls int
}

func (remote *extensionRenameRemote) HasExtension(name string) (string, bool) {
	if name == posixRenameExtension && remote.advertised {
		return "1", true
	}
	return "", false
}

func (remote *extensionRenameRemote) PosixRename(string, string) error {
	remote.posixCalls++
	return nil
}

func (remote *extensionRenameRemote) Rename(string, string) error {
	remote.renameCalls++
	return nil
}

func (remote *extensionRenameRemote) Remove(string) error {
	remote.removeCalls++
	return nil
}

type stalledRenameRemote struct {
	remote
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

type noPosixRenameRemote struct {
	remote
	posixCalls  int
	renameCalls int
}

func (remote *noPosixRenameRemote) HasExtension(name string) (string, bool) {
	if name == posixRenameExtension {
		return "", false
	}
	return remote.remote.HasExtension(name)
}

func (remote *noPosixRenameRemote) PosixRename(string, string) error {
	remote.posixCalls++
	return errors.New("posix rename was sent without an announcement")
}

func (remote *noPosixRenameRemote) Rename(oldPath, newPath string) error {
	remote.renameCalls++
	return remote.remote.Rename(oldPath, newPath)
}

// strictRenameRemote is a server that does not announce posix-rename and
// enforces SFTP v3's rename: a destination that already exists is refused, as
// OpenSSH's sftp-server and the gateway in #1558 do.
type strictRenameRemote struct {
	remote
	calls []string
}

func (remote *strictRenameRemote) HasExtension(name string) (string, bool) {
	if name == posixRenameExtension {
		return "", false
	}
	return remote.remote.HasExtension(name)
}

func (remote *strictRenameRemote) Rename(oldPath, newPath string) error {
	remote.calls = append(remote.calls, "rename "+newPath)
	if _, err := remote.remote.Lstat(newPath); err == nil {

		return &sftp.StatusError{Code: 11}
	}
	return remote.remote.Rename(oldPath, newPath)
}

func (remote *strictRenameRemote) Remove(path string) error {
	remote.calls = append(remote.calls, "remove "+path)
	return remote.remote.Remove(path)
}

// chmodRefusingRemote answers every permission change with the generic failure
// status, as a gateway that does not pass SETSTAT through to the account does.
type chmodRefusingRemote struct {
	remote
	chmodCalls int
}

func (remote *chmodRefusingRemote) Chmod(string, os.FileMode) error {
	remote.chmodCalls++
	return &sftp.StatusError{Code: uint32(sftp.ErrSSHFxFailure)}
}

func TestUploadCompletesWhenServerRefusesPermissionChange(t *testing.T) {
	if !localPermissionBits() {
		t.Skip("local permission bits are not preserved on this platform")
	}
	refusing := &chmodRefusingRemote{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		refusing.remote = base
		return refusing
	})
	content := []byte("upload through a gateway that refuses setstat\n")
	source := filepath.Join(t.TempDir(), "payload.txt")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueUpload(source, "payload.txt", false, ExistingFail)
	if !queued {
		t.Fatal("upload was not queued")
	}
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	if refusing.chmodCalls == 0 {
		t.Fatal("the upload never asked for the permission change")
	}
	if got, err := os.ReadFile(filepath.Join(root, "payload.txt")); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("uploaded content = %q, err %v", got, err)
	}
	requireExists(t, filepath.Join(root, remotePartialPath("payload.txt", source)), false)
}

// syncHangingRemote records any flush request and never answers it, as a
// gateway that advertises fsync@openssh.com but does not pass it through does.
// pkg/sftp waits for that reply with no way to cancel only that request, so an
// upload that asks for it can leave the wait only by discarding the subsystem
// (#2053).
type syncHangingRemote struct {
	remote
	hang      <-chan struct{}
	syncCalls atomic.Int32
}

type syncHangingFile struct {
	TransferFile
	remote *syncHangingRemote
}

func (file syncHangingFile) Sync() error {
	file.remote.syncCalls.Add(1)
	<-file.remote.hang
	return os.ErrClosed
}

func (remote *syncHangingRemote) OpenTransferFile(path string, flags int) (TransferFile, error) {
	file, err := remote.remote.OpenTransferFile(path, flags)
	if err != nil {
		return nil, err
	}
	return syncHangingFile{TransferFile: file, remote: remote}, nil
}

func (remote *stalledRenameRemote) PosixRename(string, string) error {
	remote.once.Do(func() { close(remote.entered) })
	<-remote.release
	return os.ErrClosed
}

func (remote *stalledRenameRemote) Close() error {
	remote.once.Do(func() { close(remote.release) })
	return remote.remote.Close()
}

type progressFile struct {
	data   []byte
	offset int64
	opened chan struct{}
	closed <-chan struct{}
	once   sync.Once
}

func (file *progressFile) Read(destination []byte) (int, error) {
	if file.offset < int64(len(file.data)) {
		count := copy(destination, file.data[file.offset:])
		file.offset += int64(count)
		return count, nil
	}
	file.once.Do(func() { close(file.opened) })
	<-file.closed
	return 0, os.ErrClosed
}
func (file *progressFile) Write([]byte) (int, error) { return 0, os.ErrPermission }
func (file *progressFile) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		file.offset = offset
	case io.SeekCurrent:
		file.offset += offset
	case io.SeekEnd:
		file.offset = int64(len(file.data)) + offset
	}
	return file.offset, nil
}
func (file *progressFile) Close() error { return nil }
func (file *progressFile) Stat() (os.FileInfo, error) {
	return fakeInfo{name: "large.bin", size: int64(len(file.data) + 64*1024), mode: 0o600}, nil
}
func (file *progressFile) Sync() error          { return nil }
func (file *progressFile) Truncate(int64) error { return os.ErrPermission }

type progressRemote struct {
	closed chan struct{}
	once   sync.Once
	file   *progressFile
}

func newProgressRemote() *progressRemote {
	closed := make(chan struct{})
	return &progressRemote{
		closed: closed,
		file:   &progressFile{data: bytes.Repeat([]byte("x"), 32*1024), opened: make(chan struct{}), closed: closed},
	}
}
func (remote *progressRemote) Getwd() (string, error)                { return "/", nil }
func (remote *progressRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (remote *progressRemote) Open(string) (io.ReadCloser, error)    { return remote.file, nil }
func (remote *progressRemote) Close() error {
	remote.once.Do(func() { close(remote.closed) })
	return nil
}
func (remote *progressRemote) Lstat(string) (os.FileInfo, error) { return remote.file.Stat() }
func (remote *progressRemote) OpenTransferFile(string, int) (TransferFile, error) {
	return remote.file, nil
}
func (remote *progressRemote) Mkdir(string) error               { return nil }
func (remote *progressRemote) Rename(string, string) error      { return nil }
func (remote *progressRemote) PosixRename(string, string) error { return nil }
func (remote *progressRemote) Remove(string) error              { return nil }
func (remote *progressRemote) Chmod(string, os.FileMode) error  { return nil }
