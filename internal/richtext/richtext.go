// Package richtext recognises the Markdown (and later LaTeX and Mermaid)
// structure in completed terminal output lines and describes the styles a
// terminal presentation draws them with. It has no UI dependency: the workbench
// applies the styles to the cell grid it already paints, and the emulator's
// text stays the source of truth for copying and searching.
package richtext

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Style says how a span of text is presented. The bits combine: a heading's
// text can also be bold and italic.
type Style uint16

const (
	// Bold is strong emphasis (**text** or __text__).
	Bold Style = 1 << iota
	// Italic is emphasis (*text* or _text_).
	Italic
	// Strike is strikethrough (~~text~~).
	Strike
	// Mono is inline code (`code`).
	Mono
	// Link is the text of a link ([text](destination)).
	Link
	// Heading marks a heading line; Level carries its depth.
	Heading
	// Quote marks a block quote line; Level carries the nesting depth.
	Quote
	// ListMarker marks a list bullet or number at the start of a line.
	ListMarker
	// CodeBlock marks a line inside a fenced code block.
	CodeBlock
	// CodeFence marks the opening or closing line of a fenced code block.
	CodeFence
	// Rule marks a horizontal rule.
	Rule
	// TableHeader marks the header row of a pipe table.
	TableHeader
	// TableRow marks a body row of a pipe table.
	TableRow
	// TableSeparator marks the |---|: row that separates header from body.
	TableSeparator
	// Hide marks characters the rendered view blanks out (table pipes and the
	// separator row's dashes); the emulator keeps them for copying.
	Hide
)

// Span is a half-open byte range of a logical line with one style.
type Span struct {
	From, To int
	Style    Style
	// Level is the heading level (1-6), the quote nesting depth, or the list
	// indent in spaces; 0 for everything else.
	Level int
}

// BlockKind says what a multi-line rich block holds.
type BlockKind uint8

const (
	// BlockNone is not a block event.
	BlockNone BlockKind = iota
	// BlockMermaid is a ```mermaid fenced diagram.
	BlockMermaid
	// BlockMath is a $$..$$ or \[..\] display formula.
	BlockMath
	// BlockImage is a Markdown image reference (![alt](path)) rendered from a
	// local image file.
	BlockImage
	// BlockTable is a pipe table; updates carry the header and every body row
	// seen so far, Closed marks the end when a blank or non-table line arrives.
	BlockTable
)

// Block is a rich block event: Open is true when a block starts (the Scanner
// assigns ID), and Closed is true when it ends, with Source holding the text
// between the delimiters.
type Block struct {
	Kind BlockKind
	ID   uint64
	Open bool
	// Alt and Destination carry a Markdown image's alt text and file path.
	Alt         string
	Destination string
	// Trailing marks a closed block whose terminators (a blank line or a
	// non-diagram line) belong to the output after the block, so the block's
	// last source line is the line before the one that closed it.
	Trailing bool
	Closed   bool
	// Truncated marks a block whose source exceeded maxBlockLines. The view
	// must leave the source rows visible instead of rendering or hiding a
	// silently shortened block.
	Truncated bool
	Source    string
}

// InlineMath is one inline math expression ($..$ or \(..\)) on a line.
type InlineMath struct {
	From, To int // byte range on the line, including the delimiters
	Source   string
}

// Result is one line's styling from a Scanner. Back is 0 for the line just fed
// and 1 for the line before it, which a table's separator row reclassifies as
// its header. Block carries a rich block opening or closing event, Inline the
// inline math expressions found on the line.
type Result struct {
	Back   int
	Spans  []Span
	Block  *Block
	Inline []InlineMath
	// Collapse marks a fence delimiter line the view hides (the opening and
	// closing ``` of a plain code block), keeping the code itself styled.
	Collapse bool
}

// Scanner follows one terminal's main-screen output line by line and reports
// the Markdown styling of each completed line. Its state (an open code fence,
// an open table) carries from line to line; call Reset when the screen is
// cleared.
type Scanner struct {
	fence     bool
	fenceChar byte
	fenceLen  int
	table     bool
	prev      string
	prevPipe  bool

	// block tracks an open rich block (mermaid fence or display math).
	blockKind     BlockKind
	blockID       uint64
	blockLines    []string
	nextBlock     uint64
	mathClose     string
	standalone    bool
	blockOverflow bool

	// tableBlock tracks an open pipe table for the view projection.
	tableBlock    uint64
	tableLines    []string
	tableOverflow bool
}

// Reset drops the carried state, as after a screen clear.
func (s *Scanner) Reset() {
	*s = Scanner{}
}

// Active reports whether the scanner is inside a multi-line construct whose
// next line needs no Markdown marker to be styled.
func (s *Scanner) Active() bool { return s.fence || s.table || s.blockKind == BlockMath }

// CloseAtBoundary finishes constructs that are valid without a closing
// delimiter at the end of a command's output: a trailing pipe table and an
// unfenced standalone diagram. Unclosed code fences and fenced math/Mermaid
// blocks are left open so the caller can reject them.
func (s *Scanner) CloseAtBoundary() []Result {
	var results []Result
	if s.standalone {
		s.standalone = false
		block := s.endBlock()
		block.Trailing = true
		results = append(results, Result{Block: block})
	}
	if s.table && s.tableBlock != 0 {
		results = append(results, Result{Block: s.endTable()})
	}
	return results
}

// InBlock reports whether the scanner currently holds unfinished multi-line
// state (a code fence, pipe table, display formula/mermaid block or an
// unfenced standalone diagram).
func (s *Scanner) InBlock() bool {
	return s.fence || s.table || s.standalone || s.blockKind != BlockNone
}

// Feed takes one completed logical line (without the newline) and returns its
// styling. Lines that hold no Markdown construct return no results.
func (s *Scanner) Feed(line string) []Result {
	inCode := s.blockKind == BlockMath || s.fence || s.standalone
	results := s.feed(line)
	if inCode || len(results) > 0 && results[0].Block != nil {
		return results
	}
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		return results
	}
	if inline := findInlineMath(line); len(inline) > 0 {
		results = append(results, Result{Inline: inline})
	}
	return results
}

func (s *Scanner) feed(line string) []Result {
	if s.standalone {
		return s.feedStandalone(line)
	}
	if s.blockKind == BlockMath {
		return s.feedMath(line)
	}
	if s.fence {
		return s.feedCode(line)
	}
	text := strings.TrimRight(line, " \t")
	if _, char, length, ok := openingFence(line); ok {
		s.fence, s.fenceChar, s.fenceLen = true, char, length
		s.table, s.prev, s.prevPipe = false, line, false
		if info := strings.ToLower(strings.TrimSpace(strings.TrimLeft(line, " `~"))); info == "mermaid" || strings.HasPrefix(info, "mermaid ") {
			s.startBlock(BlockMermaid)
			return []Result{{Spans: whole(text, CodeFence, length), Block: &Block{Kind: BlockMermaid, ID: s.blockID, Open: true}}}
		}
		return []Result{{Spans: whole(text, CodeFence, length), Collapse: true}}
	}
	if s.mermaidStart(line) {
		return s.startStandaloneMermaid(text)
	}
	if results, ok := s.mathStart(line); ok {
		return results
	}
	if s.table {
		if strings.Contains(text, "|") && strings.TrimSpace(text) != "" {
			s.prev, s.prevPipe = line, true
			if s.tableBlock != 0 {
				if len(s.tableLines) >= maxBlockLines {
					s.tableOverflow = true
				} else {
					s.tableLines = append(s.tableLines, text)
				}
				if s.tableOverflow {
					return []Result{{
						Spans: tableRow(text),
						Block: &Block{Kind: BlockTable, ID: s.tableBlock, Source: strings.Join(s.tableLines, "\n"), Truncated: true},
					}}
				}
				return []Result{{
					Spans: tableRow(text),
					Block: &Block{Kind: BlockTable, ID: s.tableBlock, Source: strings.Join(s.tableLines, "\n")},
				}}
			}
			return []Result{{Spans: tableRow(text)}}
		}
		closed := s.endTable()
		return append([]Result{{Block: closed}}, s.feed(line)...)
	}
	if delimiterRow(text) {
		if s.prevPipe && strings.TrimSpace(s.prev) != "" {
			header := s.prev
			s.table, s.prev, s.prevPipe = true, line, true
			s.nextBlock++
			s.tableBlock = s.nextBlock
			s.tableOverflow = false
			s.tableLines = append(s.tableLines[:0], header)
			return []Result{
				{Back: 1, Spans: tableHeader(header), Block: &Block{Kind: BlockTable, ID: s.tableBlock, Open: true, Source: header}},
				{Spans: whole(text, TableSeparator, 0)},
			}
		}
	}
	s.prev, s.prevPipe = line, strings.Contains(text, "|")
	if text == "" {
		return nil
	}
	if alt, dest, ok := imageLine(text); ok {
		id := s.nextBlock + 1
		s.nextBlock = id
		return []Result{{Block: &Block{Kind: BlockImage, ID: id, Open: true, Closed: true, Alt: alt, Destination: dest, Source: dest}}}
	}
	results := s.block(text, line)
	if len(results) == 0 {
		return nil
	}
	return results
}

// endTable closes the open pipe table block and reports its last row.
func (s *Scanner) endTable() *Block {
	block := &Block{Kind: BlockTable, ID: s.tableBlock, Closed: true, Trailing: true, Truncated: s.tableOverflow, Source: strings.Join(s.tableLines, "\n")}
	s.table = false
	s.tableBlock = 0
	s.tableLines = s.tableLines[:0]
	s.tableOverflow = false
	return block
}

func (s *Scanner) feedCode(line string) []Result {
	text := strings.TrimRight(line, " \t")
	if char, length, ok := closingFence(text); ok && char == s.fenceChar && length >= s.fenceLen {
		s.fence = false
		if s.blockKind == BlockMermaid {
			block := s.endBlock()
			return []Result{{Spans: whole(text, CodeFence, length), Block: block}}
		}
		return []Result{{Spans: whole(text, CodeFence, length), Collapse: true}}
	}
	if s.blockKind == BlockMermaid {
		if len(s.blockLines) < maxBlockLines {
			s.blockLines = append(s.blockLines, line)
		} else {
			s.blockOverflow = true
		}
	}
	return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}}}
}

// mermaidStart reports whether a line begins a standalone Mermaid diagram
// (a .mmd file or an unfenced echo) rather than sitting inside a Markdown doc.
func (s *Scanner) mermaidStart(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	token := trimmed
	if index := strings.IndexAny(trimmed, " \t;"); index >= 0 {
		token = trimmed[:index]
	}
	switch token {
	case "sequenceDiagram", "classDiagram", "classDiagram-v2", "stateDiagram", "stateDiagram-v2",
		"erDiagram", "journey", "gantt", "pie", "quadrantChart", "requirementDiagram",
		"gitGraph", "mindmap", "timeline", "C4Context", "C4Container", "C4Component",
		"C4Dynamic", "C4Deployment", "zenuml", "sankey-beta", "xychart-beta",
		"block-beta", "packet-beta", "architecture-beta", "radar-beta", "treemap-beta", "kanban":
		return true
	case "graph", "flowchart":
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			return false
		}
		direction := strings.TrimRight(strings.ToUpper(fields[1]), ";")
		switch direction {
		case "TD", "TB", "BT", "RL", "LR":
			return true
		}
	}
	return false
}

// startStandaloneMermaid opens a block for an unfenced diagram. A complete
// one-line form (statements separated by semicolons) closes at once.
func (s *Scanner) startStandaloneMermaid(text string) []Result {
	spans := whole(text, CodeBlock, 0)
	trimmed := strings.TrimSpace(text)
	if index := strings.Index(trimmed, ";"); index >= 0 && strings.TrimSpace(trimmed[index+1:]) != "" {
		id := s.nextBlock + 1
		s.nextBlock = id
		return []Result{{Spans: spans, Block: &Block{Kind: BlockMermaid, ID: id, Open: true, Closed: true, Source: trimmed}}}
	}
	s.startBlock(BlockMermaid)
	s.standalone = true
	if len(s.blockLines) < maxBlockLines {
		s.blockLines = append(s.blockLines, text)
	} else {
		s.blockOverflow = true
	}
	return []Result{{Spans: spans, Block: &Block{Kind: BlockMermaid, Open: true, ID: s.blockID}}}
}

// feedStandalone keeps collecting an unfenced diagram until a blank line or a
// line that cannot belong to the diagram, which closes the block and is then
// processed as ordinary output. A diagram is also ended by an EOF-style line.
func (s *Scanner) feedStandalone(line string) []Result {
	text := strings.TrimRight(line, " \t")
	if strings.TrimSpace(text) == "" {
		s.standalone = false
		block := s.endBlock()
		block.Trailing = true
		return []Result{{Block: block}}
	}
	if mermaidLineLike(text) {
		if len(s.blockLines) < maxBlockLines {
			s.blockLines = append(s.blockLines, text)
		} else {
			s.blockOverflow = true
		}
		return []Result{{Spans: whole(text, CodeBlock, 0)}}
	}
	s.standalone = false
	block := s.endBlock()
	block.Trailing = true
	results := []Result{{Block: block}}
	return append(results, s.feed(line)...)
}

// mermaidLineLike reports whether a line looks like part of a Mermaid diagram
// rather than the next command or its prompt. It requires actual diagram syntax
// (an edge/arrow, a diagram keyword at the start of the line, or a node
// declaration), not just punctuation such as ':' or '>' that ordinary shell
// prompts and program output contain.
func mermaidLineLike(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	// Edge syntax used by flowcharts, sequence, state and class diagrams.
	for _, marker := range []string{"-->", "---", "-.->", "-.-", "==>", "===", "->>", "-->>", "--x", "--o", "->", "=>"} {
		if strings.Contains(trimmed, marker) {
			return true
		}
	}
	fields := strings.Fields(trimmed)
	if len(fields) > 0 {
		switch fields[0] {
		case "subgraph", "end", "click", "classDef", "class", "style", "linkStyle", "direction",
			"participant", "actor", "note", "loop", "alt", "else", "opt", "rect", "title",
			"section", "dateFormat", "excludes", "state", "activate", "deactivate", "autonumber",
			"destroy", "critical", "break", "par", "and", "option", "accTitle", "accDescr":
			return true
		}
	}
	if strings.HasPrefix(trimmed, "%%") {
		return true
	}
	// Gantt/pie/class member forms use a spaced colon (" : " or " :"), e.g.
	// `Task :a1, 2014-01-01, 30d` or `"Dogs" : 386`. Requiring a space before
	// the colon keeps shell prompts like user@host:~$ out.
	if strings.Contains(trimmed, " :") {
		return true
	}
	// A bare node declaration such as A[Start] or B{Decision} (no spaces in the
	// node id) belongs to the active diagram; prose and prompts start with a
	// command/path instead.
	if len(fields) > 0 {
		token := fields[0]
		if len(token) > 1 && isMermaidNodeToken(token) {
			return true
		}
	}
	return false
}

func isMermaidNodeToken(token string) bool {
	if len(token) < 2 || token[0] == '-' || token[0] == '#' || token[0] == '$' || strings.Contains(token, ":") {
		return false
	}
	open := strings.IndexAny(token[1:], "[{(")
	if open < 0 {
		return false
	}
	index := open + 1
	switch token[index] {
	case '[':
		return strings.Contains(token[index+1:], "]")
	case '{':
		return strings.Contains(token[index+1:], "}")
	case '(':
		return strings.Contains(token[index+1:], ")")
	}
	return false
}

// maxBlockLines bounds the source kept for one rich block.
const maxBlockLines = 64

func (s *Scanner) startBlock(kind BlockKind) {
	s.nextBlock++
	s.blockKind, s.blockID, s.blockLines = kind, s.nextBlock, s.blockLines[:0]
	s.blockOverflow = false
}

func (s *Scanner) endBlock() *Block {
	block := &Block{Kind: s.blockKind, ID: s.blockID, Closed: true, Truncated: s.blockOverflow, Source: strings.Join(s.blockLines, "\n")}
	s.blockKind, s.blockID, s.blockLines = BlockNone, 0, s.blockLines[:0]
	s.blockOverflow = false
	return block
}

// mathStart recognises a display formula opener: $$...$$ (one line or many),
// \[...\] (one line or many), or \begin{display env}...\end. It reports
// whether the line opened a block.
func (s *Scanner) mathStart(line string) ([]Result, bool) {
	trimmed := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(trimmed, "$$"):
		rest := trimmed[2:]
		if strings.HasSuffix(rest, "$$") && strings.TrimSpace(rest[:len(rest)-2]) != "" {
			id := s.nextBlock + 1
			s.nextBlock = id
			source := strings.TrimSpace(rest[:len(rest)-2])
			return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}, Block: &Block{Kind: BlockMath, ID: id, Open: true, Closed: true, Source: source}}}, true
		}
		s.startBlock(BlockMath)
		s.mathClose = "$$"
		if body := strings.TrimSpace(rest); body != "" {
			if len(s.blockLines) < maxBlockLines {
				s.blockLines = append(s.blockLines, body)
			} else {
				s.blockOverflow = true
			}
		}
		return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}, Block: &Block{Kind: BlockMath, ID: s.blockID, Open: true}}}, true
	case strings.HasPrefix(trimmed, "\\["):
		rest := trimmed[2:]
		if index := strings.Index(rest, "\\]"); index >= 0 {
			id := s.nextBlock + 1
			s.nextBlock = id
			source := strings.TrimSpace(rest[:index])
			if source == "" {
				return nil, false
			}
			return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}, Block: &Block{Kind: BlockMath, ID: id, Open: true, Closed: true, Source: source}}}, true
		}
		s.startBlock(BlockMath)
		s.mathClose = "\\]"
		if body := strings.TrimSpace(rest); body != "" {
			if len(s.blockLines) < maxBlockLines {
				s.blockLines = append(s.blockLines, body)
			} else {
				s.blockOverflow = true
			}
		}
		return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}, Block: &Block{Kind: BlockMath, ID: s.blockID, Open: true}}}, true
	}
	return nil, false
}

func (s *Scanner) feedMath(line string) []Result {
	text := strings.TrimSpace(line)
	if index := strings.Index(text, s.mathClose); index >= 0 {
		body := text[:index]
		if body != "" {
			if len(s.blockLines) < maxBlockLines {
				s.blockLines = append(s.blockLines, body)
			} else {
				s.blockOverflow = true
			}
		}
		block := s.endBlock()
		s.mathClose = ""
		return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}, Block: block}}
	}
	if len(s.blockLines) < maxBlockLines {
		s.blockLines = append(s.blockLines, line)
	} else {
		s.blockOverflow = true
	}
	return []Result{{Spans: []Span{{From: 0, To: len(line), Style: CodeBlock}}}}
}

// block styles one line that is not inside a code fence or table.
func (s *Scanner) block(text, line string) []Result {
	if level, ok := headingLine(text); ok {
		spans := []Span{{From: 0, To: len(line), Style: Heading, Level: level}}
		spans = inlineRange(line, 0, len(line), Heading, level, spans)
		return []Result{{Spans: merge(spans)}}
	}
	if isRule(text) {
		return []Result{{Spans: whole(text, Rule, 0)}}
	}
	// Block quote markers may stack; the whole line reads as quoted.
	var spans []Span
	depth, quoteEnd := quotePrefix(line)
	base := Style(0)
	if depth > 0 {
		base |= Quote
		spans = append(spans, Span{From: 0, To: len(line), Style: Quote, Level: depth})
	}
	start := quoteEnd
	indent := 0
	for start < len(line) && (line[start] == ' ' || line[start] == '\t') {
		indent++
		start++
	}
	contentStart := start
	if _, end, ok := listMarker(line, start); ok {
		spans = append(spans, Span{From: start, To: end, Style: ListMarker, Level: indent})
		contentStart = end
	}
	if contentStart < len(line) {
		spans = inlineRange(line, contentStart, len(line), base, 0, spans)
	}
	if len(spans) == 0 {
		return nil
	}
	return []Result{{Spans: merge(spans)}}
}

func whole(text string, style Style, level int) []Span {
	return []Span{{From: 0, To: len(text), Style: style, Level: level}}
}

// openingFence recognises an opening code fence: up to three spaces, then at
// least three backticks or tildes, then an optional info string.
func openingFence(line string) (bool, byte, int, bool) {
	indent := 0
	for indent < len(line) && indent < 4 && line[indent] == ' ' {
		indent++
	}
	if indent > 3 || indent >= len(line) {
		return false, 0, 0, false
	}
	char := line[indent]
	if char != '`' && char != '~' {
		return false, 0, 0, false
	}
	end := indent
	for end < len(line) && line[end] == char {
		end++
	}
	length := end - indent
	if length < 3 {
		return false, 0, 0, false
	}
	if char == '`' && strings.ContainsRune(line[end:], '`') {
		// An inline code span's backticks cannot open a fence.
		return false, 0, 0, false
	}
	return true, char, length, true
}

// closingFence recognises a closing fence: up to three spaces, a run of the
// fence character only, then trailing spaces.
func closingFence(text string) (byte, int, bool) {
	indent := 0
	for indent < len(text) && indent < 4 && text[indent] == ' ' {
		indent++
	}
	if indent > 3 || indent >= len(text) {
		return 0, 0, false
	}
	char := text[indent]
	if char != '`' && char != '~' {
		return 0, 0, false
	}
	end := indent
	for end < len(text) && text[end] == char {
		end++
	}
	if end-indent < 3 || strings.TrimRight(text[end:], " \t") != "" {
		return 0, 0, false
	}
	return char, end - indent, true
}

// headingLine recognises an ATX heading: up to three spaces, one to six '#',
// then a space (or the end of the line).
func headingLine(text string) (int, bool) {
	indent := 0
	for indent < len(text) && indent < 4 && text[indent] == ' ' {
		indent++
	}
	if indent > 3 || indent >= len(text) || text[indent] != '#' {
		return 0, false
	}
	end := indent
	for end < len(text) && text[end] == '#' {
		end++
	}
	level := end - indent
	if level < 1 || level > 6 {
		return 0, false
	}
	if end < len(text) && text[end] != ' ' && text[end] != '\t' {
		return 0, false
	}
	return level, true
}

// isRule recognises a thematic break: a line of three or more of the same
// '-', '*' or '_' with optional spaces.
func isRule(text string) bool {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 3 {
		return false
	}
	char := trimmed[0]
	if char != '-' && char != '*' && char != '_' {
		return false
	}
	count := 0
	for _, r := range trimmed {
		if r == ' ' || r == '\t' {
			continue
		}
		if r != rune(char) {
			return false
		}
		count++
	}
	return count >= 3
}

// quotePrefix counts stacked '>' markers, allowing up to three leading spaces
// per level, and returns the byte index just past the prefix.
func quotePrefix(line string) (int, int) {
	depth := 0
	index := 0
	for {
		start := index
		spaces := 0
		for start < len(line) && spaces < 3 && line[start] == ' ' {
			start++
			spaces++
		}
		if start >= len(line) || line[start] != '>' {
			break
		}
		depth++
		index = start + 1
		if index < len(line) && (line[index] == ' ' || line[index] == '\t') {
			index++
		}
	}
	return depth, index
}

// listMarker recognises a bullet or ordered list marker at start. It returns
// the marker's text and the byte index past it (including the following space).
func listMarker(line string, start int) (string, int, bool) {
	if start >= len(line) {
		return "", 0, false
	}
	char := line[start]
	if char == '-' || char == '*' || char == '+' {
		if start+1 < len(line) && (line[start+1] == ' ' || line[start+1] == '\t') {
			return line[start : start+1], start + 2, true
		}
		return "", 0, false
	}
	if char >= '0' && char <= '9' {
		end := start
		for end < len(line) && end-start < 9 && line[end] >= '0' && line[end] <= '9' {
			end++
		}
		if end < len(line) && (line[end] == '.' || line[end] == ')') && end+1 < len(line) && (line[end+1] == ' ' || line[end+1] == '\t') {
			return line[start : end+1], end + 2, true
		}
	}
	return "", 0, false
}

// delimiterRow reports whether text is a pipe table's |---|: row.
func delimiterRow(text string) bool {
	trimmed := strings.TrimSpace(text)
	if !strings.Contains(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return false
	}
	cells := splitCells(trimmed)
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		cell = strings.TrimSpace(cell)
		cell = strings.TrimPrefix(cell, ":")
		cell = strings.TrimSuffix(cell, ":")
		if cell == "" || strings.Trim(cell, "-") != "" {
			return false
		}
	}
	return true
}

func splitCells(trimmed string) []string {
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")
	return strings.Split(trimmed, "|")
}

func tableRow(text string) []Span {
	spans := []Span{{From: 0, To: len(text), Style: TableRow}}
	spans = inlineRange(text, 0, len(text), TableRow, 0, spans)
	return merge(hideTablePipes(text, spans))
}

func tableHeader(line string) []Span {
	text := strings.TrimRight(line, " \t")
	spans := []Span{{From: 0, To: len(text), Style: TableHeader | Bold}}
	spans = inlineRange(text, 0, len(text), TableHeader|Bold, 0, spans)
	return merge(hideTablePipes(text, spans))
}

// hideTablePipes adds Hide spans over the column separators so the rendered
// table keeps the cells' positions without showing the raw pipes.
func hideTablePipes(text string, spans []Span) []Span {
	for index := 0; index < len(text); index++ {
		if text[index] == '|' {
			spans = append(spans, Span{From: index, To: index + 1, Style: Hide})
		}
	}
	return spans
}

// inlineRange walks text[start:end] and appends a span for every inline
// construct it recognises. base is applied to nested constructs (the heading or
// table style the text sits in), so emphasis inside a heading stays a heading.
func inlineRange(text string, start, end int, base Style, level int, dst []Span) []Span {
	for index := start; index < end; {
		char := text[index]
		switch char {
		case '\\':
			if index+1 < end {
				index += 2
			} else {
				index++
			}
		case '`':
			run := 1
			for index+run < end && text[index+run] == '`' {
				run++
			}
			close := findBacktickRun(text, index+run, end, run)
			if close < 0 {
				index += run
				continue
			}
			dst = append(dst, Span{From: index, To: index + run, Style: Hide})
			dst = append(dst, Span{From: index + run, To: close, Style: base | Mono, Level: level})
			dst = append(dst, Span{From: close, To: close + run, Style: Hide})
			index = close + run
		case '*', '_', '~':
			run := 1
			for index+run < end && text[index+run] == char && run < 2 {
				run++
			}
			if char == '~' && run < 2 {
				index++
				continue
			}
			if char == '_' && index > start && isWordByte(text[index-1]) {
				index += run
				continue
			}
			if index+run >= end || text[index+run] == ' ' || text[index+run] == '\t' {
				index += run
				continue
			}
			close := findEmphasisClose(text, index+run, end, char, run)
			if close < 0 {
				index += run
				continue
			}
			inner := base
			switch {
			case char == '~':
				inner |= Strike
			case run == 2:
				inner |= Bold
			default:
				inner |= Italic
			}
			dst = append(dst, Span{From: index, To: index + run, Style: Hide})
			dst = append(dst, Span{From: index + run, To: close, Style: inner, Level: level})
			dst = append(dst, Span{From: close, To: close + run, Style: Hide})
			dst = inlineRange(text, index+run, close, inner, level, dst)
			index = close + run
		case '[':
			close := strings.IndexByte(text[index:end], ']')
			if close <= 1 {
				index++
				continue
			}
			close += index
			if close+1 >= end || text[close+1] != '(' {
				index++
				continue
			}
			urlEnd := strings.IndexByte(text[close+2:end], ')')
			if urlEnd < 0 {
				index++
				continue
			}
			urlEnd += close + 2
			if close > index+1 {
				dst = append(dst, Span{From: index, To: index + 1, Style: Hide})
				dst = append(dst, Span{From: index + 1, To: close, Style: base | Link, Level: level})
				dst = append(dst, Span{From: close, To: urlEnd + 1, Style: Hide})
				dst = inlineRange(text, index+1, close, base|Link, level, dst)
			}
			index = urlEnd + 1
		default:
			_, size := utf8.DecodeRuneInString(text[index:end])
			if size <= 0 {
				size = 1
			}
			index += size
		}
	}
	return dst
}

// findBacktickRun finds a run of exactly run backticks in text[from:end].
func findBacktickRun(text string, from, end, run int) int {
	for index := from; index < end; index++ {
		if text[index] != '`' {
			continue
		}
		tail := index
		for tail < end && text[tail] == '`' {
			tail++
		}
		if tail-index == run {
			return index
		}
		index = tail - 1
	}
	return -1
}

// findEmphasisClose finds the closing delimiter for emphasis opened before
// from. Underscore closers may not sit inside a word, and a closer may not be
// preceded by a space.
func findEmphasisClose(text string, from, end int, char byte, run int) int {
	for index := from; index < end; index++ {
		if text[index] == '\\' {
			index++
			continue
		}
		if text[index] != char {
			continue
		}
		tail := index
		for tail < end && text[tail] == char {
			tail++
		}
		if tail-index < run {
			index = tail - 1
			continue
		}
		if index == from || text[index-1] == ' ' || text[index-1] == '\t' {
			index = tail - 1
			continue
		}
		if char == '_' && tail < end && isWordByte(text[tail]) {
			index = tail - 1
			continue
		}
		return index
	}
	return -1
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// merge sorts spans by start and folds neighbours with the same style.
func merge(spans []Span) []Span {
	if len(spans) < 2 {
		return spans
	}
	slices.SortStableFunc(spans, func(a, b Span) int {
		if a.From != b.From {
			return a.From - b.From
		}
		return b.To - a.To
	})
	out := spans[:0]
	for _, span := range spans {
		if span.From < 0 {
			span.From = 0
		}
		if span.To <= span.From {
			continue
		}
		if n := len(out); n > 0 {
			last := &out[n-1]
			if last.Style == span.Style && last.Level == span.Level && last.To >= span.From {
				if span.To > last.To {
					last.To = span.To
				}
				continue
			}
		}
		out = append(out, span)
	}
	return out
}

// findInlineMath finds $..$ and \(..\) math expressions on one line. It skips
// backtick code spans and backslash escapes, and rejects dollar amounts and
// shell variables (a closer followed by an identifier, or content with no math
// shape).
func findInlineMath(line string) []InlineMath {
	var found []InlineMath
	for index := 0; index < len(line); {
		char := line[index]
		switch char {
		case '\\':
			if index+1 < len(line) && line[index+1] == '(' {
				close := strings.Index(line[index+2:], "\\)")
				if close >= 0 {
					end := index + 2 + close
					source := strings.TrimSpace(line[index+2 : end])
					if mathLike(source) {
						found = append(found, InlineMath{From: index, To: end + 2, Source: source})
						index = end + 2
						continue
					}
				}
			}
			if index+1 < len(line) {
				index += 2
			} else {
				index++
			}
		case '`':
			run := 1
			for index+run < len(line) && line[index+run] == '`' {
				run++
			}
			close := findBacktickRun(line, index+run, len(line), run)
			if close < 0 {
				index += run
			} else {
				index = close + run
			}
		case '$':
			if index+1 < len(line) && line[index+1] == '$' {
				index += 2
				continue
			}
			if index > 0 && isMathWordByte(line[index-1]) {
				index++
				continue
			}
			if index+1 >= len(line) || line[index+1] == ' ' || line[index+1] == '\t' {
				index++
				continue
			}
			close := -1
			for scan := index + 1; scan < len(line); scan++ {
				if line[scan] == '\\' {
					scan++
					continue
				}
				if line[scan] != '$' {
					continue
				}
				if line[scan-1] == ' ' || line[scan-1] == '\t' {
					continue
				}
				if scan+1 < len(line) && isMathWordByte(line[scan+1]) {
					break
				}
				close = scan
				break
			}
			if close < 0 {
				index++
				continue
			}
			source := strings.TrimSpace(line[index+1 : close])
			if !mathLike(source) {
				index = close + 1
				continue
			}
			found = append(found, InlineMath{From: index, To: close + 1, Source: source})
			index = close + 1
		default:
			index++
		}
	}
	return found
}

func isMathWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// mathLike reports whether content looks like a math expression rather than a
// bare number or plain words.
func mathLike(content string) bool {
	if content == "" {
		return false
	}
	hasLetter := false
	hasOperator := false
	for _, r := range content {
		switch {
		case r == '\\' || r == '^' || r == '_' || r == '=' || r == '{' || r == '}' || r == '[' || r == ']':
			hasOperator = true
		case r == '+' || r == '*' || r == '/':
			hasOperator = true
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			hasLetter = true
		}
	}
	return hasOperator || hasLetter
}

// imageLine recognises a standalone Markdown image reference: ![alt](path)
// or ![alt](path "title"). It returns the alt text and the destination path.
func imageLine(line string) (alt, dest string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "![") {
		return "", "", false
	}
	closeAlt := strings.Index(trimmed, "](")
	if closeAlt < 0 {
		return "", "", false
	}
	if !strings.HasSuffix(trimmed, ")") {
		return "", "", false
	}
	alt = trimmed[2:closeAlt]
	inner := strings.TrimSpace(trimmed[closeAlt+2 : len(trimmed)-1])
	if inner == "" {
		return "", "", false
	}
	if strings.HasPrefix(inner, "<") {
		if end := strings.Index(inner, ">"); end > 1 {
			dest = inner[1:end]
		} else {
			return "", "", false
		}
	} else {
		dest = inner
		// An optional title is a quoted string after the destination.
		if last := inner[len(inner)-1]; len(inner) >= 2 && (last == '"' || last == '\'') {
			if open := strings.LastIndexByte(inner[:len(inner)-1], last); open > 0 {
				if prefix := strings.TrimSpace(inner[:open]); prefix != "" {
					dest = prefix
				}
			}
		}
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", "", false
	}
	return alt, dest, true
}

// InlineSpans parses the inline Markdown constructs in one line of text (or a
// table cell) without block styling, for renderers that lay text out again.
func InlineSpans(text string) []Span {
	return merge(inlineRange(text, 0, len(text), 0, 0, nil))
}
