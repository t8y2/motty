package term

import (
	"math"
	"slices"
	"time"
	"unicode/utf8"
)

// Limits that keep the memory a hostile or buggy stream can claim bounded.
const (
	maxCols            = 1000
	maxRows            = 500
	maxMarks           = 32   // combining marks kept per line
	maxTitle           = 1024 // bytes of window title
	maxOSC             = 4096 // bytes of one OSC string; longer ones are ignored whole (but see oscPrefixLimits)
	maxHyperlinkTarget = 2048 // bytes retained for one OSC 8 target
	maxHyperlinks      = 8192 // live target slots per terminal; oldest tokens expire after this
	maxTextRun         = 4096 // runes decoded for one text run, which bounds its buffer
)

// DefaultScrollback is the number of lines kept above the screen.
const DefaultScrollback = 5000

// UnlimitedScrollback asks New and SetScrollbackLimit to retain every
// main-screen history line for as long as the terminal keeps it, instead of
// evicting the oldest when a line or byte bound is reached.
const UnlimitedScrollback = -1

// initialHistoryRingCapacity is the target size a history starts
// with; it doubles as lines arrive rather than reserving a maximum up front.
const initialHistoryRingCapacity = 256

// normalizeScrollbackLimit accepts UnlimitedScrollback and otherwise keeps a
// non-negative line count.
func normalizeScrollbackLimit(limit int) int {
	if limit == UnlimitedScrollback {
		return UnlimitedScrollback
	}
	return max(limit, 0)
}

// nextHistoryCapacity returns a ring capacity that is at least need, growing geometrically
// up to the configured line limit.
func (h *historyRing) nextHistoryCapacity(need, limit int) int {
	capacity := max(len(h.hist), initialHistoryRingCapacity)
	for capacity < need {
		capacity *= 2
	}
	if limit != UnlimitedScrollback {
		return min(capacity, limit)
	}
	return capacity
}

// A scrollback line costs the same whatever its age: its cells, its combining
// marks and its hyperlink slots. The byte budget keeps a hostile or
// pathologically wide stream from turning the line limit into unbounded memory,
// while scaling with the configured scrollback limit so wide desktop terminals
// still retain the full line count the user asked for.
const (
	minHistoryBytes        = 16 << 20
	historyBytesPerLine    = 10 << 10 // ~600 columns of cells + overhead (or ~500 with links)
	maxDefaultHistoryBytes = 1 << 30  // holds the largest choice at ~600 columns
	historyLineOverhead    = 120      // the line struct, its slice headers and allocator slack
	historyCellBytes       = 16       // Cell
	historyMarkBytes       = 8        // Mark
	historyLinkBytes       = 4        // one uint32 element of a line's hyperlink slice
	historyLinkOverhead    = 24       // that slice's header and allocation
)

// defaultHistoryBytesFor returns the default memory budget for a terminal
// configured to retain up to limit scrollback lines.
func defaultHistoryBytesFor(limit int) int {
	if limit <= 0 {
		return minHistoryBytes
	}
	if limit >= maxDefaultHistoryBytes/historyBytesPerLine {
		return maxDefaultHistoryBytes
	}
	return max(minHistoryBytes, limit*historyBytesPerLine)
}

// CursorStyle is the cursor shape an application asked for with DECSCUSR.
type CursorStyle uint8

const (
	CursorBlock CursorStyle = iota
	CursorUnderline
	CursorBar
)

// Cursor is where the cursor is drawn, in view rows and columns.
type Cursor struct {
	X, Y    int
	Visible bool
	Style   CursorStyle
	// Steady is set when the application asked for a cursor that does not blink
	// (DECSCUSR 2, 4 or 6). Otherwise whether it blinks is the user's choice.
	Steady bool
}

// MouseMode is which mouse events an application asked to receive.
type MouseMode uint8

const (
	MouseOff    MouseMode = iota
	MouseX10              // 9: presses only
	MouseButton           // 1000: presses and releases
	MouseDrag             // 1002: plus motion while a button is down
	MouseAny              // 1003: all motion
)

// MouseEncoding is how mouse events are reported.
type MouseEncoding uint8

const (
	MouseEncodingX10 MouseEncoding = iota
	MouseEncodingUTF8
	MouseEncodingSGR
	MouseEncodingURXVT
)

// Modes are the terminal modes an application can switch. The owner reads
// them to decide how to encode keys and what to forward.
type Modes struct {
	AppCursorKeys   bool // DECCKM: arrows send SS3 instead of CSI
	AppKeypad       bool // DECKPAM
	BracketedPaste  bool // 2004
	FocusReporting  bool // 1004
	AlternateScroll bool // 1007
	ReverseVideo    bool // DECSCNM
	CursorVisible   bool // DECTCEM
	AltScreen       bool
	Origin          bool // DECOM
	Autowrap        bool // DECAWM
	Insert          bool // IRM
	Newline         bool // LNM: line feed also returns the carriage
	Mouse           MouseMode
	MouseEncoding   MouseEncoding
	// Sync is DECSET 2026's synchronized update mode: the program is between
	// BSU and ESU, and the presentation should not show the screen until the
	// block is complete.
	Sync bool
	// Win32Input is DECSET 9001: the program asked for Windows console key
	// packets (Vk;Sc;Uc;Kd;Cs;Rc). It is only accepted on Windows.
	Win32Input bool
	// SixelDisplay is DECSDM (DECSET 80): a Sixel picture is pinned to the
	// top left of the screen and leaves the cursor alone. Reset, the picture
	// is drawn at the cursor, the screen scrolls for it, and the cursor ends
	// on the row below it.
	SixelDisplay bool
}

type pen struct {
	fg, bg, underline Color
	attr              Attr
	hyperlink         uint32
}

// cell returns a cell painted with the pen's colors and attributes.
func (p pen) cell() Cell {
	return Cell{FG: p.fg, BG: p.bg, Attr: p.attr}
}

// charset is a G0-G3 designation.
type charset uint8

const (
	charsetASCII charset = iota
	charsetGraphics
)

type savedCursor struct {
	valid    bool
	x, y     int
	pend     bool
	pen      pen
	origin   bool
	charsets [4]charset
	gl       uint8
}

// screen is one of the two buffers: the grid and its own saved cursor.
type screen struct {
	lines []*line
	saved savedCursor
	// kittyFlags are the progressive keyboard enhancement flags for this
	// screen, and kittyStack the values pushed before them. The main and
	// alternate screens keep independent stacks, as the kitty protocol
	// requires.
	kittyFlags uint32
	kittyStack []uint32
}

type historyRing struct {
	// History is a ring of lines that scrolled off the top of the active
	// screen, oldest first from histHead. len(hist) is the ring's capacity
	// (growing on demand) and histCount is how many of those
	// slots hold a line. histBytes is what those lines cost, so a wide terminal
	// can be held to a memory budget and not only to a line count.
	hist      []*line
	histHead  int
	histCount int
	histBytes int
	histSpare *line  // an evicted line to reuse, so a budget-bound history does not allocate per line
	view      int    // how many lines the view is scrolled back
	scrolled  uint64 // lines ever pushed into history, kept or dropped
	// droppedContinuations counts the soft-wrap continuations among the lines
	// the buffer has dropped, and droppedWrapped remembers whether that last
	// dropped line continues into the oldest line the buffer now holds. Drops
	// leave from the oldest end one line at a time, so that last dropped line
	// is always the predecessor of the oldest retained one; with the two, the
	// logical line numbers the gutter shows keep counting as if nothing had
	// been dropped. See LogicalLineNumbers.
	droppedContinuations uint64
	droppedWrapped       bool
	historyTruncated     bool               // a retention limit evicted rows since the last explicit clear
	logicalNumbers       logicalNumberCache // logicalNumbers caches the line number of one buffer row between gutter frames; see LogicalLineNumbers.
}

// Terminal is the emulator. Create it with New.
type Terminal struct {
	outputLine     func(string, uint64)
	logLine        func([]byte, uint64, LogLineState)
	logSawCR       bool // a CR arrived since the last printed text on this line
	logDirty       bool // printed text arrived during SetLogLine since the last emit/snapshot
	cols, rows     int
	wordSeparators string

	main, alt          screen
	scr                *screen // the active one
	onAlt              bool
	altMainX, altMainY int // main-screen cursor captured when enterAlt switched to alt

	historyRing         // main history, also used by reflow while the alternate screen is active
	altHistory          historyRing
	alternateScrollback bool
	decoded             []decodedRow
	histMax             int
	histBudget          int          // an explicit byte budget; 0 follows the line limit, see historyBudget
	viewClip            float32      // fraction of the first history row above the viewport
	clock               func() int64 // stamps lines when they are written; nil records nothing
	clockAt             int64        // clock() for the current Write, see clockNow
	clockValid          bool

	cx, cy    int
	pend      bool // a character was written in the last column; wrap on the next
	crAtStart bool // the cursor reached column 0 via CR on the main screen
	crAnchor  int  // column of the cell to follow through reflow while crAtStart
	// mainScreenCleared prevents repeated CSI 2J redraws from the same
	// main-screen program from adding one copy of every frame to history.
	mainScreenCleared bool
	// top temporarily shows the cursor for input. Remember its hidden-cursor
	// clear until it releases the keypad, which a shell may then use too.
	keypadRedraw bool
	// scrollbackErased marks a CSI 3J that dropped the history, so the display
	// erase belonging to the same clear erases in place instead of moving the
	// rows it wipes back into the history the scrollback erase just emptied.
	// Printing output, a reset and a screen switch drop the mark: it pairs the
	// two erases of one clear, it is not a lasting mode.
	scrollbackErased bool
	pen              pen
	top, bot         int // scroll region, inclusive
	tabs             []bool
	charsets         [4]charset
	gl               uint8
	modes            Modes
	// modifyOtherKeys is xterm's terminal-wide XTMODKEYS level (0, 1 or 2),
	// set by CSI > 4 ; N m, disabled by CSI > 4 n and queried by CSI ? 4 m.
	// Unlike kitty's per-screen stacks, xterm keeps one negotiated mode across
	// main/alternate screen switches; ReclaimApplicationModes and resets clear it.
	modifyOtherKeys uint8
	cursor          CursorStyle
	// defaultCursor is the shape the cursor takes until a program asks for its
	// own with DECSCUSR; SetDefaultCursor sets it from the user's settings.
	defaultCursor CursorStyle
	// cursorStyled says a program has styled the cursor, so the default no
	// longer applies to it.
	cursorStyled bool
	cursorSteady bool
	// cursorFromProgram says a program may still choose the cursor shape with
	// DECSCUSR. It is on unless the user asked for their own shape to stand.
	cursorFromProgram bool
	title             string
	hyperlinks        []hyperlinkRecord // allocated only after the first accepted OSC 8 target
	hyperlinkByTarget map[string]uint32
	nextHyperlink     uint32
	images            *imageStore
	kitty             *kittyTransfer
	// imageOps are the inline images whose decode or placement has not been
	// applied yet, in parse order; see image_decode.go.
	imageOps    []*imageJob
	imageCancel chan struct{}
	imageBytes  int
	imageWake   func()

	replyFn func([]byte)
	// isolatedScreenReflow makes a width change reflow the visible screen
	// separately from the scrollback. A Windows pseudo console reflows only
	// its own viewport-sized buffer and lays out prompts in that coordinate
	// space, so matching its screen keeps input where the program expects it;
	// see SetIsolatedScreenReflow.
	isolatedScreenReflow bool
	// programStatus holds the records programs reported with OSC 7501. The
	// callback sees the most urgent record when that display changes.
	programStatus         programStatusStore
	programStatusFn       func(ProgramStatus, bool)
	programStatusShown    ProgramStatus
	programStatusShownOK  bool
	programStatusObserved bool
	// hideSixel omits Sixel (4) from the DA1 attributes. Sixel is advertised by
	// default; hiding it is a compatibility mode for login programs that fail
	// when they see it.
	hideSixel bool
	// cellPixelsW and cellPixelsH are one character cell in device pixels, as
	// the owner measured it; see SetCellPixels. Zero means not measured yet.
	cellPixelsW, cellPixelsH int
	clipboardFn              func(ClipboardWrite)
	notifyFn                 func(Notification)
	bellFn                   func()
	cwdFn                    func(Cwd)
	cwdReportFn              func(Cwd)
	shellDirectoryFn         func(Cwd, string)
	promptReadyFn            func()
	promptStartFn            func()
	promptToken              string
	shellSuggestionColor     Color // custom zsh-autosuggestions foreground reported by the owning shell
	inputStart               Point // where the shell's editable line begins; see InputMove
	inputStartSet            bool
	inputFirstWrite          int    // column of the first text run after OSC 133 B, or -1
	inputSawText             bool   // printable non-space text was written at/after inputStart
	inputEchoStart           rune   // character at inputStart in the first such write
	multilineInputBottom     uint64 // furthest row reached while editing a multiline input, or zero
	editRowDepth             uint64 // deepest row below the input the line editor wrote in this edit, or zero
	editReset                bool   // the shell left bracketed paste mode for this prompt edit

	// promptLine is the buffer line the shell's prompt began on (OSC 133 A), and
	// promptActive whether the cursor is still on that prompt; see
	// markPromptStart. promptDrawing holds while the shell is still writing that
	// prompt (until OSC 133 B, C or D, or a resize), so a prefix in PS1 that
	// returns to column zero updates promptStart. promptStale is whether a resize
	// left the rows it drew on waiting for the shell's own redraw; promptSaved
	// holds those rows and the cursor column as the shell drew them until it does.
	promptLine    uint64
	promptStart   int // the column the prompt began at
	promptActive  bool
	promptDrawing bool
	promptWrote   bool
	promptStale   bool
	promptSaved   []*line
	promptCol     int
	// promptRedraw is set when a resize leaves an empty prompt for the shell to
	// repaint; the bytes of that repaint are not new output. promptRedrawTail
	// keeps a trailing OSC 133 B that may arrive in a later Write than the
	// prompt text, and the remaining fields are per-Write scratch and the
	// result of the last Write (PromptRedrawn).
	promptRedraw         bool
	promptRedrawTail     bool
	promptRedrawTracking bool
	promptRedrawWrite    bool
	promptRedrawPrinted  bool
	promptRedrawReady    bool
	promptRedrawCommand  bool
	promptRedrawn        bool

	inputEnvironmentFn func(InputEnvironment)
	homeDirectoryFn    func(string)
	pathLink           func(string) (string, bool)
	// linkDetectionOff leaves only explicit OSC 8 links; see SetLinkDetection.
	linkDetectionOff  bool
	commandStartFn    func()
	commandFinishedFn func(int)
	// commands records completed shell command blocks for presentation. It is
	// deliberately independent of the callbacks above, which describe whether
	// the shell is ready for input and predate command decorations.
	commands            commandBlockRecorder
	commandRunning      bool // the owning shell reported a command start (OSC 133 C) that has not finished yet
	screenClearedFn     func()
	lineDroppedFn       func(uint64)
	scrollbackClearedFn func()
	syncFn              func(bool)
	cwd                 Cwd
	kittyNotes          []kittyPending // OSC 99 notifications still waiting for chunks
	defFG, defBG        [3]uint8
	haveDefaults        bool

	lastRune rune   // for REP
	runBuf   []rune // text decoded for the run path, reused across writes
	nextID   uint64
	// nextLogical allocates the identity of each new logical line; it is never
	// reset, so a live identity is never reused.
	nextLogical uint64
	version     uint64
	viewVersion uint64
	// generation counts the structural changes that make line numbers name
	// other text; see BufferGeneration.
	generation uint64
	// reflowEpoch counts resizes that change the grid size; see ReflowEpoch.
	reflowEpoch uint64
	reflow      reflow

	parser
}

// New returns a terminal of the given size keeping at most scrollback lines of
// history. A scrollback of 0 keeps none; UnlimitedScrollback keeps every line.
func New(cols, rows, scrollback int) *Terminal {
	t := &Terminal{histMax: normalizeScrollbackLimit(scrollback), cursorFromProgram: true}
	t.cols = clampInt(cols, 1, maxCols)
	t.rows = clampInt(rows, 1, maxRows)
	t.main.lines = t.blankLines(t.rows)
	t.scr = &t.main
	t.resetState()
	return t
}

func clampInt(value, low, high int) int { return min(max(value, low), high) }

// Size is the grid size in cells.
func (t *Terminal) Size() (cols, rows int) { return t.cols, t.rows }

// AtPrompt reports whether the cursor is on a shell prompt the owning shell
// reported with OSC 133 A and has not left, which is the state in which the
// shell redraws the prompt itself after a resize.
func (t *Terminal) AtPrompt() bool { return t.promptActive && !t.onAlt }

// ScrollRegionActive reports whether DECSTBM restricts scrolling to a subset of rows.
func (t *Terminal) ScrollRegionActive() bool { return t.top > 0 || t.bot < t.rows-1 }

// PromptRedrawn reports whether the last Write was the shell repainting the
// prompt it left for the shell to redraw after a resize, rather than producing
// new output. Callers that watch output for activity can ignore such a Write.
func (t *Terminal) PromptRedrawn() bool { return t.promptRedrawn }

// Version changes whenever anything visible may have changed: written bytes,
// resizes and scrolling the view. The owner can skip repainting while it holds.
func (t *Terminal) Version() uint64 { return t.version + t.viewVersion }

// BufferVersion changes when the retained content may have changed, including
// a resize or discarded history. Scrolling the viewport alone leaves it alone.
func (t *Terminal) BufferVersion() uint64 { return t.version }

// BufferGeneration changes when the retained line numbers stop naming the text
// they named before: a reset, and entering or leaving the alternate screen.
// Ordinary output, which appends and scrolls, leaves it alone. An owner's
// selection watches it to know when its points have become meaningless.
func (t *Terminal) BufferGeneration() uint64 { return t.generation }

// RetainedFrom is the oldest line the retained buffer still holds, for owners
// that anchor to line numbers: it is where a point at or before it has to
// start. ok is false when the buffer holds no lines at all.
func (t *Terminal) RetainedFrom() (line uint64, ok bool) {
	if t.bufferLineCount() == 0 {
		return 0, false
	}
	return t.lineBase(), true
}

// Title is the window title the application set with OSC 0 or 2.
func (t *Terminal) Title() string { return t.title }

// Modes returns the current terminal modes.
func (t *Terminal) Modes() Modes { return t.modes }

// SetReply installs the function that receives the bytes the terminal answers
// with (device attributes, cursor position reports, color queries). The slice
// is only valid during the call; the function must not block.
func (t *Terminal) SetReply(reply func([]byte)) { t.replyFn = reply }

// SetIsolatedScreenReflow controls whether a width change reflows the visible
// screen on its own, independently of the scrollback above it. Terminals
// normally reflow the history and screen as one stream, filling the viewport
// from history again. A Windows pseudo console keeps only its viewport-sized
// buffer: it reflows those rows alone and addresses the screen in their
// coordinates. Isolated reflow keeps the terminal's screen laid out the same
// way, leaving blank rows below the text when reflow shortens the screen, as
// the pseudo console does.
func (t *Terminal) SetIsolatedScreenReflow(on bool) { t.isolatedScreenReflow = on }

// SetAdvertiseSixel controls whether DA1 reports Sixel graphics support.
func (t *Terminal) SetAdvertiseSixel(on bool) { t.hideSixel = !on }

// SetOutputLine installs a receiver for main-screen output lines when a hard
// newline or cursor-moving escape sequence is received.
// Soft wraps are joined and ANSI controls have already been interpreted. Lines
// longer than 16 KiB are skipped. The receiver runs inside Write and must not
// write to the terminal. Owners can install it only around remote writes to
// exclude local messages and input prediction.
func (t *Terminal) SetOutputLine(receive func(string, uint64)) { t.outputLine = receive }

func (t *Terminal) emitOutputLine() {
	if t.outputLine != nil && !t.onAlt {
		if line, id, ok := t.LiveLineText(16 * 1024); ok {
			t.outputLine(line, id)
		}
	}
}

// LogLineState describes one chunk delivered to SetLogLine.
type LogLineState uint8

const (
	// LogLineChunk is a non-final chunk of a committed logical line.
	LogLineChunk LogLineState = iota
	// LogLineEnd is the final chunk of a committed line terminated by LF/VT/FF.
	LogLineEnd
	// LogLineEndCRLF is the final chunk of a committed line terminated with CR before LF (or NEL).
	LogLineEndCRLF
	// LogLineLiveStart is the first chunk of an unfinished live line snapshot.
	LogLineLiveStart
	// LogLineLiveChunk continues an unfinished live line snapshot.
	LogLineLiveChunk
)

// SetLogLine installs a receiver for main-screen logical lines. Committed lines
// are emitted on LF, VT, FF, or NEL (streaming in bounded chunks for long
// lines). Dirty unfinished lines are snapshotted before vertical cursor moves,
// alternate-screen switches, and when FlushLogLiveLine is called, so stop or
// redirect paths never read the wrong row or leak local-only writes.
// The receiver runs inside Write and must not write to the terminal.
func (t *Terminal) SetLogLine(receive func(chunk []byte, id uint64, state LogLineState)) {
	t.logLine = receive
}

// LogLiveLine returns the current main-screen logical line text and identity
// when it fits within maxBytes.
func (t *Terminal) LogLiveLine(maxBytes int) (text string, id uint64, ok bool) {
	if t == nil || t.onAlt || t.cy < 0 || t.cy >= len(t.scr.lines) {
		return "", 0, false
	}
	index := t.cy + t.activeHistory().histCount
	text, _, ok = t.logicalLineText(index, maxBytes, true)
	return text, t.scr.lines[t.cy].logical, ok
}

// LogDirty reports whether printed output has arrived on the main screen while
// SetLogLine is installed since the last emitted or snapshotted line.
func (t *Terminal) LogDirty() bool { return t != nil && t.logDirty }

// ClearLogDirty clears the pending live-line flag after logging starts or
// snapshots the unfinished line.
func (t *Terminal) ClearLogDirty() {
	if t != nil {
		t.logDirty = false
	}
}

// SnapshotLogLine emits the current unfinished main-screen line as a live
// snapshot when printed output arrived on it while SetLogLine was installed.
func (t *Terminal) SnapshotLogLine() {
	if t == nil || t.logLine == nil || t.onAlt || !t.logDirty {
		return
	}
	first := true
	var pending []byte
	var lineID uint64
	id, ok := t.ForEachLogLiveLineChunk(func(chunk []byte, id uint64) {
		if pending != nil {
			if first {
				t.logLine(pending, lineID, LogLineLiveStart)
				first = false
			} else {
				t.logLine(pending, lineID, LogLineLiveChunk)
			}
		}
		lineID = id
		pending = append(pending[:0], chunk...)
	})
	if ok {
		if first {
			t.logLine(pending, id, LogLineLiveStart)
		} else {
			t.logLine(pending, id, LogLineLiveChunk)
		}
	}
	t.logDirty = false
}

func (t *Terminal) emitLogLine() {
	if t.logLine != nil && !t.onAlt {
		endState := LogLineEnd
		if t.logSawCR {
			endState = LogLineEndCRLF
		}
		var pending []byte
		var lineID uint64
		id, ok := t.ForEachLogLiveLineChunk(func(chunk []byte, id uint64) {
			if pending != nil {
				t.logLine(pending, lineID, LogLineChunk)
			}
			lineID = id
			pending = append(pending[:0], chunk...)
		})
		if ok {
			t.logLine(pending, id, endState)
		}
	}
	t.logSawCR = false
	t.logDirty = false
}

// SetLineDropped reports each line ID evicted from the oldest end of the buffer.
func (t *Terminal) SetLineDropped(fn func(uint64)) { t.lineDroppedFn = fn }

// SetCellPixels records the size of one character cell in device pixels, as the
// owner's font measured it. The terminal answers the size reports that name
// pixels (XTWINOPS 14 t, 15 t and 16 t) from this cell and its own grid. Zero
// leaves them unanswered: a program then uses its own fallback cell instead of
// sizing images to a cell the terminal does not have.
func (t *Terminal) SetCellPixels(width, height int) {
	t.cellPixelsW, t.cellPixelsH = max(width, 0), max(height, 0)
}

// SetSyncHold installs the receiver for DECSET 2026 transitions. The callback
// runs during Write, after the mode changes and before the bytes that follow
// it are parsed, so the owner can snapshot the screen at the beginning of a
// synchronized update. It must not block. A nil callback ignores the mode.
func (t *Terminal) SetSyncHold(hold func(bool)) { t.syncFn = hold }

// setSync changes the synchronized update mode and tells the owner once.
func (t *Terminal) setSync(on bool) {
	if t.modes.Sync == on {
		return
	}
	t.modes.Sync = on
	if t.syncFn != nil {
		// Write normally publishes its version at the end. The snapshot
		// must already see any bytes preceding DECSET in this same write.
		if on {
			t.version++
		}
		t.syncFn(on)
	}
}

// SetClipboardWrite installs the synchronous receiver for accepted OSC 52
// writes. Clipboard reads are never requested by the emulator. The callback
// runs during Write and must not block.
func (t *Terminal) SetClipboardWrite(write func(ClipboardWrite)) { t.clipboardFn = write }

// SetDefaultColors tells the terminal the default foreground and background so
// it can answer OSC 10 and 11 queries.
func (t *Terminal) SetDefaultColors(foreground, background [3]uint8) {
	t.defFG, t.defBG, t.haveDefaults = foreground, background, true
}

// activeHistory is the history visible to selection, search and rendering.
// Main-screen reflow always uses the main ring, even while it is hidden.
func (t *Terminal) activeHistory() *historyRing {
	if t.onAlt {
		return &t.altHistory
	}
	return &t.historyRing
}

// SetAlternateScrollback retains rows scrolled off the top for this visit to
// the alternate screen. Never import the main history into a full-screen app.
func (t *Terminal) SetAlternateScrollback(enabled bool) {
	if t.alternateScrollback == enabled {
		return
	}
	t.alternateScrollback = enabled
	if t.onAlt {
		if !enabled {
			t.altHistory.discardHistory(t)
			t.altHistory.historyTruncated = false
		}
		t.version++
	}
}

// AlternateScrollback reports whether the alternate screen uses local history.
func (t *Terminal) AlternateScrollback() bool { return t.alternateScrollback }

// Scrollback counts the lines available to ClearScrollback. Without local
// alternate history this continues to refer to the main screen.
func (t *Terminal) Scrollback() int { return t.clearableHistory().histCount }

func (t *Terminal) clearableHistory() *historyRing {
	if t.onAlt && t.alternateScrollback {
		return &t.altHistory
	}
	return &t.historyRing
}

// RetainedTextTruncated reports whether a scrollback limit removed older
// rows from the active buffer.
func (t *Terminal) RetainedTextTruncated() bool {
	return (!t.onAlt || t.alternateScrollback) && t.activeHistory().historyTruncated
}

// ClearScrollback drops the history above the screen and returns the view to
// the live screen. The screen itself is untouched.
func (t *Terminal) ClearScrollback() {
	h := t.clearableHistory()
	if h.histCount == 0 && h.view == 0 && !h.historyTruncated {
		return
	}
	t.clearHistory()
	t.version++
	if t.scrollbackClearedFn != nil {
		t.scrollbackClearedFn()
	}
}

// ClearScreen drops the history and erases every row except the one the cursor
// is on, which becomes the first row with the cursor in its column. A shell's
// prompt and the command typed on it therefore survive the clear, and the line
// editor's idea of where it is writing stays true: nothing has been sent to the
// shell. It reports false, and leaves the screen alone, on the alternate screen,
// which a full-screen program owns and would paint over the blank rows without
// knowing to redraw them.
func (t *Terminal) ClearScreen() bool {
	if t.onAlt {
		return false
	}
	t.mainScreenCleared = false
	t.scrollbackErased = false
	inputOnRow := t.inputStartSet && int(t.inputStart.Line)-1-int(t.scrolled) == t.cy
	if row := int(t.promptLine) - 1 - int(t.scrolled); t.promptActive && (row == t.cy || inputOnRow) {
		t.promptLine = t.scrolled + 1
		if row != t.cy {
			t.promptStart = 0
			t.promptDrawing = false
		}
	} else {
		t.promptActive, t.promptDrawing, t.promptWrote = false, false, false
	}
	if inputOnRow {
		t.inputStart.Line = t.scrolled + 1
	} else {
		t.inputStartSet = false
	}
	t.promptStale = false
	t.EndMultilineInput()
	t.dropPromptRows()
	t.commands.reset()
	lines := t.main.lines
	lines[t.cy], lines[0] = lines[0], lines[t.cy]
	for i := 1; i < len(lines); i++ {
		if t.images != nil {
			t.images.dropLine(lines[i].id)
		}
		lines[i] = t.recycle(lines[i])
	}
	// What stays on the line above is gone, so it no longer continues it.
	lines[0].wrapped, lines[0].reflowed = false, false
	t.clearHistory()
	// The row the cursor stood on is now the first row and begins a line of its
	// own, whatever the last dropped history row continued into it.
	t.droppedWrapped = false
	t.cy = 0
	t.crAtStart = false
	t.generation++
	t.version++
	if t.screenClearedFn != nil {
		t.screenClearedFn()
	}
	return true
}

// ScrollbackLimit is the configured maximum retained history length, or
// UnlimitedScrollback when the terminal keeps every line.
func (t *Terminal) ScrollbackLimit() int { return t.histMax }

// SetScrollbackLimit changes how many lines per history ring are retained.
// Raising the limit preserves existing history. Lowering it drops the oldest
// lines immediately and releases the larger pointer backing store. The byte
// budget stays a second, independent bound; UnlimitedScrollback retains the
// existing history and drops neither bound.
func (t *Terminal) SetScrollbackLimit(limit int) {
	limit = normalizeScrollbackLimit(limit)
	if limit == t.histMax {
		return
	}
	t.histMax = limit
	t.historyRing.setLimit(t, limit)
	t.altHistory.setLimit(t, limit)
}

func (h *historyRing) setLimit(t *Terminal, limit int) {
	// The ring is rebuilt below, so a cached row number no longer names a row.
	h.logicalNumbers.valid = false
	if limit == UnlimitedScrollback {
		// The ring keeps its current capacity and grows when it fills. Nothing
		// is dropped, so the view and the history lines stay as they were.
		return
	}
	if h.hist == nil {
		return
	}
	if limit == 0 {
		h.discardHistory(t)
		t.version++
		return
	}
	count := min(h.histCount, limit)
	kept := make([]*line, min(len(h.hist), limit))
	start := h.histCount - count
	for i := 0; i < count; i++ {
		kept[i] = h.histAt(start + i)
	}
	for i := 0; i < start; i++ {
		l := h.histAt(i)
		if t.images != nil {
			t.images.dropLine(l.id)
		}
		// The rows dropped here leave from the oldest end like dropOldest's.
		h.noteDropped(t, l)
	}
	h.hist = kept
	h.histHead = 0
	h.histCount = count
	h.histBytes = h.historyBytes()
	h.view = min(h.view, count)
	h.trimHistory(t)
	if h == &t.historyRing && t.main.saved.valid && t.main.saved.y < -h.histCount {
		t.main.saved.y = -h.histCount
	}
	t.version++
}

// ViewOffset is how many lines the view is scrolled back from the live screen.
func (t *Terminal) ViewOffset() int { return t.activeHistory().view }

// Scroll moves the view by lines (positive goes back into history) and reports
// whether it moved.
func (t *Terminal) Scroll(lines int) bool {
	h := t.activeHistory()
	view := clampInt(h.view+lines, 0, h.histCount)
	return t.setView(view, 0)
}

// ViewClip is the hidden fraction of the first row. A fractional view has
// one additional partially visible row. Size still describes the PTY.
func (t *Terminal) ViewClip() float32 {
	if t.ViewOffset() == 0 {
		return 0
	}
	return t.viewClip
}

func (t *Terminal) ViewRows() int {
	if t.ViewClip() > 0 {
		return t.rows + 1
	}
	return t.rows
}

// ScrollPrecise moves through history in fractional lines, positive toward
// older output. Keep the fraction separate even in very deep scrollback.
func (t *Terminal) ScrollPrecise(lines float32) bool {
	if (t.onAlt && !t.alternateScrollback) || (!t.onAlt && t.modes.Mouse != MouseOff) || lines == 0 || math.IsNaN(float64(lines)) {
		return false
	}
	h := t.activeHistory()
	delta := min(float64(h.histCount), max(-float64(h.histCount), float64(lines))) - float64(t.ViewClip())
	// Pixel-to-line conversion can miss an integral boundary by a float32 ulp.
	if whole := math.Round(delta); math.Abs(whole-delta) < 1e-6 {
		delta = whole
	}
	step := math.Ceil(delta)
	view := h.view + int(step)
	if view <= 0 || view > h.histCount {
		return t.setView(clampInt(view, 0, h.histCount), 0)
	}
	return t.setView(view, float32(step-delta))
}

func (t *Terminal) setView(view int, clip float32) bool {
	h := t.activeHistory()
	if view == h.view && clip == t.viewClip {
		return false
	}
	h.view, t.viewClip = view, clip
	if view == 0 {
		t.decoded = nil
	}
	t.viewVersion++
	return true
}

// ScrollToBottom returns the view to the live screen.
func (t *Terminal) ScrollToBottom() bool { return t.Scroll(-t.ViewOffset()) }

// Cursor is the cursor position in view coordinates. It is not Visible when
// the application hid it or when the view is scrolled so far back that the
// cursor line is off screen.
func (t *Terminal) Cursor() Cursor {
	row := t.cy + t.ViewOffset()
	return Cursor{X: t.cx, Y: row, Visible: t.modes.CursorVisible && row < t.ViewRows(), Style: t.cursor, Steady: t.cursorSteady}
}

// Row returns view row i (0 is the top).
func (t *Terminal) Row(i int) Row { return t.rowOf(t.lineAt(i)) }

func (t *Terminal) rowOf(l *line) Row {
	cells := l.cells
	if l.packed != nil {
		cells = t.packedCells(l)
	}
	if len(cells) > t.cols {
		cells = cells[:t.cols]
	}
	markColumns := len(cells)
	if markColumns > 0 && cells[markColumns-1].Attr&WideHead != 0 {
		markColumns--
		if background := cells[markColumns].BG; background != 0 {
			// Keep the boundary's background without changing retained history.
			cells = append([]Cell(nil), cells...)
			cells[markColumns] = Cell{BG: background}
		} else {
			cells = cells[:markColumns]
		}
	}
	marks := l.marks
	// Marks are sorted by column; those past a cut belong to cells that are
	// no longer shown.
	for len(marks) > 0 && int(marks[len(marks)-1].Col) >= markColumns {
		marks = marks[:len(marks)-1]
	}
	return Row{Cells: cells, Marks: marks, kitty: l.kitty, ID: l.id, Version: l.version, Used: min(l.used, len(cells)), Wrapped: l.wrapped, WrittenMillis: l.at}
}

func (t *Terminal) lineAt(i int) *line {
	h := t.activeHistory()
	return t.bufferLine(h.histCount - h.view + i)
}

func (h *historyRing) histAt(i int) *line { return h.hist[(h.histHead+i)%len(h.hist)] }

// lineHistoryBytes is what one line costs the history budget: its cell and mark
// backing arrays, its hyperlink slots and the line struct itself. len, not cap,
// would undercount the allocator's size class, so cap is what is counted.
func lineHistoryBytes(l *line) int {
	bytes := historyLineOverhead + cap(l.cells)*historyCellBytes + cap(l.marks)*historyMarkBytes
	if l.packed != nil {
		bytes += l.packed.bytes()
	}
	if l.kitty != nil {
		bytes += 24 + cap(*l.kitty)*12
	}
	if l.hyperlinks != nil {
		bytes += historyLinkOverhead + cap(*l.hyperlinks)*historyLinkBytes
	}
	return bytes
}

// historyBytes is the cost of every line now in the ring.
func (h *historyRing) historyBytes() int {
	bytes := 0
	for i := 0; i < h.histCount; i++ {
		bytes += lineHistoryBytes(h.histAt(i))
	}
	return bytes
}

// noteDropped records l as leaving the oldest end of the buffer. It continues
// the line dropped before it exactly when droppedWrapped is set, so the logical
// line numbers the gutter shows keep counting past it as if nothing had been
// dropped. See LogicalLineNumbers.
func (h *historyRing) noteDropped(t *Terminal, l *line) {
	h.historyTruncated = true
	if t.lineDroppedFn != nil {
		t.lineDroppedFn(l.id)
	}
	if h.droppedWrapped {
		h.droppedContinuations++
	}
	h.droppedWrapped = l.wrapped
}

// dropOldest gives back the oldest line, without touching the view: callers
// that add a line adjust the view themselves.
func (h *historyRing) dropOldest(t *Terminal) {
	l := h.hist[h.histHead]
	if t.images != nil {
		t.images.dropLine(l.id)
	}
	h.hist[h.histHead] = nil
	h.histBytes -= lineHistoryBytes(l)
	h.histHead = (h.histHead + 1) % len(h.hist)
	h.histCount--
	if h.histCount == 0 {
		h.histHead = 0
	}
	h.noteDropped(t, l)
	h.logicalNumbers.dropOldest()
	if h == &t.historyRing && t.main.saved.valid && t.main.saved.y < -h.histCount {
		t.main.saved.y = -h.histCount
	}
}

// historyBudget is the byte budget of the history: an explicit one if histBudget
// was set, else the default for the current line limit, so raising the limit
// raises the budget with it. An unlimited history has no byte budget.
func (t *Terminal) historyBudget() int {
	if t.histMax == UnlimitedScrollback {
		return int(^uint(0) >> 1)
	}
	if t.histBudget > 0 {
		return t.histBudget
	}
	return defaultHistoryBytesFor(t.histMax)
}

// trimHistory keeps the ring within its byte budget. The line limit alone
// cannot: a width change makes the same number of lines cost several times as
// much, and old lines keep the width they were written at.
func (h *historyRing) trimHistory(t *Terminal) {
	if t.histMax == UnlimitedScrollback {
		h.view = min(h.view, h.histCount)
		return
	}
	budget := t.historyBudget()
	for h.histBytes > budget && h.histCount > 0 {
		if h.histSpare == nil {
			h.histSpare = h.hist[h.histHead]
		}
		h.dropOldest(t)
	}
	h.view = min(h.view, h.histCount)
}

// SetDefaultCursor sets the shape the cursor takes until a program asks for
// its own with DECSCUSR: at construction, and after a reset. A cursor a program
// has styled keeps its shape. The change reaches the screen when it repaints.
func (t *Terminal) SetDefaultCursor(style CursorStyle) {
	if t.defaultCursor == style {
		return
	}
	t.defaultCursor = style
	if !t.cursorStyled {
		t.cursor = style
	}
	t.version++
}

// SetCursorFromProgram says whether a program may choose the cursor shape with
// DECSCUSR. With it off, the user's shape stands however a program asks; the
// shape a program already set is dropped at once, while a steady/blink request
// it made still holds.
func (t *Terminal) SetCursorFromProgram(fromProgram bool) {
	if t.cursorFromProgram == fromProgram {
		return
	}
	t.cursorFromProgram = fromProgram
	if !fromProgram && t.cursorStyled {
		t.cursor, t.cursorStyled = t.defaultCursor, false
	}
	t.version++
}

// Reset restores the power-on state and clears the screen. History stays.
func (t *Terminal) Reset() {
	t.parser = parser{}
	t.mainScreenCleared = false
	t.keypadRedraw = false
	t.scrollbackErased = false
	t.kitty = nil
	t.DiscardPendingImages()
	if t.images != nil {
		t.images.deleteAll()
	}
	t.altHistory = historyRing{}
	t.decoded = nil
	t.alt.saved, t.main.saved = savedCursor{}, savedCursor{}
	t.onAlt, t.scr = false, &t.main
	t.altMainX, t.altMainY = 0, 0
	t.pen = pen{}
	t.alt.lines = nil
	for i, l := range t.main.lines {
		t.main.lines[i] = t.recycle(l)
	}
	t.view, t.viewClip = 0, 0
	t.title = ""
	if t.programStatus.reset() {
		t.programStatusChanged()
	}
	t.generation++
	t.resetState()
	if t.screenClearedFn != nil {
		t.screenClearedFn()
	}
}

// resetState sets modes, cursor, margins and tabs to their defaults.
func (t *Terminal) resetState() {
	t.inputStartSet = false
	t.commandRunning = false
	t.promptActive, t.promptDrawing, t.promptWrote, t.promptStale = false, false, false, false
	t.promptRedraw, t.promptRedrawTail, t.promptRedrawTracking = false, false, false
	t.promptRedrawWrite, t.promptRedrawPrinted, t.promptRedrawReady, t.promptRedrawCommand, t.promptRedrawn = false, false, false, false, false
	t.dropPromptRows()
	t.commands.reset()
	t.setSync(false)
	t.cx, t.cy, t.pend = 0, 0, false
	t.crAtStart = false
	t.logSawCR = false
	t.logDirty = false
	t.top, t.bot = 0, t.rows-1
	t.charsets, t.gl = [4]charset{}, 0
	t.cursor, t.cursorSteady = t.defaultCursor, false
	t.cursorStyled = false
	// Alternate scroll starts on, as in VTE, kitty and Windows Terminal: a pager
	// or editor that did not ask for the mouse still scrolls with the wheel. A
	// program turns it off with 1007 reset.
	t.modes = Modes{CursorVisible: true, Autowrap: true, AlternateScroll: true}
	t.ResetKeyboard()
	t.tabs = defaultTabs(t.cols, nil)
	t.version++
}

func defaultTabs(cols int, old []bool) []bool {
	previous := len(old)
	var tabs []bool
	if cap(old) >= cols {
		tabs = old[:cols]
	} else {
		tabs = make([]bool, cols)
		copy(tabs, old)
	}
	for x := len(old); x < cols; x++ {
		tabs[x] = x > 0 && x%8 == 0
	}
	if previous > cols {
		clear(tabs[cols:cap(tabs)])
	}
	return tabs
}

func (t *Terminal) blankCell() Cell { return Cell{BG: t.pen.bg} }

// touch records that columns up to end have been written. Columns past it still
// hold the blank the line was recycled with, so pushHistory starts trimming
// there instead of at the row's width.
func (l *line) touch(end int) {
	if end > l.used {
		l.used = min(end, len(l.cells))
	}
}

// span hands out cells x..x+n to be written and records the row as written up
// to there. Cells past used are blank, so anything but a blank goes through
// here; a write that skips it leaves text the scrollback then trims away.
func (l *line) span(x, n int) []Cell {
	l.touch(x + n)
	return l.cells[x : x+n]
}

// fill writes cell over cells a..b-1. A blank that carries a background is
// content of its own, so the row counts as written up to b.
func (l *line) fill(a, b int, cell Cell) {
	if cell != (Cell{}) {
		l.touch(b)
	}
	cells := l.cells[a:b]
	for i := range cells {
		cells[i] = cell
	}
}

func (t *Terminal) blankLines(n int) []*line {
	lines := make([]*line, n)
	for i := range lines {
		lines[i] = t.allocLine()
	}
	return lines
}

func (t *Terminal) allocLine() *line { return t.recycle(&line{}) }

// recycle turns l into a fresh blank line of the current width, reusing its
// storage. Giving it a new ID keeps caches built from the old content honest.
func (t *Terminal) recycle(l *line) *line { return t.recycleWithBlank(l, t.blankCell()) }

func (t *Terminal) recycleWithBlank(l *line, blank Cell) *line {
	// A recycled row is written from column zero again, so it only has to lose
	// what it wrote: the cells past used are blank already. They can hold stale
	// cells when the row grows back over a width it had before, so the cells a
	// shorter slice never covered are cleared too.
	to := l.used
	if cap(l.cells) < t.cols {
		l.cells = make([]Cell, t.cols)
		to = 0
	} else {
		if t.cols > len(l.cells) {
			// The row grew back over a width it had before: the cells the
			// shorter slice never covered can still hold its old content.
			to = t.cols
		}
		l.cells = l.cells[:t.cols]
	}
	// The runtime zeroes cells faster than the blank-cell loop can store them.
	if blank == (Cell{}) {
		clear(l.cells[:to])
		l.used = 0
	} else {
		l.fill(0, len(l.cells), blank)
	}
	l.marks = l.marks[:0]
	l.kitty = nil
	l.hyperlinks = nil
	l.wrapped, l.reflowed = false, false
	l.at = 0
	t.nextID++
	l.id = t.nextID
	t.nextLogical++
	l.logical = t.nextLogical
	l.version = 0
	return l
}

// pushScreenToHistory moves the content a main-screen erase would wipe into the
// history, up to the last row that holds any. The blank rows below it would only
// add empty lines to the scrollback for every clear. Each screen row takes a
// fresh identity afterwards, so the history keeps its images and the caches
// built from the old rows cannot paint over the new blank ones.
func (t *Terminal) pushScreenToHistory() {
	t.logicalNumbers.valid = false // the rows are recycled in place below
	lines := t.scr.lines
	last := -1
	for y, l := range lines {
		if t.lineHasContent(l) {
			last = y
		}
	}
	if t.images != nil {
		for _, placement := range t.images.placements {
			row, ok := t.mainLineRow(placement.LineID)
			if !ok {
				continue
			}
			if bottom := row + t.imageSpanRows(placement) - 1; bottom >= 0 {
				last = max(last, bottom)
			}
		}
	}
	screenPush := min(last, len(lines)-1)
	command := t.commandOutputOnErasedRows(screenPush)
	for y := 0; y <= screenPush; y++ {
		l := lines[y]
		t.historyRing.pushHistory(t, l)
		t.shiftSavedHistory()
		lines[y] = t.recycle(l)
	}
	if command != nil {
		command.output = lines[0].logical
		command.resolved = false
		t.commands.changed()
	}
	if extra := last - (len(lines) - 1); extra > 0 && t.histMax != 0 {
		if t.histMax > 0 {
			extra = min(extra, t.histMax)
		}
		for range extra {
			t.historyRing.pushHistory(t, t.allocLine())
			t.shiftSavedHistory()
		}
	}
}

// shiftSavedHistory keeps a saved cursor whose row already moved into
// scrollback (negative y) pointing at that same history row after another line
// is pushed into history by output or a screen clear.
func (t *Terminal) shiftSavedHistory() {
	if t.main.saved.valid && t.main.saved.y < 0 {
		t.main.saved.y = max(t.main.saved.y-1, -t.histCount)
	}
}

// lineHasContent reports whether a row holds something a clear would destroy: a
// character other than a space, a tab, a combining mark, or an image anchored to it.
// A background color alone is not content, as in Windows Terminal.
func (t *Terminal) lineHasContent(l *line) bool {
	for i := range min(l.cellCount(), t.cols) {
		c := l.cellAt(i)
		if c.R != 0 && c.R != ' ' || c.tab != 0 {
			return true
		}
	}
	if len(l.marks) != 0 {
		return true
	}
	return t.images != nil && t.images.hasLine(l.id)
}

// historyUsed returns how many leading cells of l carry content worth storing
// in history, starting from limit. Trailing unwritten cells are always dropped.
// On a hard-ended line (!l.wrapped), trailing plain spaces with default
// background, no attributes, no hyperlink and no combining mark render and copy
// identically to unwritten cells, so dropping them stops space-padded output
// from spending the history budget on blanks.
func (l *line) historyUsed(limit int) int {
	used := min(limit, l.cellCount())
	minUsed := 0
	if len(l.marks) > 0 {
		minUsed = int(l.marks[len(l.marks)-1].Col) + 1
	}
	for used > minUsed {
		c := l.cellAt(used - 1)
		if l.hyperlinkAt(used-1) != 0 {
			break
		}
		if c == (Cell{}) {
			used--
			continue
		}
		if !l.wrapped && c.R == ' ' && c.BG == 0 && c.Attr == 0 {
			used--
			continue
		}
		break
	}
	return used
}

// historyCellCapExcess reports whether a slice of capacity have is too
// oversized for need cells to be kept in history without inflating the byte
// budget. The slack accommodates Go's allocator size-class rounding and minor
// line-length jitter so steady-width recycling still allocates nothing.
func historyCellCapExcess(have, need int) bool {
	if need == 0 {
		return have > 32
	}
	return have > need+need/2+32
}

// growHistory expands a full ring, keeping the oldest line first.
func (h *historyRing) growHistory(t *Terminal) {
	capacity := h.nextHistoryCapacity(len(h.hist)+1, t.histMax)
	grown := make([]*line, capacity)
	for i := 0; i < h.histCount; i++ {
		grown[i] = h.histAt(i)
	}
	h.hist = grown
	h.histHead = 0
}

// pushHistory appends a copy of l, without its trailing blanks, to the
// history. When the ring is full the oldest line's storage is reused; when the
// byte budget is reached the oldest lines are dropped. An unlimited history
// grows instead of evicting anything.
func (h *historyRing) pushHistory(t *Terminal, l *line) {
	h.scrolled++
	if t.histMax == 0 {
		// Nothing is retained, so the line is dropped as it leaves the screen.
		if t.images != nil {
			t.images.dropLine(l.id)
		}
		h.noteDropped(t, l)
		return
	}
	used := l.historyUsed(l.used)
	if h.histCount == len(h.hist) && (t.histMax == UnlimitedScrollback || h.histCount < t.histMax) {
		h.growHistory(t)
	}
	var dst *line
	if h.histCount == len(h.hist) {
		dst = h.hist[h.histHead]
		h.dropOldest(t)
	} else if h.histSpare != nil {
		dst, h.histSpare = h.histSpare, nil
	} else {
		dst = &line{}
	}
	if !dst.pack(l.cells[:used]) {
		dst.packed = nil
		if cap(dst.cells) < used || historyCellCapExcess(cap(dst.cells), used) {
			dst.cells = make([]Cell, used)
		}
		dst.cells = dst.cells[:used]
		copy(dst.cells, l.cells)
	}
	dst.used = used
	if len(l.marks) == 0 {
		dst.marks = nil
	} else {
		dst.marks = append(dst.marks[:0], l.marks...)
	}
	dst.kitty = copyKittyCells(l.kitty, used)
	if used > 0 && l.hyperlinks != nil {
		links := append([]uint32(nil), (*l.hyperlinks)[:used]...)
		dst.hyperlinks = &links
	} else {
		dst.hyperlinks = nil
	}
	dst.wrapped, dst.reflowed, dst.id, dst.logical, dst.version, dst.at = l.wrapped, l.reflowed, l.id, l.logical, l.version, l.at
	h.hist[(h.histHead+h.histCount)%len(h.hist)] = dst
	h.histCount++
	h.histBytes += lineHistoryBytes(dst)
	if h.view > 0 {
		// Keep the same content in view while new lines arrive.
		h.view++
	}
	h.trimHistory(t)
	h.view = min(h.view, h.histCount)
}

// popHistory removes the newest history line and returns it widened to the
// current column count.
func (t *Terminal) popHistory() *line {
	last := (t.histHead + t.histCount - 1) % len(t.hist)
	h := t.hist[last]
	t.scrolled--
	t.hist[last] = nil
	t.histCount--
	t.histBytes -= lineHistoryBytes(h)
	if t.histCount == 0 {
		t.histHead = 0
	}
	l := &line{cells: h.appendCells(make([]Cell, 0, max(t.cols, h.cellCount())), h.cellCount()), marks: append([]Mark(nil), h.marks...),
		wrapped: h.wrapped, reflowed: h.reflowed, id: h.id, logical: h.logical, version: h.version, at: h.at}
	l.kitty = copyKittyCells(h.kitty, t.cols)
	if h.hyperlinks != nil {
		links := append([]uint32(nil), (*h.hyperlinks)...)
		l.hyperlinks = &links
	}
	t.fitCols(l)
	l.used = len(l.cells)
	t.view = min(t.view, t.histCount)
	return l
}

func (t *Terminal) clearHistory() {
	h := t.clearableHistory()
	h.discardHistory(t)
	// An explicit clear starts a new history. Reducing the limit to zero
	// also discards every row, but leaves the truncation visible.
	h.historyTruncated = false
}

func (h *historyRing) discardHistory(t *Terminal) {
	if t.images != nil {
		for i := 0; i < h.histCount; i++ {
			t.images.dropLine(h.histAt(i).id)
		}
	}
	// The cleared lines leave from the oldest end in order, like dropOldest's
	// do, so the logical line numbers keep counting past them the same way.
	for i := 0; i < h.histCount; i++ {
		h.noteDropped(t, h.histAt(i))
	}
	h.logicalNumbers.valid = false
	h.histSpare = nil
	if h == &t.historyRing {
		t.reflow = reflow{}
	}
	t.decoded = nil
	clear(h.hist)
	t.viewClip = 0
	h.hist, h.histHead, h.histCount, h.histBytes, h.view = nil, 0, 0, 0, 0
	if h == &t.historyRing && t.main.saved.valid && t.main.saved.y < 0 {
		t.main.saved.y = 0
	}
}

// index moves the cursor down one line, scrolling at the bottom margin.
func (t *Terminal) index() {
	t.crAtStart = false
	switch {
	case t.cy == t.bot:
		t.scrollUp(1)
	case t.cy < t.rows-1:
		t.cy++
	}
}

// reverseIndex moves the cursor up one line, scrolling at the top margin.
func (t *Terminal) reverseIndex() {
	t.crAtStart = false
	switch {
	case t.cy == t.top:
		t.scrollDown(1)
	case t.cy > 0:
		t.cy--
	}
}

// scrollUp scrolls the scroll region up by n, pushing lines that leave the top
// of the active screen into its own history.
func (t *Terminal) scrollUp(n int) {
	t.rotate(t.top, t.bot, n, true, t.top == 0 && (!t.onAlt || t.alternateScrollback))
}

func (t *Terminal) scrollDown(n int) { t.rotate(t.top, t.bot, n, false, false) }

// rotate scrolls lines top..bottom by n, filling the vacated lines with blanks.
func (t *Terminal) rotate(top, bottom, n int, up, toHistory bool) {
	t.crAtStart = false
	n = min(n, bottom-top+1)
	lines := t.scr.lines
	for k := 0; k < n; k++ {
		if up {
			l := lines[top]
			if toHistory {
				t.activeHistory().pushHistory(t, l)
				if !t.onAlt {
					t.shiftSavedHistory()
				}
			} else if t.images != nil {
				t.images.dropLine(l.id)
			}
			copy(lines[top:bottom], lines[top+1:bottom+1])
			lines[bottom] = t.recycle(l)
		} else {
			l := lines[bottom]
			if t.images != nil {
				t.images.dropLine(l.id)
			}
			copy(lines[top+1:bottom+1], lines[top:bottom])
			lines[top] = t.recycle(l)
		}
	}
	t.version++
}

// Resize changes the grid size. A new width reflows the main screen and its
// history (see reflowMain); the alternate screen, which its program redraws,
// truncates or pads. Shrinking pushes the lines above the cursor into the
// history, growing pulls them back, so a shell that redraws its prompt keeps
// its place.
func (t *Terminal) Resize(cols, rows int) {
	cols = clampInt(cols, 1, maxCols)
	rows = clampInt(rows, 1, maxRows)
	if cols == t.cols && rows == t.rows {
		return
	}
	t.viewClip = 0
	// A shell idle at an empty prompt repaints it on SIGWINCH; the repaint is
	// not new output. Check before the resize moves the cursor or clears the
	// input start that tells us the prompt is empty.
	atPrompt := !t.onAlt && (t.inputEmpty(true) || t.promptRedraw && t.promptActive)
	t.decoded = nil
	oldCols, oldRows := t.cols, t.rows
	t.cols = cols
	if cols != oldCols {
		t.inputStartSet = false // reflow moves the line the shell is editing
		t.main.saved.pend = false
		t.alt.saved.pend = false
	}
	t.tabs = defaultTabs(cols, t.tabs[:min(oldCols, cols)])
	if cols != oldCols {
		if t.isolatedScreenReflow && !t.onAlt {
			t.reflowMainIsolated()
		} else {
			t.reflowMain(rows == oldRows)
		}
	}

	cursor := &t.cy
	if t.onAlt {
		// While the alternate screen owns the live cursor, anchor main-screen
		// row resizes to the main cursor captured when enterAlt ran rather than
		// an unrelated older saved cursor left behind before ?47h / ?1047h
		// (#2693).
		t.resizeLines(&t.main, rows, &t.altMainY, true, false)
		t.resizeLines(&t.alt, rows, cursor, false, false)
	} else {
		t.resizeLines(&t.main, rows, cursor, true, t.isolatedScreenReflow)
		// Newly exposed rows carry the active erase color even before
		// mode 47 first reveals the alternate grid.
		if t.alt.lines == nil && rows > oldRows && t.pen.bg != 0 {
			t.alt.lines = make([]*line, oldRows)
			for i := range t.alt.lines {
				t.alt.lines[i] = t.recycleWithBlank(&line{}, Cell{})
			}
		}
		if t.alt.lines != nil {
			t.resizeLines(&t.alt, rows, nil, false, false)
		}
	}
	t.rows = rows
	// A single unbroken stream can span the entire history. Do not
	// retain scratch for such a run once the resize is complete.
	if max(cap(t.reflow.cells), cap(t.reflow.glyphs), cap(t.reflow.styles)) > 2*cols*rows || cap(t.reflow.lines) > 2*(t.histCount+rows) {
		t.reflow = reflow{}
	}
	// DECSTBM sets vertical margins only, so a column-only resize keeps the
	// active scroll region and any pinned footer rows below t.bot intact (#3848).
	if rows != oldRows {
		t.top, t.bot = 0, rows-1
	}
	t.cx = min(t.cx, cols-1)
	t.cy = clampInt(t.cy, 0, rows-1)
	t.pend = false
	t.view = min(t.view, t.histCount)
	t.promptRedraw = atPrompt
	if !atPrompt {
		t.promptRedrawTail = false
	}
	t.version++
	t.reflowEpoch++
}

// resizeLines adapts one buffer to the new row count (and the already updated
// column count). cursorY, when set, is the cursor row to keep on screen.
func (t *Terminal) resizeLines(s *screen, rows int, cursorY *int, useHistory, isolated bool) {
	for _, l := range s.lines {
		t.fitCols(l)
	}
	switch {
	case rows < len(s.lines):
		drop := 0
		if cursorY != nil {
			*cursorY = clampInt(*cursorY, 0, len(s.lines)-1)
			drop = max(0, *cursorY-(rows-1))
		}
		if useHistory {
			for _, l := range s.lines[:drop] {
				t.historyRing.pushHistory(t, l)
			}
		} else if t.images != nil {
			for _, l := range s.lines[:drop] {
				t.images.dropLine(l.id)
			}
		}
		if t.images != nil {
			for _, l := range s.lines[drop+rows:] {
				t.images.dropLine(l.id)
			}
		}
		next := make([]*line, rows)
		copy(next, s.lines[drop:])
		s.lines = next
		if cursorY != nil {
			*cursorY -= drop
		}
		if s.saved.valid && cursorY != &s.saved.y {
			s.saved.y -= drop
			if useHistory {
				s.saved.y = max(s.saved.y, -t.histCount)
			} else {
				s.saved.y = max(s.saved.y, 0)
			}
		}
	case rows > len(s.lines):
		// New rows go below the screen, which is what a shrink that dropped
		// blank rows below the cursor left to put back. History comes back only
		// when the cursor is on the bottom row, where a shrink had pushed the
		// rows above it into history; pulling it with the cursor anywhere else
		// would move the live content, such as a screen a shell has cleared,
		// back under the reader while a side panel toggles.
		pulled := 0
		if cursorY != nil {
			*cursorY = clampInt(*cursorY, 0, len(s.lines)-1)
			if useHistory && !isolated && *cursorY == len(s.lines)-1 {
				pulled = min(rows-len(s.lines), t.histCount)
			}
		}
		next := make([]*line, 0, rows)
		for i := 0; i < pulled; i++ {
			next = append(next, nil)
		}
		for i := pulled - 1; i >= 0; i-- {
			next[i] = t.popHistory()
		}
		next = append(next, s.lines...)
		for len(next) < rows {
			next = append(next, t.allocLine())
		}
		s.lines = next
		if cursorY != nil {
			*cursorY += pulled
		}
		if s.saved.valid && cursorY != &s.saved.y {
			s.saved.y += pulled
			if useHistory {
				s.saved.y = max(s.saved.y, -t.histCount)
			} else {
				s.saved.y = max(s.saved.y, 0)
			}
		}
	}
}

// fitCols makes l exactly as wide as the terminal.
func (t *Terminal) fitCols(l *line) {
	l.unpack()
	if l.kitty != nil && len(*l.kitty) != t.cols {
		l.kitty = copyKittyCells(l.kitty, t.cols)
	}
	changed := false
	switch {
	case len(l.cells) > t.cols:
		if l.used > t.cols {
			changed = true
		}
		l.cells = l.cells[:t.cols]
		for len(l.marks) > 0 && int(l.marks[len(l.marks)-1].Col) >= t.cols {
			l.marks = l.marks[:len(l.marks)-1]
			changed = true
		}
		if l.cells[t.cols-1].Attr&WideHead != 0 { // its tail was cut off
			l.orphan(t.cols - 1)
			changed = true
		}
	case len(l.cells) < t.cols:
		if cap(l.cells) >= t.cols {
			old := len(l.cells)
			l.cells = l.cells[:t.cols]
			clear(l.cells[old:])
		} else {
			grown := make([]Cell, t.cols)
			copy(grown, l.cells)
			l.cells = grown
		}
	default:
		l.fitHyperlinks(t.cols)
		return
	}
	l.used = min(l.used, len(l.cells))
	l.fitHyperlinks(t.cols)
	if changed {
		l.version++
	}
}

// eraseRange blanks cells a..b-1 of l with the current background, repairing
// any double-width character the cut splits.
func (t *Terminal) eraseRange(l *line, a, b int) {
	a, b = max(a, 0), min(b, t.cols)
	if a >= b {
		return
	}
	if t.images != nil {
		t.images.erase(l.id, a, b)
		if row, ok := t.screenRow(l.id); ok && t.images.bound > 0 {
			t.clearCellImages(row, a, b)
		}
	}
	l.dropMarks(a, b)
	l.fill(a, b, t.blankCell())
	if l.hyperlinks != nil {
		clear((*l.hyperlinks)[a:b])
		if a == 0 && b == t.cols {
			l.hyperlinks = nil
		}
	}
	t.repairWide(l, a-1)
	t.repairWide(l, b)
	l.version++
	// Erasing is a write too: the line's current (blank) content was produced
	// now, so it must not keep the time of what it used to hold. A line nothing
	// has ever been written to stays unstamped.
	if t.clock != nil && (l.at != 0 || l.used != 0) {
		l.at = t.clockNow()
	}
}

// repairWide blanks the orphan half of a double-width character at x.
func (t *Terminal) repairWide(l *line, x int) {
	if x < 0 || x >= len(l.cells) {
		return
	}
	switch c := &l.cells[x]; {
	case c.Attr&WideTail != 0 && (x == 0 || l.cells[x-1].Attr&WideHead == 0):
		l.orphan(x)
	case c.Attr&WideHead != 0 && (x+1 >= len(l.cells) || l.cells[x+1].Attr&WideTail == 0):
		l.orphan(x)
	}
}

// orphan blanks cell x, keeping its background, and drops its marks.
func (l *line) orphan(x int) {
	l.cells[x] = Cell{BG: l.cells[x].BG}
	if l.hyperlinks != nil {
		(*l.hyperlinks)[x] = 0
	}
	l.dropMarks(x, x+1)
}

// dropMarks removes the combining marks attached to cells a..b-1.
func (l *line) dropMarks(a, b int) {
	if len(l.marks) == 0 {
		return
	}
	kept := l.marks[:0]
	for _, m := range l.marks {
		if int(m.Col) < a || int(m.Col) >= b {
			kept = append(kept, m)
		}
	}
	l.marks = kept
}

// text returns the characters of l, trailing blanks trimmed.
func (l *line) text(cols int) string {
	n := min(l.cellCount(), cols)
	runes := make([]rune, 0, n)
	m := 0
	for x := range n {
		c := l.cellAt(x)
		if c.Attr&WideTail != 0 {
			continue
		}
		if c.R == 0 {
			runes = append(runes, ' ')
		} else {
			runes = append(runes, c.R)
		}
		for m < len(l.marks) && int(l.marks[m].Col) < x {
			m++
		}
		for k := m; k < len(l.marks) && int(l.marks[k].Col) == x; k++ {
			runes = append(runes, l.marks[k].R)
		}
	}
	for len(runes) > 0 && runes[len(runes)-1] == ' ' {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

// RowText is the text of view row i with trailing spaces removed.
func (t *Terminal) RowText(i int) string { return t.lineAt(i).text(t.cols) }

// AppendCellText appends the text of cells [from, to) of view row y to dst, the
// way RowText writes a row but over an exact range and without trimming: an
// empty cell reads as a space, the tail of a wide character adds nothing and
// combining marks follow the cell they belong to. ok is false when the range
// lies outside the row or starts or ends inside a wide character.
func (t *Terminal) AppendCellText(dst []byte, y, from, to int) ([]byte, bool) {
	if y < 0 || y >= t.ViewRows() || from < 0 || from > to || to > t.cols {
		return dst, false
	}
	l := t.lineAt(y)
	cell := func(x int) Cell {
		if x < l.cellCount() {
			return l.cellAt(x)
		}
		return Cell{}
	}
	if from < to && cell(from).Attr&WideTail != 0 || to < t.cols && from < to && cell(to).Attr&WideTail != 0 {
		return dst, false
	}
	for x := from; x < to; x++ {
		c := cell(x)
		if c.Attr&WideTail != 0 {
			continue
		}
		r := c.R
		if r == 0 {
			r = ' '
		}
		dst = utf8.AppendRune(dst, r)
		for _, mark := range l.marks {
			if int(mark.Col) == x {
				dst = utf8.AppendRune(dst, mark.R)
			}
		}
	}
	return dst, true
}

// Text is the whole view as lines of text, trailing empty lines removed.
func (t *Terminal) Text() string {
	rows := make([]string, t.rows)
	last := -1
	for i := range rows {
		rows[i] = t.RowText(i)
		if rows[i] != "" {
			last = i
		}
	}
	out := ""
	for i := 0; i <= last; i++ {
		if i > 0 {
			out += "\n"
		}
		out += rows[i]
	}
	return out
}

// AppendRetainedText appends the visible text retained by the active terminal
// buffer to dst and returns the extended slice. Local scrollback is
// included in chronological order. Soft-wrapped rows are joined; hard line
// breaks are preserved; trailing empty rows are omitted. Concealed cells are
// exported as spaces rather than leaking their contents.
func (t *Terminal) AppendRetainedText(dst []byte) []byte {
	return t.appendRetainedText(dst, nil, false)
}

// AppendRetainedTextWithTimestamps appends the visible text retained by the
// active terminal buffer, prefixing each timestamped logical line with the
// local date and time it was written, with milliseconds when millis is set.
// Soft-wrapped rows stay joined.
func (t *Terminal) AppendRetainedTextWithTimestamps(dst []byte, millis bool) []byte {
	return t.appendRetainedText(dst, time.Local, millis)
}

func (t *Terminal) appendRetainedText(dst []byte, timestampZone *time.Location, millis bool) []byte {
	start := len(dst)
	var written int64
	for index := 0; index < t.bufferLineCount(); index++ {
		line := t.bufferLine(index)
		if timestampZone != nil && !t.onAlt && t.lineHead(index) {
			written = line.at
		}
		lineStart := len(dst)
		mark := 0
		for column := range min(t.cols, line.cellCount()) {
			cell := line.cellAt(column)
			if cell.Attr&WideTail != 0 {
				continue
			}
			value := cell.R
			if value == 0 || cell.Attr&Hidden != 0 {
				value = ' '
			}
			dst = utf8.AppendRune(dst, value)
			for mark < len(line.marks) && int(line.marks[mark].Col) < column {
				mark++
			}
			if cell.Attr&Hidden == 0 {
				for mark < len(line.marks) && int(line.marks[mark].Col) == column {
					dst = utf8.AppendRune(dst, line.marks[mark].R)
					mark++
				}
			}
		}
		for len(dst) > lineStart && dst[len(dst)-1] == ' ' {
			dst = dst[:len(dst)-1]
		}
		// Wait for the first visible text of the logical line. A blank or
		// entirely concealed line must not produce a timestamp on its own.
		if written != 0 && len(dst) > lineStart {
			const secondsLayout = time.DateTime + " "
			const millisLayout = time.DateTime + ".000 "
			layout := secondsLayout
			if millis {
				layout = millisLayout
			}
			var scratch [len(millisLayout)]byte
			prefix := time.UnixMilli(written).In(timestampZone).AppendFormat(scratch[:0], layout)
			dst = slices.Insert(dst, lineStart, prefix...)
			written = 0
		}
		if !line.wrapped {
			dst = append(dst, '\n')
		}
	}
	for len(dst) > start && dst[len(dst)-1] == '\n' {
		dst = dst[:len(dst)-1]
	}
	return dst
}

// SetClockMillis makes the terminal remember when each line is written: now
// returns unix milliseconds and is called at most once per Write, not per line
// or character.
// A line that is written over takes the time of that write, so a program that
// repaints the screen in place moves its rows' times forward instead of leaving
// them at the time each row first appeared. A nil clock stops recording and
// costs one nil check per printed run. Lines keep their time when they scroll
// into the history.
func (t *Terminal) SetClockMillis(now func() int64) {
	t.clock = now
	t.clockValid = false
}

// LineNumber is the 1-based number of view row i among every line the main
// screen has produced since the terminal started. It keeps counting as the
// history drops its oldest lines, and is not meaningful on the alternate
// screen.
func (t *Terminal) LineNumber(i int) uint64 {
	h := t.activeHistory()
	return h.scrolled - uint64(h.view) + uint64(i) + 1
}

// LineHasContent reports whether a retained line holds more than blank cells.
func (t *Terminal) LineHasContent(line uint64) bool {
	base := t.lineBase()
	return line >= base && line-base < uint64(t.bufferLineCount()) && t.lineHasContent(t.bufferLine(int(line-base)))
}

// LineID returns the ID of the retained line numbered line, in the numbering
// LineNumber and RetainedFrom use. Unlike Row it finds lines in the history as
// well as on the screen, so an owner can follow a run of lines it wrote while
// the reader looks somewhere else. ok is false for a line number the retained
// buffer no longer holds.
func (t *Terminal) LineID(line uint64) (uint64, bool) {
	base := t.lineBase()
	if line < base || line-base >= uint64(t.bufferLineCount()) {
		return 0, false
	}
	return t.bufferLine(int(line - base)).id, true
}

// clockNow is the time stamped on lines written by the current Write. Asking
// the clock once keeps a burst of lines on the same millisecond and keeps the clock
// out of the per-character paths, which call stamp for every rune they print.
func (t *Terminal) clockNow() int64 {
	if !t.clockValid {
		t.clockAt, t.clockValid = t.clock(), true
	}
	return t.clockAt
}

// stamp records when the content of l was written. Overwriting a line moves its
// time forward: a full-screen program on the main screen writes its rows again
// every refresh, and the gutter must not report the time a row first appeared
// for content that has since been replaced.
func (t *Terminal) stamp(l *line) {
	if t.clock != nil {
		l.at = t.clockNow()
	}
}
