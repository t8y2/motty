package term

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Link is one explicit OSC 8 or detected HTTP/HTTPS target in the retained
// terminal buffer. End is exclusive. A link may cross rows where the terminal
// soft-wrapped them, and LinksAt also follows one across the hard breaks a
// multiplexer or full-screen program draws when its text reaches the edge of
// a pane. Such a link set in a pane narrower than the terminal has Right
// above zero and covers only columns [Left, Right) of every row it crosses;
// the cells beside them belong to other panes.
type Link struct {
	Start  BufferPosition
	End    BufferPosition
	Target string
	Left   int
	Right  int
}

// Contains reports whether the link covers position.
func (link Link) Contains(position BufferPosition) bool {
	if linkPositionLess(position, link.Start) || !linkPositionLess(position, link.End) {
		return false
	}
	return link.Right <= 0 || position.Column >= link.Left && position.Column < link.Right
}

// RowSpan returns the columns [from, to) the link covers on buffer line, in a
// terminal cols wide, and whether it covers any.
func (link Link) RowSpan(line, cols int) (int, int, bool) {
	if line < link.Start.Line || line > link.End.Line {
		return 0, 0, false
	}
	from, to := 0, cols
	if link.Right > 0 {
		from, to = link.Left, link.Right
	}
	if line == link.Start.Line {
		from = link.Start.Column
	}
	if line == link.End.Line {
		to = link.End.Column
	}
	from, to = max(from, 0), min(to, cols)
	return from, to, from < to
}

// Links returns explicit OSC 8 links and finds HTTP/HTTPS targets in unlinked
// retained text, reusing dst. At most limit links are retained; truncated
// reports that more existed. Detection is performed only when Links is called.
func (t *Terminal) Links(dst []Link, limit int) ([]Link, bool) {
	if limit <= 0 {
		return dst[:0], false
	}
	scanner := linkScanner{dst: dst[:0], limit: limit, pathCheck: t.pathLink}
	stopped := t.scanLinks(&scanner, 0, t.bufferLineCount(), linkPane{})
	return scanner.dst, stopped
}

// SetPathLink installs the owner's resolver for file paths found in the
// terminal's text: it returns the target to open for a path the session can
// show, or false. Nil disables path links.
func (t *Terminal) SetPathLink(resolve func(string) (string, bool)) { t.pathLink = resolve }

// SetLinkDetection controls automatic detection of HTTP(S) targets and file
// paths in the terminal's text. Explicit OSC 8 links stay. Detection is on by
// default.
func (t *Terminal) SetLinkDetection(on bool) { t.linkDetectionOff = !on }

// linkGroupStart is the first line of the soft-wrapped group that holds line.
func (t *Terminal) linkGroupStart(line int) int {
	for line > 0 && t.bufferLine(line-1).wrapped {
		line--
	}
	return line
}

// linkGroupEnd is one past the last line of the group that holds line.
func (t *Terminal) linkGroupEnd(line int) int {
	total := t.bufferLineCount()
	for line < total && t.bufferLine(line).wrapped {
		line++
	}
	return min(line+1, total)
}

// LinksAt returns the link covering position, if one exists, and whether the
// line that holds the position may hold any link at all. It scans only the
// soft-wrapped group under the position, so moving the pointer over a
// terminal with thousands of lines of history does not rescan them, and the
// last result lets the caller remember a linkless line without treating every
// cell outside a link on the same line as linkless.
//
// Unlike Links, it also follows a link across a hard break where the text of
// the pane under the position runs to the pane's right edge and the next row
// of that pane goes on with link text: a multiplexer such as tmux or Zellij
// draws a long line in a split pane as separate rows, as does a full-screen
// program that positions the cursor itself. A pane is bounded by the vertical
// box-drawing borders on the row, or by the terminal's edges. Only the
// alternate screen, where such programs draw, has panes: ordinary output on
// the main screen keeps its hard breaks even beside aligned table dividers.
func (t *Terminal) LinksAt(position BufferPosition) (Link, bool, bool) {
	if position.Line < 0 || position.Line >= t.bufferLineCount() {
		return Link{}, false, false
	}
	pane, bordered := t.linkPaneAt(position)
	first, last, capped := t.linkChain(position.Line, pane)
	scanner := linkScanner{want: position, hasWant: true, limit: linksAtLimit, left: pane.left, right: pane.right, pathCheck: t.pathLink}
	t.scanLinks(&scanner, first, last, pane)
	if scanner.found {
		link := scanner.target
		// A link the cap cut off at either end is not one to open.
		if capped && (link.Start.Line == first && first > 0 && t.linkJoins(first-1, pane) || link.End.Line == last-1 && t.linkJoins(last-1, pane)) {
			return Link{}, false, true
		}
		return link, true, true
	}
	// Other panes on a bordered row were not scanned, so such a row is never
	// reported linkless.
	if bordered {
		return Link{}, false, true
	}
	groupFirst, groupLast := t.linkGroupStart(position.Line), t.linkGroupEnd(position.Line)
	for _, link := range scanner.dst {
		if link.Start.Line < groupLast && link.End.Line >= groupFirst {
			return Link{}, false, true
		}
	}
	return Link{}, false, false
}

// linkPane is the columns [left, right) of the pane a scan reads; right zero
// means the terminal's full width. follow joins rows across hard breaks where
// the pane's text runs on.
type linkPane struct {
	left, right int
	follow      bool
}

// linkPaneLines bounds how many hard breaks LinksAt follows each way, and so
// the rows one pointer move over a pane scans: enough for a presigned URL of
// thousands of characters in a narrow pane.
var linkPaneLines = 256

// linkPaneAt finds the pane that holds position from the vertical borders on
// its row, and reports whether the row has any border. A row the terminal
// soft-wrapped, or wrapped onto, holds no panes: a multiplexer positions every
// row of a split pane itself, so a border on such a row is the output's own
// drawing, as in tree. Without a border the scan reads whole rows and follows
// only soft wraps: a shell line that exactly fills the width is still a line
// of its own.
func (t *Terminal) linkPaneAt(position BufferPosition) (linkPane, bool) {
	line := t.bufferLine(position.Line)
	if line.wrapped || position.Line > 0 && t.bufferLine(position.Line-1).wrapped {
		return linkPane{}, false
	}
	if linkPaneBorder(linkCellRune(line, position.Column)) {
		return linkPane{}, true
	}
	left, right := 0, t.cols
	for column := position.Column - 1; column >= 0; column-- {
		if t.linkPaneBorderAt(position.Line, column) {
			left = column + 1
			break
		}
	}
	for column := position.Column + 1; column < t.cols; column++ {
		if t.linkPaneBorderAt(position.Line, column) {
			right = column
			break
		}
	}
	if left == 0 && right == t.cols {
		return linkPane{}, false
	}
	return linkPane{left: left, right: right, follow: true}, true
}

// linkPaneBorderAt reports whether column of buffer line index is a pane
// border. Multiplexers draw on the alternate screen, and a pane border runs
// down the whole height of the panes beside it: the run of border glyphs in
// the column starts within the screen's first two rows (below a status line
// or tab bar) and ends within its last four (above an editor's status and
// command lines and a multiplexer's status bar), or meets
// the box drawing of a horizontal border or a pane frame's corner at either
// end. A lone glyph, or a short run among ordinary rows, is the output's own,
// such as a mark in git log --graph or a table's dividers; on the main screen
// every such glyph is.
func (t *Terminal) linkPaneBorderAt(index, column int) bool {
	if !t.onAlt || !linkPaneBorder(linkCellRune(t.bufferLine(index), column)) {
		return false
	}
	top, bottom := index, index
	for top > 0 && linkPaneBorder(linkCellRune(t.bufferLine(top-1), column)) {
		top--
	}
	total := t.bufferLineCount()
	for bottom+1 < total && linkPaneBorder(linkCellRune(t.bufferLine(bottom+1), column)) {
		bottom++
	}
	return top < bottom &&
		(top <= 1 || linkBoxDrawing(linkCellRune(t.bufferLine(top-1), column))) &&
		(bottom >= total-4 || linkBoxDrawing(linkCellRune(t.bufferLine(bottom+1), column)))
}

func linkBoxDrawing(value rune) bool { return value >= 0x2500 && value <= 0x257f }

// linkChain returns the lines [first, last) a scan for a link on line reads:
// the soft-wrapped group, extended across the hard breaks the pane's text
// runs on over.
func (t *Terminal) linkChain(line int, pane linkPane) (int, int, bool) {
	capped := false
	first := line
	for hard := 0; first > 0 && t.linkJoins(first-1, pane); first-- {
		if !t.bufferLine(first - 1).wrapped {
			if hard++; hard > linkPaneLines {
				capped = true
				break
			}
		}
	}
	last := line
	total := t.bufferLineCount()
	for hard := 0; last+1 < total && t.linkJoins(last, pane); last++ {
		if !t.bufferLine(last).wrapped {
			if hard++; hard > linkPaneLines {
				capped = true
				break
			}
		}
	}
	return first, last + 1, capped
}

// linkJoins reports whether a scan of pane carries text from buffer line
// index on to the next line: the terminal soft-wrapped a full-width line, or
// the pane follows hard breaks and its text runs from the right edge of this
// row to the left edge of the next, with the pane's borders on both rows. A
// next row that opens with a scheme starts a link of its own.
//
// The multiplexer draws a row its pane wrapped and a line that ended exactly
// at the pane's edge the same way, so inside a pane a link that happens to
// fill its last row takes the start of an unrelated next row with it. Not
// joining would cut every link a pane wraps instead, which is far more common.
// A full-screen program's own table whose dividers run the screen's height
// reads as panes the same way; ordinary output on the main screen never does.
func (t *Terminal) linkJoins(index int, pane linkPane) bool {
	line := t.bufferLine(index)
	if pane.right == 0 && line.wrapped {
		return true
	}
	if !pane.follow || index+1 >= t.bufferLineCount() {
		return false
	}
	next := t.bufferLine(index + 1)
	left, right := pane.left, pane.right
	if right == 0 {
		right = t.cols
	}
	return t.linkPaneEdges(line, left, right) && t.linkPaneEdges(next, left, right) &&
		linkContinues(linkCellRune(line, right-1)) && linkContinues(linkCellRune(next, left)) &&
		!linkRowOpensScheme(next, left, right)
}

// linkRowOpensScheme reports whether columns [left, right) of line begin with
// http:// or https://.
func linkRowOpensScheme(line *line, left, right int) bool {
	var scheme linkScanner
	for column := left; column < right && column < left+len("https://"); column++ {
		value := linkCellRune(line, column)
		if scheme.matched == 0 {
			if value != 'h' && value != 'H' {
				return false
			}
			scheme.matched = 1
			continue
		}
		if !scheme.matchScheme(value) {
			return false
		}
		scheme.matched++
		if scheme.schemeComplete() {
			return true
		}
	}
	return false
}

func (t *Terminal) linkPaneEdges(line *line, left, right int) bool {
	return (left == 0 || linkPaneBorder(linkCellRune(line, left-1))) &&
		(right >= t.cols || linkPaneBorder(linkCellRune(line, right)))
}

// linkCellRune is the character shown at column, the wide character for the
// second cell of one; hidden and empty cells read as a space.
func linkCellRune(line *line, column int) rune {
	if column < 0 || column >= line.cellCount() {
		return ' '
	}
	cell := line.cellAt(column)
	if cell.Attr&WideTail != 0 && column > 0 {
		cell = line.cellAt(column - 1)
	}
	if cell.R == 0 || cell.Attr&Hidden != 0 {
		return ' '
	}
	return cell.R
}

// linkContinues reports whether a cell at a pane's edge may be link text.
func linkContinues(value rune) bool {
	return !linkTerminator(value) && value >= 0x20 && !(value >= 0x7f && value < 0xa0)
}

// linkPaneBorder reports whether value draws a vertical pane border, as tmux
// and Zellij do between side-by-side panes, including the junction where a
// horizontal border between the panes on one side meets it.
func linkPaneBorder(value rune) bool {
	switch value {
	case '│', '┃', '║', '┆', '┇', '┊', '┋', '╎', '╏',
		'├', '┝', '┠', '┣', '┤', '┥', '┨', '┫', '┼', '┿', '╂', '╋',
		'╞', '╟', '╠', '╡', '╢', '╣', '╪', '╫', '╬':
		return true
	default:
		return false
	}
}

// linksAtLimit bounds what one wrapped group may collect before the pointer's
// link when LinksAt scans it. A group of ordinary width holds far fewer.
const linksAtLimit = 16 << 10

// scanLinks runs the scanner over the pane's columns of buffer lines [first,
// last). It reports whether the scan stopped early: the limit was reached, or
// a link covered the position the scanner wants.
func (t *Terminal) scanLinks(scanner *linkScanner, first, last int, pane linkPane) bool {
	if scanner == nil || last <= first || scanner.limit <= 0 && !scanner.hasWant {
		return false
	}
	var explicitID uint32
	var explicitStart, explicitEnd BufferPosition
	finishExplicit := func() bool {
		if explicitID == 0 {
			return false
		}
		target := t.hyperlinkTarget(explicitID)
		explicitID = 0
		if target == "" {
			return false
		}
		link := scanner.clip(Link{Start: explicitStart, End: explicitEnd, Target: target})
		if scanner.accept(link) {
			return true
		}
		return len(scanner.dst) >= scanner.limit
	}
	for lineIndex := first; lineIndex < last; lineIndex++ {
		line := t.bufferLine(lineIndex)
		used := retainedLineUsedCells(line)
		from, right := 0, t.cols
		if pane.right > 0 {
			from, right = pane.left, pane.right
			used = min(used, right)
		}
		mark := 0
		for column := from; column < used; column++ {
			cell := line.cellAt(column)
			if cell.Attr&WideTail != 0 {
				continue
			}
			width := 1
			if cell.Attr&WideHead != 0 {
				width = 2
			}
			value := cell.R
			if value == 0 || value < 0x20 || value >= 0x7f && value < 0xa0 || cell.Attr&Hidden != 0 {
				value = ' '
			}
			start := BufferPosition{Line: lineIndex, Column: column}
			end := BufferPosition{Line: lineIndex, Column: min(column+width, right)}
			hyperlink := line.hyperlinkAt(column)
			if hyperlink != explicitID {
				if finishExplicit() {
					return true
				}
				if hyperlink != 0 {
					if scanner.breakLine() {
						return true
					}
					explicitID = hyperlink
					explicitStart = start
				}
			}
			if explicitID != 0 {
				explicitEnd = end
				continue
			}
			if t.linkDetectionOff {
				continue
			}
			if scanner.write(value, start, end) {
				return true
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) < column {
				mark++
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) == column {
				if scanner.write(line.marks[mark].R, start, end) {
					return true
				}
				mark++
			}
		}
		if !t.linkJoins(lineIndex, pane) {
			if finishExplicit() || scanner.breakLine() {
				return true
			}
		} else if pane.right > 0 && !scanner.active && scanner.matched == 0 {
			// A hard break joins only the link, or the scheme, that runs
			// over it: other text before the break does not touch a scheme
			// after it.
			scanner.breakLine()
		}
	}
	if finishExplicit() {
		return true
	}
	if scanner.finish() {
		return true
	}
	return scanner.finishPath()
}

type linkScanner struct {
	dst   []Link
	limit int
	// want, when set, is the position LinksAt is looking for: the scan stops
	// as soon as a link covers it.
	want    BufferPosition
	hasWant bool
	found   bool
	target  Link
	// left and right are the pane's columns a link crossing rows is clipped
	// to; right zero means the full width.
	left, right int
	// pathCheck, when set, resolves a path-shaped run to the file target to
	// open; nil disables path links.
	pathCheck func(string) (string, bool)

	previous rune
	start    BufferPosition
	scheme   [8]rune
	matched  int
	secure   bool
	active   bool

	text        strings.Builder
	safeBytes   int
	safeEnd     BufferPosition
	parentheses int
	brackets    int
	braces      int

	pathActive     bool
	pathTilde      bool
	pathTildeStart BufferPosition
	pathStart      BufferPosition
	pathBuf        [maxLinkPath]byte
	pathLen        int
	pathSafeLen    int
	pathSafeEnd    BufferPosition
	pathInvalid    bool
}

// maxLinkPath bounds one detected file path; longer runs are prose or data.
const maxLinkPath = 1024

func (s *linkScanner) write(value rune, start, end BufferPosition) bool {
	if s.pathActive {
		if pathRune(value) {
			s.appendPath(value, end)
			s.previous = value
			return false
		}
		if pathGlob(value) {
			s.pathInvalid = true
		}
		if s.finishPath() {
			return true
		}
	} else if s.pathTilde {
		s.pathTilde = false
		if value == '/' {
			s.startPathTilde(end)
			s.previous = value
			return false
		}
	}
	if s.active {
		if linkTerminator(value) {
			if s.finish() {
				return true
			}
			s.previous = value
			return false
		}
		switch value {
		case ')':
			if s.parentheses == 0 {
				if s.finish() {
					return true
				}
				s.previous = value
				return false
			}
			s.parentheses--
		case ']':
			if s.brackets == 0 {
				if s.finish() {
					return true
				}
				s.previous = value
				return false
			}
			s.brackets--
		case '}':
			if s.braces == 0 {
				if s.finish() {
					return true
				}
				s.previous = value
				return false
			}
			s.braces--
		case '(':
			s.parentheses++
		case '[':
			s.brackets++
		case '{':
			s.braces++
		}

		s.text.WriteRune(value)
		if !linkTrailingPunctuation(value) {
			s.safeBytes = s.text.Len()
			s.safeEnd = end
		}
		s.previous = value
		return false
	}

	if s.matched == 0 {
		if s.pathCheck != nil {
			if value == '/' && pathBoundary(s.previous) {
				s.startPath(start, end)
				s.previous = value
				return false
			}
			if value == '~' && pathBoundary(s.previous) {
				s.pathTilde = true
				s.pathTildeStart = start
				s.previous = value
				return false
			}
		}
		if (value == 'h' || value == 'H') && linkSchemeBoundary(s.previous) {
			s.start = start
			s.scheme[0] = value
			s.matched = 1
		}
		s.previous = value
		return false
	}

	if s.matchScheme(value) {
		s.scheme[s.matched] = value
		s.matched++
		if s.schemeComplete() {
			s.active = true
			s.text.Grow(64)
			for index := 0; index < s.matched; index++ {
				s.text.WriteRune(s.scheme[index])
			}
			s.safeBytes = s.text.Len()
			s.safeEnd = end
		}
		s.previous = value
		return false
	}

	s.matched = 0
	s.secure = false
	if (value == 'h' || value == 'H') && linkSchemeBoundary(s.previous) {
		s.start = start
		s.scheme[0] = value
		s.matched = 1
	}
	s.previous = value
	return false
}

func (s *linkScanner) matchScheme(value rune) bool {
	switch s.matched {
	case 1, 2:
		return value == 't' || value == 'T'
	case 3:
		return value == 'p' || value == 'P'
	case 4:
		if value == 's' || value == 'S' {
			s.secure = true
			return true
		}
		return value == ':'
	case 5:
		if s.secure {
			return value == ':'
		}
		return value == '/'
	case 6:
		return value == '/'
	case 7:
		return s.secure && value == '/'
	default:
		return false
	}
}

func (s *linkScanner) schemeComplete() bool {
	return !s.secure && s.matched == 7 || s.secure && s.matched == 8
}

func (s *linkScanner) breakLine() bool {
	stopped := s.finishPath()
	if !stopped {
		stopped = s.finish()
	}
	s.pathTilde = false
	s.previous = 0
	s.matched = 0
	s.secure = false
	return stopped
}

// startPath begins a path candidate that opened with '/'.
func (s *linkScanner) startPath(start, end BufferPosition) {
	s.pathActive = true
	s.pathInvalid = false
	s.pathStart = start
	s.pathLen = 0
	s.pathSafeLen = 0
	s.appendPath('/', end)
	s.pathSafeLen = s.pathLen
	s.pathSafeEnd = end
}

// startPathTilde begins a path candidate that opened with "~/".
func (s *linkScanner) startPathTilde(end BufferPosition) {
	s.pathActive = true
	s.pathInvalid = false
	s.pathStart = s.pathTildeStart
	s.pathLen = 0
	s.pathSafeLen = 0
	s.appendPath('~', end)
	s.appendPath('/', end)
	s.pathSafeLen = s.pathLen
	s.pathSafeEnd = end
}

// appendPath adds value to the path candidate, keeping the end of its
// trailing-punctuation-free prefix.
func (s *linkScanner) appendPath(value rune, end BufferPosition) {
	if s.pathInvalid {
		return
	}
	size := utf8.RuneLen(value)
	if size < 0 || s.pathLen+size > len(s.pathBuf) {
		s.pathInvalid = true
		return
	}
	s.pathLen += utf8.EncodeRune(s.pathBuf[s.pathLen:s.pathLen+size], value)
	if !linkTrailingPunctuation(value) {
		s.pathSafeLen = s.pathLen
		s.pathSafeEnd = end
	}
}

// finishPath hands the candidate to the owner's resolver and records it.
func (s *linkScanner) finishPath() bool {
	if !s.pathActive {
		return false
	}
	stopped := false
	if !s.pathInvalid && s.pathCheck != nil && s.pathSafeLen > 0 {
		if target, ok := s.pathCheck(string(s.pathBuf[:s.pathSafeLen])); ok {
			link := s.clip(Link{Start: s.pathStart, End: s.pathSafeEnd, Target: target})
			if s.accept(link) {
				stopped = true
			} else if len(s.dst) >= s.limit {
				stopped = true
			}
		}
	}
	s.resetPath()
	return stopped
}

func (s *linkScanner) resetPath() {
	s.pathActive = false
	s.pathTilde = false
	s.pathLen = 0
	s.pathSafeLen = 0
	s.pathInvalid = false
	s.pathStart = BufferPosition{}
	s.pathSafeEnd = BufferPosition{}
}

// pathBoundary reports whether previous lets a path start at the next rune.
func pathBoundary(previous rune) bool {
	if previous == 0 {
		return true
	}
	switch previous {
	case '(', '[', '{', '=', ',', ';', '|':
		return true
	}
	return linkTerminator(previous)
}

// pathRune reports whether value may continue a detected file path.
func pathRune(value rune) bool {
	if value < 0x20 || value >= 0x7f && value < 0xa0 {
		return false
	}
	if linkTerminator(value) {
		return false
	}
	switch value {
	case '(', ')', '[', ']', '{', '}', '|', '&', ';', ',', '=', '*', '?', '$':
		return false
	}
	return true
}

// pathGlob reports whether value ends a path candidate that is a pattern
// rather than a name.
func pathGlob(value rune) bool {
	switch value {
	case '*', '?', '$':
		return true
	}
	return false
}

func (s *linkScanner) finish() bool {
	if !s.active {
		s.matched = 0
		s.secure = false
		return false
	}
	text := s.text.String()[:s.safeBytes]
	stopped := false
	if validLinkTarget(text, s.schemeLength()) {
		link := s.clip(Link{Start: s.start, End: s.safeEnd, Target: text})
		if s.accept(link) {
			stopped = true
		} else if len(s.dst) >= s.limit {
			stopped = true
		}
	}
	s.resetCandidate()
	return stopped
}

// linkPositionLess orders two positions in the retained buffer.
func linkPositionLess(left, right BufferPosition) bool {
	return left.Line < right.Line || left.Line == right.Line && left.Column < right.Column
}

// clip confines a link that crosses rows to the scanned pane's columns.
func (s *linkScanner) clip(link Link) Link {
	if s.right > 0 && link.Start.Line != link.End.Line {
		link.Left, link.Right = s.left, s.right
	}
	return link
}

// accept records a link, or stops the scan when it covers the wanted position.
func (s *linkScanner) accept(link Link) bool {
	if s.hasWant && link.Contains(s.want) {
		s.found, s.target = true, link
		return true
	}
	if len(s.dst) < s.limit {
		s.dst = append(s.dst, link)
	}
	return false
}

func (s *linkScanner) schemeLength() int {
	if s.secure {
		return len("https://")
	}
	return len("http://")
}

func (s *linkScanner) resetCandidate() {
	s.matched = 0
	s.secure = false
	s.active = false
	s.text = strings.Builder{}
	s.safeBytes = 0
	s.safeEnd = BufferPosition{}
	s.parentheses = 0
	s.brackets = 0
	s.braces = 0
}

func validLinkTarget(target string, schemeLength int) bool {
	authority := target[schemeLength:]
	if end := indexLinkAuthorityEnd(authority); end >= 0 {
		authority = authority[:end]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	}
	if len(authority) == 0 {
		return false
	}
	if authority[0] == '[' {
		close := strings.IndexByte(authority, ']')
		return close > 1
	}
	if colon := strings.LastIndexByte(authority, ':'); colon >= 0 {
		authority = authority[:colon]
	}
	for _, value := range authority {
		if unicode.IsLetter(value) || unicode.IsNumber(value) {
			return true
		}
	}
	return false
}

func indexLinkAuthorityEnd(authority string) int {
	for index, value := range authority {
		if value == '/' || value == '?' || value == '#' {
			return index
		}
	}
	return -1
}

func linkSchemeBoundary(value rune) bool {
	if value > unicode.MaxASCII {
		return true
	}
	return value == 0 || !isASCIIAlphaNumeric(value) && value != '_' && value != '+' && value != '-' && value != '.'
}

func isASCIIAlphaNumeric(value rune) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

func linkTerminator(value rune) bool {
	if unicode.IsSpace(value) || unicode.IsControl(value) {
		return true
	}
	// Box drawing: pane borders and table rules are never part of a target.
	if value >= 0x2500 && value <= 0x257f {
		return true
	}
	switch value {
	case '<', '>', '"', '\'', '`', '\\',
		'，', '。', '；', '：', '！', '？', '、',
		'（', '）', '［', '］', '｛', '｝', '【', '】', '《', '》', '〈', '〉', '“', '”', '‘', '’':
		return true
	default:
		return false
	}
}

func linkTrailingPunctuation(value rune) bool {
	switch value {
	case '.', ',', ';', ':', '!', '?', '#', '&':
		return true
	default:
		return false
	}
}
