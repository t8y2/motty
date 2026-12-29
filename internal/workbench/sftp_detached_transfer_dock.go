package workbench

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/workbench/icons"
)

const (
	sftpTransferDockDefaultHeight     = float32(200)
	sftpTransferDockMinHeight         = float32(112)
	sftpTransferDockMinUpperHeight    = float32(180)
	sftpTransferDockCollapsedHeight   = float32(32)
	sftpTransferDockHeaderHeight      = float32(32)
	sftpTransferDockTableHeaderHeight = float32(24)
	sftpTransferDockRowHeight         = float32(32)
	sftpTransferDockFooterHeight      = float32(24)
	sftpTransferDockSplitThickness    = float32(1)
	sftpTransferDockScrollbarSize     = float32(8)
)

const (
	dockFilterAll = iota
	dockFilterRunning
	dockFilterWaiting
	dockFilterAttention
	dockFilterEnded
	dockFilterCount
)

var dockFilterChoices = [dockFilterCount]int{
	dockFilterAll,
	dockFilterRunning,
	dockFilterWaiting,
	dockFilterAttention,
	dockFilterEnded,
}

var (
	sftpTransferDockHits             = tree.Feature("sftp-transfer-dock")
	hitSFTPTransferDockSplit         = tree.ID(sftpTransferDockHits, "split")
	hitSFTPTransferDockToggle        = tree.ID(sftpTransferDockHits, "toggle")
	hitSFTPTransferDockSearch        = tree.ID(sftpTransferDockHits, "search")
	hitSFTPTransferDockPause         = tree.ID(sftpTransferDockHits, "pause-all")
	hitSFTPTransferDockRetry         = tree.ID(sftpTransferDockHits, "retry-failed")
	hitSFTPTransferDockClear         = tree.ID(sftpTransferDockHits, "clear")
	hitSFTPTransferDockList          = tree.ID(sftpTransferDockHits, "list")
	hitSFTPTransferDockDetailCard    = tree.ID(sftpTransferDockHits, "details-card")
	hitSFTPTransferDockDetailDismiss = tree.ID(sftpTransferDockHits, "details-dismiss")
	hitSFTPTransferDockRow           = tree.Sub(sftpTransferDockHits, tree.Name("row"))
	hitSFTPTransferDockRowPlay       = tree.Sub(sftpTransferDockHits, tree.Name("row-pause"))
	hitSFTPTransferDockRowStop       = tree.Sub(sftpTransferDockHits, tree.Name("row-cancel"))
	hitSFTPTransferDockRowTry        = tree.Sub(sftpTransferDockHits, tree.Name("row-retry"))
	hitSFTPTransferDockRowRep        = tree.Sub(sftpTransferDockHits, tree.Name("row-replace"))
	hitSFTPTransferDockRowSkip       = tree.Sub(sftpTransferDockHits, tree.Name("row-skip"))
	hitSFTPTransferDockRowOpen       = tree.Sub(sftpTransferDockHits, tree.Name("row-reveal"))
	hitSFTPTransferDockRowDel        = tree.Sub(sftpTransferDockHits, tree.Name("row-remove"))
)

// dockEntryRef locates a transfer entry owned by either this window's State or
// a sibling State (e.g., cross-window clipboard download into this detached
// workspace) without duplicating transfer state.
type dockEntryRef struct {
	state   *State
	index   int
	entryID int
}

// dockRowTarget captures the exact task identity presented on a dock row so
// row actions reject stale or out-of-order updates instead of acting on a
// different transfer or retry attempt.
type dockRowTarget struct {
	state    *State
	entryID  int
	owner    *sftpView
	worker   *sftpclient.Worker
	taskID   uint64
	attempt  uint64
	conflict bool
}

// sftpTransferDock holds the presentation state of the Xftp-style bottom
// transfer table rendered inside a detached dual-pane SFTP window.
type sftpTransferDock struct {
	split              ui.SplitterState
	splitSpan          float32
	splitPos           float32
	splitDrag          bool
	height             float32
	collapsed          bool
	bounds             gfx.Rect
	filter             int
	filterScope        gfx.Scope
	search             ui.Field
	query              string
	selectedID         int
	details            transferDetails
	listState          ui.ListState
	listBox            ui.Box
	pendingScrollReset bool
	lastScrollOffset   float32
	rows               []dockEntryRef
	targets            map[int]dockRowTarget
	pressedID          gfx.ID
	pressedTarget      *dockRowTarget
	counts             [dockFilterCount]int
	runningCount       int
	activeCount        int
	pausable           int
	paused             int
	failedCount        int
	endedCount         int
	totalRate          int64
	runningDone        int64
	runningTotal       int64
	knownTotal         bool
	rowWidth           float32
}

func (d *sftpTransferDock) clearPressed() {
	d.pressedID = gfx.ID{}
	d.pressedTarget = nil
}

// dropState immediately scrubs cached references to a departing sibling State
// so minimized or occluded detached windows do not retain closed States until
// their next repaint.
func (d *sftpTransferDock) dropState(closed *State) {
	if closed == nil {
		return
	}
	kept := d.rows[:0]
	for _, ref := range d.rows {
		if ref.state != closed {
			kept = append(kept, ref)
		}
	}
	clear(d.rows[len(kept):])
	d.rows = kept
	for id, target := range d.targets {
		if target.state == closed {
			delete(d.targets, id)
		}
	}
	if d.pressedTarget != nil && d.pressedTarget.state == closed {
		d.clearPressed()
	}
}

func (d *sftpTransferDock) clearTransient() {
	clear(d.rows)
	d.rows = nil
	d.targets = nil
	d.clearPressed()
	d.bounds = gfx.Rect{}
	d.filterScope = 0
	d.pendingScrollReset = false
	d.lastScrollOffset = 0
	d.splitSpan, d.splitPos, d.splitDrag = 0, 0, false
	d.details.dismiss()
	d.details.hoverWidth, d.details.currentWidth = 0, 0
}

func (d *sftpTransferDock) ensureHeight() float32 {
	if d.height <= 0 {
		d.height = sftpTransferDockDefaultHeight
	}
	return d.height
}

func (d *sftpTransferDock) clampedHeight(bodyHeight float32) (upper, dock float32, showSplit bool) {
	if bodyHeight <= 0 {
		return 0, 0, false
	}
	if d.collapsed {
		dock = min(sftpTransferDockCollapsedHeight, bodyHeight)
		upper = max(bodyHeight-dock, 0)
		return upper, dock, false
	}
	usable := max(bodyHeight-sftpTransferDockSplitThickness, 0)
	minUpper := sftpTransferDockMinUpperHeight
	minDock := sftpTransferDockMinHeight
	if usable < minUpper+minDock {
		if usable <= 0 {
			return 0, 0, false
		}
		minUpper = usable * 0.55
		minDock = usable - minUpper
	}
	preferred := d.ensureHeight()
	dock = min(max(preferred, minDock), max(minDock, usable-minUpper))
	upper = max(usable-dock, 0)
	return upper, dock, true
}

// syncSplit reconciles ui.Splitter position with the dock's stored height.
// It returns true when the height changed outside an active pointer drag
// (e.g., via keyboard arrow adjustment) so the caller can persist it.
func (d *sftpTransferDock) syncSplit(bodyHeight float32) bool {
	if d.collapsed || bodyHeight <= 0 {
		d.splitSpan, d.splitPos = 0, 0
		return false
	}
	usable := max(bodyHeight-sftpTransferDockSplitThickness, 0)
	changedOutOfDrag := false
	if d.splitSpan > 0 && d.split.Pos != d.splitPos {
		prev := d.height
		nextDock := usable - d.split.Pos
		minUpper := sftpTransferDockMinUpperHeight
		minDock := sftpTransferDockMinHeight
		if usable < minUpper+minDock {
			minUpper = usable * 0.55
			minDock = usable - minUpper
		}
		d.height = min(max(nextDock, minDock), max(minDock, usable-minUpper))
		if d.height != prev && !d.split.Dragging() && !d.splitDrag {
			changedOutOfDrag = true
		}
	}
	upper, _, _ := d.clampedHeight(bodyHeight)
	d.splitSpan = usable
	d.splitPos = upper
	d.split.Pos = upper
	return changedOutOfDrag
}

func (d *sftpTransferDock) resetHeight(state *State) {
	d.height = sftpTransferDockDefaultHeight
	d.collapsed = false
	d.splitSpan, d.splitPos = 0, 0
	if state != nil {
		state.save()
	}
}

func (w *sftpWindow) transferDockHitInside(x, y float32) bool {
	if w == nil || !w.detached {
		return false
	}
	return w.transferDock.bounds.Width > 0 && w.transferDock.bounds.Height > 0 &&
		pointInRect(x, y, w.transferDock.bounds)
}

func (w *sftpWindow) isDockTarget(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	if tree.Within(id.Scope(), sftpTransferDockHits) {
		return true
	}
	return w != nil && w.transferDock.filterScope != 0 && tree.Within(id.Scope(), w.transferDock.filterScope)
}

// hasActivePointerCapture reports whether any upper-pane drag, marquee,
// subtab reorder, tree scrollbar drag, or column resize is currently armed or
// active so pointer Move/Up/Exit events over the dock still reach its owner.
func (w *sftpWindow) hasActivePointerCapture() bool {
	if w == nil {
		return false
	}
	return w.drag.armed || w.drag.active ||
		w.subtabDrag.armed || w.subtabDrag.active ||
		w.marquee.armed || w.marquee.active ||
		w.ui.columnDragging[0] || w.ui.columnDragging[1] ||
		w.ui.columnReorder[0].state.Dragging() || w.ui.columnReorder[1].state.Dragging() ||
		w.ui.treeBarDrag != 0
}

// captureDockPress freezes the exact presented target on PointerDown so a
// repaint between press and release cannot retarget a conflict overwrite or
// row action to a newer retry attempt.
func (w *sftpWindow) captureDockPress(id gfx.ID) {
	dock := &w.transferDock
	dock.clearPressed()
	if id.IsZero() {
		return
	}
	scope := id.Scope()
	switch scope {
	case hitSFTPTransferDockRowPlay, hitSFTPTransferDockRowStop, hitSFTPTransferDockRowTry,
		hitSFTPTransferDockRowRep, hitSFTPTransferDockRowSkip, hitSFTPTransferDockRowOpen, hitSFTPTransferDockRowDel:
		if target, ok := dock.targets[item(id)]; ok {
			copied := target
			dock.pressedID = id
			dock.pressedTarget = &copied
		}
	}
}

func (w *sftpWindow) dockStates() []*State {
	if w == nil || w.owner == nil {
		return nil
	}
	states := []*State{w.owner}
	for _, sibling := range w.owner.dropStates() {
		if sibling != nil && sibling != w.owner && !slices.Contains(states, sibling) {
			states = append(states, sibling)
		}
	}
	return states
}

// detachTransferOrigin clears originWindow references pointing at w across all
// states in the window group so closing a window cannot retain it in history.
func (w *sftpWindow) detachTransferOrigin() {
	for _, st := range w.dockStates() {
		for index := range st.transfers.entries {
			if st.transfers.entries[index].originWindow == w {
				st.transfers.entries[index].originWindow = nil
			}
		}
	}
}

// dockEntryClearable reports whether an entry can be removed by bulk Clear
// History. Active transfers, unresolved conflicts, and interrupted tasks
// awaiting reconnect takeover are preserved.
func dockEntryClearable(entry *transferEntry) bool {
	if entry == nil || entry.removed || entry.conflict {
		return false
	}
	if transferActive(entry.snapshot) || entry.snapshot.State == sftpclient.TransferInterrupted {
		return false
	}
	return true
}

func (w *sftpWindow) collectTransferDockEntries() {
	dock := &w.transferDock
	clear(dock.rows)
	dock.rows = dock.rows[:0]
	dock.counts = [dockFilterCount]int{}
	dock.runningCount, dock.activeCount = 0, 0
	dock.pausable, dock.paused = 0, 0
	dock.failedCount, dock.endedCount = 0, 0
	dock.totalRate, dock.runningDone, dock.runningTotal = 0, 0, 0
	dock.knownTotal = true
	if dock.targets == nil {
		dock.targets = make(map[int]dockRowTarget)
	} else {
		clear(dock.targets)
	}

	states := w.dockStates()
	if len(states) == 0 {
		return
	}

	q := strings.ToLower(strings.TrimSpace(dock.query))
	var all []dockEntryRef
	for _, st := range states {
		for index := range st.transfers.entries {
			entry := &st.transfers.entries[index]
			if entry.removed || entry.originWindow != w {
				continue
			}
			dock.counts[dockFilterAll]++
			group := dockEntryFilterGroup(entry)
			dock.counts[group]++

			if transferActive(entry.snapshot) {
				dock.activeCount++
				switch {
				case entry.snapshot.State == sftpclient.TransferRunning:
					dock.runningCount++
					dock.totalRate += entry.snapshot.BytesPerSecond
					dock.runningDone += entry.snapshot.BytesDone
					if entry.snapshot.BytesTotal > 0 {
						dock.runningTotal += entry.snapshot.BytesTotal
					} else {
						dock.knownTotal = false
					}
					if entry.snapshot.Operation != sftpclient.OperationDirectCopy {
						dock.pausable++
					}
				case entry.snapshot.State == sftpclient.TransferPaused:
					dock.paused++
				default:
					if entry.snapshot.Operation != sftpclient.OperationDirectCopy {
						dock.pausable++
					}
				}
			} else if dockEntryClearable(entry) {
				dock.endedCount++
			}
			if transferRetryEligible(entry, false) {
				dock.failedCount++
			}

			if dock.filter != dockFilterAll && dock.filter != group {
				continue
			}
			if q != "" {
				// Always apply the rendering window's host privacy state so
				// cross-window entries never leak unmasked hostnames.
				liveHost := strings.ToLower(w.owner.transferRowHost(entry))
				if !strings.Contains(entry.searchTitle, q) && !strings.Contains(liveHost, q) {
					continue
				}
			}
			all = append(all, dockEntryRef{state: st, index: index, entryID: entry.id})
		}
	}

	slices.SortFunc(all, func(a, b dockEntryRef) int {
		left := &a.state.transfers.entries[a.index]
		right := &b.state.transfers.entries[b.index]
		lg, rg := transferEntryGroup(left), transferEntryGroup(right)
		if lg != rg {
			return compactTransferGroupRank(lg) - compactTransferGroupRank(rg)
		}
		return compareTransferOrder(lg, left, right)
	})
	dock.rows = append(dock.rows, all...)
	if dock.runningCount == 0 {
		dock.knownTotal = false
	}
	for _, ref := range dock.rows {
		entry := &ref.state.transfers.entries[ref.index]
		var worker *sftpclient.Worker
		if entry.owner != nil {
			worker = entry.owner.worker
		}
		dock.targets[entry.id] = dockRowTarget{
			state:    ref.state,
			entryID:  entry.id,
			owner:    entry.owner,
			worker:   worker,
			taskID:   entry.snapshot.ID,
			attempt:  entry.snapshot.QueueOrder,
			conflict: entry.conflict,
		}
	}
}

func dockEntryFilterGroup(entry *transferEntry) int {
	if entry.conflict {
		return dockFilterAttention
	}
	switch entry.snapshot.State {
	case sftpclient.TransferRunning, sftpclient.TransferPaused:
		return dockFilterRunning
	case sftpclient.TransferQueued:
		return dockFilterWaiting
	case sftpclient.TransferFailed:
		return dockFilterAttention
	default:
		return dockFilterEnded
	}
}

func (w *sftpWindow) dockFilterLabel(choice int, withCount bool) string {
	m := w.owner.messages.Transfers
	var base string
	switch choice {
	case dockFilterRunning:
		base = m.Active
	case dockFilterWaiting:
		base = m.Waiting
	case dockFilterAttention:
		base = m.DockAttention
	case dockFilterEnded:
		base = m.Ended
	default:
		base = m.All
	}
	if !withCount || choice < 0 || choice >= dockFilterCount {
		return base
	}
	return fmt.Sprintf("%s (%d)", base, w.transferDock.counts[choice])
}

func (w *sftpWindow) declareDetachedTransferDock(bounds gfx.Rect) {
	if w == nil || w.owner == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		w.transferDock.bounds = gfx.Rect{}
		w.transferDock.details.dismiss()
		return
	}
	state, dock := w.owner, &w.transferDock
	pal, m := state.pal, state.messages.Transfers
	dock.bounds = bounds
	dock.details.beginPaint()

	// Synchronize search editor text before collecting rows so typing filters
	// immediately on the very same paint frame and schedules scroll reset.
	if nextQuery := strings.TrimSpace(dock.search.Text()); nextQuery != dock.query {
		dock.query = nextQuery
		dock.pendingScrollReset = true
		dock.details.dismiss()
	}
	w.collectTransferDockEntries()

	if dock.listState.Key == nil {
		dock.listState.Key = func(index int) int {
			if index < 0 || index >= len(dock.rows) {
				return -1 - index
			}
			return dock.rows[index].entryID
		}
	}

	controlBg := state.sftpPaneControlBg()
	divider := state.sftpPaneDivider()
	canvas := ui.Canvas()

	// Measure localized header strings dynamically so longer locales (such as
	// Russian) downgrade gracefully to icon buttons / omit summary instead of
	// ever clipping the Retry or Clear buttons.
	pauseGlyph, pauseLabel := uint8(iconPause), m.PauseAll
	if dock.pausable == 0 && dock.paused > 0 {
		pauseGlyph, pauseLabel = iconPlay, m.ResumeAll
	}
	pauseDisabled := dock.pausable == 0 && dock.paused == 0
	retryLabel := ""
	if dock.failedCount > 0 {
		retryLabel = fmt.Sprintf(m.RetryFailedFmt, dock.failedCount)
	}
	clearDisabled := dock.endedCount == 0

	var summaryText string
	if dock.runningCount > 0 {
		summaryText = fmt.Sprintf(m.SummaryFmt, dock.runningCount, formatBytes(dock.totalRate))
	} else if dock.activeCount > 0 {
		summaryText = fmt.Sprintf(m.WaitingCountFmt, dock.activeCount)
	} else {
		summaryText = m.Idle
	}

	measureBtn := func(label string) float32 {
		return 14 + 13 + 5 + canvas.TextWidthWeight(label, metrics.FontSizeS, gfx.WeightMedium)
	}
	const gap = float32(6)
	titleW := canvas.TextWidthWeight(m.DockTitle, metrics.FontSizeS, gfx.WeightSemibold)
	selectW := float32(138)
	// Fixed left chrome: padX(16) + toggle(22) + icon(14) + title + divider(1) + select + 5*gap.
	leftFixed := 16 + 22 + 14 + titleW + 1 + selectW + 5*gap
	iconBtnCount := float32(2)
	if dock.failedCount > 0 {
		iconBtnCount = 3
	}
	rightIconW := iconBtnCount*24 + (iconBtnCount-1)*gap
	rightTextW := measureBtn(pauseLabel) + measureBtn(m.Clear) + gap
	if dock.failedCount > 0 {
		rightTextW += measureBtn(retryLabel) + gap
	}

	avail := bounds.Width - leftFixed - rightIconW - gap
	showSearch := false
	searchW := float32(0)
	if !dock.collapsed {
		if dock.query != "" {
			showSearch = true
			searchW = 116
			if avail >= 148+gap+80 {
				searchW = 148
			}
			avail -= searchW + gap
		} else if avail >= 148+gap+60 {
			showSearch = true
			searchW = 148
			avail -= searchW + gap
		}
	}

	compactButtons := true
	if avail >= (rightTextW - rightIconW) {
		compactButtons = false
		avail -= (rightTextW - rightIconW)
	}

	showSummary := avail >= 86
	showMiniProgress := false
	if showSummary && dock.runningCount > 0 && dock.knownTotal && dock.runningTotal > 0 {
		summaryW := canvas.TextWidth(summaryText, metrics.FontSizeS)
		if avail >= 1+gap+summaryW+gap+56+gap+34+gap {
			showMiniProgress = true
		}
	}

	ui.Column().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).
		Background(state.sftpPaneListBg()).Clip().Children(func() {
		// 1. Dock Header Toolbar (32px)
		ui.Row().Height(sftpTransferDockHeaderHeight).FillWidth().Shrink(0).PadX(8).Gap(gap).
			Items(ui.Center).Background(controlBg).Children(func() {
			chevron := uint8(iconChevronDown)
			if dock.collapsed {
				chevron = iconChevronRight
			}
			state.declareIconButton(hitSFTPTransferDockToggle, chevron, m.DockToggle, false, iconButtonQuiet).Size(22, 22)
			ui.Icon(lucideIcons[iconTransfer]).Size(14, 14).Color(state.transferBlue()).Shrink(0)
			ui.Text(m.DockTitle).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Shrink(0)
			ui.Slot().Size(1, 14).Background(pal.line).Shrink(0)

			// Status Filter Select dropdown using Viva's native value-bound
			// scope so Page.selectKey handles Enter/Space/Arrow/Escape cleanly.
			sel := ui.Select(&dock.filter, dockFilterChoices[:], func(choice int) string {
				return w.dockFilterLabel(choice, true)
			}).Small().Width(selectW).Height(24).Label(m.DockStatusFilter).
				Hint(w.dockFilterLabel(dock.filter, true))
			if sel.Changed() {
				dock.pendingScrollReset = true
				dock.details.dismiss()
				w.collectTransferDockEntries()
			}

			// Aggregate speed + optional mini progress when space permits.
			if showSummary {
				ui.Slot().Size(1, 14).Background(pal.line).Shrink(0)
				ui.Text(summaryText).FontSize(metrics.FontSizeS).Color(pal.muted).MinWidth(0).Shrink(1).Ellipsis()
				if showMiniProgress {
					frac := min(float32(0.99), max(0, float32(dock.runningDone)/float32(dock.runningTotal)))
					ui.Row().Width(56).Height(5).Shrink(0).Radius(2.5).Background(pal.line).Children(func() {
						if frac > 0 {
							ui.Slot().WidthPercent(100 * frac).Height(5).Radius(2.5).Background(state.transferBlue())
						}
					})
					ui.Text(transferPercent(frac)).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
				}
			}

			ui.Spacer()

			if showSearch {
				input := ui.TextField(&dock.search, m.Search, m.Search, ui.WithID(hitSFTPTransferDockSearch)).
					Icon(lucideIcons[iconSearch]).FontSize(metrics.FontSizeS).Height(24).Width(searchW).Shrink(0)
				if input.Changed() {
					dock.query = strings.TrimSpace(dock.search.Text())
					dock.pendingScrollReset = true
					dock.details.dismiss()
					w.collectTransferDockEntries()
				}
			}

			// Bulk Pause/Resume
			if compactButtons {
				state.declareIconButton(hitSFTPTransferDockPause, pauseGlyph, pauseLabel, pauseDisabled, iconButtonQuiet).Size(24, 24)
			} else {
				w.declareDockHeaderButton(hitSFTPTransferDockPause, pauseGlyph, pauseLabel, pauseDisabled, pal.text)
			}

			// Contextual Retry Failed
			if dock.failedCount > 0 {
				if compactButtons {
					state.declareIconButton(hitSFTPTransferDockRetry, iconRefresh, retryLabel, false, iconButtonQuiet).Size(24, 24)
				} else {
					w.declareDockHeaderButton(hitSFTPTransferDockRetry, iconRefresh, retryLabel, false, pal.warning)
				}
			}

			// Clear Ended (scoped strictly to clearable entries of this window)
			if compactButtons {
				state.declareIconButton(hitSFTPTransferDockClear, iconTrash, m.Clear, clearDisabled, iconButtonQuiet).Size(24, 24)
			} else {
				w.declareDockHeaderButton(hitSFTPTransferDockClear, iconTrash, m.Clear, clearDisabled, pal.muted)
			}
		})

		if dock.collapsed || bounds.Height <= sftpTransferDockHeaderHeight+1 {
			dock.details.dismiss()
			return
		}

		ui.Divider().Height(1).FillWidth().Background(divider)

		// Compute responsive column metrics for the Xftp-style table.
		listWidth := max(bounds.Width-sftpTransferDockScrollbarSize, 0)
		dock.rowWidth = listWidth
		cols := dockColumnsForWidth(listWidth)

		// 2. Xftp-Style Table Column Header (24px)
		ui.Row().Height(sftpTransferDockTableHeaderHeight).FillWidth().Shrink(0).
			PadSides(0, sftpTransferDockScrollbarSize+10, 0, 10).Gap(10).Items(ui.Center).
			Background(controlBg).Children(func() {
			ui.Text(m.FileName).FontSize(metrics.FontSizeS).Color(pal.muted).Grow(1).MinWidth(cols.nameMin).Ellipsis()
			if cols.route > 0 {
				ui.Text(m.DockRoute).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.route).Shrink(0).Ellipsis()
			}
			ui.Text(m.Size).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.size).TextEnd().Shrink(0).Ellipsis()
			ui.Text(m.DockStatus).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.status).Shrink(0).Ellipsis()
			if cols.speed > 0 {
				ui.Text(m.Speed).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.speed).TextEnd().Shrink(0).Ellipsis()
			}
			if cols.time > 0 {
				ui.Text(m.DockTime).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.time).TextEnd().Shrink(0).Ellipsis()
			}
			ui.Text(m.DockActions).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.actions).TextEnd().Shrink(0).Ellipsis()
		})
		ui.Divider().Height(1).FillWidth().Background(divider)

		// 3. Scrollable Transfer Rows (or Empty State)
		showFooter := bounds.Height >= sftpTransferDockHeaderHeight+sftpTransferDockTableHeaderHeight+sftpTransferDockFooterHeight+sftpTransferDockRowHeight+6
		effectiveSelectedID := w.effectiveSelectedDockID()
		if len(dock.rows) == 0 {
			dock.pendingScrollReset = false
			dock.lastScrollOffset = 0
			emptyTitle, emptyHint := m.Empty, m.EmptyHint
			if dock.counts[dockFilterAll] > 0 {
				emptyTitle, emptyHint = m.EmptyFiltered, m.EmptyFilteredHint
			}
			ui.Column().Grow(1).MinHeight(0).FillWidth().Center().Gap(3).PadX(16).Children(func() {
				ui.Row().Gap(6).Items(ui.Center).Children(func() {
					ui.Icon(lucideIcons[iconTransfer]).Size(15, 15).Color(pal.faint).Shrink(0)
					ui.Text(emptyTitle).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Ellipsis()
				})
				ui.Text(emptyHint).FontSize(metrics.FontSizeS - 1).Color(pal.faint).Ellipsis()
			})
		} else {
			dock.listBox = ui.List(&dock.listState, len(dock.rows), func(row ui.ListRow) {
				w.declareTransferDockRow(row, cols, effectiveSelectedID)
			}).Grow(1).MinHeight(0).FillWidth().Label(m.DockTitle).AlwaysScrollbars().
				ScrollbarSize(sftpTransferDockScrollbarSize).
				HitWith(hitSFTPTransferDockList, m.DockTitle, gfx.HitOptions{Role: gfx.RoleGroup})
			// Apply pending scroll reset on the live List and dismiss details
			// whenever the list scroll offset actually changes (wheel, bar, keys).
			if scroll := dock.listBox.ScrollState(); scroll != nil {
				if dock.pendingScrollReset {
					dock.pendingScrollReset = false
					if scroll.Offset != 0 {
						scroll.ScrollTo(0)
						ui.Canvas().RequestFrame()
					}
					dock.lastScrollOffset = 0
				} else if scroll.Offset != dock.lastScrollOffset {
					dock.lastScrollOffset = scroll.Offset
					dock.details.dismiss()
				}
			}
		}

		// 4. Bottom Selected-Row Detail Strip (24px)
		if showFooter {
			ui.Divider().Height(1).FillWidth().Background(divider)
			ui.Row().Height(sftpTransferDockFooterHeight).FillWidth().Shrink(0).PadX(10).Gap(8).
				Items(ui.Center).Background(controlBg).Children(func() {
				_, selected := w.selectedDockEntry()
				if selected == nil {
					return
				}
				ui.Text(selected.title).FontSize(metrics.FontSizeS - 1).Weight(gfx.WeightMedium).Color(pal.text).Shrink(0).MaxWidth(220).Ellipsis()
				route := w.dockEntryDetailRoute(selected)
				if route != "" {
					ui.Text(route).FontSize(metrics.FontSizeS - 1).Color(pal.muted).Grow(1).MinWidth(0).Ellipsis()
				}
				if detail := w.dockEntryDetailStatus(selected); detail.text != "" {
					ui.Text(detail.text).FontSize(metrics.FontSizeS - 1).Color(detail.color).Shrink(0).MaxWidth(320).Ellipsis()
				}
			})
		}
	})
}

// recordTransferDockDetailAnchors measures the hovered/current dock rows after
// layout so the hover detail popover computes accurate AlignOffset on next paint,
// and captures the native Select trigger's runtime scope.
func (w *sftpWindow) recordTransferDockDetailAnchors(canvas *gfx.Canvas) {
	if w == nil || !w.detached {
		return
	}
	dock := &w.transferDock
	dock.filterScope = 0
	if w.owner != nil && dock.bounds.Width > 0 && dock.bounds.Height > 0 {
		filterLabel := w.owner.messages.Transfers.DockStatusFilter
		for _, hit := range canvas.Hits() {
			if hit.Label == filterLabel && pointInRect(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2, dock.bounds) {
				dock.filterScope = hit.ID.Scope()
				break
			}
		}
	}
	if dock.collapsed || !dock.listBox.Valid() {
		dock.details.dismiss()
		dock.details.hoverWidth, dock.details.currentWidth = 0, 0
		return
	}
	listRect := dock.listBox.Rect()
	dock.details.hoverWidth = dockRowAnchorWidth(canvas, dock.details.hover.id, listRect)
	dock.details.currentWidth = dockRowAnchorWidth(canvas, dock.details.current.id, listRect)
}

func dockRowAnchorWidth(canvas *gfx.Canvas, entryID int, listRect gfx.Rect) float32 {
	if entryID == 0 || listRect.Width <= 0 || listRect.Height <= 0 {
		return 0
	}
	bounds, ok := canvas.HitBounds(hitSFTPTransferDockRow.At(entryID))
	if !ok {
		return 0
	}
	return intersectRect(bounds, listRect).Width
}

// declareDetachedTransferDockPreview renders the same rich hover/pinned detail
// popover as the main Transfer Center, anchored above the hovered or clicked
// row in the detached bottom transfer dock.
func (w *sftpWindow) declareDetachedTransferDockPreview(viewport gfx.Rect) {
	if w == nil || w.owner == nil || !w.detached || w.transferDock.collapsed || w.anyModalOpen() {
		w.transferDock.details.dismiss()
		return
	}
	state, dock := w.owner, &w.transferDock
	details := &dock.details
	canvas := ui.Canvas()
	ref, anchor, width := details.current, details.currentBox, details.currentWidth
	if width <= 0 {
		width = details.hoverWidth
	}
	if width <= 0 {
		width = dock.rowWidth
	}
	if details.pinned == 0 {
		hover, now := details.hover, canvas.Now()
		if details.suppressed != hover.id {
			details.suppressed = 0
		}
		var candidate gfx.ID
		if hover.id != details.suppressed && canvas.Pressed().IsZero() && hover.id != 0 && details.hoverBox.Valid() {
			candidate = hitSFTPTransferDockRow.At(hover.id)
		}
		ready, wait := details.intent.Rest(candidate, time.Time{}.Add(now), transferDetailDelay)
		switch {
		case !ready.IsZero():
			ref, anchor, width = hover, details.hoverBox, details.hoverWidth
			details.leftAt = 0
		case canvas.Hovered() == hitSFTPTransferDockDetailCard && details.showing != 0:
			details.leftAt = 0
		case details.showing != 0 && canvas.Pressed().IsZero():
			if details.leftAt == 0 {
				details.leftAt = now + transferDetailLinger
			}
			if linger := details.leftAt - now; linger > 0 {
				if wait <= 0 || linger < wait {
					wait = linger
				}
			} else {
				ref, anchor, width = transferDetailRow{}, ui.Box{}, 0
			}
		default:
			ref, anchor, width = transferDetailRow{}, ui.Box{}, 0
		}
		if wait > 0 {
			canvas.RequestFrameIn(wait)
		}
	}

	var entry *transferEntry
	if ref.id != 0 && ref.entry >= 0 && ref.entry < len(dock.rows) {
		rowRef := dock.rows[ref.entry]
		if rowRef.entryID == ref.id && rowRef.index >= 0 && rowRef.index < len(rowRef.state.transfers.entries) {
			candidate := &rowRef.state.transfers.entries[rowRef.index]
			if !candidate.removed && candidate.id == ref.id {
				entry = candidate
			}
		}
	}
	if entry == nil || !anchor.Valid() || width <= 0 {
		details.pinned, details.showing, details.leftAt = 0, 0, 0
		details.open = false
		return
	}
	details.showing = ref.id
	state.prepareTransferDetailBodyFor(details, canvas, entry, viewport)
	details.open = true
	dismiss := gfx.ID{}
	if details.pinned != 0 {
		dismiss = hitSFTPTransferDockDetailDismiss
	}

	if details.draw == nil {
		details.draw = func(d *ui.DrawContext) {
			w.owner.drawTransferDetailBodyFor(&w.transferDock.details, hitSFTPTransferDockDetailCard, d)
		}
	}
	if details.body == nil {
		details.body = func() {
			ui.Slot().FillWidth().Height(w.transferDock.details.slotHeight).Draw(w.transferDock.details.draw)
		}
	}
	spec := ui.PopoverSpec{
		Side:             components.PopoverTop,
		Align:            ui.Start,
		Offset:           4,
		AlignOffset:      max(4, min(width*0.18, 140)),
		Width:            min(492, max(240, viewport.Width-24)),
		Radius:           state.Theme().Metrics.RadiusPopup(),
		NoDismiss:        dismiss.IsZero(),
		DismissID:        dismiss,
		KeepOpenOnAnchor: true,
	}
	if ui.Popover(anchor, &details.open, spec, details.body) {
		details.dismiss()
	}
}

type dockColumns struct {
	nameMin float32
	route   float32
	size    float32
	status  float32
	speed   float32
	time    float32
	actions float32
}

// dockColumnsForWidth guarantees that padX(20) + nameMin + optional columns +
// gaps never exceed listWidth, preventing the trailing Actions column from
// clipping at any window width.
func dockColumnsForWidth(width float32) dockColumns {
	const (
		padX = float32(20)
		gap  = float32(10)
	)
	cols := dockColumns{
		nameMin: 140,
		size:    104,
		status:  142,
		actions: 92,
	}
	// Baseline: 4 columns (name, size, status, actions) + 3 gaps + padX = 528px.
	used := padX + cols.nameMin + cols.size + cols.status + cols.actions + 3*gap
	if width >= 1060 {
		cols.size = 118
		cols.status = 162
		used += (118 - 104) + (162 - 142)
	}
	if width-used >= 78+gap {
		cols.speed = 78
		used += cols.speed + gap
	}
	if width-used >= 84+gap+150+gap {
		cols.time = 84
		used += cols.time + gap
	}
	if remain := width - used - gap; remain >= 140 {
		cols.route = min(230, max(140, remain*0.48))
	}
	return cols
}

func (w *sftpWindow) declareDockHeaderButton(id gfx.ID, icon uint8, label string, disabled bool, ink gfx.Color) {
	pal := w.owner.pal
	if disabled {
		ink = pal.faint
	}
	ui.ButtonBase(label).Height(24).Shrink(0).PadX(7).Gap(5).Radius(radius.control).
		Hover(ui.Look{}.Background(pal.surfaceSoft)).
		Focus(ui.Look{}.Ring(1.5, pal.focus)).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Hint: label, Disabled: disabled}).
		Children(func() {
			ui.Icon(lucideIcons[icon]).Size(13, 13).Color(ink).Shrink(0)
			ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(ink)
		})
}

func (w *sftpWindow) declareTransferDockRow(row ui.ListRow, cols dockColumns, effectiveSelectedID int) {
	dock := &w.transferDock
	if row.Index < 0 || row.Index >= len(dock.rows) {
		return
	}
	ref := dock.rows[row.Index]
	if ref.index < 0 || ref.index >= len(ref.state.transfers.entries) {
		return
	}
	state, pal, m := w.owner, w.owner.pal, w.owner.messages.Transfers
	entry := &ref.state.transfers.entries[ref.index]
	snapshot := entry.snapshot
	rowHit := hitSFTPTransferDockRow.At(entry.id)
	selected := effectiveSelectedID == entry.id
	hovered := ui.Canvas().Hovered() == rowHit
	details := &dock.details

	bg := gfx.Color{}
	if selected || details.pinned == entry.id {
		bg = withAlpha(state.transferBlue(), 0.15)
	} else if hovered || details.showing == entry.id {
		bg = withAlpha(state.transferBlue(), 0.09)
	}

	rowAccessibleName := entry.title
	if liveHost := state.transferRowHost(entry); liveHost != "" {
		rowAccessibleName += ", " + liveHost
	}

	rowBox := row.Element.Width(dock.rowWidth).Height(sftpTransferDockRowHeight).PadX(10).Gap(10).
		Items(ui.Center).Background(bg).
		HitWith(rowHit, rowAccessibleName, gfx.HitOptions{Role: gfx.RoleButton, Selected: selected, Description: m.Details})

	detailRef := transferDetailRow{entry: row.Index, id: entry.id}
	if hovered {
		details.hover, details.hoverBox = detailRef, rowBox
	}
	if entry.id == details.pinned || (details.pinned == 0 && entry.id == details.showing) {
		details.current, details.currentBox = detailRef, rowBox
	}

	rowBox.Children(func() {
		// 1. File name + direction badge (+ container badge)
		ui.Row().Grow(1).MinWidth(cols.nameMin).Gap(6).Items(ui.Center).Children(func() {
			w.declareDockDirectionBadge(snapshot.Operation)
			ui.Text(entry.title).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).Grow(1).MinWidth(0).Ellipsis()
			if entry.container {
				state.declareTransferContainer()
			}
		})

		// 2. Source -> Target route (formatted under rendering window privacy)
		if cols.route > 0 {
			ui.Text(w.dockEntryShortRoute(entry)).FontSize(metrics.FontSizeS).Color(pal.muted).
				Width(cols.route).Shrink(0).Ellipsis()
		}

		// 3. Size / Amount
		amount := entry.size
		if snapshot.State == sftpclient.TransferRunning || snapshot.State == sftpclient.TransferPaused || snapshot.State == sftpclient.TransferFailed {
			if entry.amount != "" {
				amount = entry.amount
			}
		}
		ui.Text(amount).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.size).TextEnd().Shrink(0).Ellipsis()

		// 4. Progress / Status
		ui.Row().Width(cols.status).Height(26).Gap(6).Items(ui.Center).Shrink(0).Children(func() {
			switch {
			case snapshot.State == sftpclient.TransferRunning:
				frac := entry.progressMotion.value(ui.Canvas(), rowHit, transferFraction(snapshot), true)
				state.declareTransferProgress(frac, 6, 36)
				ui.Text(entry.percent).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Width(32).TextEnd().Shrink(0)
			case snapshot.State == sftpclient.TransferPaused:
				frac := transferFraction(snapshot)
				ui.Row().Height(6).MinWidth(36).Grow(1).Basis(0).Radius(3).Background(pal.line).Children(func() {
					if frac > 0 {
						ui.Slot().WidthPercent(100 * frac).Height(6).Radius(3).Background(pal.muted)
					}
				})
				ui.Text(m.Paused).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
			default:
				glyph, tint := state.transferGroupLook(transferEntryGroup(entry))
				switch snapshot.State {
				case sftpclient.TransferCanceled:
					glyph, tint = icons.X, pal.muted
				case sftpclient.TransferInterrupted:
					glyph, _ = state.transferGroupLook(transferFilterFailed)
					tint = pal.warning
				}
				label := entry.outcome
				if entry.conflict {
					label = m.ConflictTitle
				} else if snapshot.State == sftpclient.TransferQueued {
					label = m.Queued
				} else if snapshot.State == sftpclient.TransferFailed && entry.status != "" {
					label = entry.status
				}
				ui.Icon(glyph).Size(14, 14).Color(tint).Shrink(0)
				ui.Text(label).FontSize(metrics.FontSizeS).Color(tint).Grow(1).MinWidth(0).Ellipsis()
			}
		})

		// 5. Speed
		if cols.speed > 0 {
			speedText, speedColor := "—", pal.faint
			if snapshot.State == sftpclient.TransferRunning && entry.speed != "" {
				speedText, speedColor = entry.speed, pal.text
			}
			ui.Text(speedText).FontSize(metrics.FontSizeS).Color(speedColor).Width(cols.speed).TextEnd().Shrink(0).Ellipsis()
		}

		// 6. Remaining / Elapsed time
		if cols.time > 0 {
			timeText := "—"
			if snapshot.State == sftpclient.TransferRunning && entry.eta != "" {
				timeText = entry.eta
			} else if entry.elapsed != "" {
				timeText = entry.elapsed
			}
			ui.Text(timeText).FontSize(metrics.FontSizeS).Color(pal.muted).Width(cols.time).TextEnd().Shrink(0).Ellipsis()
		}

		// 7. Row Actions
		ui.Row().Width(cols.actions).Height(26).Gap(2).Items(ui.Center).Shrink(0).Children(func() {
			ui.Spacer()
			if transferActive(snapshot) {
				if entry.owner != nil && entry.owner.worker != nil {
					if snapshot.Operation != sftpclient.OperationDirectCopy {
						glyph, label := uint8(iconPause), state.messages.Tools.TransferPause
						if snapshot.State == sftpclient.TransferPaused {
							glyph, label = iconPlay, state.messages.Tools.TransferResume
						}
						state.declareIconButton(hitSFTPTransferDockRowPlay.At(entry.id), glyph, label, false, iconButtonQuiet).Size(22, 22)
					}
					state.declareIconButton(hitSFTPTransferDockRowStop.At(entry.id), iconClose, state.messages.SFTPCancelTransfer, false, iconButtonDanger).Size(22, 22)
				}
				return
			}
			if snapshot.Retryable && entry.owner != nil && entry.owner.worker != nil {
				if entry.conflict {
					// Avoid a second concurrent conflict decision surface while
					// the owning window already displays a modal conflict dialog.
					if !ref.state.transferConflictShowing(entry.owner) {
						replaceLabel := m.Replace
						if snapshot.Conflict == sftpclient.DestinationRemoved {
							replaceLabel = m.Recreate
						}
						state.declareIconButton(hitSFTPTransferDockRowSkip.At(entry.id), iconClose, m.Skip, false, iconButtonQuiet).Size(22, 22)
						state.declareIconButton(hitSFTPTransferDockRowRep.At(entry.id), iconCopy, replaceLabel, false, iconButtonDanger).Size(22, 22)
					}
				} else {
					state.declareIconButton(hitSFTPTransferDockRowTry.At(entry.id), iconRefresh, m.Retry, false, iconButtonQuiet).Size(22, 22)
				}
			}
			if transferCanReveal(snapshot) {
				state.declareIconButton(hitSFTPTransferDockRowOpen.At(entry.id), iconFolderOpen, m.ShowInFolder, state.revealBusy, iconButtonQuiet).Size(22, 22)
			}
			if !entry.conflict {
				state.declareIconButton(hitSFTPTransferDockRowDel.At(entry.id), iconTrash, m.Remove, false, iconButtonQuiet).Size(22, 22)
			}
		})

		ui.Slot().Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(withAlpha(pal.line, 0.5))
	})
}

func (w *sftpWindow) declareDockDirectionBadge(op sftpclient.Operation) {
	state, pal, m := w.owner, w.owner.pal, w.owner.messages.Transfers
	glyph, ink, label := icons.ArrowUp, state.transferBlue(), m.Upload
	switch op {
	case sftpclient.OperationDownload:
		glyph, ink, label = icons.ArrowDown, pal.success, m.Download
	case sftpclient.OperationRemoteCopy:
		glyph, ink, label = icons.Copy, pal.muted, m.RemoteCopy
	case sftpclient.OperationDirectCopy:
		glyph, ink, label = icons.Copy, pal.success, m.Direct
	}
	ui.Badge(label).Height(18).PadX(5).Gap(3).Items(ui.Center).Radius(radius.control).Shrink(0).
		Background(withAlpha(ink, 0.14)).Children(func() {
		ui.Icon(glyph).Size(11, 11).Color(ink).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeS - 1).Weight(gfx.WeightMedium).Color(ink).Ellipsis()
	})
}

// maskAutoHostPath replaces the auto-generated host directory segment (from
// sftpDownloadByHostDate) when host privacy hides host names or addresses.
func (state *State) maskAutoHostPath(location, autoHostDir string) string {
	if state == nil || autoHostDir == "" || !state.hostPrivacy.enabled || (!state.hostPrivacy.maskName && !state.hostPrivacy.maskAddress) {
		return location
	}
	hidden := state.messages.Tools.HostPrivacyHiddenHost
	if hidden == "" {
		hidden = "Hidden host"
	}
	sep := string(filepath.Separator)
	masked := strings.ReplaceAll(location, sep+autoHostDir+sep, sep+hidden+sep)
	if strings.HasSuffix(masked, sep+autoHostDir) {
		masked = strings.TrimSuffix(masked, sep+autoHostDir) + sep + hidden
	}
	if sep != "/" {
		masked = strings.ReplaceAll(masked, "/"+autoHostDir+"/", "/"+hidden+"/")
		if strings.HasSuffix(masked, "/"+autoHostDir) {
			masked = strings.TrimSuffix(masked, "/"+autoHostDir) + "/" + hidden
		}
	}
	return masked
}

func (w *sftpWindow) dockEntryShortRoute(entry *transferEntry) string {
	state := w.owner
	m := state.messages.Transfers
	host := state.transferRowHost(entry)
	switch entry.snapshot.Operation {
	case sftpclient.OperationUpload:
		dir := path.Dir(entry.snapshot.Destination)
		if host != "" && dir != "" && dir != "." {
			return fmt.Sprintf("%s → %s:%s", m.DockLocal, host, dir)
		}
		if host != "" {
			return fmt.Sprintf("%s → %s", m.DockLocal, host)
		}
		return dir
	case sftpclient.OperationDownload:
		dir := state.maskAutoHostPath(filepath.Dir(entry.snapshot.Destination), entry.autoHostDir)
		if host != "" && dir != "" && dir != "." {
			return fmt.Sprintf("%s → %s %s", host, m.DockLocal, dir)
		}
		if host != "" {
			return fmt.Sprintf("%s → %s", host, m.DockLocal)
		}
		return dir
	default:
		if host != "" {
			return host
		}
		return fmt.Sprintf("%s → %s", path.Dir(entry.snapshot.Source), path.Dir(entry.snapshot.Destination))
	}
}

func (w *sftpWindow) dockEntryDetailRoute(entry *transferEntry) string {
	state := w.owner
	m := state.messages.Transfers
	host := state.transferRowHost(entry)
	switch entry.snapshot.Operation {
	case sftpclient.OperationUpload:
		if host != "" {
			return fmt.Sprintf("%s · %s → %s:%s", m.DockLocal, entry.snapshot.Source, host, entry.snapshot.Destination)
		}
		return fmt.Sprintf("%s → %s", entry.snapshot.Source, entry.snapshot.Destination)
	case sftpclient.OperationDownload:
		localDest := state.maskAutoHostPath(entry.snapshot.Destination, entry.autoHostDir)
		if host != "" {
			return fmt.Sprintf("%s:%s → %s · %s", host, entry.snapshot.Source, m.DockLocal, localDest)
		}
		return fmt.Sprintf("%s → %s", entry.snapshot.Source, localDest)
	default:
		if host != "" {
			return fmt.Sprintf("%s · %s → %s", host, entry.snapshot.Source, entry.snapshot.Destination)
		}
		return fmt.Sprintf("%s → %s", entry.snapshot.Source, entry.snapshot.Destination)
	}
}

type dockDetailBadge struct {
	text  string
	color gfx.Color
}

func (w *sftpWindow) dockEntryDetailStatus(entry *transferEntry) dockDetailBadge {
	pal := w.owner.pal
	if entry.snapshot.Error != "" {
		c := pal.danger
		if entry.conflict {
			c = pal.warning
		}
		return dockDetailBadge{text: entry.snapshot.Error, color: c}
	}
	if entry.finishedText != "" {
		return dockDetailBadge{text: entry.finishedText, color: pal.muted}
	}
	return dockDetailBadge{}
}

func (w *sftpWindow) effectiveSelectedDockID() int {
	dock := &w.transferDock
	if len(dock.rows) == 0 {
		return 0
	}
	for _, ref := range dock.rows {
		if ref.entryID == dock.selectedID {
			return ref.entryID
		}
	}
	return dock.rows[0].entryID
}

func (w *sftpWindow) selectedDockEntry() (dockEntryRef, *transferEntry) {
	dock := &w.transferDock
	if len(dock.rows) == 0 {
		return dockEntryRef{}, nil
	}
	targetID := w.effectiveSelectedDockID()
	for _, ref := range dock.rows {
		if ref.entryID == targetID && ref.index >= 0 && ref.index < len(ref.state.transfers.entries) {
			return ref, &ref.state.transfers.entries[ref.index]
		}
	}
	return dockEntryRef{}, nil
}

// resolveDockTarget verifies that the live entry still matches the exact
// (owner, worker, taskID, attempt, conflict) captured when the row button was
// pressed or presented, preventing stale or out-of-order clicks from acting on
// a different transfer or retry attempt.
func (w *sftpWindow) resolveDockTarget(entryID int, requireWorker bool) (*State, int, *transferEntry, dockRowTarget, bool) {
	dock := &w.transferDock
	var target dockRowTarget
	var ok bool
	if dock.pressedTarget != nil && dock.pressedTarget.entryID == entryID {
		target, ok = *dock.pressedTarget, true
	} else {
		target, ok = dock.targets[entryID]
	}
	if !ok || target.state == nil {
		return nil, -1, nil, dockRowTarget{}, false
	}
	if requireWorker && target.owner != nil && target.owner.worker != nil && target.owner.worker == target.worker {
		target.state.refreshSFTPTransfers(target.owner)
	}
	center := &target.state.transfers
	for index := range center.entries {
		entry := &center.entries[index]
		if entry.id != entryID || entry.removed || entry.originWindow != w {
			continue
		}
		if requireWorker {
			if entry.owner == nil || entry.owner != target.owner || entry.owner.worker == nil || entry.owner.worker != target.worker {
				return nil, -1, nil, dockRowTarget{}, false
			}
			if entry.snapshot.ID != target.taskID || entry.snapshot.QueueOrder != target.attempt {
				return nil, -1, nil, dockRowTarget{}, false
			}
		}
		return target.state, index, entry, target, true
	}
	return nil, -1, nil, dockRowTarget{}, false
}

func (w *sftpWindow) clickTransferDock(id gfx.ID) bool {
	if w == nil || w.owner == nil || !w.detached || w.anyModalOpen() {
		return false
	}
	dock := &w.transferDock
	defer dock.clearPressed()

	switch id {
	case hitSFTPTransferDockDetailDismiss:
		dock.details.dismiss()
		w.invalidate()
		return true
	case hitSFTPTransferDockToggle:
		dock.collapsed = !dock.collapsed
		dock.splitSpan, dock.splitPos = 0, 0
		dock.details.dismiss()
		w.owner.save()
		w.invalidate()
		return true
	case hitSFTPTransferDockPause:
		w.pauseOrResumeDockTransfers()
		return true
	case hitSFTPTransferDockRetry:
		w.retryFailedDockTransfers()
		return true
	case hitSFTPTransferDockClear:
		w.clearEndedDockTransfers()
		return true
	}

	if entryID, ok := id.In(hitSFTPTransferDockRow); ok {
		dock.selectedID = entryID
		if dock.details.pinned == entryID {
			dock.details.dismiss()
		} else {
			dock.details.pinned = entryID
		}
		w.invalidate()
		return true
	}
	if entryID, ok := id.In(hitSFTPTransferDockRowOpen); ok {
		if _, _, entry, _, valid := w.resolveDockTarget(entryID, false); valid && transferCanReveal(entry.snapshot) {
			w.owner.revealTransferPathForWindow(w, entry.snapshot.Destination)
			w.invalidate()
		}
		return true
	}
	if entryID, ok := id.In(hitSFTPTransferDockRowDel); ok {
		if st, index, entry, _, valid := w.resolveDockTarget(entryID, false); valid && !transferActive(entry.snapshot) && !entry.conflict {
			if dock.details.pinned == entryID || dock.details.showing == entryID {
				dock.details.dismiss()
			}
			st.dismissTransfer(index)
			st.describeTransferSummary()
			w.invalidate()
			st.invalidateWindow()
		}
		return true
	}

	var action string
	var entryID int
	switch {
	case id.Scope() == hitSFTPTransferDockRowPlay:
		action, entryID = "pause", item(id)
	case id.Scope() == hitSFTPTransferDockRowStop:
		action, entryID = "cancel", item(id)
	case id.Scope() == hitSFTPTransferDockRowTry:
		action, entryID = "retry", item(id)
	case id.Scope() == hitSFTPTransferDockRowRep:
		action, entryID = "replace", item(id)
	case id.Scope() == hitSFTPTransferDockRowSkip:
		action, entryID = "skip", item(id)
	default:
		return false
	}

	st, _, entry, captured, valid := w.resolveDockTarget(entryID, true)
	if !valid {
		return true
	}
	owner := entry.owner
	worker, snapshot := owner.worker, entry.snapshot
	retrying := false
	switch action {
	case "pause":
		if !transferActive(snapshot) || snapshot.Operation == sftpclient.OperationDirectCopy {
			return true
		}
		if snapshot.State == sftpclient.TransferPaused {
			worker.Resume(snapshot.ID)
		} else {
			worker.Pause(snapshot.ID)
		}
	case "cancel":
		if !transferActive(snapshot) {
			return true
		}
		worker.CancelTransfer(snapshot.ID)
	case "retry":
		if entry.conflict || !transferRetryEligible(entry, false) {
			return true
		}
		retrying = worker.Retry(snapshot.ID, transferRetryPolicy(snapshot))
	case "replace":
		if !captured.conflict || !entry.conflict || !transferRetryEligible(entry, true) || st.transferConflictShowing(owner) {
			return true
		}
		retrying = worker.Retry(snapshot.ID, sftpclient.ExistingReplace)
	case "skip":
		if !captured.conflict || !entry.conflict || !transferRetryEligible(entry, true) || st.transferConflictShowing(owner) {
			return true
		}
		retrying = worker.Retry(snapshot.ID, sftpclient.ExistingSkip)
	}
	if retrying {
		owner.errorText = ""
		st.pruneTransferConflict(owner)
		if snapshot.Operation == sftpclient.OperationDownload {
			for _, tab := range w.allTabs() {
				if tab.isLocal() {
					tab.localRefresh = true
				}
			}
		}
	}
	st.refreshSFTPTransfers(owner)
	owner.invalidateDetached()
	w.invalidate()
	st.invalidateWindow()
	return true
}

func (w *sftpWindow) pauseOrResumeDockTransfers() {
	w.collectTransferDockEntries()
	dock := &w.transferDock
	resume := dock.pausable == 0 && dock.paused > 0
	if !resume && dock.pausable == 0 {
		return
	}
	refreshed := make(map[*State]map[*sftpView]struct{})
	for _, st := range w.dockStates() {
		for index := range st.transfers.entries {
			entry := &st.transfers.entries[index]
			if entry.removed || entry.originWindow != w {
				continue
			}
			if !transferActive(entry.snapshot) || entry.owner == nil || entry.owner.worker == nil {
				continue
			}
			if entry.snapshot.Operation == sftpclient.OperationDirectCopy {
				continue
			}
			var ok bool
			if resume {
				if entry.snapshot.State == sftpclient.TransferPaused {
					ok = entry.owner.worker.Resume(entry.snapshot.ID)
				}
			} else if entry.snapshot.State != sftpclient.TransferPaused {
				ok = entry.owner.worker.Pause(entry.snapshot.ID)
			}
			if ok {
				if refreshed[st] == nil {
					refreshed[st] = make(map[*sftpView]struct{})
				}
				refreshed[st][entry.owner] = struct{}{}
			}
		}
	}
	for st, views := range refreshed {
		for view := range views {
			if view.worker != nil {
				st.refreshSFTPTransfers(view)
				view.invalidateDetached()
			}
		}
		st.invalidateWindow()
	}
	w.invalidate()
}

func (w *sftpWindow) retryFailedDockTransfers() {
	type candidate struct {
		state   *State
		owner   *sftpView
		worker  *sftpclient.Worker
		entryID int
		taskID  uint64
		attempt uint64
		policy  sftpclient.ExistingPolicy
	}
	var list []candidate
	for _, st := range w.dockStates() {
		for index := range st.transfers.entries {
			entry := &st.transfers.entries[index]
			if entry.removed || entry.originWindow != w || !transferRetryEligible(entry, false) {
				continue
			}
			list = append(list, candidate{
				state:   st,
				owner:   entry.owner,
				worker:  entry.owner.worker,
				entryID: entry.id,
				taskID:  entry.snapshot.ID,
				attempt: entry.snapshot.QueueOrder,
				policy:  transferRetryPolicy(entry.snapshot),
			})
		}
	}
	// Refresh each affected worker once before eligibility verification so
	// stale failures cannot revive a canceled or retried transfer.
	preRefreshed := make(map[*sftpView]bool)
	for _, c := range list {
		if c.owner == nil || c.owner.worker != c.worker || preRefreshed[c.owner] {
			continue
		}
		c.state.refreshSFTPTransfers(c.owner)
		preRefreshed[c.owner] = true
	}
	refreshed := make(map[*State]map[*sftpView]struct{})
	for _, c := range list {
		entry := c.state.transfers.capturedEntry(transferTarget{
			entry:   c.entryID,
			owner:   c.owner,
			worker:  c.worker,
			id:      c.taskID,
			attempt: c.attempt,
		})
		if entry == nil || entry.originWindow != w || entry.snapshot.QueueOrder != c.attempt || !transferRetryEligible(entry, false) {
			continue
		}
		if c.worker.Retry(c.taskID, c.policy) {
			c.owner.errorText = ""
			if entry.snapshot.Operation == sftpclient.OperationDownload {
				for _, tab := range w.allTabs() {
					if tab.isLocal() {
						tab.localRefresh = true
					}
				}
			}
			if refreshed[c.state] == nil {
				refreshed[c.state] = make(map[*sftpView]struct{})
			}
			refreshed[c.state][c.owner] = struct{}{}
		}
	}
	for st, views := range refreshed {
		for view := range views {
			if view.worker != nil {
				st.refreshSFTPTransfers(view)
				view.invalidateDetached()
			}
		}
		st.invalidateWindow()
	}
	w.invalidate()
}

func (w *sftpWindow) clearEndedDockTransfers() {
	for _, st := range w.dockStates() {
		removedAny := false
		for index := len(st.transfers.entries) - 1; index >= 0; index-- {
			entry := &st.transfers.entries[index]
			if entry.originWindow != w || !dockEntryClearable(entry) {
				continue
			}
			if w.transferDock.details.pinned == entry.id || w.transferDock.details.showing == entry.id {
				w.transferDock.details.dismiss()
			}
			st.dismissTransfer(index)
			removedAny = true
		}
		if removedAny {
			st.describeTransferSummary()
			st.invalidateWindow()
		}
	}
	w.invalidate()
}
