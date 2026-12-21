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
