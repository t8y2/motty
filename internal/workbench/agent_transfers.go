package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

const maxAgentTransfers = 32
const maxActiveAgentTransfers = 4
const (
	savedRootVerifyTimeout  = 3 * time.Second
	savedRootProbeRetryBase = 10 * time.Second
	savedRootProbeRetryMax  = 30 * time.Minute
	maxRootProbesPerPath    = 6
	maxOrphanedRootProbes   = 32
	maxTotalRootProbes      = 64
)

var errAgentNoTransferOwner = errors.New("a file transfer needs an MCP client session that can check it later")
var errTransferRootVerifyTimeout = errors.New("transfer directory verification timed out before the transfer started")
var errTransferRootsChanged = errors.New("transfer roots changed")

var _ gate.FileTransfers = (*agentBackend)(nil)

type agentTransfer struct {
	protocol hostProtocol
	mu       sync.Mutex
	owner    string
	value    gate.Transfer
	worker   *sftpclient.Worker
	cancel   context.CancelFunc
	done     bool
	finished time.Time
}

// workingLocked reports whether the transfer can still touch its paths, which is
// what the overlap check and the active count ask. A terminal state answers that
// on its own, and it is published before done is set: the finishing goroutine
// writes the terminal state, then records the audit, and only then marks done. A
// caller that has already been told "completed" must not be told that the same
// path is still busy, so done alone cannot decide this.
func (task *agentTransfer) workingLocked() bool {
	if task.done {
		return false
	}
	switch task.value.State {
	case "completed", "failed", "canceled":
		return false
	}
	return true
}

type agentTransferRoot struct {
	// configured is absolute on this computer. The setting keeps the user's
	// original spelling separately; validation expands a leading ~ before this
	// runtime value is published.
	configured   string
	resolved     string
	verifyTarget bool // supervised saved roots can go offline or be retargeted
	retargeted   bool // confirmed pointing at a target other than its pinned one
}

// Keep the backend and CLI error text stable. The settings form can render
// these two application-defined validation reasons in its selected language.
type transferRootProblem string

const (
	transferRootNotAbsolute  transferRootProblem = "transfer root must be absolute"
	transferRootNotDirectory transferRootProblem = "transfer root is not a directory"
)

type transferRootValidationError struct {
	reason transferRootProblem
	path   string
}

func (err *transferRootValidationError) Error() string {
	return fmt.Sprintf("%s: %s", err.reason, err.path)
}

// expandTransferRoot gives settings and the running services the same local
// path, without changing the spelling stored in the settings database.
func expandTransferRoot(root string) (string, error) {
	if root == "~" || strings.HasPrefix(root, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(root, `~\`)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve transfer root %s: %w", root, err)
		}
		root = filepath.Join(home, root[1:])
	}
	if !filepath.IsAbs(root) {
		return "", &transferRootValidationError{reason: transferRootNotAbsolute, path: root}
	}
	return root, nil
}

func validateTransferRoots(roots []string) ([]agentTransferRoot, error) {
	validated := make([]agentTransferRoot, 0, len(roots))
	for _, directory := range roots {
		root, err := validateTransferRoot(directory)
		if err != nil {
			return nil, err
		}
		validated = append(validated, root)
	}
	return validated, nil
}

func validateTransferRoot(directory string) (agentTransferRoot, error) {
	root, err := expandTransferRoot(directory)
	if err != nil {
		return agentTransferRoot{}, err
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return agentTransferRoot{}, fmt.Errorf("resolve transfer root %s: %w", root, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return agentTransferRoot{}, err
	}
	if !info.IsDir() {
		return agentTransferRoot{}, &transferRootValidationError{reason: transferRootNotDirectory, path: root}
	}
	return agentTransferRoot{configured: filepath.Clean(root), resolved: filepath.Clean(resolved)}, nil
}

type rootProbeLease struct {
	path     string
	orphaned bool
	released bool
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

func (b *agentBackend) probeSlotFreedLocked() <-chan struct{} {
	if b.rootProbeFreed == nil {
		b.rootProbeFreed = make(chan struct{})
	}
	return b.rootProbeFreed
}

func (b *agentBackend) markRootProbeOrphanedLocked(lease *rootProbeLease) {
	if lease == nil || lease.orphaned || lease.released {
		return
	}
	lease.orphaned = true
	b.rootProbesOrphaned++
}

func (b *agentBackend) markRootProbeOrphaned(lease *rootProbeLease) {
	b.rootProbeMu.Lock()
	b.markRootProbeOrphanedLocked(lease)
	b.rootProbeMu.Unlock()
}

func (b *agentBackend) releaseRootProbeLeaseLocked(lease *rootProbeLease) {
	if lease == nil || lease.released {
		return
	}
	lease.released = true
	b.rootProbesTotal--
	if b.rootProbesByPath[lease.path] <= 1 {
		delete(b.rootProbesByPath, lease.path)
	} else {
		b.rootProbesByPath[lease.path]--
	}
	if lease.orphaned {
		b.rootProbesOrphaned--
	}
	if b.rootProbeFreed != nil {
		close(b.rootProbeFreed)
		b.rootProbeFreed = nil
	}
}

func (b *agentBackend) canSupersedeRootProbeLocked(path string, old *rootProbeLease) bool {
	if b.rootProbesTotal >= maxTotalRootProbes || b.rootProbesByPath[path] >= maxRootProbesPerPath {
		return false
	}
	extra := 0
	if old != nil && !old.orphaned && !old.released {
		extra = 1
	}
	return b.rootProbesOrphaned+extra <= maxOrphanedRootProbes
}

func (b *agentBackend) canSupersedeRootProbe(path string, old *rootProbeLease) bool {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	return b.canSupersedeRootProbeLocked(path, old)
}

func (b *agentBackend) acquireBackgroundProbeLease(path string, alreadyOrphaned bool) (*rootProbeLease, bool) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	if b.rootProbesTotal >= maxTotalRootProbes {
		return nil, false
	}
	inFlight := b.rootProbesByPath[path]
	if inFlight > 0 {
		if inFlight >= maxRootProbesPerPath {
			return nil, false
		}
		if alreadyOrphaned {
			if b.rootProbesOrphaned > maxOrphanedRootProbes {
				return nil, false
			}
		} else if b.rootProbesOrphaned >= maxOrphanedRootProbes {
			return nil, false
		}
	}
	if b.rootProbesByPath == nil {
		b.rootProbesByPath = make(map[string]int)
	}
	b.rootProbesTotal++
	b.rootProbesByPath[path]++
	return &rootProbeLease{path: path}, true
}

func (b *agentBackend) finishBackgroundProbe(lease *rootProbeLease, path string, completedFrom time.Time) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	b.releaseRootProbeLeaseLocked(lease)
	existing := b.rootProbes[path]
	if completedFrom.IsZero() || existing == nil || existing.startedAt.After(completedFrom) {
		return
	}
	if (existing.stale || time.Since(existing.startedAt) >= savedRootVerifyTimeout) && b.canSupersedeRootProbeLocked(path, existing.lease) {
		b.evictRootProbeLocked(path, existing)
		return
	}
	// A faster recheck must not restart a transfer's own validation. Remember
	// the completion so a later timeout can still bypass the retry backoff.
	existing.bgCompleted = true
}

func (b *agentBackend) markRootProbeStale(path string, probe *savedRootProbe) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	probe.stale = true
	if probe.bgCompleted && b.rootProbes[path] == probe && b.canSupersedeRootProbeLocked(path, probe.lease) {
		b.evictRootProbeLocked(path, probe)
	}
}

func (b *agentBackend) evictRootProbeLocked(path string, probe *savedRootProbe) {
	b.markRootProbeOrphanedLocked(probe.lease)
	delete(b.rootProbes, path)
	close(probe.evicted)
}

func (b *agentBackend) clearRootProbe(path string) {
	b.rootProbeMu.Lock()
	if existing := b.rootProbes[path]; existing != nil {
		b.evictRootProbeLocked(path, existing)
	}
	b.rootProbeMu.Unlock()
}

func (b *agentBackend) acquireRootProbe(path string) (*savedRootProbe, bool, time.Time, <-chan struct{}) {
	b.rootProbeMu.Lock()
	defer b.rootProbeMu.Unlock()
	now := time.Now()
	retryDelay := savedRootProbeRetryBase
	if existing := b.rootProbes[path]; existing != nil {
		if now.Before(existing.retryAfter) {
			return existing, false, existing.retryAfter, nil
		}
		if !b.canSupersedeRootProbeLocked(path, existing.lease) {
			return existing, false, time.Time{}, b.probeSlotFreedLocked()
		}
		b.evictRootProbeLocked(path, existing)
		retryDelay = min(existing.retryDelay*3, savedRootProbeRetryMax)
	} else if inFlight := b.rootProbesByPath[path]; b.rootProbesTotal >= maxTotalRootProbes || inFlight >= maxRootProbesPerPath || (inFlight > 0 && b.rootProbesOrphaned > maxOrphanedRootProbes) {
		return nil, false, time.Time{}, b.probeSlotFreedLocked()
	}
	if b.rootProbes == nil {
		b.rootProbes = make(map[string]*savedRootProbe)
	}
	if b.rootProbesByPath == nil {
		b.rootProbesByPath = make(map[string]int)
	}
	lease := &rootProbeLease{path: path}
	b.rootProbesTotal++
	b.rootProbesByPath[path]++
	probe := &savedRootProbe{
		done:       make(chan struct{}),
		evicted:    make(chan struct{}),
		lease:      lease,
		startedAt:  now,
		retryDelay: retryDelay,
		retryAfter: now.Add(retryDelay),
	}
	b.rootProbes[path] = probe
	b.rootProbesActive++
	probeFn := b.probeSavedRoot
	if probeFn == nil {
		probeFn = validateTransferRoot
	}
	go func() {
		root, err := probeFn(path)
		probe.root, probe.err = root, err
		b.rootProbeMu.Lock()
		b.rootProbesActive--
		b.releaseRootProbeLeaseLocked(lease)
		if b.rootProbes[path] == probe {
			delete(b.rootProbes, path)
		}
		b.rootProbeMu.Unlock()
		close(probe.done)
	}()
	return probe, true, time.Time{}, nil
}

func verifySavedRootContextError(parentCtx, verifyCtx context.Context) error {
	if parentCtx.Err() != nil {
		return parentCtx.Err()
	}
	if err := verifyCtx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return errTransferRootVerifyTimeout
		}
		return err
	}
	return nil
}

type rootBinding struct {
	configured string
	resolved   string
}

type requestRootProbes struct {
	mu     sync.Mutex
	probes map[rootBinding]*savedRootProbe
}

func (r *requestRootProbes) get(root agentTransferRoot) *savedRootProbe {
	if r == nil {
		return nil
	}
	key := rootBinding{configured: root.configured, resolved: root.resolved}
	r.mu.Lock()
	probe := r.probes[key]
	r.mu.Unlock()
	if probe == nil {
		return nil
	}
	select {
	case <-probe.evicted:
		r.delete(root, probe)
		return nil
	default:
		return probe
	}
}

func (r *requestRootProbes) set(root agentTransferRoot, probe *savedRootProbe) {
	if r == nil || probe == nil {
		return
	}
	key := rootBinding{configured: root.configured, resolved: root.resolved}
	r.mu.Lock()
	if r.probes == nil {
		r.probes = make(map[rootBinding]*savedRootProbe)
	}
	r.probes[key] = probe
	r.mu.Unlock()
}

func (r *requestRootProbes) delete(root agentTransferRoot, probe *savedRootProbe) {
	if r == nil {
		return
	}
	key := rootBinding{configured: root.configured, resolved: root.resolved}
	r.mu.Lock()
	if r.probes[key] == probe {
		delete(r.probes, key)
	}
	r.mu.Unlock()
}

func (r *requestRootProbes) retain(roots []agentTransferRoot) {
	if r == nil {
		return
	}
	keep := make(map[rootBinding]bool, len(roots))
	for _, root := range roots {
		keep[rootBinding{configured: root.configured, resolved: root.resolved}] = true
	}
	r.mu.Lock()
	for key := range r.probes {
		if !keep[key] {
			delete(r.probes, key)
		}
	}
	r.mu.Unlock()
}

type transferGrantWatch struct {
	updates <-chan struct{}
	changed func(*agentAccess) bool
	owned   *requestRootProbes
}

func (b *agentBackend) currentAccessWithUpdates() (*agentAccess, <-chan struct{}) {
	b.accessMu.Lock()
	if b.savedRootUpdates == nil {
		b.savedRootUpdates = make(chan struct{})
	}
	access, updates := b.currentAccess(), b.savedRootUpdates
	b.accessMu.Unlock()
	return access, updates
}

func relevantTransferRoots(roots []agentTransferRoot, local string) []agentTransferRoot {
	var relevant []agentTransferRoot
	for _, root := range roots {
		if _, ok := root.relativePath(local); ok {
			relevant = append(relevant, root)
		}
	}
	return relevant
}

func configuredPrefixUpTo(roots []agentTransferRoot, local string, target agentTransferRoot) []agentTransferRoot {
	var out []agentTransferRoot
	for _, root := range roots {
		if _, ok := relativeToBase(root.configured, local); ok {
			out = append(out, root)
			if root == target {
				break
			}
		}
	}
	return out
}

// verifySavedRoot confirms that allowed.configured still resolves to
// allowed.resolved within verifyCtx. Reusing an already-running probe avoids
// leaking goroutines on a hung mount, while capped exponential backoff and
// eviction on background recovery allow transfers to recover if an earlier
// syscall remains wedged after a mount returns without letting blocked
// goroutines grow without bound. Requiring a probe started by this call
// prevents trusting a target read before a recent retargeting. When watch is
// set, relevant grant updates wake the wait so the caller can re-read the
// latest snapshot within the same verifyCtx deadline.
func (b *agentBackend) verifySavedRoot(parentCtx, verifyCtx context.Context, allowed agentTransferRoot, watch transferGrantWatch) (bool, error) {
	var closed <-chan struct{}
	if b.transferCtx != nil {
		closed = b.transferCtx.Done()
	}
	for {
		if err := verifySavedRootContextError(parentCtx, verifyCtx); err != nil {
			return false, err
		}
		if b.transferCtx != nil && b.transferCtx.Err() != nil {
			return false, errAgentClosed
		}
		if watch.updates != nil {
			select {
			case <-watch.updates:
				latest, nextUpdates := b.currentAccessWithUpdates()
				watch.updates = nextUpdates
				if watch.changed != nil && watch.changed(latest) {
					return false, errTransferRootsChanged
				}
			default:
			}
		}
		var (
			probe     *savedRootProbe
			fresh     bool
			retryAt   time.Time
			slotFreed <-chan struct{}
		)
		if probe = watch.owned.get(allowed); probe != nil {
			fresh = true
		} else {
			probe, fresh, retryAt, slotFreed = b.acquireRootProbe(allowed.configured)
			if fresh && probe != nil {
				watch.owned.set(allowed, probe)
			}
		}
		var probeDone, probeEvicted <-chan struct{}
		if probe != nil {
			probeDone, probeEvicted = probe.done, probe.evicted
		}
		var retryCh <-chan time.Time
		var retryTimer *time.Timer
		if !fresh && !retryAt.IsZero() {
			wait := time.Until(retryAt)
			if wait <= 0 {
				continue
			}
			retryTimer = time.NewTimer(wait)
			retryCh = retryTimer.C
		}
	waitProbe:
		for {
			select {
			case <-probeDone:
				if retryTimer != nil {
					retryTimer.Stop()
				}
				if !fresh {
					break waitProbe
				}
				watch.owned.delete(allowed, probe)
				return probe.err == nil && probe.root.resolved == allowed.resolved, nil
			case <-probeEvicted:
				if retryTimer != nil {
					retryTimer.Stop()
				}
				if fresh {
					watch.owned.delete(allowed, probe)
				}
				break waitProbe
			case <-slotFreed:
				if retryTimer != nil {
					retryTimer.Stop()
				}
				break waitProbe
			case <-retryCh:
				break waitProbe
			case <-watch.updates:
				latest, nextUpdates := b.currentAccessWithUpdates()
				watch.updates = nextUpdates
				if watch.changed != nil && watch.changed(latest) {
					if retryTimer != nil {
						retryTimer.Stop()
					}
					return false, errTransferRootsChanged
				}
			case <-verifyCtx.Done():
				if retryTimer != nil {
					retryTimer.Stop()
				}
				if probe != nil && errors.Is(verifyCtx.Err(), context.DeadlineExceeded) && (fresh || time.Since(probe.startedAt) >= savedRootVerifyTimeout) {
					b.markRootProbeStale(allowed.configured, probe)
				}
				return false, verifySavedRootContextError(parentCtx, verifyCtx)
			case <-closed:
				if retryTimer != nil {
					retryTimer.Stop()
				}
				return false, errAgentClosed
			}
		}
	}
}

func (b *agentBackend) transferPath(local string, upload, recursive bool) (string, error) {
	return b.transferPathContext(context.Background(), local, upload, recursive)
}

func (b *agentBackend) transferPathContext(ctx context.Context, local string, upload, recursive bool) (string, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, savedRootVerifyTimeout)
	defer cancel()
	resolved, _, err := b.transferPathLive(ctx, verifyCtx, local, upload, recursive)
	return resolved, err
}

func (b *agentBackend) transferPathLive(parentCtx, verifyCtx context.Context, local string, upload, recursive bool) (string, *agentAccess, error) {
	if b.transferRootError != nil {
		return "", b.currentAccess(), b.transferRootError
	}
	owned := &requestRootProbes{}
	wasWritable := false
	for {
		access, updates := b.currentAccessWithUpdates()
		owned.retain(access.roots)
		if access.writes() {
			wasWritable = true
		} else if wasWritable {
			return "", access, errAgentLowered
		}
		resolved, err := b.resolveTransferPathContext(parentCtx, verifyCtx, access, updates, owned, local, upload, recursive)
		if !errors.Is(err, errTransferRootsChanged) {
			return resolved, access, err
		}
	}
}

func relativeToBase(base, local string) (string, bool) {
	if base == "" {
		return "", false
	}
	rel, err := filepath.Rel(base, local)
	if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
		return "", false
	}
	return rel, true
}

// relativePath only matches names. resolveTransferPath checks the target
// and each path component before allowing a transfer.
func (root agentTransferRoot) relativePath(local string) (string, bool) {
	if rel, ok := relativeToBase(root.configured, local); ok {
		return rel, true
	}
	return relativeToBase(root.resolved, local)
}

// waitPendingTransferRoot waits within verifyCtx for an already-scheduled probe
// that could authorize local, using the same two-pass precedence as path
// resolution: direct configured prefixes in settings order take precedence over
// resolved-only alias matches, while any active root in the same pass ends the
// wait immediately.
func (b *agentBackend) waitPendingTransferRoot(parentCtx, verifyCtx context.Context, local string) (bool, error) {
	if !filepath.IsAbs(local) {
		return false, nil
	}
	local = filepath.Clean(local)
	waited := make(map[*savedRootCheck]bool)
	waitedAny := false
	var closed <-chan struct{}
	if b.transferCtx != nil {
		closed = b.transferCtx.Done()
	}
	for {
		b.accessMu.Lock()
		var pending *savedRootCheck
		updates := b.savedRootUpdates
		if b.currentAccess().writes() {
			// Pass 1: direct configured prefixes in settings order.
			directHandled := false
			for _, root := range b.commandRoots {
				if _, ok := relativeToBase(root.configured, local); ok {
					directHandled = true
					break
				}
			}
			if !directHandled {
				for _, root := range b.savedDirs {
					if _, ok := relativeToBase(root.configured, local); !ok {
						continue
					}
					if root.resolved != "" {
						directHandled = true
						break
					}
					if check := b.scheduledSavedRootLocked(root.configured); check != nil && !waited[check] {
						pending = check
						directHandled = true
						break
					}
				}
			}
			// Pass 2: resolved-only matches (only when no direct prefix applies).
			if !directHandled {
				resolvedActive := false
				for _, root := range b.commandRoots {
					if _, ok := relativeToBase(root.resolved, local); ok {
						resolvedActive = true
						break
					}
				}
				if !resolvedActive {
					for _, root := range b.savedDirs {
						if root.resolved != "" {
							if _, ok := relativeToBase(root.resolved, local); ok {
								pending = nil
								break
							}
							continue
						}
						if pending != nil {
							continue
						}
						if pin := b.savedRootPins[root.configured]; pin != "" {
							if _, ok := relativeToBase(pin, local); ok {
								if check := b.scheduledSavedRootLocked(root.configured); check != nil && !waited[check] {
									pending = check
								}
							}
						}
					}
				}
			}
		}
		b.accessMu.Unlock()
		if pending == nil {
			return waitedAny, nil
		}
		waitedAny = true
		select {
		case <-pending.done:
			waited[pending] = true
		case <-updates:
		case <-verifyCtx.Done():
			if parentCtx.Err() != nil {
				return true, parentCtx.Err()
			}
			if errors.Is(verifyCtx.Err(), context.DeadlineExceeded) {
				return true, errTransferRootVerifyTimeout
			}
			return true, verifyCtx.Err()
		case <-closed:
			return true, errAgentClosed
		}
	}
}

func resolveUnderRoot(allowed agentTransferRoot, relative string, upload, recursive bool) (string, error) {
	root := allowed.resolved
	local := filepath.Join(root, relative)
	current := root
	parts := []string{""}
	if relative != "." {
		parts = append(parts, strings.Split(relative, string(filepath.Separator))...)
	}
	var info os.FileInfo
	var err error
	for _, part := range parts {
		current = filepath.Join(current, part)
		info, err = os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) && !upload && current != root {
			return local, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("local symbolic links are refused: %s", current)
		}
		if current != local && !info.IsDir() {
			return "", fmt.Errorf("local parent is not a directory: %s", current)
		}
	}
	if upload && !info.Mode().IsRegular() && (!recursive || !info.IsDir()) {
		return "", errors.New("upload source must be a regular file, or a directory with recursive=true")
	}
	return local, nil
}

func resolveTransferPath(roots []agentTransferRoot, local string, upload, recursive bool) (string, error) {
	if !filepath.IsAbs(local) {
		return "", errors.New("local_path must be absolute")
	}
	local = filepath.Clean(local)
	checked := make([]bool, len(roots))
	for i, allowed := range roots {
		relative, ok := relativeToBase(allowed.configured, local)
		if !ok {
			continue
		}
		checked[i] = true
		if allowed.verifyTarget {
			current, err := validateTransferRoot(allowed.configured)
			if err != nil || current.resolved != allowed.resolved {
				continue
			}
		}
		return resolveUnderRoot(allowed, relative, upload, recursive)
	}
	for i, allowed := range roots {
		if checked[i] {
			continue
		}
		relative, ok := relativeToBase(allowed.resolved, local)
		if !ok {
			continue
		}
		if allowed.verifyTarget {
			current, err := validateTransferRoot(allowed.configured)
			if err != nil || current.resolved != allowed.resolved {
				continue
			}
		}
		return resolveUnderRoot(allowed, relative, upload, recursive)
	}
	return "", errors.New("local_path is outside the directories allowed for transfers")
}

// resolveTransferPathContext matches configured prefixes in settings order
// first so explicit symlink grants keep precedence while direct grants are not
// blocked by an unresponsive alias configured earlier. Resolved-only matches
// (such as canonical paths after dialing) validate concurrently within a
// bounded timeout so any independent healthy grant can authorize the transfer.
func (b *agentBackend) resolveTransferPathContext(parentCtx, verifyCtx context.Context, access *agentAccess, updates <-chan struct{}, owned *requestRootProbes, local string, upload, recursive bool) (string, error) {
	if !filepath.IsAbs(local) {
		return "", errors.New("local_path must be absolute")
	}
	local = filepath.Clean(local)
	roots := access.roots
	wasWritable := access.writes()

	checked := make([]bool, len(roots))
	for i, allowed := range roots {
		relative, ok := relativeToBase(allowed.configured, local)
		if !ok {
			continue
		}
		checked[i] = true
		if allowed.verifyTarget {
			prefix := configuredPrefixUpTo(roots, local, allowed)
			watch := transferGrantWatch{
				updates: updates,
				owned:   owned,
				changed: func(latest *agentAccess) bool {
					if wasWritable && !latest.writes() {
						return true
					}
					return !slices.Equal(prefix, configuredPrefixUpTo(latest.roots, local, allowed))
				},
			}
			valid, err := b.verifySavedRoot(parentCtx, verifyCtx, allowed, watch)
			if err != nil {
				return "", err
			}
			if !valid {
				continue
			}
		}
		return resolveUnderRoot(allowed, relative, upload, recursive)
	}

	type resolvedCandidate struct {
		root     agentTransferRoot
		relative string
	}
	var candidates []resolvedCandidate
	for i, allowed := range roots {
		if checked[i] {
			continue
		}
		relative, ok := relativeToBase(allowed.resolved, local)
		if !ok {
			continue
		}
		if !allowed.verifyTarget {
			return resolveUnderRoot(allowed, relative, upload, recursive)
		}
		candidates = append(candidates, resolvedCandidate{root: allowed, relative: relative})
	}
	relevant := relevantTransferRoots(roots, local)
	resolvedWatch := transferGrantWatch{
		updates: updates,
		owned:   owned,
		changed: func(latest *agentAccess) bool {
			if wasWritable && !latest.writes() {
				return true
			}
			return !slices.Equal(relevant, relevantTransferRoots(latest.roots, local))
		},
	}
	switch len(candidates) {
	case 0:
		return "", errors.New("local_path is outside the directories allowed for transfers")
	case 1:
		valid, err := b.verifySavedRoot(parentCtx, verifyCtx, candidates[0].root, resolvedWatch)
		if err != nil {
			return "", err
		}
		if !valid {
			return "", errors.New("local_path is outside the directories allowed for transfers")
		}
		return resolveUnderRoot(candidates[0].root, candidates[0].relative, upload, recursive)
	}

	type candidateResult struct {
		index int
		ok    bool
		err   error
	}
	results := make(chan candidateResult, len(candidates))
	passCtx, cancelPass := context.WithCancel(verifyCtx)
	var wg sync.WaitGroup
	defer func() {
		cancelPass()
		wg.Wait()
	}()
	for i, c := range candidates {
		wg.Add(1)
		go func(idx int, root agentTransferRoot) {
			defer wg.Done()
			ok, err := b.verifySavedRoot(parentCtx, passCtx, root, resolvedWatch)
			results <- candidateResult{index: idx, ok: ok, err: err}
		}(i, c.root)
	}
	var firstErr error
	for range candidates {
		res := <-results
		if res.ok {
			return resolveUnderRoot(candidates[res.index].root, candidates[res.index].relative, upload, recursive)
		}
		if errors.Is(res.err, errTransferRootsChanged) {
			return "", errTransferRootsChanged
		}
		if res.err != nil && firstErr == nil {
			firstErr = res.err
		}
	}
	if firstErr != nil {
		return "", firstErr
	}
	return "", errors.New("local_path is outside the directories allowed for transfers")
}

func (b *agentBackend) StartTransfer(ctx context.Context, args tools.TransferArgs, upload bool) (gate.Transfer, error) {
	if !args.Wait {
		return b.queueTransfer(ctx, args, upload, nil)
	}
	settled := make(chan gate.Transfer, 1)
	if _, err := b.queueTransfer(ctx, args, upload, settled); err != nil {
		return gate.Transfer{}, err
	}
	return <-settled, nil
}

func (b *agentBackend) queueTransfer(ctx context.Context, args tools.TransferArgs, upload bool, settled chan<- gate.Transfer) (gate.Transfer, error) {
	if err := ctx.Err(); err != nil {
		return gate.Transfer{}, err
	}
	owner := gate.OutputOwner(ctx)
	if owner == "" {
		return gate.Transfer{}, errAgentNoTransferOwner
	}
	if !b.currentAccess().writes() {
		return gate.Transfer{}, errors.New("transfers require full access and at least one allowed directory")
	}
	// Share one 3-second verification budget across initial lookup, background
	// probe waiting, and snapshot recheck while queuing. Post-dial revalidation
	// in runTransfer gets its own independent budget.
	verifyCtx, cancelVerify := context.WithTimeout(ctx, savedRootVerifyTimeout)
	defer cancelVerify()
	if b.options.Reload.Supervised && len(b.currentAccess().roots) == 0 {
		if _, err := b.waitPendingTransferRoot(ctx, verifyCtx, args.LocalPath); err != nil {
			return gate.Transfer{}, err
		}
	}
	access := b.currentAccess()
	if !access.writes() || len(access.roots) == 0 {
		return gate.Transfer{}, errors.New("transfers require full access and at least one allowed directory")
	}
	host, err := b.resolve(args.Session)
	if err != nil {
		return gate.Transfer{}, err
	}
	resolved, access, err := b.transferPathLive(ctx, verifyCtx, args.LocalPath, upload, args.Recursive)
	if err != nil && b.options.Reload.Supervised && ctx.Err() == nil && verifyCtx.Err() == nil && b.transferCtx.Err() == nil {
		waited, waitErr := b.waitPendingTransferRoot(ctx, verifyCtx, args.LocalPath)
		if waitErr != nil {
			return gate.Transfer{}, waitErr
		}
		latest := b.currentAccess()
		if waited || !slices.Equal(latest.roots, access.roots) {
			resolved, _, err = b.transferPathLive(ctx, verifyCtx, args.LocalPath, upload, args.Recursive)
		}
	}
	if err != nil {
		return gate.Transfer{}, err
	}
	args.LocalPath = resolved
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return gate.Transfer{}, errAgentClosed
	}
	// resolve read a snapshot; a close since then must refuse the transfer.
	if !b.view.Load().permitsProtocol(host.CatalogID, host.Protocol) {
		return gate.Transfer{}, errAgentNoHost
	}
	// So must a level lowered or a folder removed since the check above: the
	// sweep that cancels transfers has already run.
	if access := b.currentAccess(); !access.writes() || !withinTransferRoots(args.LocalPath, access.roots) {
		return gate.Transfer{}, errAgentLowered
	}
	active, oldestDone := 0, -1
	for index, task := range b.transfers {
		task.mu.Lock()
		if task.workingLocked() {
			conflict := (task.value.Direction == "download" || !upload) && localTransferOverlap(task.value.LocalPath, args.LocalPath)
			if task.value.Session == host.CatalogID && (task.value.Direction == "upload" || upload) {
				conflict = conflict || remoteTransferOverlap(task.value.RemotePath, args.RemotePath)
			}
			if conflict {
				id := task.value.ID
				task.mu.Unlock()
				return gate.Transfer{}, fmt.Errorf("paths overlap active transfer %s; wait for it to settle", id)
			}
			active++
		} else if oldestDone < 0 {
			oldestDone = index
		}
		task.mu.Unlock()
	}
	if active >= maxActiveAgentTransfers {
		return gate.Transfer{}, errors.New("four transfers are already active; wait for one to settle")
	}
	if len(b.transfers) >= maxAgentTransfers {
		if oldestDone < 0 {
			return gate.Transfer{}, errors.New("transfer history is full")
		}
		b.transfers = slices.Delete(b.transfers, oldestDone, oldestDone+1)
	}
	b.nextTransfer++
	direction := "download"
	if upload {
		direction = "upload"
	}
	value := gate.Transfer{ID: b.transferPrefix + "-" + strconv.FormatUint(b.nextTransfer, 10), Session: host.CatalogID, Direction: direction, LocalPath: args.LocalPath, RemotePath: args.RemotePath, State: "queued"}
	if b.auditLog != nil {
		if err := b.auditLog.RecordAudit(store.AuditEntry{At: time.Now(), HostID: host.CatalogID, HostLabel: host.Label, Tool: "transfer_queued", Summary: value.ID + " " + direction + " " + args.LocalPath + " <-> " + args.RemotePath, Outcome: store.AuditOK}); err != nil {
			return gate.Transfer{}, fmt.Errorf("cannot audit transfer; nothing was started: %w", err)
		}
	}
	taskCtx, cancel := context.WithCancel(b.transferCtx)
	task := &agentTransfer{protocol: host.Protocol, owner: owner, value: value, cancel: cancel}
	b.transfers = append(b.transfers, task)
	b.transferGroup.Add(1)
	go func() {
		defer b.transferGroup.Done()
		defer cancel()
		if settled != nil {
			// A queued transfer outlives its reply. A waiting call owns its
			// transfer until it settles, including cancellation and timeout.
			stop := context.AfterFunc(ctx, cancel)
			defer stop()
		}
		err := b.runTransfer(taskCtx, task, host, args, upload)
		task.mu.Lock()
		if task.value.State != "completed" {
			switch {
			case taskCtx.Err() != nil:
				task.value.State, task.value.Error = "canceled", taskCtx.Err().Error()
			case err != nil:
				task.value.State, task.value.Error = "failed", err.Error()
			}
		}
		task.value.BytesPerSecond = 0
		finished := task.value
		task.worker = nil
		task.mu.Unlock()
		if b.auditLog != nil {
			outcome := store.AuditOK
			if finished.State != "completed" {
				outcome = store.AuditFailed
			}
			if auditErr := b.auditLog.RecordAudit(store.AuditEntry{At: time.Now(), HostID: host.CatalogID, HostLabel: host.Label, Tool: "transfer_finished", Summary: finished.ID + " " + direction + " " + args.LocalPath + " <-> " + args.RemotePath + " [" + finished.State + "]", Outcome: outcome}); auditErr != nil {
				task.mu.Lock()
				task.value.Error = strings.TrimSpace(task.value.Error + " audit failed: " + auditErr.Error())
				task.mu.Unlock()
			}
		}
		task.mu.Lock()
		task.done = true
		if settled != nil {
			settled <- task.value
		} else {
			task.finished = time.Now()
		}
		task.mu.Unlock()
	}()
	return value, nil
}

func localTransferOverlap(left, right string) bool {
	for _, pair := range [][2]string{{left, right}, {right, left}} {
		relative, err := filepath.Rel(pair[0], pair[1])
		if err == nil && (relative == "." || filepath.IsLocal(relative)) {
			return true
		}
	}
	return false
}

func remoteTransferOverlap(left, right string) bool {
	left, right = path.Clean(left), path.Clean(right)
	return left == right || strings.HasPrefix(left, strings.TrimSuffix(right, "/")+"/") || strings.HasPrefix(right, strings.TrimSuffix(left, "/")+"/")
}

func (b *agentBackend) runTransfer(ctx context.Context, task *agentTransfer, host Host, args tools.TransferArgs, upload bool) error {
	task.mu.Lock()
	task.value.State = "connecting"
	task.mu.Unlock()
	var remote sftpclient.Remote
	var err error
	protocol := "sftp"
	if host.Protocol == protocolFTP {
		args.RemotePath, err = charset.EncodeFilename(args.RemotePath, host.Encoding)
		if err != nil {
			return err
		}
		remote, err = b.openAgentFTP(ctx, host)
		if err != nil {
			return err
		}
		defer remote.Close()
		protocol = host.ftpProtocol()
	} else {
		conn, err := b.dial(ctx, host)
		if err != nil {
			return err
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, conn.Close)
		defer stop()
		remote, err = openRemoteFiles(realConn{conn}, host.Transfer)
		if err != nil {
			return err
		}
	}
	if sftpclient.IsSCP(remote) {
		protocol = "scp"
	}
	if sftpclient.IsDevice(remote) {
		protocol = "adb"
	}
	if sftpclient.IsSCP(remote) && args.Existing == "resume" {
		return errors.New("SCP does not support resume; choose fail or replace explicitly")
	}
	// Re-check the path once the connection is up: the local tree may have
	// changed while dialing. The result is what the worker is given, so the
	// checked path is the transferred one.
	if args.LocalPath, err = b.transferPathContext(ctx, args.LocalPath, upload, args.Recursive); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return remote, nil }, nil)
	worker.SetParallel(1)
	if host.Protocol == protocolFTP {
		worker.SetFilenameEncoding(host.Encoding)
	}
	defer func() { worker.Close(); <-worker.Done() }()
	policy := sftpclient.ExistingFail
	switch args.Existing {
	case "replace":
		policy = sftpclient.ExistingReplace
	case "resume":
		policy = sftpclient.ExistingResume
	}
	var queued bool
	if upload {
		_, queued = worker.QueueUpload(args.LocalPath, args.RemotePath, args.Recursive, policy)
	} else {
		_, queued = worker.QueueDownload(args.RemotePath, args.LocalPath, args.Recursive, policy)
	}
	if !queued {
		return errors.New("transfer worker refused the task")
	}
	task.mu.Lock()
	task.worker = worker
	task.value.Protocol = protocol
	task.value.State = "running"
	task.mu.Unlock()
	var transferErr error
	select {
	case result := <-worker.Results():
		transferErr = result.Err
	case <-ctx.Done():
		worker.Close()
		<-worker.Done()
		transferErr = ctx.Err()
	}
	task.mu.Lock()
	task.updateLocked()
	task.mu.Unlock()
	return transferErr
}

func (task *agentTransfer) updateLocked() {
	if task.worker == nil {
		return
	}
	snapshots := task.worker.Transfers(nil)
	if len(snapshots) == 0 {
		return
	}
	snapshot := snapshots[0]
	task.value.BytesDone, task.value.BytesTotal = snapshot.BytesDone, snapshot.BytesTotal
	task.value.FilesDone, task.value.FilesTotal = snapshot.FilesDone, snapshot.FilesTotal
	task.value.BytesPerSecond, task.value.Error = snapshot.BytesPerSecond, snapshot.Error
	switch snapshot.State {
	case sftpclient.TransferCompleted:
		task.value.State = "completed"
	case sftpclient.TransferFailed:
		task.value.State = "failed"
	case sftpclient.TransferCanceled:
		task.value.State = "canceling"
	}
}

func (b *agentBackend) Transfers(ctx context.Context, id string) ([]gate.Transfer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner := gate.OutputOwner(ctx)
	b.mu.Lock()
	defer b.mu.Unlock()
	values := []gate.Transfer{}
	if owner != "" {
		for _, task := range b.transfers {
			task.mu.Lock()
			if (id == "" || id == task.value.ID) && task.owner == owner && b.readableHostHistory(task.value.Session) {
				task.updateLocked()
				value := task.value
				if value.CancelRequested && task.workingLocked() {
					value.State = "canceling"
				}
				values = append(values, value)
			}
			task.mu.Unlock()
		}
	}
	if id != "" && len(values) == 0 {
		return nil, fmt.Errorf("unknown transfer %q (history is local to this MCP process)", id)
	}
	return values, nil
}

func (b *agentBackend) CancelTransfer(ctx context.Context, id string) (gate.Transfer, error) {
	if err := ctx.Err(); err != nil {
		return gate.Transfer{}, err
	}
	if !b.currentAccess().writes() {
		return gate.Transfer{}, errAgentNotOffered
	}
	owner := gate.OutputOwner(ctx)
	if owner == "" {
		return gate.Transfer{}, fmt.Errorf("unknown transfer %q", id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, task := range b.transfers {
		task.mu.Lock()
		if task.value.ID != id || task.owner != owner || !b.readableHostHistory(task.value.Session) {
			task.mu.Unlock()
			continue
		}
		task.updateLocked()
		if task.workingLocked() {
			task.value.CancelRequested = true
			task.cancel()
		}
		value := task.value
		if value.CancelRequested && task.workingLocked() {
			value.State = "canceling"
		}
		task.mu.Unlock()
		return value, nil
	}
	return gate.Transfer{}, fmt.Errorf("unknown transfer %q", id)
}
