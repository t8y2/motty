package workbench

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"motty/internal/term"
	"motty/internal/termoutput"
)

// Manual and automatic logs consume the same decoded terminal stream, from
// the moment logging starts. They share the Stop action. Saving a screen
// snapshot and recording a replay have separate lifetimes and formats.

// outputLogStripper turns a stream of terminal output into the text it leaves
// on the screen: printable characters (the bytes arrive already decoded to
// UTF-8), tabs and newlines are kept; escape sequences and the other C0
// controls are dropped. Carriage returns are normalized as a cell-indexed line
// buffer matching the terminal's column widths (via term.Width): leading or
// redundant CRs are dropped, CR+LF collapses to a single CRLF, a CR followed
// by printable text overwrites in place from column zero (O(1) per rune,
// preserving untouched suffixes and repairing split wide characters), and
// CSI K (0, 1, 2) erases matching cells. It is a streaming state machine, so
// sequences and line endings that straddle chunk boundaries behave identically
// to a single write. A final byte that ends no sequence is dropped with it,
// the way the emulator would.
//
// outputLogMaxLine caps the buffered cell count so an unbounded single-line
// stream cannot grow memory without limit.
const outputLogMaxLine = 64 << 10

type logCellKind uint8

const (
	logCellNormal logCellKind = iota
	logCellWideHead
	logCellWideTail
	logCellTabHead
	logCellTabTail
)

type logCell struct {
	r    rune
	kind logCellKind
}

type outputLogStripper struct {
	state          uint8
	afterCR        bool // resumeLine saw a trailing '\r' already written to disk
	pendingCR      bool // saw '\r' on the current line; wait for '\n', erase, or overwrite
	lineOverflow   bool // prefix of the current line was already written to dst
	csiInvalid     bool // CSI had a private prefix, intermediate, or multiple params
	csiParam       int  // saturating first CSI parameter for EL (CSI Ps K)
	cursor         int
	cells          []logCell
	combining      map[int][]rune // optional zero-width marks attached to a cell index
	combiningCount int
	lineStamp      []byte
	utf8Len        uint8
	utf8Buf        [utf8.UTFMax]byte
}

const (
	logGround = iota
	logEscape // after ESC, before the sequence type is known
	logCSI    // after ESC [, in parameters and intermediates
	logString // inside OSC/DCS/SOS/PM/APC, waiting for BEL or ST
	logStringESC
)

func (strip *outputLogStripper) clearLine() {
	strip.cells = strip.cells[:0]
	strip.combining = nil
	strip.combiningCount = 0
	strip.lineStamp = strip.lineStamp[:0]
	strip.cursor = 0
	strip.pendingCR = false
	strip.lineOverflow = false
	strip.utf8Len = 0
}

func (strip *outputLogStripper) flushLine(dst []byte) []byte {
	dst = append(dst, strip.lineStamp...)
	for i, c := range strip.cells {
		if c.kind == logCellWideTail || c.kind == logCellTabTail {
			continue
		}
		if c.r == 0 {
			dst = append(dst, ' ')
		} else {
			dst = utf8.AppendRune(dst, c.r)
		}
		if strip.combining != nil {
			for _, m := range strip.combining[i] {
				dst = utf8.AppendRune(dst, m)
			}
		}
	}
	strip.cells = strip.cells[:0]
	strip.combining = nil
	strip.combiningCount = 0
	strip.lineStamp = strip.lineStamp[:0]
	strip.cursor = 0
	return dst
}

func (strip *outputLogStripper) clearCombining(idx int) {
	if strip.combining == nil {
		return
	}
	if n := len(strip.combining[idx]); n > 0 {
		strip.combiningCount -= n
		delete(strip.combining, idx)
	}
}

// expandTab converts a tab span overlapping [from, to) into plain spaces so
// partial overwrites and erases preserve column alignment without keeping a
// literal tab character whose width no longer matches the cells.
func (strip *outputLogStripper) expandTabAt(x int) {
	if x < 0 || x >= len(strip.cells) {
		return
	}
	k := strip.cells[x].kind
	if k != logCellTabHead && k != logCellTabTail {
		return
	}
	start := x
	for start > 0 && strip.cells[start].kind == logCellTabTail {
		start--
	}
	end := start + 1
	for end < len(strip.cells) && strip.cells[end].kind == logCellTabTail {
		end++
	}
	for i := start; i < end; i++ {
		strip.cells[i] = logCell{r: ' '}
		strip.clearCombining(i)
	}
}

// repairWide blanks an orphaned half of a double-width character, matching
// internal/term.Terminal.repairWide.
func (strip *outputLogStripper) repairWide(x int) {
	if x < 0 || x >= len(strip.cells) {
		return
	}
	switch strip.cells[x].kind {
	case logCellWideTail:
		if x == 0 || strip.cells[x-1].kind != logCellWideHead {
			strip.cells[x] = logCell{r: ' '}
			strip.clearCombining(x)
		}
	case logCellWideHead:
		if x+1 >= len(strip.cells) || strip.cells[x+1].kind != logCellWideTail {
			strip.cells[x] = logCell{r: ' '}
			strip.clearCombining(x)
		}
	}
}

func (strip *outputLogStripper) advanceTab(dst []byte, timestamp []byte) []byte {
	if strip.lineOverflow {
		return append(dst, '\t')
	}
	if len(strip.cells) == 0 && len(timestamp) != 0 {
		strip.lineStamp = append(strip.lineStamp[:0], timestamp...)
	}
	next := ((strip.cursor / 8) + 1) * 8
	if next > outputLogMaxLine {
		dst = strip.flushLine(dst)
		strip.lineOverflow = true
		return append(dst, '\t')
	}
	if strip.cursor >= len(strip.cells) {
		for len(strip.cells) < strip.cursor {
			strip.cells = append(strip.cells, logCell{r: ' '})
		}
		strip.cells = append(strip.cells, logCell{r: '\t', kind: logCellTabHead})
		for len(strip.cells) < next {
			strip.cells = append(strip.cells, logCell{kind: logCellTabTail})
		}
	}
	strip.cursor = next
	return dst
}

func (strip *outputLogStripper) writeRune(dst []byte, r rune, timestamp []byte) []byte {
	width := term.Width(r)
	if width == 0 {
		if strip.lineOverflow {
			return utf8.AppendRune(dst, r)
		}
		if strip.cursor > 0 && strip.cursor <= len(strip.cells) && strip.combiningCount < outputLogMaxLine {
			idx := strip.cursor - 1
			if strip.cells[idx].kind == logCellWideTail && idx > 0 {
				idx--
			}
			if strip.combining == nil {
				strip.combining = make(map[int][]rune)
			}
			if len(strip.combining[idx]) < 8 {
				strip.combining[idx] = append(strip.combining[idx], r)
				strip.combiningCount++
			}
		}
		return dst
	}
	if strip.lineOverflow {
		return utf8.AppendRune(dst, r)
	}
	if width < 1 {
		width = 1
	}
	if len(strip.cells) == 0 && len(timestamp) != 0 {
		strip.lineStamp = append(strip.lineStamp[:0], timestamp...)
	}
	if strip.cursor+width > outputLogMaxLine {
		dst = strip.flushLine(dst)
		strip.lineOverflow = true
		return utf8.AppendRune(dst, r)
	}
	for len(strip.cells) < strip.cursor+width {
		strip.cells = append(strip.cells, logCell{r: ' '})
	}
	for i := strip.cursor; i < strip.cursor+width; i++ {
		strip.expandTabAt(i)
	}
	if width == 2 {
		strip.cells[strip.cursor] = logCell{r: r, kind: logCellWideHead}
		strip.cells[strip.cursor+1] = logCell{kind: logCellWideTail}
		strip.clearCombining(strip.cursor)
		strip.clearCombining(strip.cursor + 1)
		strip.repairWide(strip.cursor - 1)
		strip.repairWide(strip.cursor + 2)
		strip.cursor += 2
		return dst
	}
	strip.cells[strip.cursor] = logCell{r: r, kind: logCellNormal}
	strip.clearCombining(strip.cursor)
	strip.repairWide(strip.cursor - 1)
	strip.repairWide(strip.cursor + 1)
	strip.cursor++
	return dst
}

func (strip *outputLogStripper) flushUTF8Into(dst []byte, timestamp []byte) []byte {
	if strip.utf8Len == 0 {
		return dst
	}
	for strip.utf8Len > 0 {
		r, size := utf8.DecodeRune(strip.utf8Buf[:strip.utf8Len])
		if size <= 0 {
			size = 1
		}
		dst = strip.writeRune(dst, r, timestamp)
		remaining := int(strip.utf8Len) - size
		copy(strip.utf8Buf[:remaining], strip.utf8Buf[size:strip.utf8Len])
		strip.utf8Len = uint8(remaining)
	}
	return dst
}

func (strip *outputLogStripper) eraseLine(dst []byte, mode int, timestamp []byte) []byte {
	if strip.lineOverflow {
		return dst
	}
	dst = strip.flushUTF8Into(dst, timestamp)
	if strip.pendingCR {
		strip.cursor = 0
		strip.pendingCR = false
	}
	switch mode {
	case 0:
		if strip.cursor < len(strip.cells) {
			strip.expandTabAt(strip.cursor)
			for i := strip.cursor; i < len(strip.cells); i++ {
				strip.clearCombining(i)
			}
			strip.cells = strip.cells[:strip.cursor]
			strip.repairWide(strip.cursor - 1)
		}
	case 1:
		end := min(strip.cursor+1, len(strip.cells))
		if end > 0 {
			strip.expandTabAt(end - 1)
		}
		for i := 0; i < end; i++ {
			strip.cells[i] = logCell{r: ' '}
			strip.clearCombining(i)
		}
		strip.repairWide(end)
	case 2:
		strip.cells = strip.cells[:0]
		strip.combining = nil
		strip.combiningCount = 0
	default:
		return dst
	}
	if len(strip.cells) == 0 {
		strip.lineStamp = strip.lineStamp[:0]
	}
	return dst
}

func (strip *outputLogStripper) ground(dst []byte, b byte, timestamp []byte) []byte {
	switch b {
	case '\r':
		dst = strip.flushUTF8Into(dst, timestamp)
		if !strip.afterCR {
			strip.pendingCR = true
		}
	case '\n':
		dst = strip.flushUTF8Into(dst, timestamp)
		if strip.afterCR {
			strip.afterCR = false
			return append(dst, '\n')
		}
		if !strip.lineOverflow {
			if len(strip.cells) == 0 {
				dst = append(dst, timestamp...)
			} else {
				dst = strip.flushLine(dst)
			}
		}
		if strip.pendingCR {
			dst = append(dst, "\r\n"...)
		} else {
			dst = append(dst, '\n')
		}
		strip.clearLine()
	default:
		if strip.afterCR {
			// Complete the trailing CR already on disk before buffering the next line.
			dst = append(dst, '\n')
			strip.afterCR = false
		}
		if strip.pendingCR {
			if strip.lineOverflow {
				// Earlier bytes of this oversized or resumed line are already
				// emitted; end that segment cleanly rather than writing a bare CR.
				dst = append(dst, "\r\n"...)
				strip.clearLine()
			} else {
				strip.cursor = 0
				strip.pendingCR = false
				if len(timestamp) != 0 {
					strip.lineStamp = append(strip.lineStamp[:0], timestamp...)
				}
			}
		}
		if strip.lineOverflow {
			return append(dst, b)
		}
		if b == '\t' && strip.utf8Len == 0 {
			return strip.advanceTab(dst, timestamp)
		}
		if b < utf8.RuneSelf && strip.utf8Len == 0 {
			return strip.writeRune(dst, rune(b), timestamp)
		}
		strip.utf8Buf[strip.utf8Len] = b
		strip.utf8Len++
		if strip.utf8Len == utf8.UTFMax || utf8.FullRune(strip.utf8Buf[:strip.utf8Len]) {
			return strip.flushUTF8Into(dst, timestamp)
		}
	}
	return dst
}

// finish emits any incomplete line buffered when logging stops, dropping a
// trailing bare carriage return.
func (strip *outputLogStripper) finish(dst []byte) []byte {
	dst = strip.flushUTF8Into(dst, nil)
	if !strip.lineOverflow && len(strip.cells) > 0 {
		dst = strip.flushLine(dst)
	}
	strip.afterCR = false
	strip.clearLine()
	return dst
}

func (strip *outputLogStripper) append(dst, src, timestamp []byte) []byte {
	for _, b := range src {
		switch strip.state {
		case logGround:
			switch {
			case b == 0x1b:
				strip.state = logEscape
			case b == '\t', b == '\n', b == '\r', b >= 0x20 && b != 0x7f:
				dst = strip.ground(dst, b, timestamp)
			}
		case logEscape:
			switch {
			case b == '[':
				strip.state = logCSI
				strip.csiInvalid = false
				strip.csiParam = 0
			case b == ']', b == 'P', b == 'X', b == '^', b == '_':
				strip.state = logString
			case b == 0x1b:
				// A new escape abandons the incomplete one, as the parser does.
			case b >= 0x20 && b <= 0x2f:
				// An intermediate: the escape continues.
			default:
				strip.state = logGround
			}
		case logCSI:
			switch {
			case b >= '0' && b <= '9':
				if strip.csiParam < 10 {
					strip.csiParam = strip.csiParam*10 + int(b-'0')
				}
			case b >= 0x30 && b <= 0x3f, b >= 0x20 && b <= 0x2f:
				// Private prefixes, separators, or intermediates.
				strip.csiInvalid = true
			case b == 0x1b:
				strip.state = logEscape
			default:
				if b == 'K' && !strip.csiInvalid && strip.csiParam <= 2 {
					dst = strip.eraseLine(dst, strip.csiParam, timestamp)
				}
				// The final byte (0x40-0x7e), or noise: either way it ends it.
				strip.state = logGround
			}
		case logString:
			switch b {
			case 0x07:
				strip.state = logGround
			case 0x1b:
				strip.state = logStringESC
			}
		case logStringESC:
			switch {
			case b == '\\':
				strip.state = logGround
			case b == '[':
				// ESC [ ends an OSC by convention and opens a CSI.
				strip.state = logCSI
				strip.csiInvalid = false
				strip.csiParam = 0
			case b == 0x1b:
				// Another ESC waits for its own terminator.
			default:
				strip.state = logString
			}
		}
	}
	return dst
}

// terminalOutputLog is one terminal's live log file and the stream state that
// goes with it. It is active between the toggle that picks the file and the
// toggle, disconnect or close that stops it.
type terminalOutputLog struct {
	file       *os.File
	auto       *autoOutputWriter
	path       string
	active     bool
	strip      outputLogStripper
	timeLayout string
	// pending is stripped text waiting for the pump to hand it to the file.
	// applyOutput runs inside the frame's parse budget, so it must not touch
	// the disk: one write per pump pass keeps a slow drive, network share or
	// FUSE mount from stalling frames.
	pending []byte
}

// outputLogMaxPending bounds the buffer between pump passes. A pump drains at
// most the shell's bounded backlog (maxPumpBacklog) and flushes every pass, so
// the pending text stays far under this; reaching it means a caller appended
// without pumping, and the write moves here rather than lose the bytes.
const outputLogMaxPending = 4 << 20

type outputLogTimeFormat string

const (
	outputLogTimeOff          outputLogTimeFormat = ""
	outputLogTimeSeconds      outputLogTimeFormat = "seconds"
	outputLogTimeMilliseconds outputLogTimeFormat = "milliseconds"
)

func (format outputLogTimeFormat) layout() string {
	switch format {
	case outputLogTimeSeconds:
		return "[2006-01-02 15:04:05] "
	case outputLogTimeMilliseconds:
		return "[2006-01-02 15:04:05.000] "
	}
	return ""
}

// Continue the file's last line across logging sessions. If the file only
// permits writing, wait for the next line before inserting a timestamp.
func (strip *outputLogStripper) resumeLine(file *os.File) {
	strip.lineOverflow = true
	strip.afterCR = false
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	if info.Size() == 0 {
		strip.lineOverflow = false
		return
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err == nil {
		strip.afterCR = last[0] == '\r'
		strip.lineOverflow = last[0] != '\n' && !strip.afterCR
	}
}

func (state *State) toggleTerminalOutputLog(session *Session) {
	if session == nil || session.term == nil || session.term.shell == nil {
		return
	}
	t := session.term
	if t.outputLog.active {
		if t.outputLog.auto != nil {
			t.autoLogStopped = true
		}
		state.stopTerminalOutputLog(t)
		return
	}
	m := state.messages
	path, err := state.options.SaveFile(app.SaveFileOptions{
		Title:            m.OutputLogFileTitle,
		SuggestedName:    outputLogName(session.Title, time.Now()),
		DefaultExtension: "txt",
		Filters:          []app.FileFilter{{Name: state.noteText("Text", "文本", "Текст"), Pattern: "*.txt"}},
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return
	}
	if err != nil {
		state.showActionFailure(m.OutputLogFileTitle, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	// The log holds whatever the screen showed, secrets included. The file
	// this action creates is set to owner-only 0600 with an explicit chmod, so
	// the mode does not depend on the process umask; an existing file the user
	// picked keeps the permissions it had, and the warning says the log is
	// plaintext.
	info, statErr := os.Stat(path)
	created := os.IsNotExist(statErr)
	layout := state.outputLogTimestamp.layout()
	var file *os.File
	if layout != "" && info != nil && info.Mode().IsRegular() {
		file, err = os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	}
	if file == nil {
		file, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	}
	if err != nil {
		state.showFileSaveFailure(m.OutputLogFileTitle, err)
		return
	}
	if created {
		_ = os.Chmod(path, 0o600)
	}
	t.outputLog = terminalOutputLog{file: file, path: path, active: true, timeLayout: layout}
	if layout != "" && !created {
		t.outputLog.strip.resumeLine(file)
	}
	state.showActionWarning(m.OutputLogFileTitle, m.OutputLogSecretNotice)
	state.status = fmt.Sprintf(m.OutputLogStartedFmt, path)
}

// appendTerminalOutputLog keeps the stripped chunk as the shell delivered it,
// in the buffer until the pump's flush.
func (state *State) appendTerminalOutputLog(t *terminal, data []byte) {
	logger := &t.outputLog
	if !logger.active || len(data) == 0 {
		return
	}
	var buf [32]byte
	var timestamp []byte
	if logger.timeLayout != "" {
		timestamp = state.wallNow().AppendFormat(buf[:0], logger.timeLayout)
	}
	logger.pending = logger.strip.append(logger.pending, data, timestamp)
	if len(logger.pending) >= outputLogMaxPending {
		state.flushTerminalOutputLog(t)
	}
}

// flushTerminalOutputLog hands the buffered text to the file. The pump calls it
// once per pass; a write failure stops the log at once: retrying every frame on
// a full disk or a deleted file only buries the one message that says what
// happened.
func (state *State) flushTerminalOutputLog(t *terminal) {
	logger := &t.outputLog
	if !logger.active || len(logger.pending) == 0 {
		return
	}
	var err error
	if logger.auto != nil {
		err = logger.auto.enqueue(logger.pending)
	} else {
		_, err = logger.file.Write(logger.pending)
	}
	logger.pending = termoutput.AfterDrain(logger.pending)
	if err != nil {
		if logger.auto != nil {
			state.closeAutoOutputLog(t)
		} else {
			_ = logger.file.Close()
			*logger = terminalOutputLog{}
		}
		state.reportOutputLogError(err)
	}
}

func (state *State) stopTerminalOutputLog(t *terminal) {
	logger := &t.outputLog
	if !logger.active {
		return
	}
	logger.pending = logger.strip.finish(logger.pending)
	state.flushTerminalOutputLog(t)
	if !logger.active {
		return
	}
	if logger.auto != nil {
		state.closeAutoOutputLog(t)
		return
	}
	path := logger.path
	err := logger.file.Close()
	*logger = terminalOutputLog{}
	if err != nil {
		state.reportOutputLogError(err)
		return
	}
	state.status = fmt.Sprintf(state.messages.OutputLogStoppedFmt, path)
}

func outputLogName(title string, at time.Time) string {
	return exportFileName(title, "log", "txt", at)
}
