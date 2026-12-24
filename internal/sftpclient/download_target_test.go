package sftpclient

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPickedDownloadResumeKeepsDestinationCheck(t *testing.T) {
	remote := newGateRemote(1, "report")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	path := filepath.Join(t.TempDir(), "report")
	id, queued := worker.QueuePickedDownload("/report", path, ExistingFail, &DownloadTarget{})
	if !queued {
		t.Fatal("download rejected")
	}
	waitFor(t, "source read", func() bool { return remote.reads.Load() == 1 })
	snapshot := snapshotOf(worker, id)
	if err := os.WriteFile(path, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	remote.release("report", 3)
	checkConflict := func(id uint64, queued bool) {
		t.Helper()
		if result := queueResult(t, id, queued, worker); !errors.Is(result.Err, ErrDestinationExists) {
			t.Fatalf("expected a destination conflict, got %+v", result)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "local" {
			t.Fatalf("local file = %q, %v", data, err)
		}
	}
	checkConflict(id, queued)
	checkConflict(id, worker.Retry(id, ExistingResume))
	checkConflict(worker.ContinueDownload(snapshot))
}

func TestPickedDownloadSkipAfterRemoval(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "report")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	target, err := CaptureDownloadTarget(dst, fi)
	if err != nil {
		t.Fatal(err)
	}
	remote := newGateRemote(1, "report")
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	id, queued := worker.QueuePickedDownload("/report", dst, ExistingReplace, target)
	waitFor(t, "download in progress", func() bool { return remote.reads.Load() == 1 })
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	remote.release("report", 2)
	if got := queueResult(t, id, queued, worker); DestinationConflictOf(got.Err) != DestinationRemoved {
		t.Fatalf("expected a request to recreate, got %v", got.Err)
	}
	result := queueResult(t, id, worker.Retry(id, ExistingSkip), worker)
	if result.Err != nil || result.Skipped.Files != 1 || remote.reads.Load() != 1 {
		t.Errorf("skip: err = %v, skipped = %d, source reads = %d", result.Err, result.Skipped.Files, remote.reads.Load())
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatalf("skip should leave the destination absent: %v", err)
	}
}

func TestPickedDownloadRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "report")
	if err := os.WriteFile(dst, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	target, err := CaptureDownloadTarget(dst, before)
	if err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(dir, "partial")
	if err := os.Rename(dst, partial); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrDownloadDirectory) || DestinationConflictOf(err) != NoConflict {
			t.Errorf("wanted a directory error without an overwrite prompt, got %v", err)
		}
	}
	_, err = CaptureDownloadTarget(dst, info)
	check(err)
	check(target.commit(partial, dst))
	check((&DownloadTarget{}).commit(partial, dst))
	if now, err := os.Lstat(dst); err != nil || !os.SameFile(info, now) {
		t.Fatalf("directory was changed: %v", err)
	}
}
