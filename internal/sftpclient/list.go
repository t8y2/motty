package sftpclient

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"
)

// A listing may take any time as long as it keeps arriving. These bound the wait
// for the next answer.
const (
	// listIdleTimeout is for a connection on which nothing arrives at all.
	listIdleTimeout = 20 * time.Second
	// listBusyTimeout is for one that brings other data, which the answer may be
	// queued behind: a transfer can be 2 MiB ahead of it, and even at 10 kB/s that
	// takes less than half as long. There has to be an end to it, or a terminal
	// that keeps printing would hide that the server has stopped answering.
	listBusyTimeout = 10 * time.Minute
)

// pendingList is one listing from the time it is asked for until its result.
type pendingList struct {
	id         uint64
	background bool
	ctx        context.Context
	cancel     context.CancelFunc
	// running is set once the listing has left the queue. on is the subsystem it
	// is waiting for an answer from, and asked is when it sent the question.
	running bool
	on      *subsystem
	asked   time.Time
}

// enqueueList registers the listing before it can run, because a user may leave
// a folder while the request is still behind another one.
func (worker *Worker) enqueueList(next request) bool {
	ctx, cancel := context.WithCancel(context.Background())
	next.operation = OperationList
	next.listing = &pendingList{id: next.listID, background: next.background, ctx: ctx, cancel: cancel}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if !worker.enqueue(next) {
		cancel()
		return false
	}
	worker.listings = append(worker.listings, next.listing)
	return true
}

// CancelListing gives up the listing asked for with id, whether it is queued or
// waiting for the server. Its result reports ErrCanceled, and nothing asked for
// later waits for the server to answer it. A listing made ahead of need that it
// is queued behind is given up with it, or the next request would be stuck there
// as well.
func (worker *Worker) CancelListing(id uint64) {
	if id == 0 {
		return // the listings nobody numbered
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	index := slices.IndexFunc(worker.listings, func(listing *pendingList) bool { return listing.id == id })
	if index < 0 {
		return
	}
	worker.listings[index].cancel()
	if first := worker.listings[0]; first.running && first.background {
		first.cancel()
	}
}

// executeList answers a listing request. The server is read on a goroutine of
// its own, because nothing ends a request it does not answer short of closing
// the subsystem, and a transfer may be using that. A listing that is given up
// leaves the goroutine behind on a subsystem later requests do not use.
func (worker *Worker) executeList(next request, result Result) Result {
	listing := next.listing
	defer worker.finishListing(listing)
	result.NamesOnly = next.namesOnly
	worker.mu.Lock()
	listing.running = true
	worker.mu.Unlock()
	if listing.ctx.Err() != nil {
		result.Err = ErrCanceled
		return result
	}
	answered := make(chan Result, 1)
	// It fills in a result of its own: giving up writes to this one, maybe before
	// the goroutine has begun.
	go func(result Result) { answered <- worker.readListing(next, result) }(result)
	silence := time.NewTimer(worker.listTimeout)
	defer silence.Stop()
	for {
		select {
		case answer := <-answered:
			if listing.ctx.Err() == nil {
				return answer
			}
			result.Err = ErrCanceled
		case <-listing.ctx.Done():
			result.Err = ErrCanceled
		case <-silence.C:
			left, waited := worker.patience(listing)
			if left > 0 {
				silence.Reset(left)
				continue
			}
			result.Err = fmt.Errorf("sftp: the server has not answered for %s: %w", waited.Round(time.Second), context.DeadlineExceeded)
			listing.cancel()
		}
		worker.abandon(listing)
		return result
	}
}

func (worker *Worker) finishListing(listing *pendingList) {
	listing.cancel()
	worker.mu.Lock()
	defer worker.mu.Unlock()
	worker.listings = slices.DeleteFunc(worker.listings, func(other *pendingList) bool { return other == listing })
}

// readListing opens a subsystem if need be and reads the directory. An auxiliary
// file transport may have disconnected while the terminal remained alive, so a
// subsystem that is gone is replaced once: an open file panel or window recovers
// on browse and refresh.
func (worker *Worker) readListing(next request, result Result) Result {
	listing := next.listing
	for reopened := false; ; reopened = true {
		sub, err := worker.acquire(listing.ctx, false, func(sub *subsystem) {
			listing.on, listing.asked = sub, time.Now()
		})
		if err != nil {
			if !reopened {
				result.Err = err
			}
			return result
		}
		worker.readDirectory(sub, next, &result)
		worker.leave(listing, sub)
		if result.Err == nil || listing.ctx.Err() != nil || (!worker.ended(sub) && !isDeadRemote(sub.remote, result.Err)) {
			return result
		}
		worker.drop(sub, result.Err)
		if reopened {
			return result
		}
	}
}

func (worker *Worker) readDirectory(sub *subsystem, next request, result *Result) {
	ctx, client := next.listing.ctx, questions{sub.remote, func() { worker.ask(next.listing) }}
	switch {
	case next.namesOnly:
		result.Path, result.Entries, result.Err = worker.listNames(ctx, client, next.remote)
	case next.startupFolder:
		result.Path, result.Entries, result.Err = worker.listStartupFolder(ctx, client, next.remote, next.fallbacks)
	default:
		result.Path, result.Entries, result.Err = worker.list(ctx, client, next.remote)
	}
	result.Approximate = IsApproximate(sub.remote)
	if result.Err != nil || next.namesOnly || !hasLinks(result.Entries) {
		return
	}
	if _, ok := sub.remote.(remoteLinks); ok {
		result.LinksPending = true
		result.links = &linkJob{
			listID: next.listID, sub: sub,
			directory: result.Path, entries: slices.Clone(result.Entries),
			background: next.background, approximate: result.Approximate,
		}
	}
}

// leave records that the server has answered a listing on sub. When the listing
// had been given up by then, sub turns out to work after all and takes new
// requests again, unless another subsystem has replaced it.
func (worker *Worker) leave(listing *pendingList, sub *subsystem) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if listing.on == sub {
		listing.on = nil
	} else if !sub.closed && worker.client == nil {
		worker.useLocked(sub)
	}
}

// abandon takes the subsystem a listing still waits on out of use, so that the
// next request opens another. It is closed, which ends the wait, unless
// transfers are at work on it.
func (worker *Worker) abandon(listing *pendingList) {
	worker.mu.Lock()
	sub := listing.on
	listing.on = nil
	ended := sub != nil && worker.retireLocked(sub)
	worker.mu.Unlock()
	if ended {
		closeDetached(sub.remote)
	}
}

// patience is how much longer a listing waits for its next answer, and how long
// it has waited. Whatever moves on the same connection counts for a while, a
// transfer of another window too: on a slow link the answer is queued behind it.
// Opening a subsystem has bounds of its own, and a backend that cannot tell when
// it last heard from the server gets no bound.
func (worker *Worker) patience(listing *pendingList) (left, waited time.Duration) {
	worker.mu.Lock()
	sub, asked := listing.on, listing.asked
	worker.mu.Unlock()
	if sub == nil {
		return worker.listTimeout, 0
	}
	heard, known := lastHeard(sub.remote)
	if !known {
		return worker.listTimeout, 0
	}
	waited = time.Since(asked)
	return min(worker.listTimeout-min(waited, time.Since(heard)), listBusyTimeout-waited), waited
}

// ask notes that a listing has had an answer and asks the next question.
func (worker *Worker) ask(listing *pendingList) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	listing.asked = time.Now()
}

// questions is a subsystem as a listing reads from it. It runs ask with every
// request, since the server may well answer all but one: the time a listing has
// taken so far does not tell a large folder from one that will never arrive.
type questions struct {
	Remote
	ask func()
}

// Retain the subsystem's account lookup policy through the listing wrapper.
func (client questions) NumericOwnersOnly() bool { return numericOwnersOnly(client.Remote) }

func (client questions) ReadDir(directory string) ([]os.FileInfo, error) {
	if lister, ok := client.Remote.(interface {
		ReadDirContext(context.Context, string) ([]os.FileInfo, error)
	}); ok {
		return lister.ReadDirContext(eachRequest{context.Background(), client.ask}, directory)
	}
	return client.Remote.ReadDir(directory)
}

func (client questions) Open(path string) (io.ReadCloser, error) {
	client.ask()
	file, err := client.Remote.Open(path)
	if err != nil {
		return nil, err
	}
	return questionedFile{file, client.ask}, nil
}

type questionedFile struct {
	io.ReadCloser
	ask func()
}

func (file questionedFile) Read(into []byte) (int, error) {
	file.ask()
	return file.ReadCloser.Read(into)
}

// eachRequest is a context that never ends. pkg/sftp asks it for Done once with
// each request of a listing, and offers no other sign of them.
type eachRequest struct {
	context.Context
	ask func()
}

func (ctx eachRequest) Done() <-chan struct{} {
	ctx.ask()
	return ctx.Context.Done()
}

// lastHeard is when anything last moved on the connection the subsystem is on,
// and whether that is known.
func lastHeard(client Remote) (time.Time, bool) {
	if own, ok := client.(interface{ lastHeard() (time.Time, bool) }); ok {
		return own.lastHeard()
	}
	return time.Time{}, false
}

func (client remote) lastHeard() (time.Time, bool) {
	if client.stream == nil {
		return time.Time{}, false
	}
	return client.stream.Heard(), true
}
