package sftpclient

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"testing"
	"time"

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
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }).(transferRemote)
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
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }).(transferRemote)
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

func TestFTPBackendRenameStatErrorPropagates(t *testing.T) {
	boom := errors.New("permission denied")
	fake := newFakeFTP()
	fake.statErrs = map[string]error{"/dst.txt": boom}
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }).(interface {
		Remote
		Rename(string, string) error
	})
	fake.files["/src.txt"] = "hello"
	err := remote.Rename("/src.txt", "/dst.txt")
	// ponytail: only ErrNotExist may proceed; a permission/timeout Stat must not overwrite.
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("rename returned %v, want permission error", err)
	}
	if _, ok := fake.files["/src.txt"]; !ok {
		t.Fatal("source was renamed despite stat error on destination")
	}
	if got := fake.files["/dst.txt"]; got != "" {
		t.Fatalf("destination was overwritten despite stat error: %q", got)
	}
}

func TestFTPBackendWritesUploadsAndFolders(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }).(interface {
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
	if err := remote.Rename("/new.txt", "/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if _, ok := fake.files["/new.txt"]; ok {
		t.Fatal("source remained after rename")
	}
	if fake.files["/moved.txt"] != "hello" {
		t.Fatalf("renamed file = %q", fake.files["/moved.txt"])
	}
	if err := remote.Rename("/moved.txt", "/notes.txt"); err == nil || !errors.Is(err, os.ErrExist) {
		t.Fatalf("rename over existing gave %v, want ErrExist", err)
	}
	if err := remote.PosixRename("/moved.txt", "/notes.txt"); err != nil {
		t.Fatal(err)
	}
	if fake.files["/notes.txt"] != "hello" {
		t.Fatalf("posix-renamed file = %q", fake.files["/notes.txt"])
	}
}

func TestFTPBackendCreateFileExclusive(t *testing.T) {
	fake := newFakeFTP()
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }).(interface {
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
	}).(transferRemote)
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

func (droppy *droppyFTP) Getwd() (string, error)                        { return "/", nil }
func (droppy *droppyFTP) Mkdir(string) error                            { return net.ErrClosed }
func (droppy *droppyFTP) Remove(string) error                           { return net.ErrClosed }
func (droppy *droppyFTP) RemoveDirectory(string) error                  { return net.ErrClosed }
func (droppy *droppyFTP) Rename(string, string) error                   { return net.ErrClosed }
func (droppy *droppyFTP) Chmod(string, uint32) error                    { return net.ErrClosed }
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
	remote := OpenFTP(func() (FTPAccount, error) { return fake, nil }).(interface {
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
