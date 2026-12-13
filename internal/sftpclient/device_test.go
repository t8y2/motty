//go:build !windows

package sftpclient

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localShellRunner is a device whose shell and streams are this computer's.
// The backend only ever speaks POSIX shell commands, so the same commands prove
// the command strings, the listing parser and both transfer directions without
// an Android device.
type localShellRunner struct{}

func (localShellRunner) Run(command string) ([]byte, error) {
	cmd := exec.Command("/bin/sh", "-c", command)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (localShellRunner) OpenRead(path string) (io.ReadCloser, error) { return os.Open(path) }

func (localShellRunner) OpenWrite(path string, appendMode bool) (io.WriteCloser, error) {
	flags := os.O_WRONLY | os.O_CREATE
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	return os.OpenFile(path, flags, 0o600)
}

func TestDeviceListingReadsToolboxRows(t *testing.T) {
	rows := "total 8\n" +
		"drwxrwx--x 4 root sdcard_rw 4096 2026-12-06 11:00 DCIM\n" +
		"-rw-rw---- 1 u0_a123 u0_a123 1234 2026-12-06 10:59 shot.jpg\n" +
		"lrwxrwxrwx 1 root root 21 2026-12-06 09:00 sdcard -> /storage/self/primary\n" +
		"crw-rw-rw- 1 root root 1, 3 2026-12-06 08:00 null\n"
	infos := parseDeviceListing([]byte(rows))
	if len(infos) != 4 {
		t.Fatalf("rows = %d, want 4: %#v", len(infos), infos)
	}
	if !infos[0].IsDir() || infos[0].Name() != "DCIM" {
		t.Fatalf("DCIM = %#v", infos[0])
	}
	if infos[1].Name() != "shot.jpg" || infos[1].Size() != 1234 {
		t.Fatalf("shot.jpg = %#v", infos[1])
	}
	if infos[2].Mode()&os.ModeSymlink == 0 || infos[2].Name() != "sdcard" {
		t.Fatalf("sdcard = %#v", infos[2])
	}
}

func TestDeviceBackendRunsTheDeviceShellForFileOperations(t *testing.T) {
	root := t.TempDir()
	remote := OpenDevice(localShellRunner{}).(*deviceRemote)
	directory := filepath.Join(root, "photos")
	if err := remote.Mkdir(directory); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	first := filepath.Join(directory, "first.txt")
	if err := remote.CreateFile(first); err != nil {
		t.Fatalf("create: %v", err)
	}
	file, err := remote.OpenTransferFile(first, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatalf("open write: %v", err)
	}
	if _, err := file.Write([]byte("phone")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := file.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	info, err := remote.Lstat(first)
	if err != nil || info.Size() != 5 {
		t.Fatalf("lstat = %#v, %v", info, err)
	}
	entries, err := remote.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != "first.txt" {
		t.Fatalf("listing = %#v, %v", entries, err)
	}
	second := filepath.Join(directory, "second.txt")
	if err := remote.PosixRename(first, second); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := remote.Lstat(first); err == nil {
		t.Fatal("the old name still exists")
	}
	reader, err := remote.OpenTransferFile(second, os.O_RDONLY)
	if err != nil {
		t.Fatalf("open read: %v", err)
	}
	content, err := io.ReadAll(reader)
	if err != nil || string(content) != "phone" {
		t.Fatalf("read = %q, %v", content, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close read: %v", err)
	}
	link := filepath.Join(directory, "link")
	if err := remote.Symlink("second.txt", link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if target, err := remote.ReadLink(link); err != nil || target != "second.txt" {
		t.Fatalf("readlink = %q, %v", target, err)
	}
	if err := remote.Remove(link); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	if err := remote.Remove(second); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := remote.RemoveDirectory(directory); err != nil {
		t.Fatalf("rmdir: %v", err)
	}
}

func TestDeviceBackendTransfersThroughTheWorker(t *testing.T) {
	root := t.TempDir()
	worker := NewWorker(func() (Remote, error) { return OpenDevice(localShellRunner{}), nil }, nil)
	defer worker.Close()

	payload := []byte("a picture from the phone")
	uploaded := filepath.Join(root, "shot.jpg")
	id, queued := worker.QueueUpload(filepath.Join(writeTemp(t, payload)), uploaded, false, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil || result.Bytes != int64(len(payload)) {
		t.Fatalf("upload result = %+v", result)
	}
	if got, err := os.ReadFile(uploaded); err != nil || string(got) != string(payload) {
		t.Fatalf("uploaded %q, %v", got, err)
	}

	downloaded := filepath.Join(t.TempDir(), "copy.jpg")
	id, queued = worker.QueueDownload(uploaded, downloaded, false, ExistingFail)
	if result := queueResult(t, id, queued, worker); result.Err != nil || result.Bytes != int64(len(payload)) {
		t.Fatalf("download result = %+v", result)
	}
	if got, err := os.ReadFile(downloaded); err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded %q, %v", got, err)
	}
}

func writeTemp(t *testing.T, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDeviceBackendAppendsToAResumedPartial(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "partial")
	if err := os.WriteFile(path, []byte("01234567"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote := OpenDevice(localShellRunner{}).(*deviceRemote)
	file, err := remote.OpenTransferFile(path, os.O_RDWR|os.O_CREATE)
	if err != nil {
		t.Fatalf("open for resume: %v", err)
	}
	if _, err := file.Seek(8, io.SeekStart); err != nil {
		t.Fatalf("seek to the existing size: %v", err)
	}
	prefix := make([]byte, 8)
	if _, err := io.ReadFull(file, prefix); err != nil || string(prefix) != "01234567" {
		t.Fatalf("the partial prefix = %q, %v", prefix, err)
	}
	if _, err := file.Write([]byte("89")); err != nil {
		t.Fatalf("append: %v", err)
	}
	if err := file.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "0123456789" {
		t.Fatalf("resumed file = %q, %v", data, err)
	}

	replaced, err := remote.OpenTransferFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		t.Fatalf("open for replace: %v", err)
	}
	if _, err := replaced.Seek(3, io.SeekStart); err == nil {
		t.Fatal("a stream accepted a random position")
	}
	if err := replaced.Close(); err != nil {
		t.Fatalf("close replace: %v", err)
	}
}

func TestDeviceBackendResolvesAndListsMultiHopDirectorySymlinks(t *testing.T) {
	runner := &scriptDeviceRunner{
		respond: func(command string) ([]byte, error) {
			switch command {
			case "ls -ldL -- '/sdcard'":
				return []byte("drwxrws--- 17 media_rw media_rw 4096 2026-12-04 21:50 /sdcard\n"), nil
			case "ls -lA -- '/sdcard/'":
				return []byte("drwxrwxrwx 3 root media_rw 4096 2026-12-04 21:30 DCIM\n"), nil
			case "ls -ldL -- '/broken'":
				return []byte("lrwxrwxrwx 1 shell shell 16 2026-12-13 10:06 /broken -> /missing/target\n"), nil
			default:
				return nil, fmt.Errorf("unexpected command: %s", command)
			}
		},
	}
	remote := OpenDevice(runner).(*deviceRemote)
	info, err := remote.Stat("/sdcard")
	if err != nil || !info.IsDir() {
		t.Fatalf("Stat(/sdcard) = %#v, %v; want dir", info, err)
	}
	entries, err := remote.ReadDir("/sdcard")
	if err != nil || len(entries) != 1 || entries[0].Name() != "DCIM" || !entries[0].IsDir() {
		t.Fatalf("ReadDir(/sdcard) = %#v, %v; want [DCIM]", entries, err)
	}
	if _, err := remote.Stat("/broken"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(/broken) = %v, want os.ErrNotExist", err)
	}
}
