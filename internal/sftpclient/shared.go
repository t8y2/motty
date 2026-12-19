package sftpclient

import (
	"errors"
	"sync"
)

// ErrSharedClosed is what Acquire returns once the pool has been closed: the
// connection it belonged to is going away, and nothing may open on it again.
var ErrSharedClosed = errors.New("sftp: the shared file subsystem is closed")

// Sharer is a Remote whose backend serves several readers through one
// subsystem: Share returns a copy whose Close gives the subsystem back to the
// pool instead of closing it. A backend that cannot serve two readers at once
// (SCP, whose every operation is a command of its own) leaves it unimplemented,
// and every caller keeps the one subsystem it always had.
type Sharer interface {
	Remote
	Share(*Shared) Remote
}

// Shared keeps one SFTP subsystem for every document that reads the same
// server. A document window opens a worker of its own (see Worker) and a worker
// opens a subsystem of its own, so eight documents held eight SSH channels on
// one connection. Servers bound the sessions a connection may carry (OpenSSH's
// MaxSessions, ten by default and lower on appliances), and the seventh
// document was refused with "ssh: rejected: connect failed (open failed)" long
// before this application's own document limit was reached.
//
// The pool hands the same subsystem to every caller and counts the leases. The
// last Close ends the subsystem, so an idle window holds no channel; the next
// Acquire opens one again. pkg/sftp multiplexes requests on one client by
// request id, so documents may read through it concurrently.
//
// A backend that cannot be shared, such as SCP whose every operation is a
// command of its own, is handed out as it is: one per caller, as before.
type Shared struct {
	mu         sync.Mutex
	open       func() (Remote, error)
	current    Remote
	generation uint64
	leases     int
	closed     bool
}

// NewShared returns a pool whose subsystem is opened by open on first use.
func NewShared(open func() (Remote, error)) *Shared {
	return &Shared{open: open}
}

// Acquire returns a lease on the shared subsystem, opening it when no lease
// holds it. The caller must Close the lease; the last Close ends the subsystem.
func (shared *Shared) Acquire() (Remote, error) {
	shared.mu.Lock()
	defer shared.mu.Unlock()
	if shared.closed {
		return nil, ErrSharedClosed
	}
	if shared.current != nil && !IsAlive(shared.current) {
		stale := shared.current
		shared.current = nil
		shared.leases = 0
		shared.generation++
		shared.mu.Unlock()
		_ = stale.Close()
		shared.mu.Lock()
		if shared.closed {
			return nil, ErrSharedClosed
		}
	}
	if shared.current == nil {
		opened, err := shared.open()
		if err != nil {
			return nil, err
		}
		if _, ok := opened.(Sharer); !ok {
			// This backend has nothing to share: its callers keep the one
			// subsystem each, and the pool remembers nothing.
			return opened, nil
		}
		shared.current = opened
		shared.generation++
	}
	shared.leases++
	return shared.current.(Sharer).Share(shared), nil
}

// Release ends one lease, closing the subsystem when it was the last. It is the
// Close of a Share copy, exported so a backend outside this package can
// implement Share. The subsystem is closed outside the lock: pkg/sftp's Close
// waits for a write a stalled link may still hold.
func (shared *Shared) Release() error {
	shared.mu.Lock()
	return shared.releaseLocked()
}

func (shared *Shared) releaseGeneration(gen uint64) error {
	shared.mu.Lock()
	if gen != shared.generation {
		shared.mu.Unlock()
		return nil
	}
	return shared.releaseLocked()
}

func (shared *Shared) releaseLocked() error {
	if shared.leases > 0 {
		shared.leases--
	}
	var ending Remote
	if shared.leases == 0 {
		ending, shared.current = shared.current, nil
	}
	shared.mu.Unlock()
	if ending == nil {
		return nil
	}
	return ending.Close()
}

// Close ends the shared subsystem now, because the connection it belongs to is
// going away. A lease still held afterwards closes without effect.
func (shared *Shared) Close() error {
	shared.mu.Lock()
	shared.closed = true
	ending := shared.current
	shared.current = nil
	shared.leases = 0
	shared.mu.Unlock()
	if ending == nil {
		return nil
	}
	return ending.Close()
}
