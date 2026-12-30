package workbench

import (
	"context"
	"slices"
	"sync"
	"time"
)

const savedRootRestoreWait = 250 * time.Millisecond

const (
	savedRootVerifyTimeout  = 3 * time.Second
	savedRootProbeRetryBase = 10 * time.Second
	savedRootProbeRetryMax  = 30 * time.Minute
	maxRootProbesPerPath    = 6
	maxOrphanedRootProbes   = 32
	maxTotalRootProbes      = 64
)

// rootProbePool owns the lifetime of filesystem calls, even when the request
// that started one has returned. Both background checks and transfers reserve
// a lease until the syscall returns. Never take accessMu while holding rootProbeMu.
type rootProbePool struct {
	rootProbeMu        sync.Mutex                 // leaf lock; lock order is accessMu -> rootProbeMu
	rootProbes         map[string]*savedRootProbe // deduplicates hung transfer-time root checks
	rootProbesActive   int                        // running transfer probe goroutines, including superseded ones
	rootProbesTotal    int                        // all running probe goroutines (transfer + background) across all paths
	rootProbesByPath   map[string]int             // all running probe goroutines (transfer + background) per path
	rootProbesOrphaned int                        // running probe goroutines already superseded or discarded
	rootProbeChanged   chan struct{}              // completion, eviction or newly available capacity
}

type rootProbeLease struct {
	path     string
	orphaned bool
	released bool
}

// Both probe paths use the same filesystem operation. Tests substitute
// controlled probes to exercise outages and completion orderings.
func (b *agentBackend) rootProbeFunc() func(string) (agentTransferRoot, error) {
	if b.probeSavedRoot != nil {
		return b.probeSavedRoot
	}
	return validateTransferRoot
}

type savedRootProbe struct {
	done       chan struct{}
	evicted    chan struct{} // closed if superseded by backoff or cleared by recovery/removal
	lease      *rootProbeLease
	startedAt  time.Time
	retryDelay time.Duration
	retryAfter time.Time
	root       agentTransferRoot
	err        error

	// Protected by rootProbeMu.
	stale       bool // a waiter reached its deadline
	bgCompleted bool // a background check that started no earlier than this probe finished
}

type rootVerificationStatus uint8

const (
	rootPending rootVerificationStatus = iota
	rootVerified
	rootFailed
	rootInvalidated
)

// Eviction invalidates a result even if the superseded syscall returned
// in the meantime. Completion publishes an immutable root and error.
func (p *savedRootProbe) result(target string) rootVerificationStatus {
	select {
	case <-p.evicted:
		return rootInvalidated
	default:
	}
	select {
	case <-p.done:
		if p.err == nil && p.root.resolved == target {
			return rootVerified
		}
		return rootFailed
	default:
		return rootPending
	}
}

func (b *rootProbePool) changesLocked() <-chan struct{} {
	if b.rootProbeChanged == nil {
		b.rootProbeChanged = make(chan struct{})
	}
	return b.rootProbeChanged
}

func (b *rootProbePool) markRootProbeOrphanedLocked(lease *rootProbeLease) {
	if lease == nil || lease.orphaned || lease.released {
		return
	}
	lease.orphaned = true
	b.rootProbesOrphaned++
}

func (b *rootProbePool) notifyLocked() {
	if b.rootProbeChanged != nil {
		close(b.rootProbeChanged)
		b.rootProbeChanged = nil
	}
}

func (b *rootProbePool) hasCapacityLocked(path string) bool {
	return b.rootProbesTotal < maxTotalRootProbes && b.rootProbesByPath[path] < maxRootProbesPerPath
}

// Background and transfer probes share the same capacity. Superseding or
// revoking a probe detaches its result but does not release its lease.
func (b *rootProbePool) reserveLocked(path string) *rootProbeLease {
	if b.rootProbesByPath == nil {
		b.rootProbesByPath = make(map[string]int)
	}
	b.rootProbesTotal++
	b.rootProbesByPath[path]++
	return &rootProbeLease{path: path}
}

func (b *rootProbePool) releaseRootProbeLeaseLocked(lease *rootProbeLease) {
	lease.released = true
	b.rootProbesTotal--
	b.rootProbesByPath[lease.path]--
	if b.rootProbesByPath[lease.path] == 0 {
		delete(b.rootProbesByPath, lease.path)
	}
	if lease.orphaned {
		b.rootProbesOrphaned--
	}
	b.notifyLocked()
}

func (b *rootProbePool) canSupersedeRootProbeLocked(lease *rootProbeLease) bool {
	return b.hasCapacityLocked(lease.path) && b.rootProbesOrphaned < maxOrphanedRootProbes
}

func (b *rootProbePool) supersedeBackgroundProbe(lease *rootProbeLease) bool {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	if lease.released || !b.canSupersedeRootProbeLocked(lease) {
		return false
	}
	b.markRootProbeOrphanedLocked(lease)
	return true
}

func (b *rootProbePool) acquireBackgroundProbeLease(path string, alreadyOrphaned bool) *rootProbeLease {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	if !b.hasCapacityLocked(path) {
		return nil
	}
	// A new path can use a free slot even at the orphan limit. A replacement
	// just charged for its predecessor may use the last orphan slot.
	if b.rootProbesByPath[path] != 0 && (b.rootProbesOrphaned > maxOrphanedRootProbes ||
		(!alreadyOrphaned && b.rootProbesOrphaned == maxOrphanedRootProbes)) {
		return nil
	}
	return b.reserveLocked(path)
}

func (b *rootProbePool) finishBackgroundProbe(lease *rootProbeLease, path string, completedFrom time.Time) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	b.releaseRootProbeLeaseLocked(lease)
	existing := b.rootProbes[path]
	if lease.orphaned || existing == nil || existing.startedAt.After(completedFrom) {
		return
	}
	if (existing.stale || time.Since(existing.startedAt) >= savedRootVerifyTimeout) && b.canSupersedeRootProbeLocked(existing.lease) {
		b.evictRootProbeLocked(path, existing)
		return
	}
	// A faster recheck must not restart a transfer's own validation. Remember
	// the completion so a later timeout can still bypass the retry backoff.
	existing.bgCompleted = true
}

// A waiter with a shorter deadline must not evict another request's healthy
// probe. A probe older than the full verification budget can also be recovered
// after its initiator was canceled.
func (b *rootProbePool) timeout(probe *savedRootProbe, owned bool) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	path := probe.lease.path
	if b.rootProbes[path] != probe || (!owned && time.Since(probe.startedAt) < savedRootVerifyTimeout) {
		return
	}
	probe.stale = true
	if probe.bgCompleted && b.canSupersedeRootProbeLocked(probe.lease) {
		b.evictRootProbeLocked(path, probe)
	}
}

func (b *rootProbePool) evictRootProbeLocked(path string, probe *savedRootProbe) {
	b.markRootProbeOrphanedLocked(probe.lease)
	delete(b.rootProbes, path)
	close(probe.evicted)
	b.notifyLocked()
}

// acquireLocked starts a transfer's own verification or reports what blocks
// it. Only the initiator can use the result. Other requests wait for a pool
// change or the retry time and then acquire their own probe.
func (b *rootProbePool) acquireLocked(path string, probeFn func(string) (agentTransferRoot, error)) (*savedRootProbe, bool, time.Time) {
	now := time.Now()
	retryDelay := savedRootProbeRetryBase
	if existing := b.rootProbes[path]; existing != nil {
		if now.Before(existing.retryAfter) {
			return existing, false, existing.retryAfter
		}
		if !b.canSupersedeRootProbeLocked(existing.lease) {
			return existing, false, time.Time{}
		}
		b.evictRootProbeLocked(path, existing)
		retryDelay = min(existing.retryDelay*3, savedRootProbeRetryMax)
	} else if !b.hasCapacityLocked(path) || (b.rootProbesByPath[path] > 0 && b.rootProbesOrphaned > maxOrphanedRootProbes) {
		return nil, false, time.Time{}
	}
	if b.rootProbes == nil {
		b.rootProbes = make(map[string]*savedRootProbe)
	}
	probe := &savedRootProbe{
		done:       make(chan struct{}),
		evicted:    make(chan struct{}),
		lease:      b.reserveLocked(path),
		startedAt:  now,
		retryDelay: retryDelay,
		retryAfter: now.Add(retryDelay),
	}
	b.rootProbes[path] = probe
	b.rootProbesActive++
	go func() {
		root, err := probeFn(path)
		b.rootProbeMu.Lock()
		defer b.rootProbeMu.Unlock()
		probe.root, probe.err = root, err
		b.rootProbesActive--
		if b.rootProbes[path] == probe {
			delete(b.rootProbes, path)
		}
		close(probe.done)
		b.releaseRootProbeLeaseLocked(probe.lease)
	}()
	return probe, true, time.Time{}
}

// The background queue follows the settings under accessMu. A check may
// publish results only while it still represents the same grant.
type savedRootCheck struct {
	path            string
	done            chan struct{} // closed after publishing or discarding the result
	lease           *rootProbeLease
	startedAt       time.Time
	retryDelay      time.Duration
	retryAfter      time.Time
	alreadyOrphaned bool // replacement check whose prior probe was already counted as orphaned
	again           bool // coalesce concurrent refreshes into one follow-up
}

// Drop queued work from the previous settings. Running checks for retained
// paths stay current. Removing a grant detaches both kinds of work together,
// without giving their slots back until the filesystem operations return.
func (b *agentBackend) reconcileSavedRootChecksLocked(previous map[string]agentTransferRoot, retained map[string]bool) {
	for _, check := range b.savedRootQueue {
		close(check.done)
	}
	b.savedRootQueue = nil
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	for path, check := range b.savedRootChecks {
		check.again = false
		if !retained[path] {
			delete(b.savedRootChecks, path)
			b.markRootProbeOrphanedLocked(check.lease)
		}
	}
	for path := range previous {
		if probe := b.rootProbes[path]; !retained[path] && probe != nil {
			b.evictRootProbeLocked(path, probe)
		}
	}
}

type savedRootCheckFilter uint8

const (
	savedRootsAll savedRootCheckFilter = iota
	savedRootsInactive
	savedRootsPinned
	savedRootsUnpinned
)

func (b *agentBackend) checkSavedRoots(filter savedRootCheckFilter) {
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	b.checkSavedRootsLocked(filter)
}

// probeRetainedSavedRoots verifies previously pinned directories on restore
// with a short bounded wait so healthy and offline local paths settle before
// Ready without letting a hung mount delay startup. It probes only paths
// already in savedRootPins so Ready.SavedRoots cannot change before handshake.
func (b *agentBackend) probeRetainedSavedRoots(ctx context.Context) {
	b.accessMu.Lock()
	checks := b.checkSavedRootsLocked(savedRootsPinned)
	b.accessMu.Unlock()
	if len(checks) == 0 {
		return
	}
	wait := b.restoreProbeWait
	if wait <= 0 {
		wait = savedRootRestoreWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for _, check := range checks {
		select {
		case <-check.done:
		case <-ctx.Done():
			return
		case <-b.transferCtx.Done():
			return
		case <-timer.C:
			return
		}
	}
}

func (b *agentBackend) checkSavedRootsLocked(filter savedRootCheckFilter) []*savedRootCheck {
	if b.savedRoots == nil || b.transferCtx.Err() != nil {
		return nil
	}
	now := time.Now()
	superseded := false
	var checks []*savedRootCheck
	for _, root := range b.savedDirs {
		switch filter {
		case savedRootsInactive:
			if root.resolved != "" {
				continue
			}
		case savedRootsPinned:
			if b.savedRootPins[root.configured] == "" {
				continue
			}
		case savedRootsUnpinned:
			if _, pinned := b.savedRootPins[root.configured]; pinned {
				continue
			}
		}
		if check := b.savedRootChecks[root.configured]; check != nil {
			if !check.retryAfter.IsZero() && !now.Before(check.retryAfter) && b.supersedeBackgroundProbe(check.lease) {
				delete(b.savedRootChecks, root.configured)
				nextDelay := min(check.retryDelay*3, savedRootProbeRetryMax)
				if next := b.queueSavedRootWithDelayLocked(root.configured, nextDelay, true); next != nil {
					checks = append(checks, next)
				}
				superseded = true
				continue
			}
			check.again = true
			checks = append(checks, check)
			continue
		}
		if check := b.queueSavedRootLocked(root.configured); check != nil {
			checks = append(checks, check)
		}
	}
	b.startSavedRootChecksLocked()
	if superseded {
		b.notifySavedRootWaitersLocked()
	}
	return checks
}

func (b *agentBackend) scheduledSavedRootLocked(path string) *savedRootCheck {
	if check := b.savedRootChecks[path]; check != nil {
		return check
	}
	for _, check := range b.savedRootQueue {
		if check.path == path {
			return check
		}
	}
	return nil
}

func (b *agentBackend) queueSavedRootLocked(path string) *savedRootCheck {
	return b.queueSavedRootWithDelayLocked(path, savedRootProbeRetryBase, false)
}

func (b *agentBackend) queueSavedRootWithDelayLocked(path string, retryDelay time.Duration, alreadyOrphaned bool) *savedRootCheck {
	if target, bound := b.savedRootPins[path]; bound && target == "" {
		return nil // first grant could not establish a target
	}
	if check := b.scheduledSavedRootLocked(path); check != nil {
		return check
	}
	if retryDelay <= 0 {
		retryDelay = savedRootProbeRetryBase
	}
	check := &savedRootCheck{
		path:            path,
		done:            make(chan struct{}),
		retryDelay:      retryDelay,
		alreadyOrphaned: alreadyOrphaned,
	}
	b.savedRootQueue = append(b.savedRootQueue, check)
	return check
}

// Bound concurrent probes for the current settings without letting already-
// removed or superseded hung mounts starve replacements or grow without bound.
// At most one active probe is tracked per path.
func (b *agentBackend) startSavedRootChecksLocked() {
	if b.savedRootChecks == nil {
		b.savedRootChecks = make(map[string]*savedRootCheck)
	}
	for len(b.savedRootQueue) > 0 && len(b.savedRootChecks) < maxAgentTransferRoots {
		i := slices.IndexFunc(b.savedRootQueue, func(check *savedRootCheck) bool {
			_, pinned := b.savedRootPins[check.path]
			return !pinned
		})
		i = max(i, 0) // FIFO when every remaining path already has a pin
		check := b.savedRootQueue[i]
		b.savedRootQueue = slices.Delete(b.savedRootQueue, i, i+1)
		lease := b.acquireBackgroundProbeLease(check.path, check.alreadyOrphaned)
		if lease == nil {
			close(check.done)
			continue
		}
		now := time.Now()
		if check.retryDelay <= 0 {
			check.retryDelay = savedRootProbeRetryBase
		}
		check.lease = lease
		check.startedAt = now
		check.retryAfter = now.Add(check.retryDelay)
		b.savedRootChecks[check.path] = check
		b.savedRootChecksActive++
		go b.runSavedRootCheck(check)
	}
}

func (b *agentBackend) runSavedRootCheck(check *savedRootCheck) {
	probe := b.rootProbeFunc()
	root, err := probe(check.path)
	b.finishBackgroundProbe(check.lease, check.path, check.startedAt)
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	defer close(check.done)
	b.savedRootChecksActive--
	// Identity, not the path alone, determines whether this check is still
	// authoritative after supersession or a removal followed by re-grant.
	current := b.savedRootChecks[check.path] == check
	if current {
		delete(b.savedRootChecks, check.path)
	}
	if b.transferCtx.Err() != nil {
		return
	}
	if current {
		if err != nil {
			root = agentTransferRoot{configured: check.path}
		}
		b.applySavedRootLocked(root, err == nil)
		if check.again {
			b.queueSavedRootLocked(check.path)
		}
	}
	b.startSavedRootChecksLocked()
}
