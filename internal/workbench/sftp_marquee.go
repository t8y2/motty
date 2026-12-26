package workbench

import (
	"math"

	"github.com/vivaui/viva/gfx"
)

// sftpMarqueeThreshold is how far the pointer must travel after a press on the
// list's background before the press becomes a drag selection.
const sftpMarqueeThreshold = 3

// sftpMarqueeGutter is the strip kept clear around the window's rows and above
// and below the panel's: a press there is on the list's background, so a list
// whose rows fill it can still be drag selected. The docked panel's own padding
// is the strip beside its rows, which its list spans.
const sftpMarqueeGutter = float32(10)

// sftpMarquee is a drag selection over a file list: a press on the list's
// background that is dragged selects every row between the press and the
// pointer, as a file manager's rubber band does. A press on a row is left to
// the row handlers, so dragging files keeps working. A press that never moves
// far enough is a click on the background: like a file manager, it clears the
// selection, Shift widens it from the anchor, and Command or Control keeps it.
type sftpMarquee struct {
	armed  bool // pressed on the background, not yet a drag
	active bool // the drag passed the threshold and owns the selection
	local  bool // the detached window's pane the drag started in
	folder *sftpFolder
	// viewport is where the rows show in window coordinates: the list without
	// the gutters around them. Rows are counted from its top, a pointer at an
	// edge scrolls it, and the box the drag paints is clipped to the list.
	viewport gfx.Rect
	start    gfx.Point
	at       gfx.Point
	// startRow is the row the press was on, row the row under the pointer now,
	// and anchor the folder's Shift anchor when the press was made. They count
	// past the ends of the rows: a press in the empty space below the last row
	// is on a row past it, so the drag covers no file until it reaches one.
	startRow int
	row      int
	anchor   int
	additive bool // Command or Control held: the drag adds to what was selected
	shift    bool // Shift held: the drag ranges from the anchor
	base     []bool
}

func (m *sftpMarquee) begin(folder *sftpFolder, local bool, list gfx.Rect, at gfx.Point, modifiers gfx.Modifiers) {
	*m = sftpMarquee{folder: folder, local: local, viewport: list, start: at, at: at, anchor: folder.anchor}
	m.additive = modifiers&(gfx.ModifierMeta|gfx.ModifierControl) != 0
	m.shift = modifiers&gfx.ModifierShift != 0
	m.startRow = m.rowAt(at.Y)
	m.row = m.startRow
	if m.additive {
		m.base = make([]bool, len(folder.rows))
		for i := range folder.rows {
			m.base[i] = folder.rows[i].selected
		}
	}
}

// scrollOffset is how far the list is scrolled, read live: an edge scroll the
// drag asked for shows here before the next paint.
func (m *sftpMarquee) scrollOffset() float32 {
	if scroll := m.folder.listScroll; scroll != nil {
		return scroll.Offset
	}
	return m.folder.scrollOffset
}

// rowAt is the row the pointer's line falls on, counted from the list's top and
// not kept within the rows: the empty space below the last row is a row past
// it, so a drag from there selects nothing until it reaches a file.
func (m *sftpMarquee) rowAt(y float32) int {
	return int((y - m.viewport.Y + m.scrollOffset()) / sftpRowHeight)
}

// scrollToPointer scrolls the list so the row under a pointer outside the
// viewport comes into view. Each motion re-reads the row, so a pointer far past
// the edge scrolls farther than one just beyond it.
func (m *sftpMarquee) scrollToPointer() {
	scroll := m.folder.listScroll
	if scroll == nil || scroll.Viewport <= 0 || len(m.folder.rows) == 0 {
		return
	}
	y := m.at.Y
	switch {
	case y < m.viewport.Y:
		index := max(m.rowAt(y), 0)
		scroll.ScrollTo(float32(index) * sftpRowHeight)
	case y >= m.viewport.Y+scroll.Viewport:
		index := max(m.rowAt(y), 0)
		end := float32(len(m.folder.rows))*sftpRowHeight - scroll.Viewport
		scroll.ScrollTo(min(float32(index+1)*sftpRowHeight-scroll.Viewport, max(end, 0)))
	}
}

// apply mirrors the rows the drag covers into the folder's selection, the way
// a plain click selects one row and Control and Shift widen it.
func (m *sftpMarquee) apply() {
	rows := m.folder.rows
	if len(rows) == 0 {
		return
	}
	from, to := min(m.startRow, m.row), max(m.startRow, m.row)
	if m.shift {
		anchor := min(max(m.anchor, 0), len(rows)-1)
		from, to = min(anchor, m.row), max(anchor, m.row)
	}
	for i := range rows {
		selected := i >= from && i <= to
		if m.additive && m.base != nil {
			selected = selected || m.base[i]
		}
		if rows[i].selected != selected {
			rows[i].selected = selected
			rows[i].cells[0] = sftpSelectionCell(selected)
		}
	}
	m.folder.selected = min(max(m.row, -1), len(rows)-1)
	if !m.shift {
		m.folder.anchor = min(max(m.startRow, 0), len(rows)-1)
	}
	m.folder.listNeedsSeed = true
}

// paintBand draws the drag's selection box over the list, clipped to it the way
// the box's selection is: a box hanging below the last row keeps the rows clear.
// The wash and its edge are the theme's accent at low alpha, so what is under
// the box stays visible and a custom theme recolors the box too.
func (m *sftpMarquee) paintBand(canvas *gfx.Canvas, list gfx.Rect, accent gfx.Color) {
	if !m.active {
		return
	}
	left := max(min(m.start.X, m.at.X), list.X)
	right := min(max(m.start.X, m.at.X), list.X+list.Width)
	top := max(min(m.start.Y, m.at.Y), list.Y)
	bottom := min(max(m.start.Y, m.at.Y), list.Y+list.Height)
	if right <= left || bottom <= top {
		return
	}
	band := gfx.Rect{X: left, Y: top, Width: right - left, Height: bottom - top}
	canvas.Fill(band, withAlpha(accent, 0.14))
	canvas.RoundedOutline(band, 0, 1, withAlpha(accent, 0.6))
}

// settle extends the drag to the pointer at at and reports whether it acted: it
// starts acting once the pointer has travelled past the threshold, so a click
// on the background stays a click.
func (m *sftpMarquee) settle(at gfx.Point) bool {
	m.at = at
	if !m.active {
		if math.Hypot(float64(at.X-m.start.X), float64(at.Y-m.start.Y)) < sftpMarqueeThreshold {
			return false
		}
		m.active = true
	}
	m.scrollToPointer()
	m.row = m.rowAt(at.Y)
	m.apply()
	return true
}

// click ends a press that never became a drag the way a file manager treats a
// click on the background: a plain click clears the selection, Shift selects
// the range from the anchor to the pressed row, and Command or Control leaves
// the selection alone. It reports whether the selection changed.
func (m *sftpMarquee) click() bool {
	if m.active {
		return false
	}
	switch {
	case m.additive:
		return false
	case m.shift:
		m.row = m.rowAt(m.at.Y)
		m.apply()
		return true
	default:
		m.folder.clearSelection()
		return true
	}
}

// finish lets the gesture go. It reports whether the press had become a drag,
// so the caller tells a drag's end from a click's.
func (m *sftpMarquee) finish() bool {
	active := m.active
	m.armed, m.active = false, false
	m.base = nil
	return active
}

// sftpMarqueePointer starts a drag selection on the docked file panel's list
// background and extends it while the press captures the pointer. The press on
// a row goes on to the row handlers, so files are still dragged by their rows.
func (state *State) sftpMarqueePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Target != hitSFTPListBackground {
		return gfx.EventResult{}, false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || state.activeSection != sectionTerminal || state.modalBlocksPanel() || session.files == nil {
		return gfx.EventResult{}, false
	}
	view := session.files
	marquee := &view.marquee
	if event.Kind == gfx.PointerDown {
		*marquee = sftpMarquee{}
		if event.Button != gfx.PointerButtonPrimary || event.ClickCount < 1 {
			return gfx.EventResult{}, false
		}
		if view.dialog != sftpDialogNone || view.editPath != "" {
			return gfx.EventResult{}, false
		}
		folder := view.active()
		if folder.searching() || len(folder.rows) == 0 {
			return gfx.EventResult{}, false
		}
		s := &state.chrome.sftpPanel
		if s.view.Value() != view || !s.listSlot.Valid() || s.listRows.Width <= 0 {
			return gfx.EventResult{}, false
		}
		marquee.begin(folder, view.local, s.listRows, gfx.Point{X: event.X, Y: event.Y}, event.Modifiers)
		marquee.armed = true
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if !marquee.armed {
		return gfx.EventResult{}, false
	}
	switch event.Kind {
	case gfx.PointerMove:
		if marquee.settle(gfx.Point{X: event.X, Y: event.Y}) {
			view.setItemCountStatus(state.messages.SFTPItemsFmt, selectedSFTPCount(view))
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerUp:
		changed := false
		if marquee.active {
			changed = marquee.settle(gfx.Point{X: event.X, Y: event.Y})
		} else {
			changed = marquee.click()
		}
		marquee.finish()
		if changed {
			view.setItemCountStatus(state.messages.SFTPItemsFmt, selectedSFTPCount(view))
		}
		return gfx.EventResult{Handled: true, Repaint: true}, true
	case gfx.PointerExit:
		marquee.finish()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// marqueePointer is sftpMarqueePointer for the detached window's panes. A blank
// press on a pane's list starts the drag; the rows keep their own presses.
func (w *sftpWindow) marqueePointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	handled := gfx.EventResult{Handled: true, Repaint: true}
	marquee := &w.marquee
	if event.Kind == gfx.PointerDown {
		*marquee = sftpMarquee{}
		if event.Button != gfx.PointerButtonPrimary || event.ClickCount < 1 {
			return gfx.EventResult{}, false
		}
		for side, id := range sftpWindowList {
			if event.Target != id {
				continue
			}
			tab := w.visibleTabOn(side)
			if tab == nil || !tab.ready() {
				return gfx.EventResult{}, false
			}
			local := tab.isLocal()
			folder := tab.folder()
			if tab.view.dialog != sftpDialogNone || folder.searching() || len(folder.rows) == 0 {
				return gfx.EventResult{}, false
			}
			if (!local && tab.view.busy) || (local && tab.view.localBusy) {
				return gfx.EventResult{}, false
			}
			if !pointInRect(event.X, event.Y, w.ui.list[side]) {
				return gfx.EventResult{}, false
			}
			w.cancelDrag()
			w.setActiveSide(side)
			marquee.begin(folder, local, w.ui.listRows[side], gfx.Point{X: event.X, Y: event.Y}, event.Modifiers)
			marquee.armed = true
			return handled, true
		}
		return gfx.EventResult{}, false
	}
	if !marquee.armed {
		return gfx.EventResult{}, false
	}
	switch event.Kind {
	case gfx.PointerMove:
		if marquee.settle(gfx.Point{X: event.X, Y: event.Y}) {
			w.markSideSelectionChanged(w.activeSide)
		}
		return handled, true
	case gfx.PointerUp:
		changed := false
		if marquee.active {
			changed = marquee.settle(gfx.Point{X: event.X, Y: event.Y})
		} else {
			changed = marquee.click()
		}
		marquee.finish()
		if changed {
			w.markSideSelectionChanged(w.activeSide)
		}
		return handled, true
	case gfx.PointerExit:
		marquee.finish()
		return handled, true
	}
	return gfx.EventResult{}, false
}
