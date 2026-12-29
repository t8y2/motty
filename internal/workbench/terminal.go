package workbench

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/autofill"
	"motty/internal/charset"
	"motty/internal/cmdhistory"
	"motty/internal/i18n"
	"motty/internal/sessionlog"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
	"motty/internal/termoutput"
	"motty/internal/termsize"
	"motty/internal/trigger"
	layoutcore "motty/internal/workspace"
	"motty/internal/x11fwd"
)

// Shell is what the workbench needs from a remote shell. *sshconn.Shell
// satisfies it; tests stand in for the network with their own.
type Shell interface {
	// Drain appends the output received since the last call to dst.
	Drain(dst []byte) []byte
	// WatchOutput hands this shell's output wakes to fn until called with nil.
	// fn may run on the reader goroutine and must not block. Bytes already
	// waiting are reported before WatchOutput returns.
	WatchOutput(fn func())
	// Write queues input for the shell and reports whether it was accepted.
	Write(p []byte) bool
	// Resize tells the pty the terminal size: the grid in cells and the text
	// area in device pixels. A transport whose protocol carries only cells, as
	// mosh and telnet do, ignores the pixels.
	Resize(size termsize.Size)
	// Done is closed once the shell has ended and all its output is drainable.
	Done() <-chan struct{}
	// Err says why the shell ended; nil for a clean exit.
	Err() error
	Close()
}

// isolatedScreenReflowShell reports whether shell's host reflows its screen
// independently of the terminal's scrollback, as ConPTY does.
func isolatedScreenReflowShell(shell Shell) bool {
	if reporter, ok := shell.(interface{ IsolatedScreenReflow() bool }); ok {
		return reporter.IsolatedScreenReflow()
	}
	return false
}

// predictedInput is a shell whose transport reports which input the server has
// applied and whether the link has been heard from recently. The prediction
// overlay uses it to tell "the keystroke is still on its way" from "the server
// applied it and chose not to echo"; a shell that does not implement it keeps
// the SSH echo timing.
type predictedInput interface {
	LastInputID() uint64
	AckedInputID() uint64
	LinkAlive() bool
}

// scrollbackLines is how much history each terminal keeps above its screen.
const scrollbackLines = 5000

// terminalScrollbackUnlimited is the setting value for a terminal that keeps
// every main-screen history line until it is closed.
const terminalScrollbackUnlimited = term.UnlimitedScrollback

// announcement tracks local terminal messages so each is written once however
// often the connection reports its status.
type announcement uint8

const (
	toldNothing announcement = iota
	toldBanner
	toldEnded
)

// terminal is one session's screen and the shell behind it. Everything here is
// touched only on the window thread: output arrives through Drain, input leaves
// through Write, and neither blocks.
type terminal struct {
	commandDraft      *ui.Field
	draftRecall       *draftRecall
	commandFilter     terminalCommandFilter
	expect            *expectRun
	expectResult      string
	expectResultUntil time.Duration
	expectGuard       bool // after handoff, ignore stale automation until the next manual submission
	screen            *term.Terminal
	safety            func(*terminal, injectionInput) bool
	safetyOwner       func() bool
	approvalToken     uint64
	approvalBytes     []byte
	shellInputCapture []injectionInput
	// commandView owns only the optional presentation of shell command blocks.
	// screen remains the source of every cell and every live-screen coordinate.
	commandView terminalCommandView
	// promptBlocks enables the screen-based command block fallback for a
	// shell that reports no OSC 133 markers; promptMenu restricts its bare
	// prompt shapes because the server may show a bastion menu, not a shell.
	promptBlocks bool
	promptMenu   bool
	shell        Shell
	rx           []byte // scratch for draining output
	// shellSize is the size the shell was last told, wantCols and wantRows the
	// grid a prompt's redraw is waiting for; see resizeShell. The pixels are
	// computed when the size is told, so a font or display-scale change is
	// carried even when the grid stays the same.
	shellSize              termsize.Size
	wantCols, wantRows     int
	shellWaiting           bool
	shellSyncWhenHidden    bool
	shellScrollRegionReset bool
	shellWaitAt            time.Time
	// encoding is the remote charset of this shell; empty is UTF-8. decoder
	// streams its bytes to UTF-8, keeping a partial multibyte character until
	// the next read completes it. It is nil for a UTF-8 shell.
	encoding         string
	decoder          *charset.Decoder
	encodingHintFmt  string
	encodingHintKey  string
	encodingHintText string
	// backspace is the byte the Backspace key sends: DEL unless the session's
	// host chose Ctrl+H. Zero is that default, which a terminal with no session
	// of its own (the AI CLI sign-in) sends.
	backspace backspaceKey
	// enterCRLF says the host's Enter sends CR LF instead of CR. Every line
	// break in input the terminal sends for the user, pasted ones included,
	// uses it.
	enterCRLF bool
	// pumpBudget is the window-thread time a Wake may spend parsing this
	// terminal's output; see pumpBudget.
	pumpBudget time.Duration
	// zmodemTail is the last bytes of output, in case a transfer header is cut
	// between two reads. transferLeftover is output that followed the end of
	// this terminal's transfer and belongs on the screen.
	zmodemTail       []byte
	transferLeftover []byte
	// transferHoldsInput is set while a file transfer owns this shell. What the
	// user types, and anything else that would write through send, waits until
	// the transfer ends. The transfer itself writes straight to the shell.
	transferHoldsInput bool
	// pasteQueue is the remaining lines of a line-by-line paste; see
	// paste_queue.go.
	pasteQueue            terminalPasteQueue
	broadcastPasteBypass  bool
	pendingBroadcastPaste injectionInput
	broadcastPasteLine    bool
	safetyDraftOwner      func(draft string, known, start bool)
	safetyCapture         []byte
	safetyUnknown         bool

	told announcement
	// probeRefusalTold records that the user was told this host was confined
	// to an interactive session after the server refused its probes, so a
	// close that follows does not repeat the notice.
	probeRefusalTold bool
	// noShellTold records that a keystroke into a tab with no shell has already
	// been explained, so the status line is not rewritten on every key.
	noShellTold           bool
	skippedEndpoint       sshconn.Endpoint
	skippedRole           sshconn.EndpointRole
	skipsTold             int
	live                  bool             // the shell has spoken, or ended: the screen is the page to show
	inputSent             bool             // the user, or an autofill answer, wrote to the shell: it did not end on its own
	ended                 bool             // the shell finished, or never started
	endedClean            bool             // it finished with no error: a clean exit, as an exit status of zero
	endedByInput          bool             // that clean exit came right after the user's own input, not from an idle logout
	lastShellInput        time.Duration    // when input last went to the shell from noteShellInput; -1 until one does
	shellOpened           time.Duration    // when the shell was asked for, to give a silent one up
	opening               chan shellResult // a shell being opened in the background, until pump collects it
	adbRecordingTail      []byte           // incomplete directory report prefix held across recording chunks
	adbPromptID           string           // last verified prompt, including its redraws
	startupText           []byte           // printable text committed before the first local shell attaches
	followPath            string           // latest shell directory awaiting a safe attached file panel
	followSeq             uint64           // names that report, so a kept one is applied once
	reportedHome          string           // home reported by this shell, in the same path form as cwd
	reportedDirectory     term.Cwd         // last report accepted from this shell, rather than a running program
	directoryConfirmed    bool             // reportedDirectory is still current while editing this prompt
	promptReady           bool
	promptStarted         bool
	promptDirty           bool
	promptVersion         uint64        // invalidates a reverse navigation while its directory is being listed
	inputScreenVersion    uint64        // screen before the latest input; a plain prompt needs a later echo
	inputLineID           uint64        // live cursor row ID before the latest input
	inputLineVersion      uint64        // live cursor row content version before the latest input
	execAltExit           altExitState  // tracks whether latest full-screen input was a clean exit key/chord with no trailing typeahead
	execLeftAltAfterInput bool          // AltScreen exited immediately after a clean exit key/chord with no newer input
	execInFullScreen      bool          // previous output left fullScreenMode() active
	execDirtyBeforeAlt    bool          // promptDirty or execPendingText was already set when fullScreenMode() started
	execInputBufferGen    uint64        // BufferGeneration when the latest shell input was sent
	lastShellOutput       time.Duration // when this shell last wrote output; see execPromptReady
	execInputSeq          uint64        // increments on every noteShellInput; see finishExecShell
	lastInputRaw          bool          // the last accepted input came from terminal_send
	execInputPending      bool          // shell input has not yet been reliably acknowledged
	execPendingText       bool          // unacknowledged input (typing, paste, Tab, or history recall) could leave text on the line
	execPendingLiteral    bool          // unacknowledged printable or pasted input has not been erased or echoed back to empty
	execPendingCols       int           // net unacknowledged typed rune count on an initially clean prompt; -1 when unknown
	execInputSawText      bool          // prompt input became non-empty while execInputPending
	execEditedAtPrompt    bool          // current dirty line started from a proven clean empty prompt
	execRowEchoed         bool          // live prompt row content changed after the latest input
	execSentCtrlL         bool          // latest input slice was a standalone Ctrl-L (0x0c)
	execPromptReadyChunk  bool          // token-bound OSC 133;B fired during the current remote output write
	execInputClearOnly    bool          // Ctrl-L was sent without unacknowledged text-inserting input
	execClearNeedEcho     bool          // Ctrl-L followed unacknowledged control/nav input and requires a redraw echo
	execClearEchoed       bool          // live prompt row changed or screen cleared after Ctrl-L was sent
	execClearPrompt       string        // trimmed prompt before cursor when Ctrl-L was sent
	knownPrompt           string        // trimmed prompt text observed while the owning shell was cleanly idle
	knownPromptTokenEmpty bool          // InputEmpty held when knownPrompt was captured (false on ConPTY col-0 133;B)
	promptReturned        bool          // token-bound OSC 133;B has arrived since the last command start or submit
	execCommandEnded      bool          // an active command finished via OSC 133;D before the next 133;A
	execNewPrompt         bool          // OSC 133;A started a fresh prompt after a command ended
	folderToken           string
	folderIntegrationSeen bool
	commandReporting      bool
	commandActive         bool
	sftpRefreshPending    bool
	syncCommandPending    bool
	submittedLines        int
	blink                 cursorBlink
	trail                 cursorTrail
	wheelX                float32             // horizontal wheel travel not yet worth a whole cell
	wheelY                float32             // vertical wheel travel not yet worth a whole cell
	railScroll            float32             // horizontal or vertical tool-rail offset
	railViewport          gfx.Rect            // last painted, scrollable tool viewport
	railBounds            gfx.Rect            // full painted rail, including its gutter
	railContentExtent     float32             // full length of the ordered tool rail
	railIDs               [maxBarTools]gfx.ID // ordered controls for roving keyboard focus
	railEnabled           [maxBarTools]bool   // disabled actions stay visible but leave the keyboard order
	railCount             int
	scrollDrag            base.ScrollState // the bar's gesture, driven by viva's scrollbar drag
	unwrapped             unwrappedView
	barOffset             int           // view offset the scrollbar last saw, to notice the view moving
	barSince              time.Duration // when the scrollbar was last lit
	barLit                bool          // the scrollbar is lit or still lingering

	// label is the accessible name of the terminal, rebuilt only when the
	// language or the address it is made from changes.
	label, labelFormat, labelAddress string

	// controlDraw is kept here so a paint builds no method value; handlers is
	// the terminal control's input, kept with the control's state.
	controlDraw func(*ui.DrawContext)
	handlers    ui.Handlers
	// controlID and parts are the workbench page's identities, made once so
	// painting and event routing do not rebuild the page's name.
	controlID gfx.ID
	parts     gfx.Scope
	// hintChord and hintLabel are the accept-suggestion badge's text, rebuilt
	// only when the binding changes so the paint path joins no strings.
	hintChord keymap.Chord
	hintLabel string
	hintRect  gfx.Rect
	// paintFinding, paintInSplit and paintInactive are the shapes the last
	// declaration made, which the pane's details are painted in after the page.
	paintFinding, paintInSplit, paintInactive bool
	paintCommandNoticeShown                   bool
	paintBarBackground                        gfx.Color
	paintGeometry                             terminalGeometry
	paintSpinner, paintLight                  ui.Box

	// zoomWheel is the precise (trackpad) primary+wheel travel of this pane not yet
	// worth one font-size point; see terminalZoomScroll. It is the pane's own, like
	// wheelX and wheelY, so half a step in one pane does not complete in another.
	zoomWheel float32

	// gutterDigits is the high-water digit width reserved for this terminal's
	// line numbers; see gutterNumberChars.
	gutterDigits int

	// preedit is the input-method composition, shown at the cursor.
	preedit      app.TextState
	inputGuard   terminalInputGuard
	input        app.TextInput // reused, so resolving the text input allocates nothing
	cache        rowCache
	logicalRows  []term.Row
	logicalView  []logicalViewRow
	logicalReady bool
	// gutterNumbers and gutterHeads are the visible rows' logical line numbers
	// and line beginnings (see term.LogicalLineNumbers), kept between paints so
	// a gutter frame allocates nothing.
	gutterNumbers []uint64
	gutterHeads   []bool
	// rowIDs are the visible rows' line identities, kept between paints so an
	// image can find its row without scanning the whole scrollback.
	rowIDs    []uint64
	selection terminalSelection
	// historyHighlightLogical is the logical line a command-history jump
	// revealed, painted with a faint band until the user types or jumps
	// elsewhere. The generation guards against a screen reset reusing numbers.
	historyHighlightLogical uint64
	historyHighlightGen     uint64
	find                    terminalFind
	links                   terminalLinks
	openLink                func(string)
	clock                   func() time.Duration
	recording               terminalRecording

	selectionSnapshotKey terminalSelectionKey
	selectionSnapshot    *gfx.TextSelection
	selectionMatchKey    terminalSelectionMatchKey
	selectionMatches     []term.SearchMatch
	// outputLog streams this terminal's output, stripped of control sequences,
	// to a file the user picked; see terminal_output_log.go.
	outputLog      terminalOutputLog
	autoLogStopped bool // explicit stop lasts across reconnects of this tab
	// sync holds the screen as it looked when DECSET 2026 began. While it is
	// set the grid paints the held screen, not the live one, so a program's
	// full redraw appears in one frame.
	sync           *terminalSync
	syncBuf        terminalSync
	syncAt         time.Duration
	renderThrottle terminalRenderThrottle
	// login is the command this shell still has to be given after login; see
	// login_command.go. integrated says the shell was started with Motty's
	// prompt reporting, which will announce when it is ready.
	login          loginCommand
	inheritedLogin bool // this shell started with global commands, even if settings change later
	integrated     bool
	// injection installs the shell integration into a login shell after it
	// starts; see terminal_injection.go.
	injection terminalInjection
	// prediction draws typed text before the server echoes it; see terminalPrediction.
	prediction terminalPrediction
	// lastInputID is the transport's id for the newest input written to the
	// shell, when the shell reports one (mosh does; SSH does not).
	lastInputID uint64
	// inputLine is set between the end of this shell's prompt and the next
	// command start or control key: the cursor is on the line being typed, which
	// is what lets typed text be shown before its echo (see terminalPrediction).
	inputLine bool
	// keyedSincePrompt is set by any user input and cleared when the shell shows
	// its prompt: it tells whether the user has touched this prompt, which
	// inputLine cannot (it only changes for control keys and drives prediction).
	keyedSincePrompt bool
	// autofill is what the autofill rules need to know of this terminal.
	autofill     autofill.Watcher
	totpWait     *totpWait
	triggers     trigger.Watcher
	triggerTitle string
	// loginPassword is the window in which a login command line may be answered
	// with the host's login command password (see login_password.go).
	loginPassword loginPasswordWatch
	// telnetLogin is a Telnet host's login prompt exchange with the account
	// saved for it; see telnet_login.go. telnetLoginHandled marks the pump pass
	// whose output that exchange saw, so triggers and autofill stand aside.
	telnetLogin        *telnetLogin
	telnetLoginHandled bool
	// passwordHint is the recognised account password prompt: set
	// while that line is still under the cursor and nothing was sent since.
	passwordHint string
	// passwordOffered is the last prompt whose manual password list was shown.
	// A new row can offer another password after a refused authentication.
	passwordOffered terminalPasswordPrompt
	// recorder decides which typed lines the command history may keep; it is
	// only fed while historyOn says the history is wanted for this terminal.
	recorder   cmdhistory.Recorder
	historyOn  func() bool
	safetyFeed func() bool
	onCommand  func(string)
	// takeOutput brings in what the shell has already echoed, so the screen is
	// read after the echo of the keys that came before an Enter. It parses one
	// slice at most: a key is never made to wait for a backlog, whose echo of it
	// would queue behind the backlog anyway, and a frame takes the rest.
	takeOutput func()
	// focusKnown and focusReported track the last xterm focus state reported to
	// this terminal so CSI I / CSI O are sent only when focus actually changes.
	focusKnown    bool
	focusReported bool
	// completionFeed says whether the recorder must follow typing for command
	// completion even when the history itself is not wanted: the built-in
	// catalog is public data and works with learning off.
	completionFeed func() bool
	// completionInput runs after the shell accepted input, so an open list
	// closes on the first typed byte instead of offering a stale line. An
	// automatic path list follows the line instead, and closes only on the keys
	// that end it.
	completionInput   func([]byte)
	completionUnknown func()
	suggestionPending *suggestionEcho
	// acceptedKey is a press the terminal took for a prompt-level overlay (a
	// suggestion, the password hint). A program that asked for win32 input
	// records sees releases, so the end of that press is dropped with its
	// repeats: the program never got the press itself.
	acceptedKeys map[acceptedKey]struct{}
	// idleLastInput is when this shell last received input from any source. The
	// idle keepalive measures its quiet interval from here.
	idleLastInput time.Duration
	// idleInterval and idlePayload are the probe this shell was opened with.
	// They are frozen here so editing the host changes only the next connection,
	// as its settings already do. idleStop holds the wake that keeps probing
	// while the window is not painting.
	idleInterval time.Duration
	idlePayload  []byte
	idleStop     func()
	idleTimerAt  time.Duration
	// idleConsole says this shell's channel is a console whose command line waits
	// for a line by construction, so the probe needs no prompt proof; see
	// idleKeepAliveConsole.
	idleConsole bool

	// queryRepliesMuted drops answers to terminal queries while a log stream
	// such as container logs owns the output: its query bytes were written by
	// the log's producer, not by a program asking this terminal. An answer
	// would be left in the remote tty's input queue for the shell to run next.
	// A reported command end, prompt or reconnect clears it. Without shell
	// integration, remember the prompt to recognize its return.
	queryRepliesMuted bool
	logPrompt         string
	logFollowing      bool

	// exec is the command the assistant is waiting on in this terminal.
	exec *aiExec
	// execUnsettled is set when an assistant command stopped being watched
	// while it was interrupted (timeout, stop, or the user's Ctrl-C) and the
	// shell has not since been proven back at a prompt. Until then the next
	// assistant command waits for a proven prompt even on a shell without
	// prompt markers, so it is never typed into a command that is still
	// stopping or restoring its terminal.
	execUnsettled bool
	// promptWait is closed when the shell next shows a prompt, for a stop that
	// reports whether the terminal came back.
	promptWait chan struct{}
	// aiRows holds the screen line IDs whose command was started by the
	// assistant. The line ID survives scrolling and resizing, so its gutter mark
	// stays with the command in scrollback.
	aiRows map[uint64]struct{}
	// aiFront is the first line the open AI block has not marked yet, and
	// aiGeneration the buffer generation it was counted in. Lines are marked by
	// number rather than by what is on screen, so output that scrolled past
	// between two writes keeps its mark.
	aiFront      uint64
	aiGeneration uint64
	aiWriting    bool // the current screen write belongs to the command, even if its marker arrived
	aiAfterClear bool // wait for content after an erase and any cursor positioning

	mouseReport        [64]byte
	mouseButton        term.MouseEventButton
	mousePosition      term.Position
	mousePositionValid bool
}

// accessibleName is the terminal's name for assistive technology.
func (t *terminal) accessibleName(format, address string) string {
	if t.label == "" || t.labelFormat != format || t.labelAddress != address {
		t.label, t.labelFormat, t.labelAddress = fmt.Sprintf(format, address), format, address
	}
	return t.label
}

// terminalSync is the screen as it looked when a synchronized update began:
// the visible rows, the cursor and which buffer was active. The cells and marks
// are copies, because the live screen changes in place while the block runs.
type terminalSync struct {
	commands            terminalCommandLayout
	lines               []term.Row
	gutterNumbers       []uint64
	gutterHeads         []bool
	cursor              term.Cursor
	clip                float32
	cols, visible, rows int
	scrollback          int
	viewOffset          int
	alt                 bool
}

type logicalViewRow struct {
	first, last int
}

// logicalHighlightContext is how many cells of a soft-wrapped line beyond each
// edge of the view the highlight rules read. A match that reaches into the view
// from outside, such as a long URL whose start has scrolled off, is still found
// whole, while a line wrapped across the entire history costs about a screenful
// of matching instead of the whole line on every frame that touches it.
const logicalHighlightContext = 4096

// logicalContextRows is logicalHighlightContext in rows of cols cells.
func logicalContextRows(cols int) int {
	return (logicalHighlightContext + max(cols, 1) - 1) / max(cols, 1)
}

// terminalSyncTimeout ends a block whose program never sent ESU, so a crash
// cannot leave the display frozen forever.
const terminalSyncTimeout = time.Second

func newTerminal(cols, rows int) *terminal {
	return newTerminalWithScrollback(cols, rows, scrollbackLines)
}

func newTerminalWithScrollback(cols, rows, scrollback int) *terminal {
	t := &terminal{screen: term.New(cols, rows, scrollback), find: newTerminalFind(), pumpBudget: pumpBudget}
	t.screen.SetLineDropped(func(id uint64) { delete(t.aiRows, id) })
	t.screen.SetScreenCleared(t.clearAIMarking)
	return t
}

// withTerminalSafety connects a terminal built without New to its owning
// window. A new or restored session registers this before it receives input.
func (state *State) withTerminalSafety(t *terminal) *terminal {
	if t != nil && t.screen != nil {
		t.safety = state.shellSafetyGateFor
	}
	return t
}

// clearAIMarking runs at the erase, before the same write can reuse the rows.
// CSI 2J may have moved some IDs into history; only the live grid was erased.
func (t *terminal) clearAIMarking() {
	if t.aiRows == nil {
		return
	}
	first := t.screen.RetainedLine(t.screen.Scrollback())
	if t.aiWriting && t.aiGeneration == t.screen.BufferGeneration() {
		// Output from this same write may already have moved into history.
		t.markAIThrough(first - 1)
	}
	end := t.screen.RetainedLine(t.screen.RetainedLines())
	for line := first; line < end; line++ {
		id, _ := t.screen.LineID(line)
		delete(t.aiRows, id)
	}
	t.aiFront = first
	t.aiAfterClear = true
	t.aiGeneration = t.screen.BufferGeneration()
}

// holdSync takes or releases the presentation snapshot at a DECSET 2026
// boundary. It runs during Terminal.Write, before the bytes after the boundary
// are parsed, so the snapshot is the screen the program is replacing.
func (t *terminal) holdSync(on bool) {
	if !on {
		t.sync = nil
		t.logicalReady = false
		return
	}
	if t.sync != nil {
		return
	}
	cols, rows := t.screen.Size()
	held := &t.syncBuf
	held.cols, held.cursor, held.alt = cols, t.screen.Cursor(), t.screen.Modes().AltScreen
	held.scrollback, held.viewOffset = t.screen.RetainedLines()-rows, t.screen.ViewOffset()
	held.rows = rows
	held.clip = t.screen.ViewClip()
	held.commands.valid = false
	if t.commandBlocksActive() {
		// A folded viewport can include history outside the raw screen. Freeze
		// its projection and cells together, including the projected cursor.
		layout := t.commandLayout(rows)
		held.cursor = t.presentedCursor()
		held.commands.snapshot(t.screen, layout)
	} else {
		t.holdRawRows(held, cols, t.screen.ViewRows())
	}
	_ = t.gutterNumberChars()
	t.sync = held
	t.logicalReady = false
	t.syncAt = t.recordingNow()
}

func copySyncRow(dst, src term.Row) term.Row {
	src.Cells = append(dst.Cells[:0], src.Cells...)
	src.Marks = append(dst.Marks[:0], src.Marks...)
	return src
}

func (t *terminal) holdRawRows(held *terminalSync, cols, rows int) {
	// The snapshot keeps the context the live view would read around its
	// edges, so a held frame highlights wrapped lines as the live one does.
	first, last := t.screen.ViewLine(0), t.screen.ViewLine(rows-1)
	context := logicalContextRows(cols)
	if start, _, ok := t.screen.LogicalLineRange(0, first-context, last); ok {
		first = start
	}
	if _, end, ok := t.screen.LogicalLineRange(rows-1, first, last+context); ok {
		last = end
	}
	held.visible = t.screen.ViewLine(0) - first
	held.gutterNumbers, held.gutterHeads = t.screen.LogicalLineNumbers(
		held.gutterNumbers[:cap(held.gutterNumbers)],
		held.gutterHeads[:cap(held.gutterHeads)],
	)
	count := last - first + 1
	if cap(held.lines) < count {
		held.lines = make([]term.Row, count)
	} else {
		held.lines = held.lines[:count]
	}
	for row := range held.lines {
		line, _ := t.screen.RetainedRow(first + row)
		held.lines[row] = copySyncRow(held.lines[row], line)
	}
}

// expireSync releases a snapshot whose block outlived the timeout.
func (t *terminal) expireSync() {
	if t.sync == nil || t.clock == nil {
		return
	}
	if t.recordingNow()-t.syncAt >= terminalSyncTimeout {
		t.sync = nil
		t.logicalReady = false
	}
}

func (t *terminal) presentedSize() (cols, rows int) {
	if t.sync != nil {
		return t.sync.cols, t.sync.rows
	}
	return t.screen.Size()
}

func (t *terminal) presentedClip() float32 {
	if t.sync != nil {
		return t.sync.clip
	}
	return t.screen.ViewClip()
}

// Clip the extra cell to the grid, keeping the pane padding fixed. Painting,
// pointer mapping and accessibility must use the same origin.
func (t *terminal) viewGeometry(g terminalGeometry, cellHeight float32) terminalGeometry {
	if part := t.presentedClip(); part > 0 {
		_, rows := t.presentedSize()
		g.area = intersectRect(g.area, gfx.Rect{X: g.area.X, Y: g.top, Width: g.area.Width, Height: float32(min(g.rows, rows)) * cellHeight})
		g.top -= part * cellHeight
		g.rows++
	}
	return g
}

func (t *terminal) presentedCursor() term.Cursor {
	if t.sync != nil {
		return t.sync.cursor
	}
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		cursor := t.screen.Cursor()
		return t.commandLayout(rows).cursor(cursor, t.screen.ViewLine(cursor.Y))
	}
	return t.screen.Cursor()
}

func (t *terminal) presentedAltScreen() bool {
	if t.sync != nil {
		return t.sync.alt
	}
	return t.screen.Modes().AltScreen
}

// presentedScrollback reports the scrollback of the frame on screen,
// which is the synchronized-update snapshot while one is held.
func (t *terminal) presentedScrollback() int {
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		layout := t.commandLayout(rows)
		return max(0, layout.total-rows)
	}
	if t.sync != nil {
		return t.sync.scrollback
	}
	_, rows := t.screen.Size()
	return t.screen.RetainedLines() - rows
}

// presentedViewOffset reports how far the frame on screen is scrolled
// back from the bottom, using the snapshot while one is held.
func (t *terminal) presentedViewOffset() int {
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		layout := t.commandLayout(rows)
		return max(0, layout.total-rows-layout.top)
	}
	if t.sync != nil {
		return t.sync.viewOffset
	}
	return t.screen.ViewOffset()
}

// scrolledBack reports whether the presented frame is above the bottom. The
// command-block projection keeps its own view while the raw screen stays at
// the bottom, so guards that ask whether the user is reading history must use
// this rather than the raw screen offset.
func (t *terminal) scrolledBack() bool {
	return t.presentedViewOffset() > 0
}

func (t *terminal) presentedRow(row int) term.Row {
	if t.commandBlocksActive() {
		_, rows := t.presentedSize()
		return t.commandLayout(rows).contentAt(t.screen, row)
	}
	if t.sync != nil {
		if row < -t.sync.visible || row+t.sync.visible >= len(t.sync.lines) {
			return term.Row{}
		}
		return t.sync.lines[t.sync.visible+row]
	}
	return t.screen.Row(row)
}

func (t *terminal) presentedLogicalLine(row int) []term.Row {
	if t.commandBlocksActive() {
		return []term.Row{t.presentedRow(row)}
	}
	if !t.logicalReady {
		t.prepareLogicalLines()
	}
	if row < 0 || row >= len(t.logicalView) {
		return nil
	}
	group := t.logicalView[row]
	return t.logicalRows[group.first:group.last]
}

func (t *terminal) presentedGutter() ([]uint64, []bool) {
	if t.sync != nil {
		return t.sync.gutterNumbers, t.sync.gutterHeads
	}
	return t.gutterNumbers, t.gutterHeads
}

func (t *terminal) prepareLogicalLines() {
	cols, rows := t.presentedSize()
	if t.presentedClip() > 0 {
		rows++
	}
	if cap(t.logicalView) < rows {
		t.logicalView = make([]logicalViewRow, rows)
	} else {
		t.logicalView = t.logicalView[:rows]
		clear(t.logicalView)
	}
	clear(t.logicalRows)
	t.logicalRows = t.logicalRows[:0]
	// Each group is the wrapped line clipped to the view and its context; the
	// held snapshot was taken with that same clip.
	context := logicalContextRows(cols)
	for row := 0; row < rows; {
		first, last, base := 0, 0, 0
		if t.sync != nil {
			base = t.sync.visible
			first, last = base+row, base+row
			for first > 0 && t.sync.lines[first-1].Wrapped {
				first--
			}
			for last+1 < len(t.sync.lines) && t.sync.lines[last].Wrapped {
				last++
			}
		} else {
			base = t.screen.ViewLine(0)
			var ok bool
			first, last, ok = t.screen.LogicalLineRange(row, base-context, base+rows-1+context)
			if !ok {
				row++
				continue
			}
		}
		next := min(rows, last-base+1)
		if next <= row {
			row++
			continue
		}
		if last > first {
			group := logicalViewRow{first: len(t.logicalRows)}
			for index := first; index <= last; index++ {
				if t.sync != nil {
					t.logicalRows = append(t.logicalRows, t.sync.lines[index])
				} else if line, ok := t.screen.RetainedRow(index); ok {
					t.logicalRows = append(t.logicalRows, line)
				}
			}
			group.last = len(t.logicalRows)
			for visible := row; visible < next; visible++ {
				t.logicalView[visible] = group
			}
		}
		row = next
	}
	t.logicalReady = true
}

// syncRemaining is how long the held frame may still be shown.
func (t *terminal) syncRemaining() time.Duration {
	if t.sync == nil || t.clock == nil {
		return 0
	}
	return max(terminalSyncTimeout-(t.recordingNow()-t.syncAt), 0)
}

func (state *State) setTerminalSixelCompatMode(enabled bool) {
	if state.applyTerminalSixelCompatMode(enabled) {
		state.save()
	}
}

func (state *State) applyTerminalSixelCompatMode(enabled bool) bool {
	if state.terminalSixelCompatMode == enabled {
		return false
	}
	state.terminalSixelCompatMode = enabled
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.term != nil {
			session.term.screen.SetAdvertiseSixel(state.hostAdvertisesSixel(session.host))
		}
	}
	return true
}

func (state *State) hostAdvertisesSixel(host Host) bool {
	mode := host.SixelMode
	// A catalog edit in another window changes this preference without
	// changing the destination or credentials of an existing tab.
	if saved, ok := state.hostByCatalogID(host.CatalogID); ok && saved.ID == host.ID && saved.isSSH() && host.isSSH() {
		mode = saved.SixelMode
	}
	switch mode {
	case hostSixelOn:
		return true
	case hostSixelOff:
		return false
	}
	return !state.terminalSixelCompatMode
}

func (state *State) configureTerminal(session *Session) {
	state.connectSafetyTerminal(session.term)
	session.term.screen.SetAlternateScrollback(state.terminalAlternateScrollback)
	session.term.screen.SetAdvertiseSixel(state.hostAdvertisesSixel(session.host))
	session.outputAlert.commandRunning = false
	session.outputAlert.completionKnown = false
	session.outputAlert.promptSeen = false
	if session.term.folderToken == "" {
		session.term.resetFolderSync()
	}
	session.term.screen.SetPromptToken(session.term.folderToken)
	session.term.screen.SetDefaultCursor(state.terminalCursorStyle.termCursorStyle())
	session.term.setUnwrapped(state.terminalWordWrapOff)
	session.term.screen.SetCursorFromProgram(state.terminalCursorProgram)
	sessionID := session.ID
	session.term.openLink = func(target string) { state.openSessionLink(sessionID, target) }
	session.term.clock = state.now
	session.term.adoptIdleClock()
	// An image decoded off the window thread asks for the frame that shows it.
	session.term.screen.SetImageWake(state.options.Invalidate)
	state.attachHistory(session)
	state.attachCompletion(session)
	state.stampTerminal(session.term)
	state.reportTerminalColors(session.term)
	state.installTerminalHandlers(session)
	session.term.screen.SetSyncHold(func(on bool) {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.term != nil {
			current.term.holdSync(on)
		}
	})
	session.term.screen.SetClipboardWrite(func(write term.ClipboardWrite) {
		state.remoteClipboardWrite(sessionID, write)
	})
	session.term.screen.SetNotify(func(note term.Notification) {
		state.terminalNotification(sessionID, note)
	})
	session.term.screen.SetProgramStatus(func(status term.ProgramStatus, present bool) {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.term != nil {
			state.updateProgramStatus(current, status, present)
		}
	})
	session.term.screen.SetBell(func() { state.terminalBell(sessionID) })
	session.term.screen.SetCwdReport(func(cwd term.Cwd) {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.host.Protocol != protocolADB {
			state.recordTerminalDirectory(sessionID, cwd, false)
		}
	})
	session.term.screen.SetShellDirectory(func(cwd term.Cwd, promptID string) {
		current, ok := state.sessionByIDPointer(sessionID)
		if !ok || current.term == nil {
			return
		}
		t := current.term
		if current.hasServer() && t.injection.childDirectory && promptID == "su" && validSyncDirectory(cwd.Path) {
			// The child owns the file view, never the parent's reconnect path.
			state.acceptTerminalDirectory(current, cwd, false)
			// A child prompt accounts for one line, except the first one,
			// which belongs to the hook and releases any queued typeahead.
			if t.injection.awaitPrompt {
				t.flushInjectionInput()
			} else if t.submittedLines > 0 {
				t.submittedLines--
			}
			return
		}
		if current.host.Protocol == protocolADB {
			if shell, ok := t.shell.(*adbStartupShell); ok && !shell.directoryFollowing() {
				return
			}
			if t.adbPromptID == promptID {
				return
			}
			t.adbPromptID = promptID
			// A new device prompt is a fresh report, even when it returns
			// to the same directory after manual browsing.
			state.recordTerminalDirectory(sessionID, cwd, false)
			if t.submittedLines > 0 {
				t.submittedLines--
			}
		}
	})
	session.term.screen.SetPathLink(func(raw string) (string, bool) {
		current, ok := state.sessionByIDPointer(sessionID)
		if !ok || current.term == nil {
			return "", false
		}
		return terminalPathLink(current, raw)
	})
	session.term.screen.SetHomeDirectory(func(home string) {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.term != nil && current.containerCommand == "" && current.term.promptStarted {
			if current.isLocal() && !validLocalDirectory(home) || !current.isLocal() && !validSyncDirectory(home) {
				return
			}
			current.term.reportedHome = home
		}
	})
	session.term.screen.SetPromptStart(func() {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.term != nil {
			t := current.term
			t.queryRepliesMuted = false
			t.injection.subshell = subshellInjection{}
			if t.injection.childDirectory && t.submittedLines > 0 {
				// exit returns directly to the parent without a child prompt.
				t.submittedLines--
			}
			t.injection.childDirectory = false
			t.login.notePromptStart(t)
			// Without command reports a prompt that follows typing is the sign a
			// command ran; one redrawn with nothing keyed is not.
			if t.commandActive || t.execCommandEnded {
				t.execNewPrompt = true
				t.execCommandEnded = false
			} else {
				t.execNewPrompt = false
			}
			t.execInputSawText = false
			if t.commandActive || (!t.commandReporting && t.folderIntegrationSeen && t.keyedSincePrompt) {
				t.commandActive = false
				if t.syncCommandPending {
					t.syncCommandPending = false
				} else {
					t.sftpRefreshPending = true
				}
			}
			t.recorder.Reset()
			t.inputGuard.start()
			t.promptVersion++
			t.directoryConfirmed = false
			t.folderIntegrationSeen = true
			t.promptStarted = true
			t.promptReady = false
			t.keyedSincePrompt = false
			t.inputLine = false
			current.outputAlert.promptSeen = true
		}
	})
	session.term.screen.SetPromptReady(func() {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.term != nil {
			t := current.term
			t.execPromptReadyChunk = true
			if t.execNewPrompt && !t.screen.Modes().AltScreen {
				t.execInFullScreen = false
			}
			t.clearCleanAltExit(false, !t.screen.Modes().AltScreen && (t.execNewPrompt || !t.fullScreenMode()))
			t.promptReady = t.promptStarted && !t.promptDirty && t.commandReporting && t.submittedLines == 0
			promptOnlyIdle := !t.promptDirty && t.folderIntegrationSeen && !t.commandReporting && t.promptStarted
			if t.promptReady || promptOnlyIdle || t.execNewPrompt {
				t.execInputPending = false
				t.execPendingText = false
				t.execPendingLiteral = false
				t.execPendingCols = 0
				t.execInputSawText = false
				t.execEditedAtPrompt = false
				t.execRowEchoed = false
				t.execSentCtrlL = false
				t.execAltExit, t.execLeftAltAfterInput = altExitNone, false
				t.execInputClearOnly = false
				t.execClearNeedEcho = false
				t.execClearEchoed = false
				t.execClearPrompt = ""
				t.execNewPrompt = false
			} else if t.execInputClearOnly && (t.screen.InputEmpty() || (t.knownPrompt != "" && !t.knownPromptTokenEmpty)) {
				t.execInputPending = false
				t.execPendingText = false
				t.execPendingLiteral = false
				t.execPendingCols = 0
				t.execInputSawText = false
				t.execClearEchoed = true
			}
			// Readline redraws PS1 (including B) on resize without starting a
			// new prompt. A dirty line is not idle for directory sync, but it
			// keeps its existing shell ownership for typing and completion.
			// A/C markers and submitted input revoke that ownership themselves.
			if t.promptReady {
				t.inputGuard.active = true
				t.releasePromptWait()
			}
			t.promptReturned = true
			t.inputLine = true
			t.captureKnownPrompt()
			t.prediction.newPrompt()
			if t.injection.awaitPrompt {
				// The integrated prompt is complete: release input typed while the
				// injection settled through the normal path, before any assistant
				// command that was waiting for this prompt.
				t.flushInjectionInput()
			}
			state.flushPendingExec(t)
		}
	})
	session.term.screen.SetCommandFinished(func(code int) {
		if current, ok := state.sessionByIDPointer(sessionID); ok {
			if current.term != nil {
				current.term.recorder.Reset()
				current.term.queryRepliesMuted = false
				current.term.execCommandEnded = true
				if current.term.commandActive {
					current.term.commandActive = false
					if current.term.syncCommandPending {
						current.term.syncCommandPending = false
					} else {
						current.term.sftpRefreshPending = true
					}
				} else if current.term.submittedLines > 0 {
					current.term.submittedLines--
					if current.term.exec != nil && current.term.exec.countedSubmit {
						current.term.exec.countedSubmit = false
					}
				}
				current.term.login.noteCommandFinished(current.term, code)
			}
			state.finishBackgroundCommand(current, code)
		}
	})
	session.term.screen.SetCommandStart(func() {
		if current, ok := state.sessionByIDPointer(sessionID); ok && current.term != nil {
			t := current.term
			t.login.noteCommandStart()
			if sub := &t.injection.subshell; sub.manual {
				// Only the integrated parent can confirm that Enter ran the line.
				sub.started = true
				sub.outputSeen = false
			}
			current.outputAlert.commandRunning = current.outputAlert.promptSeen
			t.commandReporting = true
			if t.folderIntegrationSeen {
				t.commandActive = true
			}
			t.execCommandEnded = false
			t.execNewPrompt = false
			t.execPendingText = false
			t.execPendingLiteral = false
			t.execPendingCols = 0
			t.execEditedAtPrompt = false
			t.execRowEchoed = false
			t.execSentCtrlL = false
			t.execInputClearOnly = false
			t.execClearNeedEcho = false
			t.execClearEchoed = false
			t.execClearPrompt = ""
			t.promptReturned = false
			t.execInputSawText = false
			t.recorder.Reset()
			t.inputGuard.start()
			t.promptReady, t.promptStarted = false, false
			t.inputLine = false
			t.promptVersion++
			t.directoryConfirmed = false
			if t.submittedLines > 0 {
				t.submittedLines--
				if t.exec != nil && t.exec.countedSubmit {
					t.exec.countedSubmit = false
				}
			}
		}
	})
	session.term.screen.SetInputEnvironment(func(environment term.InputEnvironment) {
		state.receiveInputEnvironment(sessionID, environment)
	})
}

func (t *terminal) resetFolderSync() {
	t.adbRecordingTail = nil
	t.adbPromptID = ""
	t.login = loginCommand{}
	t.injection.abandonUpload()
	t.injection = terminalInjection{}
	t.recorder.Reset()
	t.inputGuard = terminalInputGuard{}
	t.suggestionPending = nil
	t.pasteQueue = terminalPasteQueue{}
	t.commandView.prompt = promptCommand{}
	t.folderToken = rand.Text()
	t.screen.SetPromptToken(t.folderToken)
	t.promptReady, t.promptStarted, t.promptDirty = false, false, false
	t.execUnsettled = false
	t.lastInputRaw = false
	t.execInputPending, t.execPendingText, t.execPendingLiteral, t.execInputSawText = false, false, false, false
	t.execPendingCols = 0
	t.execEditedAtPrompt, t.execRowEchoed, t.execSentCtrlL, t.execPromptReadyChunk = false, false, false, false
	t.execAltExit, t.execLeftAltAfterInput, t.execInFullScreen, t.execDirtyBeforeAlt, t.execInputBufferGen = altExitNone, false, false, false, 0
	t.execInputClearOnly, t.execClearNeedEcho, t.execClearEchoed = false, false, false
	t.execClearPrompt, t.knownPrompt = "", ""
	t.knownPromptTokenEmpty, t.promptReturned = false, false
	t.execCommandEnded, t.execNewPrompt = false, false
	t.inputLine = false
	t.keyedSincePrompt = false
	t.folderIntegrationSeen, t.commandReporting = false, false
	t.commandActive, t.sftpRefreshPending, t.syncCommandPending = false, false, false
	t.queryRepliesMuted = false
	t.logPrompt = ""
	t.logFollowing = false
	t.reportedDirectory = term.Cwd{}
	t.directoryConfirmed = false
	t.reportedHome = ""
	// followSeq is left alone: it names reports, and a reconnect must not make
	// an old number look new to a panel that already took it.
	t.submittedLines, t.followPath = 0, ""
	t.promptVersion++
}

// promptIdle reports whether the shell is waiting for a line at a prompt it
// drew. A shell that reports command starts proves it: promptReady needs one,
// and the prompt end that sets it follows the last command. A shell whose
// prompt reports never carry a command start reports the same state the only
// way it has: its prompt start was seen and its line editor owns the cursor
// (inputLine). That is a PowerShell wrapping its prompt (the Windows Terminal
// and SSH integrations), CMD's PROMPT, and a local shell before its first
// command. Submissions are not counted here: without a command report nothing
// clears the count, and the prompt start that follows each one already takes
// the shell out of this state. This is readiness to type a line, not proof that
// no command is running: a prompt-only shell cannot tell the two apart, so
// anything that types into it later — the file panel following its navigation,
// completion — must keep asking for commandReporting.
func (t *terminal) promptIdle() bool {
	if t.promptReady {
		return true
	}
	return t.folderIntegrationSeen && !t.commandReporting && t.promptStarted && t.inputLine
}

// Local messages are drawn with the terminal's own colors, so a connection's
// story looks like the program output that follows it.
const (
	sgrMuted = "\x1b[90m"
	sgrOK    = "\x1b[32m"
	sgrFail  = "\x1b[31m"
	sgrWarn  = "\x1b[33m"
	sgrReset = "\x1b[0m"
)

// say writes one line of local output.
func (t *terminal) say(style, line string) {
	t.write([]byte(style + line + sgrReset + "\r\n"))
}

// endSummaryTimeLayout is the wall-clock format in front of the summary line
// that ends a session or connection.
const endSummaryTimeLayout = "15:04:05"

// sayEndSummary writes the single summary line of a terminal notice with the
// time the attempt ended in front. The moment is recorded once, so the shell
// and connection endings that race for this line show the same time.
func (state *State) sayEndSummary(session *Session, style, line string) {
	t := session.term
	if t == nil {
		return
	}
	stamp := state.markEnded(session).Local().Format(endSummaryTimeLayout)
	t.say(style, "["+stamp+"] "+line)
}

// clearScreen empties the terminal: the scrollback and every row above the line
// the cursor is on, which becomes the first row. The selection goes with the
// rows it pointed at, and an open find rescans the rows that are left. For
// shells that maintain cursor-dependent input state (such as PowerShell's
// PSReadLine), form feed (\f / Ctrl+L) is sent so the line editor resets its
// internal row tracking to the top line instead of continuing at the old row.
// The assistant's marks go with the rows it ran in: a row that was erased is not
// the assistant's command when it is written again.
func (t *terminal) clearScreen(messages i18n.Messages) {
	// Unlike a remote erase, the local clear keeps the cursor line intact.
	kept, _ := t.screen.LiveCursorStamp()
	_, marked := t.aiRows[kept]
	if !t.screen.ClearScreen() {
		return
	}
	t.selection.clear()
	t.find.refreshIfChanged(t, messages, 0)
	clear(t.aiRows)
	if marked {
		t.aiRows[kept] = struct{}{}
	}
	if t.shell != nil && !t.transferHoldsInput && t.powerShellLineEditorOwnsInput() {
		t.writeShellInput([]byte{12})
	}
}

// powerShellLineEditorOwnsInput reports whether sending a form feed reaches
// PowerShell's line editor rather than a program the user started from it. A
// shell that reports its integration state also reports when a command starts;
// while one runs, the same bytes would become that program's input, so the
// clear is left without the reset and the next prompt may still name the old
// row. Shells that never report integration cannot tell the two apart, and
// there the form feed is the only way to fix the prompt row.
func (t *terminal) powerShellLineEditorOwnsInput() bool {
	if t.shellKind() != shellkind.PowerShell {
		return false
	}
	return !t.folderIntegrationSeen || t.inputLine || t.settledClearPrompt() || t.atCleanKnownPrompt()
}

// setEncoding chooses the charset of the shell's byte stream. It is called when
// a shell is attached and may also be called while the session is live to
// switch encodings on the fly. A UTF-8 (or empty) encoding needs no decoder.
func (t *terminal) setEncoding(encoding string) {
	encoding = hostEncoding(encoding)
	if encoding == t.encoding && (encoding == "" || t.decoder != nil) {
		return
	}
	t.encoding = encoding
	if encoding == "" {
		t.decoder = nil
		return
	}
	t.decoder = charset.NewDecoder(encoding)
}

// decodeRemote converts one slice of the shell's output to UTF-8. A partial
// multibyte character at the end is held by the decoder for the next slice.
// The returned buffer is independent of the caller's Drain buffer.
func (t *terminal) decodeRemote(p []byte) []byte {
	if t.decoder == nil || len(p) == 0 {
		return p
	}
	return t.decoder.Append(nil, p)
}

// flushRemoteDecoder emits the last, incomplete character of a stream that has
// ended. It is called once when the shell closes; see closeDisconnectedShell.
func (t *terminal) flushRemoteDecoder() []byte {
	if t.decoder == nil {
		return nil
	}
	return t.decoder.Flush(nil)
}

func (t *terminal) write(p []byte) {
	t.prediction.reset()
	t.writeScreen(p)
}

// writeRemote commits the shell's output. Unlike write it then lets the
// prediction compare the screen with what was typed, so an echo of it confirms
// the overlay instead of dropping it.
func (t *terminal) writeRemote(p []byte, now time.Duration) {
	t.writeScreen(p)
	t.prediction.reconcile(t.screen, now)
	if t.inputGuard.active && cmdhistory.PasswordPrompt(t.screen.RowText(t.screen.Cursor().Y)) {
		t.inputGuard.start()
	}
}

// observePredictionInput copies what a transport-aware shell knows about the
// newest input and the link into the prediction overlay. It is cheap and is
// called on the pump, so an acknowledgement that carried no output is seen.
func (t *terminal) observePredictionInput() {
	tracker, ok := t.shell.(predictedInput)
	if !ok {
		return
	}
	if id := tracker.LastInputID(); id > t.lastInputID {
		t.lastInputID = id
	}
	t.prediction.observe(tracker.AckedInputID(), tracker.LinkAlive())
}

// writeScreen parses output and keeps the selection where the user put it, as
// terminals do: output is text arriving, not an edit, so a selection stays on
// its text and lets scrolling push it up instead of being erased. It is only
// dropped when the buffer stops holding the lines it points at.
func (t *terminal) writeScreen(p []byte) {
	generation := t.screen.BufferGeneration()
	t.screen.Write(p)
	t.reconcileSelection(generation)
}

// reconcileSelection drops a selection whose buffer is gone and trims one
// whose oldest lines the scrollback has dropped.
func (t *terminal) reconcileSelection(generation uint64) {
	if t.screen.BufferGeneration() != generation {
		t.selection.clear()
		return
	}
	t.selection.trim(t.screen)
}

// enterLineEnding rewrites every bare carriage return in input to the host's
// Enter line ending when the host's Enter sends CR LF. A CR already followed
// by LF stays as it is, so translating the same input twice changes nothing.
func enterLineEnding(p []byte, crlf bool) []byte {
	if !crlf {
		return p
	}
	bare := 0
	for i := 0; i < len(p); i++ {
		if p[i] == '\r' && (i+1 == len(p) || p[i+1] != '\n') {
			bare++
		}
	}
	if bare == 0 {
		return p
	}
	out := make([]byte, 0, len(p)+bare)
	for i := 0; i < len(p); i++ {
		out = append(out, p[i])
		if p[i] == '\r' && (i+1 == len(p) || p[i+1] != '\n') {
			out = append(out, '\n')
		}
	}
	return out
}

// writeShellInput sends text input to the remote shell: line breaks follow the
// host's Enter key, then the remote charset is applied. Terminal control
// sequences are ASCII and survive unchanged; a UTF-8 shell is a plain write.
// zmodem and other binary protocols call shell.Write directly instead.
func (t *terminal) writeShellInput(p []byte) bool {
	return t.writeInput(p, true)
}

// writeShellVerbatim sends bytes that already are the exact wire form: a key
// chord's encoding, a protocol reply or the configured keepalive probe. Their
// carriage returns are not rewritten into the host's Enter line ending.
func (t *terminal) writeShellVerbatim(p []byte) bool {
	return t.writeInput(p, false)
}

func (t *terminal) writeInput(p []byte, lineEnding bool) bool {
	if t.injection.holding() {
		// The shell is being handed its integration; anything typed now would
		// land in the middle of that line. Keep it in order and write it when
		// the window closes (terminal_injection.go).
		if lineEnding {
			t.injection.queue(p)
		} else {
			t.injection.queueVerbatim(p)
		}
		return true
	}
	if lineEnding {
		p = enterLineEnding(p, t.enterCRLF)
	}
	if t.encoding == "" || t.encoding == charset.UTF8 {
		return t.shell.Write(p)
	}
	return t.shell.Write(charset.EncodeInput(p, t.encoding))
}

// send writes input to the shell. Typing returns the view to the live screen.
// A transfer that owns the shell refuses it: those bytes would land in the
// protocol instead of in a program.
func (t *terminal) send(p []byte) bool {
	if t.transferHoldsInput {
		return false
	}
	return t.sendInput(p, true, true)
}

// sendKeyState writes a key event that is not typing: a bare modifier, or a
// release. win32-input-mode and the kitty protocol carry key state as input
// the program needs, but pressing Control on its way to Control+Insert must
// not clear the selection that shortcut is about to copy, and letting go of a
// key must not take the view away from what the user selected or scrolled to.
func (t *terminal) sendKeyState(p []byte) bool {
	if t.transferHoldsInput {
		return false
	}
	return t.sendLogicalInput(p, nil, true, false, false, true)
}

// A confirmed input snapshot has already drained and validated its owner.
// Consuming another transition after that check would invalidate the decision.
// typing says whether p is the user typing rather than key state, and so
// whether it clears the selection and returns the view to the live screen.
func (t *terminal) sendInput(p []byte, drain, typing bool) bool {
	return t.sendLogicalInput(p, p, drain, typing, false, false)
}

// sendKey writes bytes a key encoder produced for the program. They go out as
// encoded, so the host's Enter line ending does not rewrite a modified Enter
// or Ctrl+M.
func (t *terminal) sendKey(p []byte) bool {
	if t.transferHoldsInput {
		return false
	}
	return t.sendLogicalInput(p, p, true, true, false, true)
}

func (t *terminal) sendLogicalInput(p, logical []byte, drain, typing, unknown, verbatim bool) bool {
	return t.deliverLogicalInput(injectionInput{bytes: p, logical: logical, typing: typing, unknown: unknown, verbatim: verbatim}, drain)
}

// sendEncodedText keeps the bytes of an already encoded shell argument while
// history, recording and completion see its UTF-8 text.
func (t *terminal) sendEncodedText(wire, text []byte) bool {
	if t.transferHoldsInput {
		return false
	}
	return t.deliverLogicalInput(injectionInput{bytes: wire, logical: text, typing: true, encoded: true}, true)
}

func (t *terminal) deliverLogicalInput(input injectionInput, drain bool) bool {
	t.stopExpect()
	t.cancelTOTPWait()
	t.cancelTelnetLogin()
	p, logical, typing, unknown := input.bytes, input.logical, input.typing, input.unknown
	if input.encoded {
		p = logical
	}
	if input.broadcastPaste {
		t.broadcastPasteBypass = true
	}
	// Any other input takes the terminal back from a line-by-line paste: the
	// remaining lines would otherwise be interleaved with what the user is
	// typing. The queue's own writes pass through writing.
	if t.pasteQueue.active && !t.pasteQueue.writing && !t.broadcastPasteBypass {
		t.pasteQueue = terminalPasteQueue{}
	}
	if !t.broadcastPasteBypass {
		t.broadcastPasteBypass = false
	}
	if t.shell == nil || len(p) == 0 {
		return false
	}
	if typing && t.injection.subshell.pending {
		rowText := strings.TrimSpace(t.screen.RowText(t.screen.Cursor().Y))
		if bytes.ContainsAny(p, "\x03\x04") || bytes.ContainsAny(logical, "\x03\x04") || !cmdhistory.PasswordPrompt(rowText) {
			t.injection.subshell = subshellInjection{}
		} else if bytes.ContainsAny(p, "\r\n") || bytes.ContainsAny(logical, "\r\n") {
			t.injection.subshell.outputSeen = false
		}
	}
	if typing {
		t.takeOverInitialization()
	} else {
		t.pauseInitialization()
	}
	if drain && t.takeOutput != nil {
		t.takeOutput()
		if t.shell == nil {
			return false
		}
	}
	if t.exec != nil && (userInterrupts(p) || userInterrupts(logical)) {
		t.finishExec(endUser) // the user took the terminal back; the keys go on to the shell
	}
	if t.injection.holding() {
		t.injection.queueLogical(input)
		return true
	}
	if !routeShellInput(t, input) {
		t.broadcastPasteBypass = false
		return false
	}
	if typing {
		t.selection.clear()
		t.historyHighlightLogical, t.historyHighlightGen = 0, 0
		t.scrollToBottom()
	}
	if unknown {
		t.autofill.UnknownInput()
	} else if len(logical) > 0 {
		t.autofill.Typed(logical)
		if t.expectGuard && bytes.ContainsAny(logical, "\r\n") {
			t.expectGuard = false
		}
	}
	remember := t.historyOn != nil && t.historyOn()
	feed := remember
	if !feed && t.completionFeed != nil {
		feed = t.completionFeed()
	}
	if !feed && t.safetyFeed != nil {
		feed = t.safetyFeed()
	}
	remember := feed && t.historyOn != nil && t.historyOn()
	if feed && !input.draft {
		promptOwned := t.inputGuard.active || (t.promptStarted && t.inputLine && !t.commandActive && !t.screen.Modes().AltScreen)
		t.recorder.SetPromptOwned(promptOwned)
	}
	recScreen := cmdhistory.TermScreen{Term: t.screen}
	input.safetyDraft, input.safetyDraftKnown = t.recorder.CaptureSubmissionDraft(t.safetyCapture, recScreen, t.safetyUnknown)
	if input.draft {
		// Return is already part of the write. The pre-write screen cannot
		// establish an echo and may still show a previous command.
		t.recorder.Reset()
	} else if feed && unknown {
		t.recorder.UnknownInput(recScreen, t.recordingNow())
	} else if feed && len(logical) > 0 {
		if drain && t.takeOutput != nil && bytes.ContainsAny(logical, "\r\n") {
			t.takeOutput()
		}
		if command, ok := t.recorder.Typed(logical, recScreen, t.recordingNow()); ok && remember && t.onCommand != nil {
			t.onCommand(command)
		}
	}
	if input.safetyDraftOwner != nil {
		input.safetyDraftOwner(input.safetyDraft, input.safetyDraftKnown, input.literalReturn())
	}
	var accepted bool
	switch {
	case input.encoded:
		wire := input.bytes
		if !input.verbatim {
			wire = enterLineEnding(wire, t.enterCRLF)
		}
		accepted = t.shell.Write(wire)
	case input.verbatim:
		accepted = t.writeShellVerbatim(input.bytes)
	default:
		t.broadcastPasteBypass = input.broadcastPaste
		accepted = t.writeShellInput(p)
		if !accepted {
			t.pendingBroadcastPaste = injectionInput{}
		}
	}
	if accepted {
		if input.draft && remember && !t.execInputPending &&
			(t.screen.InputEmpty() || t.promptCommandPrompt()) {
			t.recorder.Submitted(logical, t.screen)
		}
		if len(logical) == 1 && (logical[0] == '\r' || logical[0] == '\n' || logical[0] == 3) {
			t.prediction.forgetInputStart()
		}
		if t.promptBlocks {
			t.promptCommandInput(logical, typing && !unknown)
		}
		if typing && !unknown {
			t.noteLogInput(logical)
			if (t.inputGuard.active || t.inputGuard.trackChild) &&
				(string(logical) == "\r" || string(logical) == "\n") {
				if line, ok := t.manualShellSwitchLine(); ok {
					t.noteManualShellSwitch(line)
				}
			}
			t.prediction.rememberInputStart(t, logical)
		}
		t.observePredictionInput()
		t.inputSent = true
		if unknown {
			t.noteShellInput(nil)
			t.inputLine = false
			t.inputGuard.known = false
			t.promptDirty = true
			t.execPendingText = true
			t.execPendingLiteral = true
			t.execPendingCols = -1
			t.execEditedAtPrompt = false
			t.execRowEchoed = false
			t.execSentCtrlL = false
			t.suggestionPending = nil
		} else if len(logical) > 0 {
			t.noteShellInput(logical)
		}
		if input.broadcastPaste {
			t.pendingBroadcastPaste = input
		}
		if bytes.ContainsAny(logical, "\r\n\x03\x04") {
			t.suggestionPending = nil
		}
		t.recording.append(t.recordingNow(), terminalRecordingInput, p)
		if unknown && t.completionUnknown != nil {
			t.completionUnknown()
		} else if t.completionInput != nil && len(logical) > 0 {
			t.completionInput(logical)
		}
	}
	return accepted
}

// sendAssistant types the assistant's capture wrapper into the shell. The
// wrapper is not the user's command: keep it out of command history, terminal
// recording and autofill, and let the capture Tap show the logical command
// instead. The remote shell still sees and can record the wrapper; the shell's
// own history is outside this process's control.
func (t *terminal) sendAssistant(p []byte) bool {
	t.cancelTelnetLogin()
	if t.shell == nil || len(p) == 0 {
		return false
	}
	if t.injection.holding() {
		t.injection.queueAssistant(p)
		return true
	}
	t.selection.clear()
	t.scrollToBottom()
	accepted := t.writeShellInput(p)
	t.inputSent = t.inputSent || accepted
	if accepted {
		t.commandView.prompt = promptCommand{}
		submitted := t.submittedLines
		t.noteShellInput(p)
		// The capture wrapper is one compound shell command even though it
		// contains the newline that ends the user's command and the final
		// newline that submits it. The shell reports one command start for it.
		t.submittedLines = submitted + 1
	}
	return accepted
}

// sendRawInput writes keys the assistant sent as raw input. They go through the
// terminal's own input bookkeeping so a later terminal_exec does not type into
// a half-edited line; they are not the user's command, so the command history
// and completion never see them.
func (t *terminal) sendRawInput(p []byte) bool {
	t.cancelTelnetLogin()
	if t.shell == nil || len(p) == 0 || t.transferHoldsInput || t.injection.holding() {
		return false
	}
	t.injection.subshell = subshellInjection{}
	t.takeOverInitialization()
	t.selection.clear()
	t.scrollToBottom()
	accepted := t.writeShellInput(p)
	t.inputSent = t.inputSent || accepted
	if accepted {
		t.commandView.prompt = promptCommand{}
		t.noteShellInput(p)
		t.lastInputRaw = true
	}
	return accepted
}

// sendSecret writes an autofill answer to the shell. It is not typed input, so
// it is neither recorded nor mistaken for the user's own keys.
func (t *terminal) sendSecret(p []byte) bool {
	t.cancelTelnetLogin()
	t.pauseInitialization()
	if t.shell == nil || len(p) == 0 {
		return false
	}
	if t.injection.holding() {
		t.injection.queueSecret(p)
		return true
	}
	accepted := t.writeShellInput(p)
	t.inputSent = t.inputSent || accepted
	if accepted {
		t.commandView.prompt = promptCommand{}
		if t.injection.subshell.pending {
			t.injection.subshell.outputSeen = false
		}
		t.noteShellInput(p)
	}
	return accepted
}

// noteInput restarts this shell's quiet interval. Any input counts, whether the
// user typed it, an autofill answer wrote it, or a command did.
func (t *terminal) noteInput() {
	if t.clock != nil {
		t.idleLastInput = t.clock()
	}
}

// sendIdleKeepAlive writes the probe into the shell without going through the
// typed-input path: it is neither history nor the user's line, so the recorder,
// autofill and completion never see it.
func (t *terminal) sendIdleKeepAlive(p []byte) bool {
	if t.shell == nil || len(p) == 0 || t.transferHoldsInput {
		return false
	}
	return t.writeShellVerbatim(p)
}

// configureIdleKeepAlive freezes the host's probe for this shell. A damaged
// custom payload is no probe: the shell keeps the setting off until it connects
// again with a valid one. Whether the probe needs a prompt proof is frozen with
// it: the session's channel is the same for the life of the shell.
func (t *terminal) configureIdleKeepAlive(session *Session) {
	t.idleInterval, t.idlePayload, t.idleConsole = 0, nil, false
	host := session.host
	if session.isLocal() || !idleKeepAliveProtocol(host.Protocol) || host.IdleKeepAlive <= 0 {
		return
	}
	payload, err := host.idleInputBytes()
	if err != nil {
		return
	}
	t.idleInterval, t.idlePayload = host.IdleKeepAlive, payload
	t.idleConsole = idleKeepAliveConsole(session)
}

// Restart both quiet intervals when a live shell moves between windows.
// An output timestamp from the old window can be in the new clock's future.
func (t *terminal) adoptIdleClock() {
	if t.clock != nil {
		t.idleLastInput = t.clock()
		if t.shell != nil {
			t.lastShellOutput = t.idleLastInput
		}
	}
}

func (t *terminal) allowScrollbackOnClear() {
	// Mosh sends screen diffs. A full repaint on resize starts with CSI 2J
	// even when the command did not clear anything.
	if _, mosh := t.shell.(*moshShell); !mosh {
		t.screen.AllowScrollbackOnClear()
	}
}

func (t *terminal) noteShellInput(p []byte) {
	t.lastInputRaw = false
	t.cancelTOTPWait()
	t.lastShellInput = t.recordingNow()
	// Debt the shell has proved stale must not outlive the prompt it was
	// proved at: the user's next line would otherwise be counted as typeahead
	// too, and promptReady would never come back for this shell.
	wasSettledClear := t.settledClearPrompt()
	wasCleanEmpty := t.cleanEmptyPromptBeforeInput()
	wasPending := t.execInputPending
	prevClearOnly, prevClearPrompt := t.execInputClearOnly, t.execClearPrompt
	prevClearNeedEcho, prevClearEchoed := t.execClearNeedEcho, t.execClearEchoed
	settledIntegrated := t.commandReporting && t.promptStarted && t.inputLine && !t.inputGuard.active && t.settledIntegratedPrompt()
	t.releaseSettledInput()
	if settledIntegrated && len(p) > 0 {
		t.inputGuard.active = true
	}
	wasDirty := t.promptDirty
	prevPendingText := t.execPendingText
	cleanStart := wasCleanEmpty || (t.folderIntegrationSeen && !t.commandActive && !t.inputLine && !wasDirty && !prevPendingText)
	isClear := len(p) == 1 && p[0] == 12
	if isClear {
		t.allowScrollbackOnClear()
	}
	noInsert := onlyNoInsertPromptKeys(p)
	t.execSentCtrlL = isClear
	t.updatePendingTextForInput(p, cleanStart, wasDirty, prevPendingText, noInsert)
	clearPrompt, clearNeedEcho, clearOnly := t.cleanPromptBeforeClear(p, wasSettledClear, wasDirty, wasPending, prevClearOnly, prevClearNeedEcho, prevClearEchoed, prevClearPrompt)
	t.screen.ResetInputSawText()
	t.inputScreenVersion = t.screen.Version()
	t.inputLineID, t.inputLineVersion = t.screen.LiveCursorStamp()
	t.noteAltExitInput(p)
	t.execInputBufferGen = t.screen.BufferGeneration()
	t.execInputSeq++
	t.execInputClearOnly = clearOnly
	t.execClearPrompt = clearPrompt
	t.execClearNeedEcho = clearNeedEcho
	if isClear && prevClearOnly && prevClearPrompt != "" && !clearNeedEcho {
		t.execClearEchoed = prevClearEchoed
	} else {
		t.execClearEchoed = false
	}
	if !isClear && noInsert && wasCleanEmpty && !wasPending {
		t.execInputPending = false
	} else {
		t.execInputPending = true
	}
	t.execInputSawText = t.screen.AtPrompt() && !t.screen.InputEmpty()
	t.execNewPrompt = false
	t.execCommandEnded = false
	t.noteInput()
	t.passwordHint = ""
	if len(p) > 0 {
		t.keyedSincePrompt = true
	}
	if bytes.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		t.inputLine = false // Enter, Tab, an arrow or Ctrl-R: the line is no longer what was typed
	}
	// Only the untouched prompt can identify a right-hand segment. Remember
	// its whole row so a later erase cannot hide a changed prompt or suffix.
	if t.promptReady && t.execInputSawText && t.screen.FreshRightPrompt() {
		t.inputGuard.promptLeft, t.inputGuard.promptRow, _ = t.screen.LiveCursorRow()
	}
	t.inputGuard.observe(p)
	atPrompt := t.promptReady
	t.promptReady, t.promptStarted = false, false
	t.promptVersion++
	if noInsert {
		if cleanStart {
			t.execEditedAtPrompt = true
		} else if !wasDirty {
			t.execEditedAtPrompt = false
		}
		t.execRowEchoed = !isClear && wasCleanEmpty && !wasPending
		t.promptDirty = true
		return
	}
	// A subsequent prompt must not discard text queued after the last Enter.
	// Cursor movement/deletion is conservative too: only submit/interrupt clears
	// the dirty line; a mere PS1 redraw never authorizes an automatic command.
	// Bracketed paste delivers embedded newlines to the line editor without
	// executing them, so only newlines outside a paste block count as submits.
	const pasteStart, pasteEnd = "\x1b[200~", "\x1b[201~"
	inPaste := false
	for i := 0; i < len(p); i++ {
		if !inPaste && len(p)-i >= len(pasteStart) && string(p[i:i+len(pasteStart)]) == pasteStart {
			inPaste = true
			if cleanStart {
				t.execEditedAtPrompt = true
			} else if !wasDirty {
				t.execEditedAtPrompt = false
			}
			wasDirty, cleanStart = true, false
			t.promptDirty = true
			t.execRowEchoed = false
			i += len(pasteStart) - 1
			continue
		}
		if inPaste {
			if len(p)-i >= len(pasteEnd) && string(p[i:i+len(pasteEnd)]) == pasteEnd {
				inPaste = false
				i += len(pasteEnd) - 1
			} else if p[i] == '\r' || p[i] == '\n' {
				t.screen.BeginMultilineInput()
			}
			continue
		}
		switch b := p[i]; b {
		case '\r', '\n':
			t.screen.EndMultilineInput()
			t.directoryConfirmed = false
			if b == '\n' && i > 0 && p[i-1] == '\r' {
				continue
			}
			// A bare Enter can advance a menu without submitting a command.
			if t.promptDirty {
				t.allowScrollbackOnClear()
			}
			// While a manual su is pending only password replies can
			// reach this point. They will never get their own command marker.
			sub := &t.injection.subshell
			if (t.promptDirty || !atPrompt) && !(sub.manual && sub.started) {
				t.submittedLines++
			}
			t.promptDirty, atPrompt = false, false
			t.execEditedAtPrompt, t.execRowEchoed = false, false
			wasDirty, wasCleanEmpty, cleanStart = false, false, false
			t.promptReturned = false
		case 3:
			t.screen.EndMultilineInput()
			t.promptDirty, t.submittedLines = false, 0
			t.execEditedAtPrompt, t.execRowEchoed = false, false
			wasDirty, wasCleanEmpty, cleanStart = false, false, false
		case 4:
			t.directoryConfirmed = false // EOF can leave a nested shell
			t.promptDirty = true
			t.execEditedAtPrompt, t.execRowEchoed = false, false
			wasDirty, cleanStart = true, false
		default:
			if cleanStart {
				t.execEditedAtPrompt = true
			} else if !wasDirty {
				t.execEditedAtPrompt = false
			}
			wasDirty, cleanStart = true, false
			t.promptDirty = true
			t.execRowEchoed = false
		}
	}
}

func (t *terminal) sendProtocol(p []byte) bool {
	if t.shell == nil || len(p) == 0 {
		return false
	}
	return t.recordProtocol(p, t.writeShellVerbatim(p))
}

// answerQuery writes the terminal's answer to a query the program on the far
// side made (device attributes, colors, mode reports). An answer is not input:
// the program asked for it now and stops waiting shortly, so it is never held
// back with the user's typing while the shell integration is installed. A
// reply that arrived after the window would reach the shell as keystrokes.
// ASCII, so no charset conversion applies.
func (t *terminal) answerQuery(p []byte) bool {
	if t.shell == nil || len(p) == 0 || t.queryRepliesMuted {
		return false
	}
	if transport, ok := t.shell.(interface{ WriteProtocol([]byte) bool }); ok {
		return t.recordProtocol(p, transport.WriteProtocol(p))
	}
	return t.recordProtocol(p, t.shell.Write(p))
}

// Only an accepted submit at a shell prompt can start a log stream. Keep
// ordinary keys (including Enter during logs -f) from unmuting a live stream.
func (t *terminal) noteLogInput(p []byte) {
	submit := len(p) > 0 && (p[len(p)-1] == '\r' || p[len(p)-1] == '\n')
	if t.queryRepliesMuted {
		// Ctrl+C requests termination; output can still be in flight.
		if userInterrupts(p) {
			t.logFollowing = false
			return
		}
		if t.commandReporting {
			return
		}
	}
	if t.commandActive || t.screen.Modes().AltScreen {
		return
	}
	// Without markers a changed prompt may be unrecognizable. After a
	// finite log or ^C, take the row at the first key as the echo prefix
	// so the fallback submit can itself start another log command.
	fallback := t.queryRepliesMuted && !t.logFollowing
	if !t.commandReporting && !t.promptDirty {
		t.logPrompt = t.logPromptAtCursor(fallback)
	}
	if !submit {
		return
	}
	if fallback {
		t.queryRepliesMuted = false
	}
	line := strings.TrimSuffix(strings.TrimSuffix(string(p), "\n"), "\r")
	if t.inputGuard.active && t.inputGuard.known {
		line = t.inputGuard.prefix + line
	} else if t.inputGuard.active {
		// Completion, cursor edits and history recall invalidate the typed
		// prefix. On Enter read the whole echoed input from OSC 133 B,
		// including any pipeline or second command beyond the cursor.
		start, ok := t.screen.InputStart()
		if !ok || line != "" {
			return
		}
		current, _ := t.screen.CurrentLogical()
		if id, found := t.screen.LogicalAt(start.Line); !found || id != current {
			return
		}
		_, end := t.screen.LineRange(start)
		if (end.Line-start.Line+1)*uint64(end.Column+1) > maxInputGuardBytes {
			return
		}
		line = t.screen.SelectedDisplayRange(start, end)
	} else if !t.commandReporting && t.logPrompt != "" {
		text, _, ok := t.screen.LiveLineText(maxInputGuardBytes)
		echo, match := strings.CutPrefix(text, t.logPrompt)
		if !ok || !match {
			return
		}
		line = echo + line
	} else {
		return
	}
	if args := containerLogArgs(line); len(args) != 0 {
		t.muteQueryReplies(followsContainerLogs(args))
	} else if strings.TrimSpace(line) != "" {
		// A follow can end on its own. Require a nonempty command at a
		// recognizable prompt: the log itself can look just like a prompt.
		t.queryRepliesMuted = false
	}
}

func (t *terminal) logPromptAtCursor(allowCustom bool) string {
	before, full, ok := t.screen.LiveCursorRow()
	if emptyShellPrompt(before, full, ok) {
		return before
	}
	// The prompt can be appended directly to an unterminated log line.
	if ok && (allowCustom || t.queryRepliesMuted && t.logPrompt != "" && strings.HasSuffix(before, t.logPrompt)) &&
		strings.TrimSpace(full) == strings.TrimSpace(before) && !cmdhistory.PasswordPrompt(full) {
		return before
	}
	return ""
}

// Match a single log command for the CLIs used by remotetools.LogsCommand.
// A pipe or a following interactive program may need the terminal's replies.
func containerLogArgs(line string) []string {
	if strings.ContainsAny(line, ";&|<>`$()\\\"'\n\r\x1b") {
		return nil
	}
	args := strings.Fields(line)
	if len(args) > 0 && args[0] == "sudo" {
		args = args[1:]
	}
	if len(args) < 3 {
		return nil
	}
	program, args := args[0], args[1:]
	switch program {
	case "docker", "podman", "crictl":
	case "nerdctl":
		if args[0] == "--namespace" && !strings.HasPrefix(args[1], "-") {
			args = args[2:]
		} else if ns, ok := strings.CutPrefix(args[0], "--namespace="); ok && ns != "" {
			args = args[1:]
		}
	default:
		return nil
	}
	if len(args) < 2 || args[0] != "logs" {
		return nil
	}
	return args[1:]
}

func followsContainerLogs(args []string) bool {
	follow := false
	for _, arg := range args {
		if arg == "--" {
			break
		}
		flag, value, assigned := strings.Cut(arg, "=")
		if flag == "--follow" {
			flag = "-f"
		}
		short, ok := strings.CutPrefix(flag, "-")
		if !ok {
			continue
		}
		// -t and -f can be grouped. Stop at a value-taking flag: in
		// -nf the f is the tail argument. An assignment binds to the
		// last flag in the group and a later -f overrides an earlier one.
		for i, opt := range short {
			if opt == 't' {
				continue
			}
			if opt != 'f' {
				break
			}
			follow = true
			if assigned && i == len(short)-1 {
				follow, _ = strconv.ParseBool(value)
			}
		}
	}
	return follow
}

func (t *terminal) muteQueryReplies(follow bool) {
	t.queryRepliesMuted = true
	t.logFollowing = follow
}

func (t *terminal) recordProtocol(p []byte, accepted bool) bool {
	if accepted {
		t.noteInput()
		t.recording.append(t.recordingNow(), terminalRecordingInput, p)
	}
	return accepted
}

func (t *terminal) recordingNow() time.Duration {
	if t.clock == nil {
		return 0
	}
	return t.clock()
}

// shellResult is the outcome of a shell opened away from the window's thread.
type shellResult struct {
	shell Shell
	err   error
	size  termsize.Size // the PTY size requested before opening began
}

// openShell starts the remote shell once the connection is up. Over SSH that
// takes several round trips, so it runs on its own goroutine and pump collects
// the result: the window keeps painting while the server answers.
func (state *State) openShell(session *Session) {
	t := session.term
	if t.shell != nil || t.opening != nil || t.ended || session.conn == nil {
		return
	}
	if session.muxCheckOnOpen {
		session.muxCheckOnOpen = false
		state.checkMuxOnOpen(session)
		return
	}
	if session.muxChecking {
		return // its session is being looked for first
	}
	size := state.terminalSize(t.screen.Size())
	config := sshconn.ShellConfig{Cols: size.Cols, Rows: size.Rows, PixelWidth: size.PixelWidth, PixelHeight: size.PixelHeight, Notify: state.notifyFor(session), Command: session.containerCommand, Sudo: session.containerSudo, SudoPassword: session.containerSudoPassword, Erase: session.host.Backspace.byte()}
	// Local directory restoration needs reports even with file-panel following
	// off. SSH also needs reports for automatic completion, independently of
	// file-panel following and path tabs. A host confined to the interactive
	// session still opts out: its gateway could end the connection on startup.
	// A Windows host is no exception: what its shell is (PowerShell, or cmd.exe
	// that cannot be integrated) is learned by the probe after the shell starts.
	// A container shell is not the host's shell: it has no folder or prompt to
	// report, whether it runs over SSH or in a distribution.
	config.IntegrateShell = session.mcpDuplicate == nil && !session.usesLoginSteps() && session.containerCommand == "" && (session.isLocal() || (!state.shellIntegrationOff && !session.host.NoShellIntegration && session.host.isSSH() && !session.host.bootTerminal() && !session.host.interactiveOnly() &&
		(state.terminalCommandBlocks || session.host.LoginCommand != "" || session.host.LoginSnippet != "" || state.globalLoginFor(session) != "" || session.pendingSnippet != nil || !state.sftpFollowOff || state.sftpTerminalFollow || state.tabTitleMode == tabTitleDirectory ||
			!state.history.suggestOff && !session.host.NoHistory)))
	config.IntegrationToken = t.folderToken
	if !session.isLocal() {
		config.StartDirectory = session.startDirectory
	}
	if session.hasServer() && session.containerCommand == "" {
		var valid bool
		config.SetEnv, valid = parseHostSetEnv(session.host.SetEnv)
		if !valid {
			state.shellOpened(session, nil, invalidHostSetEnvError(state.messages.Tools.ErrSetEnv))
			return
		}
	}
	t.integrated = config.IntegrateShell
	if session.host.ForwardX11 && session.host.isSSH() && !session.host.bootTerminal() {
		environ := x11fwd.CurrentEnviron()
		environ.Server = state.x11Server
		config.X11 = &environ
		config.X11Builtin = state.x11Builtin()
	}
	if session.host.AgentForward && session.host.isSSH() && !session.host.bootTerminal() {
		config.AgentForward = true
	}
	// A host with an explicit remote charset keeps the server's own locale:
	// forcing LANG to UTF-8 would make the server emit UTF-8 that the client
	// then decodes as, say, GB18030.
	if session.host.Encoding != "" && session.host.Encoding != charset.UTF8 {
		config.SkipUTF8Locale = true
	}
	if opener, ok := session.conn.(slowShellOpener); !ok || !opener.opensShellSlowly() {
		shell, err := session.conn.OpenShell(config)
		state.shellOpened(session, shell, err)
		return
	}
	result := make(chan shellResult, 1)
	t.opening = result
	conn, invalidate := session.conn, state.options.Invalidate
	// A borrowed connection can run out of room silently: a gateway may leave
	// the shell request unanswered instead of refusing it, and nothing else
	// would end that wait, so the tab would sit on the connection page forever.
	// A timeout follows the same policy as a refused channel.
	shared, wait := session.shared, state.connectionTimeout
	go func() {
		opened := make(chan shellResult, 1)
		go func() {
			shell, err := conn.OpenShell(config)
			opened <- shellResult{shell: shell, err: err, size: size}
		}()
		var outcome shellResult
		if shared && wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case outcome = <-opened:
				timer.Stop()
			case <-timer.C:
				outcome = shellResult{err: errSharedShellOpenTimeout, size: size}
				// The server may still make the shell later. Nothing will take
				// it, so it is closed when it arrives.
				go func() {
					if late := <-opened; late.shell != nil {
						late.shell.Close()
					}
				}()
			}
		} else {
			outcome = <-opened
		}
		result <- outcome
		if invalidate != nil {
			invalidate()
		}
	}()
}

// errSharedShellOpenTimeout is a borrowed connection that never answered the
// shell request. The tab then connects on its own instead of waiting forever.
var errSharedShellOpenTimeout = errors.New("the shared connection did not open a shell in time")

// collectShell takes the shell opened in the background, once it is there.
func (state *State) collectShell(session *Session) {
	t := session.term
	if t == nil || t.opening == nil {
		return
	}
	select {
	case result := <-t.opening:
		t.opening = nil
		if result.err == nil {
			// Layout may have changed while OpenShell waited for the server.
			// fitTerminal already resized the local screen without a shell, so
			// its size comparison cannot detect the stale PTY after attachment.
			if current := state.terminalSize(t.screen.Size()); current != result.size {
				result.shell.Resize(current)
			}
		}
		state.shellOpened(session, result.shell, result.err)
	default:
	}
}

// releaseShell closes a shell. Closing an SSH shell writes to the network, which
// waits as long as a dead connection does, so that is left to its own goroutine.
func releaseShell(shell Shell) {
	if _, remote := shell.(*sshconn.Shell); remote {
		go shell.Close()
		return
	}
	shell.Close()
}

// abandonShell lets go of a shell still being opened: it is closed when it
// arrives, since nothing is left to take it.
func (t *terminal) abandonShell() {
	if t == nil {
		return
	}
	t.stopExpect()
	t.cancelTOTPWait()
	t.startupText = nil
	if t.opening == nil {
		return
	}
	result := t.opening
	t.opening = nil
	go func() {
		if opened := <-result; opened.shell != nil {
			opened.shell.Close()
		}
	}()
}

// shellOpened is what becomes of a session once its shell is, or is not, open.
func (state *State) shellOpened(session *Session, shell Shell, err error) {
	// A container terminal's privilege is spent once its shell is opened or
	// refused: the source session keeps the authorization and the password for
	// the tools, and this tab keeps neither.
	session.containerSudo, session.containerSudoPassword = false, ""
	t := session.term
	earlyText := t.startupText
	t.startupText = nil
	if state.startupTextSession == session.ID {
		state.startupTextSession = 0
	}
	if err == nil {
		if session.duplicatePending {
			// A copied tab follows normal tab policy on subsequent reconnects.
			session.splitFrom = 0
			if session.mcpDuplicate == nil {
				session.duplicateReturnWorkspace = 0
				session.duplicateReturnSession = 0
			}
		}
		session.duplicatePending = false
	}
	// A restore attaches only on a borrowed connection: refused there, the
	// tab ends and Enter connects it, rather than logging in by itself.
	restoring := session.muxRestoreAttach
	session.muxRestoreAttach = false
	var invalidEnv invalidHostSetEnvError
	if err != nil && !errors.As(err, &invalidEnv) && session.shared && session.redialable() && !restoring {
		// A server limits how many shells one connection may carry. Where the
		// borrowed connection is full, connect separately instead of failing.
		t.say(sgrWarn, fmt.Sprintf(state.messages.ConnShareRefusedFmt, err))
		session.avoidShare = true
		// Only a split inherits the original pane's password. A separate
		// tab may have signed in with a PIN and a one-time code.
		if session.tabShare != nil {
			state.showActionWarning(session.Title, state.messages.ConnTabSeparate)
		} else if lender, ok := state.sessionByIDPointer(session.sharedFrom); ok && lender.typedPassword != "" {
			session.inheritedPasswordName, session.inheritedPassword = lender.typedPasswordName, lender.typedPassword
		}
		state.startConnectionMode(session, session.host, false)
		return
	}
	if err != nil {
		t.ended = true
		t.say(sgrFail, state.shellFailureLine(err))
		session.tone = toneFail
		session.err, session.shellFailed = err, true
		session.finished = state.now()
		// The transport is up but no usable shell came out of it: the session
		// never became usable, and the journal says so without the error text.
		state.submitSessionLogEvent(session, sessionlog.EventShellFailed, 0)
		state.finishSessionLog(session, sessionlog.StatusFailed, sessionlog.ReasonShellFailed)
		state.describe(session)
		return
	}
	if session.isLocal() {
		state.rememberRecentConnection(session)
	}
	if session.muxName != "" {
		// A tab that created its session reaches it again by attaching, so a
		// session that is gone is not replaced by an empty one of its name.
		// Only once it is open: a create refused here, and retried on a
		// connection of its own, must still create.
		session.containerCommand = session.muxKind.AttachCommand(session.muxName)
	}
	// A new shell is a new byte stream: choose its charset and drop any partial
	// character a previous shell left in the decoder.
	t.setEncoding(session.host.Encoding)
	t.backspace = session.host.Backspace
	t.enterCRLF = session.host.EnterCRLF
	if t.decoder != nil {
		t.decoder.Reset()
	}
	t.shell = shell
	t.promptBlocks = state.promptCommandBlocks(session)
	t.promptMenu = !sshconn.StandardImplementation(session.serverVersion)
	t.commandView.prompt = promptCommand{}
	state.startAutoOutputLog(session)
	if reporter, ok := shell.(interface{ Integrated() bool }); ok {
		t.integrated = reporter.Integrated()
	}
	t.screen.SetIsolatedScreenReflow(isolatedScreenReflowShell(shell))
	t.shellSize = state.terminalSize(t.screen.Size())
	t.shellWaiting = false
	t.shellOpened = state.now()
	t.idleLastInput = t.shellOpened
	t.lastShellInput = -1
	t.configureIdleKeepAlive(session)
	state.armIdleKeepAlive(session, state.idleKeepAliveWait(session, t.idleLastInput), t.idleLastInput)
	t.noShellTold = false
	// A connection that drops takes the running program's teardown with it, so
	// the modes it had armed on this screen (the alternate screen, mouse
	// reporting, the kitty keyboard flags) are still on when the next shell
	// arrives. That shell is a process which never asked for any of them, so the
	// screen is handed over clean. Unlike the prompt marker this needs no shell
	// integration and no prompt: a session that hands the terminal straight to a
	// full-screen program is covered too.
	t.screen.ReclaimApplicationModes()
	t.screen.ForgetRunningCommand()
	t.cancelTOTPWait()
	t.autofill.Reset()
	t.telnetLoginHandled = false
	t.cancelTelnetLogin()
	if session.host.Protocol == protocolTelnet {
		t.telnetLogin = state.newTelnetLogin(session)
	}
	clear(t.acceptedKeys)
	state.submitSessionLogEvent(session, sessionlog.EventShellOpened, 0)
	session.logStatus = sessionlog.StatusActive
	forwardNotes := 0
	if reporter, ok := shell.(interface{ X11Err() error }); ok && session.host.ForwardX11 {
		if err := reporter.X11Err(); err != nil {
			line := fmt.Sprintf(state.messages.Tools.X11UnavailableFmt, state.x11Reason(err, runtime.GOOS))
			t.say(sgrWarn, line)
			forwardNotes++
			if forwardNotes == 1 {
				state.status = line
			}
		}
	}
	if noter, ok := shell.(interface{ AgentForwardNote() string }); ok && session.host.AgentForward {
		if note := noter.AgentForwardNote(); note != "" {
			line := fmt.Sprintf(state.messages.Tools.AgentForwardUnavailableFmt, note)
			t.say(sgrWarn, line)
			forwardNotes++
			if forwardNotes == 1 {
				state.status = line
			}
		}
	}
	t.screen.SetReply(func(reply []byte) {
		t.answerQuery(reply)
	})
	t.screen.SetCellPixels(state.cellPixelWidth, state.cellPixelHeight)
	t.triggers = trigger.Watcher{}
	t.triggerTitle = ""
	// An MCP copy must leave the new PTY at its initial menu. Saved login
	// steps and commands still apply to a later, explicit reconnect.
	if session.mcpDuplicate != nil {
		session.mcpDuplicate.report(nil)
	} else {
		t.armInitialization(state, session)
	}
	if session.tabShare != nil && !session.shared {
		state.resumeRestoredTabs(session)
	}
	if local, ok := session.conn.(*localConn); ok && local.backgroundShell && (t.preedit.Composing || len(earlyText) > 0) {
		t.pauseInitialization()
	}
	state.startInjection(session, shell)
	state.probeShellRZ(session)
	state.describe(session)
	if len(earlyText) > 0 && state.acceptsStartupText(session) &&
		!state.guardTerminalText(session, app.TextEvent{Kind: app.TextInsert, Text: string(earlyText)}) {
		state.typed(session, earlyText)
	}
}

func (session *Session) shellPending() bool {
	return session.phase == sshconn.PhaseConnected && !session.host.isDesktop() &&
		session.term != nil && !session.term.live && !session.term.ended
}

// goLive marks that a shell has spoken, so the terminal replaces the
// connection page for good (until the tab connects again).
func (state *State) goLive(session *Session) {
	if t := session.term; !t.live {
		t.live = true
		session.finished = state.now()
	}
}

// A Wake parses output for at most pumpBudget of window-thread time, in slices
// of pumpSlice bytes, and leaves the rest queued for the next frame. Parsing
// costs from a few hundred to a few thousand nanoseconds per hundred bytes
// depending on what the bytes are, so a byte limit is either far under what a
// frame can afford or far over it; the time a frame can spare is what is
// bounded. The budget is half a frame at the 120 Hz wake spacing, which leaves
// the rest to input, painting and everything else on the thread. A slice is
// always parsed, so a Wake makes progress however slow the thread is. The shell
// ending and a caller without an Invalidator keep the old "all at once"
// behavior.
//
// The budget is the frame's, not a terminal's: every session one Wake pumps
// shares one window of it (pumpWindow, which the next Wake opens again), so
// that four panes printing at once cost one budget and not four, and an
// assistant command's output is parsed under it like any other. A command the
// assistant is waiting on is captured by a tap that holds back what may still
// become its completion marker, so parsing its output in slices ends the
// command no later than the frame that carries the marker.
//
// While rx holds maxPumpBacklog unparsed bytes, a Wake drains no more: the
// output stays in the shell's own bounded buffer, whose reader blocks on it
// and so slows the sender down. sshconn and localshell block their reader at
// one megabyte; the mosh client bounds its output the same way. Draining
// everything regardless lets a program that prints faster than the budget
// parses grow rx without bound until the process is OOM-killed (t8y2/motty#976).
const (
	pumpBudget     = time.Second / 240
	pumpSlice      = 32 << 10
	maxPumpBacklog = 1 << 20
)

// pump moves the shell's output into the screen and notices the shell's end.
func (state *State) pump(session *Session) {
	if t := session.term; t != nil {
		state.pumpFor(session, t.pumpBudget)
	}
}

// pumpFor is pump with the time it may spend parsing; see pumpBudget.
func (state *State) pumpFor(session *Session, budget time.Duration) {
	// A running transfer reads the shell itself. Draining here would take the
	// bytes it is waiting for.
	if session.transfer.ownsRead {
		if session.term != nil {
			session.term.renderThrottle.notePump(false)
			session.term.stopExpect()
			session.term.cancelTOTPWait()
			session.term.triggers.ClearPending()
		}
		return
	}
	hidden := state.appAccessBlocked()
	if !hidden {
		state.collectShell(session)
	}
	t := session.term
	if t == nil {
		return
	}
	t.telnetLoginHandled = false
	// Inline images finish decoding in the background; the ones that are ready
	// land here, in the order their bytes arrived.
	t.screen.ApplyImages()
	if t.shell == nil {
		t.renderThrottle.notePump(false)
		return
	}
	if !hidden {
		t.observePredictionInput()
	}
	backlogged := len(t.rx) >= maxPumpBacklog
	if !backlogged {
		t.rx = t.shell.Drain(t.rx) // keep what an earlier frame could not parse
	}
	hadOutput := len(t.rx) > 0
	finished := false
	select {
	case <-t.shell.Done():
		finished = true
		t.rx = t.shell.Drain(t.rx) // output that arrived with the end
	default:
	}
	data := t.rx
	sliced := !finished && state.options.Invalidate != nil
	started := time.Now()
	// The window every session of one Wake shares: the first to parse opens it
	// and the others parse what is left of it, so a Wake over several panes is
	// bounded by one budget. A session that starts after the window ran out
	// still parses a slice, and leaves the rest for the next frame.
	limit := started.Add(budget)
	if state.pumpOpen {
		if state.pumpWindow.Before(limit) {
			limit = state.pumpWindow
		}
	} else {
		state.pumpWindow, state.pumpOpen = limit, true
	}
	consumed := 0
	for consumed < len(data) {
		chunk := data[consumed:]
		if sliced && len(chunk) > pumpSlice {
			// The capacity is cut too: the stages below may append to the chunk
			// and must not write over the output behind it.
			chunk = chunk[:pumpSlice:pumpSlice]
		}
		consumed += len(chunk)
		state.applyOutput(session, chunk)
		if !sliced || !time.Now().Before(limit) {
			break
		}
	}
	// The output log reaches the disk once per pump pass, outside the per-chunk
	// loop, so a slow drive, network share or FUSE mount costs this pass one
	// write instead of stalling frames.
	state.flushTerminalOutputLog(t)
	if finished {
		t.triggers.ClearPending()
	} else {
		state.runTriggers(session)
	}
	// A partial drain says nothing about the prompt. The next wake will
	// finish parsing before either resuming a wait or scanning a new line.
	outputPending := consumed < len(data) || backlogged
	t.renderThrottle.notePump(outputPending && !finished)
	if t.totpWait != nil {
		if hidden || finished {
			t.cancelTOTPWait()
		} else if !outputPending {
			state.advanceTOTPWait(session)
		}
	}
	if t.expect != nil {
		if status := state.advanceExpect(session, outputPending, hidden || finished); status != "" {
			t.stopExpect()
			state.status = status
			if !hidden && !finished {
				t.expectResult, t.expectResultUntil = status, state.now()+2*time.Second
			}
		}
	} else if !t.expectGuard && !hidden && !outputPending && (state.autofillRules.armed || state.passwordAssistOn() || t.loginPassword.open) {
		state.scanAutofill(session)
	}
	switch {
	case consumed < len(data):
		// Move the unparsed suffix to the front of the buffer. The next frame
		// appends new output after it, so order is kept.
		copy(t.rx, t.rx[consumed:])
		t.rx = t.rx[:len(t.rx)-consumed]
		state.options.Invalidate()
	case finished:
		t.rx = nil
	default:
		t.rx = termoutput.AfterDrain(t.rx)
	}
	if backlogged && !finished && state.options.Invalidate != nil {
		// Output was left in the shell's buffer: the next wake must come even
		// when this one parsed all of rx.
		state.options.Invalidate()
	}
	if !hidden || finished {
		state.syncLocalForeground(session, hadOutput, finished)
	}
	if !hidden && !finished && len(t.rx) == 0 {
		state.reconcileSuggestionEcho(session)
	}
	if !hidden && !finished && len(t.rx) == 0 {
		state.completionAfterOutput(session)
	}
	if finished {
		state.shellEnded(session)
	}
}

// applyOutput feeds one slice of the shell's output to the transfer scanner,
// the screen and whatever watches the output.
func (state *State) applyOutput(session *Session, data []byte) {
	t := session.term
	// A previous slice may have finished the command. A command still waiting
	// for a clean prompt has typed nothing yet, either.
	wasExec := t.exec != nil && t.exec.sent
	hidden := state.appAccessBlocked()
	if hidden {
		// An integration handshake may finish while locked. Preserve its
		// parser state, but never release queued typing into the hidden shell.
		t.injection.queued = nil
		t.injection.awaitPrompt = false
	}
	if !wasExec && t.injection.phase == injectionSuppressing {
		rest, applied := state.applyInjection(session, data)
		if !applied {
			return
		}
		data = rest
		if len(data) == 0 {
			return
		}
	}
	// A window that gave up keeps looking for its activation line's echo: the
	// server may deliver the line late, and its echo must not reach the screen
	// then. Recognizing it reopens the window until its ready marker.
	if !wasExec && t.injection.phase == injectionFailed && len(t.injection.echoTag) > 0 {
		emit, caught := state.catchLateEcho(session, data)
		data = emit
		if caught {
			if after, applied := state.applyInjection(session, nil); applied {
				data = append(data, after...)
			}
		}
		if len(data) == 0 {
			return
		}
	}
	var after []byte
	if wasExec && len(data) > 0 {
		data, after = t.feedExec(data)
	}
	state.applyOutputPart(session, data, wasExec, hidden)
	if len(after) > 0 {
		state.applyOutputPart(session, after, false, hidden)
	}
}

// applyOutputPart processes bytes on one side of the command completion marker.
func (state *State) applyOutputPart(session *Session, data []byte, wasExec, hidden bool) {
	t := session.term
	if len(data) > 0 {
		if !hidden {
			data = state.scanTransfer(session, data)
		} else if session.transfer.phase != transferNone {
			// Existing transfers keep their protocol stream; discovering or
			// automatically accepting a new transfer requires an unlocked UI.
			data = state.feedTransfer(session, data)
		} else {
			t.zmodemTail = t.zmodemTail[:0]
		}
	}
	// The transfer scanner needs the raw bytes (a zmodem stream is binary). Text
	// consumers below — the background-output watchers, the recording and the
	// screen — all want one UTF-8 view of the remote output.
	data = t.decodeRemote(data)
	if len(data) == 0 {
		// The completion marker can arrive alone, leaving no bytes to paint
		// but a provisional mark on the row the prompt will reuse.
		if wasExec && t.exec == nil {
			t.markAIBlock(true)
		}
		return
	}
	alertKind, alertOutput := session.outputAlert.kind, session.outputAlert.lastOutput
	state.receiveBackgroundOutput(session)
	t.lastShellOutput = state.now()
	state.recordShellOutput(session, data)
	state.appendTerminalOutputLog(t, data)
	wasAlt := t.screen.Modes().AltScreen
	beforeID, beforeVer := t.screen.LiveCursorStamp()
	t.execPromptReadyChunk = false
	t.aiWriting = wasExec
	state.writeTriggerOutput(session, data, hidden)
	state.noteTelnetLogin(session, data, hidden)
	// Readline repeats the input marker when a resize repaints the same
	// prompt. Only a new marker invalidates the erase for Locate.
	if t.execPromptReadyChunk && !t.screen.PromptRedrawn() {
		t.inputGuard.eraseRequested = false
	}
	if state.backgroundOutputAlerts && !state.outputTerminalVisible(session) && t.screen.PromptRedrawn() {
		// A shell repainting its prompt after a resize is not new output, even
		// though it arrives on the same stream as background output.
		session.outputAlert.kind, session.outputAlert.lastOutput = alertKind, alertOutput
	}
	if t.promptBlocks {
		t.promptCommandOutput()
	}
	if t.shellScrollRegionReset && (t.screen.AtPrompt() || t.screen.ScrollRegionActive()) {
		t.shellScrollRegionReset = false
	}
	t.aiWriting = false
	leftAlt := wasAlt && !t.screen.Modes().AltScreen
	if t.screen.Modes().AltScreen != wasAlt {
		t.recorder.Reset()
	}
	fullScreen := t.fullScreenMode()
	if fullScreen != t.execInFullScreen {
		if t.execInFullScreen && !fullScreen {
			t.execInFullScreen = false
			t.clearCleanAltExit(leftAlt, !t.commandReporting && t.atCleanNestedPrompt())
		} else if !t.execInFullScreen && fullScreen {
			t.execAltExit = altExitNone
			t.execLeftAltAfterInput = false
			t.execDirtyBeforeAlt = t.promptDirty || t.execPendingText
			t.execInFullScreen = true
		}
	} else if !fullScreen && t.execAltExit == altExitArmed && !t.commandReporting && t.atCleanNestedPrompt() {
		t.clearCleanAltExit(leftAlt, true)
	}
	// Unrelated output (such as a window-title OSC or BEL) must never clear
	// execInputPending or execPendingText while user input may still be
	// unechoed. Only an observed line-content change (LiveCursorStamp) or a
	// token-bound OSC 133 prompt acknowledgement may settle pending input.
	afterID, afterVer := t.screen.LiveCursorStamp()
	if t.queryRepliesMuted && !t.logFollowing && !t.commandReporting &&
		(afterID != beforeID || afterVer != beforeVer) && t.logPromptAtCursor(false) != "" {
		t.queryRepliesMuted = false
	}
	t.observePromptOutput(afterID != beforeID || afterVer != beforeVer, t.execPromptReadyChunk)
	if !hidden && t.injection.childDirectory && !t.inputGuard.trackChild && t.exec == nil &&
		!t.login.running && t.screen.KeyboardFlags() == 0 && emptyShellPrompt(t.screen.LiveCursorRow()) {
		// A directory-only child draws a prompt but reports no markers, so no
		// one grants input ownership and the parent's command debt stays on
		// the screen. Track the line here so a further manual su is visible;
		// leave active false so nested-shell checks still see an owned child.
		t.inputGuard.trackChild = true
		before, _, _ := t.screen.LiveCursorRow()
		t.inputGuard.childPrompt = strings.TrimSpace(before)
	}
	if wasExec {
		t.finishConsoleExec(state)
		t.markAIBlock(t.exec == nil)
	}
	t.recorder.Output(state.now())
	if command, logical := t.recorder.SubmittedEcho(t.screen); command != "" {
		state.recordHistoryExecution(session, command, logical, true)
	}
	if !hidden && !t.expectGuard && (state.autofillRules.armed || state.passwordAssistOn() || t.loginPassword.open) {
		t.autofill.Output(state.now())
	}
	if !hidden {
		state.notePasswordPrompt(session)
	}
	if mosh, ok := t.shell.(*moshShell); !ok || mosh.hasRemoteOutput() {
		t.login.output(state.now())
	}
	if t.injection.phase == injectionWaiting {
		t.injection.lastOutput, t.injection.outputSeen = state.now(), true
	}
	if t.injection.subshell.pending {
		t.injection.subshell.lastOutput, t.injection.subshell.outputSeen = state.now(), true
		if afterID != beforeID || afterVer != beforeVer {
			state.observeManualSubshell(session)
		}
	}
	state.goLive(session)
}

// reconnectHint is the line under a session that has ended: how to come back,
// and the key that closes the tab. Naming the close key here means the platform
// shortcut is read off the screen instead of remembered. With no close shortcut
// bound, only reconnecting is said.
func (state *State) reconnectHint() string {
	label := state.shortcuts.chords.Chord(shortcutCloseTab).Label()
	if label == "" {
		return state.messages.SessionReconnectHint
	}
	return fmt.Sprintf(state.messages.SessionReconnectHintFmt, label)
}

// endedHint is the line under a session that has ended. A command tab runs one
// command on a borrowed connection and never dials again (canReconnect), so
// offering Enter there would leave the key doing nothing: it says what the tab
// can still be used for instead.
func (state *State) endedHint(session *Session) string {
	if session.redialable() {
		return state.reconnectHint()
	}
	label := state.shortcuts.chords.Chord(shortcutCloseTab).Label()
	if label == "" {
		return state.messages.SessionCommandEndedHint
	}
	return fmt.Sprintf(state.messages.SessionCommandEndedHintFmt, label)
}

// shellEnded tells the screen the session is over and lets the connection go.
func (state *State) shellEnded(session *Session) {
	session.outputAlert.commandRunning = false
	if session.term != nil && session.term.screen != nil {
		session.term.screen.DropTransientProgramStatus()
	}
	state.closeCompletionPath(session)
	if state.completion.list.active && state.completion.list.sessionID == session.ID {
		state.closeCompletionList()
	}
	if len(state.autofillRules.pick.candidates) > 0 && state.autofillRules.pick.sessionID == session.ID {
		state.closeAutofillPick()
	}
	t := session.term
	// A stream can end with a partial multibyte character still held by the
	// decoder. Flush it to the screen before the session-local closing lines.
	if tail := t.flushRemoteDecoder(); len(tail) > 0 {
		state.recordShellOutput(session, tail)
		state.appendTerminalOutputLog(t, tail)
		t.writeScreen(tail)
	}
	state.goLive(session) // whatever it said, and that it ended, is the terminal's to show
	err := t.shell.Err()
	t.endedClean = err == nil
	now := state.now()
	t.endedByInput = err == nil && t.inputSent && t.lastShellInput >= 0 &&
		now >= t.lastShellInput && now-t.lastShellInput <= cleanExitInputWindow
	if _, stream := session.conn.(*streamConn); stream && err != nil {
		// A stream reports no status once it is up, so this end would otherwise
		// reach the connection log without a cause: the story would stop at
		// "Connected" while the terminal sat on a closed line.
		state.recordConnectionEvent(session, connectionEventConnectionError, safeConnectionLogError(err))
	}
	shellExit := -1
	var exit interface{ ExitStatus() int }
	switch {
	case err == nil:
		shellExit = 0
	case errors.As(err, &exit):
		shellExit = exit.ExitStatus()
	}
	t.shell.Close()
	t.triggers.ClearPending()
	t.shell = nil
	// A program that asked for mouse reports (tmux, a full-screen interface)
	// never turns them off when the connection drops under it. Nothing reads
	// them now, so a drag selects the text it left on screen again.
	t.screen.StopMouseReports()
	t.stopIdleKeepAlive()
	t.stopExpect()
	t.cancelTOTPWait()
	t.cancelTelnetLogin()
	t.telnetLoginHandled = false
	state.abortLoginOnDisconnect(session)
	state.cancelSafetyFor(t)
	t.login = loginCommand{}
	t.injection.abandonUpload()
	t.injection = terminalInjection{}
	t.endExecWithShell(shellExit)
	t.releasePromptWait()
	t.recording.stop()
	state.stopTerminalOutputLog(t)
	t.ended = true
	t.pasteQueue = terminalPasteQueue{}
	t.prediction.reset()
	t.preedit = app.TextState{}
	if state.modal == modalPasteReview && state.modalSession == session.ID {
		state.closeModal()
	}
	if t.told < toldEnded {
		t.told = toldEnded
		m := state.messages
		t.write([]byte("\r\n"))
		line := m.SessionEnded
		if shellExit > 0 {
			line = fmt.Sprintf(m.SessionEndedStatusFmt, shellExit)
		}
		state.sayEndSummary(session, sgrMuted, line)
		t.say(sgrMuted, state.endedHint(session))
	}
	session.tone = toneBusy
	session.busy = false
	state.stopRemoteStats(session)
	// A shell the server ended carries an exit status; a connection that
	// dropped under the shell does not, and its files panel has no connection
	// to browse, so only the former opens the files on its own. A command tab
	// (a container, a multiplexer attach) is not the host's login shell either.
	serverEnded := err == nil || exit != nil
	switch {
	case serverEnded && session.hasServer() && session.containerCommand == "" && !t.inputSent && session.phase == sshconn.PhaseConnected:
		// The server ended a shell nobody had written to: an account that only
		// allows SFTP, a refusal printed and exit 1. The connection is sound and
		// stays, as when the server refuses the shell outright; the tab closes
		// it, or Enter dials again. Show the files directly instead of leaving
		// the refusal as the page the user sees (#4019), but never while the
		// window is in the background, the app is locked, a modal is open, the
		// window is terminal-only, or the tab is about to close on its own.
		if !state.windowInactive && !state.appAccessBlocked() && !state.modalBlocksPanel() && !state.terminalOnly &&
			!state.shouldCloseEndedSession(session) && session.ID == state.activeSessionID && state.activeSection == sectionTerminal {
			state.showFilesPanel(session)
		}
	case state.connectionInUse(session):
		session.keptAfterShell = true
	case session.conn != nil:
		session.conn.Cancel()
	}
}

// connectionInUse reports whether something other than the shell still works
// over the session's connection: its file panel, which may hold transfers, or a
// detached file window. Like OpenSSH, which waits for its other channels, the
// connection stays up for them.
func (state *State) connectionInUse(session *Session) bool {
	if session.files != nil {
		return true
	}
	return state.fileWindowInUse(session)
}

// fileWindowInUse reports whether a file window or file tab of its own still
// works over the session's connection. It is a separate surface, so the terminal
// tab is what keeps its connection alive. The docked file panel does not count:
// it lives inside the terminal tab and goes whenever that tab does.
func (state *State) fileWindowInUse(session *Session) bool {
	w := state.sftpWorkspace
	if w == nil || w.closed || session == nil {
		return false
	}
	for _, tab := range w.allTabs() {
		if !tab.isLocal() && !tab.ownsConnection && tab.sourceSessionID == session.ID {
			return true
		}
	}
	for _, tab := range w.retired {
		if tab != nil && !tab.isLocal() && !tab.ownsConnection && tab.sourceSessionID == session.ID {
			return true
		}
	}
	return false
}

// releaseKeptConnection closes a connection that outlived its shell once the
// last thing using it has gone.
func (state *State) releaseKeptConnection(session *Session) {
	if session == nil || !session.keptAfterShell || state.connectionInUse(session) {
		return
	}
	session.keptAfterShell = false
	if session.conn != nil {
		session.conn.Cancel()
	}
}

// terminalGeometry is where the terminal draws: the area below the window and
// info bars, and the cell grid that fits in it.
type terminalGeometry struct {
	area       gfx.Rect
	left, top  float32 // where cell (0,0) sits
	cols, rows int
	bottomGap  float32 // space below the terminal control, in logical pixels
}

// terminalGeometry lays the terminal out for a window size and cell size.
func terminalLayout(size gfx.Size, cellWidth, cellHeight float32, pad terminalPadding) terminalGeometry {
	return terminalLayoutWithInfoBar(size, cellWidth, cellHeight, infoBarHeight, pad)
}

func terminalLayoutWithInfoBar(size gfx.Size, cellWidth, cellHeight, barHeight float32, pad terminalPadding) terminalGeometry {
	return terminalLayoutWithChrome(size, cellWidth, cellHeight, terminalChrome{top: barHeight}, pad)
}

type terminalChrome struct {
	top        float32
	bottomRows int
	// bottom is a strip under the terminal: the container a shell runs in.
	bottom float32
}

func terminalLayoutWithChrome(size gfx.Size, cellWidth, cellHeight float32, chrome terminalChrome, pad terminalPadding) terminalGeometry {
	return terminalPaneGeometry(gfx.Rect{
		Y:      windowBarHeight,
		Width:  size.Width,
		Height: size.Height - windowBarHeight,
	}, cellWidth, cellHeight, chrome, pad)
}

func terminalPaneGeometry(bounds gfx.Rect, cellWidth, cellHeight float32, chrome terminalChrome, pad terminalPadding) terminalGeometry {
	bounds.Y += chrome.top
	bounds.Height = max(bounds.Height-chrome.top-chrome.bottom, 0)
	grid := terminalGeometryForArea(bounds, cellWidth, cellHeight, pad)
	// A short split gives up its bottom margin before giving up the last
	// usable rows. The control and the PTY lose exactly the same space.
	reserved := min(chrome.bottomRows, max(grid.rows-minTerminalRows, 0))
	grid.rows -= reserved
	grid.bottomGap = float32(reserved) * cellHeight
	grid.area.Height -= grid.bottomGap
	return grid
}

// terminalGeometryForArea lays a terminal's cells out in the rectangle it was
// given, as a terminal control's Draw knows it.
func terminalGeometryForArea(area gfx.Rect, cellWidth, cellHeight float32, pad terminalPadding) terminalGeometry {
	geometry := terminalGeometry{area: area, left: area.X + pad.x + pad.gutter, top: area.Y + pad.top}
	if cellWidth > 0 && cellHeight > 0 {
		geometry.cols = max(int((area.Width-2*pad.x-pad.gutter)/cellWidth), minTerminalCols)
		geometry.rows = max(int((area.Height-pad.top-pad.bottom)/cellHeight), minTerminalRows)
	}
	return geometry
}

const (
	minTerminalCols = 20
	minTerminalRows = 5
)

func (state *State) terminalChromeForSession(sessionID uint32) (terminalChrome, bool) {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok {
		return terminalChrome{}, false
	}
	inSplit := state.paneInSplit(sessionID)
	var chrome terminalChrome
	if session.HostID == localHostID || session.host.isLocalShell() || (session.hasServer() && session.host.System.IsLinux()) {
		chrome.bottomRows = state.terminalBottomRows
	}
	if chrome.bottomRows > 0 && state.expandAlternateScreen(session.term) {
		chrome.bottomRows = 0
	}
	// Every pane in a split keeps the same top chrome whether it owns focus or
	// not. The active pane leaves that strip blank, but reserving it here keeps
	// switching panes from resizing either PTY or clearing a selection. The
	// find bar floats over the grid, so opening it changes no chrome.
	if inSplit {
		chrome.top = infoBarHeight
	}
	if state.terminalInputNoticeVisibleInWorkspace(session) {
		chrome.top += inputNoticeHeight
	}
	if state.workspaceCommandNoticeInWorkspace(session) {
		chrome.top += inputNoticeHeight
	}
	if session.containerName != "" {
		chrome.bottom = containerBarHeight
	}
	return chrome, true
}

// terminalInputNoticeVisibleInWorkspace keeps a split's top chrome equal on
// every pane while any pane shows the locale warning. The warning belongs to
// one shell, but resizing only its pane would change that PTY and its selection
// each time focus moved. The notice itself is still painted only on its owner.
func (state *State) terminalInputNoticeVisibleInWorkspace(session *Session) bool {
	if state.terminalInputNoticeVisible(session) {
		return true
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		return false
	}
	for index := range state.sessions {
		other := &state.sessions[index]
		owner, _, owned := state.deck.PaneForSession(layoutcore.SessionID(other.ID))
		if owned && owner == workspaceID && state.terminalInputNoticeVisible(other) {
			return true
		}
	}
	return false
}

// terminalToolbarSession reports the active terminal whose eventual return to
// the terminal page needs the shared rail's width. It intentionally does not
// depend on activeSection: background terminals must already be fitted to the
// rail while settings or another page covers them.
func (state *State) terminalToolbarSession() (*Session, bool) {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.term == nil || session.restored || session.desk != nil {
		return nil, false
	}
	return session, true
}

// terminalSideRailSession reports the terminal whose shared rail is visible.
// Connection, restored and desktop pages use their own chrome. Find mode keeps
// the rail: its bar floats over the pane rather than taking the rail's room, so
// searching never resizes a PTY or clears a selection.
func (state *State) terminalSideRailSession() (*Session, bool) {
	if state.activeSection != sectionTerminal {
		return nil, false
	}
	session, ok := state.terminalToolbarSession()
	if !ok || state.showsProgress(session) {
		return nil, false
	}
	return session, true
}

// syncTerminalFocus reports xterm focus events (DECSET 1004) whenever the
// visible active terminal changes due to window activation, tab or pane
// switches, section switches, or application lock transitions.
func (state *State) syncTerminalFocus() {
	var focusedID uint32
	if !state.windowInactive && !state.appAccessBlocked() {
		if session, ok := state.terminalSideRailSession(); ok {
			focusedID = session.ID
		}
	}
	for i := range state.sessions {
		session := &state.sessions[i]
		t := session.term
		if t == nil || t.shell == nil || t.ended {
			continue
		}
		want := session.ID == focusedID
		if !t.focusKnown {
			t.focusKnown = true
			t.focusReported = want
			continue
		}
		if t.focusReported == want || t.transferHoldsInput || session.transfer.ownsRead {
			continue
		}
		// A bounded pump can leave part of the mode change in rx or in the shell.
		backlogged := len(t.rx) >= maxPumpBacklog
		if t.takeOutput != nil {
			t.takeOutput()
		}
		if t.ended || t.transferHoldsInput || session.transfer.ownsRead || backlogged || len(t.rx) > 0 {
			continue
		}
		if t.screen.Modes().FocusReporting {
			report := "\x1b[O"
			if want {
				report = "\x1b[I"
			}
			if !t.sendProtocol([]byte(report)) {
				continue // Leave the transition pending for the next Wake.
			}
		}
		t.focusReported = want
	}
}

// paneIsInactive reports a pane that shares its workspace without being the
// active one, which keeps only a compact identity in its bar.
func (state *State) paneIsInactive(sessionID uint32) bool {
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID))
	if !ok {
		return false
	}
	layout, ok := state.deck.Layout(workspaceID)
	return ok && layout.Len() >= 2 && state.deck.ActivePane(workspaceID) != paneID
}

// layout is the terminal geometry for the window as last laid out.
func (state *State) layout() terminalGeometry {
	return state.layoutForSession(state.activeSessionID)
}

func (state *State) layoutForSession(sessionID uint32) terminalGeometry {
	return state.terminalWindowLayout(sessionID)
}

// terminalWindowLayout lays a terminal out where the window paints it: the pane
// rectangle of the workbench page. The terminal pane is a component of the
// window now, so its events and its Draw share these window coordinates.
func (state *State) terminalWindowLayout(sessionID uint32) terminalGeometry {
	var term *terminal
	if session, ok := state.sessionByIDPointer(sessionID); ok {
		term = session.term
	}
	chrome, sessionOK := state.terminalChromeForSession(sessionID)
	if !sessionOK {
		chrome = terminalChrome{top: infoBarHeight}
	}
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID))
	if !ok {
		return terminalLayoutWithChrome(state.viewport, state.cellWidth, state.cellHeight, chrome, state.paddingFor(term, state.viewport.Width))
	}
	fraction, _, ok := state.paneFractionBounds(workspaceID, paneID)
	if !ok {
		return terminalLayoutWithChrome(state.viewport, state.cellWidth, state.cellHeight, chrome, state.paddingFor(term, state.viewport.Width))
	}
	bounds := pixelBounds(state.workspacePixelBoundsFor(workspaceID, state.viewport), fraction)
	return terminalPaneGeometry(bounds, state.cellWidth, state.cellHeight, chrome, state.paddingFor(term, bounds.Width))
}

// fitTerminals gives every session's screen and pty the size the window now
// affords. Background tabs resize too, so switching to one finds it already
// the right size.
func (state *State) fitTerminals() {
	for index := range state.sessions {
		state.fitTerminal(&state.sessions[index])
	}
}

func (state *State) fitWorkspaceTerminals(workspaceID layoutcore.WorkspaceID) {
	for index := range state.sessions {
		owner, _, ok := state.deck.PaneForSession(layoutcore.SessionID(state.sessions[index].ID))
		if !ok || owner != workspaceID {
			continue
		}
		state.fitTerminal(&state.sessions[index])
	}
}

func (state *State) fitTerminal(session *Session) {
	t := session.term
	if t == nil {
		return
	}
	geometry := state.layoutForSession(session.ID)
	cols, rows := t.screen.Size()
	if cols == geometry.cols && rows == geometry.rows {
		return
	}
	t.prediction.reset()
	t.sync = nil
	// Capture before Resize: changing rows resets DECSTBM margins on screen,
	// so resizeShell needs to know a hidden program was managing a scroll
	// region or the alternate screen and must stay synchronized with the pty.
	hadScrollRegion := t.screen.ScrollRegionActive()
	if t.screen.AtPrompt() {
		t.shellScrollRegionReset = false
	}
	syncHidden := t.screen.Modes().AltScreen || hadScrollRegion || t.shellScrollRegionReset
	if t.shell != nil {
		// The shell's console can switch between cooked and raw input while
		// programs start and exit, which decides how its screen reflows.
		t.screen.SetIsolatedScreenReflow(isolatedScreenReflowShell(t.shell))
	}
	// Reflow can push the line count past a power of ten and widen the gutter
	// by one digit; converge before notifying the shell once.
	for range gutterMaxNumberChars {
		t.screen.Resize(geometry.cols, geometry.rows)
		next := state.layoutForSession(session.ID)
		if next.cols == geometry.cols && next.rows == geometry.rows {
			break
		}
		geometry = next
	}
	if hadScrollRegion && !t.screen.ScrollRegionActive() && !t.screen.AtPrompt() {
		t.shellScrollRegionReset = true
	}
	if t.exec != nil {
		// Reflow moves the lines above the cursor, so the command's block goes on
		// from the line it last wrote; everything before that is already marked.
		t.aiFront = t.cursorLine()
	}
	t.selection.clear()
	if t.find.open {
		t.find.refresh(t, state.messages, t.find.scanning && t.find.revealAfterScan)
	}
	if t.shell != nil {
		state.resizeShell(session, geometry.cols, geometry.rows, syncHidden)
	}
}

// shellResizeDelay is how long a size holds before a shell at its prompt is
// told about it. That shell redraws the prompt itself after a resize, and a
// drag changes the columns faster than a remote shell can: every redraw then
// answers a width the screen has already left and lands beside the prompt it
// was going to replace. The screen follows each step; while the pointer is held
// the shells wait for its release, and a size changed by something else waits
// until it holds.
const shellResizeDelay = 100 * time.Millisecond

// resizeShell gives a shell the size its pane now affords. A shell at a prompt,
// an idle shell whose terminal is not painted (hidden behind the settings page,
// another workspace or a background tab), and any shell whose size changes
// with the pointer down is told through settleShellResize or flushShellSizes;
// a program that draws its own screen on a painted terminal—or a hidden
// terminal running in the alternate screen or with active DECSTBM margins—is
// told at once so its output never targets a stale grid or reset scroll region.
// An idle hidden terminal waits because a window-change makes an idle shell
// redraw its prompt, and that repaint must not arrive as unseen background output.
func (state *State) resizeShell(session *Session, cols, rows int, syncHidden bool) {
	t := session.term
	keepSyncHidden := t.shellSyncWhenHidden && t.shellWaiting
	t.shellWaiting = false
	t.shellSyncWhenHidden = false
	if t.shell == nil {
		return
	}
	sync := syncHidden || keepSyncHidden
	if !state.pointerHeld && !t.screen.AtPrompt() && (state.terminalOnScreen(session) || sync) {
		// The pane's fit is authoritative: a program that draws its own screen
		// is told even when the size reads as the one it has, as it always has
		// been, and the pixels are current either way.
		state.tellShellSize(t, state.terminalSize(cols, rows))
		return
	}
	state.queueShellSize(t, cols, rows)
	if sync && !t.screen.AtPrompt() && t.shellWaiting {
		t.shellSyncWhenHidden = true
	}
}

// queueShellSize records a size a shell should hear once it can be told. It
// takes the size and pixels again when the wait ends.
func (state *State) queueShellSize(t *terminal, cols, rows int) {
	if state.terminalSize(cols, rows) == t.shellSize {
		return
	}
	t.wantCols, t.wantRows, t.shellWaiting, t.shellWaitAt = cols, rows, true, state.options.WallNow()
}

// settleShellResize tells a waiting shell its size once the size has held for
// shellResizeDelay, and asks for the frame that does it. A held pointer keeps
// the shells waiting for its release instead.
func (state *State) settleShellResize(canvas *gfx.Canvas, session *Session) {
	t := session.term
	if t == nil || !t.shellWaiting || t.shell == nil || state.pointerHeld {
		return
	}
	if wait := shellResizeDelay - state.options.WallNow().Sub(t.shellWaitAt); wait > 0 {
		canvas.RequestFrameIn(wait)
		return
	}
	t.shellWaiting = false
	t.shellSyncWhenHidden = false
	// The pixels are taken now rather than when the wait began: a font or
	// display-scale change during the delay belongs in this size too.
	if size := state.terminalSize(t.wantCols, t.wantRows); size != t.shellSize {
		state.tellShellSize(t, size)
	}
}

// flushShellSizes tells every waiting shell the size its pane settled on when
// the pointer is released.
func (state *State) flushShellSizes() {
	for index := range state.sessions {
		session := &state.sessions[index]
		t := session.term
		if t == nil || !t.shellWaiting || t.shell == nil || (!state.terminalOnScreen(session) && !t.shellSyncWhenHidden) {
			continue
		}
		t.shellWaiting = false
		t.shellSyncWhenHidden = false
		if size := state.terminalSize(t.wantCols, t.wantRows); size != t.shellSize {
			state.tellShellSize(t, size)
		}
	}
}

func (state *State) tellShellSize(t *terminal, size termsize.Size) {
	t.shellSyncWhenHidden = false
	t.shellSize = size
	t.shell.Resize(size)
}

// Resize is the window-size callback: the terminals follow the window.
func (state *State) Resize(size gfx.Size) {
	state.viewport = size
	state.fitTerminals()
	state.fitSFTP(size)
	// Both panels stay open when the window docks them, but a window that grew
	// too narrow for both must not leave the assistant under the monitor.
	state.reconcileWorkspacePanels(size, 0)
}

// terminalSession finds the session whose terminal owns a hit.
func (state *State) terminalSession(hit gfx.ID) *Session {
	if hit.Scope() != hitTerminalList {
		return nil
	}
	for index := range state.sessions {
		if state.sessions[index].ID == uint32(item(hit)) {
			return &state.sessions[index]
		}
	}
	return nil
}

// TerminalInput resolves the native text surface for a focused terminal: a
// preedit surface at the cursor cell where input methods compose, and the
// receiver of committed text and pastes. The returned value is reused.
func (state *State) TerminalInput(context app.TextInputContext) *app.TextInput {
	if context.ID == hitAICLILoginTerminal {
		return state.aiCLILoginInput(context)
	}
	session, local, embedded := state.decodePaneHit(context.ID)
	if embedded {
		context.ID = local
	}
	if session == nil {
		session = state.terminalSession(context.ID)
	}
	if session == nil {
		session = state.terminalPageSession(context.ID)
	}
	if session == nil {
		session = state.terminalSessionWithoutTerm(context.ID)
	}
	if session == nil || session.term == nil || state.activeSessionID != 0 && session.ID != state.activeSessionID {
		// Typing goes nowhere from here, and the page cannot show it: the text
		// system simply gets no surface. Saying why, once per cause rather than
		// once per paint, is what turns "the keyboard stopped working" in a bug
		// report into a diagnosis. The reason is a fixed string, so nothing that
		// could identify a host or an account reaches the log.
		state.noteTerminalInputGap(session)
		return nil
	}
	if session.desk != nil {
		return state.desktopTextInput(session)
	}
	if input := state.terminalPageText(session, context); input != nil {
		return input
	}
	return state.terminalTextInputFor(session)
}

// terminalTextInputFor is the text surface of a terminal: a preedit surface at
// the cursor cell where input methods compose, and the receiver of committed
// text and pastes. The returned value is reused.
func (state *State) terminalTextInputFor(session *Session) *app.TextInput {
	t := session.term
	if t == nil {
		return nil
	}
	cursor, geometry := t.caretLayout(state.layoutForSession(session.ID), state.cellWidth, state.cellHeight)
	if caretX, ok := t.prediction.caretX(state.now()); ok {
		cursor.X = caretX
	}
	cells := 1
	if t.preedit.Composing {
		cells += displayCells(t.preedit.Value)
	}
	t.input.Bounds = gfx.Rect{
		X:     geometry.left + float32(cursor.X)*state.cellWidth,
		Y:     geometry.top + float32(cursor.Y)*state.cellHeight,
		Width: float32(cells) * state.cellWidth, Height: state.cellHeight,
	}
	t.input.FontSize = state.terminalFontSize
	t.input.MonoFace = state.terminalFontFace
	t.input.Color = state.termPal.termFG
	t.input.State = t.preedit
	t.input.AltSendsEscape = state.terminalOption == terminalOptionMeta
	// A waiting account password prompt takes keys the way a masked field does:
	// the host input method stays off its native input so the password is typed
	// as the keyboard layout's keys instead of being composed. Output that moves
	// past the prompt hands the method back.
	t.input.DisableIME = t.passwordHint != ""
	// A program that asked for kitty keyboard enhancements, xterm
	// modifyOtherKeys or win32 input records needs presses, releases and raw
	// printable keys, which Viva only delivers when the terminal asks for key
	// releases.
	t.input.KeyReleases = t.keyReleases()
	if t.input.OnEvent == nil {
		// Closing or moving a tab shifts the session slice. Keep the identity,
		// not a pointer to a slot that may be cleared or hold another session.
		sessionID := session.ID
		t.input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
			return state.terminalText(sessionID, event), nil
		}
	}
	return &t.input
}

// noteTerminalInputGap records why a terminal the shell cannot reach got no
// text surface. It is called from the paint path, so it reports a given cause
// once: the same gap repainted every frame would flood the log, and the
// diagnostics report keeps only the last few hundred lines. The key is the
// reason and the session it concerns, both stable across frames; the hit that
// asked is not, because the pane it names is re-derived on every paint.
func (state *State) noteTerminalInputGap(session *Session) {
	var note string
	var id uint32
	switch {
	case session == nil:
		note = "no session for the focused terminal"
	case session.term == nil:
		note, id = "session has no terminal", session.ID
	case session.ID != state.activeSessionID:
		note, id = "session is not the active one", session.ID
	default:
		return
	}
	key := fmt.Sprintf("%s %d", note, id)
	if key == state.inputGapNote {
		return
	}
	state.inputGapNote = key
	log.Printf("motty: terminal input has no surface: %s", note)
}

// Early text belongs to the focused local terminal alone. Do not replay it
// into a changed input target or a broadcast whose recipients may have changed.
func (state *State) acceptsStartupText(session *Session) bool {
	return session.isLocal() && state.activeSection == sectionTerminal && state.activeSessionID == session.ID &&
		state.modal == modalNone && !state.terminalMenu.open && !state.broadcasting(session.ID) && !state.appAccessBlocked() &&
		!session.term.ended && !session.term.transferHoldsInput
}

// Once the keyboard leaves the terminal, coming back starts a new batch.
func (state *State) discardBlurredStartupText(focus gfx.ID) {
	id := state.startupTextSession
	if id == 0 || id == state.activeSessionID && !focus.IsZero() && focus == state.activeTerminalFocusHit() {
		return
	}
	if session, ok := state.sessionByIDPointer(id); ok && session.term != nil {
		session.term.startupText = nil
	}
	state.startupTextSession = 0
}

// terminalText applies a text-system event to a session's terminal.
func (state *State) terminalText(sessionID uint32, event app.TextEvent) app.TextState {
	var session *Session
	for index := range state.sessions {
		if state.sessions[index].ID == sessionID {
			session = &state.sessions[index]
		}
	}
	if session == nil || session.term == nil {
		return app.TextState{}
	}
	t := session.term
	if state.terminalMenu.open && state.modal == modalNone {
		// Only a key press can invoke a menu mnemonic. A late IME update
		// must leave the underlying terminal and its composition untouched.
		return t.preedit
	}
	// Native input, including IME composition and a paste without text,
	// can arrive without a key event.
	state.tabHover = windowTabHover{}
	// Text the user supplies, typed or pasted, takes the password offer back:
	// Enter after it must submit what the user supplied, not the highlighted
	// saved password.
	if len(state.autofillRules.pick.candidates) > 0 && state.autofillRules.pick.sessionID == sessionID &&
		(event.Kind == app.TextInsert || event.Kind == app.TextPaste ||
			(event.Kind == app.TextSetMarked && event.Text != "")) {
		state.closeAutofillPick()
	}
	waitingPaste := t.pasteQueue.waitForPrompt
	if event.Kind == app.TextInsert || event.Kind == app.TextPaste || (event.Kind == app.TextSetMarked && event.Text != "") {
		t.takeOverInitialization()
		if waitingPaste {
			state.cancelPasteQueue(t)
		}
	}
	redraw := false
	switch event.Kind {
	case app.TextInsert:
		t.preedit = app.TextState{}
		if local, ok := session.conn.(*localConn); ok && local.backgroundShell && t.shell == nil &&
			(local.prepareOnWake || t.opening != nil) && state.acceptsStartupText(session) {
			// Only committed text is safe to hold. Never defer Enter, control
			// sequences or a paste; they can act on an unseen prompt.
			const maxStartupText = 4096
			if len(event.Text) <= maxStartupText-len(t.startupText) && utf8.ValidString(event.Text) &&
				strings.IndexFunc(event.Text, unicode.IsControl) < 0 {
				t.startupText = append(t.startupText, event.Text...)
				state.startupTextSession = session.ID
			}
			return app.TextState{Redraw: true}
		}
		if state.modal == modalTerminalInput || state.guardTerminalText(session, event) {
			return app.TextState{Redraw: true}
		}

		// Typed text is short; a stack buffer keeps this off the heap per key.
		var scratch [16]byte
		input := append(scratch[:0], event.Text...)
		if state.typed(session, input) {
			// The typed text is drawn at once, ahead of the server's echo; the
			// event asks for that frame, which committed terminal text otherwise
			// never gets.
			redraw = t.prediction.input(t, input, state.now(), t.inputLine && !session.isLocal(), t.lastInputID)
		}
	case app.TextPaste:
		if state.modal != modalNone {
			return app.TextState{Redraw: true}
		}
		state.cancelPasteQueue(t)
		if state.reviewTerminalPaste(session, event.Text) {
			return app.TextState{Redraw: true}
		}
		if state.guardTerminalText(session, event) {
			return app.TextState{Redraw: true}
		}
		_, redraw = state.pasteTerminal(session, event.Text)
	case app.TextPasteNoText:
		if state.modal != modalTerminalInput && state.pasteClipboardImage(session) {
			return app.TextState{}
		}
		if state.modal != modalTerminalInput && t.screen.Modes().BracketedPaste {
			state.typed(session, term.EncodePaste("", true))
		}
	case app.TextSetMarked:
		redraw = t.prediction.reset()
		runes := utf8.RuneCountInString(event.Text)
		t.preedit = app.TextState{
			Value: event.Text, Selection: event.MarkedSelection,
			Composition: app.TextRange{End: runes}, Composing: runes > 0,
		}
	case app.TextUnmark:
		redraw = t.prediction.reset()
		t.preedit = app.TextState{}
	}
	result := t.preedit
	// A program can read without echoing. Hide the stop button immediately.
	result.Redraw = redraw || waitingPaste && !t.pasteQueue.active
	return result
}

// displayCells is how many terminal cells text occupies.
func displayCells(value string) int {
	cells := 0
	for _, r := range value {
		cells += term.Width(r)
	}
	return cells
}

// acceptedKey is a key press the terminal took for a prompt-level overlay. The
// program that asked for win32 input records sees presses and releases, so the
// release of a press it never got is dropped, along with its repeats.
type acceptedKey struct {
	key  gfx.Key
	text string
}

// keyReleases reports whether the terminal expects raw key presses and
// releases from the platform (kitty keyboard flags, xterm modifyOtherKeys,
// or win32 input mode).
func (t *terminal) keyReleases() bool {
	return t.screen.KeyboardFlags() != 0 || t.screen.ModifyOtherKeys() != 0 || t.screen.Modes().Win32Input
}

func (t *terminal) scrollPage(key gfx.Key) gfx.EventResult {
	_, rows := t.screen.Size()
	delta := rows - 1
	if key == gfx.KeyPageDown {
		delta = -delta
	}
	t.scrollLines(delta)
	return gfx.EventResult{Handled: true, Repaint: true}
}

// noteAcceptedKey remembers a press consumed by the application. Its repeat
// and, for protocols that encode releases, release still belong to that press.
func (t *terminal) noteAcceptedKey(event gfx.KeyEvent) {
	if !event.Release && !event.Repeat {
		if t.acceptedKeys == nil {
			t.acceptedKeys = make(map[acceptedKey]struct{})
		}
		t.acceptedKeys[acceptedKey{key: event.Key, text: event.Text}] = struct{}{}
	}
}

// consumeAcceptedKey reports whether event repeats or ends a press consumed by
// the application. A fresh non-repeat press clears any stale entry left when
// the terminal did not receive key releases, so subsequent repeats reach the shell.
func (t *terminal) consumeAcceptedKey(event gfx.KeyEvent) bool {
	key := acceptedKey{key: event.Key, text: event.Text}
	if !event.Release && !event.Repeat {
		delete(t.acceptedKeys, key)
		return false
	}
	if _, ok := t.acceptedKeys[key]; !ok {
		return false
	}
	if event.Release {
		delete(t.acceptedKeys, key)
	}
	return true
}

// terminalKey encodes keys left unclaimed by the application shortcut routes.
// Unclaimed Command chords are forwarded after kitty keyboard negotiation. On
// macOS, before that, Command+Left, Command+Right and Command+Backspace are
// line edits: Control chords for a shell, Home and End for a full-screen program.
func (state *State) terminalKey(session *Session, event gfx.KeyEvent) gfx.EventResult {
	t := session.term
	if !event.Release && !event.Repeat {
		t.screen.MarkProgramStatusSeen()
	}
	// The find bar closes from the terminal grid too, not only from its own
	// field: Escape there dismissed the search instead of being typed into the
	// shell, so a user who clicked back into the terminal still leaves it with
	// one key, as a search bar does elsewhere. noteAcceptedKey keeps the find
	// bar's Escape out of a program that asked for key releases: its repeat and
	// release arrive after the bar closes, and consumeAcceptedKey drops them.
	if t.find.open && event.Key == gfx.KeyEscape && event.Modifiers == 0 && !event.Release {
		t.noteAcceptedKey(event)
		return state.closeTerminalFind(session)
	}
	handled := gfx.EventResult{Handled: true}
	if event.Key == gfx.KeyCapsLock {
		// Caps Lock is the platform's lock state, not typing: the program gets
		// the characters it types, and no terminal protocol encodes the key.
		return handled
	}
	if t.preedit.Composing && event.Key == gfx.KeyEnter && event.Modifiers == 0 && !t.screen.Modes().AltScreen {
		return handled
	}
	if t.consumeAcceptedKey(event) {
		if !event.Release && t.shell != nil && event.Modifiers&gfx.ModifierShift != 0 &&
			event.Modifiers&gfx.ModifierMeta == 0 && !t.screen.Modes().AltScreen &&
			(event.Key == gfx.KeyPageUp || event.Key == gfx.KeyPageDown) {
			return t.scrollPage(event.Key)
		}
		return handled
	}
	if event.Modifiers&gfx.ModifierMeta != 0 && !event.Key.IsModifier() {
		// A Command chord the user bound to accepting a suggestion is checked
		// before the platform's line edits, which would rewrite it. The program
		// keeps its keys only where it negotiated a keyboard protocol of its
		// own; win32 input records are how a local console shell receives keys.
		if t.screen.KeyboardFlags() == 0 && state.ghostKey(session, event) {
			t.noteAcceptedKey(event)
			return handled
		}
		if letter, ok := term.CommandLineEdit(event.Key, event.Modifiers); ok && keymap.Primary == gfx.ModifierMeta &&
			t.screen.KeyboardFlags() == 0 {
			// The macOS line edit applies only where the program negotiated no
			// keyboard protocol; one that did receives the real Super chord
			// below. A shell reads them as the Control chords it binds. A
			// full-screen program has no such convention (Ctrl+A and Ctrl+E mean
			// something else in vim, Ctrl+U in less and nano), but every one of
			// them knows Home and End.
			switch {
			case !t.screen.Modes().AltScreen:
				event.Key, event.Modifiers, event.Text, event.Typed = gfx.KeyUnknown, gfx.ModifierControl, letter, ""
			case event.Key == gfx.KeyLeft:
				event.Key, event.Modifiers, event.Text, event.Typed = gfx.KeyHome, 0, "", ""
			case event.Key == gfx.KeyRight:
				event.Key, event.Modifiers, event.Text, event.Typed = gfx.KeyEnd, 0, "", ""
			default:
				// No key stands for deleting back to the line start there, so
				// the chord stays with the application like any other.
				return handled
			}
		} else if t.screen.KeyboardFlags() == 0 || state.shortcutBound(event) {
			// A chord the application has bound belongs to it even where the
			// action does not apply: the router has already declined it for this
			// context, and sending it on would hand the program a Super key it
			// never asked for.
			return handled
		}
	}
	if event.Modifiers == gfx.ModifierControl|gfx.ModifierShift && event.Text == "c" {
		if event.Release || event.Repeat {
			return handled
		}
		t.noteAcceptedKey(event)
		return state.copySelection(session)
	}
	if t.shell == nil {
		if event.Key == gfx.KeyBackspace && event.Modifiers == 0 && !event.Release &&
			!t.preedit.Composing && len(t.startupText) > 0 && state.acceptsStartupText(session) {
			end := text.PreviousGraphemeBoundary(string(t.startupText), len(t.startupText))
			t.startupText = t.startupText[:end]
			return handled
		}
		// Nothing is listening: Enter starts the session again.
		if event.Key == gfx.KeyEnter && !event.Repeat && state.canReconnect(session) {
			state.reconnect(session)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		// Every other key is swallowed, which looks exactly like a frozen window.
		// A shell that ended has already said so on the screen, so the status is
		// only needed when that message never ran: a tab restored locally, or a
		// shell that never opened.
		if t.told < toldEnded && !event.Release {
			state.status = state.messages.SessionNoShellInput
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return handled
	}
	if event.Modifiers&gfx.ModifierShift != 0 && event.Modifiers&gfx.ModifierMeta == 0 && !t.screen.Modes().AltScreen &&
		(event.Key == gfx.KeyPageUp || event.Key == gfx.KeyPageDown) {
		if event.Release {
			return handled
		}
		t.noteAcceptedKey(event)
		return t.scrollPage(event.Key)
	}
	modes := t.screen.Modes()
	if t.screen.KeyboardFlags() == 0 && state.ghostKey(session, event) {
		t.noteAcceptedKey(event)
		return handled
	}
	if event.Key == gfx.KeyEnter {
		return state.terminalEnter(session, event)
	}
	var bytes []byte
	win32Key := false
	if !modes.Win32Input && runtime.GOOS == "darwin" && t.screen.KeyboardFlags() == 0 && !modes.AltScreen &&
		event.Modifiers == gfx.ModifierAlt && !event.Release {
		// Match macOS Terminal's word movement when the shell owns the key.
		// Alternate-screen programs and negotiated keyboard modes keep their keys.
		//
		// This stays in the application on purpose: which bytes a Mac viewer
		// sends for Option+arrow is terminal-emulation behaviour, which belongs
		// here rather than in the framework's key encoder. Viva keeps encoding
		// what the protocol defines; this is the platform convention layered on
		// top of a shell that negotiated nothing.
		//
		// Modifiers must be exactly Alt: Shift+Option is macOS's "select a whole
		// word", a different intent that the default encoding serves, so it is
		// deliberately left to fall through.
		switch event.Key {
		case gfx.KeyRight:
			bytes = []byte("\x1bf")
		case gfx.KeyLeft:
			bytes = []byte("\x1bb")
		}
	}
	if len(bytes) == 0 {
		bytes, win32Key = t.encodeTerminalKey(event)
	}
	if len(bytes) > 0 {
		if event.Release || event.Key.IsModifier() {
			// Key state is not typing: it reaches the program, but leaves the
			// selection and the scrollback view where the user put them.
			if win32Key {
				state.typedWin32Key(session, bytes, nil, false)
			} else {
				state.typedKeyState(session, bytes)
			}
			return handled
		}
		logical := bytes
		if win32Key {
			logical = term.Win32LogicalKey(event)
		}
		scrolled := t.scrolledBack()
		proof := t.inputLine && !session.isLocal()
		var accepted bool
		if win32Key {
			accepted = state.typedWin32Key(session, bytes, logical, true)
		} else {
			accepted = state.typedKey(session, bytes)
		}
		if accepted {
			handled.Repaint = t.applyTypedKeyPrediction(logical, state.now(), proof) || scrolled
		} else {
			handled.Repaint = scrolled
		}
	}
	return handled
}

// applyTypedKeyPrediction updates the prediction overlay after a key was
// accepted by the shell: editing/cursor keys are predicted locally, Tab/Enter
// seal an existing guess, and all other keys reset it.
func (t *terminal) applyTypedKeyPrediction(logical []byte, now time.Duration, proof bool) bool {
	if handled, redraw := t.prediction.key(t, logical, now, proof, t.lastInputID); handled {
		return redraw
	}
	return t.prepareTypedKey(logical)
}

// prepareTypedKey reports whether typing will change the view or its prediction.
func (t *terminal) prepareTypedKey(logical []byte) bool {
	scrolled := t.scrolledBack()
	if len(logical) == 1 && (logical[0] == '\t' || logical[0] == '\r' || logical[0] == '\n') {
		return t.prediction.seal() || scrolled
	}
	return t.prediction.reset() || scrolled
}

func (t *terminal) encodeTerminalKey(event gfx.KeyEvent) ([]byte, bool) {
	modes := t.screen.Modes()
	if modes.Win32Input {
		if packet := term.EncodeWin32Key(event); len(packet) > 0 {
			return packet, true
		}
	}
	return term.EncodeKeyEventWithModifyOtherKeys(event, t.screen.KeyboardFlags(), t.screen.ModifyOtherKeys(), modes.AppCursorKeys, t.backspace.byte()), false
}

// Each pane encodes a physical Enter for its own host and keyboard protocol.
// The editor, history and completion still see a single logical return.
func (state *State) terminalEnter(source *Session, event gfx.KeyEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if source.term.transferHoldsInput {
		return result
	}
	send := func(target *Session, approved bool) bool {
		t := target.term
		wire, win32 := t.encodeTerminalKey(event)
		if len(wire) == 0 {
			return true // this pane ignores releases; another pane may have requested them
		}
		if event.Release {
			return t.sendKeyState(wire)
		}
		logical := []byte("\r")
		if target == source {
			result.Repaint = t.prepareTypedKey(logical)
			if len(logical) > 0 {
				state.completionFlushPendingCycle(source)
			}
		}
		// Review the semantic Return, but preserve the protocol packet (and
		// the original line ending for modified Return) when writing it.
		input := injectionInput{
			bytes: wire, logical: logical, typing: true,
			encoded:  win32 || event.Modifiers != 0 || !bytes.Equal(wire, logical),
			verbatim: event.Modifiers != 0,
		}
		if approved && state.safetyOn(target) {
			if !state.commandSafetyOneShotEligible(t) {
				return false
			}
			state.commandSafetyToken++
			t.approvalToken, t.approvalBytes = state.commandSafetyToken, wire
			input.approved, input.approvalToken = true, t.approvalToken
			defer func() { t.approvalToken, t.approvalBytes = 0, nil }()
		}
		accepted := t.deliverLogicalInput(input, !input.approved)
		if accepted {
			state.wakeTypingBehindProbe(target)
		}
		return accepted
	}
	if !state.broadcasting(source.ID) {
		send(source, false)
		return result
	}
	targets := []reviewedTerminalTarget{snapshotReviewedTarget(source)}
	state.forEachBroadcastPeer(source.ID, func(peer *Session) {
		targets = append(targets, snapshotReviewedTarget(peer))
	})
	var resume func([]reviewedTerminalTarget, bool)
	resume = func(remaining []reviewedTerminalTarget, approved bool) {
		for i, target := range remaining {
			peer, ok := state.sessionByIDPointer(target.id)
			if !ok || peer.term != target.owner || peer.term.folderToken != target.token {
				continue
			}
			if !send(peer, approved) && state.modal == modalCommandSafety {
				if state.commandSafety.pending.owner == peer.term {
					state.commandSafety.pending.afterSend = func() { resume(remaining[i+1:], false) }
				}
				return
			}
		}
	}
	if send(source, false) {
		resume(targets[1:], false)
	} else if state.modal == modalCommandSafety && state.commandSafety.pending.owner == source.term {
		state.commandSafety.pending.afterSend = func() { resume(targets[1:], true) }
		result.Repaint = true
	}
	return result
}

// terminalToolbarKey keeps arrow navigation inside the visible tool rail.
// Paint scrolls the rail to the new focus on the following frame, which makes
// controls outside a short pane reachable without sending escape sequences to
// the shell.
func (state *State) terminalToolbarKey(session *Session, event gfx.KeyEvent) (gfx.EventResult, bool) {
	if session == nil || session.term == nil || session.ID != state.activeSessionID ||
		event.Modifiers != 0 || event.Release || session.term.railCount == 0 {
		return gfx.EventResult{}, false
	}
	t := session.term
	index := -1
	for at := 0; at < t.railCount; at++ {
		if t.railIDs[at] == event.Target {
			index = at
			break
		}
	}
	if index < 0 {
		return gfx.EventResult{}, false
	}
	next := index
	switch {
	case event.Key == gfx.KeyUp:
		for at := index - 1; at >= 0; at-- {
			if t.railEnabled[at] {
				next = at
				break
			}
		}
	case event.Key == gfx.KeyDown:
		for at := index + 1; at < t.railCount; at++ {
			if t.railEnabled[at] {
				next = at
				break
			}
		}
	case event.Key == gfx.KeyHome:
		for at := 0; at < t.railCount; at++ {
			if t.railEnabled[at] {
				next = at
				break
			}
		}
	case event.Key == gfx.KeyEnd:
		for at := t.railCount - 1; at >= 0; at-- {
			if t.railEnabled[at] {
				next = at
				break
			}
		}
	default:
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: next != index, Focus: t.railIDs[next], FocusVisible: true}, true
}

// shortcutBound reports whether the shortcut table reserves the chord here.
func (state *State) shortcutBound(event gfx.KeyEvent) bool {
	chord, ok := keymap.FromEvent(event)
	if !ok {
		return false
	}
	action := state.workspaceShortcut(chord, event.Target)
	if action == shortcutWordWrap && state.modal == modalNone && !state.canToggleWordWrap(event.Target) {
		return false
	}
	return action != shortcutNone && (state.shortcutStaysInTerminal(action) || !state.terminalTakesShortcuts(event.Target))
}

func (state *State) copySelection(session *Session) gfx.EventResult {
	selection := session.term.selection
	if !selection.selected {
		return gfx.EventResult{Handled: true}
	}
	value := selection.visibleText(session.term)
	if state.options.SetClipboardTextAsync != nil {
		state.copyConnectionText(value)
		return gfx.EventResult{Handled: true}
	}
	return gfx.EventResult{Handled: true, ClipboardText: value}
}

// Scroll turns the wheel into scrollback, or arrow keys on the alternate
// screen, where a pager or editor owns the display and has no scrollback.
func (state *State) Scroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.noteExit != nil {
		return gfx.EventResult{Handled: true}
	}
	if state.modal == modalPasteReview {
		return state.scrollPasteReview(event)
	}
	if state.modal == modalCommandSafety && state.commandSafety.pending.broadcastPaste != nil {
		return state.commandSafety.batchPreview.Scroll(event)
	}
	if state.activeDocumentTabWindow() == nil {
		if result := state.notesScroll(event); result.Handled {
			return result
		}
	}
	if state.modal == modalFileProperties {
		return gfx.EventResult{Handled: true}
	}
	if state.modal == modalRecordingPlayback {
		return state.scrollRecordingPlayback(event)
	}
	if state.modal == modalLocalProxy {
		if scroll := state.localProxyUI.bodyScroll; scroll != nil {
			result := scroll.Wheel(event)
			result.Handled = true
			return result
		}
		return gfx.EventResult{Handled: true}
	}
	if state.modal == modalNone {
		if result, handled := state.workspaceArrangementScroll(event); handled {
			return result
		}
	}
	if result := state.dashboardScroll(event); result.Handled {
		return result
	}
	if result := state.agentHostsScroll(event); result.Handled {
		return result
	}
	if result := state.workspaceDraftScroll(event); result.Handled {
		return result
	}
	if result := state.scrollWorkspaceLibrary(event); result.Handled {
		return result
	}
	if result, handled := state.devEditorScroll(event); handled {
		return result
	}
	if state.chipMenu.open {
		// The menu is modal: only its own panels scroll.
		return gfx.EventResult{Handled: true, Repaint: pointInRect(event.X, event.Y, state.chipMenu.popup) && state.chipMenu.tree.Wheel(event)}
	}
	if state.hostGroupMenu {
		if menu := state.moveGroupTree(); menu != nil {
			return gfx.EventResult{Handled: true, Repaint: menu.Wheel(event)}
		}
	}
	if state.snippetGroupPickerOpen() {
		inline := &state.snippets.inline
		return gfx.EventResult{Handled: true, Repaint: pointInRect(event.X, event.Y, inline.groupPopup) && inline.groupPicker.Wheel(event)}
	}
	if result, handled := state.scrollHostFormPicker(event); handled {
		return result
	}
	if state.modal == modalModuleWindows {
		return state.moduleWindowsDialogScroll(event)
	}
	if state.modal == modalSFTPColumns {
		return state.sftpColumnSettingsScroll(event)
	}
	if result, handled := state.remoteProcessWheel(event); handled {
		return result
	}
	if result, handled := state.menuWheel(event); handled {
		return result
	}
	if result := state.toolbarDockScroll(event); result.Handled {
		return result
	}
	if state.modal == modalNewHost {
		return state.scrollHostForm(event)
	}
	if state.modal == modalFontPicker {
		return state.scrollFontPicker(event)
	}
	if state.modal == modalCommandPalette {
		return state.scrollCommandPalette(event)
	}
	if state.modal == modalNewProxy || state.modal == modalNewForward {
		// The host pickers are page comboboxes: their open lists take the wheel,
		// and the dialog keeps it from the window behind it.
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	if state.modal == modalHostKeyDeploy {
		// The deployment dialog's host tree is a page scroll area: the page scrolls
		// it, and the dialog keeps the wheel from the window behind it.
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	if state.modal == modalForm || state.modal == modalThemeEditor || state.modal == modalTriggerRule {
		// The form's multiline fields are page text areas: the page scrolls them,
		// and the dialog keeps the wheel from the window behind it.
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	if state.modal == modalQuickSave || state.modal == modalSnippetMoveGroup || state.modal == modalSnippetGroupRename {
		// The group pickers are page comboboxes: their open lists take the wheel,
		// and the dialog keeps it from the window behind it.
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	if state.modal == modalUpdate {
		return state.scrollUpdateNotes(event)
	}
	if state.modal == modalSnippetVariables {
		return state.scrollSnippetVariables(event)
	}
	if state.modal == modalRuleManager {
		return state.scrollRuleManager(event)
	}
	if state.modal == modalSnippetGroups {
		return state.scrollSnippetGroups(event)
	}
	if state.modal == modalSettingsManage {
		return state.scrollSettingsManage(event)
	}
	// Dialogs own the wheel even over their backdrop. Menus and scrollable
	// dialogs above have their own handlers; nothing behind them should move.
	if state.modal != modalNone || state.monitorProcessDetailsOpen() || state.knownHosts.action != knownHostsActionNone ||
		(state.aiSettingsVisible() && state.ai.cfg.dialog != aiDialogNone) {
		return gfx.EventResult{Handled: true}
	}
	if state.panelContainerMenu.open {
		if state.activeSection != sectionTerminal || state.panelContainerMenu.sessionID != state.activeSessionID {
			state.closePanelContainerMenu()
		} else {
			// 文件面板容器菜单打开时是浮层：滚轮只滚菜单自身，不能穿透到后面的列表或终端。
			if pointInRect(event.X, event.Y, state.panelContainerMenu.menuRect) {
				result := state.windowPage().RouteWheel(event)
				result.Handled = true
				return result
			}
			return gfx.EventResult{Handled: true}
		}
	}
	// The assistant may be a drawer over a file tab. Give its painted panel the
	// wheel first; the file page only sees gestures outside that panel.
	if result, handled := state.aiScroll(event); handled {
		return result
	}
	tabScroll := &state.tabStrip
	if state.tabOrientation == tabsVertical && state.fileTabCount() > 0 &&
		pointInRect(event.X, event.Y, state.fileTabStrip.area) {
		tabScroll = &state.fileTabStrip
	}
	if result, handled := tabScroll.scroll(event); handled {
		return result
	}
	if state.fileTabVerticalRailAt(event.X, event.Y) {
		return gfx.EventResult{Handled: true}
	}
	if result, handled := state.sftpTabScroll(event); handled {
		return result
	}
	if result, handled := state.documentTabScroll(event); handled {
		return result
	}
	if state.tabOrientation == tabsVertical && pointInRect(event.X, event.Y, state.verticalTabs.bounds) {
		return gfx.EventResult{Handled: true}
	}
	if result, handled := state.scrollMonitor(event); handled {
		return result
	}
	// The command bar is a strip of its own below the panes: a wheel over it
	// moves its chips sideways rather than scrolling a terminal behind it.
	if result, handled := state.scrollCommandsBar(event); handled {
		return result
	}
	// An open file dialog owns the wheel over its backdrop; only its own list
	// takes it, and the panel behind does not move.
	if state.sftpFileDialogOpen() {
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	// A wheel over a control of the files panel belongs to the panel's list. The
	// panel is part of the workbench page now, so the event already has window
	// coordinates and the control's own identity.
	if !state.sidePanelDetached(sidePanelFiles) && state.contextPanelOwns(event.Target) {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil && state.activeSection == sectionTerminal && state.modal == modalNone {
			return state.scrollSFTP(session.files, event)
		}
		return gfx.EventResult{}
	}
	// Empty space of the files panel names no control, so the panel is told
	// apart by where the pointer is. That is a window position: once a pane
	// shifts the event into its own coordinates, it would also match the part
	// of the terminal that lies as far from the pane's edge as the panel is wide.
	if !state.sidePanelDetached(sidePanelFiles) {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.files != nil &&
			state.activeSection == sectionTerminal && pointInRect(event.X, event.Y, state.contextRect) {
			return state.scrollSFTP(session.files, event)
		}
	}
	// The session manager's tree takes its own scrollable wheels through the
	// page; any wheel left over inside the panel (its header, search/filter
	// bars, an unfilled list, a list at its end, or a modifier+wheel) stays in
	// the panel instead of leaking to the desktop or terminal behind/beside it.
	if state.hostsPanelVisible() && pointInRect(event.X, event.Y, state.hostsPanel.bounds) {
		return gfx.EventResult{Handled: true}
	}
	// The notes panel's tree and preview take their wheels through the page;
	// any wheel left over inside the panel stays there instead of leaking to
	// the desktop or terminal beside it.
	if state.noteSidebarVisible() && pointInRect(event.X, event.Y, state.noteSidebarState().bounds) {
		return gfx.EventResult{Handled: true}
	}
	// Docked Processes/Containers panels take scrollable wheels through the page;
	// any leftover wheel over their header, toolbars, footer, or list bounds
	// stays in the panel instead of leaking to the adjacent terminal.
	if state.activeSection == sectionTerminal && state.dockedRemoteToolAtPoint(event.X, event.Y) != nil {
		return gfx.EventResult{Handled: true}
	}
	if _, local, ok := state.decodePaneHit(event.Target); ok {
		// The wheel scrolls the pane under the pointer and leaves the active
		// pane where it is: activation is for a press. The bodies are part of the
		// workbench page now, so the event already has window coordinates.
		event.Target = local
		return state.scroll(event)
	}
	if state.terminalPageSession(event.Target) != nil {
		// The terminal pane is part of the workbench page, so the event already
		// has the window's coordinates and identity.
		return state.scroll(event)
	}
	if state.terminalSession(event.Target) != nil {
		// A remote desktop's picture names the session itself; its coordinates
		// are the window's too.
		return state.scroll(event)
	}
	return state.scroll(event)
}

func (state *State) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.activeSection == sectionSettings && state.modal == modalNone {
		if state.settingsSheetShown() {
			return state.scrollSettingsSheet(event)
		}
		return state.scrollSettings(event)
	}
	if state.activeSection == sectionHosts && state.modal == modalNone && (state.hostsContent > 0 || state.hostSide.visible) {
		return state.scrollHosts(event)
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	paged := false
	if hovered := state.terminalPageSession(event.Target); hovered != nil {
		session, ok, paged = hovered, true, true
	} else if hovered := state.terminalSession(event.Target); hovered != nil {
		session, ok = hovered, true
	}
	if !ok || state.activeSection != sectionTerminal || state.modal != modalNone || session.term == nil || state.cellWidth <= 0 || state.cellHeight <= 0 || state.showsProgress(session) {
		return gfx.EventResult{}
	}
	if result, handled := state.scrollTerminalToolbar(session, event); handled {
		return result
	}
	if session.desk != nil {
		return state.desktopScroll(session, event)
	}
	if paged {
		return state.terminalPageScroll(session, event)
	}
	return state.terminalScroll(session, event)
}

// terminalScroll turns the wheel into scrollback, or mouse reports, or arrow
// keys when the alternate screen has no local history. A primary-modifier
// wheel instead resizes the terminal font,
// except where a program is reporting the mouse and has asked for the gesture.
func (state *State) terminalScroll(session *Session, event gfx.ScrollEvent) gfx.EventResult {
	t := session.term
	modes := t.screen.Modes()
	session.term.pageIdentity(session.ID)
	zoom := state.terminalWheelZoomGesture(event)
	// When a program asks for the mouse, the wheel is its to read: the report is
	// forwarded with the pointer's modifiers, so a primary-modifier wheel reaches
	// vim or tmux as an xterm-encoded gesture instead of being spent here. Only
	// when nothing is reporting does the primary modifier plus the wheel resize
	// the terminal's font, the same change the primary+/- shortcuts make: Command
	// on macOS, Control on Windows and Linux. It is keyed on keymap.Primary alone,
	// so a bare Ctrl+wheel on macOS stays the system's own zoom gesture and Win+wheel
	// on Windows stays the shell's, rather than this window stealing either. The
	// wheel zoom can be turned off in Terminal › Display; otherwise the wheel
	// zooms independently of whether the zoom shortcuts are bound. A modifier
	// held only once the wheel was already turning keeps scrolling; see
	// terminalWheelZoomGesture.
	if modes.Mouse != term.MouseOff && event.Target == session.term.controlID && event.Modifiers&gfx.ModifierShift == 0 {
		return state.terminalMouseScroll(session, event)
	}
	if zoom && state.terminalWheelZoomAllowed(event.DeltaY) {
		return state.terminalZoomScroll(session, event)
	}
	// The local history owns the wheel even before the first row scrolls
	// out. Falling through would recall a shell command at the top of history.
	// Mouse reports above still take precedence unless Shift is held.
	if modes.AltScreen && t.screen.AlternateScrollback() {
		_, rows := t.screen.Size()
		travel := event.StepYIn(state.cellHeight, float32(rows)*state.cellHeight) / state.cellHeight
		return gfx.EventResult{Handled: true, Repaint: t.screen.ScrollPrecise(-travel)}
	}
	if modes.AltScreen {
		if modes.Mouse != term.MouseOff || !modes.AlternateScroll {
			return gfx.EventResult{Handled: true}
		}
	}
	cols, rows := t.screen.Size()
	if t.unwrapActive() && t.unwrapped.limit > 0 && state.cellWidth > 0 {
		dx := event.StepXIn(state.cellWidth, float32(cols)*state.cellWidth)
		if dx == 0 && event.Modifiers&gfx.ModifierShift != 0 {
			dx = event.StepYIn(state.cellWidth, float32(cols)*state.cellWidth)
		}
		if dx != 0 {
			v := &t.unwrapped
			v.wheel += dx / state.cellWidth
			step := int(v.wheel)
			v.wheel -= float32(step)
			v.offset = min(v.limit, max(0, v.offset+step))
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	travel := event.StepYIn(state.cellHeight, float32(rows)*state.cellHeight) / state.cellHeight
	if event.Precise && !t.programOwnsGrid() && !modes.AltScreen && !t.unwrapActive() && !t.commandBlocksActive() && t.sync == nil {
		t.wheelY = 0
		return gfx.EventResult{Handled: true, Repaint: t.screen.ScrollPrecise(-travel)}
	}
	t.wheelY += travel
	lines := int(t.wheelY)
	if lines == 0 {
		return gfx.EventResult{Handled: true}
	}
	t.wheelY -= float32(lines)
	// Positive deltas reveal content below, that is, newer output.
	if modes.AltScreen {
		key := gfx.KeyDown
		if lines < 0 {
			key, lines = gfx.KeyUp, -lines
		}
		for range min(lines, 5) {
			t.send(term.EncodeKey(key, 0, "", modes.AppCursorKeys, term.DeleteByte))
		}
		return gfx.EventResult{Handled: true}
	}
	if t.scrollLines(-lines) {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{Handled: true}
}

// terminalZoomTrackpadUnit is how far a precise (trackpad) primary+wheel gesture
// must travel, in logical pixels, to change the terminal font size by one point.
const terminalZoomTrackpadUnit = float32(60)

// terminalWheelZoomAllowed reports whether a primary-modifier wheel in this
// direction should resize the font. Wheel zoom has its own settings switch and
// does not depend on the zoom shortcuts being bound; when it is off the event
// falls through and scrolls the terminal like a bare wheel.
func (state *State) terminalWheelZoomAllowed(deltaY float32) bool {
	return !state.terminalWheelZoomOff && deltaY != 0
}

// terminalWheelZoomGesture takes the notch the wheel just turned in the window
// and reports whether it may resize the font. A gesture is a zoom one only while
// every notch of it so far, this one included, came with the primary modifier
// held and Shift not: the modifier was down before the wheel started turning
// and has stayed down. Holding it once the wheel is already turning does not
// turn the rest of that scroll into a zoom. A wheel that is still sending
// notches keeps sending them with the modifier, and each one stepped the size,
// so pressing it to use a shortcut while a page scrolled by ran the size to the
// end of its range and saved it (issue #3419). Those notches scroll like a bare
// wheel's, and the next gesture decides again from its own first notch. A
// gesture ends once the wheel has been still for as long as it takes to settle.
// The gesture belongs to the window, not the pane the wheel started over:
// momentum notches keep arriving after switching tabs or panes, and the new
// terminal would otherwise take a notch with the modifier held for a new zoom
// (issue #3839).
func (state *State) terminalWheelZoomGesture(event gfx.ScrollEvent) bool {
	zoom := event.Modifiers&keymap.Primary != 0 && event.Modifiers&gfx.ModifierShift == 0
	now := state.now()
	if !state.wheelTurned || now-state.wheelTurnedAt > terminalZoomSaveDelay || !zoom {
		state.wheelZoomGesture = zoom
	}
	state.wheelTurned, state.wheelTurnedAt = true, now
	return state.wheelZoomGesture
}

// terminalZoomScroll turns a primary-modifier wheel into a font-size step, the
// same change the primary+/- shortcuts make: applyZoom clamps it to the size
// range. A classic wheel moves one point per notch; a precise trackpad gesture
// accumulates and steps once it has travelled far enough, so the size never races
// ahead of the fingers. Scrolling up enlarges the text. Like the shortcuts, each step
// reports the size now in effect on the status line, and the write to disk waits
// until the gesture settles so a burst of wheeling saves once.
func (state *State) terminalZoomScroll(session *Session, event gfx.ScrollEvent) gfx.EventResult {
	steps := float32(0)
	if event.Precise {
		wheel := &session.term.zoomWheel
		*wheel += -event.DeltaY / terminalZoomTrackpadUnit
		steps = float32(int(*wheel))
		*wheel -= steps
	} else if event.DeltaY != 0 {
		steps = 1
		if event.DeltaY > 0 {
			steps = -1
		}
	}
	if steps == 0 {
		return gfx.EventResult{Handled: true}
	}
	changed := state.applyZoom(steps, false)
	if changed {
		state.scheduleTerminalZoomSave()
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) terminalMouseScroll(session *Session, event gfx.ScrollEvent) gfx.EventResult {
	terminal := session.term
	position := state.terminalPositionAt(session, event.X, event.Y)
	repaint := false
	_, rows := terminal.screen.Size()
	terminal.wheelY += event.StepYIn(state.cellHeight, float32(rows)*state.cellHeight) / state.cellHeight
	vertical := int(terminal.wheelY)
	terminal.wheelY -= float32(vertical)
	button := term.MouseWheelDown
	if vertical < 0 {
		button, vertical = term.MouseWheelUp, -vertical
	}
	for range min(vertical, 5) {
		repaint = terminal.sendMouse(term.MouseEvent{
			Kind: term.MouseWheel, Button: button, Modifiers: terminalMouseModifiers(event.Modifiers),
			Column: position.Column, Row: position.Row,
		}) || repaint
	}

	columns, _ := terminal.screen.Size()
	terminal.wheelX += event.StepXIn(state.cellWidth, float32(columns)*state.cellWidth) / state.cellWidth
	horizontal := int(terminal.wheelX)
	terminal.wheelX -= float32(horizontal)
	button = term.MouseWheelRight
	if horizontal < 0 {
		button, horizontal = term.MouseWheelLeft, -horizontal
	}
	for range min(horizontal, 5) {
		repaint = terminal.sendMouse(term.MouseEvent{
			Kind: term.MouseWheel, Button: button, Modifiers: terminalMouseModifiers(event.Modifiers),
			Column: position.Column, Row: position.Row,
		}) || repaint
	}
	return gfx.EventResult{Handled: true, Repaint: repaint}
}

func (state *State) sessionByIDPointer(id uint32) (*Session, bool) {
	for index := range state.sessions {
		if state.sessions[index].ID == id {
			return &state.sessions[index], true
		}
	}
	return nil, false
}
