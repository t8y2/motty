package workbench

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/cmdhistory"
	"motty/internal/shellkind"
)

// aiExec is one command the assistant typed into a visible terminal and is
// waiting to see finish. A terminal has at most one.
type aiExec struct {
	run  *aiRun // only this conversation waits for the command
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
	// mcpCommand is set on an unsent external command so the live rule can
	// be rechecked when the prompt accepts it.
	mcpCommand string
	// promptCheck is the armed screen-proof check for a command waiting on a
	// nested shell's prompt; nil when none is armed.
	promptCheck   *time.Timer
	sent          bool
	subshell      bool
	countedSubmit bool
	inputSeq      uint64
	startErr      error
	// awaitingInput is set while the command sits at an interactive account
	// prompt (a sudo/su/ssh password question) that only the user can answer.
	// The deadline must not interrupt it: the prompt is there for a person, and
	// Ctrl-C would erase the question before they can type. Written on the
	// window thread after output, read by the waiting goroutine.
	awaitingInput atomic.Bool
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
	// errTerminalSendShell keeps terminal_send for device consoles. In a shell
	// the command must go through terminal_exec so it waits for a clean prompt;
	// typing raw keys into a shell can interleave with a command still stopping
	// after a timeout or interrupt.
	errTerminalSendShell = errors.New("terminal_send is only for a device console (serial, Telnet, or an SSH host with Network device CLI enabled); in a shell use terminal_exec to run a command, or terminal_start and terminal_stop for a background command")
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

// beginAgentExec applies the live desktop MCP policy on the window thread,
// including for calls that were waiting in the inbox when the rules changed.
func (state *State) beginAgentExec(args tools.TerminalExecArgs, external bool) (*aiExec, error) {
	if external {
		if hub := state.ai.desktopMCPHub; hub != nil {
			if err := hub.commandBlocklist().Check(tools.NameTerminalExec, args.Command); err != nil {
				return nil, err
			}
		}
	}
	exec, err := state.beginExec(args)
	if external && err == nil && len(exec.pending) != 0 {
		exec.mcpCommand = args.Command
	}
	return exec, err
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
	// Without shell integration we normally send immediately. Never append
	// an exec wrapper to an unfinished SSH line. Leave the terminal free for
	// the user or terminal_send to finish or cancel that input.
	if session.hasServer() && !t.integrated && t.execPendingText {
		return nil, errors.New("the SSH terminal has unfinished input. Finish or cancel it before running a command")
	}
	nonce := ""
	consolePrompt := ""
	if kind == shellkind.Console {
		// Read the prompt from the live screen. This is what a person types at,
		// and it is also the only completion signal a device gives.
		t.scrollToBottom()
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
	subshell := capture.UsesSubshell(kind, args.Command)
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
		consolePrompt: consolePrompt, consoleRow: line, subshell: subshell,
	}
	if kind != shellkind.Console && (t.integrated || t.execUnsettled) && !t.execPromptReady() {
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
	if t.settledKnownPrompt() {
		return true
	}
	if t.settledNestedPrompt() {
		return true
	}
	return t.cleanNestedPromptNow()
}

// cleanNestedPromptNow reports whether an unintegrated child shell (or a shell
// without active prompt markers) is currently sitting quietly at an empty
// familiar shell prompt with no dirty input debt.
func (t *terminal) cleanNestedPromptNow() bool {
	// Lines the user submitted to a child shell (a sudo password, the commands
	// typed in it) are never reported by the outer one, so while the child runs
	// the count only grows. A line still queued for the child would be read and
	// echoed at once, which the quiet window and the empty prompt at the cursor
	// rule out. At the outer shell's own prompt the count still holds when the
	// outer shell reports command starts: that shell settles it with its markers
	// (settledIntegratedPrompt).
	if t.inputGuard.active || t.promptDirty || !t.nestedSubmittedOK() ||
		t.injection.holding() || t.initializing() ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 ||
		!t.execQuiet(false) {
		return false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok || strings.TrimSpace(full) != strings.TrimSpace(before) || cmdhistory.PasswordPrompt(full) {
		return false
	}
	prompt := strings.TrimSpace(before)
	if t.atFamiliarShellPrompt(prompt) {
		return true
	}
	return t.shellKind() == shellkind.PowerShell && windowsPowerShellPrompt.MatchString(prompt)
}

const (
	// bareGTDirSeg matches a path segment without whitespace adjacent to '/'.
	bareGTDirSeg = `[^\s/\]]+(?:[ \t]+[^\s/\]]+)*`
	// bareGTBrainyDir matches a bash-it brainy directory path (~, ~/..., /, /...)
	// without allowing whitespace directly before or after '/'.
	bareGTBrainyDir = `(?:~(?:/` + bareGTDirSeg + `)*|/(?:` + bareGTDirSeg + `(?:/` + bareGTDirSeg + `)*)?)`
	bareGTClock     = `\[(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d)?\]`
	// Brainy prints a ref followed by typed counters and a final clean/dirty
	// mark. Free text here can be a question ending just before the clock.
	bareGTRef = `[\p{L}\p{N}._+@-]+(?:/[\p{L}\p{N}._+@-]+)*`
	bareGTGit = `±[ \t]+(?:(?:tag|detached):)?` + bareGTRef +
		`(?:[ \t]+[→⇢][ \t]+` + bareGTRef + `)?` +
		`(?:[ \t]+↑\d*)?(?:[ \t]+↓\d*)?(?:[ \t]+\{\d+\})?(?:[ \t]+[SU?]:\d+){0,3}`
	bareGTSCM = `(?:○|(?:` + bareGTGit +
		`|☿[ \t]+` + bareGTRef + `:[0-9a-fA-F]+` +
		`|⑆[ \t]+` + bareGTRef +
		`|⌛(?:[ \t]+[OCD]:\d+){0,3}[ \t]*:\d*)[ \t]+[✓✗])`

	// Only recognize named theme fields. Plain bracketed labels can be
	// menu options. Some layouts place the battery before the clock.
	bareGTPercent         = `(?:100|[1-9]?\d)`
	bareGTBattery         = `[ \t]+(?:\[(?:AC|` + bareGTPercent + `[%+-]?)\]|` + bareGTPercent + `%)`
	bareGTClockAndBattery = `(?:[ \t]+` + bareGTClock + `(?:` + bareGTBattery + `)?|` + bareGTBattery + `[ \t]+` + bareGTClock + `)`
	// At most one Python environment, Ruby version and todo count, in
	// Brainy's order. Repeated environment-like labels can be choices.
	bareGTExtras = `(?:[ \t]+\[(?:[A-Za-z0-9._-]*py-\d[A-Za-z0-9._-]*|\([A-Za-z0-9._-]+\))\])?` +
		`(?:[ \t]+\[rb-[A-Za-z0-9._-]+\])?(?:[ \t]+\[t:\d+\])?`
	// With no SCM indicator, require the clock even if other fields exist.
	bareGTBrainyTail = `(?P<brainy_mid>` +
		`[ \t]+` + bareGTSCM + bareGTExtras + `(?:` + bareGTClockAndBattery + `|` + bareGTBattery + `)?` +
		`|` + bareGTExtras + bareGTClockAndBattery + `)`

	// bareGTP10kDir disallows spaces so unbracketed prose before "---" cannot match.
	bareGTP10kDir  = `(?:~(?:/[^\s]+)*|/(?:[^\s/][^\s]*)?)`
	bareGTP10kHost = `with[ \t]+[\p{L}\p{N}._-]+@[\p{L}\p{N}._-]+`
	bareGTP10kSeg  = `(?:` + bareGTP10kHost + `|took[ \t]+(?:\d+(?:ms|[dhms]))+|on[ \t]+` + bareGTRef + `|via[ \t]+[A-Za-z0-9._-]+(?:[ \t]+v?\d+(?:\.\d+)*)?|in[ \t]+(?:\d+(?:ms|[dhms]))+)`
	bareGTP10kMid  = `(?P<p10k_mid>(?:` + bareGTP10kSeg + `[ \t]+(?:\|[ \t]+)?)*)`
	bareGTP10kEnd  = `(?:at[ \t]+(?:[01]\d|2[0-3]):[0-5]\d(?::[0-5]\d)?|` + bareGTP10kHost + `)`
)

var (
	// bareGTShellHeaderStrict matches only complete header rows of supported
	// two-line ASCII POSIX prompts:
	//   - bash-it's brainy theme: "[user@host] [/path]" or "user@host [/path]"
	//     followed by an SCM and/or clock segment (plus optional structured
	//     python/ruby/todo/battery segments);
	//   - Powerlevel10k lean two-line headers: "~/dir ---- <segments> at HH:MM:SS"
	//     (or "with user@host").
	// Standalone bracketed rows (e.g. "[Y / N]", "[1 / 3]", "[GET /health]",
	// "[/opt/cursor]") and loose prefixes ("/tmp", "~", "user@host") stay
	// pending because interactive prompts and progress output share those shapes
	// (#4478).
	bareGTShellHeaderStrict = regexp.MustCompile(
		`^(?:` +
			`(?:\[[^\s@\[\]]+@[^\s@\[\]]+\]|[^\s@\[\]]+@[^\s@\[\]]+)[ \t]+\[` + bareGTBrainyDir + `\]` + bareGTBrainyTail +
			`|` + bareGTP10kDir + `[ \t]+-{3,}[ \t]+` + bareGTP10kMid + bareGTP10kEnd +
			`)$`,
	)
	bareGTBrainyMidIdx = bareGTShellHeaderStrict.SubexpIndex("brainy_mid")
	bareGTP10kMidIdx   = bareGTShellHeaderStrict.SubexpIndex("p10k_mid")
	// bareGTCommandHeader rejects a single-line prompt that already carries a
	// command (with or without whitespace) before a PS2 ">" continuation line
	// (e.g. "root@host:~# echo \"hi", "user@host:~$cat <<EOF",
	// "[root@host] $ for x in 1 2; do", "~ % cat <<EOF", or "root@host> cmd").
	bareGTCommandHeader = regexp.MustCompile(`[#$][ \t]*\S|^(?:[^\s@]+@[^\s:]+[ \t]+[^\s#$%]+|~(?:/[^\s]*)?|/[^\s]*)[ \t]*%[ \t]*\S|>[ \t]*\S`)
)

func isBareGTExitCodePrompt(trimmed string) bool {
	if trimmed == ">" {
		return true
	}
	if !strings.HasSuffix(trimmed, ">") {
		return false
	}
	prefix := trimmed[:len(trimmed)-1]
	codeStr := strings.TrimRight(prefix, " \t")
	if len(codeStr) == len(prefix) || codeStr == "" || len(codeStr) > 3 || codeStr[0] == '0' {
		return false
	}
	for i := 0; i < len(codeStr); i++ {
		if codeStr[i] < '0' || codeStr[i] > '9' {
			return false
		}
	}
	code, err := strconv.Atoi(codeStr)
	return err == nil && code >= 1 && code <= 255
}

// isTwoLineBareGTPrompt allows a bare ">" (or brainy "<exitcode> >") prompt
// line from a two-line ASCII POSIX theme to satisfy assistant prompt-readiness
// checks when the live logical line directly above is a shell prompt header,
// complementing isPOSIXBareGTPrompt in terminal_injection.go (#4478).
func (t *terminal) isTwoLineBareGTPrompt(trimmed string) bool {
	if t == nil || t.screen == nil || !isBareGTExitCodePrompt(trimmed) {
		return false
	}
	if kind := t.shellKind(); kind != shellkind.Unknown && kind != shellkind.POSIX {
		return false
	}
	prev, ok := t.screen.LiveLogicalLineAbove(4096)
	if !ok {
		return false
	}
	prev = strings.TrimSpace(prev)
	if prev == "" || shellAwaitsAnswer(prev) || strings.HasSuffix(prev, "\\") {
		return false
	}
	if bareGTCommandHeader.MatchString(prev) {
		return false
	}
	matches := bareGTShellHeaderStrict.FindStringSubmatch(prev)
	if matches == nil {
		return false
	}
	// Check PasswordPrompt only on the optional mid-segments, not on the
	// user/host/cwd fields, so legitimate paths like "/home/dev/tokenizer"
	// stay accepted while embedded password text is still rejected.
	if bareGTBrainyMidIdx >= 0 && cmdhistory.PasswordPrompt(matches[bareGTBrainyMidIdx]) {
		return false
	}
	if bareGTP10kMidIdx >= 0 && cmdhistory.PasswordPrompt(matches[bareGTP10kMidIdx]) {
		return false
	}
	return true
}

func (t *terminal) atFamiliarShellPrompt(trimmed string) bool {
	if familiarShellPrompt.MatchString(trimmed) {
		return true
	}
	return t.isTwoLineBareGTPrompt(trimmed)
}

func (t *terminal) nestedSubmittedOK() bool {
	if t.submittedLines == 0 || t.commandActive {
		return true
	}
	curID, curVer := t.screen.LiveCursorStamp()
	return !t.commandReporting && (curID != t.inputLineID || curVer != t.inputLineVersion)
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
	if t.execUnsettled || t.commandActive || t.injection.holding() || t.initializing() ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 ||
		!t.execQuiet(true) {
		return false
	}
	if t.submittedLines != 0 && !(t.commandReporting && t.promptStarted && t.inputLine) {
		return false
	}
	return t.screen.InputEmpty()
}

// captureKnownPrompt remembers the trimmed prompt text when the owning shell
// is cleanly idle at its prompt, including Windows ConPTY shells (PowerShell
// and WSL Bash/Zsh) where OSC 133;A/B arrive at column 0 before the prompt
// text is rendered.
func (t *terminal) captureKnownPrompt() {
	canCapture := (!t.promptDirty && t.promptIdle()) ||
		(t.knownPrompt == "" && t.folderIntegrationSeen && !t.commandActive && t.inputGuard.active && !t.execPendingText && !t.execInputPending)
	if !canCapture || t.screen.Modes().AltScreen {
		return
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return
	}
	prompt := strings.TrimSpace(before)
	if prompt != "" && strings.TrimSpace(full) == prompt && !cmdhistory.PasswordPrompt(full) {
		t.knownPrompt = prompt
		t.knownPromptTokenEmpty = t.screen.InputEmpty()
	}
}

func (t *terminal) screenAtKnownPrompt() bool {
	if !t.folderIntegrationSeen || !t.promptReturned || t.commandActive || t.knownPrompt == "" ||
		t.injection.holding() || t.initializing() ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return false
	}
	if t.commandReporting && t.submittedLines != 0 && !(t.promptStarted && t.inputLine) {
		return false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return false
	}
	prompt := strings.TrimSpace(before)
	return prompt == t.knownPrompt && strings.TrimSpace(full) == prompt && !cmdhistory.PasswordPrompt(full)
}

func (t *terminal) atCleanKnownPrompt() bool {
	return !t.execPendingText && t.screenAtKnownPrompt()
}

func (t *terminal) atCleanNestedPrompt() bool {
	if t.inputGuard.active || !t.nestedSubmittedOK() ||
		t.injection.holding() || t.initializing() ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return false
	}
	prompt := strings.TrimSpace(before)
	return prompt != "" && strings.TrimSpace(full) == prompt &&
		!cmdhistory.PasswordPrompt(full) && t.atFamiliarShellPrompt(prompt)
}

func (t *terminal) atCleanKnownOrNestedPrompt() bool {
	if t.folderIntegrationSeen && t.promptReturned && !t.commandActive {
		if t.knownPromptTokenEmpty {
			return false
		}
		if t.screenAtKnownPrompt() {
			return true
		}
	}
	return t.atCleanNestedPrompt()
}

func (t *terminal) cleanCtrlLRedrawnPrompt() (string, bool) {
	if t.injection.holding() || t.initializing() ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return "", false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return "", false
	}
	trimmed := strings.TrimSpace(before)
	if trimmed == "" || strings.TrimSpace(full) != trimmed || cmdhistory.PasswordPrompt(full) {
		return "", false
	}
	if !t.commandActive && t.screen.InputEmpty() &&
		(t.submittedLines == 0 || (t.commandReporting && t.promptStarted && t.inputLine)) {
		return trimmed, true
	}
	if t.screenAtKnownPrompt() {
		return trimmed, true
	}
	if (!t.folderIntegrationSeen || t.commandActive || !t.promptReturned) &&
		!t.inputGuard.active && t.nestedSubmittedOK() && t.atFamiliarShellPrompt(trimmed) {
		return trimmed, true
	}
	return "", false
}

// observePromptOutput updates input-acknowledgement bookkeeping after remote
// bytes have been written to the screen. Unrelated metadata (such as a window
// title OSC or BEL) leaves both TakeInputSawText and LiveCursorStamp unchanged,
// so it never clears execInputPending or execPendingText.
func (t *terminal) observePromptOutput(rowChanged, sawPromptReady bool) {
	t.captureKnownPrompt()
	if g := &t.inputGuard; g.pendingEcho != 0 && t.screen.InputEchoed(g.pendingEcho) {
		g.pendingEcho = 0
	}
	sawTokenText := t.screen.TakeInputSawText()
	if rowChanged {
		t.execRowEchoed = true
		if t.execInputClearOnly {
			t.execClearEchoed = true
		}
	}
	if t.execInputPending && t.screen.AtPrompt() {
		if sawTokenText || !t.screen.InputEmpty() {
			t.execInputSawText = true
		}
		if t.screen.InputEmpty() && (t.execInputSawText || (!t.execPendingText && (rowChanged || sawPromptReady))) {
			t.execInputPending = false
			t.execPendingText = false
			t.execPendingLiteral = false
			t.execPendingCols = 0
			t.execInputSawText = false
		}
	}
	// The prompt check reads the cursor row and matches a secret prompt against
	// it, which is thousands of regexp steps per line. Both conditions below
	// only use its answer while a command's input is in flight, so a terminal
	// that is merely showing output must not pay for it on every chunk.
	if t.execInputPending || t.execPendingText || t.execEditedAtPrompt {
		cleanKnownOrNested := t.atCleanKnownOrNestedPrompt()
		if t.execInputPending && rowChanged && !cleanKnownOrNested {
			t.execInputSawText = true
		}
		if (t.execEditedAtPrompt || !t.execPendingText) && rowChanged && cleanKnownOrNested &&
			(t.execInputSawText || !t.execPendingLiteral) {
			t.execPendingText = false
			t.execPendingLiteral = false
			t.execPendingCols = 0
			t.execInputPending = false
			t.execInputSawText = false
		}
	}
	if !t.execPendingLiteral && t.execSentCtrlL && t.screen.Cursor().Y == 0 && (rowChanged || sawPromptReady) {
		if prompt, ok := t.cleanCtrlLRedrawnPrompt(); ok {
			t.execPendingText = false
			t.execPendingCols = 0
			t.execInputPending = false
			t.execInputSawText = false
			t.execInputClearOnly = true
			t.execClearPrompt = prompt
			t.execClearNeedEcho = false
			t.execClearEchoed = true
		}
	}
}

func (t *terminal) cleanEmptyPromptBeforeInput() bool {
	if !t.promptDirty && t.promptIdle() {
		return true
	}
	if !t.execInputPending && !t.commandActive && t.screen.InputEmpty() &&
		(t.submittedLines == 0 || (t.commandReporting && t.promptStarted && t.inputLine)) {
		return true
	}
	if !t.execPendingText && !t.execInputPending &&
		(t.atCleanKnownPrompt() || t.atCleanNestedPrompt()) {
		return true
	}
	return t.settledIntegratedPrompt() || t.settledClearPrompt() ||
		t.settledKnownPrompt() || t.settledNestedPrompt() || t.cleanNestedPromptNow()
}

// onlyNoInsertPromptKeys reports whether p consists solely of editing or
// horizontal cursor keys that cannot insert characters onto an empty line.
// Tab completion and vertical history/page navigation are excluded because
// both can insert text onto an empty prompt.
func onlyNoInsertPromptKeys(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	for i := 0; i < len(p); {
		switch p[i] {
		case 0x7f, 0x08, 0x15, 0x0b, 0x17, 0x01, 0x05, 0x0c:
			i++
		case 0x1b:
			kind, n := consumePromptEscape(p[i:])
			if kind != promptEscNoInsert {
				return false
			}
			i += n
		default:
			return false
		}
	}
	return true
}

type promptEscapeKind uint8

const (
	promptEscOther promptEscapeKind = iota
	promptEscNoInsert
	promptEscNavOrTab
)

func consumePromptEscape(p []byte) (promptEscapeKind, int) {
	if len(p) == 1 {
		return promptEscNoInsert, 1
	}
	rem := string(p)
	for _, seq := range []string{
		"\x1b[D", "\x1bOD", "\x1b[C", "\x1bOC",
		"\x1b[H", "\x1bOH", "\x1b[F", "\x1bOF",
		"\x1b[1~", "\x1b[3~", "\x1b[4~", "\x1b[7~", "\x1b[8~",
	} {
		if strings.HasPrefix(rem, seq) {
			return promptEscNoInsert, len(seq)
		}
	}
	for _, seq := range []string{
		"\x1b[Z",
		"\x1b[A", "\x1bOA", "\x1b[B", "\x1bOB",
		"\x1b[5~", "\x1b[6~",
	} {
		if strings.HasPrefix(rem, seq) {
			return promptEscNavOrTab, len(seq)
		}
	}
	if p[1] == '[' {
		for j := 2; j < len(p); j++ {
			if p[j] >= 0x40 && p[j] <= 0x7e {
				return promptEscOther, j + 1
			}
			if p[j] < 0x20 || p[j] > 0x3f {
				break
			}
		}
	} else if p[1] == 'O' && len(p) >= 3 {
		return promptEscOther, 3
	}
	return promptEscOther, 2
}

// updatePendingTextForInput conservatively tracks whether unacknowledged input
// could leave text on the prompt line. Tab and vertical history/page navigation
// always arm execPendingText on input and clear only via observed echo or an
// echoed clean Ctrl-L redraw.
func (t *terminal) updatePendingTextForInput(p []byte, cleanStart, wasDirty, prevPendingText, noInsert bool) {
	if len(p) == 0 {
		t.execPendingText = true
		t.execPendingLiteral = true
		t.execPendingCols = -1
		return
	}
	startedClean := cleanStart || (wasDirty && t.execEditedAtPrompt)
	if cleanStart && !prevPendingText {
		t.execPendingCols = 0
	} else if !wasDirty {
		t.execPendingCols = -1
	}
	if noInsert {
		for i := 0; i < len(p); {
			switch p[i] {
			case 0x15: // Ctrl-U kills back to start of line
				if startedClean {
					t.execPendingLiteral = false
					if t.execPendingCols >= 0 {
						t.execPendingCols = 0
						t.execPendingText = false
					}
				}
				i++
			case 0x7f, 0x08:
				if startedClean && t.execPendingCols > 0 {
					t.execPendingCols--
					if t.execPendingCols == 0 {
						t.execPendingLiteral = false
						t.execPendingText = false
					}
				}
				i++
			case 0x0c:
				i++
			default:
				if t.execPendingLiteral || t.execPendingText {
					t.execPendingCols = -1
				}
				return
			}
		}
		return
	}
	const pasteStart, pasteEnd = "\x1b[200~", "\x1b[201~"
	inPaste := false
	pendingNav := t.execPendingText && !t.execPendingLiteral
	for i := 0; i < len(p); {
		if !inPaste && len(p)-i >= len(pasteStart) && string(p[i:i+len(pasteStart)]) == pasteStart {
			inPaste = true
			t.execPendingText = true
			t.execPendingLiteral = true
			t.execPendingCols = -1
			i += len(pasteStart)
			continue
		}
		if inPaste {
			if len(p)-i >= len(pasteEnd) && string(p[i:i+len(pasteEnd)]) == pasteEnd {
				inPaste = false
				i += len(pasteEnd)
				continue
			}
			i++
			continue
		}
		switch p[i] {
		case '\r', '\n', 3:
			t.execPendingText = false
			t.execPendingLiteral = false
			t.execPendingCols = 0
			pendingNav = false
			startedClean = false
			i++
		case 0x15:
			if startedClean {
				t.execPendingLiteral = false
				if t.execPendingCols >= 0 {
					t.execPendingCols = 0
					if !pendingNav {
						t.execPendingText = false
					}
				}
			}
			i++
		case 0x7f, 0x08:
			if startedClean && t.execPendingCols > 0 {
				t.execPendingCols--
				if t.execPendingCols == 0 {
					t.execPendingLiteral = false
					if !pendingNav {
						t.execPendingText = false
					}
				}
			}
			i++
		case 0x0c:
			i++
		case '\t':
			t.execPendingText = true
			pendingNav = true
			if t.execPendingLiteral || t.execPendingCols > 0 {
				t.execPendingCols = -1
			}
			i++
		case 0x1b:
			kind, n := consumePromptEscape(p[i:])
			switch kind {
			case promptEscNoInsert:
				if t.execPendingLiteral || t.execPendingCols > 0 {
					t.execPendingCols = -1
				}
			case promptEscNavOrTab:
				t.execPendingText = true
				pendingNav = true
				if t.execPendingLiteral || t.execPendingCols > 0 {
					t.execPendingCols = -1
				}
			default:
				t.execPendingText = true
				t.execPendingLiteral = true
				t.execPendingCols = -1
			}
			i += n
		case 4:
			t.execPendingText = true
			t.execPendingLiteral = true
			t.execPendingCols = -1
			i++
		default:
			if p[i] < 0x20 {
				if t.execPendingLiteral || t.execPendingText {
					t.execPendingCols = -1
				}
				i++
				continue
			}
			_, size := utf8.DecodeRune(p[i:])
			if size <= 0 {
				size = 1
			}
			t.execPendingText = true
			t.execPendingLiteral = true
			if startedClean && t.execPendingCols >= 0 {
				t.execPendingCols++
			} else {
				t.execPendingCols = -1
			}
			i += size
		}
	}
}

// cleanPromptBeforeClear records whether p is a standalone Ctrl-L (0x0c) sent
// without unacknowledged text-inserting input, together with the trimmed prompt
// text up to the cursor and whether a subsequent redraw echo is required.
func (t *terminal) cleanPromptBeforeClear(p []byte, wasSettledClear, wasDirty, wasPending, prevClearOnly, prevClearNeedEcho, prevClearEchoed bool, prevClearPrompt string) (prompt string, needEcho, ok bool) {
	if len(p) != 1 || p[0] != 12 || t.execPendingText {
		return "", false, false
	}
	if prevClearOnly && prevClearPrompt != "" {
		return prevClearPrompt, prevClearNeedEcho && !prevClearEchoed, true
	}
	if t.injection.holding() || t.initializing() ||
		t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return "", false, false
	}
	tokenEmpty := !t.commandActive && t.screen.InputEmpty() &&
		(t.submittedLines == 0 || (t.commandReporting && t.promptStarted && t.inputLine))
	before, full, rowOK := t.screen.LiveCursorRow()
	if !rowOK {
		return "", wasPending, tokenEmpty
	}
	trimmed := strings.TrimSpace(before)
	if trimmed == "" || strings.TrimSpace(full) != trimmed || cmdhistory.PasswordPrompt(full) {
		return "", wasPending, tokenEmpty
	}
	if tokenEmpty {
		return trimmed, wasPending, true
	}
	if (!wasDirty && t.promptIdle()) || wasSettledClear {
		return trimmed, false, true
	}
	if t.folderIntegrationSeen && t.promptReturned && !t.commandActive && t.knownPrompt != "" && trimmed == t.knownPrompt {
		return trimmed, wasPending || (wasDirty && !t.execRowEchoed), true
	}
	if !t.inputGuard.active && t.nestedSubmittedOK() && t.atFamiliarShellPrompt(trimmed) {
		return trimmed, wasPending || (wasDirty && !t.execRowEchoed), true
	}
	return "", false, false
}

// settledClearPrompt reports whether the terminal is sitting quietly at the
// same clean, empty prompt after a standalone Ctrl-L screen clear whose line
// editor redrew the prompt without emitting OSC 133 A/B markers.
func (t *terminal) settledClearPrompt() bool {
	if !t.execInputClearOnly || t.execClearPrompt == "" {
		return false
	}
	if t.execClearNeedEcho && !t.execClearEchoed {
		return false
	}
	if t.injection.holding() || t.initializing() ||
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

// settledKnownPrompt reports whether a prompt-only integrated shell (such as
// Windows ConPTY PowerShell, where OSC 133;B arrives at column 0 before the
// prompt text) has echoed and settled back at its known empty prompt after
// non-submitting line edits or UI screen clears.
func (t *terminal) settledKnownPrompt() bool {
	if !t.promptDirty || !t.execEditedAtPrompt || !t.atCleanKnownPrompt() || !t.execQuiet(false) {
		return false
	}
	return t.execRowEchoed || !t.execInputPending
}

type altExitState uint8

const (
	altExitNone    altExitState = iota
	altExitPrefix               // saw tmux/screen detach prefix (Ctrl-B or Ctrl-A) in AltScreen
	altExitArmed                // saw a single AltScreen exit key/chord with no subsequent input
	altExitTainted              // extra input arrived after altExitArmed before AltScreen exited
)

// fullScreenMode reports whether the terminal is in the alternate screen or in
// a main-buffer full-screen program (such as procps top) that hides the cursor
// while enabling application cursor/keypad mode. Once entered, a main-buffer
// full-screen session stays active until both application cursor and keypad
// modes are disabled (or the owning shell reports a new prompt), so a lone
// cursor-show redraw cannot release unfinished-input guards early.
func (t *terminal) fullScreenMode() bool {
	m := t.screen.Modes()
	if m.AltScreen {
		return true
	}
	if !m.AppCursorKeys && !m.AppKeypad {
		return false
	}
	if !t.commandActive && t.submittedLines <= 0 {
		return false
	}
	if t.execInFullScreen {
		return true
	}
	return !m.CursorVisible
}

// clearCleanAltExit settles input debt produced solely by a recognized
// full-screen exit key/chord (such as q in top/less or Ctrl-B d in tmux) once
// full-screen mode has exited and the shell prompt is confirmed idle, with no
// trailing typeahead and no dirty state carried in from before full-screen mode
// began.
func (t *terminal) clearCleanAltExit(leftAlt, promptConfirmed bool) {
	if t.fullScreenMode() || t.execAltExit != altExitArmed {
		return
	}
	if leftAlt {
		t.execLeftAltAfterInput = true
	}
	if !promptConfirmed {
		return
	}
	t.execAltExit = altExitNone
	clear := !t.execDirtyBeforeAlt
	t.execDirtyBeforeAlt = false
	if clear {
		// A main-screen program can leave its exit key in the recorder
		// without a buffer switch or OSC 133 prompt to reset the line.
		t.recorder.Reset()
		t.promptDirty = false
		t.execPendingText = false
		t.execPendingLiteral = false
		t.execPendingCols = 0
	}
}

// noteAltExitInput tracks whether input sent while AltScreen is active consists
// strictly of a recognized exit keystroke (Ctrl-D, q/Q, or tmux/screen Ctrl-B d
// / Ctrl-A d) with no trailing typeahead. Any extra input sent after the exit
// keystroke before AltScreen actually leaves taints the transition so queued
// typeahead cannot be mistaken for an empty prompt after ?1049l arrives.
func (t *terminal) noteAltExitInput(p []byte) {
	t.execLeftAltAfterInput = false
	if !t.fullScreenMode() || len(p) == 0 || bytes.ContainsAny(p, "\r\n\x03") {
		t.execAltExit = altExitNone
		return
	}
	switch t.execAltExit {
	case altExitArmed, altExitTainted:
		t.execAltExit = altExitTainted
	case altExitPrefix:
		if len(p) == 1 && p[0] == 'd' {
			t.execAltExit = altExitArmed
		} else {
			t.execAltExit = altExitNone
		}
	default:
		switch {
		case len(p) == 1 && (p[0] == 4 || p[0] == 'q' || p[0] == 'Q'):
			t.execAltExit = altExitArmed
		case len(p) == 1 && (p[0] == 2 || p[0] == 1):
			t.execAltExit = altExitPrefix
		case len(p) == 2 && (p[0] == 2 || p[0] == 1) && p[1] == 'd':
			t.execAltExit = altExitArmed
		default:
			t.execAltExit = altExitNone
		}
	}
}

// settledNestedPrompt reports whether an unintegrated child shell has echoed
// and settled back at an empty familiar shell prompt after non-submitting line
// edits (such as erasing typed text, history navigation, or empty-line keys),
// including across a UI ClearScreen, or after an alternate-screen child program
// inside the nested shell (such as tmux, less, or top) exited via a recognized
// non-submitting exit keystroke (Ctrl-B d, Ctrl-D, q) with no trailing
// typeahead, changing both the buffer generation and cursor line ID before
// settling quietly at a clean prompt.
func (t *terminal) settledNestedPrompt() bool {
	if !t.promptDirty || !t.atCleanNestedPrompt() || !t.execQuiet(false) {
		return false
	}
	if t.execEditedAtPrompt {
		return !t.execPendingText && (t.execRowEchoed || !t.execInputPending)
	}
	if t.execLeftAltAfterInput && t.screen.BufferGeneration() != t.execInputBufferGen {
		curID, _ := t.screen.LiveCursorStamp()
		return curID != t.inputLineID
	}
	return false
}

type settledInputDebt struct {
	dirty             bool
	lines             int
	editedAtPrompt    bool
	rowEchoed         bool
	pendingText       bool
	pendingLiteral    bool
	pendingCols       int
	inputPending      bool
	inputSawText      bool
	leftAltAfterInput bool
	clearOnly         bool
	clearNeedEcho     bool
	clearEchoed       bool
	clearPrompt       string
}

// releaseSettledInput drops the input debt settledIntegratedPrompt,
// settledClearPrompt, settledKnownPrompt, or settledNestedPrompt proved stale,
// so the input about to be sent is counted from a clean prompt and the next
// prompt end restores promptReady. It returns what it released, so a write the
// shell refuses can put it back.
func (t *terminal) releaseSettledInput() settledInputDebt {
	if t.promptIdle() {
		return settledInputDebt{}
	}
	if (t.promptDirty || t.submittedLines != 0) && t.settledIntegratedPrompt() {
		debt := settledInputDebt{
			dirty:             t.promptDirty,
			lines:             t.submittedLines,
			editedAtPrompt:    t.execEditedAtPrompt,
			rowEchoed:         t.execRowEchoed,
			pendingText:       t.execPendingText,
			pendingLiteral:    t.execPendingLiteral,
			pendingCols:       t.execPendingCols,
			inputPending:      t.execInputPending,
			inputSawText:      t.execInputSawText,
			leftAltAfterInput: t.execLeftAltAfterInput,
			clearOnly:         t.execInputClearOnly,
			clearNeedEcho:     t.execClearNeedEcho,
			clearEchoed:       t.execClearEchoed,
			clearPrompt:       t.execClearPrompt,
		}
		t.promptDirty, t.submittedLines = false, 0
		t.execEditedAtPrompt, t.execRowEchoed = false, false
		t.execPendingText, t.execPendingLiteral, t.execPendingCols = false, false, 0
		t.execInputPending, t.execInputSawText = false, false
		t.execLeftAltAfterInput = false
		t.execInputClearOnly, t.execClearNeedEcho, t.execClearEchoed = false, false, false
		t.execClearPrompt = ""
		return debt
	}
	if t.settledClearPrompt() || t.settledKnownPrompt() || t.settledNestedPrompt() {
		debt := settledInputDebt{
			dirty:             t.promptDirty,
			editedAtPrompt:    t.execEditedAtPrompt,
			rowEchoed:         t.execRowEchoed,
			pendingText:       t.execPendingText,
			pendingLiteral:    t.execPendingLiteral,
			pendingCols:       t.execPendingCols,
			inputPending:      t.execInputPending,
			inputSawText:      t.execInputSawText,
			leftAltAfterInput: t.execLeftAltAfterInput,
			clearOnly:         t.execInputClearOnly,
			clearNeedEcho:     t.execClearNeedEcho,
			clearEchoed:       t.execClearEchoed,
			clearPrompt:       t.execClearPrompt,
		}
		t.promptDirty = false
		t.execEditedAtPrompt, t.execRowEchoed = false, false
		t.execPendingText, t.execPendingLiteral, t.execPendingCols = false, false, 0
		t.execInputPending, t.execInputSawText = false, false
		t.execLeftAltAfterInput = false
		t.execInputClearOnly, t.execClearNeedEcho, t.execClearEchoed = false, false, false
		t.execClearPrompt = ""
		return debt
	}
	return settledInputDebt{}
}

func (t *terminal) restoreSettledInput(debt settledInputDebt) {
	t.promptDirty = t.promptDirty || debt.dirty
	t.submittedLines += debt.lines
	if debt.editedAtPrompt {
		t.execEditedAtPrompt = true
		t.execRowEchoed = debt.rowEchoed
	}
	if debt.pendingText && !t.execPendingText {
		t.execPendingText = true
		t.execPendingLiteral = debt.pendingLiteral
		t.execPendingCols = debt.pendingCols
	}
	if debt.inputPending && !t.execInputPending {
		t.execInputPending = true
		t.execInputSawText = debt.inputSawText
	}
	if debt.leftAltAfterInput {
		t.execLeftAltAfterInput = true
	}
	if debt.clearOnly && !t.execInputClearOnly {
		t.execInputClearOnly = true
		t.execClearNeedEcho = debt.clearNeedEcho
		t.execClearEchoed = debt.clearEchoed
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
	t.aiAfterClear = false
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
	t.execUnsettled = false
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
	if hub := state.ai.desktopMCPHub; hub != nil && exec.mcpCommand != "" {
		if err := hub.commandBlocklist().Check(tools.NameTerminalExec, exec.mcpCommand); err != nil {
			exec.startErr = err
			t.finishExec(endStop)
			return
		}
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
	t.markAIThrough(end)
	if final {
		// Take the prompt line's mark even when an earlier write had given it
		// one: the line was already on screen when the marker was removed.
		delete(t.aiRows, t.screen.Row(t.screen.Cursor().Y).ID)
	}
}

// markAIThrough marks retained output up to end. An erase can precede a
// cursor move in a later write, so an empty screen must not advance the block.
func (t *terminal) markAIThrough(end uint64) {
	first, _ := t.screen.RetainedFrom()
	for line := max(first, t.aiFront); line <= end; line++ {
		if t.aiAfterClear {
			if !t.screen.LineHasContent(line) {
				continue
			}
			t.aiAfterClear = false
		}
		if id, ok := t.screen.LineID(line); ok {
			t.aiRows[id] = struct{}{}
		}
		t.aiFront = line + 1
	}
}

// feedExec keeps output following the marker separate from the command's display.
func (t *terminal) feedExec(output []byte) (display, after []byte) {
	display, after, done := t.exec.tap.FeedCommand(output)
	if done {
		t.finishExec(endMarker)
	}
	return display, after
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
	if t.scrolledBack() || t.screen.Modes().AltScreen {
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
	if exec.sent && t.shell != nil && t.shellKind() != shellkind.Console &&
		(interrupt || end == endUser) {
		// The command was interrupted, timed out, or taken back by the user,
		// but the shell may still be stopping it or restoring its terminal.
		// Do not let the next assistant command type into that window, even on
		// a shell without prompt markers.
		t.execUnsettled = true
	}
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
			t.execPendingText = false
			t.execPendingLiteral = false
			t.execInputSawText = false
			t.execInputClearOnly = false
			t.execSentCtrlL = false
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
	ended := gate.ExecResult{Output: result.Output, ExitCode: result.ExitCode, Truncated: result.Truncated, TimedOut: timedOut, Retained: result.Retained, RetainLost: result.RetainLost, Subshell: exec.subshell, ShellExitCode: -1}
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
		type aborted struct {
			result gate.ExecResult
			wait   <-chan struct{}
		}
		finished := make(chan aborted, 1)
		if !state.aiPost(func(*State) {
			var wait chan struct{}
			if exec.t.exec == exec {
				if exec.sent && exec.t.commandReporting && exec.t.shellKind() != shellkind.Console {
					wait = make(chan struct{})
					exec.t.releasePromptWait()
					exec.t.promptWait = wait
				}
				exec.t.finishExec(endTimeout)
			}
			select {
			case r := <-exec.done:
				finished <- aborted{result: r, wait: wait}
			default:
				finished <- aborted{result: gate.ExecResult{TimedOut: true}, wait: wait}
			}
		}) {
			return finish(gate.ExecResult{TimedOut: true})
		}
		select {
		case out := <-finished:
			if out.wait != nil {
				// Like terminal_stop, give the interrupted shell a brief chance
				// to show its prompt before the next assistant action can arrive.
				timer := time.NewTimer(stopPromptWait)
				select {
				case <-out.wait:
				case <-timer.C:
				case <-cancel:
				}
				timer.Stop()
			}
			return finish(out.result)
		case <-time.After(5 * time.Second):
			return finish(gate.ExecResult{TimedOut: true})
		}
	}
	for {
		select {
		case r := <-exec.done:
			return finish(r)
		case <-timer.C:
			// A command waiting for the user to type an account password is not
			// a hung command: the deadline must not interrupt it, or the prompt
			// the user is answering is erased under them. Give it another full
			// window and keep waiting while the prompt is still on screen.
			if exec.awaitingInput.Load() {
				timer.Reset(timeout)
				continue
			}
			return abort()
		case <-cancel:
			return abort()
		}
	}
}

func execTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = tools.DefaultTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

func sessionHandle(id uint32) string { return fmt.Sprint(id) }
