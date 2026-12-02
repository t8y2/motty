package workbench

import (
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

var sftpColumnMinimums = [sftpColumnCount]float32{sftpColumnMinName, sftpColumnMinSize, sftpColumnMinModified, 36, 36, 40}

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

func (prefs sftpColumnPreferences) resizeAvailable() bool {
	// Size or date alone uses the file lists' compact layout. Ownership and
	// permissions can be resized even when they are the only optional column.
	for _, entry := range prefs.entries {
		if entry.Enabled && entry.Key >= sftpColumnOwner {
			return true
		}
	}
	return prefs.visibleOptional() >= 2
}

func (state *State) sftpColumnResizeAvailable() bool {
	return state.sftpColumns.resizeAvailable()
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

// The name takes the space left by the visible columns. In a very narrow
// pane, share what is left between optional columns so the filename stays readable.
func (state *State) sftpColumnMetrics(area, gap float32) sftpColumnMetrics {
	return state.sftpColumnMetricsFor(state.sftpColumns, area, gap)
}

func (state *State) sftpColumnMetricsFor(prefs sftpColumnPreferences, area, gap float32) sftpColumnMetrics {
	size, modified := state.sftpColumnWidths(area)
	widths := sftpColumnMetrics{0, size, modified, 74, 74, 72}
	keys, count := prefs.visibleKeys()
	space := max(0, area-float32(count-1)*gap)
	name := space
	for _, key := range keys[1:count] {
		if state.sftpColumnWidthsChosen && state.sftpColumnDraggedWidths[key] > 0 {
			widths[key] = state.sftpColumnDraggedWidths[key]
		}
		name -= widths[key]
	}
	// The legacy default contracts size before the modification time.
	for _, key := range keys[1:count] {
		take := min(max(sftpColumnMinName-name, 0), max(widths[key]-sftpColumnMinimums[key], 0))
		widths[key] -= take
		name += take
	}
	// A cramped pane still needs a readable filename when several columns are enabled.
	minName := min(sftpColumnMinName, space/2)
	if name < minName {
		scale := (space - minName) / (space - name)
		for _, key := range keys[1:count] {
			widths[key] *= scale
		}
		name = minName
	}
	widths[sftpColumnName] = max(0, name)
	if !state.sftpColumnWidthsChosen {
		state.sftpColumnDraggedWidths = widths
	}
	return widths
}

// A divider belongs to adjacent visible columns, including after reordering.
func (state *State) applySFTPColumnFit(widths sftpColumnMetrics, divider int, fit float32) sftpColumnMetrics {
	return state.applySFTPColumnFitFor(state.sftpColumns, widths, divider, fit)
}

func (state *State) applySFTPColumnFitFor(prefs sftpColumnPreferences, widths sftpColumnMetrics, divider int, fit float32) sftpColumnMetrics {
	keys, count := prefs.visibleKeys()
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

func (state *State) resizeSFTPColumns(divider int, x float32, area gfx.Rect, gap float32) bool {
	return state.resizeSFTPColumnsFor(state.sftpColumns, divider, x, area, gap)
}

func (state *State) resizeSFTPColumnsFor(prefs sftpColumnPreferences, divider int, x float32, area gfx.Rect, gap float32) bool {
	keys, count := prefs.visibleKeys()
	if divider < 0 || divider+1 >= count || area.Width <= 0 {
		return false
	}
	widths := state.sftpColumnMetricsFor(prefs, area.Width, gap)
	start := area.X + gap/2
	for _, key := range keys[:divider] {
		start += widths[key] + gap
	}
	state.applySFTPColumnFitFor(prefs, widths, divider, x-start)
	return true
}

func (state *State) sftpColumnFitWidth(folder *sftpFolder, canvas *gfx.Canvas, divider int) float32 {
	return state.sftpColumnFitWidthFor(state.sftpColumns, folder, canvas, divider)
}

func (state *State) sftpColumnFitWidthFor(prefs sftpColumnPreferences, folder *sftpFolder, canvas *gfx.Canvas, divider int) float32 {
	keys, count := prefs.visibleKeys()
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
	return state.pendingSFTPColumnMetricsFor(state.sftpColumns, view, folder, canvas, area, gap)
}

func (state *State) pendingSFTPColumnMetricsFor(prefs sftpColumnPreferences, view *sftpView, folder *sftpFolder, canvas *gfx.Canvas, area, gap float32) sftpColumnMetrics {
	metrics := state.sftpColumnMetricsFor(prefs, area, gap)
	if view == nil || !view.columnFitPending {
		return metrics
	}
	fit := state.sftpColumnFitWidthFor(prefs, folder, canvas, view.columnFitDivider)
	metrics = state.applySFTPColumnFitFor(prefs, metrics, view.columnFitDivider, fit)
	view.columnFitPending = false
	return metrics
}

// paintSFTPColumnResize places a drag handle between adjacent visible header cells.
func (state *State) paintSFTPColumnResize(canvas *gfx.Canvas, area gfx.Rect, widths sftpColumnMetrics, gap float32, scope gfx.Scope, offset int) {
	state.paintSFTPColumnResizeFor(state.sftpColumns, canvas, area, widths, gap, scope, offset)
}

func (state *State) paintSFTPColumnResizeFor(prefs sftpColumnPreferences, canvas *gfx.Canvas, area gfx.Rect, widths sftpColumnMetrics, gap float32, scope gfx.Scope, offset int) {
	keys, count := prefs.visibleKeys()
	x := area.X
	theme := state.Theme()
	for divider, key := range keys[:count-1] {
		x += widths[key] + gap/2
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
		x += gap / 2
	}
}

// sftpColumnPointer handles the docked file panel's column dividers. It runs
// with the list's pointer, before a row's press can take the divider.
func (state *State) sftpColumnPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	panel := &state.chrome.sftpPanel
	prefs := panel.paintColumns
	if state.activeSection != sectionTerminal || state.modal != modalNone || !prefs.resizeAvailable() {
		return gfx.EventResult{}, false
	}
	if panel.view != view || panel.columnArea.Width <= 0 {
		return gfx.EventResult{}, false
	}
	if view.columnDragging {
		switch event.Kind {
		case gfx.PointerMove:
			state.resizeSFTPColumnsFor(prefs, view.columnDrag, event.X, panel.columnArea, 0)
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
	if !ok || column >= prefs.visibleOptional() {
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
func (w *sftpWindow) paintColumnDividers(canvas *gfx.Canvas, side int) {
	area := w.ui.columnArea[side]
	if area.Width <= 0 {
		return
	}
	w.owner.paintSFTPColumnResize(canvas, area, w.ui.columnWidths[side], sftpColumnNameGap, sftpWindowColumnDividers, side*int(sftpColumnCount-1))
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
