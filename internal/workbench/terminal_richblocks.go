package workbench

import (
	"strings"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"motty/internal/richtext"
	"motty/internal/term"
)

// richCollapse is a source row the projection hides without adding a row
// (currently the ``` fences of a plain code block).
type richCollapse struct {
	text      string
	startLine uint64
	endLine   uint64
}

func (t *terminal) recordRichCollapse(line term.LineComplete) {
	if t.rich.collapses == nil {
		t.rich.collapses = make(map[uint64]richCollapse)
	}
	t.rich.collapses[line.ID] = richCollapse{text: line.Text, startLine: line.FirstLine, endLine: line.LastLine}
	t.rich.layoutGen++
}

// richTextCell is one rendered glyph of a synthetic text row.
type richTextCell struct {
	r     rune
	width int
	style richtext.Style
	level uint8
}

type richTextRow struct {
	cells  []richTextCell
	header bool
}

// richTextBlock is a Markdown construct laid out again as synthetic rows
// (currently bordered pipe tables). Source rows stay in the emulator.
type richTextBlock struct {
	id           uint64
	source       string
	startLogical uint64
	endLogical   uint64
	startLine    uint64
	endLine      uint64
	cols         int
	rendered     []richTextRow
	dirty        bool
}

// observeRichTable tracks a pipe table's header/body updates and its close.
func (t *terminal) observeRichTable(line term.LineComplete, block *richtext.Block, back int) {
	if t.rich.tables == nil {
		t.rich.tables = make(map[uint64]*richTextBlock)
	}
	if block.Truncated {
		if _, ok := t.rich.tables[block.ID]; ok {
			t.dropRichTable(block.ID)
		} else if t.rich.openTableID == block.ID {
			t.rich.openTableID = 0
		}
		return
	}
	entry := t.rich.tables[block.ID]
	if block.Open && !block.Closed {
		startLogical, startLine := line.Logical, line.FirstLine
		if back == 1 && len(t.rich.recent) > 0 {
			previous := t.rich.recent[len(t.rich.recent)-1]
			firstLine := block.Source
			if index := strings.IndexByte(firstLine, '\n'); index >= 0 {
				firstLine = firstLine[:index]
			}
			if strings.TrimRight(previous.text, " \t") == strings.TrimRight(firstLine, " \t") {
				startLogical, startLine = previous.logical, previous.firstLine
			}
		}
		entry = &richTextBlock{
			id: block.ID, source: block.Source,
			startLogical: startLogical, startLine: startLine,
			endLogical: line.Logical, endLine: line.LastLine,
			dirty: true,
		}
		t.rich.tables[block.ID] = entry
		t.rich.tableOrder = append(t.rich.tableOrder, block.ID)
		for len(t.rich.tableOrder) > maxRichGraphics*2 {
			drop := t.rich.tableOrder[0]
			t.rich.tableOrder = append(t.rich.tableOrder[:0], t.rich.tableOrder[1:]...)
			delete(t.rich.tables, drop)
		}
		t.rich.openTableID = block.ID
		t.rich.openTableStartLogical, t.rich.openTableStartLine = startLogical, startLine
		t.rich.openTableLastLogical, t.rich.openTableLastLine = line.Logical, line.LastLine
		t.rich.layoutGen++
		return
	}
	if entry == nil {
		startLogical, startLine := line.Logical, line.FirstLine
		if t.rich.openTableID == block.ID {
			startLogical, startLine = t.rich.openTableStartLogical, t.rich.openTableStartLine
		}
		entry = &richTextBlock{id: block.ID, source: block.Source, startLogical: startLogical, startLine: startLine, dirty: true}
		t.rich.tables[block.ID] = entry
		t.rich.tableOrder = append(t.rich.tableOrder, block.ID)
	}
	entry.source = block.Source
	entry.dirty = true
	entry.cols = 0
	if block.Closed {
		if block.Trailing && t.rich.openTableID == block.ID {
			entry.endLogical, entry.endLine = t.rich.openTableLastLogical, t.rich.openTableLastLine
		} else {
			entry.endLogical, entry.endLine = line.Logical, line.LastLine
		}
		if t.rich.openTableID == block.ID {
			t.rich.openTableID = 0
		}
	} else {
		entry.endLogical, entry.endLine = line.Logical, line.LastLine
		if t.rich.openTableID == block.ID {
			t.rich.openTableLastLogical, t.rich.openTableLastLine = line.Logical, line.LastLine
		}
	}
	t.rich.layoutGen++
}

// sourceOffset maps a rendered table row back to the source row it came
// from: the top border and header row both belong to the header line, the
// rule belongs to the |---| line, body rows map one-to-one, and the bottom
// border belongs to the last source row. Selection, copy and mouse reporting
// use this retained row, so copying a rendered table returns the original
// Markdown lines.
func (block *richTextBlock) sourceOffset(row, renderedRows, sourceRows int) int {
	if sourceRows <= 1 {
		return 0
	}
	switch {
	case row <= 1:
		return 0
	case row >= renderedRows-1:
		return sourceRows - 1
	case renderedRows >= 5 && row == 2:
		return min(1, sourceRows-1)
	case renderedRows >= 5:
		return min(2+(row-3), sourceRows-1)
	default:
		return min(row, sourceRows-1)
	}
}

func richTextDisplayWidth(text string) int {
	width := 0
	for _, r := range text {
		width += max(1, term.Width(r))
	}
	return width
}

// renderedRows lays the table out for a terminal of cols columns, with box
// borders and column widths fitting the widest cell.
func (block *richTextBlock) renderedRows(cols int) []richTextRow {
	if cols <= 0 {
		return nil
	}
	if block.cols == cols && !block.dirty && block.rendered != nil {
		return block.rendered
	}
	lines := strings.Split(block.source, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		block.cols, block.dirty, block.rendered = cols, false, nil
		return nil
	}
	header := splitTableCells(lines[0])
	var body [][]string
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		body = append(body, splitTableCells(line))
	}
	columns := len(header)
	for _, row := range body {
		if len(row) > columns {
			columns = len(row)
		}
	}
	if columns == 0 {
		block.cols, block.dirty, block.rendered = cols, false, nil
		return nil
	}
	widths := make([]int, columns)
	measure := func(row []string) {
		for index := 0; index < columns; index++ {
			if index >= len(row) {
				continue
			}
			if width := richTextDisplayWidth(strings.TrimSpace(row[index])); width > widths[index] {
				widths[index] = width
			}
		}
	}
	measure(header)
	for _, row := range body {
		measure(row)
	}
	for index := range widths {
		if widths[index] < 1 {
			widths[index] = 1
		}
	}
	total := func() int {
		sum := columns + 1
		for _, width := range widths {
			sum += width + 2
		}
		return sum
	}
	for total() > cols {
		widest := -1
		for index, width := range widths {
			if width > 1 && (widest < 0 || width > widths[widest]) {
				widest = index
			}
		}
		if widest < 0 {
			break
		}
		widths[widest]--
	}

	const (
		horizontal = '─'
		vertical   = '│'
	)
	border := func(left, mid, right rune) richTextRow {
		var cells []richTextCell
		add := func(r rune) {
			cells = append(cells, richTextCell{r: r, width: 1, style: richtext.TableSeparator})
		}
		add(left)
		for index, width := range widths {
			for range width + 2 {
				add(horizontal)
			}
			if index < columns-1 {
				add(mid)
			}
		}
		add(right)
		return richTextRow{cells: cells}
	}
	dataRow := func(row []string, base richtext.Style, level uint8, header bool) richTextRow {
		var cells []richTextCell
		addBorder := func() {
			cells = append(cells, richTextCell{r: vertical, width: 1, style: richtext.TableSeparator})
		}
		addSpace := func() {
			cells = append(cells, richTextCell{r: ' ', width: 1})
		}
		addBorder()
		for index := 0; index < columns; index++ {
			addSpace()
			text := ""
			if index < len(row) {
				text = strings.TrimSpace(row[index])
			}
			content := tableCellCells(text, base, level)
			used := 0
			for _, cell := range content {
				if used+cell.width > widths[index] {
					continue
				}
				cells = append(cells, cell)
				used += cell.width
			}
			for used < widths[index] {
				addSpace()
				used++
			}
			addSpace()
			addBorder()
		}
		return richTextRow{cells: cells, header: header}
	}
	headerStyle := richtext.TableHeader | richtext.Bold | richtext.Heading
	rendered := make([]richTextRow, 0, len(body)+4)
	rendered = append(rendered, border('┌', '┬', '┐'))
	rendered = append(rendered, dataRow(header, headerStyle, 2, true))
	if len(body) > 0 {
		rendered = append(rendered, border('├', '┼', '┤'))
	}
	for _, row := range body {
		rendered = append(rendered, dataRow(row, 0, 0, false))
	}
	rendered = append(rendered, border('└', '┴', '┘'))
	block.cols, block.dirty, block.rendered = cols, false, rendered
	return rendered
}

func splitTableCells(line string) []string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "|") {
		trimmed = trimmed[1:]
	}
	if endsWithUnescapedPipe(trimmed) {
		trimmed = trimmed[:len(trimmed)-1]
	}
	var parts []string
	var cell strings.Builder
	inCode := false
	codeRun := 0
	for index := 0; index < len(trimmed); {
		char := trimmed[index]
		if char == '\\' && !inCode && index+1 < len(trimmed) {
			// A backslash escape keeps the following byte (including a pipe or
			// backtick) inside this cell.
			cell.WriteByte(char)
			cell.WriteByte(trimmed[index+1])
			index += 2
			continue
		}
		if char == '`' {
			run := 1
			for index+run < len(trimmed) && trimmed[index+run] == '`' {
				run++
			}
			if !inCode {
				inCode, codeRun = true, run
			} else if run == codeRun {
				inCode = false
			}
			cell.WriteString(trimmed[index : index+run])
			index += run
			continue
		}
		if char == '|' && !inCode {
			parts = append(parts, strings.TrimSpace(cell.String()))
			cell.Reset()
			index++
			continue
		}
		cell.WriteByte(char)
		index++
	}
	parts = append(parts, strings.TrimSpace(cell.String()))
	return parts
}

func endsWithUnescapedPipe(text string) bool {
	if len(text) == 0 || text[len(text)-1] != '|' {
		return false
	}
	backslashes := 0
	for index := len(text) - 2; index >= 0 && text[index] == '\\'; index-- {
		backslashes++
	}
	return backslashes%2 == 0
}

// tableCellCells parses inline Markdown in a cell and drops hidden markers so
// the bordered cell shows rendered text rather than source punctuation.
func tableCellCells(text string, base richtext.Style, level uint8) []richTextCell {
	spans := richtext.InlineSpans(text)
	var cells []richTextCell
	for index := 0; index < len(text); {
		r, size := utf8.DecodeRuneInString(text[index:])
		if size <= 0 {
			size = 1
		}
		hidden := false
		style := base
		cellLevel := level
		for _, span := range spans {
			if span.To <= index || span.From >= index+size {
				continue
			}
			if span.Style&richtext.Hide != 0 {
				hidden = true
			}
			style |= span.Style
			if span.Level > 0 {
				cellLevel = uint8(span.Level)
			}
		}
		if !hidden {
			width := max(1, term.Width(r))
			cells = append(cells, richTextCell{r: r, width: width, style: style &^ richtext.Hide, level: cellLevel})
		}
		index += size
	}
	return cells
}

// richSyntheticRowID gives a projected synthetic row (rendered picture or
// table row) an identity that cannot collide with real emulator line IDs.
// The row cache is keyed by term.Row.ID: leaving synthetic rows at zero made
// every picture row reuse the cached table-border row and paint it again.
func richSyntheticRowID(kind uint64, block uint64, row int) uint64 {
	return 1<<63 | (kind&3)<<60 | (block&0xfffff)<<20 | uint64(row)&0xfffff
}

// richTextTermRow exposes a synthetic rendered row as a term.Row so readers
// such as copy, tests and accessibility see its text.
func richTextTermRow(row richTextRow, id uint64) term.Row {
	cells := make([]term.Cell, 0, len(row.cells))
	for _, cell := range row.cells {
		if cell.width >= 2 {
			cells = append(cells, term.Cell{R: cell.r, Attr: term.WideHead}, term.Cell{Attr: term.WideTail})
			continue
		}
		cells = append(cells, term.Cell{R: cell.r, Attr: term.WideHead})
	}
	return term.Row{Cells: cells, Used: len(cells), ID: id}
}

// paintRichTextRow draws one synthetic text row of a projected Markdown block.
func (state *State) paintRichTextRow(canvas *gfx.Canvas, t *terminal, commandRow terminalCommandRow, y float32, geometry terminalGeometry, cols int, cellWidth, cellHeight float32, pal *palette, style gfx.TextStyle) {
	table := t.rich.tables[commandRow.textBlock]
	if table == nil {
		return
	}
	rows := table.renderedRows(cols)
	if commandRow.textRow < 0 || commandRow.textRow >= len(rows) {
		return
	}
	row := rows[commandRow.textRow]
	rowCells := min(len(row.cells), cols)
	if rowCells <= 0 {
		return
	}
	rowWidth := float32(rowCells) * cellWidth
	// The header band stops at the table's own right border instead of running
	// across the whole terminal.
	if row.header {
		canvas.Fill(gfx.Rect{X: geometry.left, Y: y, Width: rowWidth, Height: cellHeight}, withAlpha(pal.accent, 0.08))
	}
	borderInk := withAlpha(pal.termFG, 0.45)
	lineThickness := max(float32(1), cellHeight*0.07)

	var text []byte
	runs := make([]gfx.TextRun, 0, len(row.cells))
	column := 0
	horizontal := false
	for _, cell := range row.cells {
		if cell.style&richtext.TableSeparator != 0 && cell.r == '─' {
			horizontal = true
			break
		}
	}
	for _, cell := range row.cells {
		width := max(1, cell.width)
		if cell.style&richtext.TableSeparator != 0 {
			centerX := geometry.left + (float32(column)+0.5)*cellWidth - lineThickness/2
			switch cell.r {
			case '│':
				canvas.Fill(gfx.Rect{X: centerX, Y: y, Width: lineThickness, Height: cellHeight}, borderInk)
			case '─':
				// The horizontal rule is filled once across the whole row below.
			default:
				// Corners and tees connect the border row's horizontal line to
				// the vertical borders in the adjacent data rows.
				if horizontal {
					canvas.Fill(gfx.Rect{X: centerX, Y: y, Width: lineThickness, Height: cellHeight}, borderInk)
				}
			}
			column += width
			if column >= cols {
				break
			}
			continue
		}
		ink := cellStyle{fg: pal.termFG, weight: gfx.WeightRegular}
		applyRichCell(&ink, richCell{style: cell.style, level: cell.level}, pal)
		if ink.hasBG {
			canvas.Fill(gfx.Rect{
				X: geometry.left + float32(column)*cellWidth, Y: y,
				Width: float32(width) * cellWidth, Height: cellHeight,
			}, ink.bg)
		}
		before := len(text)
		text = utf8.AppendRune(text, cell.r)
		runs = append(runs, gfx.TextRun{
			Column: int32(column), Bytes: int32(len(text) - before), Cells: int32(width),
			Color: ink.fg, Weight: ink.weight, Italic: ink.italic, Underline: ink.underline, Strike: ink.strike,
		})
		column += width
		if column >= cols {
			break
		}
	}
	if horizontal {
		left := geometry.left + 0.5*cellWidth - lineThickness/2
		right := geometry.left + (float32(rowCells)-0.5)*cellWidth + lineThickness/2
		canvas.Fill(gfx.Rect{X: left, Y: y + cellHeight*0.5 - lineThickness/2, Width: right - left, Height: lineThickness}, borderInk)
	}
	if len(runs) == 0 {
		return
	}
	canvas.LabelRunsWithIdentity(gfx.TextIdentity{}, string(text), gfx.Rect{
		X: geometry.left, Y: y, Width: rowWidth, Height: cellHeight,
	}, style, cellWidth, runs)
}
