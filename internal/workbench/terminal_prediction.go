package workbench

import (
	"bytes"
	"time"
	"unicode/utf8"

	"motty/internal/term"
)

const (
	maxTerminalPredictionOps = 256
	// Inline cell buffer covers typical terminal widths without heap allocation.
	terminalPredictionInlineCols = 256
	// One confirmed echo proves the row. Mosh's prediction engine requires its
	// model to prove itself anew on each row and treats a prediction the server
	// confirmed as that proof, so a prompt that does not echo input never earns
	// it and a shell that does shows the rest of the line at once. Demanding
	// more echoes only delays the first visible text by another round trip,
	// which is the lag a weak link makes painful.
	terminalPredictionConfirm = 1
	// The link decides whether a guess is shown, with the thresholds and the
	// hysteresis of mosh's prediction engine so that a delay hovering at an edge
	// does not flicker. A guess is drawn once echoes take longer than ShowAbove,
	// and withdrawn at or under HideAt: on a link faster than that the server's
	// answer is on screen before the guess would be noticed. The text keeps its
	// own color and carries no mark, so the echo that replaces it changes nothing.
	terminalPredictionShowAbove = 30 * time.Millisecond
	terminalPredictionHideAt    = 20 * time.Millisecond
	// A guess nobody confirmed is taken back after four echo delays, clamped to
	// this range, or after terminalPredictionUnknownStale before any echo was
	// timed. A server that never echoes (a vi-mode prompt in command mode) must
	// not leave text on screen.
	terminalPredictionStaleMin     = 500 * time.Millisecond
	terminalPredictionStaleMax     = 3 * time.Second
	terminalPredictionUnknownStale = time.Second
	// A mosh session knows whether the server has applied an input state. While
	// the newest input in the guess is still unacknowledged and the link has
	// been heard from recently, a guess may stay for a longer round trip than
	// the echo timing above allows. Once the server acknowledges the input, the
	// normal stale bound applies again: an acknowledged input that never echoes
	// is exactly a prompt that must not show the guess.
	terminalPredictionUnconfirmedStale = 10 * time.Second
)

type terminalPredictionPhase uint8

const (
	terminalPredictionIdle terminalPredictionPhase = iota
	terminalPredictionProbe
	terminalPredictionActive
)

type predictionOpKind uint8

const (
	predictionOpInsert predictionOpKind = iota + 1
	predictionOpBackspace
	predictionOpDelete
	predictionOpLeft
	predictionOpRight
)

type predictionOp struct {
	kind    predictionOpKind
	r       rune
	width   uint8
	at      time.Duration
	inputID uint64
}

// terminalPrediction keeps a reversible display-only model of recently sent
// single-row edits (printable inserts, backspace/delete, and left/right cursor
// movement). It never writes predicted edits into the emulator.
//
// Two things can make a guess visible. A prompt proof: the shell's own marker
// (OSC 133 B with this shell's token) says the cursor is on its input line and
// no non-predicted control key has been typed since. Or echo trust: an edit the
// server confirmed, checked against the emulator's screen after the output was
// applied, so a shell that colors or redraws the line still counts as long as
// the cells and cursor match. The proof belongs to the row: a line editor that
// echoes one edit keeps echoing, while a prompt that asks for a secret never
// earns it and is a new row anyway. Output that does not match any predicted
// prefix of pending edits, or that moves the cursor to another row, takes the
// guess back; so does an unpredicted control key, a stale guess, and the end of
// the row.
type terminalPrediction struct {
	phase terminalPredictionPhase
	// proven is set while the guess rests on a prompt proof rather than echoes.
	proven bool
	// blocked withdraws the prompt proof until the shell draws its next prompt:
	// a proven guess failed on this line, so the line is not what it seemed.
	blocked bool
	// sealed keeps a shown guess after Tab or Enter: the echoes of what it holds
	// are still on their way and the completion or newline can only follow them.
	// It takes no more input, and goes the way every guess goes once the server
	// answers.
	sealed bool

	// Without a shell marker, only predict erasing back to where typing
	// began. Unlike anchorX this column stays put as echoes arrive, and it
	// belongs to the row it was measured on: a reset that leaves the user on
	// the same input line keeps the boundary. A line editor can also repaint
	// that line on another row after listing completions below it; the
	// boundary follows when the new row still begins with the same prompt
	// text, and is dropped when the input line ends or the prompt differs.
	inputStartX      int
	inputStartRowID  uint64
	inputStartCols   int
	inputStartPrompt string

	ops     [maxTerminalPredictionOps]predictionOp
	opCount int

	// Snapshot of the confirmed cursor row when the oldest pending op was sent
	// (or after the last confirmed reconciliation). anchorRowID is the line
	// identity at that moment: a view row number alone cannot tell a scrolled
	// screen's bottom row from the line that was there before the scroll.
	anchorX, anchorY int
	anchorRowID      uint64
	baseCols         int
	baseEditEnd      int
	baseInline       [terminalPredictionInlineCols]term.Cell
	baseOverflow     []term.Cell

	// Predicted row state obtained by replaying ops[0:opCount] on base.
	predCursorX  int
	predEditEnd  int
	dirtyStart   int
	dirtyEnd     int
	predInline   [terminalPredictionInlineCols]term.Cell
	predOverflow []term.Cell

	confirmed int
	// echo is the smoothed delay between a key and its echo, zero until one was
	// timed. It describes the link, so it outlives a reset, and so does shown,
	// the display decision drawn from it (see terminalPredictionShowAbove).
	echo  time.Duration
	shown bool

	text string

	// inputID is the newest input event this guess carries, and ackedInput the
	// newest the transport's server acknowledged. linkAlive says the transport
	// heard from its server recently. They are zero and false for a transport
	// that cannot report them (SSH, Telnet, serial).
	inputID, ackedInput uint64
	linkAlive           bool
}

func (prediction *terminalPrediction) reset() bool {
	changed := prediction.visible()
	prediction.phase = terminalPredictionIdle
	prediction.proven = false
	prediction.sealed = false
	// inputStartX stays: the boundary belongs to its row (see inputStart).
	prediction.opCount = 0
	prediction.confirmed = 0
	prediction.predCursorX = 0
	prediction.predEditEnd = 0
	prediction.dirtyStart = 0
	prediction.dirtyEnd = 0
	prediction.text = ""
	prediction.inputID = 0
	prediction.anchorRowID = 0
	return changed
}

// abandon drops a pending guess the server's output will not match, keeping
// the row's echo proof so input typed after that output is still shown at
// once. A probe row has no proof to keep and returns to idle.
func (prediction *terminalPrediction) abandon() bool {
	changed := prediction.visible()
	prediction.sealed = false
	prediction.opCount = 0
	prediction.confirmed = 0
	prediction.predCursorX = 0
	prediction.predEditEnd = 0
	prediction.dirtyStart = 0
	prediction.dirtyEnd = 0
	prediction.text = ""
	prediction.inputID = 0
	if prediction.phase == terminalPredictionProbe {
		prediction.phase = terminalPredictionIdle
	}
	return changed
}

// seal keeps a shown guess across Tab or Enter. What the server does with that
// key happens after the echoes of the text already typed, so a shown guess
// stays until they arrive instead of vanishing ahead of them and drawing the
// line back to where the screen is; the completion, newline or command output
// then takes it back. Without a shown guess it is any other control key.
func (prediction *terminalPrediction) seal() bool {
	if !prediction.visible() {
		return prediction.reset()
	}
	prediction.sealed = true
	return false
}

// fail takes a guess back because the server did not do what it predicted. A
// guess made on a prompt proof also withdraws the proof for this line, unless
// the guess was already sealed by Tab or Enter (whose completion or newline is
// expected to leave the predicted text and may arrive in the same output chunk
// as the next prompt).
func (prediction *terminalPrediction) fail() {
	if prediction.proven && !prediction.sealed {
		prediction.blocked = true
	}
	prediction.reset()
}

// newPrompt is the shell drawing its prompt again: a proof withdrawn on the
// last line is good for this one.
func (prediction *terminalPrediction) newPrompt() { prediction.blocked = false }

// visible reports whether edits are pending in a state that may be shown, before
// the echo delay and age of the guess are considered.
func (prediction *terminalPrediction) visible() bool {
	return prediction.phase == terminalPredictionActive && prediction.opCount > 0
}

func (prediction *terminalPrediction) staleAfter() time.Duration {
	if prediction.echo == 0 {
		return terminalPredictionUnknownStale
	}
	bound := min(max(4*prediction.echo, terminalPredictionStaleMin), terminalPredictionStaleMax)
	if prediction.inputID > prediction.ackedInput && prediction.linkAlive {
		// The server has not applied this input yet; on a slow link the echo
		// cannot have arrived. The hard bound still takes the guess back if
		// nobody acknowledges it.
		bound = max(bound, terminalPredictionUnconfirmedStale)
	}
	return bound
}

// observe records what the transport knows about the input and the link. A
// transport that cannot tell leaves both zero and false, which keeps the SSH
// timing exactly as it was.
func (prediction *terminalPrediction) observe(acked uint64, linkAlive bool) {
	if acked > prediction.ackedInput {
		prediction.ackedInput = acked
	}
	prediction.linkAlive = linkAlive
}

func (prediction *terminalPrediction) stale(now time.Duration) bool {
	return prediction.opCount > 0 && now-prediction.ops[0].at > prediction.staleAfter()
}

// visibleAt is whether the guess is on screen at now: pending in an active
// phase, not so old that the server evidently is not echoing it, and worth
// drawing at all on a link whose echoes do not come back at once. Until one echo
// was timed the link is unknown and the guess is drawn.
func (prediction *terminalPrediction) visibleAt(now time.Duration) bool {
	if !prediction.visible() || prediction.stale(now) {
		return false
	}
	return prediction.echo == 0 || prediction.shown
}

// expiry is how long a shown guess may still go unconfirmed, so that the owner
// can ask for the frame that takes it back.
func (prediction *terminalPrediction) expiry(now time.Duration) (time.Duration, bool) {
	if !prediction.visibleAt(now) {
		return 0, false
	}
	return prediction.staleAfter() - (now - prediction.ops[0].at), true
}

// caretX returns the predicted cursor column when a prediction is visible.
func (prediction *terminalPrediction) caretX(now time.Duration) (int, bool) {
	if !prediction.visibleAt(now) {
		return 0, false
	}
	return prediction.predCursorX, true
}

func (prediction *terminalPrediction) overlay(now time.Duration) (string, int, bool) {
	if !prediction.visibleAt(now) {
		return "", 0, false
	}
	return prediction.text, prediction.predCursorX - prediction.anchorX, true
}

func (prediction *terminalPrediction) baseSlice(cols int) []term.Cell {
	if cols <= len(prediction.baseInline) {
		return prediction.baseInline[:cols]
	}
	if cap(prediction.baseOverflow) < cols {
		prediction.baseOverflow = make([]term.Cell, cols)
	}
	return prediction.baseOverflow[:cols]
}

func (prediction *terminalPrediction) predSlice(cols int) []term.Cell {
	if cols <= len(prediction.predInline) {
		return prediction.predInline[:cols]
	}
	if cap(prediction.predOverflow) < cols {
		prediction.predOverflow = make([]term.Cell, cols)
	}
	return prediction.predOverflow[:cols]
}

func (prediction *terminalPrediction) dirtyRange() (from, to int, cells []term.Cell) {
	if prediction.dirtyStart >= prediction.dirtyEnd || prediction.baseCols <= 0 {
		return 0, 0, nil
	}
	return prediction.dirtyStart, prediction.dirtyEnd, prediction.predSlice(prediction.baseCols)
}

func (prediction *terminalPrediction) captureBase(screen *term.Terminal) bool {
	cols, _ := screen.Size()
	cursor := screen.Cursor()
	if cols <= 0 || cursor.X < 0 || cursor.X >= cols {
		return false
	}
	row := screen.Row(cursor.Y)
	base := prediction.baseSlice(cols)
	n := min(len(row.Cells), cols)
	copy(base[:n], row.Cells[:n])
	clear(base[n:])
	if base[cursor.X].Attr&term.WideTail != 0 {
		return false
	}
	prediction.baseCols = cols
	prediction.anchorX, prediction.anchorY = cursor.X, cursor.Y
	prediction.anchorRowID, _ = screen.LiveCursorStamp()
	prediction.baseEditEnd = predictionRowEditEnd(screen, base, cols, cursor.X)
	return true
}

// prepareInput validates shared preconditions before appending one or more ops.
// keepProven allows a previously proven line to stay proven across predicted
// editing keys even after noteShellInput cleared terminal.inputLine.
func (prediction *terminalPrediction) prepareInput(t *terminal, now time.Duration, proof, keepProven bool) (wasVisible, proceed bool) {
	screen := t.screen
	wasVisible = prediction.visibleAt(now)
	if prediction.sealed {
		if prediction.stale(now) {
			prediction.fail()
			return wasVisible, false
		}
		return wasVisible, false // a completion or newline may follow: nothing more is known about the line
	}
	switch {
	case prediction.stale(now):
		prediction.fail()
	case prediction.proven && !proof && !keepProven:
		prediction.reset() // the line was left
	}
	if !predictionContextSafe(t) {
		prediction.reset()
		return wasVisible, false
	}
	cols, _ := screen.Size()
	cursor := screen.Cursor()
	if prediction.opCount > 0 && (cursor.X != prediction.anchorX || cursor.Y != prediction.anchorY || cols != prediction.baseCols) {
		prediction.reset() // something moved the cursor or resized since the last output was judged
	} else if prediction.opCount == 0 && prediction.phase != terminalPredictionIdle && cursor.Y != prediction.anchorY {
		prediction.reset() // the cursor left the proven row
	}
	if prediction.opCount == 0 {
		if !prediction.captureBase(screen) {
			prediction.reset()
			return wasVisible, false
		}
	}
	return wasVisible, true
}

// input records accepted printable input; proof says the shell's prompt proof
// holds, and inputID is the transport's id for this input (zero when it does
// not report one). It reports whether the overlay changed or may have.
func (prediction *terminalPrediction) input(t *terminal, input []byte, now time.Duration, proof bool, inputID uint64) bool {
	return prediction.addInput(t, input, now, proof, inputID, false)
}

// paste records pasted text. A paste the model can hold (printable text that
// fits the row and the op budget) is recorded like typed input, so it is drawn
// ahead of the server's echo and keys typed after it join the same guess. Any
// other paste is left to the server: the pending guess can no longer match its
// echo, so it is withdrawn, while the row's echo proof stays for input typed
// once the paste has been echoed.
func (prediction *terminalPrediction) paste(t *terminal, text string, now time.Duration, proof bool, inputID uint64) bool {
	if text == "" {
		return false
	}
	return prediction.addInput(t, []byte(text), now, proof, inputID, true)
}

func (prediction *terminalPrediction) addInput(t *terminal, input []byte, now time.Duration, proof bool, inputID uint64, paste bool) bool {
	if len(input) == 0 {
		return false
	}
	screen := t.screen
	wasVisible, proceed := prediction.prepareInput(t, now, proof, prediction.opCount > 0)
	if !proceed {
		return wasVisible != prediction.visibleAt(now) || (wasVisible && prediction.sealed && prediction.opCount == 0)
	}
	_, runes, ok := predictionMeasure(input)
	if !ok || prediction.opCount+runes > len(prediction.ops) {
		if paste {
			prediction.abandon()
			return wasVisible
		}
		prediction.reset()
		return wasVisible
	}
	if prediction.phase == terminalPredictionIdle {
		if _, known := prediction.inputStart(screen); !known {
			prediction.recordInputStart(screen, prediction.anchorX)
		}
	}
	prevCount := prediction.opCount
	for offset := 0; offset < len(input); {
		r, size := utf8.DecodeRune(input[offset:])
		prediction.ops[prediction.opCount] = predictionOp{
			kind:    predictionOpInsert,
			r:       r,
			width:   uint8(term.Width(r)),
			at:      now,
			inputID: inputID,
		}
		prediction.opCount++
		offset += size
	}
	if !prediction.rebuild() {
		prediction.opCount = prevCount
		if paste {
			prediction.abandon()
			return wasVisible
		}
		prediction.reset()
		return wasVisible
	}
	if inputID > prediction.inputID {
		prediction.inputID = inputID
	}
	switch {
	case proof && !prediction.blocked:
		prediction.phase, prediction.proven = terminalPredictionActive, true
	case prediction.phase == terminalPredictionIdle:
		prediction.phase = terminalPredictionProbe
	}
	return wasVisible || prediction.visibleAt(now)
}

// rememberInputStart records the earliest insertion observed on this physical
// row, including a paste whose display is left entirely to the server. Keys
// and control sequences cannot establish an insertion boundary.
func (prediction *terminalPrediction) rememberInputStart(t *terminal, input []byte) {
	input = bytes.TrimSuffix(bytes.TrimPrefix(input, []byte("\x1b[200~")), []byte("\x1b[201~"))
	if len(input) == 0 || !predictionContextSafe(t) {
		return
	}
	if _, known := prediction.inputStart(t.screen); known {
		return
	}
	if _, _, ok := predictionMeasure(input); !ok {
		return
	}
	prediction.recordInputStart(t.screen, t.screen.Cursor().X)
}

// recordInputStart sets the erase boundary at column x on the cursor row and
// remembers the prompt text before it, so a completion redraw on another row
// can be recognised by that same prompt.
func (prediction *terminalPrediction) recordInputStart(screen *term.Terminal, x int) {
	prediction.inputStartX = x
	prediction.inputStartRowID, _ = screen.LiveCursorStamp()
	prediction.inputStartCols, _ = screen.Size()
	prediction.inputStartPrompt = ""
	if buf, ok := screen.AppendCellText(nil, screen.Cursor().Y, 0, x); ok {
		prediction.inputStartPrompt = string(buf)
	}
}

// forgetInputStart drops the erase boundary when the input line ends (Enter,
// Ctrl+C), so the next prompt starts without inheriting it even when the
// prompt text is identical.
func (prediction *terminalPrediction) forgetInputStart() {
	prediction.inputStartX = 0
	prediction.inputStartRowID = 0
	prediction.inputStartCols = 0
	prediction.inputStartPrompt = ""
}

// inputStart returns the recorded column where typing on this row began. A
// prediction reset on the same row keeps that boundary. When a line editor
// lists completion matches and redraws the input on a new row, the boundary
// follows only if the new row starts with the same prompt text.
func (prediction *terminalPrediction) inputStart(screen *term.Terminal) (column int, known bool) {
	if prediction.inputStartRowID == 0 {
		return 0, false
	}
	cols, _ := screen.Size()
	if cols != prediction.inputStartCols {
		return 0, false
	}
	id, _ := screen.LiveCursorStamp()
	if id != prediction.inputStartRowID {
		if !prediction.rowStartsWithPrompt(screen) {
			return 0, false
		}
		prediction.inputStartRowID = id
	}
	return prediction.inputStartX, true
}

func (prediction *terminalPrediction) rowStartsWithPrompt(screen *term.Terminal) bool {
	if prediction.inputStartPrompt == "" || prediction.inputStartX <= 0 {
		return false
	}
	var inline [terminalPredictionInlineCols]byte
	buf := inline[:0]
	if prediction.inputStartX > len(inline) {
		buf = make([]byte, 0, prediction.inputStartX)
	}
	buf, ok := screen.AppendCellText(buf, screen.Cursor().Y, 0, prediction.inputStartX)
	return ok && string(buf) == prediction.inputStartPrompt
}

// A shell marker can also cover recalled text that was already on the line
// when typing began. Only use it on the same physical line as the cursor.
func (prediction *terminalPrediction) editStart(screen *term.Terminal) (column int, known bool) {
	if input, ok := screen.InputStart(); ok {
		if cursor, ok := screen.CursorPoint(); ok && input.Line == cursor.Line {
			return input.Column, true
		}
	}
	return prediction.inputStart(screen)
}

// key records a predicted editing or cursor-movement key (Backspace, Delete,
// Left, Right). It returns (handled, redraw): handled is false for any key the
// prediction engine does not model (which the caller resets or seals).
func (prediction *terminalPrediction) key(t *terminal, logical []byte, now time.Duration, proof bool, inputID uint64) (handled, redraw bool) {
	kind, ok := predictionKeyOp(logical)
	if !ok {
		return false, false
	}
	if prediction.sealed {
		return true, prediction.reset()
	}
	screen := t.screen
	wasVisible, proceed := prediction.prepareInput(t, now, proof, true)
	if !proceed {
		return true, wasVisible != prediction.visibleAt(now)
	}
	start, known := prediction.editStart(screen)
	if !known {
		// Echo can confirm an edit without locating the input start. For
		// example, a recalled history entry can be erased without any typing
		// on that row. Wait for the server to edit such rows.
		prediction.reset()
		return true, wasVisible
	}
	x := prediction.anchorX
	if prediction.opCount > 0 {
		x = prediction.predCursorX
	}
	if x < start || (x == start && (kind == predictionOpBackspace || kind == predictionOpLeft)) {
		// The key is already on its way to the shell. Keep any pending
		// edits visible until their echoes arrive, even on repeated keys.
		return true, false
	}
	if prediction.opCount >= len(prediction.ops) {
		prediction.reset()
		return true, wasVisible
	}
	prevCount := prediction.opCount
	prediction.ops[prediction.opCount] = predictionOp{
		kind:    kind,
		at:      now,
		inputID: inputID,
	}
	prediction.opCount++
	if !prediction.rebuild() {
		// Boundary key (e.g. Right at end of line, Left/Backspace at column 0):
		// leave an idle proven row intact when nothing is pending, or seal an
		// existing visible guess so it does not flicker while the server answers.
		prediction.opCount = prevCount
		if prevCount > 0 {
			prediction.rebuild()
			return true, prediction.seal() || wasVisible != prediction.visibleAt(now)
		}
		return true, wasVisible
	}
	if inputID > prediction.inputID {
		prediction.inputID = inputID
	}
	switch {
	case proof && !prediction.blocked:
		prediction.phase, prediction.proven = terminalPredictionActive, true
	case prediction.phase == terminalPredictionIdle:
		prediction.phase = terminalPredictionProbe
	}
	return true, wasVisible || prediction.visibleAt(now)
}

// rowStillProven reports whether the cursor is still on the physical row the
// last capture measured. A line identity, unlike a view row number, changes
// when output scrolls the screen, so a new prompt on the bottom row is not
// mistaken for the old line.
func (prediction *terminalPrediction) rowStillProven(screen *term.Terminal) bool {
	if prediction.phase == terminalPredictionIdle || prediction.anchorRowID == 0 {
		return false
	}
	cursor := screen.Cursor()
	cols, _ := screen.Size()
	if !cursor.Visible || cols != prediction.baseCols || screen.Modes().AltScreen {
		return false
	}
	id, _ := screen.LiveCursorStamp()
	return id == prediction.anchorRowID
}

// reconcile judges remote output after the emulator applied it. Pending ops are
// replayed on the base row snapshot; the prefix of ops whose resulting cursor
// and row cells match the emulator is confirmed and consumed. Output that left
// the row and cursor unchanged (a title, a bell) says nothing and the guess
// waits; anything else takes it back.
func (prediction *terminalPrediction) reconcile(screen *term.Terminal, now time.Duration) bool {
	wasVisible := prediction.visibleAt(now)
	if prediction.opCount == 0 {
		if !prediction.rowStillProven(screen) {
			prediction.reset()
		}
		return wasVisible
	}
	cols, _ := screen.Size()
	cursor := screen.Cursor()
	if !cursor.Visible || cursor.Y != prediction.anchorY || cols != prediction.baseCols {
		prediction.fail()
		return wasVisible
	}
	screenRow := screen.Row(cursor.Y)
	base := prediction.baseSlice(cols)

	// Output that left the row and cursor unchanged (a title, a bell, etc.)
	// cannot prove or confirm any pending edit, even if a sequence of ops such
	// as Insert + Backspace or Left + Right restores the base row.
	if predictionStateMatches(screen, screenRow, cols, cursor.X, base, prediction.anchorX, prediction.baseEditEnd, prediction.baseEditEnd) {
		return wasVisible
	}

	var simInline [terminalPredictionInlineCols]term.Cell
	var sim []term.Cell
	if cols <= len(simInline) {
		sim = simInline[:cols]
	} else {
		sim = make([]term.Cell, cols)
	}
	copy(sim, base)
	simX, simEnd := prediction.anchorX, prediction.baseEditEnd
	maxErased := simEnd

	match := 0
	for i := 0; i < prediction.opCount; i++ {
		_, dTo, ok := applyPredictionOp(sim, cols, &simX, &simEnd, prediction.ops[i])
		if !ok {
			break
		}
		if dTo > maxErased {
			maxErased = dTo
		}
		if predictionStateMatches(screen, screenRow, cols, cursor.X, sim, simX, simEnd, maxErased) {
			if match == 0 || (prediction.ops[i].inputID > 0 && prediction.ops[i].inputID <= prediction.ackedInput) {
				match = i + 1
			}
		}
	}
	if match == 0 {
		prediction.fail()
		return wasVisible
	}

	prediction.consume(match, now)
	if !prediction.captureBase(screen) {
		prediction.fail()
		return wasVisible
	}
	prediction.confirmed += match
	if prediction.sealed && prediction.opCount == 0 {
		prediction.reset()
		return wasVisible
	}
	if prediction.phase == terminalPredictionProbe && prediction.confirmed >= terminalPredictionConfirm {
		prediction.phase = terminalPredictionActive
	}
	if prediction.opCount > 0 {
		if !prediction.rebuild() {
			prediction.fail()
			return wasVisible
		}
	} else {
		prediction.predCursorX = prediction.anchorX
		prediction.predEditEnd = prediction.baseEditEnd
		prediction.dirtyStart, prediction.dirtyEnd = 0, 0
		prediction.text = ""
	}
	return wasVisible || prediction.visibleAt(now)
}

// consume drops the first count ops, now confirmed, and times the echo of the
// oldest one.
func (prediction *terminalPrediction) consume(count int, now time.Duration) {
	if sample := now - prediction.ops[0].at; sample > 0 {
		if prediction.echo == 0 {
			prediction.echo = sample
		} else {
			prediction.echo += (sample - prediction.echo) / 4
		}
	}
	copy(prediction.ops[:], prediction.ops[count:prediction.opCount])
	prediction.opCount -= count
	prediction.judgeLink()
}

// judgeLink moves the display decision with the smoothed echo delay. A shown
// guess is not withdrawn while edits are pending, so it never vanishes under
// the typist's fingers; the next consume after the last echo takes it back.
func (prediction *terminalPrediction) judgeLink() {
	switch {
	case prediction.echo > terminalPredictionShowAbove:
		prediction.shown = true
	case prediction.echo <= terminalPredictionHideAt && prediction.opCount == 0:
		prediction.shown = false
	}
}

func (prediction *terminalPrediction) rebuild() bool {
	cols := prediction.baseCols
	if cols <= 0 {
		return false
	}
	base := prediction.baseSlice(cols)
	pred := prediction.predSlice(cols)
	copy(pred, base)
	x, end := prediction.anchorX, prediction.baseEditEnd
	dirtyStart, dirtyEnd := cols, 0
	for i := 0; i < prediction.opCount; i++ {
		dFrom, dTo, ok := applyPredictionOp(pred, cols, &x, &end, prediction.ops[i])
		if !ok {
			return false
		}
		if dFrom < dTo {
			if dFrom < dirtyStart {
				dirtyStart = dFrom
			}
			if dTo > dirtyEnd {
				dirtyEnd = dTo
			}
		}
	}
	prediction.predCursorX = x
	prediction.predEditEnd = end
	if dirtyStart < dirtyEnd {
		prediction.dirtyStart, prediction.dirtyEnd = dirtyStart, dirtyEnd
	} else {
		prediction.dirtyStart, prediction.dirtyEnd = 0, 0
	}
	prediction.text = predictionExtractSuffix(pred, prediction.anchorX, x)
	return true
}

func applyPredictionOp(cells []term.Cell, cols int, cursorX, editEnd *int, op predictionOp) (dirtyFrom, dirtyTo int, ok bool) {
	x := *cursorX
	end := *editEnd
	switch op.kind {
	case predictionOpInsert:
		w := int(op.width)
		if w <= 0 || x < 0 || x+w >= cols {
			return 0, 0, false
		}
		if x < end {
			if end+w > cols {
				return 0, 0, false
			}
			copy(cells[x+w:end+w], cells[x:end])
			writePredictionCell(cells, x, op.r, w)
			*cursorX = x + w
			*editEnd = end + w
			return x, end + w, true
		}
		dTo := x + w
		if x+w < cols && cells[x+w].Attr&term.WideTail != 0 {
			cells[x+w] = term.Cell{}
			dTo = x + w + 1
		}
		writePredictionCell(cells, x, op.r, w)
		*cursorX = x + w
		*editEnd = x + w
		return x, dTo, true

	case predictionOpBackspace:
		if x <= 0 {
			return 0, 0, false
		}
		w := 1
		if cells[x-1].Attr&term.WideTail != 0 {
			if x < 2 {
				return 0, 0, false
			}
			w = 2
		}
		newX := x - w
		if x < end {
			copy(cells[newX:end-w], cells[x:end])
			clear(cells[end-w : end])
			*cursorX = newX
			*editEnd = end - w
			return newX, end, true
		}
		clear(cells[newX:x])
		*cursorX = newX
		*editEnd = newX
		return newX, x, true

	case predictionOpDelete:
		if x >= end {
			return 0, 0, false
		}
		w := 1
		if cells[x].Attr&term.WideHead != 0 {
			if x+2 > end {
				return 0, 0, false
			}
			w = 2
		}
		copy(cells[x:end-w], cells[x+w:end])
		clear(cells[end-w : end])
		*editEnd = end - w
		return x, end, true

	case predictionOpLeft:
		if x <= 0 {
			return 0, 0, false
		}
		w := 1
		if cells[x-1].Attr&term.WideTail != 0 {
			if x < 2 {
				return 0, 0, false
			}
			w = 2
		}
		*cursorX = x - w
		return 0, 0, true

	case predictionOpRight:
		if x >= end {
			return 0, 0, false
		}
		w := 1
		if cells[x].Attr&term.WideHead != 0 {
			if x+2 > end {
				return 0, 0, false
			}
			w = 2
		}
		*cursorX = x + w
		return 0, 0, true
	}
	return 0, 0, false
}

func writePredictionCell(cells []term.Cell, col int, r rune, w int) {
	if w == 2 {
		cells[col] = term.Cell{R: r, Attr: term.WideHead}
		cells[col+1] = term.Cell{Attr: term.WideTail}
	} else {
		cells[col] = term.Cell{R: r}
	}
}

func predictionStateMatches(screen *term.Terminal, screenRow term.Row, cols, screenCursorX int, sim []term.Cell, simCursorX, simEditEnd, erasedEnd int) bool {
	if screenCursorX != simCursorX {
		return false
	}
	limit := max(simCursorX, simEditEnd)
	if limit > cols {
		return false
	}
	cellAt := func(col int) term.Cell {
		if col < len(screenRow.Cells) {
			return screenRow.Cells[col]
		}
		return term.Cell{}
	}
	for col := 0; col < limit; col++ {
		sc := cellAt(col)
		ec := sim[col]
		sTail := sc.Attr&term.WideTail != 0
		eTail := ec.Attr&term.WideTail != 0
		if sTail != eTail {
			return false
		}
		if sTail {
			continue
		}
		sr := sc.R
		if sr == 0 {
			sr = ' '
		}
		er := ec.R
		if er == 0 {
			er = ' '
		}
		if sr != er {
			return false
		}
	}
	// Cells erased by Backspace/Delete past the new end must be blank or a
	// shell's autosuggestion, not un-deleted normal text.
	checkEnd := min(erasedEnd, cols)
	for col := limit; col < checkEnd; col++ {
		sc := cellAt(col)
		if sc.R != 0 && sc.R != ' ' && !screen.IsSuggestionCell(sc) {
			return false
		}
	}
	return true
}

func predictionRowEditEnd(screen *term.Terminal, cells []term.Cell, cols, cursorX int) int {
	end := cursorX
	for end < cols {
		c := cells[end]
		if c.R == 0 || screen.IsSuggestionCell(c) {
			break
		}
		if c.Attr&term.WideHead != 0 {
			if end+2 > cols {
				break
			}
			end += 2
		} else {
			end++
		}
	}
	for end > cursorX && cells[end-1].R == ' ' {
		end--
	}
	return end
}

func predictionExtractSuffix(cells []term.Cell, from, to int) string {
	if to <= from || from < 0 || to > len(cells) {
		return ""
	}
	var buf [maxTerminalPredictionOps * utf8.UTFMax]byte
	n := 0
	for col := from; col < to; col++ {
		c := cells[col]
		if c.Attr&term.WideTail != 0 {
			continue
		}
		r := c.R
		if r == 0 {
			r = ' '
		}
		n += utf8.EncodeRune(buf[n:], r)
	}
	return string(buf[:n])
}

func predictionKeyOp(logical []byte) (predictionOpKind, bool) {
	switch len(logical) {
	case 1:
		if logical[0] == 0x7f || logical[0] == 0x08 {
			return predictionOpBackspace, true
		}
	case 3:
		if logical[0] == 0x1b && (logical[1] == '[' || logical[1] == 'O') {
			switch logical[2] {
			case 'D':
				return predictionOpLeft, true
			case 'C':
				return predictionOpRight, true
			}
		}
	case 4:
		if logical[0] == 0x1b && logical[1] == '[' && logical[2] == '3' && logical[3] == '~' {
			return predictionOpDelete, true
		}
	}
	return 0, false
}

func predictionContextSafe(t *terminal) bool {
	screen := t.screen
	cursor := screen.Cursor()
	return cursor.Visible && !t.scrolledBack() && !screen.Modes().AltScreen
}

func predictionMeasure(input []byte) (cells, runes int, ok bool) {
	if !utf8.Valid(input) {
		return 0, 0, false
	}
	for len(input) > 0 {
		r, size := utf8.DecodeRune(input)
		width := term.Width(r)
		if r < 0x20 || r == 0x7f || width <= 0 {
			return 0, 0, false
		}
		cells += width
		runes++
		input = input[size:]
	}
	return cells, runes, true
}
