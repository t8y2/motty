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

func TestWorkerTransfersDirectoriesOverSFTP(t *testing.T) {
	worker, root := newProtocolWorker(t)
	localRoot := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(filepath.Join(localRoot, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(localRoot, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte("directory payload\n")
	if err := os.WriteFile(filepath.Join(localRoot, "nested", "data.txt"), want, 0o640); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueUpload(localRoot, "uploaded", true, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if result.Err != nil || result.Files != 1 || result.Bytes != int64(len(want)) {
		t.Fatalf("upload result = %+v", result)
	}
	got, err := os.ReadFile(filepath.Join(root, "uploaded", "nested", "data.txt"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("uploaded file = %q, %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(root, "uploaded", "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory = %+v, %v", info, err)
	}

	downloadRoot := filepath.Join(t.TempDir(), "copy")
	id, queued = worker.QueueDownload("uploaded", downloadRoot, true, ExistingFail)
	result = queueResult(t, id, queued, worker)
	if result.Err != nil || result.Files != 1 || result.Bytes != int64(len(want)) {
		t.Fatalf("download result = %+v", result)
	}
	got, err = os.ReadFile(filepath.Join(downloadRoot, "nested", "data.txt"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("downloaded file = %q, %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(downloadRoot, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("downloaded empty directory = %+v, %v", info, err)
	}
}

func TestWorkerRequiresOverwriteAndRetriesSafely(t *testing.T) {
	worker, root := newProtocolWorker(t)
	remotePath := filepath.Join(root, "replace.txt")
	if err := os.WriteFile(remotePath, []byte("new content"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "replace.txt")
	if err := os.WriteFile(target, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueDownload("replace.txt", target, false, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if !errors.Is(result.Err, ErrDestinationExists) {
		t.Fatalf("conflict result = %+v", result)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "keep me" {
		t.Fatalf("destination changed before confirmation: %q, %v", got, err)
	}
	if !worker.Retry(id, ExistingResume) {
		t.Fatal("confirmed retry was not queued")
	}
	result = waitResult(t, worker)
	if result.Err != nil {
		t.Fatalf("confirmed result = %+v", result)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "new content" {
		t.Fatalf("confirmed destination = %q, %v", got, err)
	}
}

func TestWorkerResumesOnlyMatchingPartialDownload(t *testing.T) {
	worker, root := newProtocolWorker(t)
	content := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if err := os.WriteFile(filepath.Join(root, "resume.bin"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "resume.bin")
	partial := localPartialPath(target)
	prefix := content[:13]
	if err := os.WriteFile(partial, prefix, 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueDownload("resume.bin", target, false, ExistingResume)
	result := queueResult(t, id, queued, worker)
	if result.Err != nil || result.Resumed != int64(len(prefix)) || result.Bytes != int64(len(content)) {
		t.Fatalf("resume result = %+v", result)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("resumed content = %q, %v", got, err)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("committed partial remains: %v", err)
	}

	badTarget := filepath.Join(t.TempDir(), "resume.bin")
	badPartial := localPartialPath(badTarget)
	if err := os.WriteFile(badTarget, []byte("stable final"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badPartial, []byte("wrong prefix"), 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued = worker.QueueDownload("resume.bin", badTarget, false, ExistingResume)
	result = queueResult(t, id, queued, worker)
	if !errors.Is(result.Err, ErrResumeMismatch) {
		t.Fatalf("mismatch result = %+v", result)
	}
	if got, err := os.ReadFile(badTarget); err != nil || string(got) != "stable final" {
		t.Fatalf("final changed after mismatch: %q, %v", got, err)
	}
}

func TestWorkerUploadRequiresConfirmationAndResumesMatchingPartial(t *testing.T) {
	worker, root := newProtocolWorker(t)
	localPath := filepath.Join(t.TempDir(), "upload.bin")
	content := []byte("upload resume payload")
	if err := os.WriteFile(localPath, content, 0o640); err != nil {
		t.Fatal(err)
	}
	finalPath := filepath.Join(root, "upload.bin")
	if err := os.WriteFile(finalPath, []byte("stable remote"), 0o600); err != nil {
		t.Fatal(err)
	}
	localTime, remoteTime := time.Unix(1_700_000_000, 0), time.Unix(1_800_000_000, 0)
	if err := os.Chtimes(localPath, localTime, localTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(finalPath, remoteTime, remoteTime); err != nil {
		t.Fatal(err)
	}
	partialPath := filepath.Join(root, remotePartialPath("upload.bin", localPath))
	prefix := content[:7]
	if err := os.WriteFile(partialPath, prefix, 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueUpload(localPath, "upload.bin", false, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if !errors.Is(result.Err, ErrDestinationExists) {
		t.Fatalf("upload conflict = %+v", result)
	}
	details := worker.Transfers(nil)[0].UploadConflict
	if details == nil || details.RemotePath != "upload.bin" || details.LocalSize != int64(len(content)) || details.RemoteSize != int64(len("stable remote")) ||
		!details.LocalModTime.Equal(localTime) || !details.RemoteModTime.Equal(remoteTime) {
		t.Fatalf("upload conflict metadata = %+v", details)
	}
	if got, err := os.ReadFile(finalPath); err != nil || string(got) != "stable remote" {
		t.Fatalf("remote final changed before confirmation: %q, %v", got, err)
	}
	if !worker.Retry(id, ExistingResume) {
		t.Fatal("upload retry was not queued")
	}
	result = waitResult(t, worker)
	if result.Err != nil || result.Resumed != int64(len(prefix)) || result.Bytes != int64(len(content)) {
		t.Fatalf("upload resume result = %+v", result)
	}
	if details := worker.Transfers(nil)[0].UploadConflict; details != nil {
		t.Fatalf("retried upload kept conflict metadata: %+v", details)
	}
	if got, err := os.ReadFile(finalPath); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("remote final = %q, %v", got, err)
	}
	if _, err := os.Stat(partialPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remote partial remains: %v", err)
	}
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
		"Contents/Frameworks/X.framework/Versions/Current": "A", // a link to a folder
		"Contents/up":             "../..",      // leads back up the tree
		"Contents/Frameworks/abs": "/etc/hosts", // leaves the folder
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
		// Windows 会规范化符号链接目标，断言应保留磁盘中实际存储的文本。
		storedTarget, err := os.Readlink(linkPath)
		if err != nil {
			t.Fatal(err)
		}
		links[link] = storedTarget
	}
	return links
}

// A folder holding symbolic links, such as a macOS .app bundle, moves as the
// folder it is: each link arrives as a link with the same target text, nothing
// behind a link is read, and the files around it are intact.
func TestFolderTransferKeepsSymbolicLinksAsLinks(t *testing.T) {
	recorder := &linkRecorder{sent: map[string]string{}}
	worker, root := newProtocolWorkerOn(t, nil, func(client remote) Remote {
		recorder.remote = client
		return recorder
	})
	localRoot := filepath.Join(t.TempDir(), "App.app")
	links := makeAppTree(t, localRoot)
	binary := filepath.FromSlash("Contents/Frameworks/X.framework/Versions/A/X")

	id, queued := worker.QueueUpload(localRoot, "Up.app", true, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if result.Err != nil || result.Files != 1 || result.Bytes != int64(len("binary")) {
		t.Fatalf("upload result = %+v", result)
	}
	if got, err := os.ReadFile(filepath.Join(root, "Up.app", binary)); err != nil || string(got) != "binary" {
		t.Fatalf("file beside the links = %q, %v", got, err)
	}
	for link, target := range links {
		if sent := recorder.sent["Up.app/"+link]; sent != target {
			t.Fatalf("%s was sent as %q, want %q", link, sent, target)
		}
		if info, err := os.Lstat(filepath.Join(root, "Up.app", filepath.FromSlash(link))); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is not a link on the server: %v, %v", link, info, err)
		}
	}

	// Sending it again over what is there keeps a link that did not move and
	// never removes a file to make room for one.
	id, queued = worker.QueueUpload(localRoot, "Up.app", true, ExistingReplace)
	if result = queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatalf("second upload result = %+v", result)
	}
	dangling := filepath.Join(root, "Up.app", "Contents", "dangling")
	if err := os.Remove(dangling); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dangling, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	id, queued = worker.QueueUpload(localRoot, "Up.app", true, ExistingReplace)
	if result = queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
		t.Fatalf("link over a file result = %+v", result)
	}
	if got, err := os.ReadFile(dangling); err != nil || string(got) != "mine" {
		t.Fatalf("the file was removed for a link: %q, %v", got, err)
	}

	// The other way: a folder on the server whose links are real links.
	links = makeAppTree(t, filepath.Join(root, "Down.app"))
	downloaded := filepath.Join(t.TempDir(), "Down.app")
	id, queued = worker.QueueDownload("Down.app", downloaded, true, ExistingFail)
	result = queueResult(t, id, queued, worker)
	if result.Err != nil || result.Files != 1 || result.Bytes != int64(len("binary")) {
		t.Fatalf("download result = %+v", result)
	}
	if got, err := os.ReadFile(filepath.Join(downloaded, binary)); err != nil || string(got) != "binary" {
		t.Fatalf("downloaded file = %q, %v", got, err)
	}
	for link, target := range links {
		if got, err := os.Readlink(filepath.Join(downloaded, filepath.FromSlash(link))); err != nil || got != target {
			t.Fatalf("%s points at %q, %v; want %q", link, got, err, target)
		}
	}
	id, queued = worker.QueueDownload("Down.app", downloaded, true, ExistingReplace)
	if result = queueResult(t, id, queued, worker); result.Err != nil {
		t.Fatalf("second download result = %+v", result)
	}
}

// A link the user selected is not a part of a folder, so it is still refused.
func TestTransferRejectsASelectedSymbolicLink(t *testing.T) {
	worker, root := newProtocolWorker(t)
	localLink := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink("outside", localLink); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("Windows account lacks symbolic-link privilege: %v", err)
		}
		t.Fatal(err)
	}
	id, queued := worker.QueueUpload(localLink, "unsafe", true, ExistingFail)
	result := queueResult(t, id, queued, worker)
	if !errors.Is(result.Err, ErrSymbolicLink) {
		t.Fatalf("symlink result = %+v", result)
	}
	if _, err := os.Lstat(filepath.Join(root, "unsafe")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remote path was written for a link: %v", err)
	}

	if err := os.Symlink("missing", filepath.Join(root, "remote-link")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "remote-link")
	id, queued = worker.QueueDownload("remote-link", target, true, ExistingFail)
	result = queueResult(t, id, queued, worker)
	if !errors.Is(result.Err, ErrSymbolicLink) {
		t.Fatalf("remote symlink result = %+v", result)
	}
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local target was written for symlink: %v", err)
	}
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

func TestRemoteDirectoryRejectsTraversalNames(t *testing.T) {
	remote := &traversalRemote{infos: []os.FileInfo{fakeInfo{name: "../escape", size: 5, mode: 0o600}}}
	if _, _, err := scanRemoteTree(remote, "/root", true, 1, nil); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("scan error = %v", err)
	}
}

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

// A server that cannot replace atomically still gets the new file, and at no
// point does a failure leave the destination's old content without a name.
func TestRemoteReplacementWithoutAtomicRenameKeepsOldFileUntilReplaced(t *testing.T) {
	remote := &asideRemote{traversalRemote: &traversalRemote{}, files: map[string]string{".part": "new", "final": "old"}}
	if err := commitRemote(remote, ".part", "final", true); err != nil {
		t.Fatalf("replacement = %v", err)
	}
	if len(remote.files) != 1 || remote.files["final"] != "new" {
		t.Fatalf("after replacement files = %v", remote.files)
	}

	failing := &asideRemote{traversalRemote: &traversalRemote{}, files: map[string]string{".part": "new", "final": "old"}, failInto: "final"}
	if err := commitRemote(failing, ".part", "final", true); err == nil {
		t.Fatal("failed replacement reported success")
	}
	if failing.files["final"] != "old" || failing.files[".part"] != "new" || len(failing.files) != 2 {
		t.Fatalf("failed replacement must restore the old file and keep the upload: %v", failing.files)
	}

	stuck := &asideRemote{traversalRemote: &traversalRemote{}, files: map[string]string{".part": "new", "final": "old"}, failInto: "final", failRestore: true}
	err := commitRemote(stuck, ".part", "final", true)
	var kept string
	for name, content := range stuck.files {
		if content == "old" {
			kept = name
		}
	}
	if err == nil || kept == "" || !strings.Contains(err.Error(), kept) || stuck.files[".part"] != "new" {
		t.Fatalf("unrestorable replacement: err = %v, files = %v", err, stuck.files)
	}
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

// A document save on a server that advertises posix-rename but answers that it
// does not support it still saves, by the aside renames: that answer means the
// server touched neither file. Any other refusal is reported and leaves both
// files as they were.
func TestDocumentCommitFallsBackOnlyWhenPosixRenameIsUnsupported(t *testing.T) {
	unsupported := &advertisedAsideRemote{
		asideRemote: &asideRemote{traversalRemote: &traversalRemote{}, files: map[string]string{".part": "new", "final": "old"}},
		code:        uint32(sftp.ErrSSHFxOpUnsupported),
	}
	if err := commitDocument(unsupported, ".part", "final"); err != nil {
		t.Fatalf("save on a server without posix-rename support = %v", err)
	}
	if len(unsupported.files) != 1 || unsupported.files["final"] != "new" {
		t.Fatalf("after the fallback files = %v", unsupported.files)
	}

	refused := &advertisedAsideRemote{
		asideRemote: &asideRemote{traversalRemote: &traversalRemote{}, files: map[string]string{".part": "new", "final": "old"}},
		code:        uint32(sftp.ErrSSHFxFailure),
	}
	if err := commitDocument(refused, ".part", "final"); err == nil {
		t.Fatal("a refused posix-rename reported success")
	}
	if len(refused.files) != 2 || refused.files["final"] != "old" || refused.files[".part"] != "new" {
		t.Fatalf("a refused posix-rename moved files: %v", refused.files)
	}
}

// A document save that moves the original aside only ever answers with a
// permission error, which lets the caller write the file in place, while the
// original is still at its own name. Once the original is only under its aside
// name, the answer names that file and is no permission error, so nothing
// writes in place over a name that has no file. An original deleted since the
// revision check is a change, and the save does not bring the file back.
func TestDocumentAsideReplacementNeverHidesTheOriginal(t *testing.T) {
	files := func() map[string]string { return map[string]string{".part": "new", "final": "old"} }

	restored := &asideRemote{traversalRemote: &traversalRemote{}, files: files(), failInto: "final", refusal: os.ErrPermission}
	err := replaceDocumentAside(restored, ".part", "final", nil)
	if !errors.Is(err, os.ErrPermission) || restored.files["final"] != "old" || restored.files[".part"] != "new" || len(restored.files) != 2 {
		t.Fatalf("restored replacement: err = %v, files = %v", err, restored.files)
	}

	stuck := &asideRemote{traversalRemote: &traversalRemote{}, files: files(), failInto: "final", failRestore: true, refusal: os.ErrPermission}
	err = replaceDocumentAside(stuck, ".part", "final", nil)
	var kept string
	for name, content := range stuck.files {
		if content == "old" {
			kept = name
		}
	}
	if err == nil || errors.Is(err, os.ErrPermission) || kept == "" || !strings.Contains(err.Error(), kept) {
		t.Fatalf("unrestorable replacement: err = %v, files = %v", err, stuck.files)
	}
	// The new content stays too, and the error says where, so the save that
	// staged it does not remove it.
	if !errors.Is(err, errDocumentStagedKept) || !strings.Contains(err.Error(), ".part") || stuck.files[".part"] != "new" {
		t.Fatalf("unrestorable replacement must keep the new content: err = %v, files = %v", err, stuck.files)
	}

	deleted := &asideRemote{traversalRemote: &traversalRemote{}, files: map[string]string{".part": "new"}}
	err = replaceDocumentAside(deleted, ".part", "final", nil)
	if !errors.Is(err, ErrRemoteChanged) {
		t.Fatalf("a deleted original = %v, want ErrRemoteChanged", err)
	}
	if _, recreated := deleted.files["final"]; recreated {
		t.Fatalf("the save brought a deleted file back: %v", deleted.files)
	}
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

func TestRemoteCommitUsesPosixRenameOnlyWhenAdvertised(t *testing.T) {
	plain := &extensionRenameRemote{traversalRemote: &traversalRemote{}}
	if err := commitRemote(plain, ".part", "new", false); err != nil {
		t.Fatal(err)
	}
	if plain.posixCalls != 0 || plain.renameCalls != 1 || plain.removeCalls != 0 {
		t.Fatalf("unadvertised commit: posix = %d, rename = %d, remove = %d", plain.posixCalls, plain.renameCalls, plain.removeCalls)
	}

	advertised := &extensionRenameRemote{traversalRemote: &traversalRemote{}, advertised: true}
	if err := commitRemote(advertised, ".part", "final", true); err != nil {
		t.Fatal(err)
	}
	if advertised.posixCalls != 1 || advertised.renameCalls != 0 || advertised.removeCalls != 0 {
		t.Fatalf("advertised commit: posix = %d, rename = %d, remove = %d", advertised.posixCalls, advertised.renameCalls, advertised.removeCalls)
	}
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

func TestUploadCompletesWhenServerDoesNotAdvertisePosixRename(t *testing.T) {
	noPosix := &noPosixRenameRemote{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		noPosix.remote = base
		return noPosix
	})
	content := []byte("upload without the renaming extension\n")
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
	if noPosix.posixCalls != 0 || noPosix.renameCalls != 1 {
		t.Fatalf("posix calls = %d, rename calls = %d", noPosix.posixCalls, noPosix.renameCalls)
	}
	if got, err := os.ReadFile(filepath.Join(root, "payload.txt")); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("uploaded content = %q, err %v", got, err)
	}
	requireExists(t, filepath.Join(root, remotePartialPath("payload.txt", source)), false)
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
		// SSH_FX_FILE_ALREADY_EXISTS: the generic status an SFTP v3 server
		// returns for a rename onto an existing name.
		return &sftp.StatusError{Code: 11}
	}
	return remote.remote.Rename(oldPath, newPath)
}

func (remote *strictRenameRemote) Remove(path string) error {
	remote.calls = append(remote.calls, "remove "+path)
	return remote.remote.Remove(path)
}

func TestUploadReplacesExistingFileWhenServerRefusesRenameOverIt(t *testing.T) {
	strict := &strictRenameRemote{}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		strict.remote = base
		return strict
	})
	target := filepath.Join(root, "payload.txt")
	if err := os.WriteFile(target, []byte("old content"), 0o600); err != nil {
		t.Fatal(err)
	}
	content := []byte("replacement content\n")
	source := filepath.Join(t.TempDir(), "payload.txt")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueUpload(source, "payload.txt", false, ExistingReplace)
	if !queued {
		t.Fatal("upload was not queued")
	}
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id || result.Err != nil {
		t.Fatalf("result = %+v", result)
	}
	// The old file is moved aside rather than removed, so no step leaves its
	// content without a name; only the moved-aside copy is removed at the end.
	for _, call := range strict.calls {
		if call == "remove payload.txt" {
			t.Fatalf("replace removed the destination before replacing it: %v", strict.calls)
		}
	}
	if staged, err := filepath.Glob(filepath.Join(root, ".motty.*")); err != nil || len(staged) != 0 {
		t.Fatalf("leftover staged files = %v, %v (calls %v)", staged, err, strict.calls)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("replaced content = %q, err %v", got, err)
	}
	requireExists(t, filepath.Join(root, remotePartialPath("payload.txt", source)), false)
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

func TestUploadNeverWaitsOnFlush(t *testing.T) {
	hang := make(chan struct{})
	hanging := &syncHangingRemote{hang: hang}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		hanging.remote = base
		return hanging
	})
	defer close(hang)
	// A flush this client sent would hit this bound instead of the transfer
	// finishing in time; the upload must never get there.
	worker.finalizeTimeout = 50 * time.Millisecond
	content := []byte("upload through a gateway that ignores fsync\n")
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
	if calls := hanging.syncCalls.Load(); calls != 0 {
		t.Fatalf("upload sent %d flush requests; a gateway that never answers one stalls it", calls)
	}
	if got, err := os.ReadFile(filepath.Join(root, "payload.txt")); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("uploaded content = %q, err %v", got, err)
	}
	requireExists(t, filepath.Join(root, remotePartialPath("payload.txt", source)), false)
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

func TestStalledUploadRenameTimesOutAndKeepsPartial(t *testing.T) {
	stalled := &stalledRenameRemote{entered: make(chan struct{}), release: make(chan struct{})}
	worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote {
		stalled.remote = base
		return stalled
	})
	worker.finalizeTimeout = 50 * time.Millisecond
	worker.commitGrace = 100 * time.Millisecond
	content := []byte("payload that must survive a stalled rename\n")
	source := filepath.Join(t.TempDir(), "payload.txt")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}

	id, queued := worker.QueueUpload(source, "payload.txt", false, ExistingFail)
	if !queued {
		t.Fatal("upload was not queued")
	}
	result := resultWithin(t, worker, 10*time.Second)
	if result.TransferID != id || !errors.Is(result.Err, ErrUploadFinalizeTimeout) {
		t.Fatalf("result = %+v, want finalization timeout", result)
	}
	if errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("timeout was reported as cancellation: %v", result.Err)
	}
	select {
	case <-stalled.entered:
	default:
		t.Fatal("posix rename was not attempted")
	}

	requireExists(t, filepath.Join(root, "payload.txt"), false)
	partial := filepath.Join(root, remotePartialPath("payload.txt", source))
	requireExists(t, partial, true)
	if kept, err := os.ReadFile(partial); err != nil || !bytes.Equal(kept, content) {
		t.Fatalf("partial = %q, err %v", kept, err)
	}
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

func TestTransferProgressCancelAndDisconnectCleanup(t *testing.T) {
	remote := newProgressRemote()
	notify := make(chan struct{}, 16)
	worker := NewWorker(func() (Remote, error) { return remote, nil }, func() {
		select {
		case notify <- struct{}{}:
		default:
		}
	})
	defer worker.Close()
	target := filepath.Join(t.TempDir(), "large.bin")
	id, queued := worker.QueueDownload("large.bin", target, false, ExistingResume)
	if !queued {
		t.Fatal("download was not queued")
	}
	select {
	case <-remote.file.opened:
	case <-time.After(time.Second):
		t.Fatal("transfer did not reach blocked read")
	}
	var snapshots []TransferSnapshot
	for range 16 {
		snapshots = worker.Transfers(snapshots)
		if len(snapshots) == 1 && snapshots[0].BytesDone == 32*1024 && snapshots[0].State == TransferRunning {
			break
		}
		select {
		case <-notify:
		case <-time.After(time.Second):
			t.Fatal("progress notification did not arrive")
		}
	}
	if len(snapshots) != 1 || snapshots[0].BytesDone != 32*1024 {
		t.Fatalf("progress snapshot = %+v", snapshots)
	}
	if !worker.CancelTransfer(id) {
		t.Fatal("active transfer was not canceled")
	}
	if worker.Retry(id, ExistingResume) {
		t.Fatal("transfer retried before cancellation cleanup completed")
	}
	result := waitResult(t, worker)
	if !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("cancel result = %+v", result)
	}
	select {
	case <-remote.closed:
	default:
		t.Fatal("disconnect did not close remote subsystem")
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial transfer replaced final target: %v", err)
	}
	partial := localPartialPath(target)
	if info, err := os.Stat(partial); err != nil || info.Size() != 32*1024 {
		t.Fatalf("resumable partial = %+v, %v", info, err)
	}
	if !worker.Retry(id, ExistingResume) {
		t.Fatal("settled canceled transfer was not retryable")
	}
}

// A selection larger than any fixed batch queues every transfer of every kind:
// none is dropped for want of room.
func TestTransferQueueTakesEveryTransfer(t *testing.T) {
	remote := newProgressRemote()
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.SetParallel(1) // the fake has one shared file
	const count = 3 * maxQueuedRequests
	for index := range count {
		if id, queued := worker.QueueDownload("large.bin", filepath.Join(t.TempDir(), "file"), false, ExistingResume); !queued || id == 0 {
			t.Fatalf("download %d rejected", index)
		}
	}
	if id, queued := worker.QueueUpload(filepath.Join(t.TempDir(), "upload"), "upload", false, ExistingFail); !queued || id == 0 {
		t.Fatal("an upload after many downloads was rejected")
	}
	if got := len(worker.Transfers(nil)); got != count+1 {
		t.Fatalf("the worker holds %d transfers, want %d", got, count+1)
	}
}

func BenchmarkTransferSnapshots(b *testing.B) {
	worker := &Worker{transfers: make([]transferRecord, maxQueuedRequests)}
	for index := range worker.transfers {
		worker.transfers[index].snapshot = TransferSnapshot{
			ID: uint64(index + 1), Operation: OperationDownload, State: TransferQueued,
			Source: "remote/file", Destination: "local/file", BytesTotal: 1 << 20,
		}
	}
	destination := make([]TransferSnapshot, 0, maxQueuedRequests)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		destination = worker.Transfers(destination)
		if len(destination) != maxQueuedRequests {
			b.Fatal(len(destination))
		}
	}
}

func TestLargeFilesTransferThroughThePipelinedPath(t *testing.T) {
	worker, root := newProtocolWorker(t)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 32*1024) // 512 KiB
	local := filepath.Join(t.TempDir(), "large.bin")
	if err := os.WriteFile(local, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueUpload(local, "large.bin", false, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil || result.Bytes != int64(len(payload)) {
		t.Fatalf("upload result = %+v", result)
	}
	if got, err := os.ReadFile(filepath.Join(root, "large.bin")); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded %d bytes, err %v", len(got), err)
	}

	copyPath := filepath.Join(t.TempDir(), "copy.bin")
	id, queued = worker.QueueDownload("large.bin", copyPath, false, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil || result.Bytes != int64(len(payload)) {
		t.Fatalf("download result = %+v", result)
	}
	if got, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %d bytes, err %v", len(got), err)
	}
}
