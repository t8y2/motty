package workbench

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

var (
	hitTransfersRetryFailed    = tree.ID(transferCenterHits, "retry-failed")
	hitTransfersSkipVisible    = tree.ID(transferCenterHits, "skip-visible")
	hitTransfersReplaceVisible = tree.ID(transferCenterHits, "replace-visible")
	hitTransfersResumeVisible  = tree.ID(transferCenterHits, "resume-visible")
	hitTransfersBulkConfirm    = tree.ID(transferCenterHits, "bulk-confirm")
	hitTransfersBulkCancel     = tree.ID(transferCenterHits, "bulk-cancel")
	hitTransfersScopeLabel     = tree.ID(transferCenterHits, "scope-label")
	transferConnectionIDs      atomic.Uint64
)

// Capture host identity at connection time, not from a mutable catalog or a tab's
// suffixed title. This token survives moves/archive without retaining the worker.
type transferHost struct {
	catalog, server, address, label string
	unknown                         uint64
}

func newTransferHost(server, address string) *transferHost {
	id := transferConnectionIDs.Add(1)
	return &transferHost{server: server, address: address, unknown: id, label: fmt.Sprintf("%s · %s · #%d", server, address, id)}
}

func transferHostFor(session *Session) *transferHost {
	server := session.host.Label
	if server == "" {
		server = session.Title
	}
	if session.Address == "" {
		return newTransferHost(server, session.Address)
	}
	label := server + " · " + session.Address
	if session.host.CatalogID != "" {
		label += " · " + session.host.CatalogID
	}
	return &transferHost{server: server, catalog: session.host.CatalogID, address: session.Address, label: label}
}

func (state *State) transferHostLabel(host *transferHost) string {
	if host == nil {
		return state.messages.Transfers.AllHosts
	}
	if state.hostPrivacy.nameHidden() {
		return state.messages.Tools.HostPrivacyHiddenHost
	}
	if state.hostPrivacy.addressHidden() || state.hostPrivacy.userHidden() {
		if host.server == "" || transferAddressTitle(host.server, host.address) {
			return state.messages.Tools.HostPrivacyHiddenHost
		}
		return host.server
	}
	return host.label
}

func sameTransferHost(a, b *transferHost) bool {
	return a == b || a != nil && b != nil && a.catalog == b.catalog && a.address == b.address && a.unknown == b.unknown
}

type transferTarget struct {
	entry   int
	owner   *sftpView
	worker  *sftpclient.Worker
	id      uint64
	attempt uint64
	queued  time.Time
}

type transferBatch struct {
	targets                    []transferTarget
	pending                    []transferTarget
	policy                     sftpclient.ExistingPolicy
	host                       *transferHost
	filter                     int
	view                       *sftpView // a window's own queue, not the center's filtered one
	origin                     transferOrigin
	title, description, action string
	removed, count             int
	query                      string
	direction                  transferDirection
	windowScope                transferWindowScope
	detached                   bool
}

func transferFilterShows(filter int, snapshot sftpclient.TransferSnapshot) bool {
	return filter == transferFilterAll || filter == transferGroupOf(snapshot)
}

func transferGroupOf(snapshot sftpclient.TransferSnapshot) int {
	if snapshot.Retryable && transferSnapshotConflict(snapshot) {
		return transferFilterPending
	}
	switch snapshot.State {
	case sftpclient.TransferRunning:
		return transferFilterRunning
	case sftpclient.TransferQueued, sftpclient.TransferPaused:
		return transferFilterWaiting
	case sftpclient.TransferFailed:
		return transferFilterFailed
	default:
		return transferFilterEnded
	}
}

func transferEntryGroup(entry *transferEntry) int {
	if entry.conflict {
		return transferFilterPending
	}
	switch entry.snapshot.State {
	case sftpclient.TransferRunning:
		return transferFilterRunning
	case sftpclient.TransferQueued, sftpclient.TransferPaused:
		return transferFilterWaiting
	case sftpclient.TransferFailed:
		return transferFilterFailed
	default:
		return transferFilterEnded
	}
}

// The compact card summarizes all transfers in the originating window's scope.
// Saved filters and collapsed groups belong to the full history and must not
// suppress automatic progress notices.
func (state *State) openTransferCenterForQueued() {
	state.openTransferCenterForQueuedView(nil)
}

func (state *State) notifyTransferQueued(source *sftpView) {
	view := state.transferViewForOrigin(source)
	view.host = nil
	state.openTransferCenterForQueuedView(source)
}

func (state *State) transferViewForTransferOrigin(origin transferOrigin) *transferCenterView {
	if origin == transferOriginSFTPWorkspace && state.sftpWorkspaceDetached() {
		w := state.sftpWorkspace
		w.transfers.detached = w
		return &w.transfers
	}
	return &state.transfers.transferCenterView
}

func (state *State) transferViewForOrigin(source *sftpView) *transferCenterView {
	if source != nil && source.detached != nil && state.sftpWorkspaceDetached() && source.detached == state.sftpWorkspace {
		w := source.detached
		w.transfers.detached = w
		return &w.transfers
	}
	return &state.transfers.transferCenterView
}

func (state *State) openTransferCenterForQueuedView(source *sftpView) {
	view := state.transferViewForOrigin(source)
	if state.sftpTransferAutoOpenOff || view.open {
		return
	}
	view.open, view.compact, view.scroll = true, true, 0
	if view.detached != nil {
		state.invalidateDetachedSFTPWorkspace()
	}
}

func (state *State) showTransferConflict(view *sftpView) {
	state.showTransferConflictFor(view, 0)
}

func (state *State) showTransferConflictFor(view *sftpView, preferredID uint64) {
	state.applyPendingTransferConflicts(view, 0)
	if state.pruneTransferConflict(view) {
		state.transferViewForTransferOrigin(state.transferConflictOrigin(view)).details.dismiss()
		state.invalidateTransferViews()
		return
	}
	prompt := state.transferPrompt(view)
	*prompt = state.captureViewTransferBatchFor(view, sftpclient.ExistingReplace, preferredID)
	if len(prompt.targets) > 0 {
		prompt.pending = state.captureViewBatchPending(view, prompt.targets)
		state.transferViewForTransferOrigin(state.transferConflictOrigin(view)).details.dismiss()
		state.invalidateTransferViews()
	}
}

func (state *State) captureViewBatchPending(view *sftpView, targets []transferTarget) []transferTarget {
	if len(view.uploadBatches) == 0 {
		return nil
	}
	batches := make(map[uint64]struct{})
	for _, target := range targets {
		if ref, ok := view.uploadBatches[target.id]; ok && ref.worker == target.worker {
			batches[ref.batch] = struct{}{}
		}
	}
	if len(batches) == 0 {
		return nil
	}
	center := &state.transfers
	var pending []transferTarget
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.owner != view || entry.removed || entry.owner.worker == nil ||
			entry.snapshot.Operation != sftpclient.OperationUpload || !transferActive(entry.snapshot) {
			continue
		}
		ref, ok := view.uploadBatches[entry.snapshot.ID]
		if !ok || ref.worker != entry.owner.worker {
			continue
		}
		if _, inBatch := batches[ref.batch]; !inBatch {
			continue
		}
		pending = append(pending, transferTarget{
			entry.id, entry.owner, entry.owner.worker, entry.snapshot.ID,
			entry.snapshot.QueueOrder, entry.snapshot.QueuedAt,
		})
	}
	return pending
}

func transferRetryEligible(entry *transferEntry, conflict bool) bool {
	return !entry.removed && entry.owner != nil && entry.owner.worker != nil && entry.snapshot.State == sftpclient.TransferFailed && entry.snapshot.Retryable && entry.conflict == conflict
}

// Labels and counts change with transfer/filter events, never in steady paint.
func (state *State) describeTransferScope() {
	state.describeTransferView(&state.transfers.transferCenterView)
	if w := state.sftpWorkspace; w != nil && !w.closed && w.detached {
		w.transfers.detached = w
		state.describeTransferView(&w.transfers)
	}
}

func (state *State) describeTransferView(view *transferCenterView) {
	entries, m := state.transfers.entries, state.messages.Transfers
	clear(view.hosts)
	view.hosts = view.hosts[:0]
	view.compactRows = view.compactRows[:0]
	view.hasEntries = false
	view.count, view.visibleActive, view.visibleEnded, view.retryCount, view.conflictCount = 0, 0, 0, 0, 0
	view.pausable, view.paused = 0, 0
	view.scopeActive, view.scopeEnded, view.scopeFailed, view.scopePending = 0, 0, 0, 0
	for _, group := range transferGroups {
		view.groups[group].members = view.groups[group].members[:0]
	}
	var rate, runningDone, runningTotal int64
	running := 0
	knownSize := true
	matched := 0
	for index := range entries {
		entry := &entries[index]
		if entry.removed || !entry.matchesWindowScope(view) {
			continue
		}
		view.hasEntries = true
		view.compactRows = append(view.compactRows, index)
		if transferActive(entry.snapshot) {
			view.scopeActive++
			if entry.snapshot.State == sftpclient.TransferRunning {
				running++
				rate += entry.snapshot.BytesPerSecond
				runningDone += entry.snapshot.BytesDone
				runningTotal += entry.snapshot.BytesTotal
				knownSize = knownSize && entry.snapshot.BytesTotal > 0
			}
		} else if entry.conflict {
			view.scopePending++
		} else {
			view.scopeEnded++
			if entry.snapshot.State == sftpclient.TransferFailed {
				view.scopeFailed++
			}
		}
		if entry.host != nil && !slices.ContainsFunc(view.hosts, func(host *transferHost) bool { return sameTransferHost(host, entry.host) }) {
			view.hosts = append(view.hosts, entry.host)
		}
	}
	view.sortCompactRows(entries)
	for _, index := range view.compactRows {
		entry := &entries[index]
		if !view.matches(entry) {
			continue
		}
		matched++
		group := transferEntryGroup(entry)
		view.groups[group].members = append(view.groups[group].members, index)
		if view.filter != transferFilterAll && view.filter != group {
			continue
		}
		view.count++
		if transferActive(entry.snapshot) {
			view.visibleActive++
			switch {
			case entry.snapshot.State == sftpclient.TransferPaused:
				view.paused++
			case entry.snapshot.Operation == sftpclient.OperationDirectCopy:
				// A running server-run copy honors no pause; bulk pause skips it.
			default:
				view.pausable++
			}
		} else {
			view.visibleEnded++
		}
		if transferRetryEligible(entry, false) {
			view.retryCount++
		}
		if transferRetryEligible(entry, true) {
			view.conflictCount++
		}
	}
	view.summary = m.Idle
	view.badge = ""
	if view.scopeActive > 0 {
		view.badge = strconv.Itoa(view.scopeActive)
		if view.scopeActive > 99 {
			view.badge = "99+"
		}
		view.summary = fmt.Sprintf(m.SummaryFmt, view.scopeActive, formatBytes(rate))
	}
	view.buttonLabel = m.Title
	if view.scopeActive > 0 {
		view.buttonLabel += " · " + view.summary
	}
	overview := transferOverview{title: m.Idle, percent: "—"}
	if running > 0 {
		overview.title = fmt.Sprintf(m.RunningCountFmt, running)
		overview.rate = fmt.Sprintf(state.messages.Tools.TransferSpeedFmt, formatBytes(rate))
		totalText := "—"
		if knownSize && runningTotal > 0 {
			totalText = formatBytes(runningTotal)
			overview.fraction = min(0.99, max(0, float32(runningDone)/float32(runningTotal)))
			overview.percent = transferPercent(overview.fraction)
		}
		overview.amount = fmt.Sprintf(m.ProgressFmt, formatBytes(runningDone), totalText)
	} else if view.scopeActive > 0 {
		overview.title = fmt.Sprintf(m.WaitingCountFmt, view.scopeActive)
	}
	view.overview = overview
	state.syncTransferDownloadView(view)

	if view.host != nil && !slices.ContainsFunc(view.hosts, func(host *transferHost) bool { return sameTransferHost(host, view.host) }) {
		view.hosts = append(view.hosts, view.host)
	}
	clear(view.hostChoices)
	view.hostChoices = append(view.hostChoices[:0], nil)
	view.hostChoices = append(view.hostChoices, view.hosts...)
	view.hostLabel = state.transferHostLabel(view.host)
	labels := state.transferFilterLabels()
	view.groups[transferFilterAll].count = strconv.Itoa(matched)
	for _, group := range transferGroups {
		section := &view.groups[group]
		section.count = strconv.Itoa(len(section.members))
		section.label = labels[group] + " (" + section.count + ")"
	}
	view.scopeLabel = state.transferScopeLabel(view.host, view.detached != nil, view.windowScope, view.direction, strings.TrimSpace(view.search.Text()), view.filter, view.count)
	if len(view.batch.targets) > 0 {
		state.describeTransferBatch(&view.batch)
	}
	view.cancelLabel, view.clearLabel = m.CancelAll, m.Clear
	view.pauseLabel = m.PauseAll
	if view.pausable == 0 && view.paused > 0 {
		view.pauseLabel = m.ResumeAll
	}
	if (view.detached != nil && view.windowScope != transferScopeAll) || view.host != nil || view.filter != transferFilterAll || view.direction != transferAnyDirection || view.query != "" {
		view.cancelLabel, view.clearLabel = m.CancelVisible, m.ClearVisible
		view.pauseLabel = m.PauseVisible
		if view.pausable == 0 && view.paused > 0 {
			view.pauseLabel = m.ResumeVisible
		}
	}
	view.retryLabel = fmt.Sprintf(m.RetryFailedFmt, view.retryCount)
	view.conflictLabel = fmt.Sprintf(m.ConflictCountFmt, view.conflictCount)
	view.rebuildRows(entries)
}

func (state *State) transferScopeLabel(host *transferHost, detached bool, windowScope transferWindowScope, direction transferDirection, query string, filter, count int) string {
	scope := state.transferHostLabel(host)
	if detached {
		scope = state.transferWindowScopeLabel(windowScope) + " · " + scope
	}
	if direction != transferAnyDirection {
		scope += " · " + state.transferDirectionLabel(direction)
	}
	if query != "" {
		scope += " · " + query
	}
	return fmt.Sprintf(state.messages.Transfers.ScopeFmt, scope, state.transferFilterLabels()[filter], count)
}

func (state *State) transferWindowScopeLabel(scope transferWindowScope) string {
	m := state.messages.Transfers
	if scope == transferScopeCurrentWindow {
		return m.CurrentWindow
	}
	return m.AllWindows
}

func (state *State) transferWindowScopeShortLabel(scope transferWindowScope) string {
	m := state.messages.Transfers
	if scope == transferScopeCurrentWindow {
		return m.CurrentWindow
	}
	return m.All
}

func compareTransferOrder(group int, a, b *transferEntry) int {
	left, right := transferOrderTime(group, &a.snapshot), transferOrderTime(group, &b.snapshot)
	// Unknown times should not jump ahead of records with real times in either order.
	if left.IsZero() != right.IsZero() {
		if left.IsZero() {
			return 1
		}
		return -1
	}
	order := left.Compare(right)
	if order == 0 && group == transferFilterWaiting {
		order = cmp.Compare(a.snapshot.QueueOrder, b.snapshot.QueueOrder)
	}
	if order == 0 {
		order = cmp.Compare(a.id, b.id)
	}
	if group == transferFilterWaiting {
		return order
	}
	return -order
}

func transferOrderTime(group int, snapshot *sftpclient.TransferSnapshot) time.Time {
	if (group == transferFilterEnded || group == transferFilterFailed) && !snapshot.FinishedAt.IsZero() {
		return snapshot.FinishedAt
	}
	if group != transferFilterWaiting && !snapshot.StartedAt.IsZero() {
		return snapshot.StartedAt
	}
	return snapshot.QueuedAt
}

func (view *transferCenterView) rebuildRows(entries []transferEntry) {
	view.rows = view.rows[:0]
	for _, group := range transferGroups {
		section := &view.groups[group]
		if len(section.members) == 0 || view.filter != transferFilterAll && view.filter != group {
			continue
		}
		view.rows = append(view.rows, transferRow{group: group, entry: -1})
		if section.collapsed {
			continue
		}
		// Keep the section's time order across hosts, just like the compact card.
		for _, index := range section.members {
			view.rows = append(view.rows, transferRow{group: group, entry: index})
		}
	}
	view.locateFolder(entries)
}

func (state *State) transferFilterLabels() [transferFilterCount]string {
	m := state.messages.Transfers
	return [transferFilterCount]string{m.All, m.Active, m.Ended, m.Failed, m.Waiting, m.Pending}
}

func (state *State) transferDirectionLabel(direction transferDirection) string {
	m := state.messages.Transfers
	return [transferDirectionCount]string{m.AllDirections, m.Upload, m.Download, m.RemoteCopy}[direction]
}

func (state *State) updateTransferSearch() {
	state.updateTransferSearchFor(&state.transfers.transferCenterView)
}

func (state *State) updateTransferSearchFor(view *transferCenterView) {
	query := strings.ToLower(strings.TrimSpace(view.search.Text()))
	if view.query != query {
		view.query, view.scroll = query, 0
		view.details.dismiss()
		state.describeTransferView(view)
	}
}

// captureViewTransferBatch captures the conflicting transfers of one transfer
// window, so its queue can offer the same overwrite/skip choice as the center
// without depending on the center's filters or another window's tasks.
func (state *State) captureViewTransferBatch(view *sftpView, policy sftpclient.ExistingPolicy) transferBatch {
	return state.captureViewTransferBatchFor(view, policy, 0)
}

func (state *State) captureViewTransferBatchFor(view *sftpView, policy sftpclient.ExistingPolicy, preferredID uint64) transferBatch {
	center := &state.transfers
	batch := transferBatch{policy: policy, filter: transferFilterAll, view: view, origin: transferOriginFor(view)}
	var upload uploadBatchRef
	add := func(entry *transferEntry) {
		// A Save As decision applies to just that file. Only conflicts from
		// the same upload batch and captured origin can share an automatic prompt.
		ref := view.uploadBatches[entry.snapshot.ID]
		if len(batch.targets) == 0 {
			upload = ref
			batch.origin = entry.origin
		} else if upload.worker != view.worker || ref != upload || entry.origin != batch.origin {
			return
		}
		batch.targets = append(batch.targets, transferTarget{
			entry.id, entry.owner, entry.owner.worker, entry.snapshot.ID,
			entry.snapshot.QueueOrder, entry.snapshot.QueuedAt,
		})
	}
	if preferredID != 0 {
		if index, ok := center.byTask[transferKey{view, preferredID}]; ok && index >= 0 && index < len(center.entries) {
			entry := &center.entries[index]
			if entry.owner == view && transferRetryEligible(entry, policy != sftpclient.ExistingFail) {
				add(entry)
			}
		}
	}
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.owner != view || (preferredID != 0 && entry.snapshot.ID == preferredID && len(batch.targets) > 0) {
			continue
		}
		if transferRetryEligible(entry, policy != sftpclient.ExistingFail) {
			add(entry)
		}
	}
	m := state.messages.Transfers
	batch.action = m.Replace
	if policy == sftpclient.ExistingResume {
		batch.action = m.Resume
	}
	batch.title = fmt.Sprintf(m.ConfirmBatchFmt, batch.action, len(batch.targets))
	batch.description = fmt.Sprintf(m.BatchScopeFmt, state.messages.SFTPTransferQueue)
	return batch
}

func (state *State) captureTransferBatch(policy sftpclient.ExistingPolicy) transferBatch {
	return state.captureTransferBatchFor(&state.transfers.transferCenterView, policy)
}

func (state *State) captureTransferBatchFor(view *transferCenterView, policy sftpclient.ExistingPolicy) transferBatch {
	center := &state.transfers
	batch := transferBatch{policy: policy, host: view.host, filter: view.filter,
		count: view.count, direction: view.direction, query: strings.TrimSpace(view.search.Text()),
		detached: view.detached != nil, windowScope: view.windowScope}
	for index := range center.entries {
		entry := &center.entries[index]
		if view.shows(entry) && transferRetryEligible(entry, policy != sftpclient.ExistingFail) {
			if entry.snapshot.Conflict == sftpclient.DestinationRemoved {
				batch.removed++
			}
			batch.targets = append(batch.targets, transferTarget{
				entry.id, entry.owner, entry.owner.worker, entry.snapshot.ID,
				entry.snapshot.QueueOrder, entry.snapshot.QueuedAt,
			})
		}
	}
	state.describeTransferBatch(&batch)
	return batch
}

// The captured targets and scope stay fixed; their display follows language and privacy changes.
func (state *State) describeTransferBatch(batch *transferBatch) {
	m := state.messages.Transfers
	batch.action = m.Replace
	if batch.policy == sftpclient.ExistingResume {
		batch.action = m.Resume
	} else if batch.policy == sftpclient.ExistingReplace && batch.removed > 0 {
		batch.action = m.ReplaceOrRecreate
		if batch.removed == len(batch.targets) {
			batch.action = m.Recreate
		}
	}
	batch.title = fmt.Sprintf(m.ConfirmBatchFmt, batch.action, len(batch.targets))
	scope := state.transferScopeLabel(batch.host, batch.detached, batch.windowScope, batch.direction, batch.query, batch.filter, batch.count)
	batch.description = fmt.Sprintf(m.BatchScopeFmt, scope)
}

func (state *State) dispatchTransferBatch(batch transferBatch) {
	state.dispatchTransferBatchFor(&state.transfers.transferCenterView, batch)
}

func (state *State) dispatchTransferBatchFor(view *transferCenterView, batch transferBatch) {
	// Each captured worker is refreshed once before eligibility is checked. A
	// stale UI failure must never revive a canceled task or another retry attempt.
	refreshed := make(map[*sftpView]bool)
	retried := false
	for _, target := range batch.targets {
		if state.transfers.capturedEntry(target) == nil || refreshed[target.owner] {
			continue
		}
		state.refreshSFTPTransfers(target.owner)
		refreshed[target.owner] = true
	}
	for _, target := range batch.targets {
		entry := state.transfers.capturedEntry(target)
		if entry == nil || entry.snapshot.QueueOrder != target.attempt ||
			!transferRetryEligible(entry, batch.policy != sftpclient.ExistingFail) {
			continue
		}
		if batch.view != nil {
			if entry.owner != batch.view {
				continue
			}
		} else if !view.shows(entry) || !transferFilterShows(batch.filter, entry.snapshot) ||
			batch.host != nil && !sameTransferHost(entry.host, batch.host) {
			continue
		}
		policy := batch.policy
		if policy == sftpclient.ExistingFail {
			policy = transferRetryPolicy(entry.snapshot)
		}
		if target.worker.Retry(target.id, policy) {
			retried = true
			target.owner.errorText = ""
			state.refreshTransferLocalTabs(entry)
			target.owner.invalidateDetached()
		}
	}
	if retried && view.filter == transferFilterPending {
		view.filter, view.scroll = transferFilterAll, 0
	}
	for owner := range refreshed {
		state.refreshSFTPTransfers(owner)
	}
	state.describeTransferScope()
	state.invalidateTransferViews()
}

func (state *State) refreshTransferLocalTabs(entry *transferEntry) {
	w := state.sftpWorkspace
	if entry.snapshot.Operation != sftpclient.OperationDownload || w == nil || w.closed ||
		(entry.origin != transferOriginSFTPWorkspace && entry.owner.detached != w) {
		return
	}
	for _, tab := range w.allTabs() {
		if tab.isLocal() {
			tab.localRefresh = true
		}
	}
}

func (center *transferCenter) capturedEntry(target transferTarget) *transferEntry {
	if target.owner == nil || target.owner.worker != target.worker {
		return nil
	}
	index, exists := center.byTask[transferKey{target.owner, target.id}]
	if !exists || index < 0 || index >= len(center.entries) {
		return nil
	}
	entry := &center.entries[index]
	if entry.id != target.entry || entry.owner != target.owner || entry.removed {
		return nil
	}
	return entry
}

func (state *State) clickTransferBulk(id gfx.ID) bool {
	return state.clickTransferBulkFor(&state.transfers.transferCenterView, id)
}

func (state *State) clickTransferBulkFor(view *transferCenterView, id gfx.ID) bool {
	if len(view.batch.targets) > 0 {
		switch id {
		case hitTransfersBulkCancel:
			view.batch = transferBatch{}
		case hitTransfersBulkConfirm:
			batch := view.batch
			view.batch = transferBatch{}
			state.dispatchTransferBatchFor(view, batch)
		case hitTransfersDismiss, hitTransfersClose, hitTransferCenter, hitSFTPDetachedTransfers:
			state.closeTransferView(view)
		}
		return true
	}
	switch id {
	case hitTransfersRetryFailed, hitTransfersSkipVisible, hitTransfersReplaceVisible, hitTransfersResumeVisible:
		policy := sftpclient.ExistingFail
		switch id {
		case hitTransfersSkipVisible:
			policy = sftpclient.ExistingSkip
		case hitTransfersReplaceVisible:
			policy = sftpclient.ExistingReplace
		case hitTransfersResumeVisible:
			policy = sftpclient.ExistingResume
		}
		batch := state.captureTransferBatchFor(view, policy)
		if len(batch.targets) == 0 {
			return true
		}
		view.details.dismiss()
		if policy == sftpclient.ExistingReplace || policy == sftpclient.ExistingResume {
			view.batch = batch
		} else {
			state.dispatchTransferBatchFor(view, batch)
		}
		return true
	}
	return false
}

func transferSnapshotConflict(snapshot sftpclient.TransferSnapshot) bool {
	return snapshot.State == sftpclient.TransferFailed && snapshot.Conflict != sftpclient.NoConflict
}
