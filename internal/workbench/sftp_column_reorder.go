package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var sftpColumnReorderHits = tree.Feature("sftp-column-reorder")

var (
	hitSFTPPanelColumnHeader = tree.ID(sftpColumnReorderHits, "panel-header")
	sftpWindowColumnHeader   = [2]gfx.ID{
		tree.ID(sftpColumnReorderHits, "window-header-local"),
		tree.ID(sftpColumnReorderHits, "window-header-remote"),
	}
)

// sftpColumnHeaderDrag holds the page DragState and cached callbacks for
// dragging optional SFTP column headers into a new order.
type sftpColumnHeaderDrag struct {
	state  ui.DragState
	accept func(source, target gfx.ID) bool
	drop   func(source, target gfx.ID)
	lastX  float32
}

func (w *sftpWindow) windowColumnReorderAvailable(side int) bool {
	prefs := w.ui.panes[side].columns
	return prefs == w.owner.sftpColumns && prefs.visibleOptional() >= 2
}

// sftpPanelColumnReorderAvailable reports whether the files panel can reorder
// columns. Auto-filled ownership columns are not part of the saved preferences,
// so reordering stays off until the user configures them explicitly.
func (state *State) sftpPanelColumnReorderAvailable() bool {
	prefs := state.sftpPanelColumns()
	return prefs == state.sftpColumns && prefs.visibleOptional() >= 2
}

// sftpColumnDropSlot computes the visible insertion slot (1..count) and screen
// X coordinate of the insertion indicator line for pointer x over a header strip.
func (state *State) sftpColumnDropSlot(prefs sftpColumnPreferences, area gfx.Rect, widths sftpColumnMetrics, gap, x float32) (slot int, indicatorX float32, ok bool) {
	keys, count := prefs.visibleKeys()
	if count < 3 || area.Width <= 0 {
		return 0, 0, false
	}
	colX := area.X + widths[keys[0]] + gap
	for i := 1; i < count; i++ {
		w := widths[keys[i]]
		if x < colX+w/2 {
			return i, colX - gap/2, true
		}
		colX += w + gap
	}
	return count, colX - gap/2, true
}

func (state *State) sftpColumnDragIsNoOp(prefs sftpColumnPreferences, sourceKey sftpColumnKey, slot int) bool {
	keys, count := prefs.visibleKeys()
	for i := 1; i < count; i++ {
		if keys[i] == sourceKey {
			return slot == i || slot == i+1
		}
	}
	return true
}

func (state *State) sftpPanelHeaderColumnKey(id gfx.ID) (sftpColumnKey, bool) {
	col, ok := id.In(hitSFTPColumnList)
	if !ok || col <= int(sftpColumnName) || col >= int(sftpColumnCount) {
		return 0, false
	}
	key := sftpColumnKey(col)
	if !state.sftpPanelColumns().enabled(key) {
		return 0, false
	}
	return key, true
}

func (state *State) ensureSFTPPanelColumnDrag() *sftpColumnHeaderDrag {
	drag := &state.sftpColumnDrag
	if drag.accept != nil {
		return drag
	}
	drag.accept = func(source, target gfx.ID) bool {
		if target != hitSFTPPanelColumnHeader || !state.sftpPanelColumnReorderAvailable() {
			return false
		}
		_, ok := state.sftpPanelHeaderColumnKey(source)
		return ok
	}
	drag.drop = func(source, target gfx.ID) {
		if target != hitSFTPPanelColumnHeader {
			return
		}
		key, ok := state.sftpPanelHeaderColumnKey(source)
		if !ok {
			return
		}
		s := &state.chrome.sftpPanel
		slot, _, ok := state.sftpColumnDropSlot(state.sftpPanelColumns(), s.columnArea, s.columnWidths, 0, drag.lastX)
		if !ok || !state.sftpColumns.moveVisibleOptional(key, slot) {
			return
		}
		state.sftpColumnNameMinWidth = 0
		state.save()
	}
	drag.state.OnMove = func(event gfx.PointerEvent) {
		drag.lastX = event.X
		s := &state.chrome.sftpPanel
		view := s.view.Value()
		if view == nil || !s.listHeader.Valid() {
			return
		}
		header := s.listHeader.Rect()
		folder := view.active()
		nudgeSFTPHeaderScrollX(folder, header, event.X)
	}
	return drag
}

func nudgeSFTPHeaderScrollX(folder *sftpFolder, header gfx.Rect, x float32) {
	if folder == nil || folder.listScroll == nil || folder.listScroll.MaxX() <= 0 || header.Width <= 48 {
		return
	}
	const edge = float32(24)
	const step = float32(12)
	scroll := folder.listScroll
	switch {
	case x < header.X+edge && scroll.OffsetX > 0:
		scroll.ScrollToX(max(scroll.OffsetX-step, 0))
		folder.scrollX = scroll.OffsetX
	case x > header.X+header.Width-edge && scroll.OffsetX < scroll.MaxX():
		scroll.ScrollToX(min(scroll.OffsetX+step, scroll.MaxX()))
		folder.scrollX = scroll.OffsetX
	}
}

func (state *State) paintSFTPPanelColumnReorder(canvas *gfx.Canvas) {
	drag := &state.sftpColumnDrag
	if !drag.state.Dragging() {
		return
	}
	s := &state.chrome.sftpPanel
	if !s.listHeader.Valid() {
		return
	}
	key, ok := state.sftpPanelHeaderColumnKey(drag.state.Source())
	if !ok {
		return
	}
	header := s.listHeader.Rect()
	state.paintSFTPColumnReorderOverlay(state.sftpPanelColumns(), canvas, drag, key, s.columnArea, header, s.columnWidths, 0)
}

func (state *State) paintSFTPColumnReorderOverlay(prefs sftpColumnPreferences, canvas *gfx.Canvas, drag *sftpColumnHeaderDrag, sourceKey sftpColumnKey, area, clip gfx.Rect, widths sftpColumnMetrics, gap float32) {
	theme := state.Theme()
	if !drag.state.Target().IsZero() && clip.Width > 0 && clip.Height > 0 {
		if slot, indicatorX, ok := state.sftpColumnDropSlot(prefs, area, widths, gap, drag.state.At().X); ok && !state.sftpColumnDragIsNoOp(prefs, sourceKey, slot) {
			canvas.Clip(gfx.Rect{X: clip.X - 2, Y: clip.Y - 2, Width: clip.Width + 4, Height: clip.Height + 4})
			x := min(max(indicatorX, clip.X), clip.X+clip.Width-2)
			canvas.Rounded(gfx.Rect{X: x - 1, Y: clip.Y + 1, Width: 2, Height: max(clip.Height-2, 4)}, 1, theme.Primary)
			canvas.Unclip()
		}
	}
	label := state.sftpColumnHeaderLabel(sourceKey)
	if label == "" {
		return
	}
	at := drag.state.At()
	pillWidth := canvas.TextWidth(label, metrics.FontSizeS) + 16
	const pillHeight = float32(22)
	pill := gfx.Rect{
		X:      at.X - pillWidth/2,
		Y:      at.Y - pillHeight - 6,
		Width:  pillWidth,
		Height: pillHeight,
	}
	canvas.PushLayer(popupLayer)
	defer canvas.PopLayer()
	canvas.Rounded(pill, cornerPx(4), withAlpha(theme.Popover, 0.94))
	canvas.RoundedOutline(pill, cornerPx(4), 1, theme.Primary)
	canvas.LabelCenter(label, pill, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: theme.Foreground})
}

func (w *sftpWindow) windowHeaderColumnKey(side int, id gfx.ID) (sftpColumnKey, bool) {
	col, ok := id.In(sftpWindowSortHits[side])
	if !ok || col <= int(sftpColumnName) || col >= int(sftpColumnCount) {
		return 0, false
	}
	key := sftpColumnKey(col)
	if !w.ui.panes[side].columns.enabled(key) {
		return 0, false
	}
	return key, true
}

func (w *sftpWindow) ensureColumnDrag(side int) *sftpColumnHeaderDrag {
	drag := &w.ui.columnReorder[side]
	if drag.accept != nil {
		return drag
	}
	drag.accept = func(source, target gfx.ID) bool {
		if target != sftpWindowColumnHeader[side] || !w.windowColumnReorderAvailable(side) {
			return false
		}
		_, ok := w.windowHeaderColumnKey(side, source)
		return ok
	}
	drag.drop = func(source, target gfx.ID) {
		if target != sftpWindowColumnHeader[side] || !w.windowColumnReorderAvailable(side) {
			return
		}
		key, ok := w.windowHeaderColumnKey(side, source)
		if !ok {
			return
		}
		slot, _, ok := w.owner.sftpColumnDropSlot(w.ui.panes[side].columns, w.ui.columnArea[side], w.ui.columnWidths[side], sftpColumnNameGap, drag.lastX)
		if !ok || !w.owner.sftpColumns.moveVisibleOptional(key, slot) {
			return
		}
		w.owner.sftpColumnNameMinWidth = 0
		w.owner.save()
		w.invalidate()
	}
	drag.state.OnMove = func(event gfx.PointerEvent) {
		drag.lastX = event.X
		header := w.ui.panes[side].header
		if !header.Valid() {
			return
		}
		if folder := w.sideFolder(side); folder != nil {
			nudgeSFTPHeaderScrollX(folder, header.Rect(), event.X)
		}
	}
	return drag
}

func (w *sftpWindow) paintColumnReorder(canvas *gfx.Canvas, side int) {
	drag := &w.ui.columnReorder[side]
	if !drag.state.Dragging() {
		return
	}
	header := w.ui.panes[side].header
	if !header.Valid() {
		return
	}
	key, ok := w.windowHeaderColumnKey(side, drag.state.Source())
	if !ok {
		return
	}
	w.owner.paintSFTPColumnReorderOverlay(w.ui.panes[side].columns, canvas, drag, key, w.ui.columnArea[side], header.Rect(), w.ui.columnWidths[side], sftpColumnNameGap)
}
