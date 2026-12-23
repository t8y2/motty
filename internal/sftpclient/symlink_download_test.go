package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type symlinkStatRemote struct {
	fakeRemote
	lstatInfo os.FileInfo
	statInfo  os.FileInfo
	statErr   error
}

func (r *symlinkStatRemote) Lstat(string) (os.FileInfo, error) {
	return r.lstatInfo, nil
}

func (r *symlinkStatRemote) Stat(string) (os.FileInfo, error) {
	if r.statErr != nil {
		return nil, r.statErr
	}
	return r.statInfo, nil
}

func (r *symlinkStatRemote) ReadDir(string) ([]os.FileInfo, error) { return nil, nil }
func (r *symlinkStatRemote) Mkdir(string) error                    { return nil }
func (r *symlinkStatRemote) Remove(string) error                   { return nil }
func (r *symlinkStatRemote) Rename(string, string) error           { return nil }
func (r *symlinkStatRemote) PosixRename(string, string) error      { return nil }
func (r *symlinkStatRemote) OpenTransferFile(string, int) (TransferFile, error) {
	return nil, os.ErrInvalid
}
func (r *symlinkStatRemote) Chmod(string, os.FileMode) error { return nil }

func TestScanRemoteTreeFollowsSymlinkToRegularFile(t *testing.T) {
	when := time.Unix(1_700_000_000, 0)
	remote := &symlinkStatRemote{
		lstatInfo: fakeInfo{name: "photo.jpg", mode: os.ModeSymlink | 0o777},
		statInfo:  fakeInfo{name: "photo.jpg", mode: 0o644, size: 1234},
	}
	plan, total, err := scanRemoteTree(remote, "/data/images/photo.jpg", false, 1, nil)
	if err != nil {
		t.Fatalf("scanRemoteTree returned unexpected error: %v", err)
	}
	if total != 1234 || len(plan) != 1 {
		t.Fatalf("plan=%+v total=%d, want 1 regular file of 1234 bytes", plan, total)
	}
	if plan[0].remote != "/data/images/photo.jpg" || plan[0].directory || plan[0].size != 1234 || plan[0].mode != 0o644 || !plan[0].modTime.Equal(when) {
		t.Fatalf("unexpected plan item: %+v", plan[0])
	}
}

func TestScanRemoteTreeSymlinkEdgeCases(t *testing.T) {
	t.Run("dangling symlink returns not exist", func(t *testing.T) {
		remote := &symlinkStatRemote{
			lstatInfo: fakeInfo{name: "missing.jpg", mode: os.ModeSymlink | 0o777},
			statErr:   os.ErrNotExist,
		}
		_, _, err := scanRemoteTree(remote, "/data/images/missing.jpg", false, 1, nil)
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("symlink to directory is still rejected", func(t *testing.T) {
		remote := &symlinkStatRemote{
			lstatInfo: fakeInfo{name: "dir-link", mode: os.ModeSymlink | 0o777},
			statInfo:  fakeInfo{name: "dir-link", mode: os.ModeDir | 0o755},
		}
		_, _, err := scanRemoteTree(remote, "/data/dir-link", true, 1, nil)
		if !errors.Is(err, ErrSymbolicLink) {
			t.Fatalf("err = %v, want ErrSymbolicLink", err)
		}
	})

	t.Run("unresolved symlink is still rejected", func(t *testing.T) {
		remote := &symlinkStatRemote{
			lstatInfo: fakeInfo{name: "still-link", mode: os.ModeSymlink | 0o777},
			statInfo:  fakeInfo{name: "still-link", mode: os.ModeSymlink | 0o777},
		}
		_, _, err := scanRemoteTree(remote, "/data/still-link", false, 1, nil)
		if !errors.Is(err, ErrSymbolicLink) {
			t.Fatalf("err = %v, want ErrSymbolicLink", err)
		}
	})
}

func TestDownloadFollowsSymlinkToRegularFile(t *testing.T) {
	requireSymlinkSupport(t)
	worker, root := newProtocolWorker(t)
	defer worker.Close()

	content := []byte("real-image-bytes")
	target := filepath.Join(root, "real.jpg")
	if err := os.WriteFile(target, content, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.jpg")
	if err := os.Symlink("real.jpg", link); err != nil {
		t.Fatal(err)
	}

	localDest := filepath.Join(t.TempDir(), "link.jpg")
	id, ok := worker.QueueDownload("link.jpg", localDest, false, ExistingReplace)
	if !ok {
		t.Fatal("download was not queued")
	}
	if result := archiveResult(t, worker, id); result.Err != nil {
		t.Fatalf("download failed: %v", result.Err)
	}
	got, err := os.ReadFile(localDest)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(content) {
		t.Fatalf("downloaded = %q, want %q", got, content)
	}
}
