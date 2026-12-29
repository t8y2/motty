package workbench

import (
	"cmp"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

// A report describes one multi-selection, independently of the filters and
// the worker's retry history. A folder is one item, just as it is in the queue.
const (
	maxDownloadReports  = 10
	maxDownloadFailures = 10000
)

var downloadSequence, downloadSettlement atomic.Uint64

type downloadReport struct {
	origin          transferOrigin
	server, address string
	settlement      uint64

	label                                                     string
	total, completed, failed, canceled, interrupted, rejected int
	failures                                                  map[int]downloadFailure
	failuresRevision                                          uint64
}

func (r *downloadReport) matchesWindowScope(view *transferCenterView) bool {
	if r == nil {
		return false
	}
	if view == nil || view.detached == nil || view.windowScope == transferScopeAll {
		return true
	}
	return r.origin == transferOriginSFTPWorkspace
}

type downloadFailure struct {
	source, destination, reason string
}

// The original selection index survives a retry, a new worker on reconnect
// and a new entry ID when a tab moves between windows.
type downloadItem struct {
	report *downloadReport
	index  int
	last   sftpclient.TransferState
}

func (item *downloadItem) update(s sftpclient.TransferSnapshot, conflict bool) {
	r := item.report
	if r == nil {
		return
	}
	next := s.State
	if conflict {
		// A destination decision is still outstanding.
		next = sftpclient.TransferQueued
	}
	if next == sftpclient.TransferInterrupted && item.last == sftpclient.TransferFailed {
		// Interrupt also marks settled failures. Keep the actual error until a
		// new attempt starts, instead of replacing it with "interrupted".
		return
	}
	if next == item.last {
		// A fast retry can fail again before a running snapshot is observed.
		if next == sftpclient.TransferFailed {
			r.recordFailure(item.index, downloadFailure{s.Source, s.Destination, s.Error})
		}
		return
	}
	r.count(item.last, -1)
	r.count(next, 1)
	if item.last == sftpclient.TransferFailed {
		r.forget(item.index)
	}
	if next == sftpclient.TransferFailed {
		r.recordFailure(item.index, downloadFailure{s.Source, s.Destination, s.Error})
	}
	item.last = next
}

func (r *downloadReport) count(status sftpclient.TransferState, delta int) {
	switch status {
	case sftpclient.TransferCompleted:
		r.completed += delta
	case sftpclient.TransferFailed:
		r.failed += delta
	case sftpclient.TransferCanceled:
		r.canceled += delta
	case sftpclient.TransferInterrupted:
		r.interrupted += delta
	}
}

func (r *downloadReport) recordFailure(index int, failure downloadFailure) {
	if old, ok := r.failures[index]; ok {
		if old == failure {
			return
		}
	} else if len(r.failures) >= maxDownloadFailures {
		return
	}
	if r.failures == nil {
		r.failures = make(map[int]downloadFailure)
	}
	r.failures[index] = failure
	r.failuresRevision++
}

type downloadHistory struct {
	// The main window sees the full report collection. Detached windows
	// keep only a filtered slice of these same report pointers.
	transferDownloadView
}

func (h *downloadHistory) start(requests []sftpDownloadRequest, origin transferOrigin) *downloadReport {
	if len(requests) < 2 {
		return nil
	}
	dir := filepath.Dir(requests[0].localPath)
	r := &downloadReport{
		origin: origin,
		label:  fmt.Sprintf("#%d · %s · %s", downloadSequence.Add(1), time.Now().Format("15:04:05"), filepath.Base(dir)),
		total:  len(requests),
	}
	if v := requests[0].view; v != nil {
		r.server, r.address = v.transferServer, v.transferAddress
	}
	h.add(r)
	return r
}

func (h *downloadHistory) add(r *downloadReport) {
	if r == nil || slices.Contains(h.reports, r) {
		return
	}
	h.reports = append(h.reports, r)
	h.reportsRevision++
	if !h.reviewing {
		h.selected = r
	}
}

func (r *downloadReport) unfinished() int {
	return r.total - r.completed - r.failed - r.rejected - r.canceled - r.interrupted
}

// Release the binding too: an expired report must not retain thousands of
// paths through one surviving history entry, or reappear after a tab move.
func (center *transferCenter) dropReports(drop func(*downloadReport) bool) {
	h := &center.downloads
	before := len(h.reports)
	h.reports = slices.DeleteFunc(h.reports, drop)
	if before == len(h.reports) {
		return
	}
	h.reportsRevision++
	if !slices.Contains(h.reports, h.selected) {
		h.reviewing = false
		h.selected = nil
		if len(h.reports) > 0 {
			h.selected = h.reports[len(h.reports)-1]
		}
	}
	for i := range center.entries {
		item := &center.entries[i].download
		if item.report != nil && !slices.Contains(h.reports, item.report) {
			*item = downloadItem{}
		}
	}
}

func (center *transferCenter) trimDownloadReports() {
	center.trimDownloadReportsExcept(nil)
}

func (center *transferCenter) trimDownloadReportsExcept(protected *downloadReport) {
	h := &center.downloads
	// Keep insertion order for the picker. A slow batch can settle last,
	// including in the same clock tick as the batch that preceded it.
	settled := 0
	for _, r := range h.reports {
		if r.unfinished() != 0 {
			r.settlement = 0
			continue
		}
		if r.settlement == 0 {
			r.settlement = downloadSettlement.Add(1)
		}
		settled++
	}
	excess := settled - maxDownloadReports
	if excess <= 0 {
		return
	}
	candidates := make([]*downloadReport, 0, settled)
	for _, r := range h.reports {
		if r.settlement != 0 && r != protected && !(h.reviewing && r == h.selected) {
			candidates = append(candidates, r)
		}
	}
	slices.SortFunc(candidates, func(a, b *downloadReport) int { return cmp.Compare(a.settlement, b.settlement) })
	cutoff := candidates[excess-1].settlement
	center.dropReports(func(r *downloadReport) bool {
		return r.settlement != 0 && r.settlement <= cutoff && r != protected && !(h.reviewing && r == h.selected)
	})
}

func (dv *transferDownloadView) refreshRows() {
	dv.rows = slices.Sorted(maps.Keys(dv.selected.failures))
	dv.rowsRevision = dv.selected.failuresRevision
}

func (r *downloadReport) forget(index int) {
	if r == nil {
		return
	}
	delete(r.failures, index)
	r.failuresRevision++
}

func (state *State) downloadViewFor(view *transferCenterView) *transferDownloadView {
	if view == nil || view.detached == nil {
		return &state.transfers.downloads.transferDownloadView
	}
	return &view.downloadView
}

// Sync at collection or scope changes. Drawing the picker must not change
// a manual selection or consume another window's failure updates.
func (state *State) syncTransferDownloadView(view *transferCenterView) {
	if view == nil || view.detached == nil {
		return
	}
	dv, h := &view.downloadView, &state.transfers.downloads
	if dv.reportsRevision == h.reportsRevision && dv.scope == view.windowScope {
		return
	}
	var latest *downloadReport
	for i := len(h.reports) - 1; i >= 0; i-- {
		if h.reports[i].matchesWindowScope(view) {
			latest = h.reports[i]
			break
		}
	}
	follow := !dv.reviewing && dv.scope == view.windowScope && !slices.Contains(dv.reports, latest)
	dv.reportsRevision, dv.scope = h.reportsRevision, view.windowScope
	clear(dv.reports)
	dv.reports = dv.reports[:0]
	for _, r := range h.reports {
		if r.matchesWindowScope(view) {
			dv.reports = append(dv.reports, r)
		}
	}
	if !slices.Contains(dv.reports, dv.selected) {
		dv.reviewing = false
		dv.selected = latest
		dv.rows = nil
		dv.list = ui.ListState{}
	} else if follow {
		dv.selected = latest
	}
}

func (state *State) transferDownloadSelected(view *transferCenterView) *downloadReport {
	return state.downloadViewFor(view).selected
}

func (state *State) transferDownloadReviewing(view *transferCenterView) bool {
	return state.downloadViewFor(view).reviewing
}

func (state *State) reviewTransferDownloadFailures(view *transferCenterView) {
	dv := state.downloadViewFor(view)
	if dv.selected == nil {
		return
	}
	view.details.dismiss()
	dv.reviewing = true
	dv.list = ui.ListState{Key: func(i int) int { return dv.rows[i] }}
	dv.refreshRows()
}

func (state *State) stopTransferDownloadReview(view *transferCenterView) {
	state.downloadViewFor(view).reviewing = false
}

func (view *transferCenterView) unfiltered() bool {
	if view.detached != nil && view.windowScope != transferScopeAll {
		return false
	}
	return view.host == nil && view.direction == transferAnyDirection && view.filter == transferFilterAll && view.query == ""
}

func (state *State) transferViewCanClear(view *transferCenterView) bool {
	if view.visibleEnded > 0 {
		return true
	}
	if view.unfiltered() && state.transfers.historyTrimmed {
		return true
	}
	if view.host == nil && view.direction == transferAnyDirection && view.filter == transferFilterAll && view.query == "" {
		return slices.ContainsFunc(state.transfers.downloads.reports, func(r *downloadReport) bool {
			return r.unfinished() == 0 && r.matchesWindowScope(view)
		})
	}
	return false
}

func (center *transferCenter) canClear() bool {
	return center.visibleEnded > 0 || center.unfiltered() && (center.historyTrimmed || slices.ContainsFunc(center.downloads.reports, func(r *downloadReport) bool { return r.unfinished() == 0 }))
}
