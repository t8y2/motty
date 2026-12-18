package workbench

import (
	"math"

	"github.com/vivaui/viva/gfx"
)

// The file lists share widths by column key. The name fills the remaining space.
const (
	sftpColumnMinName     = float32(120)
	sftpColumnMinSize     = float32(54)
	sftpColumnMinModified = float32(76)
	sftpColumnIconWidth   = float32(16)
	sftpColumnNameGap     = float32(8)
)

var sftpColumnMinimums = [sftpColumnCount]float32{sftpColumnMinName, sftpColumnMinSize, sftpColumnMinModified, 56, 56, 56}

var sftpColumnResizeHits = tree.Feature("sftp-column-resize")

var (
	hitSFTPPanelColumnDivider = tree.Sub(sftpColumnResizeHits, tree.Name("panel-divider"))
	sftpWindowColumnDividers  = tree.Sub(sftpColumnResizeHits, tree.Name("window-divider"))
)

// measureSFTPColumnText records what the modification time needs at the
// window's current interface font and text size. The column used to be sized
// for one font's metrics; a wider font or a larger interface text size then cut
// the last digits off. The sample uses the layout the rows are formatted with,
// so the measurement and the painted text cannot drift apart.
func (state *State) measureSFTPColumnText(canvas *gfx.Canvas) {
	state.sftpColumnModifiedText = canvas.TextWidth(sftpModifiedLayout, metrics.FontSizeS)
	state.sftpColumnShortText = canvas.TextWidth(sftpModifiedLayout[5:], metrics.FontSizeS)
}

// Column widths are indexed by column key. The display order is a separate preference.
type sftpColumnMetrics [sftpColumnCount]float32

func (state *State) sftpColumnResizeAvailable() bool {
	// Size or date alone uses the file lists' compact layout. Ownership and
	// permissions can be resized even when they are the only optional column.
	for _, entry := range state.sftpColumns.entries {
		if entry.Enabled && entry.Key >= sftpColumnOwner {
			return true
		}
	}
	return state.sftpColumns.visibleOptional() >= 2
}

func (prefs sftpColumnPreferences) visibleKeys() (keys [sftpColumnCount]sftpColumnKey, count int) {
	for _, entry := range prefs.entries {
		if entry.Enabled {
			keys[count] = entry.Key
			count++
		}
	}
	return
}

// The name takes the space left by the visible columns. When the visible
// columns do not fit in a narrow pane, keep readable widths and let the list
// scroll sideways instead of crushing the columns into ellipses.
func (state *State) sftpColumnMetrics(area, gap float32) sftpColumnMetrics {
	size, modified := state.sftpColumnWidths(area)
	widths := sftpColumnMetrics{0, size, modified, 74, 74, 88}
	keys, count := state.sftpColumns.visibleKeys()
	space := max(0, area-float32(count-1)*gap)
	name := space
	for _, key := range keys[1:count] {
		if state.sftpColumnWidthsChosen && state.sftpColumnDraggedWidths[key] > 0 {
			widths[key] = state.sftpColumnDraggedWidths[key]
		}
		name -= widths[key]
	}
	minName := sftpColumnMinName
	if state.sftpColumnWidthsChosen && state.sftpColumnNameMinWidth > minName {
		minName = state.sftpColumnNameMinWidth
	}
	if name < minName {
		// Only contract unchosen optional columns toward their minimums when
		// that is enough to avoid horizontal scrolling altogether. Once the
		// columns overflow anyway, preserve their readable widths.
		if !state.sftpColumnWidthsChosen {
			slack := float32(0)
			for _, key := range keys[1:count] {
				slack += max(widths[key]-sftpColumnMinimums[key], 0)
			}
			if name+slack >= minName {
				for _, key := range keys[1:count] {
					take := min(max(minName-name, 0), max(widths[key]-sftpColumnMinimums[key], 0))
					widths[key] -= take
					name += take
				}
			}
		}
		if area > 0 && name < minName {
			name = minName
		}
	}
	widths[sftpColumnName] = max(0, name)
	if !state.sftpColumnWidthsChosen {
		state.sftpColumnDraggedWidths = widths
		state.sftpColumnNameMinWidth = 0
	}
	return widths
}

func (state *State) sftpColumnTotalWidth(widths sftpColumnMetrics, gap float32) float32 {
	keys, count := state.sftpColumns.visibleKeys()
	if count == 0 {
		return 0
	}
	total := float32(count-1) * gap
	for _, key := range keys[:count] {
		total += widths[key]
	}
	return total
}

func snapSFTPScroll(offset float32) float32 {
	return float32(math.Round(float64(offset)))
}

// A divider belongs to adjacent visible columns, including after reordering.
func (state *State) applySFTPColumnFit(widths sftpColumnMetrics, divider int, fit float32) sftpColumnMetrics {
	keys, count := state.sftpColumns.visibleKeys()
	if divider < 0 || divider+1 >= count {
		return widths
	}
	left, right := keys[divider], keys[divider+1]
	total := widths[left] + widths[right]
	// In a narrow pane the columns may already be below their preferred minimum.
	low := min(widths[left], sftpColumnMinimums[left])
	high := total - min(widths[right], sftpColumnMinimums[right])
	widths[left] = min(max(fit, low), high)
	widths[right] = total - widths[left]
	state.sftpColumnDraggedWidths[left], state.sftpColumnDraggedWidths[right] = widths[left], widths[right]
	state.sftpColumnWidthsChosen = true
	return widths
}

// applySFTPColumnResize adjusts a divider within a known column area. When the
// columns already overflow horizontally, resizing or fitting the name divider
// updates the name column's floor directly so horizontal scrolling expands or
// contracts without crushing or inflating its neighbor.
func (state *State) applySFTPColumnResize(widths sftpColumnMetrics, divider int, fit, area, gap float32) sftpColumnMetrics {
	keys, count := state.sftpColumns.visibleKeys()
	if divider < 0 || divider+1 >= count {
		return widths
	}
	if keys[divider] == sftpColumnName && area > 0 {
		space := max(0, area-float32(count-1)*gap)
		optional := float32(0)
		for _, key := range keys[1:count] {
			optional += widths[key]
		}
		// naturalName can be negative when the optional columns alone exceed space.
		naturalName := space - optional
		if widths[sftpColumnName] > naturalName+0.01 {
			right := keys[divider+1]
			low := min(widths[sftpColumnName], sftpColumnMinName)
			target := max(fit, low)
			if target >= naturalName {
				widths[sftpColumnName] = target
				state.sftpColumnDraggedWidths[sftpColumnName] = target
				if target > sftpColumnMinName {
					state.sftpColumnNameMinWidth = target
				} else {
					state.sftpColumnNameMinWidth = 0
				}
				state.sftpColumnWidthsChosen = true
				return widths
			}
			widths[sftpColumnName] = target
			widths[right] += naturalName - target
			state.sftpColumnDraggedWidths[sftpColumnName], state.sftpColumnDraggedWidths[right] = widths[sftpColumnName], widths[right]
			state.sftpColumnNameMinWidth = 0
			state.sftpColumnWidthsChosen = true
			return widths
		}
		state.sftpColumnNameMinWidth = 0
	}
	return state.applySFTPColumnFit(widths, divider, fit)
}

func (state *State) resizeSFTPColumns(divider int, x float32, area gfx.Rect, gap float32) bool {
	keys, count := state.sftpColumns.visibleKeys()
	if divider < 0 || divider+1 >= count || area.Width <= 0 {
		return false
	}
	widths := state.sftpColumnMetrics(area.Width, gap)
	start := area.X + gap/2
	for _, key := range keys[:divider] {
		start += widths[key] + gap
	}
	state.applySFTPColumnResize(widths, divider, x-start, area.Width, gap)
	return true
}

func (state *State) sftpColumnFitWidth(folder *sftpFolder, canvas *gfx.Canvas, divider int) float32 {
	keys, count := state.sftpColumns.visibleKeys()
	if divider < 0 || divider+1 >= count {
		return 0
	}
	key := keys[divider]
	longest := float32(0)
	rows := folder.shownRows()
	for index := range min(len(rows), 1000) {
		row := &rows[index]
		if key == sftpColumnName {
			name := row.filenameLabel()
			if row.entry.IsLink() && row.entry.LinkTarget != "" {
				name += " → " + row.entry.LinkTarget
			}
			longest = max(longest, canvas.TextWidth(name, metrics.FontSizeM))
		} else {
			longest = max(longest, canvas.TextWidth(row.columnText(key), metrics.FontSizeS))
		}
	}
	if key == sftpColumnName {
		longest += sftpColumnIconWidth
	}
	return longest + sftpColumnNameGap
}

// pendingSFTPColumnMetrics applies a double-click's fit if one is waiting, then
// returns the widths this paint uses.
func (state *State) pendingSFTPColumnMetrics(view *sftpView, folder *sftpFolder, canvas *gfx.Canvas, area, gap float32) sftpColumnMetrics {
	metrics := state.sftpColumnMetrics(area, gap)
	if view == nil || !view.columnFitPending {
		return metrics
	}
	fit := state.sftpColumnFitWidth(folder, canvas, view.columnFitDivider)
	metrics = state.applySFTPColumnResize(metrics, view.columnFitDivider, fit, area, gap)
	view.columnFitPending = false
	return metrics
}

// paintSFTPColumnResize places a drag handle between adjacent visible header cells.
// clip bounds the visible header strip so scrolled-out dividers neither paint
// nor claim hits outside the panel.
func (state *State) paintSFTPColumnResize(canvas *gfx.Canvas, area, clip gfx.Rect, widths sftpColumnMetrics, gap float32, scope gfx.Scope, offset int) {
	keys, count := state.sftpColumns.visibleKeys()
	if clip.Width > 0 && clip.Height > 0 {
		canvas.Clip(gfx.Rect{X: clip.X, Y: clip.Y - 1, Width: clip.Width, Height: clip.Height + 2})
		defer canvas.Unclip()
	}
	x := area.X
	theme := state.Theme()
	for divider, key := range keys[:count-1] {
		x += widths[key] + gap/2
		if clip.Width <= 0 || (x+2.5 > clip.X && x-1.5 < clip.X+clip.Width) {
			rect := gfx.Rect{X: x, Y: area.Y, Width: 1, Height: area.Height}
			id := scope.At(offset + divider)
			canvas.Fill(rect, theme.Border)
			if canvas.Pressed() == id || canvas.Hovered() == id {
				line := theme.Ring
				if canvas.Pressed() == id {
					line = theme.Primary
				}
				canvas.Rounded(gfx.Rect{X: x - 1, Y: area.Y - 1, Width: 3, Height: area.Height + 2}, 1, line)
			}
			rect.X, rect.Width = x-1.5, 4
			canvas.HitWithOptions(id, rect, state.messages.Tools.FilesResizeColumn, gfx.HitOptions{
				Role: gfx.RoleSeparator, Cursor: gfx.PointerCursorResizeHorizontal, SkipFocus: true,
			})
		}
		x += gap / 2
	}
}

// sftpColumnPointer handles the docked file panel's column dividers. It runs
// with the list's pointer, before a row's press can take the divider.
func (state *State) sftpColumnPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.activeSection != sectionTerminal || state.modalBlocksPanel() || !state.sftpColumnResizeAvailable() {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	panel := &state.chrome.sftpPanel
	if panel.view != view || panel.columnArea.Width <= 0 {
		return gfx.EventResult{}, false
	}
	if view.columnDragging {
		switch event.Kind {
		case gfx.PointerMove:
			state.resizeSFTPColumns(view.columnDrag, event.X, panel.columnArea, 0)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case gfx.PointerUp, gfx.PointerExit:
			view.columnDragging = false
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}, false
	}
	column, ok := event.Target.In(hitSFTPPanelColumnDivider)
	if !ok || column >= state.sftpColumns.visibleOptional() {
		return gfx.EventResult{}, false
	}
	if event.ClickCount >= 2 {
		view.columnFitPending, view.columnFitDivider = true, column
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	view.columnDragging, view.columnDrag = true, column
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// paintColumnDividers draws one pane's column dividers over its header.
func (w *sftpWindow) paintColumnDividers(canvas *gfx.Canvas, side int, clip gfx.Rect) {
	area := w.ui.columnArea[side]
	if area.Width <= 0 {
		return
	}
	w.owner.paintSFTPColumnResize(canvas, area, clip, w.ui.columnWidths[side], sftpColumnNameGap, sftpWindowColumnDividers, side*int(sftpColumnCount-1))
}

// columnResizePointer handles the dual-pane window's column dividers, one side
// at a time. It runs before the window's early return for non-press events so
// the drag sees every move.
func (w *sftpWindow) columnResizePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if !w.owner.sftpColumnResizeAvailable() {
		return gfx.EventResult{}, false
	}
	for side := range w.ui.columnDragging {
		if !w.ui.columnDragging[side] {
			continue
		}
		switch event.Kind {
		case gfx.PointerMove:
			w.owner.resizeSFTPColumns(w.ui.columnDrag[side], event.X, w.ui.columnArea[side], sftpColumnNameGap)
			return gfx.EventResult{Handled: true, Repaint: true}, true
		case gfx.PointerUp, gfx.PointerExit:
			w.ui.columnDragging[side] = false
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{Handled: true}, true
	}
	if event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}, false
	}
	index, ok := event.Target.In(sftpWindowColumnDividers)
	if !ok || index >= 2*int(sftpColumnCount-1) {
		return gfx.EventResult{}, false
	}
	side, divider := index/int(sftpColumnCount-1), index%int(sftpColumnCount-1)
	if divider >= w.owner.sftpColumns.visibleOptional() || w.ui.columnArea[side].Width <= 0 {
		return gfx.EventResult{}, false
	}
	if event.ClickCount >= 2 {
		w.ui.columnFitPending[side], w.ui.columnFitDivider[side] = true, divider
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	w.ui.columnDragging[side], w.ui.columnDrag[side] = true, divider
	return gfx.EventResult{Handled: true, Repaint: true}, true
}
