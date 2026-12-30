package workbench

import (
	"math"

	"github.com/vivaui/viva/gfx"
)

// The file lists share widths by column key. The name fills the remaining space.
const (
	sftpColumnMinName        = float32(120)
	sftpColumnMinSize        = float32(54)
	sftpColumnMinModified    = float32(76)
	sftpColumnIconWidth      = float32(16)
	sftpColumnNameGap        = float32(8)
	sftpColumnHeaderInset    = float32(4)
	sftpColumnOwnerWidth     = float32(74)
	sftpColumnGroupWidth     = float32(74)
	sftpColumnMinPermissions = float32(32)

	sftpCompactColumnDetail = float32(54)
	sftpCompactMinName      = float32(90)
)

var sftpColumnMinimums = [sftpColumnCount]float32{sftpColumnMinName, sftpColumnMinSize, sftpColumnMinModified, 56, 56, sftpColumnMinPermissions}

var sftpColumnResizeHits = tree.Feature("sftp-column-resize")

var (
	hitSFTPPanelColumnDivider = tree.Sub(sftpColumnResizeHits, tree.Name("panel-divider"))
	sftpWindowColumnDividers  = tree.Sub(sftpColumnResizeHits, tree.Name("window-divider"))
)

// measureSFTPColumnText measures localized headers at the current interface font.
func (state *State) measureSFTPColumnText(canvas *gfx.Canvas, prefs sftpColumnPreferences) {
	// Reserve both sort directions so toggling the arrow never moves a divider.
	for key := sftpColumnSize; key <= sftpColumnPermissions; key++ {
		if !prefs.enabled(key) {
			continue
		}
		header := &state.sftpHeaderTexts[key]
		label := state.sftpColumnHeaderLabel(key)
		ascending := canvas.TextWidth(header.sorted(label, false), metrics.FontSizeS)
		descending := canvas.TextWidth(header.sorted(label, true), metrics.FontSizeS)
		header.width = max(ascending, descending) + sftpColumnHeaderInset
	}
}

// Column widths are indexed by column key. The display order is a separate preference.
type sftpColumnMetrics [sftpColumnCount]float32

// Keep only numbers for off-screen rows. A zero width means the cell has
// not been measured in the current font or date layout.
type sftpRowWidths struct {
	size, modified, permissions float32
}

// Filtering changes the maxima, but the matching rows keep their measurements.
type sftpColumnFit struct {
	fontSize   float32
	generation uint32
	dateLayout string
	columns    sftpColumnPreferences
	widths     sftpColumnMetrics
	valid      bool
}

func sftpDateText(text, layout string) string {
	if layout != "" && layout != sftpModifiedLayout && len(text) >= 5+len(layout) {
		return text[5 : 5+len(layout)]
	}
	return text
}

// Keep the minutes visible when a divider takes space away from the year.
// Capture this once per paint so a later filter change cannot blank the date.
func (fit sftpColumnFit) displayDateLayout(width float32) string {
	if fit.dateLayout == sftpModifiedLayout && width < fit.widths[sftpColumnModified]-sftpColumnNameGap {
		return sftpModifiedLayout[5:]
	}
	return fit.dateLayout
}

func (folder *sftpFolder) fitColumns(canvas *gfx.Canvas, prefs sftpColumnPreferences, dateLayout string) sftpColumnMetrics {
	fit := &folder.columnFit
	size, generation := metrics.FontSizeS, canvas.FontGeneration()
	if fit.fontSize != size || fit.generation != generation {
		for i := range folder.allRows {
			folder.allRows[i].widths = sftpRowWidths{}
		}
	} else if fit.dateLayout != dateLayout {
		for i := range folder.allRows {
			folder.allRows[i].widths.modified = 0
		}
	} else if fit.valid && fit.columns == prefs {
		return fit.widths
	}
	*fit = sftpColumnFit{fontSize: size, generation: generation, dateLayout: dateLayout, columns: prefs, valid: true}
	widths := &fit.widths
	showSize := prefs.enabled(sftpColumnSize)
	showModified := prefs.enabled(sftpColumnModified)
	showPermissions := prefs.enabled(sftpColumnPermissions)
	if !showSize && !showModified && !showPermissions {
		return *widths
	}
	if showPermissions {
		widths[sftpColumnPermissions] = canvas.TextWidth("drwxrwxrwx", size)
	}
	for _, row := range folder.rows {
		w := &row.widths
		if showSize {
			if w.size == 0 {
				w.size = canvas.TextWidth(row.sizeText(), size)
			}
			widths[sftpColumnSize] = max(widths[sftpColumnSize], w.size)
		}
		if showModified {
			if w.modified == 0 {
				var text string
				if row.columns == nil {
					text = row.entry.ModTime.Local().Format(dateLayout)
				} else {
					text = sftpDateText(row.columnText(sftpColumnModified), dateLayout)
				}
				w.modified = canvas.TextWidth(text, size)
			}
			widths[sftpColumnModified] = max(widths[sftpColumnModified], w.modified)
		}
		if showPermissions {
			if w.permissions == 0 {
				var text string
				if row.columns == nil {
					text = sftpPermissionText(row.entry.Mode)
				} else {
					text = row.columnText(sftpColumnPermissions)
				}
				w.permissions = canvas.TextWidth(text, size)
			}
			widths[sftpColumnPermissions] = max(widths[sftpColumnPermissions], w.permissions)
		}
	}
	for _, key := range [...]sftpColumnKey{sftpColumnSize, sftpColumnModified, sftpColumnPermissions} {
		if prefs.enabled(key) {
			widths[key] += sftpColumnNameGap
		}
	}
	return *widths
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

// sftpPanelColumns returns the column preferences the files panel currently
// shows. The panel scratch holds the effective set chosen for its width, which
// falls back to the saved preferences before the first declaration.
func (state *State) sftpPanelColumns() sftpColumnPreferences {
	prefs := state.chrome.sftpPanel.columns
	if prefs.entries[0].Key != sftpColumnName || !prefs.entries[0].Enabled {
		return state.sftpColumns
	}
	return prefs
}

// sftpPanelColumnPreferences returns the columns a file pane shows for its
// width. A remote folder auto-fills ownership and permission columns for default
// or legacy layouts with no detail columns. A wider detached window fits the regular
// layout, narrower panels fit the compact layout, and a docked panel too narrow
// for either keeps its readable name column and scrolls sideways. compact
// reports that the narrow compact layout was used.
func (state *State) sftpPanelColumnPreferences(area, gap float32, local bool) (prefs sftpColumnPreferences, compact bool) {
	prefs = state.sftpColumns
	if local {
		return prefs, false
	}
	prefs = prefs.withDetails()
	if prefs == state.sftpColumns {
		return prefs, false
	}
	keys, count := prefs.visibleKeys()
	need := float32(0)
	for index, key := range keys[:count] {
		if index > 0 {
			need += gap
		}
		if key == sftpColumnName {
			need += sftpColumnMinName
			continue
		}
		// Auto-filled columns decide compact from their intrinsic minimums only.
		// Chosen or dragged widths belong to another layout and must not flip
		// this pane between regular and compact while its own resize is in flight.
		need += sftpColumnMinimums[key]
	}
	if area >= need {
		return prefs, false
	}
	return prefs, true
}

func (state *State) sftpPanelColumnMetrics(prefs sftpColumnPreferences, area, gap float32, compact bool, widths sftpColumnMetrics) sftpColumnMetrics {
	if !compact {
		return state.sftpColumnMetricsFor(prefs, area, gap, widths)
	}
	widths[sftpColumnOwner], widths[sftpColumnGroup] = sftpCompactColumnDetail, sftpCompactColumnDetail
	keys, count := prefs.visibleKeys()
	space := max(0, area-float32(count-1)*gap)
	name := space
	for _, key := range keys[1:count] {
		widths[key] = max(widths[key], state.sftpHeaderTexts[key].width)
		name -= widths[key]
	}
	if name < sftpCompactMinName {
		// A narrow panel cannot hold every column; keep the name beside size
		// and modified time readable and let the rest scroll sideways.
		fixed, visibleAfter := float32(0), 0
		for _, key := range keys[1:count] {
			if key == sftpColumnSize || key == sftpColumnModified {
				fixed += widths[key]
				visibleAfter++
			}
		}
		name = max(area-float32(visibleAfter)*gap-fixed, sftpCompactMinName)
	}
	widths[sftpColumnName] = name
	return widths
}

// The name takes the space left by the visible columns. When the visible
// columns do not fit in a narrow pane, keep readable widths and let the list
// scroll sideways instead of crushing the columns into ellipses.
func (state *State) sftpColumnMetrics(area, gap float32) sftpColumnMetrics {
	return state.sftpColumnMetricsFor(state.sftpColumns, area, gap, sftpColumnMinimums)
}

func (state *State) sftpColumnMetricsFor(prefs sftpColumnPreferences, area, gap float32, widths sftpColumnMetrics) sftpColumnMetrics {
	widths[sftpColumnOwner], widths[sftpColumnGroup] = sftpColumnOwnerWidth, sftpColumnGroupWidth
	keys, count := prefs.visibleKeys()
	space := max(0, area-float32(count-1)*gap)
	name := space
	minimums := sftpColumnMinimums
	// Keep the user's widths for layouts that still offer resize handles.
	manual := state.sftpColumnWidthsChosen && prefs.resizeAvailable()
	for _, key := range keys[1:count] {
		if manual && state.sftpColumnDraggedWidths[key] > 0 {
			widths[key] = state.sftpColumnDraggedWidths[key]
		} else {
			// Only Owner and Group can give up space without clipping fitted data.
			if key != sftpColumnOwner && key != sftpColumnGroup {
				minimums[key] = widths[key]
			}
			minimums[key] = max(minimums[key], state.sftpHeaderTexts[key].width)
			widths[key] = max(widths[key], minimums[key])
		}
		name -= widths[key]
	}
	minName := sftpColumnMinName
	if manual && state.sftpColumnNameMinWidth > minName {
		minName = state.sftpColumnNameMinWidth
	}
	if name < minName {
		// Only contract unchosen optional columns toward their minimums when
		// that is enough to avoid horizontal scrolling altogether. Once the
		// columns overflow anyway, preserve their readable widths.
		if !manual {
			slack := float32(0)
			for _, key := range keys[1:count] {
				slack += max(widths[key]-minimums[key], 0)
			}
			if name+slack >= minName {
				for _, key := range keys[1:count] {
					take := min(max(minName-name, 0), max(widths[key]-minimums[key], 0))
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
	return widths
}

func (state *State) sftpColumnTotalWidth(widths sftpColumnMetrics, gap float32) float32 {
	return state.sftpColumnTotalWidthFor(state.sftpColumns, widths, gap)
}

func (state *State) sftpColumnTotalWidthFor(prefs sftpColumnPreferences, widths sftpColumnMetrics, gap float32) float32 {
	keys, count := prefs.visibleKeys()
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
	// A blocked drag or an already fitted divider must leave both columns
	// automatic so they can grow again when the filter changes.
	target := min(max(fit, low), high)
	if target == widths[left] {
		return widths
	}
	widths[left] = target
	widths[right] = total - widths[left]
	state.sftpColumnDraggedWidths[left], state.sftpColumnDraggedWidths[right] = widths[left], widths[right]
	state.sftpColumnWidthsChosen = true
	return widths
}

// applySFTPColumnResize adjusts a divider within a known column area. When the
// columns already overflow horizontally, resizing or fitting the name divider
// updates the name column's floor directly so horizontal scrolling expands or
// contracts without crushing or inflating its neighbor.
func (state *State) applySFTPColumnResizeFor(prefs sftpColumnPreferences, widths sftpColumnMetrics, divider int, fit, area, gap float32) sftpColumnMetrics {
	keys, count := prefs.visibleKeys()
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
			if target == widths[sftpColumnName] {
				return widths
			}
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
	return state.applySFTPColumnFitFor(prefs, widths, divider, fit)
}

func (state *State) resizeSFTPColumns(divider int, x float32, area gfx.Rect, gap float32) bool {
	prefs := state.sftpColumns
	return state.resizeSFTPColumnsWithMetrics(prefs, divider, x, area, gap, state.sftpColumnMetrics(area.Width, gap))
}

func (state *State) resizeSFTPColumnsWithMetrics(prefs sftpColumnPreferences, divider int, x float32, area gfx.Rect, gap float32, widths sftpColumnMetrics) bool {
	keys, count := prefs.visibleKeys()
	if divider < 0 || divider+1 >= count || area.Width <= 0 {
		return false
	}
	start := area.X + gap/2
	for _, key := range keys[:divider] {
		start += widths[key] + gap
	}
	state.applySFTPColumnResizeFor(prefs, widths, divider, x-start, area.Width, gap)
	return true
}

func (state *State) sftpColumnFitWidthFor(prefs sftpColumnPreferences, folder *sftpFolder, canvas *gfx.Canvas, divider int) float32 {
	keys, count := prefs.visibleKeys()
	if divider < 0 || divider+1 >= count {
		return 0
	}
	key := keys[divider]
	// Both lists measure these columns before applying a pending double-click.
	switch key {
	case sftpColumnSize, sftpColumnModified, sftpColumnPermissions:
		return max(folder.columnFit.widths[key], state.sftpHeaderTexts[key].width)
	}
	longest := float32(0)
	rows := folder.shownRows()
	for index := range min(len(rows), 1000) {
		row := rows[index]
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
	// Recursive search shows only names and paths, without a column header.
	if folder.searching() {
		if view != nil {
			view.columnFitPending = false
		}
		return sftpColumnMetrics{}
	}
	prefs := state.sftpPanelColumns()
	compact := state.chrome.sftpPanel.compactColumns
	dateLayout := sftpModifiedLayout
	if compact || area < 360 {
		dateLayout = sftpModifiedLayout[5:]
	}
	state.measureSFTPColumnText(canvas, prefs)
	widths := folder.fitColumns(canvas, prefs, dateLayout)
	metrics := state.sftpPanelColumnMetrics(prefs, area, gap, compact, widths)
	if view == nil || !view.columnFitPending {
		return metrics
	}
	view.columnFitPending = false
	if compact || !prefs.resizeAvailable() {
		return metrics
	}
	fit := state.sftpColumnFitWidthFor(prefs, folder, canvas, view.columnFitDivider)
	return state.applySFTPColumnResizeFor(prefs, metrics, view.columnFitDivider, fit, area, gap)
}

// paintSFTPColumnResize places a drag handle between adjacent visible header cells.
// clip bounds the visible header strip so scrolled-out dividers neither paint
// nor claim hits outside the panel.
func (state *State) paintSFTPColumnResize(prefs sftpColumnPreferences, canvas *gfx.Canvas, area, clip gfx.Rect, widths sftpColumnMetrics, gap float32, scope gfx.Scope, offset int) {
	keys, count := prefs.visibleKeys()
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
	prefs := state.sftpPanelColumns()
	if state.activeSection != sectionTerminal || state.modalBlocksPanel() || !prefs.resizeAvailable() || state.chrome.sftpPanel.compactColumns {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	panel := &state.chrome.sftpPanel
	if panel.view.Value() != view || panel.columnArea.Width <= 0 {
		return gfx.EventResult{}, false
	}
	if view.columnDragging {
		switch event.Kind {
		case gfx.PointerMove:
			state.resizeSFTPColumnsWithMetrics(prefs, view.columnDrag, event.X, panel.columnArea, 0, panel.columnWidths)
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
func (w *sftpWindow) paintColumnDividers(canvas *gfx.Canvas, side int, clip gfx.Rect) {
	area := w.ui.columnArea[side]
	if area.Width <= 0 {
		return
	}
	w.owner.paintSFTPColumnResize(w.ui.panes[side].columns, canvas, area, clip, w.ui.columnWidths[side], sftpColumnNameGap, sftpWindowColumnDividers, side*int(sftpColumnCount-1))
}

// columnResizePointer handles the dual-pane window's column dividers, one side
// at a time. It runs before the window's early return for non-press events so
// the drag sees every move.
func (w *sftpWindow) columnResizePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	for side := range w.ui.columnDragging {
		if !w.ui.columnDragging[side] {
			continue
		}
		switch event.Kind {
		case gfx.PointerMove:
			pane := &w.ui.panes[side]
			if pane.columnsResizable() && w.ui.columnDrag[side] < pane.columns.visibleOptional() {
				w.owner.resizeSFTPColumnsWithMetrics(pane.columns, w.ui.columnDrag[side], event.X, w.ui.columnArea[side], sftpColumnNameGap, w.ui.columnWidths[side])
			}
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
	pane := &w.ui.panes[side]
	if !pane.columnsResizable() || divider >= pane.columns.visibleOptional() || w.ui.columnArea[side].Width <= 0 {
		return gfx.EventResult{}, false
	}
	if event.ClickCount >= 2 {
		w.ui.columnFitPending[side], w.ui.columnFitDivider[side] = true, divider
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	w.ui.columnDragging[side], w.ui.columnDrag[side] = true, divider
	return gfx.EventResult{Handled: true, Repaint: true}, true
}
