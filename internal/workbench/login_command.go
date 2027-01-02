package workbench

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vivaui/viva/gfx"
	"motty/internal/autofill"
	"motty/internal/cmdhistory"
	"motty/internal/localshell"
)

// maxLoginCommand bounds the command text a host types after login.
const maxLoginCommand = 1000

// loginFailurePolicy says how multi-line post-login execution reacts when one
// command exits with a non-zero status.
type loginFailurePolicy uint8

const (
	// loginFailureStop aborts remaining login commands when one fails.
	loginFailureStop loginFailurePolicy = iota
	// loginFailureContinue records the failure and continues with the next line.
	loginFailureContinue
)

func (host Host) savedLoginCommandPolicy() string {
	if host.LoginCommandPolicy == loginFailureContinue {
		return "continue"
	}
	return ""
}

func (host *Host) applyLoginCommandPolicy(saved string) {
	switch strings.TrimSpace(saved) {
	case "continue", "ignore":
		host.LoginCommandPolicy = loginFailureContinue
	default:
		host.LoginCommandPolicy = loginFailureStop
	}
}

// validLoginPrompt reports whether value can be the prompt a host's login
// command waits for: none, or a pattern the autofill rules would accept, which
// keeps it linear in the line and never matching an empty one.
func validLoginPrompt(value string) bool {
	if value == "" {
		return true
	}
	_, err := autofill.Validate(value)
	return err == nil
}

// restoredLoginPrompt is a saved login prompt, or none when the saved text could
// not have come from the form.
func restoredLoginPrompt(value string) string {
	value = strings.TrimSpace(value)
	if !validSingleLineCommand(value) || !validLoginPrompt(value) {
		return ""
	}
	return value
}

// compileLoginPrompt is the host's login prompt ready to match, or nil for none.
func compileLoginPrompt(value string) *regexp.Regexp {
	if value == "" {
		return nil
	}
	re, err := autofill.Validate(value)
	if err != nil {
		return nil
	}
	return re
}

// loginPromptShown says whether the host form offers the login prompt: when
// there is a login command to wait for, or when the field still holds a
// pattern, so that it can be seen and taken away after the command was
// emptied.
func (editor *hostEditor) loginPromptShown() bool {
	if editor.protocol != protocolSSH {
		return false
	}
	return strings.TrimSpace(editor.loginPrompt.String()) != "" || hasLoginCommand(editor.loginCommand.String())
}

// validSingleLineCommand reports whether value can be typed into a shell as one line.
func validSingleLineCommand(value string) bool {
	if utf8.RuneCountInString(value) > maxLoginCommand {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

// restoredSingleLineCommand is a saved single-line command, or none when the
// saved text could not have come from a single-line form field.
func restoredSingleLineCommand(value string) string {
	value = strings.TrimSpace(value)
	if !validSingleLineCommand(value) {
		return ""
	}
	return value
}

// normalizeLoginCommand normalizes line endings to LF and trims outer blank space.
func normalizeLoginCommand(value string) string {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	return strings.TrimSpace(value)
}

// validLoginCommand reports whether value is a valid single-line or multi-line
// post-login command configuration.
func validLoginCommand(value string) bool {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r\n", "\n"), "\r", "\n")
	if utf8.RuneCountInString(value) > maxLoginCommand {
		return false
	}
	return !strings.ContainsFunc(value, func(r rune) bool {
		return (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f
	})
}

// restoredLoginCommand is a saved login command, or none when the saved text
// could not have come from the form.
func restoredLoginCommand(value string) string {
	value = normalizeLoginCommand(value)
	if !validLoginCommand(value) {
		return ""
	}
	return value
}

// forEachLoginCommand visits each executable line of value in order without
// allocating, normalizing CRLF/CR line endings and skipping blank or '#'
// comment lines. Returning false from yield stops iteration.
func forEachLoginCommand(value string, yield func(string) bool) {
	for len(value) > 0 {
		end := strings.IndexAny(value, "\r\n")
		var raw string
		if end < 0 {
			raw = value
			value = ""
		} else {
			raw = value[:end]
			if value[end] == '\r' && end+1 < len(value) && value[end+1] == '\n' {
				value = value[end+2:]
			} else {
				value = value[end+1:]
			}
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !yield(line) {
			return
		}
	}
}

func hasLoginCommand(value string) bool {
	found := false
	forEachLoginCommand(value, func(string) bool {
		found = true
		return false
	})
	return found
}

// parseLoginCommands splits a single-line or multi-line login command
// configuration into executable lines in order, ignoring blank lines and
// comment lines (whose trimmed text begins with '#') while keeping quotes,
// arguments, pipes and redirections intact.
func parseLoginCommands(value string) []string {
	var commands []string
	forEachLoginCommand(value, func(line string) bool {
		commands = append(commands, line)
		return true
	})
	return commands
}

// relayPrelude returns the jump host's post-login command as a single shell line
// suitable for an SSH shell relay prelude.
func (host Host) relayPrelude() string {
	if host.loginSteps.Command != "" {
		return ""
	}
	return strings.Join(parseLoginCommands(host.LoginCommand), " && ")
}

// LoginCommandResult records the outcome of one executed post-login command line.
type LoginCommandResult struct {
	Step     int
	Total    int
	Command  string
	Output   string
	ExitCode int
	Success  bool
	Aborted  string
}

// LoginCommandResults returns the execution results of post-login commands in
// this session in execution order.
func (session *Session) LoginCommandResults() []LoginCommandResult {
	if session == nil {
		return nil
	}
	return append([]LoginCommandResult(nil), session.loginResults...)
}

// LoginCommandAborted returns the reason post-login command execution was
// aborted in this session, or empty when no abort occurred.
func (session *Session) LoginCommandAborted() string {
	if session == nil {
		return ""
	}
	return session.loginAborted
}

type loginAbortReason uint8

const (
	loginAbortNone loginAbortReason = iota
	loginAbortDisconnected
	loginAbortTimeout
	loginAbortAbnormalPrompt
)

// A host's login command is typed into each new shell when the shell is ready
// for input, one line at a time in order. Readiness is the end of a prompt that
// Motty's shell integration reported; where that never comes (a shell the
// integration does not start, or a server that keeps it from running) the shell
// is taken as ready once its output has been quiet for a while. The line is
// typed like the user would, but it is not the user's own input: it stays out
// of the command history and of the broadcast to other panes.
const (
	// loginCommandQuiet is how long a shell without integration has to be quiet.
	loginCommandQuiet = 400 * time.Millisecond
	// loginCommandGrace is how long a shell that should report its prompt is given
	// to do so before it is treated like one that never will.
	loginCommandGrace = 4 * time.Second
	// loginCommandExecTimeout bounds how long one post-login command step may run
	// without completing before remaining commands are aborted.
	loginCommandExecTimeout = 30 * time.Second
)

// loginCommand is the initialization state of a terminal's post-login and
// workspace commands.
type loginCommand struct {
	line            string
	lines           []string
	next            int
	globalCount     int
	bound           *boundSnippet
	policy          loginFailurePolicy
	workspace       string
	paused          bool
	waitPrompt      bool
	loginFirst      bool
	isWorkspaceStep bool
	promptVersion   uint64
	last            time.Duration
	armedAt         time.Duration
	seen            bool
	// local marks a local shell's startup command. Such a shell reports its
	// prompt from the moment it starts, because the integration is part of its
	// launch, so the first prompt carries no command-start marker and promptReady
	// never turns true before the first command; it is typed at the prompt's end
	// instead.
	local bool
	// subshellQuiet is set once a post-login step starts an interactive
	// subshell (such as su - root or sudo -i) that will not emit the parent
	// shell's OSC 133 prompt markers. While set, subsequent steps fall back to
	// quiet prompt detection unless a later OSC 133 prompt arrives.
	subshellQuiet bool
	// remoteShell is set once a post-login step starts an interactive ssh
	// session to another host. While set, parent-host password answering and
	// subshell integration injection stay disabled until the parent shell's
	// OSC 133 prompt returns.
	remoteShell bool
	// dynamicTakeover marks a session that entered quiet fallback via dynamic
	// prompt detection rather than a static su/sudo/ssh switch. While set,
	// every subsequent automated step must also prove the cursor sits at a
	// shell prompt (not a REPL, pager, menu, or arbitrary output) before
	// advancing or sending.
	dynamicTakeover bool
	// prompt is the host's login prompt, or nil for none. Where the shell does
	// not report its prompt, a line is typed only once the cursor line matches
	// it, instead of once the output has merely been quiet.
	prompt *regexp.Regexp
	// After a gateway challenge, silence alone cannot identify the shell.
	autofillPrompt *autofill.Rule

	// Active running post-login command tracking.
	running           bool
	activeIndex       int
	activeLine        string
	sentAt            time.Duration
	commandStarted    bool
	hasExitCode       bool
	exitCode          int
	beforeLines       []string
	beforePrompt      string
	beforeLineID      uint64
	beforeLineVersion uint64
	outputCaptured    bool
	capturedOutput    string
	results           []LoginCommandResult
}

func (login *loginCommand) arm(line string) {
	login.armLines(parseLoginCommands(line), loginFailureStop)
}

func (login *loginCommand) armLines(lines []string, policy loginFailurePolicy) {
	if len(lines) == 0 {
		*login = loginCommand{}
		return
	}
	copied := append([]string(nil), lines...)
	*login = loginCommand{
		line:   copied[0],
		lines:  copied,
		policy: policy,
	}
}

// armLocal freezes a local shell's startup command.
func (login *loginCommand) armLocal(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		*login = loginCommand{}
		return
	}
	*login = loginCommand{line: line, local: true}
}

// Until startup input is finished the terminal cannot accept other automated writes.
func (t *terminal) initializing() bool {
	return t.expect != nil || t.login.running || t.login.hasNext()
}

func (login *loginCommand) hasNext() bool { return login.line != "" || login.bound != nil }

func (login *loginCommand) hasPendingOrRunningLogin() bool {
	if login.local {
		return false
	}
	if login.running {
		return true
	}
	return login.hasNext() && !login.isWorkspaceStep
}

// hasRemainingSteps reports whether there are subsequent commands waiting to
// be executed after the current step.
func (login *loginCommand) hasRemainingSteps() bool {
	if login.local {
		return false
	}
	if login.running {
		return login.hasNext()
	}
	return login.bound != nil || login.globalCount > 0 || len(login.lines) > 1 || (len(login.lines) == 1 && login.workspace != "" && login.loginFirst)
}

// output notes that the shell wrote something at now, while a command waits or runs.
func (login *loginCommand) output(now time.Duration) {
	if login.hasNext() || login.running {
		login.last, login.seen = now, true
	}
}

// quietWait reports how long to wait before the quiet rule can apply, or zero when
// it already does.
func (login *loginCommand) quietWait(now, quiet time.Duration) time.Duration {
	return max(login.last+quiet-now, 0)
}

func (login *loginCommand) noteCommandStart() {
	if login.running {
		login.commandStarted = true
	}
}

func (login *loginCommand) notePasswordSent() {
	if login.running {
		login.seen = false
	}
}

func (login *loginCommand) useQuietFallback(t *terminal) bool {
	return !t.folderIntegrationSeen || login.subshellQuiet
}

// waitsForPrompt reports whether readiness is the host's login prompt: one was
// given and the shell does not report its own.
func (login *loginCommand) waitsForPrompt(t *terminal) bool {
	return login.prompt != nil && login.useQuietFallback(t)
}

// loginPromptLine joins soft wraps under the live cursor. The last screen
// row alone can omit the question in an SSH host-key confirmation. Ignore
// oversized lines and preserve RowText's space trimming for host patterns.
func (t *terminal) loginPromptLine() string {
	line, _, ok := t.screen.LiveLineText(4096)
	if !ok {
		return ""
	}
	return strings.TrimRight(line, " ")
}

// atPrompt reports whether the shell has settled on the host's login prompt:
// output came, has been quiet long enough to be a whole prompt, and the cursor
// line matches the pattern without being the echo of the line just typed.
func (login *loginCommand) atPrompt(t *terminal, now time.Duration) bool {
	if !login.seen || login.quietWait(now, loginCommandQuiet) > 0 {
		return false
	}
	row := t.loginPromptLine()
	if login.remoteShell && awaitsConfirmationPrompt(row) {
		return false
	}
	return login.prompt.MatchString(row) && !login.isEchoOfActiveLine(strings.TrimSpace(row))
}

func (login *loginCommand) isEchoOfActiveLine(rowText string) bool {
	return isEchoOfLoginLine(rowText, login.activeLine, login.beforePrompt)
}

func isEchoOfLoginLine(rowText, activeLine, beforePrompt string) bool {
	if rowText == "" || activeLine == "" {
		return false
	}
	if rowText == activeLine {
		return true
	}
	if beforePrompt != "" && strings.HasPrefix(rowText, beforePrompt) {
		return strings.TrimSpace(strings.TrimPrefix(rowText, beforePrompt)) == activeLine
	}
	return false
}

// interactiveShellSwitch describes a post-login command that enters a new
// interactive shell (such as su, sudo su, sudo -i, sudo -s, or ssh).
type interactiveShellSwitch struct {
	targetUser       string
	explicitShell    string
	preserveEnvShell bool
	// remote marks an interactive jump to another host (ssh), where quiet
	// fallback is needed but parent-host integration must not be re-injected.
	remote bool
}

// switchesInteractiveShell reports whether a post-login command line launches
// an interactive subshell (such as su, sudo -i/-s/su, or ssh) that may not carry
// the parent shell's OSC 133 shell integration hooks.
func switchesInteractiveShell(line string) bool {
	_, ok := parseInteractiveShellSwitch(line)
	return ok
}

func parseInteractiveShellSwitch(line string) (interactiveShellSwitch, bool) {
	fields, err := localshell.ParseUserArgs(line)
	if err != nil {
		return interactiveShellSwitch{}, false
	}
	for len(fields) > 0 && (fields[0] == "builtin" || fields[0] == "command") {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return interactiveShellSwitch{}, false
	}
	switch fields[0] {
	case "su":
		return parseSuShellSwitch(fields[1:])
	case "sudo":
		return parseSudoShellSwitch(fields[1:])
	case "ssh":
		return parseSSHShellSwitch(fields[1:])
	default:
		return interactiveShellSwitch{}, false
	}
}

// parseSSHShellSwitch reports whether an ssh command line opens an interactive
// remote shell (a destination with no remote command and no non-shell mode flag
// such as -N, -G, -V, -f, -O, -Q, or -W). It marks the switch remote so the
// parent host's shell integration is never uploaded or typed into the remote
// host.
func parseSSHShellSwitch(args []string) (interactiveShellSwitch, bool) {
	index, _ := sshDestinationIndex(args)
	if index < 0 || index != len(args)-1 {
		return interactiveShellSwitch{}, false
	}
	return interactiveShellSwitch{remote: true}, true
}

// sshDestinationIndex finds the first operand of an OpenSSH session, skipping
// option values even in clusters like -tp2222. Login commands have always
// tolerated unknown switches. A tab must not display a possible option value,
// so it also needs to know whether we recognized every switch.
func sshDestinationIndex(args []string) (index int, knownFlags bool) {
	const valueFlags = "BbcDEeFIiJLlmoPpRSw"
	knownFlags = true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 == len(args) {
				break
			}
			return i + 1, knownFlags
		}
		if len(arg) < 2 || arg[0] != '-' {
			return i, knownFlags
		}
		for at, flag := range arg[1:] {
			if strings.ContainsRune("NGVfOQW", flag) {
				return -1, false
			}
			if strings.ContainsRune(valueFlags, flag) {
				if at+2 == len(arg) {
					i++
				}
				break
			}
			if !strings.ContainsRune("46AaCgKkMnqsTtvXxYy", flag) {
				knownFlags = false
			}
		}
	}
	return -1, false
}

func parseSuShellSwitch(args []string) (interactiveShellSwitch, bool) {
	sw := interactiveShellSwitch{targetUser: "root"}
	takesShell := false
	takesOther := false
	positionalOnly := false
	for _, arg := range args {
		if takesShell {
			sw.explicitShell = arg
			takesShell = false
			continue
		}
		if takesOther {
			takesOther = false
			continue
		}
		if !positionalOnly {
			if arg == "--" {
				positionalOnly = true
				continue
			}
			if arg == "-" {
				continue
			}
			if arg == "-c" || arg == "--command" || strings.HasPrefix(arg, "--command=") {
				return interactiveShellSwitch{}, false
			}
			if arg == "-s" || arg == "--shell" {
				takesShell = true
				continue
			}
			if strings.HasPrefix(arg, "--shell=") {
				sw.explicitShell = strings.TrimPrefix(arg, "--shell=")
				continue
			}
			if arg == "--preserve-environment" {
				sw.preserveEnvShell = true
				continue
			}
			if arg == "--group" || arg == "--supp-group" || arg == "--session-command" {
				if arg == "--session-command" {
					return interactiveShellSwitch{}, false
				}
				takesOther = true
				continue
			}
			if strings.HasPrefix(arg, "--session-command=") {
				return interactiveShellSwitch{}, false
			}
			if strings.HasPrefix(arg, "--") {
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				flags := arg[1:]
				for at, flag := range flags {
					switch flag {
					case 'c':
						return interactiveShellSwitch{}, false
					case 'm', 'p':
						sw.preserveEnvShell = true
					case 's':
						if at < len(flags)-1 {
							sw.explicitShell = flags[at+1:]
						} else {
							takesShell = true
						}
						at = len(flags)
					case 'g', 'G':
						if at == len(flags)-1 {
							takesOther = true
						}
						at = len(flags)
					}
					if at >= len(flags) {
						break
					}
				}
				continue
			}
		}
		if sw.targetUser == "root" && arg != "" {
			sw.targetUser = arg
		}
	}
	return sw, true
}

// parseSudoShellSwitch reports whether a sudo command line leaves the user
// in an interactive shell: -i, -s, --login or --shell with no command after the
// options, or "sudo su" without a command flag. "sudo -i ls" runs one command
// and returns to the integrated shell.
func parseSudoShellSwitch(args []string) (interactiveShellSwitch, bool) {
	sw := interactiveShellSwitch{targetUser: "root"}
	interactive := false
	loginFlag := false
	shellFlag := false
	takesUser := false
	takesValue := false
	for i, arg := range args {
		if takesUser {
			sw.targetUser = arg
			takesUser = false
			continue
		}
		if takesValue {
			takesValue = false
			continue
		}
		if arg == "--" {
			if interactive && i+1 >= len(args) {
				sw.preserveEnvShell = shellFlag && !loginFlag
				return sw, true
			}
			return interactiveShellSwitch{}, false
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
			case arg == "--group" || arg == "--close-from" || arg == "--prompt" || arg == "--command-timeout" || arg == "--host" || arg == "--other-user":
				takesValue = true
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags := arg[1:]
			for at, flag := range flags {
				if flag == 'i' {
					interactive = true
					loginFlag = true
					continue
				}
				if flag == 's' {
					interactive = true
					shellFlag = true
					continue
				}
				if flag == 'u' {
					if at < len(flags)-1 {
						sw.targetUser = flags[at+1:]
					} else {
						takesUser = true
					}
					break
				}
				if strings.ContainsRune("UgCpTh", flag) {
					// The rest of the word is this option's value; at the end
					// of the word the next word is.
					takesValue = at == len(flags)-1
					break
				}
			}
			continue
		}
		if interactive {
			return interactiveShellSwitch{}, false // a command follows the shell flag
		}
		if arg == "su" {
			return parseSuShellSwitch(args[i+1:])
		}
		if arg == "ssh" {
			return parseSSHShellSwitch(args[i+1:])
		}
		return interactiveShellSwitch{}, false
	}
	if !interactive {
		return interactiveShellSwitch{}, false
	}
	sw.preserveEnvShell = shellFlag && !loginFlag
	return sw, true
}

func (login *loginCommand) finish() {
	*login = loginCommand{results: login.results, remoteShell: login.remoteShell}
}

func (login *loginCommand) noteCommandFinished(t *terminal, code int) {
	if login.remoteShell {
		// Parent shell integration is never injected into remote ssh hosts, so a
		// token-bound OSC 133;D proves the parent shell has regained control.
		// Lines sent to the remote shell never emitted parent OSC 133;C, so
		// clear their stale submission debt before the parent prompt returns.
		login.remoteShell = false
		login.subshellQuiet = false
		login.dynamicTakeover = false
		t.submittedLines = 0
	}
	if !login.running {
		return
	}
	login.exitCode = code
	login.hasExitCode = true
	if !login.outputCaptured {
		login.capturedOutput = login.extractOutput(t, false)
		login.outputCaptured = true
	}
}

func (login *loginCommand) notePromptStart(t *terminal) {
	if !login.running || login.outputCaptured {
		return
	}
	login.capturedOutput = login.extractOutput(t, false)
	login.outputCaptured = true
}

func (login *loginCommand) snapshotBeforeSend(t *terminal) {
	if t == nil || t.screen == nil {
		login.beforeLines = nil
		login.beforePrompt = ""
		login.beforeLineID = 0
		login.beforeLineVersion = 0
		return
	}
	text := string(t.screen.AppendRetainedText(nil))
	if text == "" {
		login.beforeLines = nil
	} else {
		login.beforeLines = strings.Split(text, "\n")
	}
	login.beforePrompt = strings.TrimSpace(t.loginPromptLine())
	login.beforeLineID, login.beforeLineVersion = t.screen.LiveCursorStamp()
}

func (login *loginCommand) extractOutput(t *terminal, stripTrailingPrompt bool) string {
	if t == nil || t.screen == nil {
		return ""
	}
	text := string(t.screen.AppendRetainedText(nil))
	if text == "" {
		return ""
	}
	afterLines := strings.Split(text, "\n")
	if stripTrailingPrompt && t.screen.Cursor().X > 0 && len(afterLines) > 0 {
		afterLines = afterLines[:len(afterLines)-1]
	}
	startIdx := 0
	if len(login.beforeLines) > 0 {
		startIdx = len(login.beforeLines) - 1
	}
	if startIdx >= len(afterLines) {
		return ""
	}
	var out []string
	first := afterLines[startIdx]
	if login.beforePrompt != "" {
		trimmedFirst := strings.TrimSpace(first)
		if strings.HasPrefix(trimmedFirst, login.beforePrompt) {
			first = strings.TrimSpace(strings.TrimPrefix(trimmedFirst, login.beforePrompt))
		}
	}
	first = strings.TrimSpace(first)
	switch {
	case first == "" || first == login.activeLine:
		// The prompt row only echoed the command itself.
	case strings.HasPrefix(first, login.activeLine):
		if rest := strings.TrimSpace(strings.TrimPrefix(first, login.activeLine)); rest != "" {
			out = append(out, rest)
		}
	default:
		out = append(out, first)
	}
	for i := startIdx + 1; i < len(afterLines); i++ {
		line := strings.TrimRight(afterLines[i], " \t\r")
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func (login *loginCommand) finalOutput(t *terminal) string {
	if login.outputCaptured {
		return login.capturedOutput
	}
	return login.extractOutput(t, login.useQuietFallback(t))
}

// loginQuiet is the quiet the terminal's shell needs: short when no integration
// was asked of it, longer while the integration may still announce a prompt.
func (state *State) loginQuiet(session *Session) time.Duration {
	if session.term.integrated {
		return loginCommandGrace
	}
	return loginCommandQuiet
}

var (
	sshConfirmationPrompt = regexp.MustCompile(`(?i)\(\s*yes/no(?:/\[fingerprint\])?\s*\)\s*\?\s*$|continue connecting\b|please type\s+'yes'|\byes/no/\[fingerprint\]`)
	// posixPathShellPrompt matches minimal POSIX prompts such as Alpine/BusyBox
	// "/ # " or "~ $ " that familiarShellPrompt leaves out.
	posixPathShellPrompt = regexp.MustCompile(`^(?:~(?:/[^\s:#$]*)?|/[^\s:#$]*)[ \t]*[$#%][ \t]*$`)
	// posixRootShellPrompt keeps unmistakable root shell prompts that
	// cmdhistory.ProgramPrompt also matches (such as "bash-5.1#" or "root#").
	posixRootShellPrompt = regexp.MustCompile(`^(?:(?:ba|z|da|k|a)?sh(?:-[0-9.]+)?|root)#$`)
)

func awaitsConfirmationPrompt(row string) bool {
	return awaitsReplyPrompt.MatchString(row) || sshConfirmationPrompt.MatchString(row)
}

func (t *terminal) atInteractiveShellPrompt() bool {
	if t.screen == nil {
		return false
	}
	before, full, ok := t.screen.LiveCursorRow()
	if !ok {
		return false
	}
	prompt := strings.TrimSpace(before)
	if prompt == "" || strings.TrimSpace(full) != prompt {
		return false
	}
	if cmdhistory.PasswordPrompt(full) || menuPrompt.MatchString(prompt) || assetPrompt.MatchString(prompt) {
		return false
	}
	if t.atFamiliarShellPrompt(prompt) {
		// isTwoLineBareGTPrompt already validated the header and rejected REPLs;
		// still reject ProgramPrompt matches such as "postgres=#", while keeping
		// unmistakable POSIX root prompts like "bash-5.1#" and "root#".
		if !isBareGTExitCodePrompt(prompt) && !posixRootShellPrompt.MatchString(prompt) && cmdhistory.ProgramPrompt(full) {
			return false
		}
		// Require trailing space on bare single-character prompts so progress
		// characters like "#" cannot be mistaken for a shell prompt.
		if (prompt == "#" || prompt == "$" || prompt == "%") &&
			!strings.HasSuffix(before, " ") && !strings.HasSuffix(before, "\t") {
			return false
		}
		return true
	}
	if cmdhistory.ProgramPrompt(full) {
		return false
	}
	return posixPathShellPrompt.MatchString(prompt) ||
		windowsPowerShellPrompt.MatchString(prompt) ||
		windowsCmdPrompt.MatchString(prompt)
}

// dynamicPromptReady reports whether the current terminal screen shows a safe,
// non-echo shell prompt (or the host's configured LoginPrompt) after dynamic
// takeover has replaced parent OSC 133 tracking.
func (login *loginCommand) dynamicPromptReady(t *terminal, now time.Duration) bool {
	if t.screen == nil || t.screen.Modes().AltScreen || t.screen.KeyboardFlags() != 0 {
		return false
	}
	fullLine := t.loginPromptLine()
	if cmdhistory.PasswordPrompt(fullLine) || awaitsConfirmationPrompt(fullLine) {
		return false
	}
	if login.prompt != nil {
		return login.atPrompt(t, now)
	}
	before, _, ok := t.screen.LiveCursorRow()
	if !ok {
		return false
	}
	prompt := strings.TrimSpace(before)
	if login.isEchoOfActiveLine(prompt) || login.isEchoOfActiveLine(strings.TrimSpace(fullLine)) {
		return false
	}
	return t.atInteractiveShellPrompt()
}

// cursorStampChanged reports whether the live cursor line has changed since
// snapshotBeforeSend ran for the active step. Out-of-band updates such as
// window-title OSC sequences leave the stamp unchanged.
func (login *loginCommand) cursorStampChanged(t *terminal) bool {
	if t == nil || t.screen == nil {
		return false
	}
	curID, curVer := t.screen.LiveCursorStamp()
	return curID != login.beforeLineID || curVer != login.beforeLineVersion
}

// dynamicShellTakeover reports whether a running post-login step on an
// integrated parent shell appears to have handed control to a new interactive
// shell (such as a custom ssh wrapper, alias, function, mosh, or kubectl exec)
// without emitting the parent shell's OSC 133 markers. OSC 133 keeps priority
// for loginCommandGrace before any screen-line prompt fallback applies.
func (login *loginCommand) dynamicShellTakeover(t *terminal, now time.Duration) bool {
	if !login.running || !login.hasNext() || login.local || login.useQuietFallback(t) || login.hasExitCode {
		return false
	}
	if t.promptStarted && !t.promptIdle() {
		return false
	}
	if !login.seen || login.quietWait(now, loginCommandGrace) > 0 {
		return false
	}
	if !login.cursorStampChanged(t) {
		return false
	}
	return login.dynamicPromptReady(t, now)
}

func (state *State) loginStepFinished(session *Session, now time.Duration) bool {
	t := session.term
	if !t.login.running {
		return false
	}
	if t.promptIdle() && !t.promptDirty && t.promptVersion > t.login.promptVersion {
		t.login.subshellQuiet = false
		t.login.remoteShell = false
		t.login.dynamicTakeover = false
		return true
	}
	if t.login.hasExitCode && ((t.login.exitCode != 0 && t.login.policy == loginFailureStop) || (!t.login.hasNext() || t.login.isWorkspaceStep)) {
		return true
	}
	if t.login.waitsForPrompt(t) {
		if t.promptStarted && !t.promptIdle() {
			return false
		}
		if t.login.dynamicTakeover {
			return t.login.cursorStampChanged(t) && t.login.dynamicPromptReady(t, now)
		}
		return t.login.atPrompt(t, now)
	}
	if t.login.useQuietFallback(t) && !(t.promptStarted && !t.promptIdle()) && t.login.seen && t.login.quietWait(now, loginCommandQuiet) == 0 {
		if t.login.dynamicTakeover {
			return t.login.cursorStampChanged(t) && t.login.dynamicPromptReady(t, now)
		}
		rowText := strings.TrimSpace(t.loginPromptLine())
		if rowText != "" && !cmdhistory.PasswordPrompt(rowText) && !awaitsConfirmationPrompt(rowText) && !t.login.isEchoOfActiveLine(rowText) {
			return true
		}
	}
	if t.login.dynamicShellTakeover(t, now) {
		// Treat dynamically detected shells as potentially remote until the
		// parent shell's token-bound OSC 133 returns, keeping parent password
		// autofill and integration injection disabled.
		t.login.subshellQuiet = true
		t.login.remoteShell = true
		t.login.dynamicTakeover = true
		t.loginPassword = loginPasswordWatch{}
		t.injection.subshell = subshellInjection{}
		return true
	}
	return false
}

func (t *terminal) sayAbovePrompt(style, line string) {
	if t == nil || t.screen == nil {
		return
	}
	cursor := t.screen.Cursor()
	if cursor.X > 0 {
		prefix, _ := t.screen.AppendCellText(nil, cursor.Y, 0, cursor.X)
		wasReady := t.promptReady
		wasStarted := t.promptStarted
		wasDirty := t.promptDirty
		version := t.promptVersion
		t.write([]byte("\r\x1b[2K"))
		t.say(style, line)
		if t.folderIntegrationSeen && t.folderToken != "" {
			t.write([]byte("\x1b]133;A;motty=" + t.folderToken + "\x07" + string(prefix) + "\x1b]133;B;motty=" + t.folderToken + "\x07"))
		} else {
			t.write(prefix)
		}
		t.promptReady = wasReady
		t.promptStarted = wasStarted
		t.promptDirty = wasDirty
		t.promptVersion = version
		return
	}
	t.say(style, line)
}

func (state *State) completeLoginStep(session *Session) bool {
	t := session.term
	step := t.login.activeIndex + 1
	total := len(t.login.lines)
	if total == 0 {
		total = 1
	}
	cmd := t.login.activeLine
	code := t.login.exitCode
	output := t.login.finalOutput(t)
	success := code == 0
	result := LoginCommandResult{
		Step:     step,
		Total:    total,
		Command:  cmd,
		Output:   output,
		ExitCode: code,
		Success:  success,
	}
	t.login.results = append(t.login.results, result)
	session.loginResults = append(session.loginResults[:0], t.login.results...)
	t.login.running = false
	t.login.activeLine = ""
	t.login.hasExitCode = false
	t.login.exitCode = 0
	t.login.outputCaptured = false
	t.login.capturedOutput = ""

	m := state.messages.Tools
	if !success {
		hasNext := t.login.line != "" && !t.login.isWorkspaceStep
		if t.login.policy == loginFailureContinue && hasNext {
			msg := fmt.Sprintf(m.LoginCommandStepFailedContinueFmt, step, total, code, cmd)
			if output != "" {
				msg += " (" + fmt.Sprintf(m.LoginCommandOutputFmt, singleLineSummary(output)) + ")"
			}
			t.sayAbovePrompt(sgrWarn, msg)
			state.status = msg
			return true
		}
		msg := fmt.Sprintf(m.LoginCommandStepFailedStopFmt, step, total, code, cmd)
		if output != "" {
			msg += " (" + fmt.Sprintf(m.LoginCommandOutputFmt, singleLineSummary(output)) + ")"
		}
		t.sayAbovePrompt(sgrFail, msg)
		state.status = msg
		state.showActionWarning(m.LoginCommandField, msg)
		t.login.finish()
		return false
	}

	if total > 1 {
		msg := fmt.Sprintf(m.LoginCommandStepSuccessFmt, step, total, code, cmd)
		state.status = msg
	}
	return t.login.hasNext()
}

func singleLineSummary(output string) string {
	output = strings.ReplaceAll(strings.ReplaceAll(output, "\r\n", "\n"), "\r", "\n")
	var parts []string
	for _, line := range strings.Split(output, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	joined := strings.Join(parts, " / ")
	if utf8.RuneCountInString(joined) > 160 {
		runes := []rune(joined)
		return string(runes[:160]) + "…"
	}
	return joined
}

func (state *State) abortLoginCommands(session *Session, reason loginAbortReason) {
	if session == nil || session.term == nil {
		return
	}
	t := session.term
	if t.login.bound != nil && t.login.line == "" && !t.login.running {
		state.cancelBoundSnippet(t)
		return
	}
	if !t.login.hasPendingOrRunningLogin() {
		return
	}
	step := t.login.next + 1
	cmd := t.login.line
	output := ""
	if t.login.running {
		step = t.login.activeIndex + 1
		cmd = t.login.activeLine
		output = t.login.finalOutput(t)
	}
	total := len(t.login.lines)
	if total == 0 {
		total = 1
	}
	m := state.messages.Tools
	var msg string
	switch reason {
	case loginAbortDisconnected:
		msg = fmt.Sprintf(m.LoginCommandAbortDisconnectFmt, cmd)
	case loginAbortTimeout:
		msg = fmt.Sprintf(m.LoginCommandAbortTimeoutFmt, cmd)
	case loginAbortAbnormalPrompt:
		msg = fmt.Sprintf(m.LoginCommandAbortPromptFmt, cmd)
	}
	if output != "" {
		msg += " (" + fmt.Sprintf(m.LoginCommandOutputFmt, singleLineSummary(output)) + ")"
	}
	result := LoginCommandResult{
		Step:     step,
		Total:    total,
		Command:  cmd,
		Output:   output,
		ExitCode: -1,
		Success:  false,
		Aborted:  msg,
	}
	t.login.results = append(t.login.results, result)
	session.loginResults = append(session.loginResults[:0], t.login.results...)
	session.loginAborted = msg
	t.sayAbovePrompt(sgrFail, msg)
	state.status = msg
	state.showActionWarning(m.LoginCommandField, msg)
	t.login.finish()
}

func (state *State) abortLoginOnDisconnect(session *Session) {
	if session == nil || session.term == nil {
		return
	}
	t := session.term
	// An unexecuted login command, or a multi-line batch still in flight when
	// the shell drops, was cut short by the disconnect.
	if !t.login.local && (t.login.running || !t.login.isWorkspaceStep) && t.login.hasRemainingSteps() {
		state.abortLoginCommands(session, loginAbortDisconnected)
	}
}

// A gateway may echo the answer, print a banner or leave a blank line for
// several seconds before showing its next menu. Only a shell prompt can
// restore the quiet fallback. Explicit login prompts and integration markers
// still go through the usual readiness checks in runLoginCommand.
func (login *loginCommand) heldByAutofill(t *terminal) bool {
	if login.autofillPrompt == nil {
		return false
	}
	row := t.screen.RowText(t.screen.Cursor().Y)
	if login.autofillPrompt.Matches(row) {
		return true
	}
	if t.promptIdle() && !t.promptDirty || login.waitsForPrompt(t) {
		return false
	}
	if t.idleShellPrompt() {
		return false
	}
	prompt := strings.TrimSpace(row)
	return !windowsPowerShellPrompt.MatchString(prompt) && !windowsCmdPrompt.MatchString(prompt)
}

// Silence on a gateway menu is not a shell prompt. Automatic input inherited
// from settings or requested for a different tab needs positive evidence.
func (login *loginCommand) needsShellPrompt() bool {
	return login.bound != nil || login.globalCount > 0 && login.hasNext()
}

func (login *loginCommand) shellReady(t *terminal, now time.Duration) bool {
	if t.screen == nil || (t.commandActive && !login.subshellQuiet) || t.screen.KeyboardFlags() != 0 || t.transferHoldsInput || t.preedit.Composing || t.exec != nil || len(t.rx) != 0 {
		return false
	}
	row := strings.TrimSpace(t.screen.RowText(t.screen.Cursor().Y))
	if cmdhistory.PasswordPrompt(row) || cmdhistory.ProgramPrompt(row) || menuPrompt.MatchString(row) || assetPrompt.MatchString(row) {
		return false
	}
	if t.promptIdle() && !t.promptDirty && (!login.waitPrompt || t.promptVersion > login.promptVersion) {
		return true
	}
	if !login.useQuietFallback(t) || !login.seen || login.quietWait(now, loginCommandQuiet) > 0 {
		return false
	}
	if login.waitsForPrompt(t) {
		return login.atPrompt(t, now)
	}
	return t.atInteractiveShellPrompt()
}

// runLoginCommand types the initialization command when the shell is ready.
func (state *State) runLoginCommand(session *Session) {
	t := session.term
	if t == nil || (!t.login.hasNext() && !t.login.running) || t.shell == nil || t.ended {
		return
	}
	if mosh, ok := t.shell.(*moshShell); ok && !mosh.hasRemoteOutput() {
		return
	}
	now := state.now()
	if t.login.armedAt == 0 {
		t.login.armedAt = now
	}
	if t.screen.Modes().AltScreen {
		if t.login.local || !t.login.hasRemainingSteps() {
			t.login.finish() // startup handed control to a full-screen program
		} else if t.login.running || !t.login.isWorkspaceStep {
			state.abortLoginCommands(session, loginAbortAbnormalPrompt)
		}
		return
	}
	if t.injection.holding() || t.totpWait != nil {
		return
	}
	if t.login.heldByAutofill(t) {
		t.login.seen = false
		t.login.armedAt = 0
		return
	}
	if t.login.running {
		if state.loginStepFinished(session, now) {
			if !state.completeLoginStep(session) {
				return
			}
		} else {
			if t.promptStarted && !t.promptIdle() && t.login.seen && t.login.quietWait(now, loginCommandGrace) == 0 {
				if t.login.hasRemainingSteps() {
					state.abortLoginCommands(session, loginAbortAbnormalPrompt)
				} else {
					t.login.finish()
				}
				return
			}
			// A password prompt nobody answers is not typed into while the
			// next line waits for the host's prompt: the person can still answer it.
			if !t.login.waitsForPrompt(t) && t.login.seen && t.login.quietWait(now, loginCommandGrace) == 0 && t.login.hasRemainingSteps() && cmdhistory.PasswordPrompt(t.loginPromptLine()) {
				state.abortLoginCommands(session, loginAbortAbnormalPrompt)
				return
			}
			if now-t.login.sentAt >= loginCommandExecTimeout {
				if t.login.hasRemainingSteps() {
					state.abortLoginCommands(session, loginAbortTimeout)
				} else {
					t.login.finish()
				}
				return
			}
			return
		}
	}
	if !t.login.hasNext() || t.login.paused {
		return
	}
	if t.login.needsShellPrompt() {
		if now-t.login.armedAt >= loginCommandExecTimeout {
			state.abortLoginCommands(session, loginAbortTimeout)
			return
		}
		if !t.login.shellReady(t, now) {
			return
		}
	}
	if t.login.waitPrompt {
		if t.login.isWorkspaceStep && !t.login.subshellQuiet {
			if !t.promptIdle() || t.promptDirty || t.promptVersion <= t.login.promptVersion {
				return
			}
		} else if !t.login.useQuietFallback(t) {
			if !t.promptIdle() || t.promptDirty || t.promptVersion <= t.login.promptVersion {
				if t.promptStarted && !t.promptIdle() && t.login.seen && t.login.quietWait(now, loginCommandGrace) == 0 {
					if t.login.hasRemainingSteps() {
						state.abortLoginCommands(session, loginAbortAbnormalPrompt)
					} else {
						t.login.finish()
					}
				}
				return
			}
		} else {
			if t.promptStarted && !t.promptIdle() {
				if t.login.seen && t.login.quietWait(now, loginCommandGrace) == 0 {
					if t.login.hasRemainingSteps() {
						state.abortLoginCommands(session, loginAbortAbnormalPrompt)
					} else {
						t.login.finish()
					}
				}
				return
			}
			if !(t.promptIdle() && !t.promptDirty && t.promptVersion > t.login.promptVersion) {
				if t.login.waitsForPrompt(t) {
					if t.login.dynamicTakeover {
						if !t.login.dynamicPromptReady(t, now) {
							if now-t.login.armedAt >= loginCommandExecTimeout && t.login.hasRemainingSteps() {
								state.abortLoginCommands(session, loginAbortTimeout)
							}
							return
						}
					} else if !t.login.atPrompt(t, now) {
						return
					}
					state.sendInitializationCommand(session)
					return
				}
				if !t.login.seen || t.login.quietWait(now, loginCommandQuiet) > 0 {
					return
				}
				rowText := strings.TrimSpace(t.loginPromptLine())
				if cmdhistory.PasswordPrompt(rowText) {
					if t.login.quietWait(now, loginCommandGrace) == 0 && t.login.hasRemainingSteps() {
						state.abortLoginCommands(session, loginAbortAbnormalPrompt)
					}
					return
				}
				if rowText == "" || awaitsConfirmationPrompt(rowText) || t.login.isEchoOfActiveLine(rowText) {
					return
				}
				if t.login.dynamicTakeover && !t.login.dynamicPromptReady(t, now) {
					if now-t.login.armedAt >= loginCommandExecTimeout && t.login.hasRemainingSteps() {
						state.abortLoginCommands(session, loginAbortTimeout)
					}
					return
				}
			} else {
				t.login.subshellQuiet = false
				t.login.remoteShell = false
				t.login.dynamicTakeover = false
			}
		}
		state.sendInitializationCommand(session)
		return
	}
	if t.login.waitsForPrompt(t) && !t.login.local && !t.login.isWorkspaceStep && !(t.promptIdle() && !t.promptDirty) {
		if !t.login.atPrompt(t, now) {
			if now-t.login.armedAt >= loginCommandExecTimeout {
				state.abortLoginCommands(session, loginAbortTimeout)
			}
			return
		}
		state.sendInitializationCommand(session)
		return
	}
	switch {
	case t.promptIdle() && !t.promptDirty:
	case !t.login.seen || t.folderIntegrationSeen:
		// Once hooks report, only their prompt end authorizes a command.
		if !t.login.local && !t.login.isWorkspaceStep && t.login.hasRemainingSteps() {
			if t.promptStarted && !t.promptIdle() && t.login.seen && t.login.quietWait(now, loginCommandGrace) == 0 {
				state.abortLoginCommands(session, loginAbortAbnormalPrompt)
			} else if !t.login.seen && now-t.login.armedAt >= loginCommandExecTimeout {
				state.abortLoginCommands(session, loginAbortTimeout)
			}
		}
		return
	case t.login.quietWait(now, state.loginQuiet(session)) > 0:
		return
	default:
		if !t.login.local && !t.login.isWorkspaceStep && t.login.hasRemainingSteps() && cmdhistory.PasswordPrompt(t.screen.RowText(t.screen.Cursor().Y)) {
			state.abortLoginCommands(session, loginAbortAbnormalPrompt)
			return
		}
	}
	state.sendInitializationCommand(session)
}

// requestLoginCommandFrames wakes the window for login command deadlines and
// for prompt checks that need time to settle.
func (state *State) requestLoginCommandFrames(canvas *gfx.Canvas) {
	now := state.now()
	for index := range state.sessions {
		session := &state.sessions[index]
		t := session.term
		if t == nil || t.shell == nil || t.ended || t.totpWait != nil {
			continue
		}
		if t.login.running {
			// A silent step still has an execution deadline, even when it is the last one.
			if remaining := t.login.sentAt + loginCommandExecTimeout - now; remaining > 0 {
				canvas.RequestFrameIn(remaining)
			}
		} else if t.login.needsShellPrompt() && t.login.armedAt > 0 && !t.login.paused {
			if remaining := t.login.armedAt + loginCommandExecTimeout - now; remaining > 0 {
				canvas.RequestFrameIn(remaining)
			}
		}
		if t.login.hasNext() && !t.login.paused && !t.login.running && !t.login.waitPrompt && t.login.waitsForPrompt(t) && t.login.armedAt > 0 {
			// The first line waits for the host's prompt: look again once the
			// output has settled, and at the latest when the wait times out.
			if wait := t.login.quietWait(now, loginCommandQuiet); t.login.seen && wait > 0 {
				canvas.RequestFrameIn(wait)
			} else if remaining := t.login.armedAt + loginCommandExecTimeout - now; remaining > 0 {
				canvas.RequestFrameIn(remaining)
			}
			continue
		}
		if t.login.running && t.login.hasNext() && !t.login.local && !t.login.paused && !t.login.useQuietFallback(t) && !t.login.hasExitCode && t.login.seen {
			if grace := t.login.quietWait(now, loginCommandGrace); grace > 0 {
				canvas.RequestFrameIn(grace)
			}
			continue
		}
		if !t.login.hasNext() || t.login.paused || (t.login.waitPrompt && t.login.isWorkspaceStep && !t.login.subshellQuiet) || !t.login.seen || !t.login.useQuietFallback(t) {
			continue
		}
		if t.login.waitPrompt || t.login.running {
			if wait := t.login.quietWait(now, loginCommandQuiet); wait > 0 {
				canvas.RequestFrameIn(wait)
			} else if grace := t.login.quietWait(now, loginCommandGrace); grace > 0 {
				canvas.RequestFrameIn(grace)
			} else if !t.login.running && t.login.dynamicTakeover && t.login.armedAt > 0 {
				if remaining := t.login.armedAt + loginCommandExecTimeout - now; remaining > 0 {
					canvas.RequestFrameIn(remaining)
				}
			}
			continue
		}
		wait := t.login.quietWait(now, state.loginQuiet(session))
		// Once quiet, a protected send needs new output or its deadline.
		if wait > 0 || !t.login.needsShellPrompt() {
			canvas.RequestFrameIn(max(wait, time.Millisecond))
		}
	}
}

// armInitialization freezes the startup commands for this shell, independently of later edits.
func (t *terminal) armInitialization(state *State, session *Session) {
	t.login = loginCommand{}
	t.inheritedLogin = false
	t.loginPassword = loginPasswordWatch{}
	t.stopExpect()
	t.expectGuard = false
	if session != nil {
		session.loginResults = nil
		session.loginAborted = ""
	}
	pending := session.pendingSnippet
	session.pendingSnippet = nil
	if session.host.isWSL() {
		t.login.armLocal(session.host.LoginCommand)
		return
	}
	if session.isLocal() {
		// A local shell's startup command belongs to the shell it runs, whether
		// the tab chose one or the settings' default did; the connection froze
		// that choice when it was made, as it froze the folder. A launch
		// request's command replaces the saved one for this shell only.
		if local, ok := session.conn.(*localConn); ok {
			command := session.localLaunchCommand
			session.localLaunchCommand = ""
			if command == "" {
				if session.host.isLocalShell() && session.host.LoginCommand != "" {
					command = session.host.LoginCommand
				} else {
					command = state.localStartupCommand(local.shell)
				}
			}
			t.login.armLocal(command)
		}
		return
	}
	if session.host.ID == localHostID || !session.host.isSSH() || session.containerCommand != "" {
		return
	}
	// LoginCommand applies to all non-local SSH hosts (including mosh and ET);
	// login steps and workspace commands remain gated by workspaceCommandHost.
	workspaceAllowed := workspaceCommandHost(session.host)
	if workspaceAllowed && session.usesLoginSteps() {
		t.expectGuard = true
		state.armExpect(session)
		return
	}
	if session.host.loginSteps.Command != "" {
		return // enabled after dialing, never interpret menu replies as shell commands
	}
	lines := parseLoginCommands(state.globalLoginFor(session))
	globalCount := len(lines)
	t.inheritedLogin = globalCount > 0
	forEachLoginCommand(session.host.LoginCommand, func(line string) bool {
		lines = append(lines, line)
		return true
	})
	var command WorkspaceCommand
	if workspaceAllowed {
		command = session.workspaceCommand
	}
	switch {
	case len(lines) > 0:
		t.login.armLines(lines, session.host.LoginCommandPolicy)
		t.login.workspace = command.Command
		t.login.loginFirst = command.Command != ""
	case command.Command != "":
		t.login.arm(command.Command)
		t.login.workspace = command.Command
		t.login.isWorkspaceStep = true
	}
	t.login.globalCount = globalCount
	t.login.bound = pending
	if pending != nil || len(lines) > 0 {
		t.login.prompt = compileLoginPrompt(session.host.LoginPrompt)
	}
}

// takeOverInitialization handles input that can start a command line.
// Autofill answers and key-state reports must leave a pending host command
// intact. Once a sequence has started, its own prompt handling takes over.
func (t *terminal) takeOverInitialization() {
	if t.login.next == 0 && !t.login.running && t.login.line != "" && !t.login.isWorkspaceStep {
		t.login.finish()
		return
	}
	t.pauseInitialization()
}

func (t *terminal) pauseInitialization() {
	// Once a person takes over, a deferred send must not land on their line.
	if t.login.needsShellPrompt() && !t.login.running {
		t.login.finish()
		return
	}
	t.login.bound = nil
	if t.login.local {
		t.login = loginCommand{} // never interleave startup with user/assistant input
	} else if t.login.workspace != "" {
		t.login.paused = true
	}
}

func (state *State) sendInitializationCommand(session *Session) {
	t := session.term
	t.login.autofillPrompt = nil
	if t.login.line == "" && t.login.bound != nil {
		state.deliverBoundSnippet(session)
		return
	}
	login := t.login
	singleLine := login.bound == nil && len(login.lines) <= 1 && (login.workspace == "" || !login.loginFirst)
	beforePrompt := ""
	if t.screen != nil {
		beforePrompt = strings.TrimSpace(t.screen.RowText(t.screen.Cursor().Y))
	}
	if !login.local && !login.isWorkspaceStep && !singleLine {
		t.login.snapshotBeforeSend(t)
	}
	if !t.sendAssistant([]byte(login.line + "\r")) {
		t.login.bound = nil
		t.login.paused = true
		if login.local {
			state.showActionWarning(state.messages.SettingsLocalStartupCommand, state.messages.TerminalInput.SendFailed)
		} else if login.workspace != "" {
			state.showActionWarning(state.messages.WorkspaceCommandField, state.messages.TerminalInput.SendFailed)
		} else {
			state.showActionWarning(state.messages.Tools.LoginCommandField, state.messages.TerminalInput.SendFailed)
		}
		return
	}
	if !login.local && !login.isWorkspaceStep {
		// An older list may still contain a password after the account.
		// Never resume its tail at the shell, even on passwordless login.
		if login.next >= login.globalCount && login.next+1 < len(login.lines) && loginAccountPrompt(t.login.beforePrompt) {
			// Only discard the untrusted host lines. A workspace command or
			// bound snippet has its own readiness checks after login.
			t.login.lines = t.login.lines[:login.next+1]
		}
		if sw, ok := parseInteractiveShellSwitch(login.line); ok {
			t.login.subshellQuiet = true
			if sw.remote {
				t.login.remoteShell = true
				t.loginPassword = loginPasswordWatch{}
				t.injection.subshell = subshellInjection{}
			} else if !t.login.remoteShell {
				state.armSubshellInjection(session, sw, login.line, beforePrompt)
			}
		}
	}
	if !login.local && !login.isWorkspaceStep && !t.login.remoteShell && login.next >= login.globalCount && asksLoginPassword(login.line) {
		t.autofill.Forget(loginPasswordRule.ID)
		t.loginPassword.arm(state.now())
	}
	if login.local || login.isWorkspaceStep || singleLine {
		t.login.finish()
		return
	}
	t.login.running = true
	t.login.activeIndex = t.login.next
	t.login.activeLine = login.line
	t.login.sentAt = state.now()
	t.login.armedAt = t.login.sentAt
	t.login.promptVersion = t.promptVersion
	t.login.commandStarted = false
	t.login.hasExitCode = false
	t.login.exitCode = 0
	t.login.outputCaptured = false
	t.login.capturedOutput = ""
	t.login.seen = false
	t.login.next++
	if t.login.next < len(t.login.lines) {
		t.login.line = t.login.lines[t.login.next]
		t.login.waitPrompt = true
	} else if t.login.workspace != "" && t.login.loginFirst {
		t.login.line = t.login.workspace
		t.login.isWorkspaceStep = true
		t.login.waitPrompt = true
	} else {
		t.login.line = ""
		t.login.waitPrompt = true
	}
}
