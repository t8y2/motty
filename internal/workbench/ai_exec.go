package workbench

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/cmdhistory"
	"motty/internal/shellkind"
)

// aiExec is one command the assistant typed into a visible terminal and is
// waiting to see finish. A terminal has at most one.
type aiExec struct {
	t    *terminal
	tap  *capture.Tap
	done chan gate.ExecResult // buffered; receives exactly once
	job  *aiJob               // set for a background command nobody is waiting on
	// A device console has no completion marker. The prompt seen before the
	// command is the signal: once it is drawn again on a later line, the command
	// has returned.
	consolePrompt string
	consoleRow    uint64
	// A command that changes the view (system-view, config mode, ...) returns to
	// a prompt with the same identity but different text, such as <Switch> and
	// [Switch]. That prompt only ends the command once the screen has stayed
	// still, so output that happens to start with the identity cannot end it
	// early. consoleSeen is the screen version when that check was armed.
	consoleTimer *time.Timer
	consoleSeen  uint64
	// consolePage is the line whose pager tail was answered with a space, and
	// consolePages bounds how many pages one command may advance.
	consolePage  uint64
	consolePages int
	// pending is a wrapper waiting for the shell to return to a clean prompt.
	// pendingDue bounds that wait; an unsent command never receives Ctrl-C.
	pending    []byte
	pendingDue time.Duration
	// promptCheck is the armed screen-proof check for a command waiting on a
	// nested shell's prompt; nil when none is armed.
	promptCheck   *time.Timer
	sent          bool
	countedSubmit bool
	inputSeq      uint64
	startErr      error
}

const (
	// consoleQuiet is how long a console's screen must stay unchanged before a
	// prompt with changed text ends the command.
	consoleQuiet = 400 * time.Millisecond
	// maxConsolePages bounds automatic paging so a device whose pager never
	// ends cannot feed one command forever.
	maxConsolePages = 500
)

// execEnd is why a command stopped being the one the assistant waits on.
type execEnd uint8

const (
	endMarker  execEnd = iota // the command finished and printed its marker
	endUser                   // the user pressed Ctrl-C and took the terminal back
	endShell                  // the shell ended
	endTimeout                // the wait ran out or was canceled
	endStop                   // the assistant asked for the command to be stopped
)

// maxExecOutput bounds the output kept for the model, whatever the terminal shows.
const maxExecOutput = 64 << 10

// aiPromptWait bounds how long an assistant command waits for a clean prompt.
// A command still unsent at the deadline fails; it is never typed into a busy
// or partially edited line.
const aiPromptWait = 2 * time.Second

// aiPromptQuiet is how long the terminal must have been silent before the
// screen alone may prove a nested shell's prompt. A program that prints a line
// shaped like a prompt is not waiting for one; a shell that has just drawn its
// prompt is.
const aiPromptQuiet = 400 * time.Millisecond

var (
	errNoSession  = errors.New("no such session; call list_sessions")
	errNoShell    = errors.New("the session has no open shell yet")
	errExecBusy   = errors.New("the terminal is already running another assistant command")
	errExecRefuse = errors.New("the terminal did not accept input")
	// errPromptNotReady means the shell did not return to a clean prompt in time.
	// The command was not sent, so the result cannot claim it ran or timed out.
	errPromptNotReady = errors.New("the shell did not return to a clean prompt; the command was not sent")
	// errNoConsolePrompt means there is no prompt to wait for. Typing a command
	// then would have no completion signal.
	errNoConsolePrompt = errors.New("the device console is not showing a prompt; read the terminal and wait for its prompt, or send the keys it asks for with terminal_send")
)

// aiSession finds the session a tool call names: "" is the active one.
func (state *State) aiSession(handle string) (*Session, error) {
	if handle == "" {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			return session, nil
		}
		for index := range state.sessions {
			if t := state.sessions[index].term; t != nil && t.shell != nil {
				return &state.sessions[index], nil
			}
		}
		return nil, errNoSession
	}
	id, err := strconv.ParseUint(handle, 10, 32)
	if err != nil {
		return nil, errNoSession
	}
	session, ok := state.sessionByIDPointer(uint32(id))
	if !ok {
		return nil, errNoSession
	}
	return session, nil
}

// shellKinder is a Shell that knows which family of shell it runs. Others, such
// as a test double, are treated as POSIX, which is how every shell was typed to
// before the family was known.
type shellKinder interface{ Kind() shellkind.Kind }

func (t *terminal) shellKind() shellkind.Kind {
	if k, ok := t.shell.(shellKinder); ok {
		return k.Kind()
	}
	return shellkind.Unknown
}

// beginExec types the command into the session's terminal. Window thread.
func (state *State) beginExec(args tools.TerminalExecArgs) (*aiExec, error) {
	session, err := state.aiSession(args.Session)
	if err != nil {
		return nil, err
	}
	if protocol := desktopProtocol(session); protocol != "" {
		return nil, gate.DesktopSessionError(sessionHandle(session.ID), protocol)
	}
	t := session.term
	if t == nil || t.shell == nil || !t.live {
		return nil, errNoShell
	}
	if t.exec != nil {
		return nil, errExecBusy
	}
	kind := t.shellKind()
	nonce := ""
	consolePrompt := ""
	if kind == shellkind.Console {
		// Read the prompt from the live screen. This is what a person types at,
		// and it is also the only completion signal a device gives.
		t.screen.ScrollToBottom()
		consolePrompt = t.consolePrompt()
		if consolePrompt == "" {
			return nil, errNoConsolePrompt
		}
	} else {
		nonce = capture.NewNonce()
	}
	wrapped, err := capture.WrapFor(kind, args.Command, nonce)
	if err != nil {
		return nil, err
	}
	tap := capture.NewTap(nonce, maxExecOutput)
	if kind == shellkind.Console {
		tap = capture.NewConsoleTap(maxExecOutput)
	}
	switch {
	case args.Background:
		tap.RetainWindow(jobRetainWindow)
	case args.RetainOutput:
		tap.Retain(gate.MaxRetainedOutput)
	}
	tap.SetEcho(wrapped)
	// PowerShell's line editor redraws what is typed and asks the terminal where
	// its cursor is, and it waits for the answer. Holding that output back to swap
	// the wrapper for the plain command would withhold the question, so the user
	// sees what the shell echoes.
	if kind != shellkind.PowerShell && kind != shellkind.Console {
		tap.SetDisplay(capture.DisplayCommandFor(kind, args.Command))
	}
	// The prompt row is where the assistant's command will be shown, so mark it
	// before the shell echoes anything, and let the block continue from its line
	// number. A line ID survives scrolling.
	line := t.screen.Row(t.screen.Cursor().Y).ID
	t.exec = &aiExec{
		t: t, tap: tap, done: make(chan gate.ExecResult, 1),
		consolePrompt: consolePrompt, consoleRow: line,
	}
	if kind != shellkind.Console && t.integrated && !t.execPromptReady() {
		t.exec.pending = append([]byte(nil), wrapped...)
		t.exec.pendingDue = t.recordingNow() + aiPromptWait
		state.armPendingExecCheck(t)
		time.AfterFunc(aiPromptWait, func() {
			state.aiPost(func(state *State) { state.failExpiredPendingExec(t) })
		})
		return t.exec, nil
	}
	if !state.sendExec(t, wrapped) {
		t.exec = nil
		return nil, errExecRefuse
	}
	return t.exec, nil
}

// execPromptReady reports whether the assistant may type its command now. The
// shell's own prompt marker is the strong proof. When promptReady was revoked
// only by partial-key debt (pressing q in less, Ctrl-D, Ctrl-L, or erasing a
// typed line), token-bound OSC 133 A/B markers plus a quiet, acknowledged,
// empty input line on the live screen still prove the owning shell is idle.
// Finally, a shell that handed the terminal to an interactive child (#2152:
// sudo -s, su, a nested ssh) will not report that child's prompt: no marker
// comes until the child exits, so the live screen has to prove it (ADR 0020,
// ADR 0029): the cursor at the end of a familiar empty shell prompt, no
// full-screen or key-hungry program, no unacknowledged typeahead, and a quiet
// terminal so an output line that merely looks like a prompt cannot pass.
func (t *terminal) execPromptReady() bool {
	if t.promptIdle() {
		return true
	}
	if t.settledIntegratedPrompt() {
		return true
	}
	if t.settledClearPrompt() {
		return true
	}
	// Lines the user submitted to a child shell (a sudo password, the commands
	// typed in it) are never reported by the outer one, so while the child runs
	// the count only grows. A line still queued for the child would be read and
	// echoed at once, which the quiet window and the empty prompt at the cursor
	// rule out. At the outer shell's own prompt the count still holds: that
	// shell settles it with its markers (settledIntegratedPrompt).
	if t.inputGuard.active || t.promptDirty || (t.submittedLines != 0 && !t.commandActive) ||
		t.injection.holding() || t.login.running || t.login.line != "" ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 ||
		!t.execQuiet(false) {
		return false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok || strings.TrimSpace(full) != strings.TrimSpace(before) {
		return false
	}
	return familiarShellPrompt.MatchString(strings.TrimSpace(before))
}

// execQuiet reports whether the terminal has been silent since its latest
// output and input. With requireAck it also requires reliable evidence that
// the latest input was consumed (execInputPending cleared by a fresh prompt
// cycle, an observed erase, or the assistant's own completion marker), so
// unechoed keystrokes on a slow link cannot be mistaken for an empty prompt
// and unrelated output such as a title update never counts as an echo.
func (t *terminal) execQuiet(requireAck bool) bool {
	now := t.recordingNow()
	if now-t.lastShellOutput < aiPromptQuiet {
		return false
	}
	if requireAck && t.execInputPending {
		return false
	}
	if t.inputSent && now-t.idleLastInput < aiPromptQuiet {
		return false
	}
	return true
}

// settledIntegratedPrompt reports whether the owning shell's own token-bound
// OSC 133 A/B markers prove the live cursor is sitting quietly at an empty
// prompt with nothing typed after InputStart. It recovers the debt the input
// bookkeeping cannot settle from markers alone, once that input was reliably
// acknowledged:
//
//   - partial keys (promptDirty from q, Ctrl-D, Ctrl-L or an erased line);
//   - lines submitted while a command ran (submittedLines). Such a line was
//     either read by the program (a sudo password, a [Y/n] answer, a REPL
//     line), which the shell never reports, or it is still queued for the
//     shell, which reads it as soon as it draws its next prompt and reports a
//     command start (or, for an empty line, a command end). So once a prompt
//     has started after the last input (promptStarted is revoked by every
//     input) and stayed quiet with no command reported, no line is left queued
//     for the shell.
func (t *terminal) settledIntegratedPrompt() bool {
	if t.commandActive || t.injection.holding() || t.login.running || t.login.line != "" ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 ||
		!t.execQuiet(true) {
		return false
	}
	if t.submittedLines != 0 && !(t.commandReporting && t.promptStarted && t.inputLine) {
		return false
	}
	return t.screen.InputEmpty()
}

// cleanPromptBeforeClear records whether p is a standalone Ctrl-L (0x0c) sent
// from an already-clean empty prompt, together with the trimmed prompt text up
// to the cursor when non-empty. Shells whose Ctrl-L redraw does not emit
// OSC 133 A/B (PowerShell's PSReadLine, Zsh themes that emit 133;B only in
// zle-line-init, or an unintegrated child shell) can then recover prompt
// readiness via settledClearPrompt once the redraw settles at the same prompt.
func (t *terminal) cleanPromptBeforeClear(p []byte, wasSettledClear, prevClearOnly bool, prevClearPrompt string) (string, bool) {
	if len(p) != 1 || p[0] != 12 {
		return "", false
	}
	if prevClearOnly && prevClearPrompt != "" {
		return prevClearPrompt, true
	}
	if t.injection.holding() || t.login.running || t.login.line != "" ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return "", false
	}
	tokenEmpty := !t.execInputPending && !t.commandActive && t.screen.InputEmpty() &&
		(t.submittedLines == 0 || (t.commandReporting && t.promptStarted && t.inputLine))
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return "", tokenEmpty
	}
	prompt := strings.TrimSpace(before)
	if prompt == "" || strings.TrimSpace(full) != prompt || cmdhistory.PasswordPrompt(full) {
		return "", tokenEmpty
	}
	if tokenEmpty || (!t.promptDirty && t.promptIdle()) || wasSettledClear {
		return prompt, true
	}
	if !t.inputGuard.active && !t.promptDirty &&
		(t.submittedLines == 0 || t.commandActive) &&
		t.execQuiet(false) && familiarShellPrompt.MatchString(prompt) {
		return prompt, true
	}
	return "", false
}

// settledClearPrompt reports whether the terminal is sitting quietly at the
// same clean, empty prompt after a standalone Ctrl-L screen clear whose line
// editor redrew the prompt without emitting OSC 133 A/B markers.
func (t *terminal) settledClearPrompt() bool {
	if !t.execInputClearOnly || t.execClearPrompt == "" {
		return false
	}
	if t.injection.holding() || t.login.running || t.login.line != "" ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 ||
		!t.execQuiet(false) {
		return false
	}
	if (!t.folderIntegrationSeen || t.commandReporting) &&
		t.submittedLines != 0 && !t.commandActive && !(t.commandReporting && t.promptStarted && t.inputLine) {
		return false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return false
	}
	prompt := strings.TrimSpace(before)
	return prompt == t.execClearPrompt && strings.TrimSpace(full) == prompt && !cmdhistory.PasswordPrompt(full)
}

type settledInputDebt struct {
	dirty       bool
	lines       int
	clearOnly   bool
	clearPrompt string
}

// releaseSettledInput drops the input debt settledIntegratedPrompt or
// settledClearPrompt proved stale, so the input about to be sent is counted
// from a clean prompt and the next prompt end restores promptReady. It returns
// what it released, so a write the shell refuses can put it back.
func (t *terminal) releaseSettledInput() settledInputDebt {
	if t.promptIdle() {
		return settledInputDebt{}
	}
	if (t.promptDirty || t.submittedLines != 0) && t.settledIntegratedPrompt() {
		debt := settledInputDebt{
			dirty:       t.promptDirty,
			lines:       t.submittedLines,
			clearOnly:   t.execInputClearOnly,
			clearPrompt: t.execClearPrompt,
		}
		t.promptDirty, t.submittedLines = false, 0
		t.execInputClearOnly, t.execClearPrompt = false, ""
		return debt
	}
	if t.settledClearPrompt() {
		debt := settledInputDebt{
			dirty:       t.promptDirty,
			clearOnly:   t.execInputClearOnly,
			clearPrompt: t.execClearPrompt,
		}
		t.promptDirty = false
		t.execInputClearOnly, t.execClearPrompt = false, ""
		return debt
	}
	return settledInputDebt{}
}

func (t *terminal) restoreSettledInput(debt settledInputDebt) {
	t.promptDirty = t.promptDirty || debt.dirty
	t.submittedLines += debt.lines
	if debt.clearOnly && !t.execInputClearOnly {
		t.execInputClearOnly = true
		t.execClearPrompt = debt.clearPrompt
	}
}

// cursorLine is the number of the screen line the cursor is on, in the numbering
// that survives output and scrolling.
func (t *terminal) cursorLine() uint64 {
	return t.screen.LineNumber(t.screen.Cursor().Y)
}

// sendExec marks the current prompt row and types the command. It runs when the
// command is actually accepted, so a prompt redraw while waiting cannot leave
// the AI gutter on the old row.
func (state *State) sendExec(t *terminal, p []byte) bool {
	if t == nil || t.exec == nil {
		return false
	}
	line := t.screen.Row(t.screen.Cursor().Y).ID
	if t.aiRows == nil {
		t.aiRows = map[uint64]struct{}{}
	}
	if line != 0 {
		t.aiRows[line] = struct{}{}
	}
	t.aiFront = t.cursorLine()
	t.aiGeneration = t.screen.BufferGeneration()
	// When execPromptReady authorized this command via settled screen proof
	// rather than promptIdle, leftover input debt is stale; clear it before
	// sendAssistant records this command so the next OSC 133 B marker restores
	// promptReady cleanly. A child shell's screen proof releases nothing: the
	// outer shell settles that count once the child has exited.
	staleDebt := t.releaseSettledInput()
	if !t.sendAssistant(p) {
		t.restoreSettledInput(staleDebt)
		if line != 0 {
			delete(t.aiRows, line)
		}
		return false
	}
	t.exec.sent = true
	t.exec.countedSubmit = true
	t.exec.inputSeq = t.execInputSeq
	return true
}

// flushPendingExec sends a command only when the shell is looking at a prompt
// the assistant may type into. Nothing is typed into a busy or partially edited
// line.
func (state *State) flushPendingExec(t *terminal) {
	if t == nil || t.exec == nil || len(t.exec.pending) == 0 || !t.execPromptReady() {
		return
	}
	state.sendPendingExec(t)
}

// sendPendingExec types a queued command and stops the check that was waiting
// for its prompt.
func (state *State) sendPendingExec(t *terminal) {
	exec := t.exec
	p := exec.pending
	exec.pending = nil
	if exec.promptCheck != nil {
		exec.promptCheck.Stop()
		exec.promptCheck = nil
	}
	if !state.sendExec(t, p) {
		exec.startErr = errExecRefuse
		t.finishExec(endStop)
	}
}

// armPendingExecCheck wakes the window at the terminal's quiet deadline, so a
// queued command is sent as soon as the screen can prove a nested shell's
// prompt; the wait's own deadline still bounds it.
func (state *State) armPendingExecCheck(t *terminal) {
	exec := t.exec
	if exec == nil || len(exec.pending) == 0 || exec.promptCheck != nil {
		return
	}
	now := t.recordingNow()
	last := t.lastShellOutput
	if t.inputSent && t.idleLastInput > last {
		last = t.idleLastInput
	}
	wait := last + aiPromptQuiet - now
	if wait <= 0 {
		// The terminal is already quiet and the screen does not prove a prompt.
		// Only output can change that, and Wake checks again when it arrives, so
		// there is nothing to do before the wait's deadline.
		wait = exec.pendingDue - now
	}
	wait = max(min(wait, exec.pendingDue-now), time.Millisecond)
	exec.promptCheck = time.AfterFunc(wait, func() {
		state.aiPost(func(state *State) { state.checkPendingExec(t) })
	})
}

// checkPendingExec sends a queued command once the screen proves a nested
// shell's prompt, and otherwise waits for the next quiet deadline.
func (state *State) checkPendingExec(t *terminal) {
	if t == nil || t.exec == nil || len(t.exec.pending) == 0 {
		return
	}
	exec := t.exec
	if exec.promptCheck != nil {
		exec.promptCheck.Stop()
		exec.promptCheck = nil
	}
	if t.recordingNow() >= exec.pendingDue {
		state.failExpiredPendingExec(t)
		return
	}
	if t.execPromptReady() {
		state.sendPendingExec(t)
		return
	}
	state.armPendingExecCheck(t)
}

// failExpiredPendingExec reports an unsent command when the prompt never became
// ready; it never forces the command into the user's line.
func (state *State) failExpiredPendingExec(t *terminal) {
	if t == nil || t.exec == nil || len(t.exec.pending) == 0 || t.recordingNow() < t.exec.pendingDue {
		return
	}
	exec := t.exec
	exec.pending = nil
	exec.startErr = errPromptNotReady
	t.finishExec(endTimeout)
}

// markAIBlock gives the assistant's command and its output rows the AI gutter
// mark. Rows are taken from the line numbers the command wrote, not from what is
// in view: output can scroll past between two writes, and the user may be
// reading scrollback while it arrives, so neither may leave a hole in the mark.
// The block is stored as line IDs, which survive resizing, so the mark stays
// with the text in scrollback.
func (t *terminal) markAIBlock(final bool) {
	if t.aiRows == nil || t.screen.Modes().AltScreen {
		// A full-screen program owns the alternate screen and paints over it;
		// the mark belongs to the main screen and resumes when the program ends.
		return
	}
	if generation := t.screen.BufferGeneration(); generation != t.aiGeneration {
		// The screen was cleared: line numbers no longer name what they did.
		// Everything before the cursor was already marked, so the block goes on
		// from the line the command is writing now.
		t.aiGeneration = generation
		t.aiFront = t.cursorLine()
	}
	end := t.cursorLine()
	if final && end > 1 {
		// The prompt written after the marker owns the cursor's line: the next
		// thing typed there is the user's, not the command's output.
		end--
	}
	for line := t.aiFront; line <= end; line++ {
		if id, ok := t.screen.LineID(line); ok {
			t.aiRows[id] = struct{}{}
		}
	}
	if end >= t.aiFront {
		t.aiFront = end + 1
	}
	if final {
		// Take the prompt line's mark even when an earlier write had given it
		// one: the line was already on screen when the marker was removed.
		delete(t.aiRows, t.screen.Row(t.screen.Cursor().Y).ID)
	}
}

// feedExec passes shell output through the running command's tap and returns
// what the terminal should show. When the command ended, it is finished.
func (t *terminal) feedExec(output []byte) []byte {
	display, done := t.exec.tap.Feed(output)
	if done {
		t.finishExec(endMarker)
	}
	return display
}

// consolePrompt returns the prompt a device console is waiting at, or "" when
// the screen does not show one. The device draws its prompt at the cursor;
// asynchronous kernel records printed after it leave the prompt above them.
func (t *terminal) consolePrompt() string {
	prompt, _, ok := t.consoleWaitingPrompt()
	if !ok {
		return ""
	}
	return prompt
}

// consoleWaitingPrompt finds the prompt a device console is waiting at and the
// view row it is on. The cursor stands at the end of the prompt, unless the
// device printed asynchronous output after it. Only kernel records — the lines
// that carry their time in brackets — are skipped: any other line could be a
// program still writing, and a prompt above it would be stale.
func (t *terminal) consoleWaitingPrompt() (string, int, bool) {
	if t.screen.ViewOffset() != 0 || t.screen.Modes().AltScreen {
		// The view shows history, or a full-screen program owns the screen: the
		// cursor's row and the rows read here are not the same screen, so
		// neither a prompt nor its return can be read.
		return "", 0, false
	}
	cursor := t.screen.Cursor()
	_, rows := t.screen.Size()
	if cursor.Y < 0 || cursor.Y >= rows {
		return "", 0, false
	}
	if prompt, ok := t.consolePromptAt(cursor.Y, cursor.X); ok {
		return prompt, cursor.Y, true
	}
	for y := cursor.Y - 1; y >= 0; y-- {
		line := t.screen.RowText(y)
		if strings.TrimSpace(line) == "" || consoleLogLine(line) {
			continue
		}
		// printk can start a record on the prompt's own line, after the prompt
		// text the device already drew.
		if prompt, ok := consolePromptWithLog(line); ok {
			return prompt, y, true
		}
		if !consolePromptLine(line) || t.screen.RowIsWrapped(y) {
			return "", 0, false
		}
		return strings.TrimRight(line, " \t"), y, true
	}
	return "", 0, false
}

// consolePromptAt reads the prompt on view row y when the cursor stands at the
// end of it, with no text after the cursor: the device has drawn nothing since.
func (t *terminal) consolePromptAt(y, cursorX int) (string, bool) {
	if cursorX <= 0 {
		return "", false
	}
	text, ok := t.screen.AppendCellText(nil, y, 0, cursorX)
	if !ok {
		return "", false
	}
	prompt := strings.TrimRight(string(text), " \t")
	if !consolePromptLine(prompt) || t.screen.RowIsWrapped(y) {
		return "", false
	}
	if strings.TrimRight(t.screen.RowText(y), " \t") != prompt {
		return "", false // the cursor is inside the line, not at its end
	}
	return prompt, true
}

// consolePromptLine reports whether line is the shape a device console leaves
// when it waits for input: a line the device drew from its own first column
// that ends in the character marking its prompt. A table row or a log line is
// not one, and neither is a pager tail or the question a password prompt asks.
func consolePromptLine(line string) bool {
	line = strings.TrimRight(line, " \t")
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return false
	}
	if cmdhistory.PasswordPrompt(line) || consolePagerTail(line) || consoleLogLine(line) {
		return false
	}
	switch line[len(line)-1] {
	case '#', '$', '%', '>':
		return true
	case ']':
		// [switch] and [Switch-GigabitEthernet1/0/1] are views; a bracketed
		// status line such as "[  OK  ]" or "[ INFO ]" has spaces in it.
		return strings.HasPrefix(line, "[") && !strings.ContainsAny(line, " \t")
	}
	return false
}

// consoleLogLine reports whether line is an asynchronous kernel record, which
// starts with its timestamp in brackets: "[   48.035383] usb 1-1: new device".
func consoleLogLine(line string) bool {
	line = strings.TrimLeft(line, " \t")
	if len(line) < 4 || line[0] != '[' {
		return false
	}
	end := strings.IndexByte(line, ']')
	if end < 3 || end > 24 {
		return false
	}
	stamp := strings.TrimSpace(line[1:end])
	digits, dots := 0, 0
	for i := 0; i < len(stamp); i++ {
		switch c := stamp[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == '.':
			dots++
			if dots > 1 {
				return false
			}
		default:
			return false
		}
	}
	return digits > 0
}

// consolePromptWithLog returns the prompt when a kernel record was printed on
// the same line after it, as printk does when it starts without a newline.
func consolePromptWithLog(line string) (string, bool) {
	for i := 1; i < len(line); i++ {
		if line[i] != '[' || !consoleLogLine(line[i:]) {
			continue
		}
		prompt := strings.TrimRight(line[:i], " \t")
		if consolePromptLine(prompt) {
			return prompt, true
		}
		return "", false
	}
	return "", false
}

// finishConsoleExec ends a device-console command once the device is waiting
// again. A console prints no completion marker, so its prompt is the only
// signal, and it has no exit status. A command can reboot the board or change
// the host name, after which the prompt shares no text with the one the command
// started at; the line's shape ends the command then, but only once the screen
// has stayed quiet, so an output line that merely looks like a prompt cannot
// end it early.
func (t *terminal) finishConsoleExec(state *State) {
	exec := t.exec
	if exec == nil || exec.consolePrompt == "" {
		return
	}
	t.advanceConsolePager(exec)
	prompt, exact, ok := t.consoleReturnedPrompt(exec)
	if !ok {
		return
	}
	if exact {
		t.endConsoleExec(prompt)
		return
	}
	if exec.consoleTimer != nil {
		return
	}
	exec.consoleSeen = t.screen.Version()
	exec.consoleTimer = time.AfterFunc(consoleQuiet, func() {
		state.aiPost(func(*State) {
			if t.exec != exec || exec.consoleTimer == nil {
				return
			}
			exec.consoleTimer = nil
			if t.screen.Version() != exec.consoleSeen {
				// Output arrived after the quiet check was armed; wait for the
				// screen to settle again before deciding.
				t.finishConsoleExec(state)
				return
			}
			if prompt, _, ok := t.consoleReturnedPrompt(exec); ok {
				t.endConsoleExec(prompt)
			}
		})
	})
}

// consoleReturnedPrompt reads the prompt the device drew after the command.
// exact says it is byte for byte the prompt the command started from, which
// needs no wait. The row must have been created after the command started: an
// older prompt is the one it started from, not a return.
func (t *terminal) consoleReturnedPrompt(exec *aiExec) (prompt string, exact, ok bool) {
	prompt, y, ok := t.consoleWaitingPrompt()
	if !ok {
		return "", false, false
	}
	if id := t.screen.Row(y).ID; id == 0 || id <= exec.consoleRow {
		return "", false, false
	}
	return prompt, prompt == exec.consolePrompt, true
}

// endConsoleExec ends the running console command at prompt, dropping that
// prompt from the captured output.
func (t *terminal) endConsoleExec(prompt string) {
	exec := t.exec
	if exec == nil {
		return
	}
	exec.tap.FinishConsole(prompt, -1)
	t.finishExec(endMarker)
}

// advanceConsolePager answers a device pager's tail with a space so a paginated
// command can run to its prompt. One space is sent per pager line, and a
// command is not advanced past maxConsolePages.
func (t *terminal) advanceConsolePager(exec *aiExec) {
	if exec.consolePages >= maxConsolePages {
		return
	}
	cursor := t.screen.Cursor()
	_, rows := t.screen.Size()
	if cursor.Y < 0 || cursor.Y >= rows {
		return
	}
	row := t.screen.Row(cursor.Y).ID
	if row == 0 || row == exec.consolePage {
		return
	}
	if !consolePagerTail(t.screen.RowText(cursor.Y)) {
		return
	}
	exec.consolePage = row
	exec.consolePages++
	t.sendProtocol([]byte{' '})
}

// consolePagerTail reports whether line is a device's "press a key for the next
// page" tail. Only tails answered by a space are listed: an unrecognised prompt
// is left alone rather than guessed at.
func consolePagerTail(line string) bool {
	line = strings.ToLower(strings.TrimSpace(line))
	return strings.HasPrefix(line, "---- more ----") ||
		strings.Contains(line, "--more--") ||
		strings.Contains(line, "---(more") ||
		strings.HasPrefix(line, "press any key to continue")
}

// finishExec ends the running command: normally when its marker arrived, or
// because the wait timed out, was canceled, or the user pressed Ctrl-C. The
// command may still be running on the remote side then, so a shell gets an
// interrupt to stop it; a device console does not, see finishExecShell.
func (t *terminal) finishExec(end execEnd) {
	t.finishExecShell(end, -1)
}

// endExecWithShell ends the running command because its shell went away. shellExit
// is the status the shell exited with, or -1 when it is unknown (the
// connection closed under it). The command runs in the user's interactive
// shell, so a command that exits it, or fails under set -e, ends here.
func (t *terminal) endExecWithShell(shellExit int) {
	t.finishExecShell(endShell, shellExit)
}

func (t *terminal) finishExecShell(end execEnd, shellExit int) {
	timedOut, interrupt := end == endTimeout, end == endTimeout || end == endStop
	exec := t.exec
	if exec == nil {
		return
	}
	t.exec = nil
	if !exec.sent && exec.startErr == nil && end != endShell {
		exec.startErr = errPromptNotReady
	}
	if exec.countedSubmit && (end == endMarker || (interrupt && exec.sent && t.shell != nil && t.shellKind() != shellkind.Console)) {
		exec.countedSubmit = false
		if t.submittedLines > 0 {
			t.submittedLines--
		}
		if t.execInputSeq == exec.inputSeq {
			t.execInputPending = false
			t.execInputSawText = false
			t.execInputClearOnly = false
		}
	}
	if exec.consoleTimer != nil {
		exec.consoleTimer.Stop()
		exec.consoleTimer = nil
	}
	if exec.promptCheck != nil {
		exec.promptCheck.Stop()
		exec.promptCheck = nil
	}
	if rest := exec.tap.Abort(); len(rest) > 0 {
		t.writeRemote(rest, t.recordingNow())
	}
	result := exec.tap.Result()
	// Ctrl-C is not a cancel on a device console: some devices step back a view
	// and on the top-level view it closes the session. A timeout there reports
	// itself without changing what the device is doing. An unsent command also
	// has nothing to interrupt; Ctrl-C would only discard the user's input.
	if interrupt && exec.sent && t.shell != nil && t.shellKind() != shellkind.Console {
		t.sendProtocol([]byte{3})
	}
	if exec.job != nil {
		exec.job.finish(end, result.ExitCode)
	}
	ended := gate.ExecResult{Output: result.Output, ExitCode: result.ExitCode, Truncated: result.Truncated, TimedOut: timedOut, Retained: result.Retained, RetainLost: result.RetainLost, ShellExitCode: -1}
	if end == endShell && !result.Done {
		ended.SessionEnded, ended.ShellExitCode = true, shellExit
	}
	exec.done <- ended
}

// userInterrupts reports whether keyboard input contains Ctrl-C, which ends the
// assistant's wait: the user is taking the terminal back.
func userInterrupts(p []byte) bool { return bytes.IndexByte(p, 3) >= 0 }

// aiExecWait waits for the command, giving up at the deadline or when cancel
// closes; it then stops the command, which stays visible in the terminal.
func (state *State) aiExecWait(exec *aiExec, timeout time.Duration, cancel <-chan struct{}) (gate.ExecResult, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	finish := func(result gate.ExecResult) (gate.ExecResult, error) {
		if exec.startErr != nil {
			return gate.ExecResult{}, exec.startErr
		}
		return result, nil
	}
	abort := func() (gate.ExecResult, error) {
		finished := make(chan gate.ExecResult, 1)
		if !state.aiPost(func(*State) {
			if exec.t.exec == exec {
				exec.t.finishExec(endTimeout)
			}
			select {
			case r := <-exec.done:
				finished <- r
			default:
				finished <- gate.ExecResult{TimedOut: true}
			}
		}) {
			return finish(gate.ExecResult{TimedOut: true})
		}
		select {
		case r := <-finished:
			return finish(r)
		case <-time.After(5 * time.Second):
			return finish(gate.ExecResult{TimedOut: true})
		}
	}
	select {
	case r := <-exec.done:
		return finish(r)
	case <-timer.C:
		return abort()
	case <-cancel:
		return abort()
	}
}

func execTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = tools.DefaultTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

func sessionHandle(id uint32) string { return fmt.Sprint(id) }
