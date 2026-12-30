package workbench

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"
)

// One transferVerification belongs to one request phase (queue or post-dial).
// Only the calling goroutine changes its candidates. Filesystem calls run in
// the pool, so a grant update never needs to cancel and restart their waiters.
type transferVerification struct {
	local        string
	candidates   []transferCandidate
	directPrefix int // number of grants through the pending or selected direct match
}

type transferCandidate struct {
	root     agentTransferRoot
	relative string
	direct   bool

	probe   *savedRootProbe
	owned   bool // another request's probe can delay us but never authorize us
	attempt verificationAttempt
}

type verificationAttempt uint8

const (
	initialAttempt  verificationAttempt = iota
	retainedAttempt                     // started before a relevant grant change
	retryAttempt                        // the single fresh check allowed after a retained failure
)

// Reconcile only grants that can authorize this path. Configured prefixes
// (including explicit symlinks) are ordered. Resolved aliases are alternatives.
func (v *transferVerification) reconcile(roots []agentTransferRoot) {
	var direct, aliases []transferCandidate
	for _, root := range roots {
		if rel, ok := relativeToBase(root.configured, v.local); ok {
			direct = append(direct, transferCandidate{root: root, relative: rel, direct: true})
		} else if rel, ok := relativeToBase(root.resolved, v.local); ok {
			aliases = append(aliases, transferCandidate{root: root, relative: rel})
		}
	}
	next := append(direct, aliases...)
	sameRoot := func(a, b transferCandidate) bool { return a.root == b.root }
	if slices.EqualFunc(v.candidates, next, sameRoot) {
		return
	}
	// Edits behind the current direct match only change its fallbacks.
	// Keep the entire prefix, including failures we already passed over,
	// so retrying an earlier grant cannot block the current check.
	if n := v.directPrefix; n > len(direct) || !slices.EqualFunc(v.candidates[:n], direct[:n], sameRoot) {
		v.directPrefix = 0
	}
	copy(next[:v.directPrefix], v.candidates[:v.directPrefix])
	for i := v.directPrefix; i < len(next); i++ {
		for _, old := range v.candidates[v.directPrefix:] {
			if old.root != next[i].root {
				continue
			}
			// An owned check may finish before, during or after this update.
			// Keep a success or pending work, but allow one fresh attempt if
			// the old check fails. Further edits cannot replenish that retry.
			if old.owned && old.attempt == initialAttempt {
				old.attempt = retainedAttempt
			}
			next[i] = old
			break
		}
	}
	v.candidates = next
}

// checkLocked never consumes another request's result. A failure is final
// unless this particular attempt crossed a change of candidates.
func (c *transferCandidate) checkLocked(b *agentBackend) (rootVerificationStatus, time.Time) {
	if !c.root.verifyTarget {
		return rootVerified, time.Time{}
	}
	if c.owned {
		switch status := c.probe.result(c.root.resolved); status {
		case rootInvalidated:
			// The replacement will start under the current grants.
			if c.attempt == retainedAttempt {
				c.attempt = initialAttempt
			}
		case rootFailed:
			if c.attempt != retainedAttempt {
				return rootFailed, time.Time{}
			}
			c.attempt = retryAttempt
		default:
			return status, time.Time{}
		}
	}
	var retryAt time.Time
	c.probe, c.owned, retryAt = b.acquireLocked(c.root.configured, b.rootProbeFunc())
	return rootPending, retryAt
}

// Inspect all eligible probes and subscribe to changes under the same lock.
// A pending direct grant blocks lower-priority grants. Among resolved aliases
// the first success wins, so a hung mount cannot block a healthy sibling.
func (v *transferVerification) poll(b *agentBackend, updates <-chan struct{}) (*transferCandidate, <-chan struct{}, time.Time) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	// Removal detaches probes under this same lock. If it won the race
	// after the caller read its snapshot, don't recreate the discarded work.
	select {
	case <-updates:
		return nil, updates, time.Time{}
	default:
	}
	pending := false
	var retryAt time.Time
	v.directPrefix = 0
	for i := range v.candidates {
		c := &v.candidates[i]
		status, retry := c.checkLocked(b)
		if c.direct && status != rootFailed {
			v.directPrefix = i + 1
		}
		switch status {
		case rootVerified:
			return c, nil, time.Time{}
		case rootPending:
			if c.direct {
				return nil, b.changesLocked(), retry
			}
			pending = true
			if !retry.IsZero() && (retryAt.IsZero() || retry.Before(retryAt)) {
				retryAt = retry
			}
		}
	}
	if pending {
		return nil, b.changesLocked(), retryAt
	}
	return nil, nil, time.Time{}
}

// Wait for a grant update, a filesystem completion or the earliest backoff.
// Always re-read the grants before consuming a result if both events fired.
func waitForRootChange(verifyCtx context.Context, closed, updates, changed <-chan struct{}, retryAt time.Time) {
	var retry <-chan time.Time
	if !retryAt.IsZero() {
		timer := time.NewTimer(time.Until(retryAt))
		defer timer.Stop()
		retry = timer.C
	}
	select {
	case <-changed:
	case <-retry:
	case <-updates:
	case <-verifyCtx.Done():
	case <-closed:
	}
}

func verifySavedRootContextError(parentCtx, verifyCtx context.Context) error {
	if err := parentCtx.Err(); err != nil {
		return err
	}
	if errors.Is(verifyCtx.Err(), context.DeadlineExceeded) {
		return errTransferRootVerifyTimeout
	}
	return verifyCtx.Err()
}

func (b *agentBackend) transferPath(local string, upload, recursive bool) (string, error) {
	return b.transferPathContext(context.Background(), local, upload, recursive)
}

// Post-dial validation starts with no results and a separate deadline.
func (b *agentBackend) transferPathContext(ctx context.Context, local string, upload, recursive bool) (string, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, savedRootVerifyTimeout)
	defer cancel()
	return b.transferPathLive(ctx, verifyCtx, local, upload, recursive, false)
}

// Queueing can also wait for a pending grant. Every wakeup and any retry
// reuse the original verifyCtx and the same request-owned verification.
func (b *agentBackend) transferPathLive(parentCtx, verifyCtx context.Context, local string, upload, recursive, waitPending bool) (string, error) {
	if b.transferRootError != nil {
		return "", b.transferRootError
	}
	if !filepath.IsAbs(local) {
		return "", errors.New("local_path must be absolute")
	}
	v := transferVerification{local: filepath.Clean(local)}
	var closed <-chan struct{}
	if b.transferCtx != nil {
		closed = b.transferCtx.Done()
	}
	access, updates := b.currentAccessWithUpdates()
	v.reconcile(access.roots)
	for {
		if err := verifySavedRootContextError(parentCtx, verifyCtx); err != nil {
			if errors.Is(verifyCtx.Err(), context.DeadlineExceeded) {
				for _, c := range v.candidates {
					if c.probe != nil {
						b.rootProbePool.timeout(c.probe, c.owned)
					}
				}
			}
			return "", err
		}
		select {
		case <-closed:
			return "", errAgentClosed
		case <-updates:
			latest, next := b.currentAccessWithUpdates()
			if access.writes() && !latest.writes() {
				return "", errAgentLowered
			}
			access, updates = latest, next
			v.reconcile(access.roots)
			continue
		default:
		}

		choice, changed, retryAt := v.poll(b, updates)
		if changed != nil {
			waitForRootChange(verifyCtx, closed, updates, changed, retryAt)
			continue
		}

		var resolved string
		var err error
		if choice == nil {
			err = errOutsideTransferRoots
		} else {
			resolved, err = resolveUnderRoot(choice.root, choice.relative, upload, recursive)
		}
		// Never commit a decision from a snapshot replaced while processing
		// completion, even if the probe and update became ready together.
		select {
		case <-updates:
			continue
		default:
		}
		if err != nil && waitPending {
			waited, waitErr := b.waitPendingTransferRoot(parentCtx, verifyCtx, local)
			if waitErr != nil {
				return "", waitErr
			}
			waitPending = false
			if waited || !slices.Equal(access.roots, b.currentAccess().roots) {
				continue
			}
		}
		return resolved, err
	}
}
