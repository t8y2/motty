package workbench

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/cmdhistory"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

// Shell integration over SSH is installed after the shell starts, not by
// starting the shell through a wrapper: OpenSSH prints the connection's login
// message (the MOTD, the last login) only to a session that is not a command,
// and only on the first session of the connection. See ADR 0025.
//
// The terminal therefore types a short, history-guarded script into the shell
// once it is quiet, hides everything the shell writes until the script's ready
// marker, and then shows the redrawn prompt. Input typed during that window is
// queued in order and released afterwards. A shell whose type cannot be
// learned, or whose script never reports, runs on without integration exactly
// as an unsupported shell always has.
const (
	// injectionQuiet is how long the shell must have been quiet before the
	// script is typed: the MOTD, the startup files and the first prompt have all
	// arrived by then, so hiding the script cannot hide any of them.
	injectionQuiet = 400 * time.Millisecond
	// injectionGrace gives a shell that has said nothing a chance to start
	// before the script is typed anyway.
	injectionGrace = 4 * time.Second
	// injectionTimeout bounds the hidden window. A shell that never prints the
	// marker (a busy startup, a replaced PROMPT_COMMAND) is released and runs
	// unintegrated.
	injectionTimeout = 8 * time.Second
	// injectionBufferLimit bounds what the hidden window keeps. The script's
	// echo is a few kilobytes; a host that floods the terminal while the marker
	// is outstanding is not allowed to grow this.
	injectionBufferLimit = 64 << 10
	// subshellInjectionTimeout bounds how long a post-login shell switch
	// (such as sudo su, sudo -i, sudo -s, or su) waits for the new shell's
	// prompt to appear before giving up on re-injecting integration.
	subshellInjectionTimeout = 60 * time.Second
)

type subshellIntegrationProber interface {
	ProbeUserShell(context.Context, string) string
	UploadIntegration(context.Context, string, string, string, string) (string, error)
}

// subshellInjection tracks a command that switches to a new
// interactive shell (such as sudo su, sudo -i, sudo -s, or su) so Motty can
// re-inject shell integration once the new shell settles at its prompt.
type subshellInjection struct {
	manual, started  bool
	fromChild        bool
	pending          bool
	targetUser       string
	explicitShell    string
	preserveEnvShell bool
	parentShellPath  string
	activeLine       string
	beforePrompt     string
	sourcePrompt     string
	armedAt          time.Duration
	lastOutput       time.Duration
	outputSeen       bool
}

type injectionPhase uint8

const (
	injectionIdle injectionPhase = iota
	// injectionWaiting: the shell is open; its type is being probed and its
	// startup output is settling. Input is held.
	injectionWaiting
	// injectionSuppressing: the script was typed; its echo is being dropped
	// until the ready marker. Input is held.
	injectionSuppressing
	injectionDone
	injectionFailed
)

// shellProbe is what ProbeShell learned about the running shell, and the
// activation line its integration file was written for.
type shellProbe struct {
	path string
	kind shellkind.Kind
	line string
	err  error
	// directoryOnly marks the pty-only fallback hook: it reports the folder
	// with OSC 7 but not the OSC 133 command and prompt markers the uploaded
	// integration adds, so the shell must not be taken as prompt-reporting.
	directoryOnly bool
	// discard removes the integration file, and with it the host's login
	// snippet, from a server that took it. It is nil once the activation line,
	// which removes the file itself, has run.
	discard func()
}

// terminalInjection is one shell's integration installation.
type terminalInjection struct {
	phase injectionPhase
	// result is the off-thread shell probe, buffered so a result for a terminal
	// that was reset meanwhile can be dropped without blocking the prober.
	result chan shellProbe
	probe  shellProbe
	probed bool
	// snippet marks a login shell whose host names a snippet to load, so that
	// a shell that cannot load it is reported.
	snippet bool
	// Only the initial shell lookup can yield to typing. An upload may
	// already have created the file its activation line will remove.
	cancelProbe context.CancelFunc

	// token binds the ready marker, the command-start reports and the
	// activation line's echo tag to this shell.
	token string
	// directory is the folder the shell starts in, for a line that is built
	// when it is typed.
	directory string
	marker    []byte
	// echoTag identifies the activation line in the shell's output; it outlives
	// a failed window, because the line may be echoed long after the deadline.
	echoTag []byte
	// lateEcho marks a window reopened by a recognized echo, so its own failure
	// gives up instead of looking for an echo that will not come again.
	lateEcho bool
	// rejectedShell is the family of a shell that rejected the injected script
	// in the hidden window (a nushell or fish started from a POSIX login
	// profile), so the window settles after injectionQuiet instead of waiting out
	// the full injectionTimeout. It is Unknown when nothing was rejected.
	rejectedShell shellkind.Kind
	buf           []byte
	queued        []injectionInput
	// awaitPrompt holds queued input until the integrated prompt's OSC 133 B
	// has been parsed. The prompt that follows the ready marker is redrawn with
	// the shell's own markers; releasing input before it would record the line
	// at the old prompt and lose it when 133 A resets the recorder.
	awaitPrompt bool
	awaitSince  time.Duration

	since      time.Duration // when the shell opened
	lastOutput time.Duration // when it last wrote while this was waiting
	outputSeen bool
	started    time.Duration // when the script was typed
	// promptWaitAt is when this injection first wanted to type but found the
	// shell had not drawn a prompt yet (its cursor line was empty). The
	// activation line must not be written before then, so the wait is bounded:
	// past injectionTimeout the shell runs unintegrated instead.
	promptWaitAt time.Duration

	// subshell tracks a pending re-injection after a command switches
	// to an interactive subshell; subshellActive marks an in-flight re-injection
	// and parentProbe preserves the parent shell's probe in case re-injection fails.
	childDirectory bool // a manual su reports folders until the parent prompt returns
	subshell       subshellInjection
	subshellActive bool
	promptUser     string // SSH login or target account for the in-flight prompt check
	sharedToken    bool   // the parent and a re-injected shell can both report this token
	parentProbe    shellProbe
	manual         bool
	sourcePrompt   string
}

// manualShellSwitchLine returns the command line being submitted on Enter.
// When the user typed the line directly without editing/completion keys, the
// tracked inputGuard prefix is used. When Tab completion, history recall, or
// cursor movement cleared inputGuard.known, read the wrapped logical line from
// the live screen, trimming only trailing grey shell suggestions past the
// cursor, and strip the shell's own known prompt.
func (t *terminal) manualShellSwitchLine() (string, bool) {
	if t.inputGuard.known {
		return t.inputGuard.prefix, true
	}
	sourcePrompt := t.knownPrompt
	if t.injection.childDirectory && t.inputGuard.trackChild {
		sourcePrompt = t.inputGuard.childPrompt
	}
	if sourcePrompt == "" || cmdhistory.PasswordPrompt(sourcePrompt) || t.screen == nil {
		return "", false
	}
	screen := cmdhistory.TermScreen{Term: t.screen}
	if screen.Alt() || screen.Scrolled() {
		return "", false
	}
	x, y := screen.Cursor()
	if x <= 0 {
		return "", false
	}
	const maxRows = 8
	first := y
	for first > 0 && screen.Wrapped(first-1) && y-first < maxRows {
		first--
	}
	last := y
	_, rows := t.screen.Size()
	for last+1 < rows && screen.Wrapped(last) && last-first < maxRows {
		last++
	}
	// If a long PS1 itself soft-wrapped across rows, knownPrompt/childPrompt
	// only holds the row where the prompt ended. Start from the first wrapped
	// row that begins with sourcePrompt.
	start := first
	for row := first; row <= y; row++ {
		if strings.HasPrefix(strings.TrimLeft(screen.Span(row, 0, -1, false), " "), sourcePrompt) {
			start = row
			break
		}
	}
	type cellRef struct {
		row, col int
		cell     term.Cell
	}
	var cells []cellRef
	cursorIdx := 0
	for row := start; row <= last; row++ {
		tr := t.screen.Row(row)
		for col, c := range tr.Cells {
			if row == y && col == x {
				cursorIdx = len(cells)
			}
			cells = append(cells, cellRef{row: row, col: col, cell: c})
		}
		if row == y && x >= len(tr.Cells) {
			cursorIdx = len(cells)
		}
	}
	// Trim trailing blanks and grey shell suggestions, but never past the cursor
	// so genuinely typed text styled dim/grey is preserved.
	end := len(cells)
	for end > cursorIdx && (cells[end-1].cell.R == 0 || cells[end-1].cell.R == ' ' || term.GreySuggestion(cells[end-1].cell)) {
		end--
	}
	var line strings.Builder
	for _, ref := range cells[:end] {
		c := ref.cell
		if c.Attr&term.WideTail != 0 {
			continue
		}
		if c.R == 0 || c.Attr&term.Hidden != 0 {
			line.WriteByte(' ')
		} else {
			line.WriteRune(c.R)
		}
		for _, mark := range t.screen.Row(ref.row).Marks {
			if int(mark.Col) == ref.col && c.Attr&term.Hidden == 0 {
				line.WriteRune(mark.R)
			}
		}
	}
	full := strings.TrimSpace(line.String())
	if !strings.HasPrefix(full, sourcePrompt) {
		return "", false
	}
	rest := strings.TrimSpace(full[len(sourcePrompt):])
	if rest == "" {
		return "", false
	}
	return rest, true
}

// noteManualShellSwitch observes only an accepted Enter on a known user
// input line. Never infer a command from output, history or a password prompt.
// Restrict this to interactive su forms: su -c, su -s and compound lines can
// run a program or ask for input without ever reaching a shell prompt.
func (t *terminal) noteManualShellSwitch(line string) {
	// A directory-only child owns its prompt without reporting command
	// markers, so the parent's command debt is still outstanding when the
	// user switches again. Its own prompt proves the line is a shell command.
	childPrompt := t.injection.childDirectory && t.inputGuard.trackChild
	if !t.integrated || t.folderToken == "" ||
		(!childPrompt && (t.commandActive || t.submittedLines != 0)) ||
		t.injection.probe.kind != shellkind.POSIX || t.screen.Modes().AltScreen {
		return
	}
	sourcePrompt := t.knownPrompt
	if childPrompt {
		sourcePrompt = t.inputGuard.childPrompt
	}
	line = strings.TrimSpace(line)
	sw, ok := parseManualShellSwitch(line)
	if !ok || !loginShellUser.MatchString(sw.targetUser) {
		return
	}
	t.injection.subshell = subshellInjection{
		manual: true, pending: true, targetUser: sw.targetUser,
		preserveEnvShell: sw.preserveEnvShell,
		parentShellPath:  t.injection.probe.path,
		activeLine:       line,
		beforePrompt:     sourcePrompt, sourcePrompt: sourcePrompt, armedAt: t.recordingNow(),
		// A directory-only child sends no 133 C for its commands: the
		// prompt that owned this line is the proof Enter ran it.
		started:   childPrompt,
		fromChild: childPrompt,
	}
}

// parseManualShellSwitch matches only simple, single interactive su/sudo
// commands typed directly at a shell prompt. Compound lines, redirections,
// substitutions, and commands with extra program arguments are rejected so
// Motty never arms a child-directory hook for a non-interactive command.
func parseManualShellSwitch(line string) (interactiveShellSwitch, bool) {
	if line == "" || strings.ContainsAny(line, ";&|<>`$()\\\"'\n\r") {
		return interactiveShellSwitch{}, false
	}
	args := strings.Fields(line)
	for len(args) > 0 && args[0] == "command" {
		args = args[1:]
	}
	if len(args) == 0 {
		return interactiveShellSwitch{}, false
	}
	switch args[0] {
	case "su":
		return parseManualSuSwitch(args[1:])
	case "sudo":
		return parseManualSudoSwitch(args[1:])
	default:
		return interactiveShellSwitch{}, false
	}
}

// Interactive su forms: su, su user, su -, su - user, su -l [user],
// su --login [user]. A plain su keeps the environment but still reaches a
// shell prompt, so it needs the same directory hook. Forms with other options
// can run a program (`su -c`) or change the shell (`su -s`).
func parseManualSuSwitch(args []string) (interactiveShellSwitch, bool) {
	if len(args) > 2 {
		return interactiveShellSwitch{}, false
	}
	user := "root"
	switch {
	case len(args) == 0:
	case len(args) == 1 && !strings.HasPrefix(args[0], "-"):
		user = args[0] // su user
	case len(args) == 1:
		if args[0] != "-" && args[0] != "-l" && args[0] != "--login" {
			return interactiveShellSwitch{}, false
		}
	case len(args) == 2:
		if args[0] != "-" && args[0] != "-l" && args[0] != "--login" {
			return interactiveShellSwitch{}, false
		}
		user = args[1]
	}
	return interactiveShellSwitch{targetUser: user}, true
}

// Interactive sudo forms: sudo -i/--login, sudo -s/--shell, or sudo su [...]
// with safe options only (e.g. -u/--user, -E, -H, -n, -k, -P, -S).
// Commands that follow -i/-s (e.g. "sudo -i ls") or unknown flags are rejected.
func parseManualSudoSwitch(args []string) (interactiveShellSwitch, bool) {
	sw := interactiveShellSwitch{targetUser: "root"}
	interactive := false
	loginFlag := false
	shellFlag := false
	takesUser := false
	for i, arg := range args {
		if takesUser {
			sw.targetUser = arg
			takesUser = false
			continue
		}
		if arg == "--" {
			if takesUser || !interactive || i+1 < len(args) {
				return interactiveShellSwitch{}, false
			}
			sw.preserveEnvShell = shellFlag && !loginFlag
			return sw, true
		}
		if strings.HasPrefix(arg, "--") {
			switch {
			case arg == "--login":
				interactive = true
				loginFlag = true
			case arg == "--shell":
				interactive = true
				shellFlag = true
			case arg == "--user":
				takesUser = true
			case strings.HasPrefix(arg, "--user="):
				sw.targetUser = strings.TrimPrefix(arg, "--user=")
			case arg == "--preserve-env" || (strings.HasPrefix(arg, "--preserve-env=") && len(arg) > len("--preserve-env=")) ||
				arg == "--set-home" || arg == "--non-interactive" ||
				arg == "--reset-timestamp" || arg == "--remove-timestamp" ||
				arg == "--preserve-groups" || arg == "--stdin":
			default:
				return interactiveShellSwitch{}, false
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags := arg[1:]
			for at, flag := range flags {
				switch flag {
				case 'i':
					interactive = true
					loginFlag = true
				case 's':
					interactive = true
					shellFlag = true
				case 'E', 'H', 'n', 'k', 'K', 'P', 'S':
				case 'u':
					if at < len(flags)-1 {
						sw.targetUser = flags[at+1:]
					} else {
						takesUser = true
					}
					at = len(flags)
				default:
					return interactiveShellSwitch{}, false
				}
				if at >= len(flags) {
					break
				}
			}
			continue
		}
		if interactive {
			return interactiveShellSwitch{}, false
		}
		if arg == "su" {
			return parseManualSuSwitch(args[i+1:])
		}
		return interactiveShellSwitch{}, false
	}
	if takesUser || !interactive {
		return interactiveShellSwitch{}, false
	}
	sw.preserveEnvShell = shellFlag && !loginFlag
	return sw, true
}

var loginShellUser = regexp.MustCompile(`^[a-zA-Z0-9_.][a-zA-Z0-9_.-]{0,63}$`)

func canSubshellReinject(targetUser, hostUser string) bool {
	if targetUser == "" || targetUser == "root" {
		return true
	}
	return hostUser != "" && targetUser == hostUser
}

// armSubshellInjection schedules a follow-up shell integration injection once
// an interactive subshell launched by a host login command settles at its
// prompt. Window thread.
func (state *State) armSubshellInjection(session *Session, sw interactiveShellSwitch, line, beforePrompt string) {
	if session == nil || session.term == nil || session.isLocal() || session.host.bootTerminal() {
		return
	}
	t := session.term
	if t.folderToken == "" || (!t.integrated && !t.folderIntegrationSeen) {
		return
	}
	if !canSubshellReinject(sw.targetUser, session.host.User) {
		return
	}
	if _, ok := session.conn.(subshellIntegrationProber); !ok {
		return
	}
	if t.injection.probe.kind != shellkind.POSIX && t.injection.probe.kind != shellkind.Unknown {
		return
	}
	t.injection.subshell = subshellInjection{
		pending:          true,
		targetUser:       sw.targetUser,
		explicitShell:    sw.explicitShell,
		preserveEnvShell: sw.preserveEnvShell,
		parentShellPath:  t.injection.probe.path,
		activeLine:       line,
		beforePrompt:     beforePrompt,
		armedAt:          state.now(),
	}
}

// uploadTimeout bounds an upload nobody waits for any more, so that one that
// finishes late can still be removed.
const uploadTimeout = 30 * time.Second

// uploadIntegration runs upload and adds the line it returns to probe. ctx bounds
// the wait, not the upload: canceling the upload would lose the name of a file the
// server may already have.
func (probe *shellProbe) uploadIntegration(ctx context.Context, conn Connection, upload func(context.Context) (string, error)) (string, error) {
	done := make(chan shellProbe, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), uploadTimeout)
		defer cancel()
		line, err := upload(ctx)
		result := shellProbe{line: line, err: err}
		if err == nil {
			result.discard = func() {
				command := sshconn.IntegrationCleanup(line)
				if command == "" {
					return
				}
				ctx, cancel := context.WithTimeout(context.Background(), uploadTimeout)
				defer cancel()
				_, _ = conn.RunCommand(ctx, command, 4096)
			}
		}
		done <- result
	}()
	select {
	case result := <-done:
		probe.discard = result.discard
		return result.line, result.err
	case <-ctx.Done():
		discardUpload(done)
		return "", ctx.Err()
	}
}

// discardUpload removes the upload a pending result turns out to hold.
func discardUpload(result <-chan shellProbe) {
	go func() {
		if probe := <-result; probe.discard != nil {
			probe.discard()
		}
	}()
}

// abandonUpload removes an integration file whose activation line will not run,
// also when its upload has yet to finish.
func (injection *terminalInjection) abandonUpload() {
	if injection.result != nil {
		discardUpload(injection.result)
		injection.result = nil
	}
	if injection.probe.discard != nil {
		go injection.probe.discard()
		injection.probe.discard = nil
	}
}

func (state *State) startSubshellInjection(session *Session, sub subshellInjection) {
	t := session.term
	if t == nil || t.shell == nil || t.ended || t.folderToken == "" {
		return
	}
	prober, ok := session.conn.(subshellIntegrationProber)
	if !ok {
		return
	}
	token, conn := t.folderToken, session.conn
	t.injection.abandonUpload()
	parentProbe := t.injection.probe
	result := make(chan shellProbe, 1)
	// Preserve lastOutput/outputSeen so once probe + upload finish,
	// beginInjection runs immediately without an extra injectionQuiet wait.
	t.injection = terminalInjection{
		phase:          injectionWaiting,
		result:         result,
		token:          token,
		since:          state.now(),
		lastOutput:     sub.lastOutput,
		outputSeen:     true,
		subshellActive: true,
		promptUser:     sub.targetUser,
		sharedToken:    t.injection.sharedToken,
		parentProbe:    parentProbe,
		childDirectory: sub.fromChild,
		manual:         sub.manual,
		sourcePrompt:   sub.sourcePrompt,
	}
	script, _ := state.loginSnippet(session.host)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		shellPath := sub.explicitShell
		if shellPath == "" && sub.preserveEnvShell && sub.parentShellPath != "" {
			shellPath = sub.parentShellPath
		}
		if shellPath == "" {
			shellPath = prober.ProbeUserShell(ctx, sub.targetUser)
		}
		probe := shellProbe{path: shellPath, kind: shellkind.POSIX}
		if sub.manual {
			if strings.HasSuffix(shellPath, "/bash") || strings.HasSuffix(shellPath, "/zsh") {
				probe.line = sshconn.SubshellDirectoryIntegration(token)
				probe.directoryOnly = true
			}
		} else if shellPath != "" {
			probe.line, probe.err = probe.uploadIntegration(ctx, conn, func(ctx context.Context) (string, error) {
				return prober.UploadIntegration(ctx, shellPath, token, "", script)
			})
		}
		result <- probe
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}()
}

// holding reports whether input must wait for the injection to settle.
func (injection *terminalInjection) holding() bool {
	return injection.phase == injectionWaiting || injection.phase == injectionSuppressing || injection.awaitPrompt
}

func (injection *terminalInjection) typingBehindProbe() bool {
	if injection.cancelProbe == nil || !injection.outputSeen {
		return false
	}
	return slices.ContainsFunc(injection.queued, func(input injectionInput) bool { return input.typing })
}

// wakeTypingBehindProbe asks the window for a frame when typing was just queued
// behind the stalled initial probe. A held key changes nothing on screen, so
// without this wake requestInjectionFrames would not run and the quiet
// deadline would wait for an unrelated repaint, such as a cursor blink that a
// steady cursor or Reduce Motion disables.
func (state *State) wakeTypingBehindProbe(session *Session) {
	if session.term == nil || !session.term.injection.typingBehindProbe() {
		return
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// injectionInputKind names how a queued input is delivered when released.
type injectionInputKind uint8

const (
	injectionInputBytes injectionInputKind = iota
	injectionInputLogical
	injectionInputAssistant
	injectionInputSecret
)

// injectionInput is one queued write. Logical input carries its key event so
// its recording and completion bookkeeping runs when the bytes actually reach
// the shell, against the prompt the shell is at then.
type injectionInput struct {
	kind               injectionInputKind
	bytes              []byte
	logical            []byte
	typing, unknown    bool
	draft              bool // submitted as one command by the command input field
	encoded            bool // bytes already have the encoding required by the shell
	verbatim           bool // exact wire bytes: the host Enter line ending does not apply
	oneShot            bool // this is an immediate explicit snippet submission
	explicitSend       bool // the snippet form's own send: reviewed even without a finding
	broadcastPaste     bool // inherited queue's own disabled-safety write
	safetyDraftOwner   func(draft string, known, start bool)
	safetyAuditedDraft string
	safetyAuditedKnown bool
	safetyDraft        string
	safetyDraftKnown   bool
	safetyUnknown      bool
	approved           bool
	approvalToken      uint64
}

func (input injectionInput) withBroadcastPaste() injectionInput {
	if !input.approved {
		input.broadcastPaste = true
	}
	return input
}

func (t *terminal) withSafetyCapture(p []byte, unknown bool) {
	t.safetyCapture = append(t.safetyCapture[:0], p...)
	t.safetyUnknown = unknown
}

func (input injectionInput) equal(other injectionInput) bool {
	return input.kind == other.kind && input.typing == other.typing && input.unknown == other.unknown && input.encoded == other.encoded && input.verbatim == other.verbatim && input.oneShot == other.oneShot && input.broadcastPaste == other.broadcastPaste && bytes.Equal(input.bytes, other.bytes) && bytes.Equal(input.logical, other.logical)
}

func (t *terminal) shellWriteEligible(input injectionInput) bool {
	return t.shell != nil && input.typing && !input.unknown && (!input.verbatim || input.literalReturn()) && len(input.logical) > 0 && !t.ended && !t.transferHoldsInput && !t.injection.holding() && !t.loginPassword.open
}

// Modified Enter and legacy Ctrl+J/M may be sent verbatim, but a literal
// CR/LF still submits the current shell editor buffer.
func (input injectionInput) literalReturn() bool {
	return (input.encoded || bytes.Equal(input.bytes, input.logical)) && (bytes.Equal(input.logical, []byte("\r")) || bytes.Equal(input.logical, []byte("\n")) || bytes.Equal(input.logical, []byte("\r\n")))
}

func (input injectionInput) returnPayload() bool {
	return bytes.Equal(input.logical, []byte("\r")) || bytes.Equal(input.logical, []byte("\n")) || bytes.Equal(input.logical, []byte("\r\n"))
}

// routeShellInput is the ordinary keyboard entry to the shell. It calls
// the owning window's classifier synchronously, before history, completion,
// input prediction or network I/O, and returns whether the original event
// should go into the existing delivery path.
func routeShellInput(t *terminal, input injectionInput) bool {
	if input.approved && (t == nil || !t.shellWriteEligible(input)) {
		return false
	}
	if t == nil || !t.shellWriteEligible(input) {
		return true
	}
	if t.safety == nil {
		return !input.approved
	}
	if input.approved {
		return t.consumeApproval(input)
	}
	accepted := t.safety(t, input)
	if !accepted {
		return false
	}
	if t.shellInputCapture != nil {
		t.shellInputCapture = append(t.shellInputCapture, input)
	}
	return true
}

func (t *terminal) consumeApproval(input injectionInput) bool {
	if t.approvalToken == 0 || input.approvalToken != t.approvalToken {
		return false
	}
	t.approvalToken = 0
	if input.unknown || input.verbatim && !input.literalReturn() || !input.typing || !bytes.Equal(input.bytes, t.approvalBytes) {
		return false
	}
	t.approvalBytes = nil
	return true
}

// SubmitSnippet uses this only for the explicit 'send one line once' form,
// not when the snippet merely inserts an editable draft. The snippet is
// tested on the literal line before adding the requested Enter.
func (t *terminal) submitSnippet(p []byte) bool {
	return t.submitSnippetKind(p, true)
}

// submitQueuedPaste sends a paste queue's approved row: reviewed when the
// queue opened, so the explicit-send review does not ask again.
func (t *terminal) submitQueuedPaste(p []byte) bool {
	return t.submitSnippetKind(p, false)
}

func (t *terminal) submitSnippetKind(p []byte, explicit bool) bool {
	if t.transferHoldsInput || len(p) == 0 {
		return false
	}
	if _, submits := safetySubmission(string(p)); submits && t.loginPassword.open {
		return false
	}
	return t.deliverLogicalInput(injectionInput{bytes: p, logical: p, typing: true, oneShot: explicit, explicitSend: explicit}, true)
}

// queue keeps text input in order until the shell can take it.
func (injection *terminalInjection) queue(p []byte) {
	injection.queueBytes(p, false)
}

// queueVerbatim keeps exact wire bytes in order until the shell can take them.
func (injection *terminalInjection) queueVerbatim(p []byte) {
	injection.queueBytes(p, true)
}

func (injection *terminalInjection) queueBytes(p []byte, verbatim bool) {
	injection.queued = append(injection.queued, injectionInput{
		kind:     injectionInputBytes,
		bytes:    append([]byte(nil), p...),
		verbatim: verbatim,
	})
}

// queueLogical keeps a key event's wire and logical bytes for replay.
func (injection *terminalInjection) queueLogical(input injectionInput) {
	input.kind = injectionInputLogical
	input.bytes = bytes.Clone(input.bytes)
	input.logical = bytes.Clone(input.logical)
	injection.queued = append(injection.queued, input)
}

func (injection *terminalInjection) queueAssistant(p []byte) {
	injection.queued = append(injection.queued, injectionInput{
		kind:  injectionInputAssistant,
		bytes: append([]byte(nil), p...),
	})
}

func (injection *terminalInjection) queueSecret(p []byte) {
	injection.queued = append(injection.queued, injectionInput{
		kind:  injectionInputSecret,
		bytes: append([]byte(nil), p...),
	})
}

// startInjection probes the shell that just opened and prepares to install its
// integration. Window thread.
func (state *State) startInjection(session *Session, shell Shell) {
	t := session.term
	if t == nil || !t.integrated || session.isLocal() || session.host.bootTerminal() {
		return
	}
	prober, ok := session.conn.(interface {
		ProbeShellResult(context.Context) (string, shellkind.Kind, error)
		UploadIntegration(context.Context, string, string, string, string) (string, error)
		PtyShellIntegration(string, string) (string, bool)
	})
	if !ok {
		return
	}
	if _, ok := shell.(shellKinder); !ok {
		return
	}
	// A network device's CLI, which the vendor's server names before the shell
	// starts, has no shell to integrate.
	if k, ok := shell.(shellKinder); ok && k.Kind() == shellkind.Console {
		t.integrated = false
		return
	}
	token, directory, conn := t.folderToken, session.startDirectory, session.conn
	script, problem := state.loginSnippet(session.host)
	if problem != "" {
		state.showActionWarning(state.messages.Tools.LoginSnippetField, problem)
	}
	result := make(chan shellProbe, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	probeCtx, cancelProbe := context.WithCancel(ctx)
	t.injection = terminalInjection{
		phase: injectionWaiting, result: result, cancelProbe: cancelProbe,
		token: token, directory: directory, since: state.now(), snippet: script != "",
		promptUser: session.endpoint.User,
	}
	go func() {
		defer cancel()
		path, kind, probeErr := prober.ProbeShellResult(probeCtx)
		cancelProbe()
		probe := shellProbe{path: path, kind: kind}
		probe.line, probe.err = activationLine(kind, path, token, directory, -1, func() (string, error) {
			return probe.uploadIntegration(ctx, conn, func(ctx context.Context) (string, error) {
				return prober.UploadIntegration(ctx, path, token, directory, script)
			})
		})
		// The uploaded integration needs a command session. A bastion that permits
		// only the interactive shell refuses it (or the host is kept to that
		// session), so the folder hook is typed into the pty instead, which needs
		// no second channel. A shell the probe reached but the upload does not
		// cover (anything but Bash/Zsh) is left unintegrated: its own syntax is
		// not what the pty line installs.
		if probe.line == "" {
			fallback := probeErr != nil ||
				(probe.err != nil && !errors.Is(probe.err, sshconn.ErrIntegrationUnsupported))
			if fallback {
				if line, ok := prober.PtyShellIntegration(token, directory); ok {
					probe = shellProbe{kind: shellkind.POSIX, line: line, directoryOnly: true}
				}
			}
		}
		result <- probe
		if state.options.Invalidate != nil {
			state.options.Invalidate()
		}
	}()
}

// activationLine is the line that installs integration in a shell of this kind.
// A PowerShell takes the whole script in the line itself, since a script file
// would be subject to the host's execution policy; a Bash or Zsh reads a file
// that upload writes to the server. Neither is available for any other shell,
// which runs on without integration.
func activationLine(kind shellkind.Kind, path, token, directory string, row int, upload func() (string, error)) (string, error) {
	switch {
	case kind == shellkind.PowerShell:
		return sshconn.PowerShellActivation(token, directory, row), nil
	case (kind == shellkind.POSIX || kind == shellkind.Unknown) && path != "":
		return upload()
	}
	return "", nil
}

// advanceInjection moves one shell's injection forward on a Wake. Window thread.
func (state *State) advanceInjection(session *Session, now time.Duration) {
	t := session.term
	if t == nil {
		return
	}
	injection := &t.injection
	if injection.result != nil {
		select {
		case probe := <-injection.result:
			injection.result = nil
			injection.cancelProbe = nil
			injection.probe, injection.probed = probe, true
			if injection.snippet && probe.discard == nil {
				state.showActionWarning(state.messages.Tools.LoginSnippetField, state.messages.Tools.LoginSnippetNotLoaded)
			}
		default:
		}
	}
	switch injection.phase {
	case injectionWaiting:
		// The parent may have returned while the SSH probe was in flight.
		// Its own prompt must never receive the child's activation line.
		if injection.subshellActive && t.promptStarted {
			state.failInjection(session)
			return
		}
		if !injection.probed {
			// A split can have a responsive pty while its separate exec
			// request stalls. Once startup output has settled, let typing
			// take the usual probe failure path, including the pty hook
			// where safe.
			if injection.typingBehindProbe() && now-injection.lastOutput >= injectionQuiet {
				injection.cancelProbe()
				injection.cancelProbe = nil
				// The lookup may already have finished and started an upload.
				// A startup question rules out activation even if that upload
				// succeeds. A bare ">" still needs the POSIX probe result.
				row := t.screen.RowText(t.screen.Cursor().Y)
				if strings.TrimSpace(row) != ">" && shellAwaitsAnswer(row) {
					state.failInjection(session)
				}
			}
			return
		}
		if injection.outputSeen && !injection.manual {
			if now-injection.lastOutput < injectionQuiet {
				return
			}
		} else if !injection.outputSeen && now-injection.since < injectionGrace {
			return
		}
		row := t.screen.RowText(t.screen.Cursor().Y)
		if strings.TrimSpace(row) == "" {
			// The shell's output ends on a fresh line: it has not drawn a prompt
			// yet, so it is still starting up. Writing the activation line now
			// would only leave it in the pty's input buffer as typeahead, for
			// whatever reads next to consume — a startup update prompt takes it
			// as its answer — and the first prompt would be lost. Wait for the
			// shell to draw its prompt; new output wakes the pump, so only the
			// overall deadline needs a frame.
			if injection.promptWaitAt == 0 {
				injection.promptWaitAt = now
			}
			if now-injection.promptWaitAt >= injectionTimeout {
				state.failInjection(session)
			}
			return
		}
		if shellAwaitsAnswer(row) && !isPOSIXBareGTPrompt(t.screen, row, injection.probe) {
			// The shell is waiting for the user to answer something it printed —
			// a startup question such as oh-my-zsh's update prompt, a secret
			// prompt, or a REPL. The activation line would be read as that answer
			// and the question erased. Leave the shell to the user and run
			// unintegrated (ADR 0025's fail-open).
			state.failInjection(session)
			return
		}
		state.beginInjection(session)
	case injectionSuppressing:
		if injection.rejectedShell != shellkind.Unknown && now-injection.lastOutput >= injectionQuiet {
			injection.echoTag = nil
			injection.lateEcho = false
			state.failInjection(session)
			return
		}
		if now-injection.started >= injectionTimeout {
			state.failInjection(session)
		}
	default:
		if injection.awaitPrompt && now-injection.awaitSince >= injectionTimeout {
			// A shell that printed the ready marker never reported the prompt
			// that follows it. Release the queued input rather than hold typing
			// forever; the shell at least runs without completion for that line.
			t.flushInjectionInput()
			state.flushPendingExec(t)
		}
		if injection.subshell.pending {
			sub := injection.subshell
			if t.shell == nil || t.ended || t.screen.Modes().AltScreen || now-sub.armedAt >= subshellInjectionTimeout {
				injection.subshell = subshellInjection{}
				return
			}
			if sub.manual {
				if !session.hasServer() || session.containerCommand != "" || t.screen.KeyboardFlags() != 0 {
					injection.subshell = subshellInjection{}
					return
				}
				// A manual switch is started as soon as output proves a new
				// empty prompt, not after a timer that typing can race.
				if !sub.started || !sub.outputSeen || now-sub.lastOutput < injectionQuiet {
					return
				}
				if !sub.atTargetPrompt(t.screen) {
					return
				}
			}
			if sub.outputSeen && now-sub.lastOutput >= injectionQuiet {
				rowText := strings.TrimSpace(t.screen.RowText(t.screen.Cursor().Y))
				if rowText != "" && !cmdhistory.PasswordPrompt(rowText) && !isEchoOfLoginLine(rowText, sub.activeLine, sub.beforePrompt) {
					injection.subshell = subshellInjection{}
					state.startSubshellInjection(session, sub)
				}
			}
		}
	}
}

// beginInjection types the script into the running shell. Window thread.
func (state *State) beginInjection(session *Session) {
	t := session.term
	injection := &t.injection
	if injection.probe.directoryOnly {
		if session.host.System == sshconn.SystemWindows {
			state.failInjection(session)
			return
		}
		if kind, ok := screenShowsNonPOSIXShell(t.screen); ok {
			if !injection.subshellActive && kind != shellkind.Unknown {
				if setter, ok := t.shell.(interface{ SetKind(shellkind.Kind) }); ok {
					setter.SetKind(kind)
				}
			}
			state.failInjection(session)
			return
		}
		// Nothing but the screen says what the pty holds: no command session
		// reached this host, and a server that names a standard implementation
		// can still open on an appliance's menu. The line is typed only into a
		// shell's own prompt; anything else a login shows (a bastion's asset
		// list, its help text) is left to the user, unintegrated.
		if injection.manual {
			sub := subshellInjection{manual: true, started: true, targetUser: injection.promptUser, sourcePrompt: injection.sourcePrompt}
			if !sub.atTargetPrompt(t.screen) {
				state.failInjection(session)
				return
			}
		} else if !screenShowsPOSIXPrompt(t.screen, injection.promptUser) {
			state.failInjection(session)
			return
		}
	}
	if !injection.subshellActive {
		if setter, ok := t.shell.(interface{ SetKind(shellkind.Kind) }); ok && injection.probe.kind != shellkind.Unknown {
			setter.SetKind(injection.probe.kind)
		}
	}
	if injection.probe.line == "" || injection.probe.err != nil || t.shell == nil {
		state.failInjection(session)
		return
	}
	// A full-screen program owns the terminal (a multiplexer the login files
	// start, say): the line would be typed into that program, not the shell,
	// and its ready marker would never come back through it. Run unintegrated,
	// as for any shell that cannot be reached, instead of holding input for the
	// whole window.
	if t.screen.Modes().AltScreen {
		state.failInjection(session)
		return
	}
	// Login profiles that start Nushell interactively (such as "exec nu" in
	// .bashrc or .zshrc) leave the non-interactive SSH probe seeing POSIX.
	if (injection.probe.kind == shellkind.POSIX || injection.probe.kind == shellkind.Unknown) && screenShowsNushell(t.screen) {
		if !injection.subshellActive {
			if setter, ok := t.shell.(interface{ SetKind(shellkind.Kind) }); ok {
				setter.SetKind(shellkind.Nushell)
			}
		}
		state.failInjection(session)
		return
	}
	if injection.probe.kind == shellkind.PowerShell {
		// The line is built now, not when the shell was probed: it names the
		// screen row the prompt is on, which the startup output has moved.
		injection.probe.line = sshconn.PowerShellActivation(injection.token, injection.directory, t.screen.Cursor().Y)
	}
	// Typed directly: this is not the user's input and must not be recorded,
	// predicted or queued behind itself. The activation line is short enough
	// for the pty's canonical input buffer.
	if !t.shell.Write([]byte(injection.probe.line)) {
		// Nothing was queued, so no late activation can need the upload.
		state.failInjection(session)
		return
	}
	injection.marker = sshconn.IntegrationReadyMarker(injection.token)
	injection.echoTag = sshconn.IntegrationEchoTag(injection.token)
	injection.phase = injectionSuppressing
	injection.started = state.now()
	injection.rejectedShell = shellkind.Unknown
	injection.buf = injection.buf[:0]
	if injection.subshellActive {
		// Even a late activation can leave two shells using the same token.
		injection.sharedToken = true
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// applyInjection hides the shell's output until the ready marker arrives and
// returns what follows it. Window thread.
func (state *State) applyInjection(session *Session, data []byte) (rest []byte, applied bool) {
	t := session.term
	injection := &t.injection
	injection.buf = append(injection.buf, data...)
	if injection.rejectedShell != shellkind.Unknown && len(data) > 0 {
		injection.lastOutput = state.now()
	}
	if index := bytes.Index(injection.buf, injection.marker); index >= 0 {
		// Bash reports command-start support while the activation output is
		// still hidden. Retain that capability so the first prompt can own input.
		commandStart := sshconn.IntegrationCommandStartMarker(injection.token)
		if bytes.Contains(injection.buf[:index], commandStart) {
			t.commandReporting = true
		}
		rest = append([]byte(nil), injection.buf[index+len(injection.marker):]...)
		if injection.probe.kind == shellkind.PowerShell {
			// The console behind the pty draws the next prompt relative to
			// where it believes the cursor is: the start of the prompt's row,
			// since the script put it there. The screen never saw the line's
			// echo, so its own cursor is still at the end of the old prompt.
			// Moving it to that start and clearing the row makes the two agree.
			rest = append([]byte("\r\x1b[2K"), rest...)
		}
		injection.buf = injection.buf[:0]
		injection.phase = injectionDone
		injection.probe.discard = nil // the line removed the file
		// The echo arrived, however late: the shell is integrated after all.
		injection.echoTag = nil
		injection.lateEcho = false
		injection.rejectedShell = shellkind.Unknown
		if injection.subshellActive && injection.probe.directoryOnly {
			// The parent still owns prompt and command markers. Keep waiting
			// for its return; the child emits only token-bound directory reports.
			injection.childDirectory = true
			injection.subshellActive = false
			injection.probe, injection.parentProbe = injection.parentProbe, shellProbe{}
			injection.awaitPrompt = true
			injection.awaitSince = state.now()
			return rest, true
		}
		if injection.subshellActive {
			t.screen.ForgetRunningCommand()
			// A password line entered for sudo/su increments submittedLines
			// without producing a parent OSC 133;C. The newly integrated shell
			// is about to draw a fresh prompt, so clear stale submission debt
			// before releasing any queued user input.
			t.submittedLines = 0
			t.promptDirty = false
			injection.subshellActive = false
			injection.parentProbe = shellProbe{}
		}
		// The pty-only fallback hook does not report prompts, so a shell it
		// installed into must not be taken as prompt-reporting: consumers such
		// as the login command and the assistant would otherwise wait for an
		// announcement that never comes. Folder following still works from its
		// OSC 7 reports, which do not depend on this flag.
		t.integrated = !injection.probe.directoryOnly
		// The hidden echo ended the first prompt line, and the shell's next
		// prompt clears and redraws that line itself (the first-prompt prefix
		// the integration installs). Erasing here would paint a frame with the
		// line empty when the redrawn prompt arrives in a later write.
		//
		// A prompt-reporting shell is about to redraw that prompt with its OSC
		// 133 markers. Hold queued input until 133 B has been parsed, so the
		// line is recorded at the integrated prompt instead of the old one, where
		// the redraw's 133 A would reset it.
		if t.integrated {
			injection.awaitPrompt = true
			injection.awaitSince = state.now()
		} else {
			t.flushInjectionInput()
		}
		return rest, true
	}
	if injection.probe.kind != shellkind.PowerShell && injection.rejectedShell == shellkind.Unknown {
		if kind, ok := outputShowsUnsupportedShellError(injection.buf); ok {
			injection.rejectedShell = kind
			injection.lastOutput = state.now()
			if setter, ok := t.shell.(interface{ SetKind(shellkind.Kind) }); ok {
				setter.SetKind(kind)
			}
		}
	}
	if len(injection.buf) > injectionBufferLimit {
		state.failInjection(session)
	}
	return nil, false
}

func screenShowsNushell(screen *term.Terminal) bool {
	if screen == nil {
		return false
	}
	return bytes.Contains(screen.AppendRetainedText(nil), []byte("Welcome to Nushell"))
}

var (
	bareGTREPLBanners = [][]byte{
		[]byte("Welcome to Node.js"),
		[]byte("exit using ctrl+d"),
		[]byte("Lua "),
	}
	bareGTShellHeader = regexp.MustCompile(`^(?:~(?:/|\s|$)|/(?:[^\s]|$)|[\w.-]+@[\w.-]+|\[[^\]]*[\s@/~][^\]]*\])`)
)

// isPOSIXBareGTPrompt allows a bare ">" command prompt from a two-line ASCII
// shell theme (such as Powerlevel10k lean, issue #4046) to receive the uploaded
// POSIX integration. cmdhistory.ProgramPrompt stays conservative for completion
// and history callers because bash PS2 and several REPLs use ">" too; initial
// login injection only proceeds when the probe confirmed a POSIX shell, no
// common REPL banner is on screen, and the row right above looks like a shell
// prompt header rather than a startup question or bare REPL prompt.
func isPOSIXBareGTPrompt(screen *term.Terminal, row string, probe shellProbe) bool {
	if screen == nil || probe.kind != shellkind.POSIX || probe.directoryOnly || strings.TrimSpace(row) != ">" {
		return false
	}
	retained := screen.AppendRetainedText(nil)
	for _, banner := range bareGTREPLBanners {
		if bytes.Contains(retained, banner) {
			return false
		}
	}
	cursor := screen.Cursor()
	if cursor.Y == 0 {
		return false
	}
	prev, _, ok := screen.LogicalLineText(cursor.Y-1, 4096)
	if !ok {
		return false
	}
	prev = strings.TrimSpace(prev)
	if prev == "" || shellAwaitsAnswer(prev) {
		return false
	}
	return bareGTShellHeader.MatchString(prev)
}

// awaitsReplyPrompt matches a yes/no question a program ends its line with,
// such as a startup tool's "[Y/n]" or "[y/N]".
var awaitsReplyPrompt = regexp.MustCompile(`(?i)\[(?:y/n|n/y|yes/no)\]|\((?:y/n|n/y|yes/no)\)`)

// shellAwaitsAnswer reports whether the cursor line is a prompt that is waiting
// for the user to type an answer, rather than the shell's own command prompt: a
// startup question (oh-my-zsh's "[Oh My Zsh] Would you like to check for
// updates? [Y/n]: ", an installer's "...? "), a secret prompt, or a line-editing
// program's prompt. The integration must never type its activation line into one
// of these: the shell reads it as the answer, and the question — which the user
// had to answer — is erased from the screen. A shell command prompt leaves its
// last character as `$`, `#`, `%`, `>` or a theme symbol, never a bare `:`/`?`,
// so the question shapes below do not catch it.
func shellAwaitsAnswer(row string) bool {
	line := strings.TrimSpace(row)
	if line == "" {
		return false
	}
	if menuPrompt.MatchString(line) || assetPrompt.MatchString(line) ||
		cmdhistory.ProgramPrompt(line) || awaitsReplyPrompt.MatchString(line) {
		return true
	}
	if strings.HasSuffix(line, ":") || strings.HasSuffix(line, "?") ||
		strings.HasSuffix(line, "：") || strings.HasSuffix(line, "？") {
		return true
	}
	return false
}

var (
	windowsPowerShellPrompt = regexp.MustCompile(`(?i)^PS [A-Za-z]:\\.*>$`)
	windowsCmdPrompt        = regexp.MustCompile(`^[A-Za-z]:\\[^>]*>$`)
)

// screenShowsNonPOSIXShell guards the pty-only directory hook when the remote
// banner did not identify the target OS or shell: if the quiet screen already
// shows a Windows PowerShell/cmd prompt, Bash/Zsh syntax must not be typed into
// it.
func screenShowsNonPOSIXShell(screen *term.Terminal) (shellkind.Kind, bool) {
	if screen == nil {
		return shellkind.Unknown, false
	}
	row := strings.TrimSpace(screen.RowText(screen.Cursor().Y))
	switch {
	case windowsPowerShellPrompt.MatchString(row):
		return shellkind.PowerShell, true
	case windowsCmdPrompt.MatchString(row):
		return shellkind.Cmd, true
	case strings.HasSuffix(row, ">") && bytes.Contains(screen.AppendRetainedText(nil), []byte("Windows PowerShell")):
		return shellkind.PowerShell, true
	}
	return shellkind.Unknown, false
}

// posixShellPrompt matches the command prompt of a POSIX login shell: the
// default PS1 of sh, Bash and Zsh (bare, "bash-5.1$", "host%"), a user and host
// with or without a working directory ("user@host:~", "[root@uos ~]",
// "user@host ~"), and a working directory on its own ("~", "/var/log"). Each
// ends in `$`, `#` or `%`. A theme symbol is not matched: it is no evidence of
// the shell family the hook is written for. A `>` is not either, nor a
// bracketed name alone, because an appliance's menu line has whatever shape
// its vendor chose ("[usmshell]$", "Opt>"), as has an asset's row or a sentence
// of its help text.
var posixShellPrompt = regexp.MustCompile(`^\s*(?:(?:` + strings.Join([]string{
	`\[[^\[\]\n]*[\s@/~][^\[\]\n]*\]\s*`,            // [user@host ~], [root@uos ~] #
	`(?:(?:[\w.-]+@)?[\w.-]+:)?(?:~|\$|/)[^\s]*\s*`, // user@host:~/dir, host:~#, ~/dir, /var/log
	`[\w.-]+@[\w.-]+\s+[^\s]+\s*`,                   // user@host ~ $
	`(?:bash|sh|zsh|dash|ksh|ash)(?:-[\d.]+)?`,      // bash-5.1$
	``, // bare $ # %
}, "|") + `)[$#%]|[\w.-]+%)\s*$`) // the second alternative: Zsh's %m%#, a host and %

var shellPromptUser = regexp.MustCompile(`^\[?([\w.-]+)@[\w.-]+[:\s\]]`)

func manualSuTargetPrompt(screen *term.Terminal, target string) bool {
	if screen == nil || target == "" {
		return false
	}
	before, full, ok := screen.LiveCursorRow()
	if !ok || strings.TrimSpace(before) == "" || strings.TrimSpace(full) != strings.TrimSpace(before) ||
		cmdhistory.PasswordPrompt(full) || cmdhistory.ProgramPrompt(full) {
		return false
	}
	return screenShowsPOSIXPrompt(screen, target)
}

func (sub *subshellInjection) atTargetPrompt(screen *term.Terminal) bool {
	if !sub.manual || !sub.started || !manualSuTargetPrompt(screen, sub.targetUser) {
		return false
	}
	before, _, _ := screen.LiveCursorRow()
	prompt := strings.TrimSpace(before)
	if isEchoOfLoginLine(prompt, sub.activeLine, sub.beforePrompt) {
		return false
	}
	user := shellPromptUser.FindStringSubmatch(strings.TrimPrefix(prompt, shellPromptContext.FindString(prompt)))
	if len(user) > 1 && user[1] != sub.targetUser {
		return false
	}
	// A directory-only child cannot send a parent command marker when su
	// returns. Its original prompt is not the target, even though it is a
	// valid POSIX prompt. Identical prompts are ambiguous only when the
	// source and target are the same account (or the prompt names no user).
	if sub.sourcePrompt != "" && prompt == sub.sourcePrompt {
		return len(user) > 1 && user[1] == sub.targetUser
	}
	return true
}

func (state *State) observeManualSubshell(session *Session) {
	t := session.term
	sub := &t.injection.subshell
	if !sub.pending || !sub.manual || !sub.started {
		return
	}
	if t.shell == nil || t.ended || t.screen.Modes().AltScreen || !session.hasServer() ||
		session.containerCommand != "" || t.screen.KeyboardFlags() != 0 {
		t.injection.subshell = subshellInjection{}
		return
	}
	if !sub.atTargetPrompt(t.screen) {
		if sub.sourcePrompt != "" {
			before, full, ok := t.screen.LiveCursorRow()
			if ok && strings.TrimSpace(before) == sub.sourcePrompt && strings.TrimSpace(full) == sub.sourcePrompt {
				t.injection.subshell = subshellInjection{}
			}
		}
		return
	}
	if _, ok := session.conn.(subshellIntegrationProber); !ok {
		t.injection.subshell = subshellInjection{}
		return
	}
	// Start the probe before another key can race the quiet deadline. Its
	// waiting phase owns and queues that key until the hook is ready.
	armed := *sub
	t.injection.subshell = subshellInjection{}
	state.startSubshellInjection(session, armed)
}

// A login profile may prepend a chroot or a virtual environment name to PS1.
var shellPromptContext = regexp.MustCompile(`^\s*(?:\([\w.-]+(?:[ \t]+[\w.-]+)*\)[ \t]*)+`)

// screenShowsPOSIXPrompt reads the cells before the cursor. A context such as
// Conda's (base) is only accepted when the remaining POSIX prompt explicitly
// names the SSH login or the account requested by su.
func screenShowsPOSIXPrompt(screen *term.Terminal, expectedUser string) bool {
	if screen == nil {
		return false
	}
	cursor := screen.Cursor()
	// By cells, not by bytes of RowText: a wide character before the cursor
	// takes two of the former and three of the latter.
	before, ok := screen.AppendCellText(nil, cursor.Y, 0, cursor.X)
	if !ok {
		return false
	}
	if posixShellPrompt.Match(before) {
		return true
	}
	if expectedUser == "" {
		return false
	}
	context := shellPromptContext.FindIndex(before)
	if context == nil {
		return false
	}
	prompt := before[context[1]:]
	user := shellPromptUser.FindSubmatch(prompt)
	return len(user) > 1 && string(user[1]) == expectedUser && posixShellPrompt.Match(prompt)
}

// outputShowsUnsupportedShellError reports the shell family that rejected the
// injected script in the hidden window, if the output is its parse error. A
// login profile that starts one of these shells interactively ("exec nu" or
// "exec fish" in .bashrc) leaves the non-interactive probe seeing POSIX, so the
// POSIX activation line is typed into it and rejected. Nushell prints stable
// parser error codes. Fish prefixes every parse error with its program name
// ("fish:"), which is not translated even though the message after it is;
// inside the hidden window only the injected line's echo and the shell's own
// response to it arrive, and the echo cannot contain "fish: ", so fish is found
// on any locale.
func outputShowsUnsupportedShellError(data []byte) (shellkind.Kind, bool) {
	switch {
	case bytes.Contains(data, []byte("nu::parser::")) || bytes.Contains(data, []byte("nu::shell::")):
		return shellkind.Nushell, true
	case bytes.Contains(data, []byte("fish: ")):
		return shellkind.Fish, true
	}
	return shellkind.Unknown, false
}

// catchLateEcho recognizes the activation line's echo in a failed window's
// output. A server that received the line after the window closed echoes it
// now; the line's tag, which a shell echoes as ordinary text, identifies it
// wherever the line editor drew it. Finding it reopens the window, because the
// shell is about to execute the line and print its ready marker: everything
// between the tag and the marker belongs to the installation, not to the user.
// A chunk without the tag is the user's output and passes unchanged.
func (state *State) catchLateEcho(session *Session, data []byte) (emit []byte, caught bool) {
	injection := &session.term.injection
	index := bytes.Index(data, injection.echoTag)
	if index < 0 {
		return data, false
	}
	// The echo stays out of the screen: only what preceded it is shown now.
	injection.buf = append(injection.buf[:0], data[index:]...)
	injection.phase = injectionSuppressing
	injection.lateEcho = true
	injection.started = state.now()
	return append([]byte(nil), data[:index]...), true
}

// failInjection releases a hidden window that will not finish. For an initial
// shell, the shell keeps running without integration. For a subshell
// re-injection, only this re-injection attempt is abandoned so the parent
// shell's existing integration state remains intact when exiting the subshell.
func (state *State) failInjection(session *Session) {
	t := session.term
	injection := &t.injection
	if !injection.holding() && injection.phase != injectionSuppressing {
		return
	}
	// A line that was typed and not rejected may still run, on a slow link, and
	// needs its file until the shell ends.
	if injection.phase != injectionSuppressing || injection.rejectedShell != shellkind.Unknown {
		injection.abandonUpload()
	}
	subshell := injection.subshellActive
	injection.phase = injectionFailed
	injection.buf = injection.buf[:0]
	injection.rejectedShell = shellkind.Unknown
	injection.subshellActive = false
	// The first failure keeps looking for the activation line's echo: a link
	// that stalled past the deadline delivers it later. A window reopened by
	// that echo has seen it already, so its failure stops the search.
	if injection.lateEcho {
		injection.echoTag = nil
		injection.lateEcho = false
	}
	if subshell {
		injection.parentProbe.discard = injection.probe.discard
		injection.probe = injection.parentProbe
		injection.parentProbe = shellProbe{}
	} else {
		t.integrated = false
	}
	t.flushInjectionInput()
}

// flushInjectionInput writes what was typed while the injection was settling.
// Each entry goes through the same path as input typed at that moment, so its
// recording and completion bookkeeping sees the prompt the shell actually has.
func (t *terminal) flushInjectionInput() {
	t.injection.awaitPrompt = false
	queued := t.injection.queued
	t.injection.queued = nil
	for index := range queued {
		if t.shell == nil {
			return
		}
		entry := &queued[index]
		switch entry.kind {
		case injectionInputLogical:
			t.deliverLogicalInput(*entry, false)
		case injectionInputAssistant:
			t.sendAssistant(entry.bytes)
		case injectionInputSecret:
			t.sendSecret(entry.bytes)
		default:
			if entry.verbatim {
				t.writeShellVerbatim(entry.bytes)
			} else {
				t.writeShellInput(entry.bytes)
			}
		}
	}
}

// requestInjectionFrames asks for the frame that advances a settling injection:
// the quiet deadline, the grace deadline, or the end of the hidden window.
func (state *State) requestInjectionFrames(canvas *gfx.Canvas) {
	now := state.now()
	for index := range state.sessions {
		session := &state.sessions[index]
		t := session.term
		if t == nil {
			continue
		}
		injection := &t.injection
		switch injection.phase {
		case injectionWaiting:
			if !injection.probed {
				// Otherwise the probe wakes us when it answers.
				if injection.typingBehindProbe() {
					canvas.RequestFrameIn(max(injection.lastOutput+injectionQuiet-now, time.Millisecond))
				}
				continue
			}
			if injection.outputSeen {
				if !injection.manual && now-injection.lastOutput < injectionQuiet {
					canvas.RequestFrameIn(max(injection.lastOutput+injectionQuiet-now, time.Millisecond))
					continue
				}
				// Quiet, but a prompt the shell has not drawn yet leaves the
				// cursor line empty; its prompt is output and will wake the pump,
				// so only the deadline that fails the injection open needs a
				// frame (a genuine shell prompt draws text on the cursor line).
				if strings.TrimSpace(t.screen.RowText(t.screen.Cursor().Y)) == "" {
					if injection.promptWaitAt != 0 {
						canvas.RequestFrameIn(max(injection.promptWaitAt+injectionTimeout-now, time.Millisecond))
					}
					continue
				}
				canvas.RequestFrameIn(time.Millisecond)
			} else {
				canvas.RequestFrameIn(max(injection.since+injectionGrace-now, time.Millisecond))
			}
		case injectionSuppressing:
			deadline := injection.started + injectionTimeout
			if injection.rejectedShell != shellkind.Unknown {
				deadline = min(deadline, injection.lastOutput+injectionQuiet)
			}
			canvas.RequestFrameIn(max(deadline-now, time.Millisecond))
		default:
			if injection.awaitPrompt {
				canvas.RequestFrameIn(max(injection.awaitSince+injectionTimeout-now, time.Millisecond))
			}
			if injection.subshell.pending && t.shell != nil && !t.ended {
				if injection.subshell.outputSeen {
					if wait := injection.subshell.lastOutput + injectionQuiet - now; wait > 0 {
						canvas.RequestFrameIn(wait)
					}
				} else if remaining := injection.subshell.armedAt + subshellInjectionTimeout - now; remaining > 0 {
					canvas.RequestFrameIn(remaining)
				}
			}
		}
	}
}
