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

	collapsed  map[uint64]bool
	follow     bool
	anchor     uint64 // logical line at the top when !follow
	anchorRow  int    // rows below that logical line's first retained row
	generation uint64

	layout terminalCommandLayout
}

type terminalCommandLayout struct {
	valid      bool
	unwrapped  bool // top and total count logical lines, lines still holds every source row
	rows       int
	version    uint64
	reflow     uint64
	generation uint64
	hidden     []commandHiddenRange
	lines      []terminalCommandRow
	total      int
	top        int // display index
}

type commandHiddenRange struct {
	block        uint64
	from, to     int // retained-buffer indexes, to exclusive
	start, count int // in display units before folding
}

type terminalCommandRow struct {
	row           term.Row
	measure       term.RowLayout
	y             int // viewport line shared by all its soft-wrapped fragments
	retained      int
	line          uint64 // absolute retained line number
	logicalNumber uint64
	logicalHead   bool
	block         uint64
	hiddenRows    int
	foldable      bool
	folded        bool
}

func (view *terminalCommandView) reset() {
	view.prompt = promptCommand{}
	view.collapsed = nil
	view.follow = true
	view.anchor = 0
	view.anchorRow = 0
	view.layout.valid = false
	view.generation++
}

func (t *terminal) setCommandBlocks(enabled bool) {
	if t.commandView.enabled == enabled {
		return
	}
	t.screen.Scroll(0)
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
	right := geometry.left - state.gutterWidthFor(t, geometry.area.Width)
	left = geometry.area.X
	width = min(float32(14), max(0, right-left))
	return left, width
}

func (view *terminalCommandView) invalidate() {
	view.layout.valid = false
	view.generation++
}

// In an unwrapped viewport only fetch cells for fragments that are actually
// painted. A synchronized update freezes every fragment before the next write.
func (layout *terminalCommandLayout) contentAt(screen *term.Terminal, index int) term.Row {
	if index < 0 || index >= len(layout.lines) {
		return term.Row{}
	}
	item := &layout.lines[index]
	if item.row.ID == 0 {
		item.row, _ = screen.RetainedRow(item.retained)
	}
	return item.row
}

func (held *terminalCommandLayout) snapshot(screen *term.Terminal, src *terminalCommandLayout) {
	hidden := append(held.hidden[:0], src.hidden...)
	lines := slices.Grow(held.lines[:0], len(src.lines))[:len(src.lines)]
	for i, item := range src.lines {
		item.row = copySyncRow(lines[i].row, src.contentAt(screen, i))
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
	view := &t.commandView
	layout := &view.layout
	version := t.screen.BufferVersion()
	reflow := t.screen.ReflowEpoch()
	unwrapped := t.liveUnwrapActive()
	if layout.valid && layout.unwrapped == unwrapped && layout.rows == rows && layout.version == version && layout.reflow == reflow && layout.generation == view.generation {
		return layout
	}
	hidden := layout.hidden[:0]
	lines := layout.lines[:0]
	*layout = terminalCommandLayout{valid: true, unwrapped: unwrapped, rows: rows, version: version, reflow: reflow, generation: view.generation, hidden: hidden, lines: lines}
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
		start, end := layout.unit(t.screen, from), layout.unit(t.screen, to)
		layout.hidden = append(layout.hidden, commandHiddenRange{block: block.ID, from: from, to: to, start: start, count: end - start})
		hiddenCount += end - start
	}
	layout.total = max(0, layout.unit(t.screen, total)-hiddenCount)
	layout.top = 0
	if view.follow {
		layout.top = max(0, layout.total-rows)
	} else if at := t.retainedDisplayIndex(layout, view.anchorLogical(t), view.anchorRow); at >= 0 {
		layout.top = max(0, min(at, max(0, layout.total-rows)))
	} else {
		view.follow = true
		layout.top = max(0, layout.total-rows)
	}
	if layout.top >= max(0, layout.total-rows) {
		view.follow = true
	}

	source := layout.sourceIndex(t.screen, layout.top)
	hiddenAt, blockAt, y := 0, 0, 0
	for source >= 0 && source < total && y < rows {
		for hiddenAt < len(layout.hidden) && source >= layout.hidden[hiddenAt].from {
			source = max(source, layout.hidden[hiddenAt].to)
			hiddenAt++
		}
		retained := source
		if retained < 0 || retained >= total {
			break
		}
		item := terminalCommandRow{y: y, retained: retained, line: t.screen.RetainedLine(retained)}
		if unwrapped {
			item.measure = t.screen.RetainedRowLayout(retained)
		} else {
			item.row, _ = t.screen.RetainedRow(retained)
		}
		item.logicalNumber, item.logicalHead, _ = t.screen.LogicalLineNumberAt(retained)
		for blockAt < blocks.Len() && retained >= blocks.At(blockAt).End {
			blockAt++
		}
		if blockAt < blocks.Len() && retained >= blocks.At(blockAt).Start && retained < blocks.At(blockAt).End {
			block := blocks.At(blockAt)
			item.block = block.ID
			item.foldable = block.Foldable
			item.folded = view.collapsed[block.ID]
			if item.folded && hiddenAt < len(layout.hidden) && retained+1 == layout.hidden[hiddenAt].from {
				item.hiddenRows = layout.hidden[hiddenAt].count
			}
		}
		layout.lines = append(layout.lines, item)
		if !unwrapped || !item.measure.Wrapped {
			y++
		}
		source++
	}
	return layout
}

// presentedLineNumber is the absolute retained line a displayed row names.
// Selection and find highlights index their points by this number rather than
// by the screen row, which differs as soon as an earlier block is folded.
func (t *terminal) presentedLineNumber(row int) uint64 {
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		return t.commandLayout(rows).rowAt(row).line
	}
	return t.screen.LineNumber(row)
}

func (t *terminal) presentedRetainedIndex(row int) int {
	if t.commandBlocksActive() {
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
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		lines := t.commandLayout(rows).lines
		if len(lines) == 0 {
			return 0, 0, false
		}
		return lines[0].retained, lines[len(lines)-1].retained, true
	}
	rows := t.screen.ViewRows()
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
	if !t.commandBlocksActive() {
		first, last, ok := t.presentedRetainedRange()
		return ok && retained >= first && retained <= last
	}
	_, rows := t.presentedSize()
	_, found := t.commandLayout(rows).findRow(retained)
	return found
}

func (layout *terminalCommandLayout) findRow(retained int) (int, bool) {
	return slices.BinarySearchFunc(layout.lines, retained, func(row terminalCommandRow, target int) int {
		return row.retained - target
	})
}

// displayRow returns the first fragment on a visible line for the command rail.
func (layout *terminalCommandLayout) displayRow(y int) terminalCommandRow {
	if !layout.unwrapped {
		return layout.rowAt(y)
	}
	at, found := slices.BinarySearchFunc(layout.lines, y, func(row terminalCommandRow, target int) int { return row.y - target })
	if !found {
		return terminalCommandRow{}
	}
	return layout.lines[at]
}

// visibleRetainedAnchor resolves a previously displayed retained row after
// folding changed the projection. A row that has become hidden moves to the
// first exposed row in the requested direction.
func (t *terminal) visibleRetainedAnchor(retained int, forward bool) int {
	total := t.screen.RetainedLines()
	if retained < 0 || retained >= total {
		return -1
	}
	if !t.commandBlocksActive() {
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
	if !t.commandBlocksActive() {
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
	display := layout.displayIndex(t.screen, retained)
	maxTop := max(0, layout.total-rows)
	top := min(max(display-rows/2, 0), maxTop)
	moved := false
	if top != layout.top {
		moved = t.commandScrollBy(layout.top-top, rows)
	}
	return expanded || moved
}

func (t *terminal) presentedCommandRow(row int) terminalCommandRow {
	if !t.commandBlocksActive() {
		return terminalCommandRow{}
	}
	_, rows := t.presentedSize()
	return t.commandLayout(rows).rowAt(row)
}

// pointAtPresented converts a painted grid position to its retained point.
func (t *terminal) pointAtPresented(row, column int) term.Point {
	if t.commandBlocksActive() {
		return term.Point{Line: t.presentedLineNumber(row), Column: column}
	}
	return t.screen.PointAt(term.Position{Row: row, Column: column})
}

// bufferPositionAt maps a painted grid position back to the ordinary terminal
// coordinate used by selection, links and reports to an application.
func (t *terminal) bufferPositionAt(position term.Position) term.Position {
	if !t.commandBlocksActive() {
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

func (t *terminal) retainedDisplayIndex(layout *terminalCommandLayout, logical uint64, row int) int {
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
	return layout.displayIndex(t.screen, target)
}

// Folding removes whole logical lines. Convert between the retained grid
// and the same units used by the scrollbar before applying those gaps.
func (layout *terminalCommandLayout) unit(screen *term.Terminal, retained int) int {
	if layout.unwrapped {
		return screen.RetainedLogicalIndex(retained)
	}
	return retained
}

func (layout *terminalCommandLayout) sourceIndex(screen *term.Terminal, display int) int {
	if display < 0 || display >= layout.total {
		return -1
	}
	for _, span := range layout.hidden {
		if display < span.start {
			break
		}
		display += span.count
	}
	if layout.unwrapped {
		return screen.RetainedLogicalStart(display)
	}
	return display
}

func (layout *terminalCommandLayout) displayIndex(screen *term.Terminal, retained int) int {
	index := layout.unit(screen, retained)
	for _, span := range layout.hidden {
		if retained < span.to {
			break
		}
		index -= span.count
	}
	return index
}

func (layout *terminalCommandLayout) rowAt(row int) terminalCommandRow {
	if row < 0 || row >= len(layout.lines) {
		return terminalCommandRow{}
	}
	return layout.lines[row]
}

func (layout *terminalCommandLayout) cursor(cursor term.Cursor, retained int) term.Cursor {
	if !cursor.Visible || retained < 0 {
		return cursor
	}
	// Like fragment.source, the cursor indexes the physical slice until
	// caretGeometry places it on the logical display line.
	at, found := layout.findRow(retained)
	cursor.Y, cursor.Visible = at, found
	return cursor
}

func (t *terminal) commandScrollBy(lines int, rows int) bool {
	if !t.commandBlocksActive() {
		return t.screen.Scroll(lines)
	}
	view := &t.commandView
	layout := t.liveCommandLayout(rows)
	maxTop := max(0, layout.total-rows)
	top := max(0, min(layout.top-lines, maxTop))
	if top == layout.top {
		return false
	}
	view.follow = top >= maxTop
	if !view.follow {
		if source := layout.sourceIndex(t.screen, top); source >= 0 {
			t.setCommandAnchor(source)
		}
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
	view.generation++
	view.layout.valid = false
}

func (t *terminal) scrollToBottom() bool {
	if t.commandBlocksActive() {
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
	if !t.commandBlocksActive() || y < geometry.top || state.cellHeight <= 0 {
		return 0
	}
	row := int((y - geometry.top) / state.cellHeight)
	if row < 0 || row >= geometry.rows {
		return 0
	}
	_, rows := t.presentedSize()
	item := t.commandLayout(rows).displayRow(row)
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
		last := layout.lines[end-1]
		button := gfx.Rect{X: left, Y: geometry.top + float32(item.y)*state.cellHeight, Width: width, Height: float32(last.y-item.y+1) * state.cellHeight}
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
			if last.hiddenRows > 0 {
				count := fmt.Sprintf(state.messages.TerminalFoldedRowsFmt, last.hiddenRows)
				if last.hiddenRows == 1 {
					count = state.messages.TerminalFoldedOneRow
				}
				label += " (" + count + ")"
				// The hint is paint only. Leave the command, including wide
				// characters and wrapped rows, intact for copying and search.
				column := last.row.Used + 1
				if layout.unwrapped && end <= len(t.unwrapped.fragments) {
					column = last.measure.Used + 1 + t.unwrapped.fragments[end-1].x - t.unwrapped.offset
				}
				x := geometry.left + float32(column)*state.cellWidth
				right := geometry.left + float32(geometry.cols)*state.cellWidth
				style := gfx.TextStyle{Size: min(metrics.FontSizeS, state.cellHeight-2), Weight: gfx.WeightMedium, Color: color}
				hint := "… " + count
				w := canvas.TextWidthWeight(hint, style.Size, style.Weight) + 2
				if x >= geometry.left && x+w <= right && style.Size > 0 {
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
		if source := layout.sourceIndex(t.screen, layout.top); source >= 0 {
			t.setCommandAnchor(source)
			view.follow = false
		}
	}
	view.collapsed[block] = !view.collapsed[block]
	view.invalidate()
	return true
}
