package sftpclient

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Register before enqueueing: a user can leave a folder while its request
// is still behind another operation. Prefetches can share the anonymous id.
type pendingList struct {
	id     uint64
	ctx    context.Context
	cancel context.CancelFunc
}

func (worker *Worker) enqueueList(id uint64, next request) bool {
	ctx, cancel := context.WithCancel(context.Background())
	next.operation = OperationList
	next.listing = &pendingList{id, ctx, cancel}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if !worker.enqueue(next) {
		cancel()
		return false
	}
	worker.listings[next.listing] = struct{}{}
	return true
}

// CancelListing only cancels requests for the navigation the user left.
func (worker *Worker) CancelListing(id uint64) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	for listing := range worker.listings {
		if listing.id == id {
			listing.cancel()
		}
	}
}

// Keep one cancellation handle through opening, endpoint verification and
// the one retry allowed for a disconnected transport.
func (worker *Worker) executeList(next request, generation uint64, result Result) Result {
	ctx := next.listing.ctx
	defer func() {
		worker.mu.Lock()
		delete(worker.listings, next.listing)
		worker.mu.Unlock()
		next.listing.cancel()
	}()
	result.ListID = next.listing.id
	result.NamesOnly = next.namesOnly
	for attempt := 0; attempt < 2 && ctx.Err() == nil; attempt++ {
		client, err := worker.remote(ctx, generation)
		if err != nil {
			if attempt == 0 {
				result.Err = err
			}
			break
		}
		finish := worker.watchListing(ctx, client)
		switch {
		case next.namesOnly:
			result.Path, result.Entries, result.Err = worker.listNames(client, next.remote, generation)
		case next.startupFolder && attempt == 0:
			result.Path, result.Entries, result.Err = worker.listStartupFolder(client, next.remote, generation)
		default:
			result.Path, result.Entries, result.Err = worker.list(client, next.remote, generation)
		}
		result.Approximate = IsApproximate(client)
		if err := finish(); err != nil {
			result.Err = err
			break
		}
		if ctx.Err() != nil || worker.canceled(generation) {
			break
		}
		if result.Err != nil && isDeadRemote(client, result.Err) {
			worker.dropClient(client)
			continue
		}
		if result.Err == nil && !next.namesOnly && hasLinks(result.Entries) {
			if _, ok := client.(remoteLinks); ok {
				result.LinksPending = true
				result.links = &linkJob{
					listID: result.ListID,
					client: client, directory: result.Path, entries: slices.Clone(result.Entries),
					generation: generation, background: next.background, approximate: result.Approximate,
				}
			}
		}
		break
	}
	if ctx.Err() != nil || worker.canceled(generation) {
		result.Err = ErrCanceled
		result.links = nil
		result.LinksPending = false
	}
	return result
}

// Stop an idle subsystem, not a slow listing. Finish waits for the watcher
// before the next request can reuse this channel. The actual read stays on
// the worker so a timeout cannot leave an orphaned request behind.
func (worker *Worker) watchListing(ctx context.Context, client Remote) func() error {
	r, ok := client.(remote)
	if !ok || r.shared != nil || r.liveness == nil || r.liveness.activity == nil {
		return func() error { return nil }
	}
	stop := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		timer := time.NewTimer(worker.listTimeout)
		defer timer.Stop()
		for {
			var cause error
			select {
			case <-stop:
				finished <- nil
				return
			case <-ctx.Done():
				cause = ErrCanceled
			case <-r.liveness.activity:
				timer.Reset(worker.listTimeout)
				continue
			case <-timer.C:
				cause = fmt.Errorf("sftp: listing idle for %s: %w", worker.listTimeout, context.DeadlineExceeded)
			}
			if worker.interruptListing(r, stop) {
				finished <- cause
			} else {
				finished <- nil
			}
			return
		}
	}()
	return func() error { close(stop); return <-finished }
}

func (worker *Worker) releaseClientUse() {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	worker.otherUsers--
	if worker.otherUsers == 0 && worker.unshared != nil {
		close(worker.unshared)
		worker.unshared = nil
	}
}

// Only interrupt a channel when no transfer or removal is using it. If the
// listing completes in the meantime, leave the shared channel untouched.
func (worker *Worker) interruptListing(client remote, stop <-chan struct{}) bool {
	for {
		worker.mu.Lock()
		if worker.client != client {
			worker.mu.Unlock()
			return false
		}
		if worker.otherUsers == 0 {
			worker.client = nil
			worker.mu.Unlock()
			break
		}
		if worker.unshared == nil {
			worker.unshared = make(chan struct{})
		}
		wait := worker.unshared
		worker.mu.Unlock()
		select {
		case <-stop:
			return false
		case <-wait:
		}
	}
	_ = client.Close()
	return true
}
