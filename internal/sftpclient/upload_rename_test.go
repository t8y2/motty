package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/scpclient"
)

func TestRetryUploadAsPreservesConflictsAndTransferIdentity(t *testing.T) {
	worker, root := newProtocolWorker(t)
	source := filepath.Join(t.TempDir(), "a.txt")
	for name, content := range map[string]string{
		source: "upload", filepath.Join(root, "a.txt"): "original", filepath.Join(root, "b.txt"): "occupied",
	} {
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id, queued := worker.QueueUpload(source, "a.txt", false, ExistingFail)
	if r := queueResult(t, id, queued, worker); !errors.Is(r.Err, ErrDestinationExists) {
		t.Fatal(r.Err)
	}
	attempt := worker.Transfers(nil)[0].QueueOrder
	for _, bad := range []string{"", ".", "..", "../b.txt", "a/b", "a\\b", "a\n", "a\x00"} {
		if worker.RetryUploadAs(id, attempt, bad) {
			t.Fatalf("accepted %q", bad)
		}
	}
	if !worker.RetryUploadAs(id, attempt, "b.txt") {
		t.Fatal("second destination not queued")
	}
	if r := waitResult(t, worker); r.TransferID != id || !errors.Is(r.Err, ErrDestinationExists) {
		t.Fatalf("second conflict: %+v", r)
	}
	latest := worker.Transfers(nil)[0]
	if latest.Destination != "b.txt" || latest.UploadConflict == nil || latest.UploadConflict.RemotePath != "b.txt" || worker.RetryUploadAs(id, attempt, "stale.txt") {
		t.Fatalf("old prompt or path survived the retry: %+v", latest)
	}
	if !worker.RetryUploadAs(id, latest.QueueOrder, "c.txt") {
		t.Fatal("free destination not queued")
	}
	if r := waitResult(t, worker); r.TransferID != id || r.Err != nil || r.Path != "c.txt" {
		t.Fatalf("renamed upload: %+v", r)
	}
	for name, want := range map[string]string{"a.txt": "original", "b.txt": "occupied", "c.txt": "upload"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Errorf("%s: %q, %v", name, data, err)
		}
	}
}

type lateUploadDestination struct {
	remote
	root            string
	hardlinks       bool
	chmodTarget     string
	chmodBeforeCopy bool
	denyMode        bool
}

func (r *lateUploadDestination) Chmod(name string, mode os.FileMode) error {
	if name == r.chmodTarget {
		info, err := r.remote.Lstat(name)
		if err != nil {
			return err
		}
		r.chmodBeforeCopy = info.Size() == 0
		if r.denyMode {
			return os.ErrPermission
		}
	}
	return r.remote.Chmod(name, mode)
}

func (r *lateUploadDestination) HasExtension(name string) (string, bool) {
	if name == "hardlink@openssh.com" && !r.hardlinks {
		return "", false
	}
	return r.remote.HasExtension(name)
}

func (r *lateUploadDestination) Lstat(name string) (os.FileInfo, error) {
	info, err := r.remote.Lstat(name)
	if name == "late.txt" && errors.Is(err, os.ErrNotExist) {
		// Another uploader wins the name after this attempt's initial check.
		if err := os.WriteFile(filepath.Join(r.root, name), []byte("other uploader"), 0600); err != nil {
			return nil, err
		}
	}
	return info, err
}

func TestRenamedUploadDoesNotOverwriteAFileCreatedDuringTransfer(t *testing.T) {
	for _, mode := range []string{"hardlink", "basic"} {
		t.Run(mode, func(t *testing.T) {
			server := lateUploadDestination{hardlinks: mode == "hardlink"}
			worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote { server.remote = base; return &server })
			server.root = root
			source := filepath.Join(t.TempDir(), "source.txt")
			if err := os.WriteFile(source, []byte("incoming data"), 0600); err != nil {
				t.Fatal(err)
			}
			snapshot := TransferSnapshot{Source: source, Destination: "late.txt", NewDestinationOnly: true}
			// This is also the path after a renamed upload reconnects.
			id, queued := worker.ContinueUpload(snapshot)
			if r := queueResult(t, id, queued, worker); !errors.Is(r.Err, ErrDestinationExists) {
				t.Fatalf("late conflict = %v", r.Err)
			}
			if data, err := os.ReadFile(filepath.Join(root, "late.txt")); err != nil || string(data) != "other uploader" {
				t.Fatalf("occupied name now contains %q (%v)", data, err)
			}
		})
	}
}

func TestSCPUploadConflictWithoutDirectoryListingCannotRename(t *testing.T) {
	server := NewSCP(func(string) (scpclient.Channel, error) {
		return &outputChannel{out: strings.NewReader("-rw-r--r-- 1 0 0 4 1700000001 /existing.txt\n")}, nil
	})
	worker := NewWorker(func() (Remote, error) { return server, nil }, nil)
	defer worker.Close()
	source := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(source, []byte("incoming"), 0600); err != nil {
		t.Fatal(err)
	}
	id, queued := worker.QueueUpload(source, "/existing.txt", false, ExistingFail)
	if r := queueResult(t, id, queued, worker); !errors.Is(r.Err, ErrDestinationExists) {
		t.Fatalf("SCP conflict = %v", r.Err)
	}
	snapshot := worker.Transfers(nil)[0]
	if snapshot.CanRenameUpload || worker.RetryUploadAs(id, snapshot.QueueOrder, "other.txt") {
		t.Fatal("SCP conflict offered a rename without exclusive create")
	}
}

func TestRenamedUploadOnBasicSFTPSetsPermissionsBeforeWriting(t *testing.T) {
	for _, mode := range []string{"success", "chmod-denied"} {
		t.Run(mode, func(t *testing.T) {
			server := lateUploadDestination{chmodTarget: "new.txt", denyMode: mode == "chmod-denied"}
			worker, root := newProtocolWorkerOn(t, nil, func(base remote) Remote { server.remote = base; return &server })
			source := filepath.Join(t.TempDir(), "source.txt")
			content := "private data"
			if err := os.WriteFile(source, []byte(content), 0600); err != nil {
				t.Fatal(err)
			}
			id, queued := worker.ContinueUpload(TransferSnapshot{Source: source, Destination: "new.txt", NewDestinationOnly: true})
			result := queueResult(t, id, queued, worker)
			data, err := os.ReadFile(filepath.Join(root, "new.txt"))
			if !server.chmodBeforeCopy {
				t.Fatal("wrote to the chosen destination before setting its permissions")
			}
			if server.denyMode {
				if result.Err == nil || !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("chmod denied: transfer %v, destination %q (%v)", result.Err, data, err)
				}
			} else if result.Err != nil || err != nil || string(data) != content {
				t.Fatalf("success: transfer %v, destination %q (%v)", result.Err, data, err)
			}
		})
	}
}
