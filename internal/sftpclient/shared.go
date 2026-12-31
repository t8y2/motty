package sftpclient

import (
	"errors"
	"sync"
	"sync/atomic"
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
// last Close returns a reusable subsystem to the panel or closes it.
// pkg/sftp multiplexes requests on one client by request id, so documents
// may read through it concurrently.
//
// A backend that cannot be shared, such as SCP whose every operation is a
// command of its own, is handed out as it is: one per caller, as before.
type Shared struct {
	mu         sync.Mutex
	panel      *Worker
	open       func() (Remote, error)
	current    Remote
	generation *leaseGeneration
	leases     int
	closed     bool
}

// Every lease on one channel shares this token. A worker can interrupt its
// lease without taking the pool lock (which a dial may hold). Late interrupts
// and releases cannot touch the next channel, even if it is already in use.
type leaseGeneration struct {
	interrupted atomic.Bool
	canAdopt    bool
	panelEpoch  uint64
}

// NewShared lets documents use the panel's live SFTP channel. Opening another
// one would repeat the SSH session setup and endpoint probes for every file
// opened after the last editor closed. Keep the independent opener for a busy,
// stale or non-multiplexed backend.
func NewShared(panel *Worker, open func() (Remote, error)) *Shared {
	return &Shared{panel: panel, open: open}
}

// panelLease belongs to the pool. Each document gets an ordinary Share of
// the underlying remote, preserving its file, endpoint and transfer methods.
type panelLease struct {
	Sharer
	leaseGeneration
	panel *Worker
	sub   *subsystem
}

func (lease *panelLease) Alive() bool { return IsAlive(lease.Sharer) }

func (lease *panelLease) Close() error {
	panel, sub := lease.panel, lease.sub
	panel.mu.Lock()
	sub.documents = false
	ended := (panel.client != sub || lease.interrupted.Load()) && panel.endLocked(sub)
	panel.mu.Unlock()
	if ended {
		closeDetached(sub.remote)
	}
	return nil
}

func (worker *Worker) borrowForDocuments() *panelLease {
	if worker == nil {
		return nil
	}
	worker.mu.Lock()
	sub := worker.client
	worker.mu.Unlock()
	if sub == nil {
		return nil
	}
	client, ok := sub.remote.(Sharer)
	if !ok || !IsAlive(client) {
		return nil
	}
	if endpoint, ok := client.(EndpointVerifier); ok && endpoint.NeedsReverify(true) {
		return nil
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.closedLocked() || sub != worker.client || sub.users != 0 || sub.documents {
		return nil
	}
	// A listing may be waiting on a server that stopped answering.
	// In that case a document must be able to make progress separately.
	for _, listing := range worker.listings {
		if listing.on == sub {
			return nil
		}
	}
	sub.documents = true
	return &panelLease{Sharer: client, panel: worker, sub: sub}
}

// Acquire returns a lease on the shared subsystem, opening it on first use.
// The caller must Close the lease.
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
		shared.generation = nil
		shared.mu.Unlock()
		_ = stale.Close()
		shared.mu.Lock()
		if shared.closed {
			return nil, ErrSharedClosed
		}
	}
	if shared.current == nil {
		if lease := shared.panel.borrowForDocuments(); lease != nil {
			shared.current = lease
			shared.generation = &lease.leaseGeneration
		} else {
			epoch, canAdopt := shared.panel.idleEpochForDocuments()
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
			shared.generation = &leaseGeneration{canAdopt: canAdopt, panelEpoch: epoch}
		}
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

func (shared *Shared) releaseGeneration(gen *leaseGeneration) error {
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
	var gen *leaseGeneration
	if shared.leases == 0 {
		ending, shared.current = shared.current, nil
		gen, shared.generation = shared.generation, nil
	}
	shared.mu.Unlock()
	if ending == nil {
		return nil
	}
	if gen.canAdopt && !gen.interrupted.Load() && shared.panel.adoptFromDocuments(shared, ending, gen.panelEpoch) {
		return nil
	}
	return ending.Close()
}

// idleEpochForDocuments records the panel subsystem epoch before the document
// pool opens its own verified replacement, so closing the last editor can hand
// the replacement back only when the panel still holds that same stale client.
func (worker *Worker) idleEpochForDocuments() (uint64, bool) {
	if worker == nil {
		return 0, false
	}
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.closedLocked() || worker.client == nil {
		return 0, false
	}
	return worker.client.epoch, true
}

// adoptFromDocuments replaces an idle, stale panel subsystem with a freshly
// verified pool subsystem when both prove the same non-empty endpoint identity.
// That avoids reopening and reprobing on every editor open/close cycle without
// keeping an extra idle SSH channel open or weakening bastion checks.
func (worker *Worker) adoptFromDocuments(shared *Shared, ending Remote, fromEpoch uint64) bool {
	if worker == nil || ending == nil {
		return false
	}
	if _, ok := ending.(*panelLease); ok {
		return false
	}
	if !IsAlive(ending) {
		return false
	}
	newEndpoint, ok := ending.(EndpointVerifier)
	if !ok || newEndpoint.NeedsReverify(true) {
		return false
	}
	newID := newEndpoint.EndpointIdentity()
	if newID == "" {
		return false
	}

	worker.mu.Lock()
	sub := worker.client
	if worker.closedLocked() || sub == nil || sub.epoch != fromEpoch || sub.users != 0 || sub.documents {
		worker.mu.Unlock()
		return false
	}
	for _, listing := range worker.listings {
		if listing.on == sub {
			worker.mu.Unlock()
			return false
		}
	}
	oldEndpoint, ok := sub.remote.(EndpointVerifier)
	if !ok || oldEndpoint.EndpointIdentity() != newID {
		worker.mu.Unlock()
		return false
	}
	worker.mu.Unlock()

	if !oldEndpoint.NeedsReverify(true) {
		return false
	}

	// Re-check shared.closed under shared.mu (matching Acquire's lock order:
	// shared.mu -> worker.mu) so a concurrent Shared.Close() cannot complete
	// first and still have this release install a revoked channel.
	if shared != nil {
		shared.mu.Lock()
		if shared.closed {
			shared.mu.Unlock()
			return false
		}
	}
	worker.mu.Lock()
	if worker.closedLocked() || worker.client != sub || sub.epoch != fromEpoch || sub.users != 0 || sub.documents {
		worker.mu.Unlock()
		if shared != nil {
			shared.mu.Unlock()
		}
		return false
	}
	for _, listing := range worker.listings {
		if listing.on == sub {
			worker.mu.Unlock()
			if shared != nil {
				shared.mu.Unlock()
			}
			return false
		}
	}
	replacement := &subsystem{remote: ending, epoch: nextClientEpoch.Add(1)}
	worker.subsystems = append(worker.subsystems, replacement)
	worker.useLocked(replacement)
	ended := worker.endLocked(sub)
	worker.mu.Unlock()
	if shared != nil {
		shared.mu.Unlock()
	}
	if ended {
		closeDetached(sub.remote)
	}
	return true
}

// Close ends the shared subsystem now, because the connection it belongs to is
// going away. A lease still held afterwards closes without effect.
func (shared *Shared) Close() error {
	shared.mu.Lock()
	shared.closed = true
	ending := shared.current
	// An explicit reset revokes the pool even if a document is still
	// reading. Its old transport or privileges must not be reused.
	if lease, ok := ending.(*panelLease); ok {
		lease.interrupted.Store(true)
	}
	shared.current = nil
	shared.generation = nil
	shared.leases = 0
	shared.mu.Unlock()
	if ending == nil {
		return nil
	}
	return ending.Close()
}
