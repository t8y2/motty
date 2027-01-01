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
	catalog, address, label string
	unknown                 uint64
}

func newTransferHost(server, address string) *transferHost {
	id := transferConnectionIDs.Add(1)
	return &transferHost{unknown: id, label: fmt.Sprintf("%s (%s) #%d", server, address, id)}
}

func transferHostFor(session *Session) *transferHost {
	server := session.host.Label
	if server == "" {
		server = session.Title
	}
	if session.Address == "" || session.promptCredentials {
		return newTransferHost(server, session.Address)
	}
	label := server + " (" + session.Address + ")"
	if session.host.CatalogID != "" {
		label += " #" + session.host.CatalogID
	}
	return &transferHost{catalog: session.host.CatalogID, address: session.Address, label: label}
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
	title, description, action string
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

// The compact card summarizes all transfers. Saved filters and collapsed groups
// belong to the full history and must not suppress automatic progress notices.
func (state *State) openTransferCenterForQueued() {
	center := &state.transfers
	if state.sftpTransferAutoOpenOff || center.open {
		return
	}
	center.open, center.compact, center.scroll = true, true, 0
}

// detachedOriginForView returns the detached dual-pane SFTP window owning
// source, or nil when the view belongs to the main window (side panel,
// terminal, or a currently docked dual-pane workspace).
func detachedOriginForView(source *sftpView) *sftpWindow {
	if source == nil {
		return nil
	}
	return detachedOriginForWindow(source.detached)
}

func detachedOriginForWindow(w *sftpWindow) *sftpWindow {
	if w == nil || w.closed || !w.detached {
		return nil
	}
	return w
}

// notifyTransferQueued routes newly queued transfers to the originating window.
// Transfers started from a detached dual-pane files window are recorded in the
// main window's transfer center silently (never waking its popup) and shown in
// the detached window's bottom transfer dock instead.
func (state *State) notifyTransferQueued(source *sftpView) {
	state.notifyTransferQueuedFrom(detachedOriginForView(source))
}

func (state *State) notifyTransferQueuedFrom(origin *sftpWindow) {
	if w := detachedOriginForWindow(origin); w != nil {
		if w.transferDock.collapsed {
			w.transferDock.collapsed = false
			if w.owner != nil {
				w.owner.save()
			}
		}
		w.invalidate()
		return
	}
	state.transfers.host = nil
	state.openTransferCenterForQueued()
}

func (state *State) showTransferConflict(view *sftpView) {
	center := &state.transfers
	center.details.dismiss()
	state.applyPendingTransferConflicts(view, 0)
	if state.pruneTransferConflict(view) {
		view.invalidateDetached()
		state.invalidateTransferDocks()
		return
	}
	view.conflictPrompt = state.captureViewTransferBatch(view, sftpclient.ExistingReplace)
	if len(view.conflictPrompt.targets) > 0 {
		view.conflictPrompt.pending = state.captureViewBatchPending(view, view.conflictPrompt.targets)
		view.invalidateDetached()
		state.invalidateTransferDocks()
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
	center, m := &state.transfers, state.messages.Transfers
	center.hosts = center.hosts[:0]
	center.hasEntries = false
	center.count, center.visibleActive, center.visibleEnded, center.retryCount, center.conflictCount = 0, 0, 0, 0, 0
	center.pausable, center.paused = 0, 0
	for _, group := range transferGroups {
		center.groups[group].members = center.groups[group].members[:0]
	}
	matched := 0
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.removed {
			continue
		}
		center.hasEntries = true
		if entry.host != nil && !slices.ContainsFunc(center.hosts, func(host *transferHost) bool { return sameTransferHost(host, entry.host) }) {
			center.hosts = append(center.hosts, entry.host)
		}
		if !center.matches(entry) {
			continue
		}
		matched++
		group := transferEntryGroup(entry)
		center.groups[group].members = append(center.groups[group].members, index)
		if center.filter != transferFilterAll && center.filter != group {
			continue
		}
		center.count++
		if transferActive(entry.snapshot) {
			center.visibleActive++
			switch {
			case entry.snapshot.State == sftpclient.TransferPaused:
				center.paused++
			case entry.snapshot.Operation == sftpclient.OperationDirectCopy:
				// A running server-run copy honors no pause; bulk pause skips it.
			default:
				center.pausable++
			}
		} else {
			center.visibleEnded++
		}
		if transferRetryEligible(entry, false) {
			center.retryCount++
		}
		if transferRetryEligible(entry, true) {
			center.conflictCount++
		}
	}
	if center.host != nil && !slices.ContainsFunc(center.hosts, func(host *transferHost) bool { return sameTransferHost(host, center.host) }) {
		center.hosts = append(center.hosts, center.host)
	}
	center.hostChoices = append(center.hostChoices[:0], nil)
	center.hostChoices = append(center.hostChoices, center.hosts...)
	center.hostLabel = m.AllHosts
	if center.host != nil {
		center.hostLabel = center.host.label
	}
	labels := state.transferFilterLabels()
	center.groups[transferFilterAll].count = strconv.Itoa(matched)
	for _, group := range transferGroups {
		section := &center.groups[group]
		section.count = strconv.Itoa(len(section.members))
		section.label = labels[group] + " (" + section.count + ")"
		slices.SortFunc(section.members, func(a, b int) int {
			return compareTransferOrder(group, &center.entries[a], &center.entries[b])
		})
	}
	scope := center.hostLabel
	if center.direction != transferAnyDirection {
		scope += " · " + state.transferDirectionLabel(center.direction)
	}
	if center.query != "" {
		scope += " · " + strings.TrimSpace(center.search.Text())
	}
	center.scopeLabel = fmt.Sprintf(m.ScopeFmt, scope, labels[center.filter], center.count)
	center.cancelLabel, center.clearLabel = m.CancelAll, m.Clear
	center.pauseLabel = m.PauseAll
	if center.pausable == 0 && center.paused > 0 {
		center.pauseLabel = m.ResumeAll
	}
	if center.host != nil || center.filter != transferFilterAll || center.direction != transferAnyDirection || center.query != "" {
		center.cancelLabel, center.clearLabel = m.CancelVisible, m.ClearVisible
		center.pauseLabel = m.PauseVisible
		if center.pausable == 0 && center.paused > 0 {
			center.pauseLabel = m.ResumeVisible
		}
	}
	center.retryLabel = fmt.Sprintf(m.RetryFailedFmt, center.retryCount)
	center.conflictLabel = fmt.Sprintf(m.ConflictCountFmt, center.conflictCount)
	center.rebuildRows()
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

func (center *transferCenter) rebuildRows() {
	center.rows = center.rows[:0]
	for _, group := range transferGroups {
		section := &center.groups[group]
		if len(section.members) == 0 || center.filter != transferFilterAll && center.filter != group {
			continue
		}
		center.rows = append(center.rows, transferRow{group: group, entry: -1})
		if section.collapsed {
			continue
		}
		// Keep the section's time order across hosts, just like the compact card.
		for _, index := range section.members {
			center.rows = append(center.rows, transferRow{group: group, entry: index})
		}
	}
	center.locateFolder()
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
	center := &state.transfers
	query := strings.ToLower(strings.TrimSpace(center.search.Text()))
	if center.query != query {
		center.query, center.scroll = query, 0
		center.details.dismiss()
		state.describeTransferScope()
	}
}

// captureViewTransferBatch captures the conflicting transfers of one transfer
// window, so its queue can offer the same overwrite/skip choice as the center
// without depending on the center's filters or another window's tasks.
func (state *State) captureViewTransferBatch(view *sftpView, policy sftpclient.ExistingPolicy) transferBatch {
	center := &state.transfers
	batch := transferBatch{policy: policy, filter: transferFilterAll, view: view}
	var upload uploadBatchRef
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.owner != view {
			continue
		}
		if transferRetryEligible(entry, policy != sftpclient.ExistingFail) {
			// A Save As decision applies to just that file. Only conflicts
			// from the same upload batch can share an automatic prompt.
			ref := view.uploadBatches[entry.snapshot.ID]
			if len(batch.targets) == 0 {
				upload = ref
			} else if upload.worker != view.worker || ref != upload {
				continue
			}
			batch.targets = append(batch.targets, transferTarget{
				entry.id, entry.owner, entry.owner.worker, entry.snapshot.ID,
				entry.snapshot.QueueOrder, entry.snapshot.QueuedAt,
			})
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
	center := &state.transfers
	batch := transferBatch{policy: policy, host: center.host, filter: center.filter}
	removed := 0
	for index := range center.entries {
		entry := &center.entries[index]
		if center.shows(entry) && transferRetryEligible(entry, policy != sftpclient.ExistingFail) {
			if entry.snapshot.Conflict == sftpclient.DestinationRemoved {
				removed++
			}
			batch.targets = append(batch.targets, transferTarget{
				entry.id, entry.owner, entry.owner.worker, entry.snapshot.ID,
				entry.snapshot.QueueOrder, entry.snapshot.QueuedAt,
			})
		}
	}
	m := state.messages.Transfers
	batch.action = m.Replace
	if policy == sftpclient.ExistingResume {
		batch.action = m.Resume
	} else if policy == sftpclient.ExistingReplace && removed > 0 {
		batch.action = m.ReplaceOrRecreate
		if removed == len(batch.targets) {
			batch.action = m.Recreate
		}
	}
	batch.title = fmt.Sprintf(m.ConfirmBatchFmt, batch.action, len(batch.targets))
	batch.description = fmt.Sprintf(m.BatchScopeFmt, center.scopeLabel)
	return batch
}

func (state *State) dispatchTransferBatch(batch transferBatch) {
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
		} else if !state.transfers.shows(entry) || !transferFilterShows(batch.filter, entry.snapshot) ||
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
			if target.owner.detached != nil && entry.snapshot.Operation == sftpclient.OperationDownload {
				for _, tab := range target.owner.detached.allTabs() {
					if tab.isLocal() {
						tab.localRefresh = true
					}
				}
			}
			target.owner.invalidateDetached()
		}
	}
	if retried && state.transfers.filter == transferFilterPending {
		state.transfers.filter, state.transfers.scroll = transferFilterAll, 0
	}
	for owner := range refreshed {
		state.refreshSFTPTransfers(owner)
	}
	state.describeTransferScope()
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
	center := &state.transfers
	if len(center.batch.targets) > 0 {
		switch id {
		case hitTransfersBulkCancel:
			center.batch = transferBatch{}
		case hitTransfersBulkConfirm:
			batch := center.batch
			center.batch = transferBatch{}
			state.dispatchTransferBatch(batch)
		case hitTransfersDismiss, hitTransfersClose, hitTransferCenter:
			center.close()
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
		batch := state.captureTransferBatch(policy)
		if len(batch.targets) == 0 {
			return true
		}
		center.details.dismiss()
		if policy == sftpclient.ExistingReplace || policy == sftpclient.ExistingResume {
			center.batch = batch
		} else {
			state.dispatchTransferBatch(batch)
		}
		return true
	}
	return false
}

func transferSnapshotConflict(snapshot sftpclient.TransferSnapshot) bool {
	return snapshot.State == sftpclient.TransferFailed && snapshot.Conflict != sftpclient.NoConflict
}
