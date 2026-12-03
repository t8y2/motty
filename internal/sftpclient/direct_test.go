package sftpclient

import (
	"context"
	"errors"
	"testing"

	"time"
)

func TestDirectCopyReportsProgressAndSettles(t *testing.T) {
	worker, _ := newProtocolWorker(t)
	started := make(chan struct{})
	id, queued := worker.QueueDirectCopy(DirectCopyRequest{
		SourceRoot: "pack", Sources: []string{"/srv/pack"}, Destination: "/opt", Recursive: true,
		Job: DirectJob{Run: func(ctx context.Context, report func(DirectProgress)) error {
			close(started)
			report(DirectProgress{FilesDone: 1, FilesTotal: 2, BytesDone: 40, BytesTotal: 100})
			report(DirectProgress{FilesDone: 2, FilesTotal: 2, BytesDone: 100, BytesTotal: 100})
			return nil
		}},
	})
	if !queued {
		t.Fatal("direct copy was not queued")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the direct job never ran")
	}
	result := waitTransferResult(t, worker)
	if result.TransferID != id || result.Operation != OperationDirectCopy {
		t.Fatalf("result = %+v", result)
	}
	if result.Err != nil || result.Files != 2 || result.Bytes != 100 {
		t.Fatalf("direct copy result = %+v", result)
	}
	snapshot := snapshotOf(worker, id)
	if snapshot.State != TransferCompleted || snapshot.Source != "pack" || snapshot.Destination != "/opt" ||
		snapshot.FilesTotal != 2 || snapshot.BytesTotal != 100 || !snapshot.Recursive {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

// A cancel must reach the running job: the worker closes the recorded source,
// which ends the job's context, and the transfer settles as canceled.
func TestDirectCopyCancelEndsTheJob(t *testing.T) {
	worker, _ := newProtocolWorker(t)
	started := make(chan struct{})
	finished := make(chan error, 1)
	id, queued := worker.QueueDirectCopy(DirectCopyRequest{
		SourceRoot: "big", Sources: []string{"/srv/big"}, Destination: "/opt",
		Job: DirectJob{Run: func(ctx context.Context, report func(DirectProgress)) error {
			close(started)
			<-ctx.Done()
			finished <- ctx.Err()
			return ctx.Err()
		}},
	})
	if !queued {
		t.Fatal("direct copy was not queued")
	}
	<-started
	worker.CancelTransfer(id)
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("job saw %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel never reached the job")
	}
	result := waitTransferResult(t, worker)
	if !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("result = %+v", result)
	}
	if snapshot := snapshotOf(worker, id); snapshot.State != TransferCanceled {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

// A server that failed the copy (no route, bad auth, missing rsync) ends the
// transfer failed and retryable, with the server's reason kept for the card.
func TestDirectCopyFailureKeepsTheReason(t *testing.T) {
	worker, _ := newProtocolWorker(t)
	id, queued := worker.QueueDirectCopy(DirectCopyRequest{
		SourceRoot: "one", Sources: []string{"/srv/one"}, Destination: "/opt",
		Job: DirectJob{Run: func(ctx context.Context, report func(DirectProgress)) error {
			return errors.New("rsync exited 255")
		}},
	})
	if !queued {
		t.Fatal("direct copy was not queued")
	}
	result := waitTransferResult(t, worker)
	if result.Err == nil || result.Operation != OperationDirectCopy {
		t.Fatalf("result = %+v", result)
	}
	snapshot := snapshotOf(worker, id)
	if snapshot.State != TransferFailed || snapshot.Error != "rsync exited 255" || !snapshot.Retryable {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

// Counters that move backwards are a broken report, not progress: the worker
// keeps the highest counters it has seen.
func TestDirectCopyReportOnlyMovesForward(t *testing.T) {
	worker, _ := newProtocolWorker(t)
	id, queued := worker.QueueDirectCopy(DirectCopyRequest{
		SourceRoot: "one", Sources: []string{"/srv/one"}, Destination: "/opt",
		Job: DirectJob{Run: func(ctx context.Context, report func(DirectProgress)) error {
			report(DirectProgress{FilesDone: 3, BytesDone: 300})
			report(DirectProgress{FilesDone: 1, BytesDone: 10})
			return nil
		}},
	})
	if !queued {
		t.Fatal("direct copy was not queued")
	}
	waitTransferResult(t, worker)
	snapshot := snapshotOf(worker, id)
	if snapshot.State != TransferCompleted || snapshot.FilesDone != 3 || snapshot.BytesDone != 300 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}
