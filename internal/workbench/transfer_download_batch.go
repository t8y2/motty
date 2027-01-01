package workbench

import (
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

var downloadSequence atomic.Uint64

type downloadReport struct {
	server, address  string
	filenameEncoding string
	settledAt        time.Time

	label                                                     string
	total, completed, failed, canceled, interrupted, rejected int
	failures                                                  map[int]downloadFailure
	changed                                                   bool
}

type downloadFailure struct {
	source, destination, reason, autoHostDir string
}

// The original selection index survives a retry, a new worker on reconnect
// and a new entry ID when a tab moves between windows.
type downloadItem struct {
	report      *downloadReport
	index       int
	last        sftpclient.TransferState
	autoHostDir string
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
	if next != item.last {
		r.count(item.last, -1)
		r.count(next, 1)
		if item.last == sftpclient.TransferFailed {
			r.forget(item.index)
		}
		item.last = next
	}
	// A fast retry can fail again before a running snapshot is observed.
	if next == sftpclient.TransferFailed {
		r.recordFailure(item.index, downloadFailure{
			source: s.Source, destination: s.Destination, reason: s.Error, autoHostDir: item.autoHostDir,
		})
	}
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
	r.changed = true
}

type downloadHistory struct {
	reports   []*downloadReport
	selected  *downloadReport
	reviewing bool
	rows      []int
	list      ui.ListState
}

func (h *downloadHistory) start(requests []sftpDownloadRequest) *downloadReport {
	if len(requests) < 2 {
		return nil
	}
	dir := filepath.Dir(requests[0].localPath)
	r := &downloadReport{
		label: fmt.Sprintf("#%d · %s · %s", downloadSequence.Add(1), time.Now().Format("15:04:05"), filepath.Base(dir)),
		total: len(requests),
	}
	if v := requests[0].view; v != nil {
		r.server, r.address, r.filenameEncoding = v.transferServer, v.transferAddress, v.filenameEncoding
	}
	h.add(r)
	return r
}

func (h *downloadHistory) add(r *downloadReport) {
	if r == nil || slices.Contains(h.reports, r) {
		return
	}
	h.reports = append(h.reports, r)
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
	h := &center.downloads
	// Retain the ten most recently settled selections. A slow batch can
	// finish after many newer ones have already left the queue.
	settled := 0
	for _, r := range h.reports {
		if r.unfinished() != 0 {
			r.settledAt = time.Time{}
			continue
		}
		if r.settledAt.IsZero() {
			r.settledAt = time.Now()
		}
		settled++
	}
	if settled <= maxDownloadReports {
		return
	}
	slices.SortStableFunc(h.reports, func(a, b *downloadReport) int { return a.settledAt.Compare(b.settledAt) })
	center.dropReports(func(r *downloadReport) bool {
		if settled <= maxDownloadReports || r.settledAt.IsZero() || (r == h.selected && h.reviewing) {
			return false
		}
		settled--
		return true
	})
}

func (h *downloadHistory) review() {
	h.reviewing = true
	h.list = ui.ListState{Key: func(i int) int { return h.rows[i] }}
	h.refreshRows()
}

func (h *downloadHistory) refreshRows() {
	h.selected.changed = false
	h.rows = slices.Sorted(maps.Keys(h.selected.failures))
}

func (r *downloadReport) forget(index int) {
	if r == nil {
		return
	}
	delete(r.failures, index)
	r.changed = true
}

func (center *transferCenter) unfiltered() bool {
	return center.host == nil && center.direction == transferAnyDirection && center.filter == transferFilterAll && center.query == ""
}

func (center *transferCenter) canClear() bool {
	return center.visibleEnded > 0 || center.unfiltered() && (center.historyTrimmed || slices.ContainsFunc(center.downloads.reports, func(r *downloadReport) bool { return r.unfinished() == 0 }))
}
