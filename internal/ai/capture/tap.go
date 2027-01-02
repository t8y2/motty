package capture

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Result is what a Tap learned about the command so far.
type Result struct {
	// Output is the ANSI-stripped plain text the command printed, bounded to the
	// tap's maxOutput (head and tail kept, the middle replaced by an
	// "[... N bytes omitted ...]" marker).
	Output     string
	Truncated  bool
	Retained   string
	RetainLost bool
	// ExitCode is the command's status, -1 while the command is still running,
	// and also -1 once a device console has returned to its prompt, which has no
	// exit status.
	ExitCode int
	Done     bool
}

// Tap watches raw pty output for the marker printed by [Wrap]'s command.
// A Tap is not safe for concurrent use.
type Tap struct {
	token []byte // marker prefix + nonce
	plain bool   // a device console: no marker line to find

	hold    []byte // bytes withheld because they might start the marker
	buf     []byte
	out     []byte
	rec     *recorder
	done    bool
	aborted bool
	code    int

	// The wrapper's echo is hidden from the terminal: the user sees the
	// logical command once instead. All raw bytes stay in hidden so a mismatch
	// can fall back to showing exactly what the shell sent.
	displayOn   bool
	displayCmd  []byte
	echoLines   [][]byte
	echoIndex   int
	echoScan    int
	echoLead    int
	echoLeadEnd int
	echoDone    bool
	hidden      []byte
}

// NewTap returns a Tap for one command wrapped with the same nonce. maxOutput
// bounds the recorded output text (default 64 KiB when <= 0).
func NewTap(nonce string, maxOutput int) *Tap {
	tok := markerPrefix + cleanNonce(nonce)
	rec := newRecorder(maxOutput)
	rec.markerRows = true
	return &Tap{
		token: []byte(tok),
		rec:   rec,
		code:  -1,
	}
}

// NewStreamTap returns a Tap for output that arrives without a pty and without
// a completion marker: every byte is recorded and passed through unchanged, and
// the caller calls [Tap.FinishConsole] when the command ends.
func NewStreamTap(maxOutput int) *Tap {
	return &Tap{rec: newRecorder(maxOutput), code: -1, plain: true}
}

// NewConsoleTap returns a Tap for a command typed into a device console. There
// is no completion marker to look for: the caller watches the device's prompt
// and calls [Tap.FinishConsole] when it returns. Every byte passes through to the
// terminal unchanged.
func NewConsoleTap(maxOutput int) *Tap {
	return NewStreamTap(maxOutput)
}

// Retain keeps up to maxBytes of normalized output for later paging. The
// existing bounded head/tail preview is unchanged. A single overlong line
// cannot be reconstructed by the recorder and is reported as lost.
func (t *Tap) Retain(maxBytes int) {
	t.rec.retainCap = maxBytes
}

// RetainWindow keeps the newest output of a long-running command for paging by
// absolute offset. Between maxBytes and twice that much is held; older bytes are
// dropped and Page reports where the held output begins. Unlike Retain it never
// gives up, and it does not feed Result.Retained.
func (t *Tap) RetainWindow(maxBytes int) {
	t.rec.retainCap = maxBytes
	t.rec.retainWindow = true
}

// Page is one slice of the output kept by RetainWindow. Offsets count bytes of
// the normalized text since the command started.
type Page struct {
	Data string
	// Start is where Data begins. It is later than the requested offset when
	// older output was dropped or the offset fell inside a UTF-8 character.
	Start int
	// Next is the offset to ask for next.
	Next int
	// Total is the end of everything committed so far. A line still being
	// written is not part of it until its newline arrives or the command ends.
	Total int
	// Pending is that unfinished line. It is not counted in Next or Total and
	// will be in Data once complete. The tap also holds back the last newline of
	// each chunk, since it may be the one before the completion marker, so a line
	// the command just finished shows up here first.
	Pending string
}

const maxPending = 4 << 10

// Page returns up to maxBytes of retained output from offset, ending on a
// UTF-8 character boundary. An offset past Total yields an empty page at Total.
func (t *Tap) Page(offset, maxBytes int) Page {
	r := t.rec
	base, held := r.retainBase, r.retained
	total := base + len(held)
	var pending string
	if r.echoIdx >= len(r.echo) && len(r.cur) > 0 && !t.done && !t.aborted {
		pending = strings.ToValidUTF8(string(r.cur[:min(len(r.cur), maxPending)]), "�")
	}
	start := max(offset, base)
	if start >= total {
		return Page{Start: total, Next: total, Total: total, Pending: pending}
	}
	for start < total && !utf8.RuneStart(held[start-base]) {
		start++
	}
	end := min(total, start+maxBytes)
	for end < total && end > start && !utf8.RuneStart(held[end-base]) {
		end--
	}
	return Page{Data: strings.ToValidUTF8(string(held[start-base:end-base]), "�"), Start: start, Next: end, Total: total, Pending: pending}
}

// SetEcho tells the tap the exact bytes that were typed (the result of Wrap),
// so that their terminal echo at the start of the output is left out of
// Result.Output. It is best effort: the first echoed line that does not match
// stops the matching.
func (t *Tap) SetEcho(sent []byte) {
	t.rec.setEcho(sent)
	t.echoLines = t.echoLines[:0]
	for _, line := range splitEcho(sent) {
		t.echoLines = append(t.echoLines, bytes.TrimSpace(line))
	}
}

// SetDisplay hides the wrapper's terminal echo and shows command instead, as
// the terminal's visible command line. It is best effort: if the shell echoes
// something the wrapper did not predict (a wrapped line, a coloured prompt),
// the raw bytes are shown unchanged rather than guessing. SetEcho must be
// called first. The capture recorder still receives the raw echo, so its echo
// matching and output result are unchanged.
func (t *Tap) SetDisplay(command string) {
	t.displayCmd = append(t.displayCmd[:0], command...)
	t.displayOn = len(t.echoLines) > 0
	t.echoIndex = 0
	t.echoScan = 0
	t.echoLead = 0
	t.echoLeadEnd = 0
	t.echoDone = false
	t.hidden = t.hidden[:0]
}

// Feed takes the next chunk of raw pty output. It returns the bytes that should
// still be shown to the user and whether the command has completed. The marker
// line, including the newline that precedes it, is removed; at most the minimal
// suffix that could still become the marker is held back until the next call.
// The returned slice is valid only until the next call of Feed or Abort.
// After completion or Abort everything passes through unchanged.
func (t *Tap) Feed(p []byte) (display []byte, done bool) {
	display, after, done := t.FeedCommand(p)
	t.out = append(display, after...)
	return t.out, done
}

// FeedCommand separates display bytes belonging to the command from the raw
// suffix after its marker. The suffix may alias p and is not part of the capture.
func (t *Tap) FeedCommand(p []byte) (display, after []byte, done bool) {
	t.out = t.out[:0]
	if t.plain {
		if !t.done && !t.aborted {
			t.rec.write(p)
		}
		t.out = append(t.out, p...)
		return t.out, nil, t.done
	}
	if t.done || t.aborted {
		return t.out, p, t.done
	}
	buf := p
	if len(t.hold) > 0 {
		t.buf = append(append(t.buf[:0], t.hold...), p...)
		buf = t.buf
		t.hold = t.hold[:0]
	}
	for len(buf) > 0 {
		i := t.markerIndex(buf)
		start := i
		if i > 0 && buf[i-1] == '\n' {
			start--
			if start > 0 && buf[start-1] == '\r' {
				start--
			}
		} else if i == len(buf) && buf[i-1] == '\r' {
			start-- // a CRLF split across reads
		}
		t.emit(buf[:start])
		// A terminal relay may position the cursor on the marker row
		// instead of forwarding the newline. Keep the move on screen.
		j := min(i+len(t.token), len(buf))
		if start == i && !t.rec.rowMove {
			t.emit(buf[i:j]) // inline text, not a marker
			buf = buf[j:]
			continue
		}
		code, end, st := parseTail(buf, j)
		switch st {
		case tailMore:
			t.hold = append(t.hold[:0], buf[start:]...)
			return t.out, nil, false
		case tailNo:
			t.emit(buf[start:j])
			buf = buf[j:]
		default:
			t.out = append(t.out, t.flushDisplay()...)
			t.rec.finish()
			t.done = true
			t.code = code
			return t.out, buf[end:], true
		}
	}
	return t.out, nil, false
}

// FinishConsole ends a console capture when the device's prompt is back. The
// prompt itself is still the recorder's unfinished line, so it is removed from
// the captured output before the line is committed. There is no exit status on
// a console, so code is normally -1.
func (t *Tap) FinishConsole(prompt string, code int) {
	if !t.plain || t.done || t.aborted {
		return
	}
	t.rec.dropPendingLine(prompt)
	t.rec.finish()
	t.done = true
	t.code = code
}

func (t *Tap) emit(b []byte) {
	if len(b) == 0 {
		return
	}
	t.rec.write(b)
	t.display(b)
}

// display appends b to the terminal's output, replacing the wrapper's echo with
// the logical command once all of that echo has been seen.
func (t *Tap) display(b []byte) {
	if !t.displayOn || t.echoDone {
		t.out = append(t.out, b...)
		return
	}
	t.hidden = append(t.hidden, b...)
	for !t.echoDone {
		rest := t.hidden[t.echoScan:]
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			return
		}
		line := terminalLine(rest[:i])
		if t.echoIndex >= len(t.echoLines) || !t.matchesEchoLine(rest[:i], line) {
			// A prompt redraw can be printed before the wrapper echo. It is not
			// part of the wrapper, so show it and keep looking for the first echo
			// line instead of flushing the whole raw wrapper.
			if t.echoIndex == 0 && !t.echoDone && t.echoLead < 16 {
				t.echoLead++
				t.out = append(t.out, rest[:i+1]...)
				t.echoScan += i + 1
				t.echoLeadEnd = t.echoScan
				continue
			}
			t.out = append(t.out, t.flushDisplay()...)
			return
		}
		t.echoIndex++
		t.echoScan += i + 1
		if t.echoIndex == len(t.echoLines) {
			t.echoDone = true
			command := bytes.TrimRight(t.displayCmd, "\r\n")
			if len(command) == 0 {
				command = []byte(":")
			}
			// A bare line feed keeps the column, so every line of a multi-line
			// command would start where the one above it ended.
			for line := range bytes.SplitSeq(command, []byte{'\n'}) {
				t.out = append(t.out, line...)
				t.out = append(t.out, '\r', '\n')
			}
			t.out = append(t.out, t.hidden[t.echoScan:]...)
			t.hidden = t.hidden[:0]
			t.echoScan = 0
			return
		}
	}
}

// terminalLine returns the plain text a terminal line shows once the escape
// sequences, backspaces and carriage-return redraws a line editor emits are
// applied. It runs the recorder's normalizer, so display matching sees the text
// a person sees rather than the raw pty bytes.
func terminalLine(raw []byte) []byte {
	var r recorder
	r.write(raw)
	return r.cur
}

// visibleLine returns the text a terminal row shows after the line editor's
// redraws are applied as the terminal applies them: carriage returns, cursor
// moves and erases move or cut the text the way they do on screen. That is the
// visible window a line editor leaves behind after scrolling a long line
// sideways, which terminalLine's single-row recorder view cannot show.
func visibleLine(raw []byte) []byte {
	line := make([]byte, 0, len(raw))
	col, state := 0, stGround
	var params []byte
	write := func(b byte) {
		for col > len(line) {
			line = append(line, ' ')
		}
		if col < len(line) {
			line[col] = b
		} else {
			line = append(line, b)
		}
		col++
	}
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		switch state {
		case stGround:
			switch {
			case b == 0x1b:
				state = stEsc
			case b == '\r':
				col = 0
			case b == '\b':
				if col > 0 {
					col--
				}
			case b == '\t' || b >= 0x20 && b != 0x7f:
				write(b)
			}
		case stEsc:
			switch {
			case b == '[':
				state, params = stCSI, params[:0]
			case b == ']' || b == 'P' || b == 'X' || b == '^' || b == '_':
				state = stOSC
			case b >= 0x20 && b <= 0x2f:
				state = stEscInter
			case b == 0x1b:
				// stay
			default:
				state = stGround
			}
		case stEscInter:
			if b < 0x20 || b > 0x2f {
				state = stGround
			}
		case stCSI:
			switch {
			case b >= 0x40 && b <= 0x7e:
				line, col = displayCSI(line, col, params, b)
				state = stGround
			case b == 0x1b:
				state = stEsc
			case b == 0x18 || b == 0x1a:
				state = stGround
			case len(params) < 16:
				params = append(params, b)
			}
		case stOSC:
			switch b {
			case 0x07, 0x18, 0x1a:
				state = stGround
			case 0x1b:
				state = stOSCEsc
			}
		case stOSCEsc:
			if b == '\\' {
				state = stGround
			} else {
				state = stEsc
				i--
			}
		}
	}
	return line
}

// displayCSI applies the cursor and erase sequences a line editor uses to
// redraw its row; any other sequence leaves the row as it was.
func displayCSI(line []byte, col int, params []byte, final byte) ([]byte, int) {
	n := 0
	for _, c := range params {
		if c < '0' || c > '9' {
			return line, col
		}
		n = min(n*10+int(c-'0'), maxLineBytes)
	}
	switch final {
	case 'K':
		// Erase in line: default 0 cuts from the cursor to the end; 2 clears the row.
		switch string(params) {
		case "", "0":
			line = line[:min(col, len(line))]
		case "2":
			line, col = line[:0], 0
		}
	case 'J':
		// Erase in display: default 0 cuts from the cursor to the end of the
		// screen, which for this row is the rest of the line; 2 clears it.
		switch string(params) {
		case "", "0":
			line = line[:min(col, len(line))]
		case "2":
			line, col = line[:0], 0
		}
	case 'C':
		n = max(n, 1)
		col = min(col+n, len(line))
	case 'D':
		n = max(n, 1)
		col = max(col-n, 0)
	}
	return line, col
}

// matchesEchoLine reports whether the raw echo line, shown as line, is the
// wrapper line the display filter is waiting for.
func (t *Tap) matchesEchoLine(raw, line []byte) bool {
	exp := t.echoLines[t.echoIndex]
	if matchDisplayEcho(line, exp, t.echoIndex > 0) {
		return true
	}
	return matchEditedEcho(raw, line, exp)
}

// matchEditedEcho is shared by the display filter and output recorder.
// At the right margin zsh writes a space to force a soft wrap, returns to
// column zero and clears the new row. Replay redraws within each row before
// joining them. Even an empty last row is safe when the full echo matches.
func matchEditedEcho(raw, line, exp []byte) bool {
	wrap := []byte(" \r\x1b[K")
	if len(exp) > 0 && bytes.Contains(raw, wrap) {
		joined := make([]byte, 0, len(raw))
		for row := range bytes.SplitSeq(raw, wrap) {
			joined = append(joined, visibleLine(row)...)
		}
		if matchEcho(joined, exp) {
			return true
		}
	}
	return matchScrolledEcho(raw, bytes.TrimSpace(line), exp) ||
		matchScrolledEcho(raw, bytes.TrimSpace(visibleLine(raw)), exp)
}

// matchScrolledEcho reports whether a line editor redrew the echoed line exp
// scrolled sideways, as zsh's single-line editor does when the wrapper line is
// wider than the terminal: it keeps the line on one row, scrolls it to keep the
// end in view and marks hidden text on the left with '<'. The visible row is
// then a suffix of exp, not the whole line. A '<' (or '>') marker identifies
// such a window; an unmarked suffix is accepted only when the raw bytes still
// carry the echoed line's opening text, because a shell that echoes nothing
// must not have its first output line taken for the wrapper.
func matchScrolledEcho(raw, line, exp []byte) bool {
	if len(exp) < minScrolledEcho {
		return false
	}
	window := line
	marked := len(window) > 0 && (window[0] == '<' || window[0] == '>')
	if marked {
		window = bytes.TrimSpace(window[1:])
	}
	if len(window) < minScrolledEcho || !bytes.HasSuffix(exp, window) {
		return false
	}
	return marked || echoStarted(raw, exp)
}

// echoStarted reports whether raw carries the opening text of the echoed line
// once its escape sequences and redraws are set aside. The opening is long
// enough that ordinary output cannot contain it by accident.
func echoStarted(raw, exp []byte) bool {
	const probe = 24
	want := exp[:min(len(exp), probe)]
	if len(want) < minScrolledEcho {
		return false
	}
	plain := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		switch {
		case b == 0x1b && i+1 < len(raw) && raw[i+1] == '[':
			for i += 2; i < len(raw); i++ {
				if raw[i] >= 0x40 && raw[i] <= 0x7e {
					break
				}
			}
		case b == 0x1b && i+1 < len(raw) && raw[i+1] == ']':
			for i += 2; i < len(raw); i++ {
				if raw[i] == 0x07 || raw[i] == 0x1b {
					break
				}
			}
			if i < len(raw) && raw[i] == 0x1b {
				i++
			}
		case b == 0x1b:
			i++
		case b >= 0x20 && b != 0x7f:
			plain = append(plain, b)
		}
	}
	return bytes.Contains(plain, want)
}

// minScrolledEcho is the shortest visible tail of an echoed line that still
// identifies it. zsh's line editor scrolls a line wider than the terminal and
// redraws only this tail, so an exact match is impossible there.
const minScrolledEcho = 8

// matchDisplayEcho reports whether the normalized terminal line is the echo of
// exp. Besides the recorder's prompt-tolerant match, a continuation line may be
// a proper suffix of exp: zsh's line editor scrolls a line wider than the
// terminal and redraws only that tail. The opening wrapper line is matched
// exactly, so a shell that echoes nothing cannot lose its first output line.
func matchDisplayEcho(line, exp []byte, continuation bool) bool {
	line = bytes.TrimSpace(line)
	if matchEcho(line, exp) {
		return true
	}
	if len(exp) >= 8 && bytes.Contains(line, exp) {
		return true
	}
	return continuation && len(line) >= minScrolledEcho && bytes.HasSuffix(exp, line)
}

// flushDisplay returns everything still held for the display filter unchanged.
// The terminal then looks exactly as it did before SetDisplay; the AI card
// remains the place where the command is summarized.
func (t *Tap) flushDisplay() []byte {
	if t.echoDone {
		return nil
	}
	t.echoDone = true
	out := append([]byte(nil), t.hidden[t.echoLeadEnd:]...)
	t.hidden = t.hidden[:0]
	t.echoScan = 0
	return out
}

// markerIndex finds the token or a partial token at the end of a read.
// The empty suffix also counts: the read may end just before the token.
func (t *Tap) markerIndex(p []byte) int {
	if i := bytes.Index(p, t.token); i >= 0 {
		return i
	}
	for i := max(0, len(p)-len(t.token)+1); i < len(p); i++ {
		if p[i] == t.token[0] && bytes.HasPrefix(t.token, p[i:]) {
			return i
		}
	}
	return len(p)
}

type tailState uint8

const (
	tailMore tailState = iota // need more input
	tailNo                    // not a marker
	tailOK
)

const maxCodeDigits = 12

// parseTail parses "<digits>(\r)?\n" starting at rest[j:]. end is the index
// after the consumed marker line.
func parseTail(rest []byte, j int) (code, end int, st tailState) {
	k := j
	for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
		k++
	}
	nd := k - j
	if nd > maxCodeDigits {
		return 0, 0, tailNo
	}
	if k == len(rest) {
		return 0, 0, tailMore
	}
	if nd == 0 {
		return 0, 0, tailNo
	}
	n, _ := strconv.Atoi(string(rest[j:k]))
	switch rest[k] {
	case '\r':
		if k+1 == len(rest) {
			return 0, 0, tailMore
		}
		if rest[k+1] == '\n' {
			return n, k + 2, tailOK
		}
		return n, k + 1, tailOK
	case '\n':
		return n, k + 1, tailOK
	}
	return n, k, tailOK
}

// Abort stops the capture (for instance after a timeout). Held-back bytes are
// returned so that the caller can still display them; afterwards every Feed
// passes through unchanged and nothing more is recorded.
func (t *Tap) Abort() (display []byte) {
	if t.done || t.aborted {
		return nil
	}
	t.aborted = true
	held := t.hold
	display = append(t.flushDisplay(), held...)
	t.hold = t.hold[:0]
	t.rec.write(held) // hidden bytes were recorded when emitted
	t.rec.finish()
	return display
}

// Result reports the output captured so far and, once done, the exit status.
func (t *Tap) Result() Result {
	out, trunc := t.rec.snapshot(t.done)
	result := Result{Output: out, Truncated: trunc, ExitCode: t.code, Done: t.done}
	if t.rec.retainCap > 0 {
		result.RetainLost = t.rec.retainLost || t.rec.truncated || !t.done
		if !result.RetainLost {
			result.Retained = string(bytes.TrimSuffix(t.rec.retained, []byte{'\n'}))
		}
	}
	return result
}
