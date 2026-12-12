package sftpclient

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// DirectProgress is one cumulative progress report from a direct-copy runner.
// Zero totals mean the runner cannot tell how large the work is.
type DirectProgress struct {
	FilesDone  int
	FilesTotal int
	BytesDone  int64
	BytesTotal int64
}

// DirectJob is one server-run copy. Run performs it and returns the failure,
// nil on success, or ErrCanceled once ctx ends; ctx is canceled when the user
// cancels the transfer or the worker closes. Report may be called from any
// goroutine with cumulative counters; later reports must not lower them.
type DirectJob struct {
	Run func(ctx context.Context, report func(DirectProgress)) error
}

// DirectCopyRequest is one batch of server-to-server paths copied directly into
// Destination on the worker's server. Sources are absolute paths under
// SourceRoot, which names the folder the transfer's description speaks of.
type DirectCopyRequest struct {
	SourceRoot  string
	Sources     []string
	Destination string
	Recursive   bool
	Job         DirectJob
}

// ErrDirectUnsupported says a direct copy cannot run on this pair of servers
// and the caller should fall back to the streamed copy.
var ErrDirectUnsupported = errors.New("sftp: direct copy not available")

// QueueDirectCopy adds one server-run copy to this worker's queue. The transfer
// is scheduled with the worker's other work and shows as one card. The job must
// already be bound to live endpoints: a retry runs the same job again.
func (worker *Worker) QueueDirectCopy(copy DirectCopyRequest) (uint64, bool) {
	if copy.Job.Run == nil || copy.SourceRoot == "" || len(copy.Sources) == 0 || copy.Destination == "" {
		return 0, false
	}
	return worker.enqueueTransfer(request{
		operation: OperationDirectCopy, copyRoot: copy.SourceRoot,
		copySources: slices.Clone(copy.Sources), destination: copy.Destination,
		recursive: copy.Recursive, direct: copy.Job,
	})
}

// directCopy runs one queued direct job. It reports progress through the
// worker's ordinary transfer bookkeeping, and a cancel or a closed worker ends
// the job by canceling its context.
func (worker *Worker) directCopy(next request, generation uint64) (files int, bytes int64, err error) {
	run := next.direct.Run
	if run == nil || worker.canceled(generation) {
		if worker.canceled(generation) {
			return 0, 0, ErrCanceled
		}
		return 0, 0, errors.New("sftp: direct copy requires a runner")
	}
	ctx, cancel := context.WithCancel(context.Background())
	tracked := closeOnce{close: sync.OnceValue(func() error { cancel(); return nil })}
	if !worker.holdSource(next.id, tracked) {
		cancel()
		return 0, 0, ErrCanceled
	}
	// Report may arrive from any goroutine, so the forward-only bookkeeping
	// needs its own lock; the worker's setter calls stay outside it.
	var lastMu sync.Mutex
	last := DirectProgress{}
	lastOf := func() DirectProgress {
		lastMu.Lock()
		defer lastMu.Unlock()
		return last
	}
	err = run(ctx, func(p DirectProgress) {
		lastMu.Lock()
		if p.FilesDone < last.FilesDone || p.BytesDone < last.BytesDone {
			lastMu.Unlock()
			return // a runner may only move forward
		}
		totals := p.FilesTotal > last.FilesTotal || p.BytesTotal > last.BytesTotal
		files, bytes := max(p.FilesTotal, last.FilesTotal), max(p.BytesTotal, last.BytesTotal)
		last = p
		lastMu.Unlock()
		if totals {
			worker.setTotals(next.id, files, bytes)
		}
		worker.setProgress(next.id, p.FilesDone, p.BytesDone, 0)
	})
	worker.mu.Lock()
	if record := worker.transferLocked(next.id); record != nil {
		if record.snapshot.State == TransferCanceled || worker.closedLocked() {
			err = ErrCanceled
		}
	}
	worker.mu.Unlock()
	worker.releaseSource(next.id)
	if ctxErr := ctx.Err(); ctxErr != nil && err == nil {
		err = ErrCanceled
	}
	final := lastOf()
	return final.FilesDone, final.BytesDone, err
}
