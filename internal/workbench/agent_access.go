package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

// The access level of `motty mcp-serve` follows the settings page while the
// server runs, the way the hosts opened to agents do: the client owns the
// process and may keep it for days, so a level read once at startup would leave
// a lowered level unenforced until the client happened to restart it. The level
// is read again before every tool call, which is what enforces it, and the
// directory of ai.db is watched so the client is told at once when the tools it
// may call changed (MCP notifications/tools/list_changed): a tool that is not
// listed is never called, so waiting for the next call would never offer it.

// agentAccess is what the user allows agents to do, as last read: the level and
// the local directories file transfers may use. A value is never changed once
// published.
type agentAccess struct {
	mode    gate.Mode
	catalog []tools.Spec
	// roots are the --transfer-root directories, then those allowed on the
	// settings page that the command line does not already name.
	roots []agentTransferRoot
}

// writes reports whether files may be changed: only under full access.
func (access *agentAccess) writes() bool { return access.mode == gate.ModeAllowAll }

// offers is what decides the catalog the access offers.
func (access *agentAccess) offers(options AgentOptions) tools.HeadlessOptions {
	scoped := len(options.HostSelectors) > 0 || (options.httpClient != "" && options.httpClient != desktopHTTPClient)
	return tools.HeadlessOptions{
		Commands:   access.mode != gate.ModeObserve,
		WriteFiles: access.writes(),
		LocalFiles: len(access.roots) > 0,
		Sudo:       access.writes() && (options.AllowSudo || options.SudoNoPassword),
		Shell:      access.writes() && options.AllowShell,
		Notes:      !scoped,
		NoteWrites: access.writes(),
		Hosts:      access.writes() && !scoped,
		Forwards:   access.writes() && !scoped,
	}
}

func (options AgentOptions) validateAccess() error {
	switch options.AccessLimit {
	case "", "observe", "ask", "allow-all":
	default:
		return errors.New("--access must be observe, ask or allow-all")
	}
	if options.AllowSudo && options.SudoNoPassword {
		return errors.New("choose only one of --allow-sudo and --sudo-nopasswd")
	}
	if (options.AllowSudo || options.SudoNoPassword) && len(options.HostSelectors) == 0 && !options.AllHosts {
		return errors.New("--allow-sudo and --sudo-nopasswd require --all-hosts or an explicit --host")
	}
	return nil
}

func (access *agentAccess) allows(name string) bool {
	return slices.ContainsFunc(access.catalog, func(spec tools.Spec) bool { return spec.Name == name })
}

func (options AgentOptions) toolCatalog(offers tools.HeadlessOptions) []tools.Spec {
	catalog := tools.Headless(offers)
	if len(options.HostSelectors) == 0 && options.webToken == "" {
		catalog = append(catalog, tools.SettingsSpecs(false)...)
	}
	if allowed := options.AllowedTools; len(allowed) > 0 {
		catalog = slices.DeleteFunc(catalog, func(spec tools.Spec) bool {
			return !slices.Contains(allowed, spec.Name)
		})
	}
	return catalog
}

// agentModeRank orders the levels from least to most allowed.
func agentModeRank(mode gate.Mode) int {
	switch mode {
	case gate.ModeAsk:
		return 1
	case gate.ModeAllowAll:
		return 2
	}
	return 0
}

// agentInstructions do not depend on the level: a client reads them once, when
// it connects, and the level can change afterwards.
const agentInstructions = "Tools to work on the saved hosts the user opened to you in Motty. Call list_hosts or list_sessions to get a host id. " +
	"A host connects when you first use it. FTP/FTPS hosts accept only sftp_* file tools, never commands or shells. Ordinary commands keep no state. If offered, terminal_shell_open starts a private persistent shell; use terminal_shell_send, terminal_poll and terminal_stop with its job_id. Never send passwords. terminal_sudo_exec runs a separate privileged command. " +
	"What the tools may do follows the access level the user sets in Motty, and the tool list changes with it while this server runs. " +
	"Nobody can approve anything here: under the read-only and command levels a call that would need approval is refused; " +
	"under full access, commands, file changes and note edits run without approval, and a note edit also writes the Markdown file a linked note points to. " +
	"terminal_start, when offered, runs a command in the background and returns a job id at once; read it with terminal_poll and end it with terminal_stop, so a long command does not hold up the conversation. " +
	"note_query searches the user's local note library; note_edit changes it and is offered only with full access. " +
	"host_query reads the saved host catalog and host_edit creates, changes or removes hosts and groups; both are offered only with full access, never return a secret, and a host created through them is not opened to agents by default. " +
	"forward_list reads the saved port forwards; forward_update, forward_create and forward_remove change destinations and add or remove forwards; all are offered only with full access and save through the configuration store for Motty to apply. " +
	"File transfer tools (sftp_upload, sftp_download, transfer_cancel) are offered only under full access with a local directory allowed under Settings > MCP > Without Motty open (stdio), or with the server started with --transfer-root <local directory>."

// callAccessKey carries the access a call was let through under.
type callAccessKey struct{}

func withCallAccess(ctx context.Context, access *agentAccess) context.Context {
	return context.WithValue(ctx, callAccessKey{}, access)
}

// loweredSince reports whether the level is now below the one ctx's call was
// let through under.
func (b *agentBackend) loweredSince(ctx context.Context) bool {
	at, ok := ctx.Value(callAccessKey{}).(*agentAccess)
	return ok && agentModeRank(b.currentAccess().mode) < agentModeRank(at.mode)
}

// readOnlyAccess is the access of a backend that has read none.
var readOnlyAccess = &agentAccess{mode: gate.ModeObserve}

// currentAccess is the access as last read. A backend that never read one
// (tests that build it directly) allows reading only.
func (b *agentBackend) currentAccess() *agentAccess {
	if access := b.access.Load(); access != nil {
		return access
	}
	return readOnlyAccess
}

type savedRootProbeMode uint8

const (
	probeSavedNone savedRootProbeMode = iota
	probeSavedChanged
	probeSavedInactive
	probeSavedAll
)

const savedRootRestoreWait = 250 * time.Millisecond

// refreshAccess reads the level and the allowed directories from ai.db and
// publishes them. An error leaves the last access in place for the caller to
// refuse on: a level that could not be read allows nothing new.
func (b *agentBackend) refreshAccess() error {
	return b.refreshAccessMode(probeSavedInactive)
}

func (b *agentBackend) refreshAccessMode(probe savedRootProbeMode) error {
	if b.auditLog == nil {
		return errors.New("the settings cannot be read")
	}
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	if b.options.webToken != "" {
		return b.refreshWebAccessLocked()
	}
	modeKey, rootsKey := agentModeSetting, agentTransferRootsSetting
	if name := b.options.httpClient; name != "" {
		modeKey, rootsKey = "ai.mcp.mode", desktopTransferRootSetting
		if expected := b.options.httpRecord; expected != "" {
			record, _, err := b.auditLog.Setting(httpClientPrefix + name)
			if err != nil {
				return err
			}
			if record != expected {
				b.transferCancel()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeObserve})
				return errors.New("HTTP client authorization has changed")
			}
		}
	}
	mode, _, err := b.auditLog.Setting(modeKey)
	if err != nil {
		return err
	}
	saved, _, err := b.auditLog.Setting(rootsKey)
	if err != nil {
		return err
	}
	first := b.savedRoots == nil
	savedChanged := first || saved != *b.savedRoots
	if savedChanged {
		b.savedRoots = &saved
		if b.options.httpClient != "" {
			b.savedDirs, _ = validateTransferRoots([]string{saved})
		} else {
			b.configureSavedRootsLocked(saved, first)
		}
	}
	// A volume can return without a settings edit or an explicit tools/list.
	// Ordinary calls only recheck inactive directories so healthy mounts are
	// not hammered or disrupted by audit writes; tools/list rechecks all.
	if !first && b.options.Reload.Supervised {
		switch {
		case probe == probeSavedAll || (savedChanged && probe != probeSavedNone):
			b.checkSavedRootsLocked(savedRootsAll)
		case probe == probeSavedInactive:
			b.checkSavedRootsLocked(savedRootsInactive)
		case probe == probeSavedChanged:
			// A prior canReload sync may have recorded a newly added path
			// without probing it; pick it up here without re-probing on audit writes.
			b.checkSavedRootsLocked(savedRootsUnpinned)
		}
	}
	level := mcpModeFromSetting(mode)
	if limit := b.options.AccessLimit; limit != "" && agentModeRank(mcpModeFromSetting(limit)) < agentModeRank(level) {
		level = mcpModeFromSetting(limit)
	}
	b.applyAccessLocked(&agentAccess{
		mode:  level,
		roots: mergeTransferRoots(b.commandRoots, b.savedDirs),
	})
	return nil
}

// A transfer waiting on a newly added or slow mount can stop needing it
// after a settings edit or when another grant becomes usable.
func (b *agentBackend) notifySavedRootWaitersLocked() {
	if b.savedRootUpdates != nil {
		close(b.savedRootUpdates)
	}
	b.savedRootUpdates = make(chan struct{})
}

// Supervised workers need a synchronous check only on the original launch
// for --allow-tool. Restores start with the original bindings and verify
// retained paths asynchronously (briefly bounded before Ready). A live
// settings edit revokes removed paths at once.
func (b *agentBackend) configureSavedRootsLocked(saved string, first bool) {
	paths := parseTransferRoots(saved)
	if b.options.Reload.Supervised {
		b.notifySavedRootWaitersLocked()
	}
	if b.options.Reload.Supervised && (!first || b.options.Reload.Restoring) {
		// Any caller needing checks for the new settings queues them next.
		for _, check := range b.savedRootQueue {
			close(check.done)
		}
		b.savedRootQueue = nil
		previous := make(map[string]agentTransferRoot, len(b.savedDirs))
		for _, root := range b.savedDirs {
			previous[root.configured] = root
		}
		b.savedDirs = nil
		pins := make(map[string]string)
		seen := make(map[string]bool, len(paths))
		for _, path := range paths {
			expanded, err := expandTransferRoot(path)
			if err != nil {
				continue
			}
			path = filepath.Clean(expanded)
			if seen[path] {
				continue
			}
			seen[path] = true
			if target, retained := b.savedRootPins[path]; retained {
				pins[path] = target
			}
			root := previous[path]
			root.configured = path
			b.savedDirs = append(b.savedDirs, root)
		}
		for path, check := range b.savedRootChecks {
			check.again = false
			if !seen[path] {
				check.discard = true
				delete(b.savedRootChecks, path)
				b.markRootProbeOrphaned(check.lease)
				b.clearRootProbe(path)
			}
		}
		for path := range previous {
			if !seen[path] {
				b.clearRootProbe(path)
			}
		}
		changed := !maps.Equal(b.savedRootPins, pins)
		b.savedRootPins = pins
		if changed && b.savedRootsChanged != nil {
			b.savedRootsChanged()
		}
		return
	}

	b.savedDirs = nil
	if b.options.Reload.Supervised {
		b.savedRootPins = make(map[string]string)
	}
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		expanded, expandErr := expandTransferRoot(path)
		if expandErr == nil {
			clean := filepath.Clean(expanded)
			if seen[clean] {
				continue
			}
			seen[clean] = true
		}
		root, err := validateTransferRoot(path)
		if err != nil {
			fmt.Fprintln(b.options.Log, "motty mcp-serve: ignoring the allowed transfer directory:", err)
			if b.options.Reload.Supervised && expandErr == nil {
				b.savedRootPins[filepath.Clean(expanded)] = "" // unavailable at first grant
			}
			continue
		}
		if b.options.Reload.Supervised {
			root.verifyTarget = true
			b.savedRootPins[root.configured] = root.resolved
		}
		b.savedDirs = append(b.savedDirs, root)
	}
}

type savedRootCheck struct {
	path            string
	done            chan struct{} // closed after publishing or discarding the result
	lease           *rootProbeLease
	startedAt       time.Time
	retryDelay      time.Duration
	retryAfter      time.Time
	alreadyOrphaned bool // replacement check whose prior probe was already counted as orphaned
	again           bool // coalesce concurrent refreshes into one follow-up
	discard         bool // path was removed or superseded while this probe was in flight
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
			if !check.retryAfter.IsZero() && !now.Before(check.retryAfter) && b.canSupersedeRootProbe(root.configured, check.lease) {
				check.discard = true
				check.again = false
				delete(b.savedRootChecks, root.configured)
				b.markRootProbeOrphaned(check.lease)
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
	active := 0
	for _, check := range b.savedRootChecks {
		if !check.discard {
			active++
		}
	}
	for len(b.savedRootQueue) > 0 && active < maxAgentTransferRoots {
		i := slices.IndexFunc(b.savedRootQueue, func(check *savedRootCheck) bool {
			_, pinned := b.savedRootPins[check.path]
			return !pinned
		})
		i = max(i, 0) // FIFO when every remaining path already has a pin
		check := b.savedRootQueue[i]
		b.savedRootQueue = slices.Delete(b.savedRootQueue, i, i+1)
		lease, ok := b.acquireBackgroundProbeLease(check.path, check.alreadyOrphaned)
		if !ok {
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
		active++
		go b.runSavedRootCheck(check)
	}
}

func (b *agentBackend) runSavedRootCheck(check *savedRootCheck) {
	root, err := b.probeSavedRoot(check.path)
	b.finishBackgroundProbe(check.lease, check.path, check.startedAt)
	b.accessMu.Lock()
	defer b.accessMu.Unlock()
	defer close(check.done)
	b.savedRootChecksActive--
	if b.savedRootChecks[check.path] == check {
		delete(b.savedRootChecks, check.path)
	}
	if b.transferCtx.Err() != nil {
		return
	}
	// Removing and re-granting a path creates a new authorization, even
	// if the setting returned to its previous value.
	if !check.discard {
		if err != nil {
			root = agentTransferRoot{configured: check.path}
		}
		b.applySavedRootLocked(root, err == nil)
	}
	if check.again {
		b.queueSavedRootLocked(check.path)
	}
	b.startSavedRootChecksLocked()
}

func (b *agentBackend) applySavedRootLocked(root agentTransferRoot, probed bool) {
	retargeted := false
	if prior, bound := b.savedRootPins[root.configured]; !bound {
		pins := maps.Clone(b.savedRootPins)
		if pins == nil {
			pins = make(map[string]string)
		}
		pins[root.configured] = root.resolved
		b.savedRootPins = pins
		if b.savedRootsChanged != nil {
			b.savedRootsChanged()
		}
	} else if root.resolved != prior {
		// Confirmed retargeting cancels active transfers for this directory;
		// a transient probe error only disables new transfers while retaining
		// the original pin.
		retargeted = probed && prior != ""
		root.resolved = ""
	}
	// The first matching directory decides how to resolve a path. A faster
	// parent directory must not move ahead of an explicitly granted symlink.
	i := slices.IndexFunc(b.savedDirs, func(r agentTransferRoot) bool { return r.configured == root.configured })
	if i < 0 {
		return
	}
	if !probed {
		retargeted = b.savedDirs[i].retargeted
	}
	root.retargeted = retargeted
	if b.savedDirs[i].resolved == root.resolved && b.savedDirs[i].retargeted == root.retargeted {
		return
	}
	root.verifyTarget = true
	b.savedDirs[i] = root
	b.applyAccessLocked(&agentAccess{
		mode:  b.currentAccess().mode,
		roots: mergeTransferRoots(b.commandRoots, b.savedDirs),
	})
}

// retainedTransferRootsLocked returns the roots that remain authorized for
// transfers already in flight: every currently active root, plus any
// supervised saved directory that is still configured and has not been
// confirmed retargeted (only transiently offline).
func (b *agentBackend) retainedTransferRootsLocked(active []agentTransferRoot) []agentTransferRoot {
	if !b.options.Reload.Supervised {
		return active
	}
	retained := slices.Clone(active)
	for _, root := range b.savedDirs {
		if root.resolved != "" || root.retargeted {
			continue
		}
		if pin := b.savedRootPins[root.configured]; pin != "" {
			retained = append(retained, agentTransferRoot{configured: root.configured, resolved: pin})
		}
	}
	return retained
}

// applyAccessLocked publishes next. Lowering the level cancels the background
// work the earlier one started: a job or transfer that ran without approval
// must not keep running once the user took that away. A transfer whose folder
// was removed or confirmed retargeted is canceled too. The caller holds accessMu.
func (b *agentBackend) applyAccessLocked(next *agentAccess) {
	previous := b.currentAccess()
	changed := previous.catalog == nil || previous.offers(b.options) != next.offers(b.options)
	next.catalog = previous.catalog
	if changed {
		next.catalog = b.options.toolCatalog(next.offers(b.options))
	}
	b.access.Store(next)
	if !slices.Equal(previous.roots, next.roots) || previous.writes() != next.writes() {
		b.notifySavedRootWaitersLocked()
	}
	lowered := agentModeRank(next.mode) < agentModeRank(previous.mode)
	retained := b.retainedTransferRootsLocked(next.roots)
	b.mu.Lock()
	if lowered {
		for account := range b.ftpAccounts {
			account.cancel()
		}
		for _, job := range b.jobs {
			job.cancel()
		}
	}
	for _, task := range b.transfers {
		task.mu.Lock()
		if task.cancel != nil && task.workingLocked() && (lowered || !withinTransferRoots(task.value.LocalPath, retained)) {
			task.value.CancelRequested = true
			task.cancel()
		}
		task.mu.Unlock()
	}
	b.mu.Unlock()
	if b.accessChanged != nil && changed {
		b.accessChanged(next)
	}
}

// withinTransferRoots reports whether a transfer's local path, which
// transferPath resolved under one of the roots, is still under one.
func withinTransferRoots(local string, roots []agentTransferRoot) bool {
	for _, root := range roots {
		relative, err := filepath.Rel(root.resolved, local)
		if err == nil && (relative == "." || filepath.IsLocal(relative)) {
			return true
		}
	}
	return false
}

// watchAccess reads the access again whenever ai.db changes, so a client is
// told about a new level without making a call first. It returns the function
// that stops watching. Where the system offers no directory watch, the level is
// still enforced on every call; only the list a client sees waits for the next
// one.
func (b *agentBackend) watchAccess() (stop func()) {
	database := filepath.Base(b.options.AIDatabasePath)
	wake := make(chan struct{}, 1)
	watch, err := app.WatchDirectory(filepath.Dir(b.options.AIDatabasePath), func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	if err != nil {
		fmt.Fprintln(b.options.Log, "motty mcp-serve: a changed access level reaches the tool list at the next call:", err)
		return func() {}
	}
	done := make(chan struct{})
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		var names []string
		for {
			select {
			case <-done:
				return
			case <-wake:
			}
			changes := watch.Changes(names[:0])
			names = changes.Names
			relevant := changes.Resync
			for _, name := range changes.Names {
				// ai.db, or its journal while a write is under way.
				relevant = relevant || strings.HasPrefix(name, database)
			}
			if changes.Resync || slices.ContainsFunc(changes.Names, func(name string) bool {
				return strings.HasPrefix(name, filepath.Base(b.options.StatePath))
			}) {
				_ = b.RefreshPermissions(b.transferCtx)
			}
			if !relevant {
				continue
			}
			if err := b.refreshAccessMode(probeSavedChanged); err != nil {
				fmt.Fprintln(b.options.Log, "motty mcp-serve: keeping the access level read earlier:", err)
			}
		}
	}()
	return func() {
		close(done)
		watch.Close()
		group.Wait()
	}
}
