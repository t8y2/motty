package workbench

import (
	"hash/fnv"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"motty/internal/richtext"
	"motty/internal/term"
)

// Background kinds a decorated row can carry across its full width, so a code
// block reads as one block even where a line is shorter than the terminal.
const (
	richBGNone uint8 = iota
	richBGCode
	richBGFence
)

// richLine is the Markdown styling of one completed logical line, keyed by the
// identity of its first row. The emulator's cells stay the source of truth;
// this only says how the view draws them.
type richLine struct {
	text  string
	spans []richtext.Span
}

// richCell is one column's resolved decoration.
type richCell struct {
	style  richtext.Style
	level  uint8
	hidden bool // an inline formula draws here; the source cells stay blank
	// rune replaces the cell's glyph in the view when nonzero (list bullets
	// become •); the emulator keeps the source character.
	rune rune
}

// richInlineDraw is one inline formula image to paint over a row.
type richInlineDraw struct {
	col     int
	graphic *richGraphic
}

// richRowDeco is one row's decoration handed to the row cache. hash changes
// whenever the resolved cells change, so a cached row entry rebuilds.
type richRowDeco struct {
	hash       uint64
	cells      []richCell
	background uint8
	tableRule  bool
	inline     []richInlineDraw
}

// richRecent remembers the last completed logical lines so a table's separator
// row can restyle the header line above it.
type richRecent struct {
	id        uint64
	text      string
	logical   uint64
	firstLine uint64
	lastLine  uint64
}

// maxRichLines bounds the remembered logical lines per terminal.
const maxRichLines = 4096

// maxRichRecent is how many completed lines a retro result may reach back.
const maxRichRecent = 4

// terminalRich holds one terminal's Markdown detection state. It lives on the
// window thread only: observeLineComplete runs inside Terminal.Write on that
// thread, and the paint path reads the same maps.
type terminalRich struct {
	enabled   bool
	scanner   richtext.Scanner
	lines     map[uint64]richLine
	order     []uint64
	recent    []richRecent
	lastID    uint64
	lastText  string
	hasLast   bool
	deco      richRowDeco
	decocells []richCell

	// graphics holds the rich blocks (Mermaid diagrams, display formulas) that
	// render to transparent bitmaps and replace their source rows in the view.
	graphics     map[uint64]*richGraphic
	order2       []uint64 // insertion order for graphics, for eviction
	inlineOrder  []uint64 // inline formula graphics, for apply/eviction
	inlineByLine map[uint64][]uint64
	inlineText   map[uint64]string
	nextInline   uint64
	ready        int    // graphic blocks whose bitmap is ready
	layoutGen    uint64 // changes whenever the projection input changes
	metrics      richMetrics
	metricsValid bool
	ink          [4]uint8
	dark         bool
	paletteSet   bool
	wake         func()
	// openBlock tracks a multi-line rich block while its lines arrive.
	openBlockID     uint64
	openKind        richtext.BlockKind
	openLogical     uint64
	openFirstLine   uint64
	openLastLogical uint64
	openLastLine    uint64
	hasOpenBlock    bool

	// collapses remember fence delimiter lines hidden by the projection.
	collapses map[uint64]richCollapse

	// tables hold pipe tables rendered with borders as synthetic text rows.
	tables                map[uint64]*richTextBlock
	tableOrder            []uint64
	openTableID           uint64
	openTableStartLogical uint64
	openTableStartLine    uint64
	openTableLastLogical  uint64
	openTableLastLine     uint64

	// openScan remembers the lines of a block still being scanned, so a
	// prompt/command boundary can discard an unclosed fence or table.
	openScan   []uint64
	prunedBase uint64
	prunedOnce bool

	// paintDecos caches each visible row's computed decoration for one paint
	// frame, so the background pass and the text pass do not compute it twice.
	paintFrame uint64
	paintDecos []richPaintDeco
}

type richPaintDeco struct {
	frame    uint64
	computed bool
	present  bool
	deco     richRowDeco
	cells    []richCell
	inline   []richInlineDraw
}

// setTerminalRichOutput enables or disables the rich output setting and saves
// it.
func (state *State) setTerminalRichOutput(enabled bool) {
	if state.terminalRichOutputOff == !enabled {
		return
	}
	state.applyTerminalRichOutput(enabled)
	state.save()
}

// applyTerminalRichOutput updates the setting and every open terminal without
// saving; an AI settings change calls it before its own save.
func (state *State) applyTerminalRichOutput(enabled bool) {
	state.terminalRichOutputOff = !enabled
	for index := range state.sessions {
		if t := state.sessions[index].term; t != nil {
			t.setRichOutput(enabled)
		}
	}
}

// setRichOutput turns the rich Markdown presentation on or off. Turning it off
// clears every decoration at once, so the terminal returns to plain text.
func (t *terminal) setRichOutput(enabled bool) {
	if t.rich.enabled == enabled {
		return
	}
	t.rich.enabled = enabled
	if !enabled {
		// Removing the callback keeps emitOutputLine from building a line
		// string for every completed output line while the feature is off.
		t.screen.SetLineComplete(nil)
		t.resetRich()
		return
	}
	t.screen.SetLineComplete(func(line term.LineComplete) { t.observeLineComplete(line) })
}

// resetRich forgets the scanner state and every remembered line, as after a
// screen clear or when the setting goes off.
func (t *terminal) resetRich() {
	t.rich.scanner.Reset()
	t.rich.lines = nil
	t.rich.order = t.rich.order[:0]
	t.rich.recent = t.rich.recent[:0]
	t.rich.hasLast = false
	t.rich.lastID, t.rich.lastText = 0, ""
	t.rich.collapses = nil
	t.rich.tables = nil
	t.rich.tableOrder = t.rich.tableOrder[:0]
	t.rich.openTableID = 0
	t.rich.openTableStartLogical = 0
	t.rich.openTableStartLine = 0
	t.rich.openTableLastLogical = 0
	t.rich.openTableLastLine = 0
	t.rich.graphics = nil
	t.rich.order2 = t.rich.order2[:0]
	t.rich.inlineOrder = t.rich.inlineOrder[:0]
	t.rich.inlineByLine = nil
	t.rich.inlineText = nil
	t.rich.ready = 0
	t.rich.hasOpenBlock = false
	t.rich.openBlockID = 0
	t.rich.openLastLogical = 0
	t.rich.openLastLine = 0
	t.rich.openScan = t.rich.openScan[:0]
	t.rich.prunedOnce = false
	if !t.commandView.enabled {
		// The projection is shared with the shell command view; without command
		// blocks only rich graphics use it, so clearing the screen or turning
		// the feature off returns it to following the live output.
		t.commandView.follow = true
		t.commandView.anchor = 0
		t.commandView.anchorRow = 0
		t.commandView.anchorGraphic = 0
		t.commandView.generation++
		t.commandView.layout.valid = false
	}
	t.rich.layoutGen++
}

// observeLineComplete receives every completed main-screen logical line from
// the emulator and records its Markdown styling. It must not write to the
// terminal.
func (t *terminal) observeLineComplete(line term.LineComplete) {
	if !t.rich.enabled || t.screen.Modes().AltScreen {
		return
	}
	if t.rich.hasLast && t.rich.lastID == line.ID && t.rich.lastText == line.Text {
		// A line re-emitted unchanged (a cursor move inside the same prompt)
		// must not advance the scanner's fence or table state twice.
		return
	}
	if line.Prompt || t.inputLineID != 0 && line.ID == t.inputLineID {
		// OSC 133 prompt lines carry Prompt; without shell integration the
		// echoed prompt/typed command still shares the row recorded before the
		// user's input, so neither is decorated or fed to the scanner.
		// A pipe table or standalone diagram at the end of the command's output
		// is valid without a following blank line; finalize those before
		// discarding genuinely unfinished constructs.
		for _, result := range t.rich.scanner.CloseAtBoundary() {
			if result.Block == nil {
				continue
			}
			if result.Block.Kind == richtext.BlockTable {
				t.observeRichTable(term.LineComplete{}, result.Block, result.Back)
			} else {
				t.observeRichBlock(term.LineComplete{}, result.Block)
			}
		}
		if !t.rich.scanner.InBlock() && !t.rich.hasOpenBlock && t.rich.openTableID == 0 {
			t.rich.openScan = t.rich.openScan[:0]
		}
		t.abortRichCommand()
		return
	}
	t.pruneRichProjection()
	t.rich.hasLast, t.rich.lastID, t.rich.lastText = true, line.ID, line.Text
	busy := t.rich.scanner.InBlock()
	results := t.rich.scanner.Feed(line.Text)
	trailingClose := false
	for _, result := range results {
		if result.Block != nil && result.Block.Closed && result.Block.Trailing {
			trailingClose = true
		}
	}
	if t.rich.hasOpenBlock && !trailingClose {
		t.rich.openLastLogical, t.rich.openLastLine = line.Logical, line.LastLine
	}
	if t.rich.openTableID != 0 && !trailingClose {
		t.rich.openTableLastLogical, t.rich.openTableLastLine = line.Logical, line.LastLine
	}
	hasBlock := false
	for _, result := range results {
		if result.Block != nil {
			hasBlock = true
			if result.Block.Kind == richtext.BlockTable {
				t.observeRichTable(line, result.Block, result.Back)
			} else {
				t.observeRichBlock(line, result.Block)
			}
			if result.Back == 1 && len(t.rich.recent) > 0 {
				previous := t.rich.recent[len(t.rich.recent)-1]
				t.trackRichScanLine(previous.id)
			}
		}
		if result.Collapse {
			t.recordRichCollapse(line)
		}
		for _, inline := range result.Inline {
			t.startInlineGraphic(line, inline)
		}
		if result.Back == 0 && len(result.Spans) > 0 {
			t.applyRichLine(line.ID, line.Text, result.Spans)
		} else if result.Back == 0 {
			t.applyRichLine(line.ID, line.Text, nil)
		} else if result.Back > 0 && result.Back <= len(t.rich.recent) {
			target := t.rich.recent[len(t.rich.recent)-result.Back]
			t.applyRichLine(target.id, target.text, result.Spans)
		}
	}
	stillBusy := t.rich.scanner.InBlock() || t.rich.hasOpenBlock || t.rich.openTableID != 0
	if busy || stillBusy || hasBlock {
		t.trackRichScanLine(line.ID)
	}
	if !stillBusy {
		t.rich.openScan = t.rich.openScan[:0]
	}
	t.noteRichRecent(line)
}

func (t *terminal) trackRichScanLine(id uint64) {
	for _, existing := range t.rich.openScan {
		if existing == id {
			return
		}
	}
	t.rich.openScan = append(t.rich.openScan, id)
}

// abortRichCommand discards scanner state and any unfinished projection when a
// new shell prompt arrives. An unclosed fence or table from the previous
// command is not valid Markdown, so its provisional styling is removed and the
// source rows show plainly again.
func (t *terminal) abortRichCommand() {
	if len(t.rich.openScan) > 0 || t.rich.openTableID != 0 || t.rich.hasOpenBlock || t.rich.scanner.InBlock() {
		for _, id := range t.rich.openScan {
			delete(t.rich.lines, id)
			delete(t.rich.collapses, id)
			delete(t.rich.inlineText, id)
			delete(t.rich.inlineByLine, id)
		}
		if t.rich.openTableID != 0 {
			t.dropRichTable(t.rich.openTableID)
		}
		t.rich.openScan = t.rich.openScan[:0]
		t.rich.hasOpenBlock = false
		t.rich.openTableID = 0
		t.rich.scanner.Reset()
		t.rich.layoutGen++
	}
	t.rich.recent = t.rich.recent[:0]
	t.rich.hasLast = false
	t.rich.lastID, t.rich.lastText = 0, ""
}

// pruneRichProjection drops projected entries whose source rows have left the
// retained buffer, so projection state (and the gutter/unwrap suspension it
// implies) does not stay active forever after rich blocks scroll out.
func (t *terminal) pruneRichProjection() {
	base, ok := t.screen.RetainedFrom()
	if !ok {
		return
	}
	t.rich.prunedOnce, t.rich.prunedBase = true, base
	changed := false
	for id, entry := range t.rich.collapses {
		if entry.endLine < base {
			delete(t.rich.collapses, id)
			changed = true
		}
	}
	for id, table := range t.rich.tables {
		if table == nil || t.rich.openTableID == id {
			// An open table is still receiving rows; layout skips projection
			// while its header is evicted, and pruning waits until it closes.
			continue
		}
		if table.startLine < base || table.endLine < base {
			t.dropRichTable(id)
		}
	}
	for _, id := range t.rich.order2 {
		graphic := t.rich.graphics[id]
		if graphic != nil && !graphic.inline && graphic.endLine < base {
			if graphic.state == richGraphicReady {
				t.rich.ready--
			}
			delete(t.rich.graphics, id)
			changed = true
		}
	}
	if changed {
		t.rich.layoutGen++
	}
}

func (t *terminal) dropRichTable(id uint64) {
	delete(t.rich.tables, id)
	for index, candidate := range t.rich.tableOrder {
		if candidate == id {
			t.rich.tableOrder = append(t.rich.tableOrder[:index], t.rich.tableOrder[index+1:]...)
			break
		}
	}
	if t.rich.openTableID == id {
		t.rich.openTableID = 0
	}
	t.rich.layoutGen++
}

// dropRichLine removes decoration state for a line evicted from the buffer.
func (t *terminal) dropRichLine(id uint64) {
	if len(t.rich.lines) == 0 && len(t.rich.collapses) == 0 && len(t.rich.inlineByLine) == 0 {
		return
	}
	delete(t.rich.lines, id)
	delete(t.rich.collapses, id)
	delete(t.rich.inlineText, id)
	delete(t.rich.inlineByLine, id)
}

func (t *terminal) noteRichRecent(line term.LineComplete) {
	recent := t.rich.recent
	entry := richRecent{id: line.ID, text: line.Text, logical: line.Logical, firstLine: line.FirstLine, lastLine: line.LastLine}
	if n := len(recent); n > 0 && recent[n-1].id == line.ID {
		recent[n-1] = entry
		t.rich.recent = recent
		return
	}
	recent = append(recent, entry)
	if len(recent) > maxRichRecent {
		recent = append(recent[:0], recent[len(recent)-maxRichRecent:]...)
	}
	t.rich.recent = recent
}

func (t *terminal) applyRichLine(id uint64, text string, spans []richtext.Span) {
	if len(spans) == 0 {
		delete(t.rich.collapses, id)
		delete(t.rich.lines, id)
		return
	}
	if t.rich.lines == nil {
		t.rich.lines = make(map[uint64]richLine)
	}
	if _, exists := t.rich.lines[id]; !exists {
		t.rich.order = append(t.rich.order, id)
		if len(t.rich.order) > maxRichLines {
			drop := t.rich.order[0]
			t.rich.order = append(t.rich.order[:0], t.rich.order[1:]...)
			delete(t.rich.lines, drop)
			delete(t.rich.collapses, drop)
			delete(t.rich.inlineText, drop)
			delete(t.rich.inlineByLine, drop)
		}
	}
	t.rich.lines[id] = richLine{text: text, spans: spans}
}

// logicalRowsText joins the rows of one logical line the way the emulator's
// LogicalLineText reads them, and reports where each row's bytes start.
func logicalRowsText(rows []term.Row, maxBytes int) (string, []int, bool) {
	if len(rows) == 0 {
		return "", nil, false
	}
	starts := make([]int, 0, len(rows)+1)
	var scratch [256]byte
	data := scratch[:0]
	for _, row := range rows {
		starts = append(starts, len(data))
		cells := row.Cells
		used := min(row.Used, len(cells))
		if used < 0 {
			used = 0
		}
		marked := 0
		if len(row.Marks) > 0 {
			marked = int(row.Marks[len(row.Marks)-1].Col) + 1
		}
		end := used
		for end > marked {
			cell := cells[end-1]
			if cell.Attr&term.WideTail != 0 || cell.R != 0 && cell.R != ' ' {
				break
			}
			end--
		}
		mark := 0
		for x := 0; x < end; x++ {
			cell := cells[x]
			if cell.Attr&term.WideTail != 0 {
				continue
			}
			r := cell.R
			if r == 0 {
				r = ' '
			}
			data = utf8.AppendRune(data, r)
			if len(data) > maxBytes {
				return "", nil, false
			}
			for mark < len(row.Marks) && int(row.Marks[mark].Col) < x {
				mark++
			}
			for mark < len(row.Marks) && int(row.Marks[mark].Col) == x {
				data = utf8.AppendRune(data, row.Marks[mark].R)
				if len(data) > maxBytes {
					return "", nil, false
				}
				mark++
			}
		}
	}
	starts = append(starts, len(data))
	return string(data), starts, true
}

// richRowDeco resolves the decoration of one presented row, or nil when the
// row carries none. The returned pointer is scratch owned by the terminal and
// valid until the next call.
// storePaintDeco snapshots a decoration into the per-frame cache so the
// second painting pass reuses it instead of running richRowDeco again.
func (t *terminal) storePaintDeco(row int, deco *richRowDeco, cols int) *richRowDeco {
	if row < 0 {
		return deco
	}
	if row >= len(t.rich.paintDecos) {
		grown := make([]richPaintDeco, row+1)
		copy(grown, t.rich.paintDecos)
		t.rich.paintDecos = grown
	}
	entry := &t.rich.paintDecos[row]
	entry.frame, entry.computed, entry.present = t.rich.paintFrame, true, deco != nil
	if deco == nil {
		return nil
	}
	if cap(entry.cells) < cols {
		entry.cells = make([]richCell, cols)
	} else {
		entry.cells = entry.cells[:cols]
		clear(entry.cells)
	}
	copy(entry.cells, deco.cells[:min(len(deco.cells), cols)])
	entry.inline = append(entry.inline[:0], deco.inline...)
	entry.deco = *deco
	entry.deco.cells = entry.cells
	entry.deco.inline = entry.inline
	return &entry.deco
}

func (t *terminal) cachedPaintDeco(row int, source term.Row, cols int) *richRowDeco {
	if row >= 0 && row < len(t.rich.paintDecos) {
		entry := &t.rich.paintDecos[row]
		if entry.computed && entry.frame == t.rich.paintFrame {
			if !entry.present {
				return nil
			}
			return &entry.deco
		}
	}
	return t.storePaintDeco(row, t.richRowDeco(row, source, cols), cols)
}

func (t *terminal) richRowDeco(row int, source term.Row, cols int) *richRowDeco {
	if !t.rich.enabled || t.sync != nil || t.presentedAltScreen() || len(t.rich.lines) == 0 && len(t.rich.inlineByLine) == 0 {
		return nil
	}
	logical := t.presentedLogicalLine(row)
	if len(logical) == 0 {
		logical = []term.Row{source}
	}
	lineID := source.ID
	headID := logical[0].ID
	styled, hasStyled := t.rich.lines[headID]
	inlineIDs := t.rich.inlineByLine[headID]
	if !hasStyled && len(inlineIDs) == 0 {
		return nil
	}
	text, starts, ok := logicalRowsText(logical, 16<<10)
	if !ok {
		return nil
	}
	if hasStyled && text != styled.text {
		return nil
	}
	if len(inlineIDs) > 0 {
		if stored, ok := t.rich.inlineText[headID]; ok && stored != text {
			return nil
		}
	}
	rowIndex := -1
	for index := range logical {
		if logical[index].ID == lineID {
			rowIndex = index
			break
		}
	}
	if rowIndex < 0 {
		return nil
	}
	rowStart, rowEnd := starts[rowIndex], starts[rowIndex+1]
	deco := &t.rich.deco
	deco.background = richBGNone
	deco.tableRule = false
	deco.inline = deco.inline[:0]
	type pendingInline struct {
		from, to int
		graphic  *richGraphic
		startCol int
		draw     bool
	}
	var pending []pendingInline
	if len(inlineIDs) > 0 {
		for _, graphicID := range inlineIDs {
			graphic := t.rich.graphics[graphicID]
			if graphic == nil || graphic.state != richGraphicReady || graphic.toByte <= rowStart || graphic.fromByte >= rowEnd {
				continue
			}
			pending = append(pending, pendingInline{
				from: max(graphic.fromByte, rowStart), to: min(graphic.toByte, rowEnd), graphic: graphic, startCol: -1,
				// Draw the bitmap only on the row where the formula begins;
				// continuation rows of a soft wrap hide their source cells but
				// must not paint a second copy of the whole formula.
				draw: graphic.fromByte >= rowStart && graphic.fromByte < rowEnd,
			})
		}
	}
	reserve := cols
	if cap(t.rich.decocells) < reserve {
		t.rich.decocells = make([]richCell, reserve)
	}
	deco.cells = t.rich.decocells[:reserve]
	clear(deco.cells)
	// The background kind is a property of the logical line's spans on this
	// row: a fence wins over code content, and both fill the whole width.
	for _, span := range styled.spans {
		if span.To <= rowStart || span.From >= rowEnd {
			continue
		}
		switch {
		case span.Style&richtext.CodeFence != 0:
			deco.background = richBGFence
		case span.Style&richtext.CodeBlock != 0 && deco.background == richBGNone:
			deco.background = richBGCode
		case span.Style&richtext.TableSeparator != 0:
			deco.tableRule = true
		}
	}
	cellsRow := logical[rowIndex]
	used := min(cellsRow.Used, len(cellsRow.Cells))
	if used < 0 {
		used = 0
	}
	offset := rowStart
	marks := cellsRow.Marks
	markIndex := 0
	apply := func(col, width, from, to int) {
		hidden := false
		for index := range pending {
			entry := &pending[index]
			if entry.to <= from || entry.from >= to {
				continue
			}
			hidden = true
			if entry.startCol < 0 {
				entry.startCol = col
			}
		}
		var style richtext.Style
		level := uint8(0)
		for _, span := range styled.spans {
			if span.To <= from || span.From >= to {
				continue
			}
			style |= span.Style
			if span.Level > 0 && uint8(span.Level) > level {
				level = uint8(span.Level)
			}
		}
		if style&(richtext.Hide|richtext.TableSeparator) != 0 {
			hidden = true
		}
		replacement := rune(0)
		if style&richtext.ListMarker != 0 && from < len(text) {
			switch text[from] {
			case '-', '*', '+':
				replacement = '•'
			}
		}
		if hidden {
			for c := col; c < col+width && c < cols; c++ {
				deco.cells[c] = richCell{style: style, level: level, hidden: true, rune: replacement}
			}
			return
		}
		if style == 0 {
			return
		}
		for c := col; c < col+width && c < cols; c++ {
			cellRune := rune(0)
			if c == col {
				cellRune = replacement
			}
			deco.cells[c] = richCell{style: style, level: level, rune: cellRune}
			if c > col && deco.cells[c].style == 0 {
				deco.cells[c] = richCell{style: style, level: level}
			}
		}
	}
	for x := 0; x < used && x < cols; x++ {
		cell := cellsRow.Cells[x]
		if cell.Attr&term.WideTail != 0 {
			continue
		}
		width := 1
		if cell.Attr&term.WideHead != 0 {
			width = 2
		}
		r := cell.R
		if r == 0 {
			r = ' '
		}
		runes := 1
		if r >= 0x20 && r != 0x7f {
			runes = utf8.RuneLen(r)
			if runes < 1 {
				runes = 1
			}
		} else {
			r = ' '
			runes = 1
		}
		from := offset
		offset += runes
		for markIndex < len(marks) && int(marks[markIndex].Col) < x {
			markIndex++
		}
		for markIndex < len(marks) && int(marks[markIndex].Col) == x {
			offset += utf8.RuneLen(marks[markIndex].R)
			markIndex++
		}
		apply(x, width, from, offset)
	}
	for _, entry := range pending {
		if entry.draw && entry.startCol >= 0 {
			deco.inline = append(deco.inline, richInlineDraw{col: entry.startCol, graphic: entry.graphic})
		}
	}
	hash := fnv.New64a()
	var buf [6]byte
	buf[3] = deco.background
	if deco.tableRule {
		buf[5] = 1
	}
	for _, cell := range deco.cells {
		buf[0] = byte(cell.style)
		buf[1] = byte(cell.style >> 8)
		buf[2] = cell.level
		buf[4] = 0
		if cell.hidden {
			buf[4] = 1
		}
		hash.Write(buf[:])
	}
	deco.hash = hash.Sum64()
	if deco.hash == 0 {
		deco.hash = 1
	}
	return deco
}

// applyRichCell merges one column's Markdown style into the cell's resolved
// ink. Background tints resolve against the terminal palette here, so a theme
// change re-derives them through the row cache's own epoch.
func applyRichCell(ink *cellStyle, cell richCell, pal *palette) {
	style := cell.style
	if style == 0 {
		return
	}
	if style&richtext.Bold != 0 || style&richtext.Heading != 0 || style&richtext.TableHeader != 0 {
		ink.weight = gfx.WeightBold
	}
	if style&richtext.Italic != 0 {
		ink.italic = true
	}
	if style&richtext.Strike != 0 {
		ink.strike = true
	}
	if style&richtext.Mono != 0 {
		ink.hasBG = true
		ink.bg = withAlpha(pal.termFG, 0.13)
	}
	if style&richtext.Link != 0 {
		ink.fg = pal.accent
		ink.underline = true
	}
	if style&richtext.Heading != 0 {
		ink.fg = pal.accent
		if cell.level == 1 {
			ink.underline = true
		}
	}
	if style&richtext.Quote != 0 {
		ink.fg = withAlpha(pal.termFG, 0.62)
	}
	if style&richtext.ListMarker != 0 {
		ink.fg = pal.accent
	}
	if style&richtext.Rule != 0 {
		ink.fg = withAlpha(pal.termFG, 0.45)
	}
	if style&richtext.TableSeparator != 0 {
		ink.fg = withAlpha(pal.termFG, 0.5)
	}
}
