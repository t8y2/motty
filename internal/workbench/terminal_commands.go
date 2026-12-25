package workbench

import (
	"fmt"
	"slices"

	"motty/internal/term"

	"github.com/vivaui/viva/gfx"
)

// terminalCommandView is the per-terminal part of command decorations that is
// not terminal content: which completed blocks the user folded and the row at
// the top of a view scrolled away from the live output. Collapse never changes
// the emulator, the PTY or the raw screen.
type terminalCommandView struct {
	enabled bool
	prompt  promptCommand

	collapsed map[uint64]bool
	follow    bool
	anchor    uint64 // logical line at the top when !follow
	anchorRow int    // rows below that logical line's first retained row
	// anchorGraphic is how many synthetic graphic rows below the anchor's
	// block start the view top sits, so scrolling inside a picture keeps its
	// exact position instead of snapping back to the picture's first row.
	anchorGraphic int
	generation    uint64

	layout terminalCommandLayout
}

type terminalCommandLayout struct {
	valid      bool
	rows       int
	cols       int
	version    uint64
	reflow     uint64
	generation uint64
	richGen    uint64
	hidden     []commandHiddenRange
	events     []layoutEvent
	lines      []terminalCommandRow
	total      int
	maxTop     int // largest scroll-back top the raw screen allows
	top        int // display index
}

// layoutEvent is one span of retained rows the projection does not show as
// text: a folded command output (rows == 0) or a rich graphic block replaced
// by rows synthetic rows.
type layoutEvent struct {
	from, to  int    // retained indexes, to exclusive
	rows      int    // synthetic rows shown instead; 0 for a fold
	block     uint64 // rendered graphic block id
	textBlock uint64 // rendered synthetic text block id
}

type commandHiddenRange struct {
	block    uint64
	from, to int // retained-buffer indexes, to exclusive
}

type terminalCommandRow struct {
	row           term.Row
	retained      int
	line          uint64 // absolute retained line number
	logicalNumber uint64
	logicalHead   bool
	block         uint64
	hiddenRows    int
	foldable      bool
	folded        bool
	// A synthetic row of a rich graphic block: graphic is the block's id and
	// graphicRow its index within the block's rows.
	graphic     uint64
	graphicRow  int
	graphicRows int
	// A synthetic row of a rendered text block (bordered table).
	textBlock uint64
	textRow   int
	textRows  int
}

func (view *terminalCommandView) reset() {
	view.prompt = promptCommand{}
	view.collapsed = nil
	view.follow = true
	view.anchor = 0
	view.anchorRow = 0
	view.anchorGraphic = 0
	view.layout.valid = false
	view.generation++
}

func (t *terminal) setCommandBlocks(enabled bool) {
	if t.commandView.enabled == enabled {
		return
	}
	t.commandView.enabled = enabled
	t.commandView.reset()
	t.screen.SetCommandBlocks(enabled)
}

func (state *State) setTerminalCommandBlocks(enabled bool) {
	if state.terminalCommandBlocks == enabled {
		return
	}
	state.applyTerminalCommandBlocks(enabled)
	state.save()
}

func (state *State) applyTerminalCommandBlocks(enabled bool) {
	state.terminalCommandBlocks = enabled
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil {
			t.setCommandBlocks(enabled)
		}
	}
	if enabled {
		for index := range state.sessions {
			if t := state.sessions[index].term; t != nil {
				t.screen.AdoptCommandPrompt()
			}
		}
	}
}

// commandRail uses the terminal's existing left padding. It deliberately does
// not participate in terminal geometry: toggling the feature must not resize
// the screen or PTY, because that makes a shell at its prompt redraw the very
// prompt the first recorded command needs as its anchor.
func (state *State) commandRail(t *terminal, geometry terminalGeometry) (left, width float32) {
	right := geometry.left - state.gutterWidthFor(t)
	left = geometry.area.X
	width = min(float32(14), max(0, right-left))
	return left, width
}

func (view *terminalCommandView) invalidate() {
	view.layout.valid = false
	view.generation++
}

func (held *terminalCommandLayout) snapshot(src *terminalCommandLayout) {
	hidden := append(held.hidden[:0], src.hidden...)
	lines := slices.Grow(held.lines[:0], len(src.lines))[:len(src.lines)]
	for i, item := range src.lines {
		item.row = copySyncRow(lines[i].row, item.row)
		lines[i] = item
	}
	*held = *src
	held.hidden, held.lines = hidden, lines
}

// The snapshot owns the whole projection even if the live screen switches
// buffers or the command setting changes before the update ends.
func (t *terminal) commandBlocksActive() bool {
	if t == nil {
		return false
	}
	if t.sync != nil {
		return t.sync.commands.valid
	}
	return t.commandView.enabled && !t.screen.Modes().AltScreen
}

func (t *terminal) commandLayout(rows int) *terminalCommandLayout {
	if t.sync != nil && t.sync.commands.valid {
		return &t.sync.commands
	}
	return t.liveCommandLayout(rows)
}

func (t *terminal) liveCommandLayout(rows int) *terminalCommandLayout {

	if t.rich.enabled {
		t.pruneRichProjection()
	}
	view := &t.commandView
	layout := &view.layout
	version := t.screen.BufferVersion()
	reflow := t.screen.ReflowEpoch()
	cols, _ := t.screen.Size()
	if layout.valid && layout.rows == rows && layout.cols == cols && layout.version == version && layout.reflow == reflow &&
		layout.generation == view.generation && layout.richGen == t.rich.layoutGen {
		return layout
	}
	hidden := layout.hidden[:0]
	events := layout.events[:0]
	lines := layout.lines[:0]
	*layout = terminalCommandLayout{
		valid: true, rows: rows, cols: cols, version: version, reflow: reflow,
		generation: view.generation, richGen: t.rich.layoutGen,
		hidden: hidden, events: events, lines: lines,
	}
	if rows <= 0 {
		return layout
	}

	blocks := t.screen.CommandBlockList()
	total := t.screen.RetainedLines()
	hiddenCount := 0
	for index := range blocks.Len() {
		block := blocks.At(index)
		if !block.Foldable || !view.collapsed[block.ID] {
			delete(view.collapsed, block.ID)
			continue
		}
		if block.HiddenStart < block.Start || block.End <= block.HiddenStart {
			continue
		}
		from, to := block.HiddenStart, min(block.End, total)
		if from >= to {
			continue
		}
		layout.hidden = append(layout.hidden, commandHiddenRange{block: block.ID, from: from, to: to})
		hiddenCount += to - from
	}
	extraRows := 0
	collapsedRows := 0
	events = layout.events[:0]
	for _, span := range layout.hidden {
		events = append(events, layoutEvent{from: span.from, to: span.to})
	}
	overlaps := func(from, to int) bool {
		if from >= to {
			return true
		}
		for _, span := range layout.hidden {
			if from < span.to && span.from < to {
				return true
			}
		}
		for _, event := range events {
			if from < event.to && event.from < to {
				return true
			}
		}
		return false
	}
	if t.richLayoutActive() {
		base, ok := t.screen.RetainedFrom()
		if ok {
			for _, id := range t.rich.order2 {
				graphic := t.rich.graphics[id]
				if graphic == nil || graphic.inline || graphic.state != richGraphicReady {
					continue
				}
				from := int(graphic.startLine - base)
				to := int(graphic.endLine-base) + 1
				from, to = max(from, 0), min(to, total)
				if overlaps(from, to) {
					continue
				}
				width, _, blockRows := richGraphicFit(graphic, cols, t.rich.metrics)
				if width <= 0 || blockRows <= 0 {
					continue
				}
				events = append(events, layoutEvent{from: from, to: to, rows: blockRows, block: id})
				extraRows += blockRows - (to - from)
			}
			for _, entry := range t.rich.collapses {
				from := int(entry.startLine - base)
				to := int(entry.endLine-base) + 1
				from, to = max(from, 0), min(to, total)
				if overlaps(from, to) {
					continue
				}
				events = append(events, layoutEvent{from: from, to: to, rows: 0})
				collapsedRows += to - from
			}
			for _, id := range t.rich.tableOrder {
				table := t.rich.tables[id]
				if table == nil || table.startLine < base {
					continue
				}
				from := int(table.startLine - base)
				to := int(table.endLine-base) + 1
				from, to = max(from, 0), min(to, total)
				if overlaps(from, to) {
					continue
				}
				rendered := table.renderedRows(cols)
				if len(rendered) == 0 {
					continue
				}
				events = append(events, layoutEvent{from: from, to: to, rows: len(rendered), textBlock: id})
				extraRows += len(rendered) - (to - from)
			}
		}
		slices.SortFunc(events, func(a, b layoutEvent) int { return a.from - b.from })
	}
	layout.events = events
	layout.total = max(0, total-hiddenCount+extraRows-collapsedRows)
	// The scrollable range follows the raw screen's own top line mapped through
	// the projection, so expanding a table or picture in a screen that still
	// has blank rows below does not shift the top border offscreen or report a
	// phantom scroll-back offset.
	rawBottomTop := max(0, total-rows)
	layout.maxTop = max(0, min(layout.displayIndex(rawBottomTop), max(0, layout.total-rows)))
	// An expanded picture/table can push the live cursor below the viewport
	// even while the raw screen still had blank rows to spare; allow the view
	// to follow it down.
	if cursor := t.screen.Cursor(); cursor.Visible {
		if retained := t.screen.ViewLine(cursor.Y); retained >= 0 {
			if needed := layout.displayIndex(retained) - rows + 1; needed > layout.maxTop {
				layout.maxTop = min(needed, max(0, layout.total-rows))
			}
		}
	}
	layout.top = 0
	if view.follow {
		layout.top = layout.maxTop
	} else if at := t.retainedDisplayIndex(layout, view.anchorLogical(t), view.anchorRow, view.anchorGraphic); at >= 0 {
		layout.top = max(0, min(at, layout.maxTop))
	} else {
		view.follow = true
		layout.top = layout.maxTop
	}
	if layout.top >= layout.maxTop {
		view.follow = true
	}

	// Walk the display from the top so a replacement's synthetic rows are
	// numbered consistently with the scroll position, collecting only the rows
	// the viewport shows.
	source := 0
	eventAt := 0
	blockAt := 0
	for display := 0; display < layout.total && len(layout.lines) < rows; {
		for eventAt < len(layout.events) && source >= layout.events[eventAt].to {
			eventAt++
		}
		if eventAt < len(layout.events) && source >= layout.events[eventAt].from {
			event := layout.events[eventAt]
			if event.rows > 0 {
				span := event.to - event.from
				for row := 0; row < event.rows && display < layout.total; row++ {
					if display >= layout.top && len(layout.lines) < rows {
						offset := min(row, span-1)
						var table *richTextBlock
						if event.textBlock != 0 {
							table = t.rich.tables[event.textBlock]
							if table != nil {
								sourceRows := int(table.endLine-table.startLine) + 1
								offset = table.sourceOffset(row, event.rows, sourceRows)
							}
						}
						retained := event.from + offset
						item := terminalCommandRow{
							retained:   retained,
							line:       t.screen.RetainedLine(retained),
							graphicRow: row, graphicRows: event.rows,
						}
						if event.textBlock != 0 {
							item.textBlock = event.textBlock
							item.textRow = row
							item.textRows = event.rows
							if table != nil {
								if rendered := table.renderedRows(cols); row < len(rendered) {
									item.row = richTextTermRow(rendered[row], richSyntheticRowID(1, event.textBlock, row))
								}
							}
						} else {
							item.graphic = event.block
							item.row = term.Row{ID: richSyntheticRowID(2, event.block, row)}
						}
						layout.lines = append(layout.lines, item)
					}
					display++
				}
			}
			source = event.to
			eventAt++
			continue
		}
		if display >= layout.top && len(layout.lines) < rows {
			retained := source
			if retained < 0 || retained >= total {
				break
			}
			row, ok := t.screen.RetainedRow(retained)
			if !ok {
				source++
				display++
				continue
			}
			item := terminalCommandRow{row: row, retained: retained, line: t.screen.RetainedLine(retained)}
			item.logicalNumber, item.logicalHead, _ = t.screen.LogicalLineNumberAt(retained)
			for blockAt < blocks.Len() && retained >= blocks.At(blockAt).End {
				blockAt++
			}
			if blockAt < blocks.Len() && retained >= blocks.At(blockAt).Start && retained < blocks.At(blockAt).End {
				block := blocks.At(blockAt)
				item.block = block.ID
				item.foldable = block.Foldable
				item.folded = view.collapsed[block.ID]
				if item.folded && retained+1 == block.HiddenStart {
					item.hiddenRows = block.End - block.HiddenStart
				}
			}
			layout.lines = append(layout.lines, item)
		}
		source++
		display++
	}
	return layout
}

// presentedLineNumber is the absolute retained line a displayed row names.
// Selection and find highlights index their points by this number rather than
// by the screen row, which differs as soon as an earlier block is folded.
func (t *terminal) presentedLineNumber(row int) uint64 {
	if t.projectionActive() {
		_, rows := t.presentedSize()
		return t.commandLayout(rows).rowAt(row).line
	}
	return t.screen.LineNumber(row)
}

func (t *terminal) presentedRetainedIndex(row int) int {
	if t.projectionActive() {
		return t.presentedCommandRow(row).retained
	}
	return t.screen.ViewLine(row)
}

// presentedRetainedRange returns the retained-buffer rows on the presented
// frame. Command blocks omit folded rows, so the endpoints name the first and
// last rows actually visible rather than rows merely between them in the
// buffer.
func (t *terminal) presentedRetainedRange() (first, last int, ok bool) {
	if t == nil {
		return 0, 0, false
	}
	if t.projectionActive() {
		_, rows := t.presentedSize()
		lines := t.commandLayout(rows).lines
		if len(lines) == 0 {
			return 0, 0, false
		}
		return lines[0].retained, lines[len(lines)-1].retained, true
	}
	_, rows := t.screen.Size()
	if rows <= 0 {
		return 0, 0, false
	}
	first, last = t.screen.ViewLine(0), t.screen.ViewLine(rows-1)
	if first < 0 || last < first || last >= t.screen.RetainedLines() {
		return 0, 0, false
	}
	return first, last, true
}

// presentedContainsRetained reports whether a retained row is in the presented
// viewport. It cannot use only the endpoints: folded ranges may lie between
// them in the retained buffer.
func (t *terminal) presentedContainsRetained(retained int) bool {
	if retained < 0 || retained >= t.screen.RetainedLines() {
		return false
	}
	if !t.projectionActive() {
		first, last, ok := t.presentedRetainedRange()
		return ok && retained >= first && retained <= last
	}
	_, rows := t.presentedSize()
	lines := t.commandLayout(rows).lines
	at, found := slices.BinarySearchFunc(lines, retained, func(row terminalCommandRow, target int) int {
		if row.retained < target {
			return -1
		}
		if row.retained > target {
			return 1
		}
		return 0
	})
	return found && at < len(lines)
}

// visibleRetainedAnchor resolves a previously displayed retained row after
// folding changed the projection. A row that has become hidden moves to the
// first exposed row in the requested direction.
func (t *terminal) visibleRetainedAnchor(retained int, forward bool) int {
	total := t.screen.RetainedLines()
	if retained < 0 || retained >= total {
		return -1
	}
	if !t.projectionActive() {
		return retained
	}
	_, rows := t.presentedSize()
	layout := t.commandLayout(rows)
	hidden := layout.hidden
	for {
		changed := false
		for _, span := range hidden {
			if retained < span.from || retained >= span.to {
				continue
			}
			if forward {
				retained = span.to
			} else {
				retained = span.from - 1
			}
			changed = true
			break
		}
		if !changed {
			break
		}
		if retained < 0 || retained >= total {
			changed = true
			break
		}
	}
	if retained >= 0 && retained < total {
		return retained
	}
	lines := layout.lines
	if len(lines) == 0 {
		return -1
	}
	if forward {
		for _, row := range lines {
			if row.retained >= retained {
				return row.retained
			}
		}
		return lines[len(lines)-1].retained
	}
	for index := len(lines) - 1; index >= 0; index-- {
		if lines[index].retained <= retained {
			return lines[index].retained
		}
	}
	return lines[0].retained
}

// revealRetained brings a retained row onto the presented frame. A folded row
// is expanded first, because scrolling cannot reveal output that the projection
// currently omits.
func (t *terminal) revealRetained(retained int) bool {
	if t == nil || retained < 0 || retained >= t.screen.RetainedLines() {
		return false
	}
	if !t.projectionActive() {
		return t.screen.RevealLine(retained)
	}
	_, rows := t.presentedSize()
	view := &t.commandView
	layout := t.liveCommandLayout(rows)
	expanded := false
	for _, span := range layout.hidden {
		if retained >= span.from && retained < span.to {
			delete(view.collapsed, span.block)
			view.invalidate()
			layout = t.liveCommandLayout(rows)
			expanded = true
			break
		}
	}
	display := layout.displayIndex(retained)
	maxTop := max(0, layout.total-rows)
	top := min(max(display-rows/2, 0), maxTop)
	moved := false
	if top != layout.top {
		moved = t.commandScrollBy(layout.top-top, rows)
	}
	return expanded || moved
}

func (t *terminal) presentedCommandRow(row int) terminalCommandRow {
	if !t.projectionActive() {
		return terminalCommandRow{}
	}
	_, rows := t.presentedSize()
	return t.commandLayout(rows).rowAt(row)
}

// pointAtPresented converts a painted grid position to its retained point.
func (t *terminal) pointAtPresented(row, column int) term.Point {
	if t.projectionActive() {
		return term.Point{Line: t.presentedLineNumber(row), Column: column}
	}
	return t.screen.PointAt(term.Position{Row: row, Column: column})
}

// bufferPositionAt maps a painted grid position back to the ordinary terminal
// coordinate used by selection, links and reports to an application.
func (t *terminal) bufferPositionAt(position term.Position) term.Position {
	if !t.projectionActive() {
		return position
	}
	_, rows := t.presentedSize()
	item := t.commandLayout(rows).rowAt(position.Row)
	if item.retained == 0 && item.line == 0 {
		return position
	}
	rawTop := t.screen.Scrollback() - t.screen.ViewOffset()
	position.Row = item.retained - rawTop
	return position
}

func (view *terminalCommandView) anchorLogical(t *terminal) uint64 {
	if view.anchor != 0 {
		return view.anchor
	}
	// Older scroll paths only recorded a raw offset. Resolve it once through
	// the ordinary view so enabling the feature preserves that reading place.
	top := t.screen.ViewLine(0)
	if top >= 0 && top < t.screen.RetainedLines() {
		t.setCommandAnchor(top)
	}
	return view.anchor
}

// setCommandAnchor records the retained row at the top of a scrolled-back
// command view. The logical line survives a reflow; the row offset keeps a
// soft-wrapped continuation from snapping back to that line's first row.
func (t *terminal) setCommandAnchor(source int) {
	view := &t.commandView
	view.anchorGraphic = 0
	if source < 0 || source >= t.screen.RetainedLines() {
		view.anchor = 0
		view.anchorRow = 0
		return
	}
	view.anchor = t.screen.RetainedLogical(source)
	view.anchorRow = t.logicalRowOffset(source)
}

func (t *terminal) logicalRowOffset(retained int) int {
	logical := t.screen.RetainedLogical(retained)
	if logical == 0 {
		return 0
	}
	offset := 0
	for index := retained - 1; index >= 0; index-- {
		if t.screen.RetainedLogical(index) != logical {
			break
		}
		offset++
	}
	return offset
}

func (t *terminal) retainedDisplayIndex(layout *terminalCommandLayout, logical uint64, row, graphicOffset int) int {
	if logical == 0 {
		return -1
	}
	start := -1
	total := t.screen.RetainedLines()
	for index := 0; index < total; index++ {
		if t.screen.RetainedLogical(index) == logical {
			start = index
			break
		}
	}
	if start < 0 {
		return -1
	}
	target := start
	for row > 0 && target+1 < total && t.screen.RetainedLogical(target+1) == logical {
		target++
		row--
	}
	for _, span := range layout.hidden {
		if target >= span.from && target < span.to {
			// The anchored row is folded away. Stay on the fold itself so
			// collapsing a block does not jump the view to the live bottom.
			if span.from > 0 {
				target = span.from - 1
			} else {
				target = span.to
			}
			break
		}
	}
	if target < 0 || target >= total {
		return -1
	}
	display := layout.displayIndex(target)
	if graphicOffset > 0 {
		for _, event := range layout.events {
			if event.rows > 0 && target >= event.from && target < event.to {
				display += min(graphicOffset, event.rows-1)
				break
			}
		}
	}
	return display
}

func retainedSourceIndex(total int, hidden []commandHiddenRange, display int) int {
	if display < 0 {
		return -1
	}
	source := display
	for _, span := range hidden {
		if source >= span.from {
			source += span.to - span.from
		} else {
			break
		}
	}
	if source >= total {
		return -1
	}
	return source
}

// sourceAtDisplay maps a display row of the projection back to a retained row,
// accounting for both folded output and rows a rendered graphic expanded or
// collapsed. A display row inside a graphic resolves to the graphic's first
// source row so scrolling stops at the picture instead of jumping over it.
func sourceAtDisplay(layout *terminalCommandLayout, total, display int) int {
	if display < 0 {
		return -1
	}
	if len(layout.events) == 0 {
		return retainedSourceIndex(total, layout.hidden, display)
	}
	source, shown := 0, 0
	for _, event := range layout.events {
		gap := event.from - source
		if display < shown+gap {
			offset := display - shown
			if source+offset < total {
				return source + offset
			}
			return -1
		}
		shown += gap
		if display < shown+event.rows {
			if event.from < total {
				return event.from
			}
			return -1
		}
		shown += event.rows
		source = event.to
	}
	offset := display - shown
	if source+offset >= total {
		return -1
	}
	return source + offset
}

func (layout *terminalCommandLayout) displayIndex(retained int) int {
	if len(layout.events) > 0 {
		display := retained
		for _, event := range layout.events {
			if retained >= event.to {
				display -= event.to - event.from
				display += event.rows
				continue
			}
			if retained >= event.from {
				// Inside a folded or replaced span: report the position
				// before it, which is the fold's or graphic's own row.
				display -= retained - event.from
			}
			break
		}
		return display
	}
	removed := 0
	for _, span := range layout.hidden {
		if retained >= span.to {
			removed += span.to - span.from
			continue
		}
		if retained >= span.from {
			retained = span.to
		}
		break
	}
	return retained - removed
}

// anchorAtDisplay maps a display row to the retained row to anchor on and,
// when the row is a synthetic row of a rendered graphic, the offset inside
// that graphic so the next layout restores the exact same scroll position.
func anchorAtDisplay(layout *terminalCommandLayout, total, display int) (source, graphicOffset int, ok bool) {
	if display < 0 {
		return 0, 0, false
	}
	if len(layout.events) == 0 {
		source = retainedSourceIndex(total, layout.hidden, display)
		return source, 0, source >= 0
	}
	row, shown := 0, 0
	for _, event := range layout.events {
		gap := event.from - row
		if display < shown+gap {
			source = row + (display - shown)
			return source, 0, source >= 0 && source < total
		}
		shown += gap
		if display < shown+event.rows {
			if event.rows > 0 {
				return event.from, display - shown, event.from >= 0 && event.from < total
			}
		}
		shown += event.rows
		row = event.to
	}
	source = row + (display - shown)
	return source, 0, source >= 0 && source < total
}

func (layout *terminalCommandLayout) rowAt(row int) terminalCommandRow {
	if row < 0 || row >= len(layout.lines) {
		return terminalCommandRow{}
	}
	return layout.lines[row]
}

func (layout *terminalCommandLayout) cursor(rows int, cursor term.Cursor, retained int) term.Cursor {
	if !cursor.Visible {
		return cursor
	}
	if retained < 0 {
		return cursor
	}
	display := layout.displayIndex(retained) - layout.top
	cursor.Y = display
	if display < 0 || display >= rows {
		cursor.Visible = false
	}
	return cursor
}

func (t *terminal) commandScrollBy(lines int, rows int) bool {
	if !t.projectionActive() {
		return t.screen.Scroll(lines)
	}
	view := &t.commandView
	layout := t.liveCommandLayout(rows)
	maxTop := layout.maxTop
	top := max(0, min(layout.top-lines, maxTop))
	if top == layout.top {
		return false
	}
	view.follow = top >= maxTop
	if !view.follow {
		if source, offset, ok := anchorAtDisplay(layout, t.screen.RetainedLines(), top); ok {
			t.setCommandAnchor(source)
			view.anchorGraphic = offset
		}
	} else {
		view.anchorGraphic = 0
	}
	view.generation++
	view.layout.valid = false
	return true
}

func (t *terminal) commandScrollToBottom() {
	view := &t.commandView
	if view.follow && view.anchor == 0 {
		return
	}
	view.follow = true
	view.anchor = 0
	view.anchorRow = 0
	view.anchorGraphic = 0
	view.generation++
	view.layout.valid = false
}

func (t *terminal) scrollToBottom() bool {
	if t.projectionActive() {
		changed := !t.commandView.follow || t.presentedViewOffset() != 0
		if changed {
			t.commandScrollToBottom()
		}
		return changed
	}
	return t.screen.ScrollToBottom()
}

// Resolve the ID again at copy time: the scrollback can change while the
// menu is open. Read the retained rows, including any folded output.
func (t *terminal) commandBlockText(id uint64) string {
	blocks := t.screen.CommandBlockList()
	for i := 0; i < blocks.Len(); i++ {
		block := blocks.At(i)
		if block.ID == id && block.Finished {
			cols, _ := t.screen.Size()
			return t.screen.SelectedRange(term.Point{Line: t.screen.RetainedLine(block.Start)},
				term.Point{Line: t.screen.RetainedLine(block.End - 1), Column: cols - 1})
		}
	}
	return ""
}

func (t *terminal) commandFoldID(block uint64) gfx.ID {
	return tree.Sub(t.parts, tree.Name("command-fold")).At(int(block))
}

func (t *terminal) commandFoldTarget(id gfx.ID) uint64 {
	block, ok := id.In(tree.Sub(t.parts, tree.Name("command-fold")))
	if !ok || block <= 0 {
		return 0
	}
	return uint64(block)
}

func (state *State) commandFoldAt(session *Session, x, y float32) uint64 {
	t := session.term
	if !t.commandBlocksActive() {
		return 0
	}
	geometry := state.terminalWindowLayout(session.ID)
	left, width := state.commandRail(t, geometry)
	if x < left || x >= left+width {
		return 0
	}
	return state.finishedCommandAt(t, geometry, y)
}

// The rail and the menu both target the block on the painted row, even
// when earlier commands are folded or the viewport is in scrollback.
func (state *State) finishedCommandAt(t *terminal, geometry terminalGeometry, y float32) uint64 {
	if y < geometry.top || state.cellHeight <= 0 {
		return 0
	}
	row := int((y - geometry.top) / state.cellHeight)
	if row < 0 || row >= geometry.rows {
		return 0
	}
	item := t.presentedCommandRow(row)
	if item.block != 0 && item.foldable {
		return item.block
	}
	return 0
}

func (state *State) toggleCommandBlock(session *Session, block uint64) bool {
	_, rows := session.term.presentedSize()
	if !session.term.toggleCommandBlock(block, rows) {
		return false
	}
	return true
}

func (state *State) expandTerminalCommands(t *terminal) {
	if t == nil || len(t.commandView.collapsed) == 0 {
		return
	}
	clear(t.commandView.collapsed)
	t.commandView.follow = true
	t.commandView.anchor = 0
	t.commandView.anchorRow = 0
	t.commandView.invalidate()
}

func (state *State) collapseAllTerminalCommands(t *terminal) {
	if t == nil || !t.commandBlocksActive() {
		return
	}
	view := &t.commandView
	if view.collapsed == nil {
		view.collapsed = make(map[uint64]bool)
	}
	changed := false
	for _, block := range t.screen.CommandBlocks() {
		if block.Finished && block.Foldable && !view.collapsed[block.ID] {
			view.collapsed[block.ID] = true
			changed = true
		}
	}
	if changed {
		view.invalidate()
	}
}

func (state *State) paintTerminalCommandRail(canvas *gfx.Canvas, t *terminal, geometry terminalGeometry, rows int) {
	if !t.commandBlocksActive() || state.cellHeight <= 0 {
		return
	}
	layout := t.commandLayout(rows)
	left, width := state.commandRail(t, geometry)
	if width < 2 {
		return
	}
	green := state.termPal.ansi[2]
	color := gfx.RGB(green[0], green[1], green[2])
	for row := 0; row < len(layout.lines); {
		item := layout.lines[row]
		if item.block == 0 || !item.foldable {
			row++
			continue
		}
		// One hit per visible run, including blocks whose prompt scrolled
		// out of the viewport. Never take horizontal space from the grid.
		end := row + 1
		for end < len(layout.lines) && layout.lines[end].block == item.block {
			end++
		}
		button := gfx.Rect{X: left, Y: geometry.top + float32(row)*state.cellHeight, Width: width, Height: float32(end-row) * state.cellHeight}
		id := t.commandFoldID(item.block)
		if canvas.Hovered() == id || canvas.Pressed() == id {
			canvas.Fill(button, withAlpha(color, 0.16))
		}
		midX, midY := button.X+width/2, button.Y+state.cellHeight/2
		half := min(float32(4), width/3)
		canvas.Fill(gfx.Rect{X: midX - half, Y: midY - 1, Width: half * 2, Height: 2}, color)
		label := state.messages.SettingsTerminalCommandBlocks
		if item.folded {
			canvas.Fill(gfx.Rect{X: midX - 1, Y: midY - half, Width: 2, Height: half * 2}, color)
			last := layout.lines[end-1]
			if last.hiddenRows > 0 {
				count := fmt.Sprintf(state.messages.TerminalFoldedRowsFmt, last.hiddenRows)
				if last.hiddenRows == 1 {
					count = state.messages.TerminalFoldedOneRow
				}
				label += " · " + count
				// The hint is paint only. Leave the command, including wide
				// characters and wrapped rows, intact for copying and search.
				x := geometry.left + float32(last.row.Used+1)*state.cellWidth
				right := geometry.left + float32(geometry.cols)*state.cellWidth
				style := gfx.TextStyle{Size: min(metrics.FontSizeS, state.cellHeight-2), Weight: gfx.WeightMedium, Color: color}
				hint := "… " + count
				w := canvas.TextWidthWeight(hint, style.Size, style.Weight) + 2
				if x+w <= right && style.Size > 0 {
					canvas.Label(hint, gfx.Rect{X: x, Y: button.Y + button.Height - state.cellHeight, Width: w, Height: state.cellHeight}, style)
				}
			}
		} else {
			canvas.Fill(gfx.Rect{X: midX - 1, Y: midY + 2, Width: 2, Height: max(0, button.Height-state.cellHeight/2-4)}, color)
		}
		canvas.HitWithOptions(id, button, label, gfx.HitOptions{
			Role: gfx.RoleButton, Expandable: true, Expanded: !item.folded,
		})
		row = end
	}
}

func (t *terminal) toggleCommandBlock(block uint64, rows int) bool {
	if !t.commandBlocksActive() || block == 0 {
		return false
	}
	view := &t.commandView
	layout := t.liveCommandLayout(rows)
	found := false
	for _, item := range t.screen.CommandBlocks() {
		if item.ID == block && item.Foldable {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	if view.collapsed == nil {
		view.collapsed = make(map[uint64]bool)
	}
	if !view.collapsed[block] && layout.top > 0 {
		if source := retainedSourceIndex(t.screen.RetainedLines(), layout.hidden, layout.top); source >= 0 {
			t.setCommandAnchor(source)
			view.follow = false
		}
	}
	view.collapsed[block] = !view.collapsed[block]
	view.invalidate()
	return true
}
