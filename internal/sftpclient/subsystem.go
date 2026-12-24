package sftpclient

import (
	"context"
	"slices"
)

// subsystem is one file subsystem the worker opened. New requests go to
// Worker.client. A listing that is given up while the server still owes it an
// answer takes the subsystem out of that place, and the next request opens
// another; the transfers at work on the old one keep it until they are done.
type subsystem struct {
	remote Remote
	epoch  uint64
	// users counts the transfers, removals and edits at work on it. A listing is
	// not one of them, and neither is the link lookup that follows it: closing
	// the subsystem is how those are given up.
	users  int
	closed bool
}

// acquire returns the subsystem requests go to, opening one when there is none.
// It runs keep under the lock, to note who is on the subsystem before anyone can
// close it. When ctx ends first it returns ErrCanceled at once.
func (worker *Worker) acquire(ctx context.Context, keep func(*subsystem)) (*subsystem, error) {
	var sound *subsystem
	for {
		worker.mu.Lock()
		sub := worker.client
		if ctx.Err() != nil || worker.closedLocked() {
			worker.mu.Unlock()
			return nil, ErrCanceled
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
			if sound, err = worker.openSubsystem(ctx); err != nil {
				return nil, err
			}
		case IsAlive(sub.remote): // can wait for another window's dial
			sound = sub
		default:
			worker.drop(sub)
		}
	}
}

// openSubsystem opens a subsystem for requests to go to. Every operation that
// finds none opens its own, so that a listing never waits for the open a stalled
// transfer is stuck in. The first to arrive serves them all, and the others are
// closed again and return nil. When ctx ends the open is left to finish by
// itself, and what it still opens is closed.
func (worker *Worker) openSubsystem(ctx context.Context) (*subsystem, error) {
	type result struct {
		client Remote
		err    error
	}
	ready := make(chan result)
	go func() {
		client, err := worker.open(ctx)
		select {
		case ready <- result{client, err}:
		case <-ctx.Done():
			if err == nil {
				_ = client.Close()
			}
		}
	}()
	var opened result
	select {
	case opened = <-ready:
	case <-ctx.Done():
		return nil, ErrCanceled
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if ctx.Err() != nil || worker.closedLocked() || worker.client != nil {
		// An opener that holds one remote hands out the same one every time.
		if opened.err == nil && (worker.client == nil || worker.client.remote != opened.client) {
			closeDetached(opened.client)
		}
		return nil, nil
	}
	if opened.err != nil {
		return nil, opened.err
	}
	sub := &subsystem{remote: opened.client, epoch: nextClientEpoch.Add(1)}
	worker.subsystems = append(worker.subsystems, sub)
	worker.useLocked(sub)
	return sub, nil
}

// useLocked sends new requests to sub.
func (worker *Worker) useLocked(sub *subsystem) {
	worker.client, worker.clientEpoch = sub, sub.epoch
	worker.lastEndpoint, _ = sub.remote.(EndpointVerifier)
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
	return sub.users == 0 && worker.endLocked(sub)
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
// to fail on their own.
func (worker *Worker) drop(sub *subsystem) {
	worker.mu.Lock()
	ended := worker.retireLocked(sub)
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

// underWay returns the generation new work belongs to and the context that ends
// with it.
func (worker *Worker) underWay() (uint64, context.Context) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	return worker.generation, worker.work
}

// interruptLocked ends the current generation: every transfer, removal and edit
// under way, with the subsystems they are on. A subsystem that only a listing
// reads from is spared unless all is set. The caller closes what it returns
// outside the lock, with closeSubsystems.
func (worker *Worker) interruptLocked(all bool) []*subsystem {
	worker.generation++
	worker.endWork()
	worker.work, worker.endWork = context.WithCancel(context.Background())
	worker.wakeSerialLocked()
	var ended []*subsystem
	for _, sub := range slices.Clone(worker.subsystems) {
		if (all || sub.users > 0) && worker.endLocked(sub) {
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
