package sftpclient

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/charset"
	"motty/internal/ftpclient"
)

// fakeFTP is an FTP account in memory: a tree of names, and transfers that read

// and write it. The protocol itself has its own tests in internal/ftpclient;

// what this one checks is the adapter the panel drives.

type fakeFTP struct {
	files    map[string]string
	dirs     map[string]bool
	modes    map[string]uint32
	renames  [][2]string
	closed   int
	seekable bool
	statErrs map[string]error
}

func newFakeFTP() *fakeFTP {
	return &fakeFTP{
		files: map[string]string{"/notes.txt": "hello ftp", "/big.bin": strings.Repeat("x", 5000)},
		dirs:  map[string]bool{"/": true, "/in": true},
		modes: map[string]uint32{}}
}

func (fake *fakeFTP) Getwd() (string, error) { return "/", nil }

func (fake *fakeFTP) ReadDir(directory string) ([]ftpclient.Entry, error) {
	var entries []ftpclient.Entry
	for name, body := range fake.files {
		if path.Dir(name) != directory {
			continue
		}
		entries = append(entries, ftpclient.Entry{Name: path.Base(name), Size: int64(len(body)),
			Mode: 0o644, ModTime: time.Unix(1700000000, 0)})
	}
	for name := range fake.dirs {
		if name == "/" || path.Dir(name) != directory {
			continue
		}
		entries = append(entries, ftpclient.Entry{Name: path.Base(name), IsDir: true, Mode: 0o755})
	}
	return entries, nil
}

func (fake *fakeFTP) Stat(name string) (ftpclient.Entry, error) {
	if err, ok := fake.statErrs[name]; ok {
		return ftpclient.Entry{}, err
	}
	if body, ok := fake.files[name]; ok {
		return ftpclient.Entry{Name: path.Base(name), Size: int64(len(body)), Mode: 0o644}, nil
	}
	if fake.dirs[name] {
		return ftpclient.Entry{Name: path.Base(name), IsDir: true, Mode: 0o755}, nil
	}
	return ftpclient.Entry{}, errors.New("ftp: 550 No such file")
}

func (fake *fakeFTP) Mkdir(directory string) error {
	if fake.dirs[directory] {
		return errors.New("ftp: 550 Cannot create directory: directory exists")
	}
	if !fake.dirs[path.Dir(directory)] {
		return errors.New("ftp: 550 No such file")
	}
	fake.dirs[directory] = true
	return nil
}

func (fake *fakeFTP) Remove(name string) error {
	if _, ok := fake.files[name]; !ok {
		return errors.New("ftp: 550 No such file")
	}
	delete(fake.files, name)
	return nil
}

func (fake *fakeFTP) RemoveDirectory(name string) error {
	if !fake.dirs[name] {
		return errors.New("ftp: 550 No such directory")
	}
	delete(fake.dirs, name)
	return nil
}

func (fake *fakeFTP) Rename(oldPath, newPath string) error {
	body, ok := fake.files[oldPath]
	if !ok {
		return errors.New("ftp: 550 No such file")
	}
	delete(fake.files, oldPath)
	fake.files[newPath] = body
	fake.renames = append(fake.renames, [2]string{oldPath, newPath})
	return nil
}

func (fake *fakeFTP) Chmod(name string, mode uint32) error {
	if _, ok := fake.files[name]; !ok {
		return errors.New("ftp: 550 No such file")
	}
	fake.modes[name] = mode
	return nil
}

func (fake *fakeFTP) OpenRead(name string, offset int64) (io.ReadCloser, error) {
	body, ok := fake.files[name]
	if !ok {
		return nil, errors.New("ftp: 550 No such file")
	}
	if offset > int64(len(body)) {
		offset = int64(len(body))
	}
	return io.NopCloser(strings.NewReader(body[offset:])), nil
}

type fakeUpload struct {
	fake  *fakeFTP
	name  string
	body  bytes.Buffer
	gones bool
}

func (fake *fakeFTP) OpenWrite(name string, appendMode bool) (io.WriteCloser, error) {
	upload := &fakeUpload{fake: fake, name: name}
	if appendMode {
		upload.body.WriteString(fake.files[name])
	}
	return upload, nil
}

func (upload *fakeUpload) Write(buffer []byte) (int, error) { return upload.body.Write(buffer) }

func (upload *fakeUpload) Close() error {
	upload.fake.files[upload.name] = upload.body.String()
	return nil
}

func (fake *fakeFTP) Close() error {
	fake.closed++
	return nil
}

func TestFTPBackendListsAndReads(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(transferRemote)
	if !IsFTP(remote) {
		t.Fatal("OpenFTP did not report itself as the FTP backend")
	}
	infos, err := remote.ReadDir("/")
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]os.FileInfo{}
	for _, info := range infos {
		byName[info.Name()] = info
	}
	if len(byName) != 3 {
		t.Fatalf("listing gave %v", byName)
	}
	if info := byName["notes.txt"]; info == nil || info.Size() != 9 || info.IsDir() || info.Mode().Perm() != 0o644 {
		t.Fatalf("notes.txt = %+v", info)
	}
	if info := byName["in"]; info == nil || !info.IsDir() || info.Mode().Perm() != 0o755 {
		t.Fatalf("in = %+v", info)
	}
	body, err := io.ReadAll(mustOpen(t, remote, "/notes.txt"))
	if err != nil || string(body) != "hello ftp" {
		t.Fatalf("read = %q, %v", body, err)
	}
	if info, err := remote.Lstat("/big.bin"); err != nil || info.Size() != 5000 {
		t.Fatalf("Lstat = %+v, %v", info, err)
	}
	if _, err := remote.Lstat("/absent"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a missing name gave %v, want a not-exist error", err)
	}
}

func TestFTPListingWithBackslashes(t *testing.T) {
	fake := newFakeFTP()
	fake.dirs[`/name\1262\`] = true
	fake.files[`/in\deep.txt`] = "wrong file"
	fake.files["/in/deep.txt"] = "nested"
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()

	for _, list := range []func(string) bool{worker.List, worker.ListNames} {
		if !list("/") {
			t.Fatal("list was not queued")
		}
		result := waitResult(t, worker)
		entries := result.Entries
		if result.Err != nil || len(entries) != 3 || entries[0].Name != "in" || !entries[0].IsDir() ||
			entries[1].Name != "big.bin" || entries[2].Name != "notes.txt" {
			t.Fatalf("listing = %+v, %v", entries, result.Err)
		}
	}

	// The real subfolder is still downloadable. The backslash in the
	// sibling's name must never turn into a local or remote path separator.
	dst := filepath.Join(t.TempDir(), "in")
	if _, ok := worker.QueueDownload("/in", dst, true, ExistingFail); !ok {
		t.Fatal("download was not queued")
	}
	if result := waitResult(t, worker); result.Err != nil || result.Files != 1 {
		t.Fatalf("download = %+v", result)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "deep.txt")); err != nil || string(data) != "nested" {
		t.Fatalf("downloaded %q, %v", data, err)
	}
	// A transfer of the whole folder must not claim an incomplete copy.
	if _, _, err := scanRemoteTree(remote.(transferRemote), "/", true, 1, nil); err == nil {
		t.Fatal("recursive scan accepted an incomplete listing")
	}
}

type ftpListing struct {
	*fakeFTP
	entries []ftpclient.Entry
	err     error
}

func (account *ftpListing) ReadDir(string) ([]ftpclient.Entry, error) {
	return account.entries, account.err
}

func TestFTPListingRejectsInvalidNamesAndPreservesReadErrors(t *testing.T) {
	account := &ftpListing{fakeFTP: newFakeFTP()}
	remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "")
	defer remote.Close()
	worker := &Worker{}
	for _, name := range []string{"", ".", "..", "../outside", "/abs", "a/b", `..\outside`, "a\x00b", "a\rb", "a\nb"} {
		account.entries = []ftpclient.Entry{{Name: "a"}, {Name: name}, {Name: "z"}}
		_, entries, err := worker.list(t.Context(), remote, "/")
		if err != nil || len(entries) != 2 || entries[0].Name != "a" || entries[1].Name != "z" {
			t.Fatalf("listing with %q = %+v, %v", name, entries, err)
		}
		if _, err := remote.ReadDir("/"); err == nil {
			t.Fatalf("accepted %q in a complete listing", name)
		}
	}
	account.entries = []ftpclient.Entry{{Name: `bad\name`}}
	if _, _, err := worker.list(t.Context(), remote, "/"); err == nil {
		t.Fatal("an entirely rejected listing looked like an empty directory")
	}
	account.entries = []ftpclient.Entry{{Name: "a"}}
	account.err = os.ErrPermission
	if _, _, err := worker.list(t.Context(), remote, "/"); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("listing error = %v, want permission denied", err)
	}
}

func TestFTPListingJudgesLegacyEncodedNamesByTheirText(t *testing.T) {
	account := &ftpListing{fakeFTP: newFakeFTP()}
	encoded, err := charset.EncodeFilename("嘰文档.txt", "GBK")
	if err != nil || !strings.Contains(encoded, `\`) || charset.DecodeFilename(encoded, "GBK") != "嘰文档.txt" {
		t.Fatalf("GBK name = %q, %v", encoded, err)
	}
	remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "GBK")
	defer remote.Close()
	account.entries = []ftpclient.Entry{{Name: encoded}}
	infos, err := remote.ReadDir("/")
	if err != nil || len(infos) != 1 || infos[0].Name() != encoded {
		t.Fatalf("legacy name listing = %+v, %v", infos, err)
	}
	// A real backslash is still a separator, not a trail byte.
	account.entries = []ftpclient.Entry{{Name: encoded}, {Name: `..\outside`}}
	infos, err = remote.ReadDir("/")
	if !errors.Is(err, errInvalidFTPName) || len(infos) != 1 || infos[0].Name() != encoded {
		t.Fatalf("listing with a real backslash = %+v, %v", infos, err)
	}
	// Without GBK chosen the same bytes stay ambiguous and are refused.
	utf8Remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "")
	defer utf8Remote.Close()
	account.entries = []ftpclient.Entry{{Name: encoded}}
	if _, err := utf8Remote.ReadDir("/"); !errors.Is(err, errInvalidFTPName) {
		t.Fatalf("UTF-8 listing accepted GBK trail byte: %v", err)
	}
}

func mustOpen(t *testing.T, remote Remote, name string) io.ReadCloser {
	t.Helper()
	stream, err := remote.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

// TestFTPBackendResumesADownload is the reason the backend asks for a seekable

// transfer file: a download that stopped part way restarts at the offset the

// local file already holds, which FTP answers with REST.

func TestFTPBackendResumesADownload(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(transferRemote)
	file, err := remote.OpenTransferFile("/big.bin", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 10)
	if _, err := io.ReadFull(file, head); err != nil {
		t.Fatal(err)
	}
	if at, err := file.Seek(4990, io.SeekStart); err != nil || at != 4990 {
		t.Fatalf("Seek = %d, %v", at, err)
	}
	rest, err := io.ReadAll(file)
	if err != nil || len(rest) != 10 {
		t.Fatalf("after a seek read %d bytes, %v", len(rest), err)
	}
	if at, err := file.Seek(-5, io.SeekEnd); err != nil || at != 4995 {
		t.Fatalf("SeekEnd = %d, %v", at, err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	// The transfer ran on an account of its own, so the panel could still list a
	// folder and ask the size while bytes moved.
	if fake.closed != 1 {
		t.Fatalf("transfer left %d sessions closed, want 1", fake.closed)
	}
	if err := remote.Close(); err != nil {
		t.Fatal(err)
	}
	if fake.closed != 2 {
		t.Fatalf("closing the backend left %d sessions closed, want 2", fake.closed)
	}
}

// ftpExtended is what the transfer worker reaches for by assertion: a backend

// that can make an empty file and a chain of folders in one call.

type ftpExtended interface {
	CreateFile(string) error
	MkdirAll(string) error
}

func TestFTPBackendRenameRefusesInsteadOfReplacing(t *testing.T) {
	// FTP's rename always replaces, and a Stat before it races another client,
	// so the backend refuses the operation and leaves the server untouched.
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(interface {
		Remote
		Rename(string, string) error
	})
	fake.files["/src.txt"] = "hello"
	err := remote.Rename("/src.txt", "/notes.txt")
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("rename over an existing name gave %v, want ErrUnsupported", err)
	}
	if fake.files["/src.txt"] != "hello" || fake.files["/notes.txt"] != "hello ftp" {
		t.Fatalf("refused rename touched the files: %+v", fake.files)
	}
}

func TestFTPBackendWritesUploadsAndFolders(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(interface {
		Remote
		Create(string) (io.WriteCloser, error)
		MkdirAll(string) error
		Rename(string, string) error
		PosixRename(string, string) error
	})
	writer, err := remote.Create("/new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if fake.files["/new.txt"] != "hello" {
		t.Fatalf("created file = %q", fake.files["/new.txt"])
	}
	if err := remote.MkdirAll("/a/b/c"); err != nil {
		t.Fatal(err)
	}
	if !fake.dirs["/a"] || !fake.dirs["/a/b"] || !fake.dirs["/a/b/c"] {
		t.Fatalf("dirs = %+v", fake.dirs)
	}
	// Rename is refused outright: FTP's rename always replaces, so it cannot
	// promise not to. PosixRename is the call that puts a file over another.
	if err := remote.Rename("/new.txt", "/moved.txt"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("rename gave %v, want ErrUnsupported", err)
	}
	if fake.files["/new.txt"] != "hello" || len(fake.renames) != 0 {
		t.Fatalf("refused rename touched the server: files=%+v renames=%v", fake.files, fake.renames)
	}
	if err := remote.PosixRename("/new.txt", "/notes.txt"); err != nil {
		t.Fatal(err)
	}
	if fake.files["/notes.txt"] != "hello" {
		t.Fatalf("posix-renamed file = %q", fake.files["/notes.txt"])
	}
}

func TestFTPBackendCreateFileExclusive(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(interface {
		Remote
		CreateFile(string) error
	})
	if err := remote.CreateFile("/brandnew.txt"); err != nil {
		t.Fatal(err)
	}
	if err := remote.CreateFile("/brandnew.txt"); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create over existing gave %v, want ErrExist", err)
	}
	fake.files["/keep.txt"] = "keep"
	if err := remote.CreateFile("/keep.txt"); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("exclusive create over existing gave %v, want ErrExist", err)
	}
	if fake.files["/keep.txt"] != "keep" {
		t.Fatalf("exclusive create truncated existing file: %q", fake.files["/keep.txt"])
	}
}

func TestFTPBackendRedialsADroppedSession(t *testing.T) {
	fake := newFakeFTP()
	dials := 0
	remote := OpenFTP(func() (FTPAccount, error) {
		dials++
		if dials == 1 {
			return &droppyFTP{fake: fake}, nil
		}
		return fake, nil
	}, "").(transferRemote)
	// The server hung up on the session that was open. The panel's next listing
	// dials another one and answers, rather than showing an error the user
	// cannot do anything about.
	if infos, err := remote.ReadDir("/"); err != nil || len(infos) != 3 {
		t.Fatalf("listing after a dropped session gave %d entries, %v", len(infos), err)
	}
	if dials != 2 {
		t.Fatalf("sessions opened = %d, want 2", dials)
	}
	if _, err := remote.ReadDir("/"); err != nil {
		t.Fatalf("the fresh session was not kept: %v", err)
	}
	if dials != 2 {
		t.Fatalf("a live session was dialed again: %d", dials)
	}
}

// droppyFTP answers one command and then reports that the server hung up.

type droppyFTP struct{ fake *fakeFTP }

func (droppy *droppyFTP) Getwd() (string, error) { return "/", nil }

func (droppy *droppyFTP) Mkdir(string) error { return net.ErrClosed }

func (droppy *droppyFTP) Remove(string) error { return net.ErrClosed }

func (droppy *droppyFTP) RemoveDirectory(string) error { return net.ErrClosed }

func (droppy *droppyFTP) Rename(string, string) error { return net.ErrClosed }

func (droppy *droppyFTP) Chmod(string, uint32) error { return net.ErrClosed }

func (droppy *droppyFTP) OpenRead(string, int64) (io.ReadCloser, error) { return nil, net.ErrClosed }

func (droppy *droppyFTP) OpenWrite(string, bool) (io.WriteCloser, error) {
	return nil, net.ErrClosed
}

func (droppy *droppyFTP) Stat(string) (ftpclient.Entry, error) {
	return ftpclient.Entry{}, net.ErrClosed
}

func (droppy *droppyFTP) Close() error { return nil }

func (droppy *droppyFTP) ReadDir(string) ([]ftpclient.Entry, error) {
	return nil, net.ErrClosed
}

func TestFTPBackendCreateFile_StatErrorPropagates(t *testing.T) {
	fake := newFakeFTP()
	fake.statErrs = map[string]error{"/perm.txt": errors.New("ftp: 550 Permission denied")}
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(interface {
		Remote
		CreateFile(string) error
	})
	if err := remote.CreateFile("/perm.txt"); err == nil {
		t.Fatal("expected error")
	} else if !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := fake.files["/perm.txt"]; ok {
		t.Fatal("CreateFile must not create when stat fails non-NotExist")
	}
}

func TestFTPBackend_PureFTPdFileExistenceMapsToNotExist(t *testing.T) {
	fake := newFakeFTP()
	fake.statErrs = map[string]error{"/new.bin": errors.New("ftp: 550 Can't check for file existence")}
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(*ftpRemote)

	if _, err := remote.Lstat("/new.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat(/new.bin) = %v, want os.ErrNotExist", err)
	}
	if err := remote.CreateFile("/new.bin"); err != nil {
		t.Fatalf("CreateFile(/new.bin) failed: %v", err)
	}

	fake.statErrs["/upload.bin"] = errors.New("ftp: 550 Can't check for file existence")
	tf, err := remote.OpenTransferFile("/upload.bin", os.O_WRONLY|os.O_CREATE)
	if err != nil {
		t.Fatalf("OpenTransferFile(/upload.bin) failed: %v", err)
	}
	if _, err := tf.Write([]byte("payload")); err != nil {
		_ = tf.Close()
		t.Fatalf("Write failed: %v", err)
	}
	if err := tf.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if got := string(fake.files["/upload.bin"]); got != "payload" {
		t.Fatalf("uploaded content = %q, want %q", got, "payload")
	}
}

func TestFTPBackendDiscardsFailedDirectoryProbe(t *testing.T) {
	stale, next := newFakeFTP(), newFakeFTP()
	stale.statErrs = map[string]error{"/empty": fmt.Errorf("%w: ftp: 550 No such file or directory", ftpclient.ErrDirectoryState)}
	dials := 0
	remote := OpenFTP(func() (FTPAccount, error) {
		dials++
		if dials == 1 {
			return stale, nil
		}
		return next, nil
	}, "").(*ftpRemote)
	defer remote.Close()
	if _, err := remote.Lstat("/empty"); !errors.Is(err, ftpclient.ErrDirectoryState) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed CWD restore was mistaken for a missing target: %v", err)
	}
	if dials != 1 || stale.closed != 1 {
		t.Fatalf("after restore failure: dials=%d, closed=%d, want 1 each", dials, stale.closed)
	}
	if err := remote.Mkdir("/new"); err != nil || dials != 2 || stale.dirs["/new"] || !next.dirs["/new"] {
		t.Fatalf("next command did not use a new session: dials=%d, err=%v", dials, err)
	}
}

func TestFTPBackendDoesNotMapDNSErrorToNotExist(t *testing.T) {
	dnsErr := errors.New("dial tcp: lookup example.invalid: no such host")
	remote := OpenFTP(func() (FTPAccount, error) { return nil, dnsErr }, "").(*ftpRemote)
	defer remote.Close()
	if err := remote.CreateFile("/new"); !errors.Is(err, dnsErr) || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CreateFile DNS error = %v, want raw DNS error", err)
	}
}

func TestFTPBackendPreservesPermissionRefusals(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "").(*ftpRemote)
	defer remote.Close()
	for _, msg := range []string{"Not allowed", "Read-only", "Read only", "Permission denied or not found"} {
		fake.statErrs = map[string]error{"/new": errors.New("ftp: 550 " + msg)}
		if err := remote.CreateFile("/new"); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("CreateFile after %q = %v, want os.ErrPermission", msg, err)
		}
		if _, ok := fake.files["/new"]; ok {
			t.Fatalf("CreateFile wrote after %q", msg)
		}
	}
}

func TestFTPBackendGBKChineseNotFoundAllowsUpload(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "GBK").(*ftpRemote)
	defer remote.Close()
	for _, msg := range []string{
		`550 找不到文件 "IMG_20251031_115331.jpg".`,
		`550 找不到文件 "只读说明.txt".`,
	} {
		fake.statErrs = map[string]error{"/new": errors.New("ftp: " + msg)}
		if _, err := remote.Lstat("/new"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Lstat(%q) = %v, want os.ErrNotExist", msg, err)
		}
		if err := remote.CreateFile("/new"); err != nil {
			t.Fatalf("CreateFile(%q) = %v, want nil", msg, err)
		}
		delete(fake.files, "/new")
	}
}

func TestFTPBackendGBKChinesePermissionAndAmbiguousBlockUpload(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }, "GBK").(*ftpRemote)
	defer remote.Close()
	for _, tc := range []struct {
		msg      string
		wantPerm bool
	}{
		{`550 拒绝访问 "new".`, true},
		{`550 没有权限 "new".`, true},
		{`550 无法打开 "不存在说明.txt".`, false},
		{`550 无法打开 '未找到文件说明.txt'.`, false},
		{`550 无法打开 '未找到说明.txt'.`, false},
		{`550 无法打开 "未找到文件说明.txt`, false},
		{`550 无法打开 "nothing to.txt".`, false},
		{`550 无法打开 "already exists.txt".`, false},
	} {
		fake.statErrs = map[string]error{"/new": errors.New("ftp: " + tc.msg)}
		err := remote.CreateFile("/new")
		if err == nil {
			t.Fatalf("CreateFile(%q) unexpectedly succeeded", tc.msg)
		}
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrExist) {
			t.Fatalf("CreateFile(%q) misclassified as %v", tc.msg, err)
		}
		if gotPerm := errors.Is(err, os.ErrPermission); gotPerm != tc.wantPerm {
			t.Fatalf("CreateFile(%q) permission=%v, want %v (err=%v)", tc.msg, gotPerm, tc.wantPerm, err)
		}
		if _, ok := fake.files["/new"]; ok {
			t.Fatalf("CreateFile wrote after %q", tc.msg)
		}
	}
}

type ftpDownloadReply struct {
	*fakeFTP
	body     string
	closeErr error
	onRead   func(string)
}

func (account *ftpDownloadReply) OpenRead(name string, offset int64) (io.ReadCloser, error) {
	if account.onRead != nil {
		account.onRead(name)
	}
	return closeErrReadCloser{
		ReadCloser: io.NopCloser(strings.NewReader(account.body[offset:])),
		closeErr:   account.closeErr,
	}, nil
}

func TestFTPReadsCheckCompletion(t *testing.T) {
	aborted := errors.New("ftp: 426 Transfer aborted")
	statErr := errors.New("ftp: 550 Permission denied")
	for _, tc := range []struct {
		name     string
		body     string
		current  string
		closeErr error
		statErr  error
		wantErr  error
	}{
		{name: "Complete", body: "0123456789", current: "0123456789"},
		{name: "ShortBody", body: "abc", current: "0123456789", wantErr: io.ErrUnexpectedEOF},
		{name: "Aborted", body: "abc", current: "abc", closeErr: aborted, wantErr: aborted},
		{name: "AbortedAfterFullBody", body: "0123456789", current: "0123456789", closeErr: aborted, wantErr: aborted},
		{name: "Shrunk", body: "abc", current: "abc"},
		{name: "ShrunkToEmpty", current: ""},
		{name: "DifferentSize", body: "abc", current: "abcd", wantErr: io.ErrUnexpectedEOF},
		{name: "StatFailed", body: "abc", current: "abc", statErr: statErr, wantErr: io.ErrUnexpectedEOF},
	} {
		for _, mode := range []string{"Download", "Save", "Zip", "Editor", "Preview", "AI"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				account := &ftpDownloadReply{fakeFTP: newFakeFTP(), body: tc.body, closeErr: tc.closeErr}
				account.dirs["/docs"] = true
				account.files["/docs/notes.txt"] = "0123456789"
				account.onRead = func(name string) {
					account.files[name] = tc.current
					if tc.statErr != nil {
						account.statErrs = map[string]error{name: tc.statErr}
					}
				}
				remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "")
				worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
				defer worker.Close()
				defer remote.Close()
				var sink bytes.Buffer
				localPath := filepath.Join(t.TempDir(), "notes.txt")
				var result Result
				var queued bool
				switch mode {
				case "Download":
					_, queued = worker.QueueDownload("/docs/notes.txt", localPath, false, ExistingReplace)
				case "Save":
					_, queued = worker.QueueDownloadTo("/docs/notes.txt", &sink, func(error) {})
				case "Zip":
					_, queued = worker.QueueZipDownload("/docs", &sink, func(error) {})
				case "Editor":
					queued = worker.OpenText("/docs/notes.txt")
				case "Preview":
					queued = worker.OpenDocument("/docs/notes.txt", MaxEditFileBytes)
				case "AI":
					result.Data, _, result.Err = ReadAll(remote, "/docs/notes.txt", MaxEditFileBytes)
				}
				if mode != "AI" {
					if !queued {
						t.Fatal("read was not queued")
					}
					result = waitResult(t, worker)
				}
				if !errors.Is(result.Err, tc.wantErr) {
					t.Fatalf("read error = %v, want %v", result.Err, tc.wantErr)
				}
				if result.Err != nil {
					if len(result.Data) != 0 || result.Document.Text != "" {
						t.Fatal("failed read returned editable content")
					}
					return
				}
				var data []byte
				switch mode {
				case "Download":
					var err error
					data, err = os.ReadFile(localPath)
					if err != nil {
						t.Fatal(err)
					}
				case "Save":
					data = sink.Bytes()
				case "Zip":
					if result.Bytes != int64(len(tc.body)) || result.Files != 1 {
						t.Fatalf("download = %+v", result)
					}
					return
				case "Editor":
					data = []byte(result.Document.Text)
				default:
					data = result.Data
				}
				if string(data) != tc.body {
					t.Fatalf("read = %q, want %q", data, tc.body)
				}
			})
		}
	}
}

func TestFTPReadAllStoppingAtTheLimitSucceeds(t *testing.T) {
	aborted := errors.New("ftp: 426 Transfer aborted")
	for _, closeErr := range []error{nil, aborted} {
		account := &ftpDownloadReply{fakeFTP: newFakeFTP(), body: "0123456789", closeErr: closeErr}
		remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "")
		data, truncated, err := ReadAll(remote, "/notes.txt", 3)
		remote.Close()
		// Stopping at the limit closes the stream early, which a server answers
		// with 426: that is not a failed read.
		if err != nil || string(data) != "012" || !truncated {
			t.Fatalf("read = %q, truncated = %t, %v", data, truncated, err)
		}
	}
}

func TestFTPDownloadFailurePreservesDestination(t *testing.T) {
	aborted := errors.New("ftp: 426 Transfer aborted")
	for _, tc := range []struct {
		name     string
		body     string
		closeErr error
	}{
		{name: "ShortBody", body: "abc"},
		{name: "Aborted", body: "abc", closeErr: aborted},
		{name: "AbortedAfterFullBody", body: "0123456789", closeErr: aborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &ftpDownloadReply{fakeFTP: newFakeFTP(), body: tc.body, closeErr: tc.closeErr}
			account.files["/notes.txt"] = "0123456789"
			remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "")
			worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
			defer worker.Close()

			localPath := filepath.Join(t.TempDir(), "notes.txt")
			if err := os.WriteFile(localPath, []byte("original"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, ok := worker.QueueDownload("/notes.txt", localPath, false, ExistingReplace); !ok {
				t.Fatal("download was not queued")
			}
			result := waitResult(t, worker)
			if result.Err == nil || result.Files != 0 {
				t.Fatalf("download = %+v, want a failed transfer", result)
			}
			if len(tc.body) != 10 && !errors.Is(result.Err, io.ErrUnexpectedEOF) {
				t.Fatalf("short download error = %v, want unexpected EOF", result.Err)
			}
			if tc.closeErr != nil && !errors.Is(result.Err, tc.closeErr) {
				t.Fatalf("download error = %v, want %v", result.Err, tc.closeErr)
			}
			if snaps := worker.Transfers(nil); len(snaps) != 1 || snaps[0].State != TransferFailed {
				t.Fatalf("transfer snapshot = %+v, want TransferFailed", snaps)
			}
			if got, err := os.ReadFile(localPath); err != nil || string(got) != "original" {
				t.Fatalf("destination = %q, %v, want original", got, err)
			}
		})
	}
}

func TestFTPSaveAndZipDownloadReportACutTransfer(t *testing.T) {
	aborted := errors.New("ftp: 426 Transfer aborted")
	for name, reply := range map[string]struct {
		body     string
		closeErr error
	}{
		"ShortBody":            {body: "abc"},
		"AbortedAfterFullBody": {body: "0123456789", closeErr: aborted},
	} {
		for _, zipped := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/zip=%t", name, zipped), func(t *testing.T) {
				account := &ftpDownloadReply{fakeFTP: newFakeFTP(), body: reply.body, closeErr: reply.closeErr}
				account.dirs["/docs"] = true
				account.files["/docs/notes.txt"] = "0123456789"
				remote := OpenFTP(func() (FTPAccount, error) { return account, nil }, "")
				worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
				defer worker.Close()

				var sink bytes.Buffer
				done := func(error) {}
				var queued bool
				if zipped {
					_, queued = worker.QueueZipDownload("/docs", &sink, done)
				} else {
					_, queued = worker.QueueDownloadTo("/docs/notes.txt", &sink, done)
				}
				if !queued {
					t.Fatal("download was not queued")
				}
				if result := waitResult(t, worker); result.Err == nil {
					t.Fatalf("download = %+v, want a failed transfer", result)
				}
			})
		}
	}
}

type ftpRelayDest struct {
	mu      sync.Mutex
	files   map[string][]byte
	dirs    map[string]bool
	renames int
}

func (dest *ftpRelayDest) Getwd() (string, error) { return "/", nil }

func (dest *ftpRelayDest) ReadDir(directory string) ([]os.FileInfo, error) {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	var infos []os.FileInfo
	for name, data := range dest.files {
		if path.Dir(name) == directory {
			infos = append(infos, fakeInfo{name: path.Base(name), size: int64(len(data)), mode: 0o644})
		}
	}
	for name := range dest.dirs {
		if name != "/" && path.Dir(name) == directory {
			infos = append(infos, fakeInfo{name: path.Base(name), mode: os.ModeDir | 0o755})
		}
	}
	return infos, nil
}

func (dest *ftpRelayDest) Open(name string) (io.ReadCloser, error) {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	data, ok := dest.files[name]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(bytes.Clone(data))), nil
}

func (dest *ftpRelayDest) Close() error { return nil }

func (dest *ftpRelayDest) Lstat(name string) (os.FileInfo, error) {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	if data, ok := dest.files[name]; ok {
		return fakeInfo{name: path.Base(name), size: int64(len(data)), mode: 0o644}, nil
	}
	if dest.dirs[name] {
		return fakeInfo{name: path.Base(name), mode: os.ModeDir | 0o755}, nil
	}
	return nil, os.ErrNotExist
}

func (dest *ftpRelayDest) OpenTransferFile(name string, flags int) (TransferFile, error) {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	writing := flags&(os.O_WRONLY|os.O_RDWR) != 0
	var data []byte
	if flags&os.O_TRUNC == 0 {
		if existing, ok := dest.files[name]; ok {
			data = bytes.Clone(existing)
		}
	}
	return &ftpRelayFile{dest: dest, name: name, data: data, writing: writing}, nil
}

func (dest *ftpRelayDest) Mkdir(name string) error {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	dest.dirs[name] = true
	return nil
}

func (dest *ftpRelayDest) Rename(oldPath, newPath string) error {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	data, ok := dest.files[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	if _, exists := dest.files[newPath]; exists {
		return os.ErrExist
	}
	delete(dest.files, oldPath)
	dest.files[newPath] = data
	dest.renames++
	return nil
}

func (dest *ftpRelayDest) PosixRename(oldPath, newPath string) error {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	data, ok := dest.files[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	delete(dest.files, oldPath)
	dest.files[newPath] = data
	dest.renames++
	return nil
}

func (dest *ftpRelayDest) Remove(name string) error {
	dest.mu.Lock()
	defer dest.mu.Unlock()
	delete(dest.files, name)
	return nil
}

func (dest *ftpRelayDest) Chmod(string, os.FileMode) error { return nil }

type ftpRelayFile struct {
	dest    *ftpRelayDest
	name    string
	writing bool
	mu      sync.Mutex
	data    []byte
	offset  int64
}

func (file *ftpRelayFile) Read(buffer []byte) (int, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	if file.offset >= int64(len(file.data)) {
		return 0, io.EOF
	}
	n := copy(buffer, file.data[file.offset:])
	file.offset += int64(n)
	return n, nil
}

func (file *ftpRelayFile) Write(buffer []byte) (int, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	end := int(file.offset) + len(buffer)
	if end > len(file.data) {
		grown := make([]byte, end)
		copy(grown, file.data)
		file.data = grown
	}
	copy(file.data[file.offset:], buffer)
	file.offset = int64(end)
	return len(buffer), nil
}

func (file *ftpRelayFile) Seek(offset int64, whence int) (int64, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	target := offset
	switch whence {
	case io.SeekCurrent:
		target = file.offset + offset
	case io.SeekEnd:
		target = int64(len(file.data)) + offset
	}
	if target < 0 {
		return 0, os.ErrInvalid
	}
	file.offset = target
	return target, nil
}

func (file *ftpRelayFile) Truncate(size int64) error {
	file.mu.Lock()
	defer file.mu.Unlock()
	if size < 0 {
		return os.ErrInvalid
	}
	if size < int64(len(file.data)) {
		file.data = file.data[:size]
	} else if size > int64(len(file.data)) {
		grown := make([]byte, size)
		copy(grown, file.data)
		file.data = grown
	}
	return nil
}

func (file *ftpRelayFile) Stat() (os.FileInfo, error) {
	file.mu.Lock()
	defer file.mu.Unlock()
	return fakeInfo{name: path.Base(file.name), size: int64(len(file.data)), mode: 0o644}, nil
}

func (file *ftpRelayFile) Sync() error { return nil }

func (file *ftpRelayFile) Close() error {
	if !file.writing {
		return nil
	}
	file.mu.Lock()
	snapshot := bytes.Clone(file.data)
	file.mu.Unlock()
	file.dest.mu.Lock()
	file.dest.files[file.name] = snapshot
	file.dest.mu.Unlock()
	return nil
}

func TestFTPRemoteCopyFailurePreservesDestination(t *testing.T) {
	aborted := errors.New("ftp: 426 Transfer aborted")
	for _, tc := range []struct {
		name     string
		body     string
		closeErr error
		wantErr  error
	}{
		{name: "ShortBody", body: "abc", wantErr: io.ErrUnexpectedEOF},
		{name: "AbortedAfterFullBody", body: "0123456789", closeErr: aborted, wantErr: aborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &ftpDownloadReply{fakeFTP: newFakeFTP(), body: tc.body, closeErr: tc.closeErr}
			account.files["/notes.txt"] = "0123456789"
			dest := &ftpRelayDest{
				files: map[string][]byte{"/dst/notes.txt": []byte("original")},
				dirs:  map[string]bool{"/": true, "/dst": true},
			}
			worker := NewWorker(func() (Remote, error) { return dest, nil }, nil)
			defer worker.Close()

			if _, ok := worker.QueueRemoteCopy(RemoteCopyRequest{
				Source: func() (Remote, error) {
					return OpenFTP(func() (FTPAccount, error) { return account, nil }, ""), nil
				},
				SourceRoot:  "/",
				Sources:     []string{"/notes.txt"},
				Destination: "/dst",
				Policy:      ExistingReplace,
			}); !ok {
				t.Fatal("remote copy was not queued")
			}
			result := waitResult(t, worker)
			if result.Err == nil || result.Files != 0 {
				t.Fatalf("remote copy = %+v, want a failed transfer", result)
			}
			if !errors.Is(result.Err, tc.wantErr) {
				t.Fatalf("remote copy error = %v, want %v", result.Err, tc.wantErr)
			}
			if snaps := worker.Transfers(nil); len(snaps) != 1 || snaps[0].State != TransferFailed {
				t.Fatalf("transfer snapshot = %+v, want TransferFailed", snaps)
			}
			dest.mu.Lock()
			got := string(dest.files["/dst/notes.txt"])
			renames := dest.renames
			dest.mu.Unlock()
			if renames != 0 {
				t.Fatalf("remote copy performed %d renames, want 0", renames)
			}
			if got != "original" {
				t.Fatalf("destination = %q, want original", got)
			}
		})
	}
}
