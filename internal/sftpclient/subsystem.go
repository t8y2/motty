package sftpclient

import (
	"context"
	"slices"
)

// subsystem is one file subsystem the worker opened. New requests go to
// Worker.client. A listing that is given up while the server still owes it an
// answer takes the subsystem out of that place, and the next request opens
// another; the transfers at work on the old one keep it until they are done, or
// have to start over.
type subsystem struct {
	remote Remote
	epoch  uint64
	// users counts the transfers, removals and edits at work on it. A listing is
	// not one of them, and neither is the link lookup that follows it: closing
	// the subsystem is how those are given up.
	users     int
	documents bool // the document pool holds the channel alongside listings
	closed    bool
}

// remoteOpen is one subsystem being opened. It goes on as long as one of the
// requests that wait for it does, and what it opens after that is closed.
type remoteOpen struct {
	ctx     context.Context // ends when there is nothing left to wait for
	end     context.CancelFunc
	waiting []context.Context // one for each request, ending when that is given up
	sub     *subsystem        // the outcome, see openSubsystem
	err     error
}

func (opening *remoteOpen) wanted() bool {
	return slices.ContainsFunc(opening.waiting, func(ctx context.Context) bool { return ctx.Err() == nil })
}

// acquire returns the subsystem requests go to, opening one when there is none.
// It runs keep under the lock, to note who is on the subsystem before anyone can
// close it. When ctx ends first it returns ErrCanceled at once.
//
// Transfers that lost their subsystem together wait for the same open, so
// they ask the server for one session between them. A listing asks for its own,
// because it must not wait for a stalled transfer to open. Only when that
// fails does it share as well.
func (worker *Worker) acquire(ctx context.Context, transfer bool, keep func(*subsystem)) (*subsystem, error) {
	share := transfer
	var sound *subsystem
	for {
		worker.mu.Lock()
		sub := worker.client
		if ctx.Err() != nil || worker.closedLocked() {
			worker.mu.Unlock()
			return nil, ErrCanceled
		}
		// Listings can share the channel by request ID. Transfers and edits
		// need to be able to abort their channel without cutting through a
		// document save. Leave this one to the documents when such work starts.
		if sub != nil && sub.documents && transfer {
			worker.retireLocked(sub)
			sub = nil
		}
		if sub != nil && sub == sound {
			keep(sub)
			worker.mu.Unlock()
			return sub, nil
		}
		worker.mu.Unlock()
		switch {
		case sub == nil:
			// Not asked whether it is alive: one that arrives dead has to fail the
			// request, not be opened over and over.
			var err error
			if sound, err = worker.openSubsystem(ctx, share); err != nil {
				return nil, err
			}
			share = true
		case IsAlive(sub.remote): // can wait for another window's dial
			sound = sub
		default:
			worker.drop(sub, nil)
		}
	}
}

// openSubsystem waits for an open and returns what it brought. That is nil when
// requests have another subsystem to go to by then, or another open to wait for:
// the first to succeed serves everyone, and a failure counts only when no other
// is under way, because a server that allows one session refuses the second.
func (worker *Worker) openSubsystem(ctx context.Context, share bool) (*subsystem, error) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.client != nil {
		return nil, nil
	}
	opening := worker.openingLocked()
	if opening == nil || !share {
		opening = worker.startOpenLocked()
	}
	opening.waiting = append(opening.waiting, ctx)
	worker.mu.Unlock()
	select {
	case <-opening.ctx.Done():
	case <-ctx.Done():
	}
	worker.mu.Lock()
	if !opening.wanted() {
		worker.endOpenLocked(opening)
	}
	if ctx.Err() != nil {
		return nil, ErrCanceled
	}
	return opening.sub, opening.err
}

// openingLocked returns an open under way that somebody waits for.
func (worker *Worker) openingLocked() *remoteOpen {
	if index := slices.IndexFunc(worker.openings, (*remoteOpen).wanted); index >= 0 {
		return worker.openings[index]
	}
	return nil
}

// startOpenLocked opens a subsystem on a goroutine of its own, because not every
// opener can be interrupted.
func (worker *Worker) startOpenLocked() *remoteOpen {
	opening := new(remoteOpen)
	opening.ctx, opening.end = context.WithCancel(context.Background())
	worker.openings = append(worker.openings, opening)
	go func() {
		client, err := worker.open(opening.ctx)
		worker.mu.Lock()
		defer worker.mu.Unlock()
		late := opening.ctx.Err() != nil || !opening.wanted() || worker.closedLocked()
		worker.endOpenLocked(opening)
		switch {
		case late:
			// An opener that holds one remote hands out the same one every time.
			if err == nil && (worker.client == nil || worker.client.remote != client) {
				closeDetached(client)
			}
		case err == nil:
			opening.sub = &subsystem{remote: client, epoch: nextClientEpoch.Add(1)}
			worker.subsystems = append(worker.subsystems, opening.sub)
			worker.useLocked(opening.sub)
		case worker.openingLocked() == nil:
			opening.err = err
		}
	}()
	return opening
}

// endOpenLocked ends opening for those who wait for it.
func (worker *Worker) endOpenLocked(opening *remoteOpen) {
	opening.end()
	worker.openings = slices.DeleteFunc(worker.openings, func(other *remoteOpen) bool { return other == opening })
}

// useLocked sends new requests to sub, and those that wait for one being opened.
func (worker *Worker) useLocked(sub *subsystem) {
	worker.client, worker.clientEpoch = sub, sub.epoch
	worker.lastEndpoint, _ = sub.remote.(EndpointVerifier)
	for _, opening := range worker.openings {
		opening.end()
	}
	worker.openings = nil
}

// endLocked takes sub away from the worker and reports whether the caller is the
// one to close it.
func (worker *Worker) endLocked(sub *subsystem) bool {
	if sub.closed {
		return false
	}
	sub.closed = true
	if worker.client == sub {
		worker.client = nil
	}
	worker.subsystems = slices.DeleteFunc(worker.subsystems, func(other *subsystem) bool { return other == sub })
	return true
}

// retireLocked sends new requests elsewhere and reports whether the caller is to
// close sub, which is left open while operations are at work on it.
func (worker *Worker) retireLocked(sub *subsystem) bool {
	if worker.client == sub {
		worker.client = nil
	}
	return !sub.documents && sub.users == 0 && worker.endLocked(sub)
}

// release ends one operation's use of sub, which closes a subsystem that new
// requests no longer go to with the last of them.
func (worker *Worker) release(sub *subsystem) {
	worker.mu.Lock()
	sub.users--
	ended := sub.users == 0 && worker.client != sub && worker.endLocked(sub)
	worker.mu.Unlock()
	if ended {
		closeDetached(sub.remote)
	}
}

// drop puts a subsystem that is no longer usable out of use. Its transport may
// have been replaced rather than lost, so transfers on it are left to finish or
// to fail on their own. When err says that it is lost it is closed for them all,
// and before another is asked for: the server may allow only one.
func (worker *Worker) drop(sub *subsystem, err error) {
	worker.mu.Lock()
	ended := worker.retireLocked(sub) || isSubsystemLost(err) && worker.endLocked(sub)
	worker.mu.Unlock()
	if ended {
		_ = sub.remote.Close()
	}
}

func (worker *Worker) ended(sub *subsystem) bool {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return sub.closed
}

// hold is the use one transfer, removal or edit makes of a subsystem.
type hold struct {
	worker *Worker
	ctx    context.Context // ends when the operation is given up
	sub    *subsystem
}

// hold takes the subsystem requests go to into use until release.
func (worker *Worker) hold(ctx context.Context) (*hold, error) {
	sub, err := worker.acquire(ctx, true, func(sub *subsystem) { sub.users++ })
	if err != nil {
		return nil, err
	}
	return &hold{worker: worker, ctx: ctx, sub: sub}, nil
}

// renew returns the subsystem to go on with after err. That is the one requests go
// to now, which is then in use instead: without that step a listing that is given up
// would close it under a download, and canceling the download would not end the read
// it waits on. When there is no other to be had, the old one has to do if it still
// works, because a server that allows one session refuses the next beside it.
func (held *hold) renew(err error) (Remote, error) {
	worker := held.worker
	gone := worker.ended(held.sub) || isDeadRemote(held.sub.remote, err)
	if gone {
		worker.drop(held.sub, err)
	}
	next, openErr := worker.hold(held.ctx)
	if openErr == nil {
		held.release()
		held.sub = next.sub
	} else if gone || held.ctx.Err() != nil {
		return nil, openErr
	}
	return held.sub.remote, nil
}

func (held *hold) release() { held.worker.release(held.sub) }

// underWay returns the generation new work belongs to and a context that ends
// with it, or as soon as transfer id is canceled. stop is for when the work ends.
func (worker *Worker) underWay(id uint64) (generation uint64, ctx context.Context, stop context.CancelFunc) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	ctx, stop = context.WithCancel(worker.work)
	if record := worker.transferLocked(id); record != nil {
		record.stop = stop
		record.ctx = ctx
		if record.snapshot.State == TransferCanceled {
			stop()
		}
	}
	return worker.generation, ctx, stop
}

// interruptLocked ends the current generation: every transfer, removal and edit
// under way, with the subsystems they are on or wait for. One that a listing
// waits for, or alone reads from, is spared unless all is set. The caller closes
// what it returns outside the lock, with closeSubsystems.
func (worker *Worker) interruptLocked(all bool) []*subsystem {
	worker.generation++
	worker.endWork()
	worker.work, worker.endWork = context.WithCancel(context.Background())
	worker.wakeSerialLocked()
	var ended []*subsystem
	for _, sub := range slices.Clone(worker.subsystems) {
		if sub.documents {
			if all {
				worker.retireLocked(sub)
			}
			continue
		}
		if (all || sub.users > 0) && worker.endLocked(sub) {
			// The last document can leave a read waiting forever on a
			// non-responsive channel. Do not return that channel to the panel.
			if client, ok := sub.remote.(interface{ interruptLease() }); ok && sub.users > 0 {
				client.interruptLease()
			}
			ended = append(ended, sub)
		}
	}
	return ended
}

func closeSubsystems(ended []*subsystem) {
	for _, sub := range ended {
		closeDetached(sub.remote)
	}
}
