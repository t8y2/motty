package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// Drop regions are the two halves of each visible item, clipped to the
// scrollport. Viva resolves the gesture, including click suppression and Esc.
var commandDropSlots = tree.Sub(commandsHits, tree.Name("drop"))

type commandDrag struct {
	state    ui.DragState
	draw     func(*ui.DrawContext)
	accept   func(gfx.ID, gfx.ID) bool
	drop     func(gfx.ID, gfx.ID)
	bounds   gfx.Rect
	sections []commandSection
	parts    []commandDragPart
}

func (s *State) declareCommandDragOverlay() {
	if pins := &s.commands.pins; pins.drag.Dragging() {
		if i, ok := pins.drag.Source().In(hitCommandPin); ok && s.visibleCommandPin(i) {
			s.declareCommandDragLabel(pins.drag.At(), s.snippets.list[i].Name, false)
		}
		return
	}
	drag := &s.commands.drag
	if !drag.state.Dragging() || !s.commandDragEnabled() {
		return
	}
	source := drag.state.Source()
	var label string
	if index, ok := source.In(hitCommandsTag); ok && index >= 0 && index < len(s.snippets.list) {
		label = s.snippets.list[index].Name
	} else if index, ok := source.In(hitCommandsGroupHeading); ok && index >= 0 && index < len(drag.sections) {
		label = drag.sections[index].label
	}
	if label == "" {
		return
	}
	s.declareCommandDragLabel(drag.state.At(), label, s.commands.placement == commandsPlacementSide)
}

func (s *State) declareCommandDragLabel(at gfx.Point, label string, side bool) {
	frame := s.windowRect()
	size := s.Theme().Metrics.FontSizeS
	width := min(float32(240), ui.Canvas().TextWidthWeight(label, size, gfx.WeightMedium)+22)
	x := max(float32(4), min(at.X-width/2, frame.Width-width-4))
	y := max(float32(4), at.Y-44)
	if side {
		// Keep the destination's label visible beside the floating command.
		x = min(at.X+12, frame.Width-width-4)
	}
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerDrag, Bounds: frame}).Children(func() {
		ui.Row().Absolute().Left(x).Top(y).Size(width, 26).PadX(9).Items(ui.Center).Background(s.pal.surface).
			Border(1, s.pal.line).Shadow(gfx.ShadowMD).Radius(cornerPx(6)).Children(func() {
			ui.Text(label).FontSize(size).Weight(gfx.WeightMedium).Color(s.pal.text).Ellipsis()
		})
	})
}

type commandDragPart struct {
	rect           gfx.Rect
	section, index int
}

func (s *State) beginCommandDrag(bounds gfx.Rect, sections []commandSection) {
	drag := &s.commands.drag
	drag.parts = drag.parts[:0]
	drag.bounds = bounds
	drag.sections = nil
	if !s.commandDragEnabled() {
		return
	}
	drag.sections = sections
	if drag.accept == nil {
		drag.accept = func(src, dst gfx.ID) bool { _, ok := s.commandDrop(src, dst); return ok }
		drag.drop = s.dropCommand
		drag.state.OnMove = s.scrollCommandDrag
	}
}

func (s *State) commandDragEnabled() bool {
	c := &s.commands
	return c.shown && c.sort == commandsSortCustom && s.modal == modalNone && !c.filterOpen && !c.sortOpen && !s.snippetMenu.open && s.commandsBarAvailable()
}

func (s *State) scrollCommandDrag(event gfx.PointerEvent) {
	c := &s.commands
	b := c.drag.bounds
	if c.maxOffset <= 0 || !pointInRect(event.X, event.Y, b) {
		return
	}
	pos, span := event.Y-b.Y, b.Height
	if c.placement == commandsPlacementBottom && !c.wrapped {
		pos, span = event.X-b.X, b.Width
	}
	edge := min(float32(16), span/4)
	if pos < edge {
		c.offset = max(0, c.offset-(edge-pos))
	}
	if pos > span-edge {
		c.offset = min(c.maxOffset, c.offset+pos-(span-edge))
	}
}

func (s *State) drawCommandItem(d *ui.DrawContext, r gfx.Rect, group commandSection, section, index int, side bool) {
	id := hitCommandsGroupHeading.At(section)
	if index < 0 {
		s.paintCommandHeading(d.Canvas, r, group, id, side)
	} else {
		id = hitCommandsTag.At(index)
		s.paintCommandTag(d.Canvas, r, s.snippets.list[index], id)
		s.openSnippetBarMenuOn(d.Canvas, id, index)
	}
	drag := &s.commands.drag
	if drag.sections == nil {
		return
	}
	d.DragSource(&drag.state, id, r)
	if drag.state.Source() == id {
		d.Canvas.RoundedOutline(r, cornerPx(6), 1, withAlpha(s.pal.accent, 0.65))
	}
	slot := len(drag.parts) * 2
	drag.parts = append(drag.parts, commandDragPart{r, section, index})
	a, b := r, r
	gap := float32(commandsTagGap) / 2
	if side {
		a.Y -= gap
		a.Height = r.Height/2 + gap
		b.Y += r.Height / 2
		b.Height = a.Height
	} else {
		a.X -= gap
		a.Width = r.Width/2 + gap
		b.X += r.Width / 2
		b.Width = a.Width
	}
	for i, area := range [...]gfx.Rect{a, b} {
		if clipped := intersectRect(area, drag.bounds); clipped.Width > 0 && clipped.Height > 0 {
			d.DropTarget(&drag.state, commandDropSlots.At(slot+i), clipped, drag.accept, drag.drop)
		}
	}
}

type commandMove struct {
	src, dst snippetTreeEntry
	where    ui.TreeDrop
	part     int
}

func (s *State) commandDrop(source, target gfx.ID) (commandMove, bool) {
	var move commandMove
	drag := &s.commands.drag
	slot, ok := target.In(commandDropSlots)
	if !ok || slot < 0 || slot/2 >= len(drag.parts) || len(drag.sections) == 0 || !s.commandDragEnabled() {
		return move, false
	}
	move.part = slot / 2
	part := drag.parts[move.part]
	section := drag.sections[part.section]
	move.where = ui.TreeDropBefore
	if slot%2 == 1 {
		move.where = ui.TreeDropAfter
	}
	if from, ok := source.In(hitCommandsGroupHeading); ok && from >= 0 && from < len(drag.sections) {
		// Moving a heading reorders a whole sibling subtree. The drawer never
		// reparents a folder or changes a path as a side effect of sorting.
		move.src = snippetTreeEntry{folder: true, group: drag.sections[from].path}
		move.dst = snippetTreeEntry{folder: true, group: section.path}
		if !section.hasHeading() || !reorderSnippetSiblings(move.src, move.dst, move.where) {
			return move, false
		}
		if part.index >= 0 {
			move.where = ui.TreeDropAfter
		}
		return move, true
	}
	from, ok := source.In(hitCommandsTag)
	list := s.snippets.list
	if !ok || from < 0 || from >= len(list) || from == part.index {
		return move, false
	}
	move.src = snippetTreeEntry{snippet: from, group: list[from].Group}
	move.dst = snippetTreeEntry{snippet: part.index, group: section.path, folder: part.index < 0}
	if move.dst.folder {
		move.where = ui.TreeDropInside
	}
	return move, s.canDropSnippetEntries(move.src, move.dst, move.where)
}

func (s *State) dropCommand(source, target gfx.ID) {
	move, ok := s.commandDrop(source, target)
	if !ok {
		return
	}
	form := &s.snippets
	selected := ""
	if form.selected >= 0 && form.selected < len(form.list) {
		selected = form.list[form.selected].recordID
	}
	folder := form.selectedFolder
	s.dropSnippetEntries(move.src, move.dst, move.where)
	if index := s.snippetIndexByRecordID(selected); index >= 0 && index != form.selected {
		form.selected, form.selectedFolder = index, folder
		s.refreshSnippets()
	}
}

func (s *State) paintCommandDrop(canvas *gfx.Canvas) {
	drag := &s.commands.drag
	if !drag.state.Dragging() {
		return
	}
	move, ok := s.commandDrop(drag.state.Source(), drag.state.Target())
	if !ok {
		return
	}
	part := drag.parts[move.part]
	after := move.where == ui.TreeDropAfter
	if move.src.folder {
		// A group's far edge follows the last visible descendant, even when
		// the group spans more than one line.
		for _, p := range drag.parts {
			if !snippetGroupWithin(drag.sections[p.section].path, move.dst.group) {
				continue
			}
			part = p
			if !after {
				break
			}
		}
	}
	r := part.rect
	if move.where == ui.TreeDropInside {
		canvas.Rounded(r, cornerPx(6), withAlpha(s.pal.accent, 0.1))
		canvas.RoundedOutline(r, cornerPx(6), 1, s.pal.accent)
		return
	}
	b := drag.bounds
	if s.commands.placement == commandsPlacementSide {
		y := r.Y - commandsTagGap/2
		if after {
			y = r.Bottom() + commandsTagGap/2
		}
		r.Y, r.Height = min(max(y-1, b.Y), b.Bottom()-2), 2
	} else {
		x := r.X - commandsTagGap/2
		if after {
			x = r.Right() + commandsTagGap/2
		}
		r.X, r.Width = min(max(x-1, b.X), b.Right()-2), 2
	}
	canvas.Rounded(r, 1, s.pal.accent)
}
