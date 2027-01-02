package capture

import (
	"bytes"
	"strconv"
	"unicode/utf8"

	"motty/internal/term"
)

const maxLineBytes = 64 << 10

type ansiState uint8

const (
	stGround ansiState = iota
	stEsc
	stEscInter
	stCSI
	stOSC
	stOSCEsc
)

type cursorPosition struct {
	row, column int
	fromLF      bool // row counted by line feeds without a known scroll margin
}

// recorder turns raw pty bytes into bounded plain text. It is a byte-wise state
// machine, so the result does not depend on how the input is chunked.
type recorder struct {
	state      ansiState
	params     []byte // CSI parameter bytes (bounded)
	markerRows bool   // only wrapped commands use redrawn rows as marker boundaries
	rowMove    bool   // cursor positioned at a row start, no text written yet

	// Positioning and erasure affect the terminal cursor and the recorded
	// bytes differently. EL 2, for example, clears the line without moving.
	cursorPosition    // zero-based cursor for marker detection
	saved, otherSaved cursorPosition
	alternate         bool
	lastWidth         int // cells occupied by the last printable rune (REP)
	textRow           int // row that owns the pending text in cur
	resumeRow         int // next output row before a jump over one or more rows
	bottom            int // exclusive scroll margin, zero when unspecified
	runeBytes         [utf8.UTFMax]byte
	runeLen           int

	cur      []byte // current line
	col      int    // cursor column within cur
	erased   bool   // a backspace happened on this line
	lineOver bool   // current line exceeded maxLineBytes

	echo        [][]byte // expected echoed lines, consumed from the start
	echoIdx     int
	echoPending []byte
	// rawLine keeps the bytes of the line being written while the wrapper echo
	// is still expected, so the echo can also be recognized after the line
	// editor wrapped or scrolled it (matchEditedEcho).
	rawLine []byte
	rawEsc  int // start of the current escape in the bounded rawLine

	head       []byte
	headCap    int
	tail       []byte
	tailCap    int
	total      int // bytes committed to head/tail combined
	truncated  bool
	retained   []byte
	retainCap  int
	retainLost bool
	// retainWindow keeps the newest output instead of giving up when the cap is
	// exceeded. retained then holds the bytes from retainBase on, and the
	// offsets reported to a reader stay absolute.
	retainWindow bool
	retainBase   int
}

func newRecorder(maxOutput int) *recorder {
	if maxOutput <= 0 {
		maxOutput = 64 << 10
	}
	if maxOutput < 64 {
		maxOutput = 64
	}
	r := &recorder{headCap: maxOutput / 2}
	r.tailCap = maxOutput - r.headCap
	return r
}

func (r *recorder) setEcho(sent []byte) {
	r.echo = r.echo[:0]
	for _, l := range splitEcho(sent) {
		r.echo = append(r.echo, bytes.TrimSpace(l))
	}
	r.echoIdx = 0
	r.echoPending = r.echoPending[:0]
	r.rawLine = r.rawLine[:0]
}

func (r *recorder) write(p []byte) {
	for _, b := range p {
		if b == 0x1b {
			r.rawEsc = len(r.rawLine)
		}
		if r.echoIdx < len(r.echo) && len(r.rawLine) < maxEchoRawLine {
			r.rawLine = append(r.rawLine, b)
		}
		r.step(b)
	}
}

// maxEchoRawLine bounds the raw bytes kept per line for recognizing a redrawn
// echo of a wrapper line.
const maxEchoRawLine = 8 << 10

func (r *recorder) step(b byte) {
	switch r.state {
	case stGround:
		if b != 0x1b {
			r.rowMove = false
		}
		r.ground(b)
	case stEsc:
		if b != '[' {
			r.rowMove = false
			if r.markerRows {
				r.escape(b)
			}
		}
		switch {
		case b == '[':
			r.state = stCSI
			r.params = r.params[:0]
		case b == ']' || b == 'P' || b == 'X' || b == '^' || b == '_':
			r.state = stOSC
		case b >= 0x20 && b <= 0x2f:
			r.state = stEscInter
		case b == 0x1b:
			// stay
		default:
			r.state = stGround
		}
	case stEscInter:
		if b < 0x20 || b > 0x2f {
			r.state = stGround
		}
	case stCSI:
		switch {
		case b >= 0x40 && b <= 0x7e:
			r.csi(b)
			r.state = stGround
		case b == 0x1b:
			r.state = stEsc
		case b == 0x18 || b == 0x1a:
			r.state = stGround
		default:
			if len(r.params) < 16 {
				r.params = append(r.params, b)
			}
		}
	case stOSC:
		switch b {
		case 0x07, 0x18, 0x1a:
			r.state = stGround
		case 0x1b:
			r.state = stOSCEsc
		}
	case stOSCEsc:
		if b == '\\' {
			r.state = stGround
		} else {
			r.state = stEsc
			r.step(b)
		}
	}
}

func (r *recorder) escape(b byte) {
	switch b {
	case '7':
		r.saved = r.cursorPosition
	case '8':
		r.restoreCursor()
	case 'D', 'E':
		r.fromLF = false
		r.down(1)
		if b == 'E' {
			r.column = 0
		}
	case 'M':
		r.fromLF = false
		r.row = max(0, r.row-1)
	case 'c': // RIS
		r.cursorPosition, r.saved, r.otherSaved = cursorPosition{}, cursorPosition{}, cursorPosition{}
		r.alternate, r.bottom, r.resumeRow = false, 0, 0
	}
}

func (r *recorder) csi(final byte) {
	switch final {
	case 's', 'u', 'p', 'h', 'l':
		r.rowMove = false
		if r.markerRows {
			r.cursorMode(final)
		}
	case 'm': // styling does not move the cursor
	case 'K':
		if r.belowMargin() {
			return
		}
		switch string(r.params) {
		case "", "0":
			if r.col < len(r.cur) {
				r.cur = r.cur[:r.col]
			}
		case "2":
			if r.markerRows && r.row != r.textRow {
				r.finishRedrawnRow()
			}
			r.cur = r.cur[:0]
			r.col = 0
		}
	default:
		if r.markerRows {
			r.move(final)
		}
	}
}

// The next frame may change an earlier row without touching the pending
// one. Keep distinct rows in arrival order. Without explicit margins, keep
// the footer fallback only for a jump away and back to the next output row.
func (r *recorder) finishRedrawnRow() {
	resuming := r.resumeRow != 0 && r.row == r.resumeRow
	r.resumeRow = 0
	r.cur = bytes.TrimRight(r.cur, " ")
	if resuming || len(r.cur) == 0 {
		return
	}
	if r.bottom == 0 && r.row > r.textRow+1 {
		r.resumeRow = r.textRow + 1
	}
	// EL 2 clears the new row. Replaying it on the previous row would
	// erase the visible suffix used to recognize a scrolled wrapper.
	r.rawLine = r.rawLine[:r.rawEsc]
	r.commitLine()
}

// Before the first margin, a count of line feeds can exceed the screen
// height. Resume that line inside the new scroll region, keeping any
// pending text on the same row. An explicitly positioned footer stays put.
func (r *recorder) restoreCursor() {
	r.cursorPosition = r.saved
	if r.fromLF && r.belowMargin() {
		if r.textRow == r.row {
			r.textRow = r.bottom - 1
		}
		r.row = r.bottom - 1
		r.fromLF = false
	}
}

// Progress displays save the cursor, write below the scroll margin, then
// restore it before normal command output resumes. Each screen has its own
// saved cursor. Switching screens clears the margins.
func (r *recorder) cursorMode(final byte) {
	p := string(r.params)
	switch {
	case final == 's' && p == "" || final == 'h' && p == "?1048":
		r.saved = r.cursorPosition
	case final == 'u' && p == "" || final == 'l' && p == "?1048":
		r.restoreCursor()
	case final == 'p' && p == "!": // DECSTR
		r.bottom, r.resumeRow, r.saved = 0, 0, cursorPosition{}
	case (final == 'h' || final == 'l') && (p == "?47" || p == "?1047" || p == "?1049"):
		enter := final == 'h'
		if enter == r.alternate {
			return
		}
		if enter && p == "?1049" {
			r.saved = r.cursorPosition
		}
		r.saved, r.otherSaved = r.otherSaved, r.saved
		r.alternate, r.bottom, r.resumeRow = enter, 0, 0
		if !enter && p == "?1049" {
			r.restoreCursor()
		}
	}
}

// Relays can redraw a footer below the session's scroll region after
// every frame. Leave those bytes on screen but out of the command text.
func (r *recorder) belowMargin() bool {
	return r.bottom > 0 && r.row >= r.bottom
}

func (r *recorder) down(n int) {
	if r.row < r.bottom {
		r.row = min(r.row+n, r.bottom-1)
	} else {
		r.row += n
	}
}

// Omitted and zero cursor parameters both mean one.
func cursorParam(p []byte) (int, bool) {
	if len(p) == 0 {
		return 1, true
	}
	n, err := strconv.ParseUint(string(p), 10, 16)
	return max(1, int(n)), err == nil
}

// Only relay row positioning (CUP, HVP, VPA, CUU, CUD) can replace the
// marker's newline. Other moves still affect where that positioning lands.
func (r *recorder) move(final byte) {
	r.rowMove = false
	first, second, _ := bytes.Cut(r.params, []byte{';'})
	n, ok := cursorParam(first)
	if !ok {
		return
	}
	switch final {
	case 'r': // DECSTBM resets the cursor and, without parameters, the margins.
		bottom, _ := strconv.ParseUint(string(second), 10, 16)
		r.bottom = int(bottom)
		r.resumeRow = 0
		r.cursorPosition = cursorPosition{}
		return
	case 'H', 'f':
		col, ok := cursorParam(second)
		if !ok {
			return
		}
		r.row, r.column = n-1, col-1
	case 'd':
		r.row = n - 1
	case 'A':
		r.row = max(0, r.row-n)
	case 'B':
		r.down(n)
	case 'G', '`':
		r.column = n - 1
		return
	case 'C', 'a':
		r.column += n
		return
	case 'D':
		r.column = max(0, r.column-n)
		return
	case 'I':
		r.column = (r.column/8 + n) * 8
		return
	case 'Z':
		r.column = max(0, ((r.column+7)/8-n)*8)
		return
	case 'b':
		r.column += n * r.lastWidth
		return
	case 'E', 'F':
		r.fromLF = false
		if final == 'E' {
			r.down(n)
		} else {
			r.row = max(0, r.row-n)
		}
		r.column = 0
		return
	case 'e':
		r.fromLF = false
		r.row += n
		return
	default:
		return
	}
	r.fromLF = false
	r.rowMove = r.column == 0 && !r.belowMargin()
}

// Count terminal cells independently of cur's byte offsets. A multi-byte
// character may arrive across several reads, including in a footer.
func (r *recorder) advance(b byte) {
	if utf8.RuneStart(b) {
		r.runeLen = 0
	}
	switch {
	case b == '\t':
		r.column += 8 - r.column%8
	case b < utf8.RuneSelf:
		r.column++
		r.lastWidth = 1
	default:
		r.runeBytes[r.runeLen] = b
		r.runeLen++
		if p := r.runeBytes[:r.runeLen]; utf8.FullRune(p) {
			ch, _ := utf8.DecodeRune(p)
			if width := term.Width(ch); width > 0 {
				r.column += width
				r.lastWidth = width
			}
			r.runeLen = 0
		}
	}
}

func (r *recorder) ground(b byte) {
	lineLimit := maxLineBytes
	if r.retainCap > lineLimit && !r.retainLost {
		lineLimit = r.retainCap
	}
	switch {
	case b == 0x1b:
		r.state = stEsc
	case b == '\n':
		r.commitLine()
		r.resumeRow = 0
		r.down(1)
		r.fromLF = r.bottom == 0
	case b == '\r':
		r.column = 0
		// Footer edits move the screen cursor, but the pending text
		// still belongs to the command's row above the margin.
		if !r.belowMargin() {
			r.col = 0
		}
	case b == '\b':
		r.column = max(0, r.column-1)
		if r.belowMargin() {
			return
		}
		if r.col > 0 {
			r.col--
		}
		r.erased = true
	case b == '\t' || b >= 0x20 && b != 0x7f:
		if r.markerRows {
			r.advance(b)
			if r.belowMargin() {
				return
			}
			r.textRow = r.row
		}
		switch {
		case r.col < len(r.cur):
			r.cur[r.col] = b
			r.col++
		case len(r.cur) >= lineLimit:
			r.lineOver = true
			r.truncated = true
		default:
			r.cur = append(r.cur, b)
			r.col++
		}
	}
}

func (r *recorder) commitLine() {
	line := r.cur
	if r.erased {
		line = bytes.TrimRight(line, " ")
	}
	r.emitLine(line, true)
	r.cur = r.cur[:0]
	r.col = 0
	r.erased = false
	r.lineOver = false
}

func (r *recorder) emitLine(line []byte, nl bool) {
	raw := r.rawLine
	r.rawLine = r.rawLine[:0]
	if r.echoIdx < len(r.echo) {
		if len(r.echoPending) == 0 && (matchEchoRedraw(line, r.echo[r.echoIdx]) || matchEditedEcho(raw, line, r.echo[r.echoIdx])) {
			r.echoIdx++
			return
		}
		if len(r.echo) > 1 && (matchEchoRedraw(line, r.echo[len(r.echo)-1]) || matchEditedEcho(raw, line, r.echo[len(r.echo)-1])) {
			r.echoIdx = len(r.echo)
			r.echoPending = nil
			return
		}
		if len(r.echoPending)+len(line)+1 <= 16<<10 {
			r.echoPending = append(r.echoPending, line...)
			if nl {
				r.echoPending = append(r.echoPending, '\n')
			}
			return
		}
		r.echoIdx = len(r.echo)
		r.put(r.echoPending)
		r.echoPending = nil
	}
	r.put(line)
	if nl {
		r.put([]byte{'\n'})
	}
}

// matchEcho reports whether line is the terminal echo of the expected line,
// tolerating a shell continuation prompt ("> ", "cursh> ") in front of it.
func matchEcho(line, exp []byte) bool {
	line = bytes.TrimSpace(line)
	if len(exp) == 0 {
		if len(line) > 12 {
			return false
		}
		for _, c := range line {
			if c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
				return false
			}
		}
		return true
	}
	return bytes.Equal(line, exp) || bytes.HasSuffix(line, exp)
}

// matchEchoRedraw also accepts a line editor's syntax-highlighting redraw,
// which can append a second copy of the line after cursor movements instead of
// overwriting it. The full expected echo must still appear; the unique wrapper
// text keeps output lines from matching by accident.
func matchEchoRedraw(line, exp []byte) bool {
	line, exp = bytes.TrimSpace(line), bytes.TrimSpace(exp)
	return matchEcho(line, exp) || len(exp) >= 8 && bytes.Contains(line, exp)
}

// put appends committed text to the bounded head/tail store.
func (r *recorder) put(b []byte) {
	r.total += len(b)
	if r.retainWindow {
		r.retained = append(r.retained, b...)
		if len(r.retained) > 2*r.retainCap {
			drop := len(r.retained) - r.retainCap
			n := copy(r.retained, r.retained[drop:])
			r.retained = r.retained[:n]
			r.retainBase += drop
		}
	} else if r.retainCap > 0 && !r.retainLost {
		if len(b) > r.retainCap-len(r.retained) {
			r.retained = nil
			r.retainLost = true
		} else {
			r.retained = append(r.retained, b...)
		}
	}
	if len(r.head) < r.headCap {
		n := min(r.headCap-len(r.head), len(b))
		r.head = append(r.head, b[:n]...)
		b = b[n:]
	}
	if len(b) == 0 {
		return
	}
	if len(b) >= r.tailCap {
		r.tail = append(r.tail[:0], b[len(b)-r.tailCap:]...)
		return
	}
	r.tail = append(r.tail, b...)
	if len(r.tail) >= 2*r.tailCap {
		n := copy(r.tail, r.tail[len(r.tail)-r.tailCap:])
		r.tail = r.tail[:n]
	}
}

// finish flushes the unterminated current line (used when the command is done).
func (r *recorder) finish() {
	if len(r.cur) > 0 {
		line := r.cur
		if r.erased {
			line = bytes.TrimRight(line, " ")
		}
		r.emitLine(line, false)
		r.cur = r.cur[:0]
		r.col = 0
	}
	if len(r.echoPending) > 0 {
		r.put(r.echoPending)
		r.echoPending = nil
	}
}

// dropPendingLine removes the current unfinished line when it is prompt. A
// device leaves its prompt as the last, unterminated line, and that line is the
// signal the command has returned rather than part of its output.
func (r *recorder) dropPendingLine(prompt string) {
	if prompt == "" || !bytes.Equal(bytes.TrimRight(r.cur, " "), []byte(prompt)) {
		return
	}
	r.cur = r.cur[:0]
	r.col = 0
	r.erased = false
	r.lineOver = false
	r.rawLine = r.rawLine[:0]
}

// snapshot builds the output text without mutating the recorder.
func (r *recorder) snapshot(final bool) (string, bool) {
	head, tail, total := r.head, r.tail, r.total
	if len(tail) > r.tailCap {
		tail = tail[len(tail)-r.tailCap:]
	}
	var pend []byte
	if !final && len(r.cur) > 0 && r.echoIdx >= len(r.echo) {
		pend = r.cur
	}
	omitted := total - len(head) - len(tail)
	var out []byte
	out = append(out, head...)
	if omitted > 0 {
		out = append(out, "\n[... "...)
		out = strconv.AppendInt(out, int64(omitted), 10)
		out = append(out, " bytes omitted ...]\n"...)
	}
	out = append(out, tail...)
	out = append(out, pend...)
	out = bytes.TrimSuffix(out, []byte{'\n'})
	return string(out), omitted > 0 || r.truncated
}
