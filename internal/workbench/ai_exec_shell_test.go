package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
)

// kindShell is a shell that says which family it is, as real shells do.
type kindShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (shell kindShell) Kind() shellkind.Kind { return shell.kind }

type refuseWriteShell struct{ *fakeShell }

func (refuseWriteShell) Write([]byte) bool { return false }

type aiExecOutcome struct {
	result gate.ExecResult
	err    error
}

func awaitAIExec(t *testing.T, state *State, exec *aiExec, timeout time.Duration, cancel <-chan struct{}) (gate.ExecResult, error) {
	t.Helper()
	done := make(chan aiExecOutcome, 1)
	go func() {
		result, err := state.aiExecWait(exec, timeout, cancel)
		done <- aiExecOutcome{result: result, err: err}
	}()
	var outcome aiExecOutcome
	pumpUntil(t, state, "the assistant command to finish", func() bool {
		select {
		case outcome = <-done:
			return true
		default:
			return false
		}
	})
	return outcome.result, outcome.err
}

// zshEchoShell answers the way an interactive zsh does: it redraws the typed
// wrapper with bracketed-paste toggles and a backspaced brace, prefixes the
// continuation line with its secondary prompt, then prints the completion
// marker itself.
func zshEchoShell(shell *fakeShell) {
	shell.onWrite = func(p []byte) {
		lines := strings.Split(strings.TrimRight(string(p), "\n"), "\n")
		var echo strings.Builder
		for i, line := range lines {
			if i == 0 {
				echo.WriteString("{\b")
			} else {
				echo.WriteString("\r\x1b[0m\x1b[27m\x1b[24m\x1b[Jcursh> \x1b[K\x1b[?2004h")
				if i == len(lines)-1 {
					echo.WriteString("}\b")
				}
			}
			echo.WriteString(strings.TrimSpace(line))
			echo.WriteString("\x1b[?2004l\r\r\n")
		}
		nonce := ""
		fields := strings.Fields(lines[len(lines)-1])
		for i, field := range fields {
			if field == "GOPAI_" && i+1 < len(fields) {
				nonce = fields[i+1]
			}
		}
		shell.say(echo.String() + "out\r\n\r\nGOPAI_" + nonce + "0\r\nPROMPT% ")
	}
}

// zshScrolledEchoShell answers like an interactive zsh on a narrow terminal:
// its single-line editor scrolls each wrapper line sideways and redraws only
// the visible tail behind a '<' marker (issue #4180).
func zshScrolledEchoShell(shell *fakeShell) {
	shell.onWrite = func(p []byte) {
		lines := strings.Split(strings.TrimRight(string(p), "\n"), "\n")
		var echo strings.Builder
		for _, line := range lines {
			line = strings.TrimSpace(line)
			echo.WriteString(line[:20])
			echo.WriteString("\r\x1b[K<")
			echo.WriteString(line[len(line)-24:])
			echo.WriteString("\x1b[?2004l\r\r\n")
		}
		nonce := ""
		fields := strings.Fields(lines[len(lines)-1])
		for i, field := range fields {
			if field == "GOPAI_" && i+1 < len(fields) {
				nonce = fields[i+1]
			}
		}
		shell.say(echo.String() + "out\r\n\r\nGOPAI_" + nonce + "0\r\nPROMPT% ")
	}
}

// The visible terminal must show the whole command even when the shell's line
// editor echoed only a scrolled tail of the long wrapper line.
func TestAssistantExecReplacesAHorizontallyScrolledWrapperEcho(t *testing.T) {
	const command = "echo one two three four five six seven eight nine ten eleven twelve"
	model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
		if index == 0 {
			return toolTurn("terminal_exec", `{"command":"`+command+`"}`)
		}
		return textTurn("done")
	}}
	state, shell := assistantTestSession(t, model)
	zshScrolledEchoShell(shell)
	ask(state, "print the numbers", agent.ModeAgent)
	pumpUntil(t, state, "the command to finish", func() bool { return state.ai.run == nil })

	screen := screenText(state, 0)
	if !strings.Contains(screen, command) {
		t.Fatalf("the whole logical command is not visible:\n%s", screen)
	}
	for _, leak := range []string{"GOPAI_", "printf", "cursh>", "\x1b["} {
		if strings.Contains(screen, leak) {
			t.Fatalf("the capture wrapper leaked %q into the terminal:\n%s", leak, screen)
		}
	}
}

type integratedShell struct {
	*fakeShell
	integrated bool
}

func (shell integratedShell) Integrated() bool { return shell.integrated }

// nestedExecWorld is an integrated terminal that has handed the session to an
// interactive child shell, as "sudo -s" does: the parent reported the command
// start, the child drew its own prompt, and no marker follows (#2152).
type nestedExecWorld struct {
	state *State
	shell *fakeShell
	term  *terminal
	now   time.Duration
}

func newNestedExecWorld(t *testing.T) *nestedExecWorld {
	t.Helper()
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	w := &nestedExecWorld{state: state, shell: shell, term: state.sessions[0].term, now: time.Second}
	state.options.Now = func() time.Duration { return w.now }
	session := &state.sessions[0]
	w.term.integrated = true
	w.term.folderIntegrationSeen = true
	w.term.commandReporting = true
	w.term.promptStarted = true
	w.term.promptReady = true
	shell.say("sudo -s\r\n" + folderSyncMarker(session, "C") + "root@AT:/home/fsec# ")
	state.Wake()
	return w
}

func (w *nestedExecWorld) tick(d time.Duration) { w.now += d }

// integratedExecWorld is an integrated shell with real OSC 133 A/B/C/D
// markers, a controllable monotonic clock, and an arbitrary prompt shape.
type integratedExecWorld struct {
	state  *State
	shell  *fakeShell
	term   *terminal
	prompt string
	now    time.Duration
}

func newIntegratedExecWorld(t *testing.T, prompt string) *integratedExecWorld {
	t.Helper()
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	w := &integratedExecWorld{state: state, shell: shell, term: state.sessions[0].term, prompt: prompt, now: time.Second}
	state.options.Now = func() time.Duration { return w.now }
	session := &state.sessions[0]
	w.term.integrated = true
	w.term.commandReporting = true
	w.term.folderIntegrationSeen = true
	w.term.promptStarted = false
	w.term.promptReady = false
	w.term.promptDirty = false
	w.term.submittedLines = 0
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + prompt + folderSyncMarker(session, "B"))
	state.Wake()
	if !w.term.promptIdle() {
		t.Fatalf("fixture did not reach promptIdle: ready=%v started=%v dirty=%v sub=%d", w.term.promptReady, w.term.promptStarted, w.term.promptDirty, w.term.submittedLines)
	}
	return w
}

func (w *integratedExecWorld) tick(d time.Duration) { w.now += d }

func (w *integratedExecWorld) finishToPrompt() {
	session := &w.state.sessions[0]
	w.shell.say("\x1b]133;D;0;motty=" + w.term.folderToken + "\x07" +
		folderSyncMarker(session, "A") + w.prompt + folderSyncMarker(session, "B"))
	w.state.Wake()
}

func TestAssistantExecKeepsOutputAfterAptProgress(t *testing.T) {
	// The two echoed wrapper lines and six output lines precede apt's
	// first scroll region. The shell resumes output before clearing it.
	state, shell := assistantTestSession(t, &scriptedModel{})
	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "echo hello"})
	if err != nil || !exec.sent {
		t.Fatalf("beginExec: %v", err)
	}
	wrapped := shell.typed()
	_, tail, ok := strings.Cut(wrapped, "GOPAI_ ")
	nonce, _, found := strings.Cut(tail, " ")
	if !ok || !found || len(nonce) != 16 {
		t.Fatalf("unexpected wrapper: %q", wrapped)
	}
	lines := strings.Repeat("line\r\n", 6)
	const bar = "\x1b7\x1b[1;7r\x1b[8;1f\x1b[42mProgress: [ 72%] \x1b[49m\x1b8"
	shell.say(strings.ReplaceAll(wrapped, "\n", "\r\n") + lines + "configure?" + bar)
	state.Wake()
	shell.say("\r\nunpacking\r\nsetting up\r\nGOPAI_" + nonce[:7])
	state.Wake()
	if exec.tap.Result().Done {
		t.Fatal("partial marker completed the command")
	}
	if view := screenText(state, 0); !strings.Contains(view, "Progress: [ 72%]") || !strings.Contains(view, "setting up") {
		t.Fatalf("missing progress or output on screen: %q", view)
	}
	shell.say(nonce[7:] + "42\r\n$ ")
	state.Wake()
	got, err := awaitAIExec(t, state, exec, 100*time.Millisecond, nil)
	want := strings.Repeat("line\n", 6) + "configure?\nunpacking\nsetting up"
	if err != nil || got.TimedOut || got.ExitCode != 42 || got.Output != want || strings.Contains(shell.typed(), "\x03") {
		t.Fatalf("result=%+v err=%v want=%q input=%q", got, err, want, shell.typed())
	}
}

func TestAssistantExecRedrawnMarkerDoesNotInterrupt(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{})
	// JumpServer Koko writes changed rows at column one, padded to width.
	pad := func(text string) string {
		return text + strings.Repeat(" ", max(0, 68-displayCells(text)))
	}
	row := func(y int, text string) string {
		return fmt.Sprintf("\x1b[%d;1H\x1b[0m\x1b[2K%s", y, pad(text))
	}
	const start = "\x1b[?25l\x1b[?6l\x1b[r\x1b[0m"
	footer := "\x1b[0m\x1b[?6l\x1b[1;22r\x1b[23;1H\x1b[2K" + pad("") +
		"\x1b[24;1H\x1b[2K" + pad("ctrl+b:会话窗口(1/9)") + "\x1b[4;1H\x1b[?25h"
	for _, cmd := range []string{"echo hello", "uptime"} {
		before := len(shell.typed())
		exec, err := state.beginExec(tools.TerminalExecArgs{Command: cmd})
		if err != nil || !exec.sent {
			t.Fatalf("beginExec(%q) = %v, %v", cmd, exec, err)
		}
		wrapped := shell.typed()[before:]
		lines := strings.Split(wrapped, "\n")
		_, tail, ok := strings.Cut(wrapped, "GOPAI_ ")
		if !ok || len(lines) < 2 {
			t.Fatalf("unexpected wrapper: %q", wrapped)
		}
		nonce, _, _ := strings.Cut(tail, " ")
		for _, frame := range []string{
			row(2, lines[0]) + row(3, "> "+lines[1]) + row(4, "进度 10%"),
			row(4, "进度 100%") + row(5, "out"),
		} {
			shell.say(start + frame + footer)
			state.Wake()
			if got := exec.tap.Result(); got.Done || strings.Contains(got.Output, "会话窗口") {
				t.Fatalf("%s before marker: %+v", cmd, got)
			}
		}
		shell.say(start + row(6, "GOPAI_"+nonce+"0") + row(7, "$ ") + footer)
		state.Wake()
		result, err := awaitAIExec(t, state, exec, 100*time.Millisecond, nil)
		if err != nil || result.TimedOut || result.ExitCode != 0 || result.Output != "进度 100%\nout" || strings.Contains(shell.typed(), "\x03") {
			t.Fatalf("%s: result=%+v err=%v input=%q", cmd, result, err, shell.typed())
		}
	}
}

// A timed-out command on a shell without prompt markers must not let the next
// assistant command type into the program still stopping or restoring its
// terminal. The next command waits for the screen to prove a clean prompt.
func TestAssistantExecWaitsForPromptAfterTimeoutOnUnintegratedShell(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	term.integrated = false
	term.folderIntegrationSeen = false
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false

	first, err := state.beginExec(tools.TerminalExecArgs{Command: "sleep 60"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	result, err := awaitAIExec(t, state, first, time.Millisecond, nil)
	if err != nil || !result.TimedOut {
		t.Fatalf("first aiExecWait = %+v, %v; want a timeout", result, err)
	}
	if !term.execUnsettled {
		t.Fatal("timeout did not mark the shell as unsettled")
	}
	if got := strings.Count(shell.typed(), "\x03"); got != 1 {
		t.Fatalf("interrupt count = %d; want 1", got)
	}
	typedBefore := len(shell.typed())

	second, err := state.beginExec(tools.TerminalExecArgs{Command: "echo after"})
	if err != nil || second == nil {
		t.Fatalf("second beginExec = %v, %v", second, err)
	}
	if second.sent || len(second.pending) == 0 {
		t.Fatalf("second command was typed before a clean prompt was proven: sent=%v pending=%q", second.sent, second.pending)
	}
	if got := len(shell.typed()); got != typedBefore {
		t.Fatalf("waiting command wrote %q into a stopping shell", shell.typed()[typedBefore:])
	}
	// Silence after an interrupt is not proof of a prompt: the program may
	// still be running without printing anything.
	now += aiPromptQuiet + 100*time.Millisecond
	state.checkPendingExec(term)
	if second.sent {
		t.Fatal("quiet after an interrupt was mistaken for a clean prompt")
	}

	shell.say("^C\r\nroot@host:~# ")
	state.Wake()
	now += aiPromptQuiet + 100*time.Millisecond
	state.checkPendingExec(term)
	if !second.sent || len(second.pending) != 0 || second.startErr != nil {
		t.Fatalf("second command did not send once the prompt returned: sent=%v pending=%q err=%v", second.sent, second.pending, second.startErr)
	}
	if typed := shell.typed()[typedBefore:]; !strings.Contains(typed, "echo after") {
		t.Fatalf("typed %q; want the second command", typed)
	}
}

// Raw input belongs to a device console. A shell refuses it so keys cannot
// interleave with a command that is still stopping.
func TestTerminalSendRefusesShellAndKeepsDeviceConsole(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	send := func(args tools.TerminalSendArgs) (int, error) {
		t.Helper()
		type outcome struct {
			sent int
			err  error
		}
		done := make(chan outcome, 1)
		go func() {
			sent, err := state.ai.backend.Send(context.Background(), args)
			done <- outcome{sent, err}
		}()
		var out outcome
		pumpUntil(t, state, "terminal_send to return", func() bool {
			select {
			case out = <-done:
				return true
			default:
				return false
			}
		})
		return out.sent, out.err
	}

	term.shell = kindShell{shell, shellkind.POSIX}
	if sent, err := send(tools.TerminalSendArgs{Data: "\x03", Enter: true}); !errors.Is(err, errTerminalSendShell) || sent != 0 {
		t.Fatalf("Send in a shell = %d, %v; want errTerminalSendShell", sent, err)
	} else if !strings.Contains(err.Error(), "Network device CLI") {
		t.Fatalf("errTerminalSendShell = %q; want mention of Network device CLI for SSH devices", err.Error())
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("refused raw input reached the shell: %q", typed)
	}

	term.shell = kindShell{shell, shellkind.Console}
	if sent, err := send(tools.TerminalSendArgs{Data: "\x03", Enter: true}); err != nil || sent != 2 {
		t.Fatalf("Send on a console = %d, %v; want two bytes", sent, err)
	}
	if typed := shell.typed(); typed != "\x03\r" {
		t.Fatalf("console typed %q; want the raw Ctrl-C and Enter", typed)
	}
}

func TestSSHDeviceConsoleHandlesProprietaryPromptWithoutWrapping(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	session := &state.sessions[0]
	session.host.DeviceConsole = true
	session.deviceConsole = true
	term := session.term
	term.shell = kindShell{shell, shellkind.Console}
	term.integrated = false
	shell.say("Logged in as administrator - admin\r\nVSG-XXXX:/> ")
	state.Wake()

	shell.onWrite = func(p []byte) {
		if strings.Contains(string(p), "GOPAI_") || strings.Contains(string(p), "{ ") {
			t.Errorf("device console received POSIX wrapper: %q", string(p))
		}
		if string(p) == "show version\r" {
			shell.say("show version\r\nVSG OS 1.0\r\nVSG-XXXX:/> ")
		}
	}
	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "show version"})
	if err != nil || exec == nil || !exec.sent {
		t.Fatalf("beginExec = %v, %v; want sent", exec, err)
	}
	res, err := awaitAIExec(t, state, exec, time.Second, nil)
	if err != nil || res.TimedOut || !strings.Contains(res.Output, "VSG OS 1.0") {
		t.Fatalf("result = %+v, %v; want clean device output", res, err)
	}

	// Timeout on a device console must not send Ctrl-C or lock execUnsettled.
	shell.onWrite = nil
	typedBefore := shell.typed()
	hung, err := state.beginExec(tools.TerminalExecArgs{Command: "hang"})
	if err != nil || hung == nil || !hung.sent {
		t.Fatalf("hung beginExec = %v, %v; want sent", hung, err)
	}
	if res, err := awaitAIExec(t, state, hung, time.Millisecond, nil); err != nil || !res.TimedOut {
		t.Fatalf("hung wait = %+v, %v; want timeout", res, err)
	}
	if term.execUnsettled {
		t.Fatal("device console timeout marked execUnsettled")
	}
	if got := shell.typed()[len(typedBefore):]; strings.Contains(got, "\x03") || strings.Contains(got, "GOPAI_") {
		t.Fatalf("device console received %q; want raw command without Ctrl-C or wrapper", got)
	}

	// In-app terminal_send accepts raw input on an SSH device console.
	done := make(chan error, 1)
	go func() {
		_, err := state.ai.backend.Send(context.Background(), tools.TerminalSendArgs{Data: "?"})
		done <- err
	}()
	pumpUntil(t, state, "in-app terminal_send", func() bool {
		select {
		case err = <-done:
			return true
		default:
			return false
		}
	})
	if err != nil || !strings.HasSuffix(shell.typed(), "?") {
		t.Fatalf("in-app Send err=%v typed=%q; want raw '?'", err, shell.typed())
	}
}

// A timed-out command waits briefly for the shell prompt before the tool call
// returns, like terminal_stop, so the next assistant action is less likely to
// arrive while the shell is still stopping the command.
func TestAssistantExecTimeoutWaitsForPromptBeforeReturning(t *testing.T) {
	w := newIntegratedExecWorld(t, "root@host:~# ")
	exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "sleep 60"})
	if err != nil || exec == nil || !exec.sent {
		t.Fatalf("beginExec = %v, %v; want it sent", exec, err)
	}
	done := make(chan aiExecOutcome, 1)
	go func() {
		result, err := w.state.aiExecWait(exec, time.Millisecond, nil)
		done <- aiExecOutcome{result: result, err: err}
	}()
	pumpUntil(t, w.state, "the timeout to interrupt the command", func() bool {
		return w.term.exec == nil && w.term.promptWait != nil
	})
	select {
	case out := <-done:
		t.Fatalf("aiExecWait returned before the prompt came back: %+v", out)
	default:
	}
	w.finishToPrompt()
	var out aiExecOutcome
	pumpUntil(t, w.state, "the timeout result after the prompt returned", func() bool {
		select {
		case out = <-done:
			return true
		default:
			return false
		}
	})
	if out.err != nil || !out.result.TimedOut {
		t.Fatalf("aiExecWait = %+v, %v; want a timeout after the prompt", out.result, out.err)
	}
}

func TestAssistantExecTwoLineBareGTPrompt(t *testing.T) {
	accepted := []struct {
		name   string
		cols   int
		screen string
	}{
		{
			name:   "brainy default prompt",
			cols:   100,
			screen: "[root@Beelink] [/opt/cursor] ○                                                     [13:32:23]\r\n> ",
		},
		{
			name:   "brainy local prompt with exit code",
			cols:   100,
			screen: "root@host [/opt/cursor] ○                                                         [13:32:23]\r\n130 > ",
		},
		{
			name:   "brainy prompt with battery percent",
			cols:   100,
			screen: "[root@Beelink] [/opt/cursor] ○                                              100% [13:32:23]\r\n> ",
		},
		{
			name:   "brainy prompt with bracketed battery and ruby",
			cols:   100,
			screen: "[root@Beelink] [/opt/cursor] ○                                 [rb-3.2.0] [85+] [13:32:23]\r\n> ",
		},
		{
			name:   "brainy prompt with git status and venv",
			cols:   100,
			screen: "[root@Beelink] [/opt/cursor] ± feat/foo ↑1 ↓2 ?:1 U:1 S:1 ✗ [(venv)] [13:32:23]\r\n> ",
		},
		{
			name:   "brainy tracked branch with stash and status counts",
			cols:   110,
			screen: "[ops@prod] [/srv] ± feat/foo → origin/main ↑1 ↓2 {3} S:1 U:2 ?:3 ✗ [py-3.12.1] [t:2] [13:32:23] [85+]\r\n> ",
		},
		{
			name:   "brainy clean git branch without clock",
			cols:   100,
			screen: "[ops@prod] [/srv] ± main ✓\r\n> ",
		},
		{
			name:   "brainy prompt with clock hidden",
			cols:   100,
			screen: "[root@Beelink] [/opt/cursor] ○\r\n> ",
		},
		{
			name:   "brainy prompt with scm hidden",
			cols:   100,
			screen: "[root@Beelink] [/opt/cursor] [13:32:23]\r\n> ",
		},
		{
			name:   "brainy header with secret-like cwd",
			cols:   100,
			screen: "[user@host] [/home/dev/tokenizer] ○                                                 [13:32:23]\r\n> ",
		},
		{
			name:   "brainy header with spaced directory",
			cols:   100,
			screen: "[user@host] [/opt/my app/src] ○                                                     [13:32:23]\r\n> ",
		},
		{
			name:   "p10k lean wrapped header",
			cols:   40,
			screen: "~ ------------------------------------ with root@Fedora-Yui | at 18:54:03\r\n> ",
		},
		{
			name:   "p10k lean with branch and duration",
			cols:   100,
			screen: "~/app ---------------------------------- on main | took 3s | via v20.11.0 | at 18:54:03\r\n> ",
		},
	}
	for _, tc := range accepted {
		t.Run("accept/"+tc.name, func(t *testing.T) {
			state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
			term := state.sessions[0].term
			term.screen.Resize(tc.cols, 24)
			term.shell = kindShell{shell, shellkind.POSIX}
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			term.integrated = false
			term.folderIntegrationSeen = false
			term.promptStarted = false
			term.promptReady = false
			term.promptDirty = false
			term.inputLine = false

			first, err := state.beginExec(tools.TerminalExecArgs{Command: "sleep 60"})
			if err != nil || first == nil || !first.sent {
				t.Fatalf("first beginExec = %v, %v; want sent", first, err)
			}
			if res, err := awaitAIExec(t, state, first, time.Millisecond, nil); err != nil || !res.TimedOut {
				t.Fatalf("first wait = %+v, %v; want timeout", res, err)
			}
			typedBefore := len(shell.typed())
			shell.say("^C\r\n" + tc.screen)
			state.Wake()
			// Scroll back to verify LiveLogicalLineAbove reads the live screen, not ViewLine.
			term.screen.Scroll(5)

			second, err := state.beginExec(tools.TerminalExecArgs{Command: "echo PREVIEW_READY"})
			if err != nil || second == nil {
				t.Fatalf("second beginExec = %v, %v", second, err)
			}
			now += aiPromptQuiet + 100*time.Millisecond
			state.checkPendingExec(term)
			if !second.sent || len(second.pending) != 0 || second.startErr != nil {
				t.Fatalf("second command did not send on %q: sent=%v pending=%d err=%v", tc.name, second.sent, len(second.pending), second.startErr)
			}
			if typed := shell.typed()[typedBefore:]; !strings.Contains(typed, "echo PREVIEW_READY") {
				t.Fatalf("typed %q; want echo PREVIEW_READY", typed)
			}
		})
	}

	t.Run("accept/nested integrated brainy prompt", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.term.shell = kindShell{w.shell, shellkind.POSIX}
		w.shell.say("sudo -s\r\n[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n> ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo PREVIEW_READY"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("nested brainy beginExec = %v, %v; want sent immediately", exec, err)
		}
	})

	rejected := []struct {
		name   string
		kind   shellkind.Kind
		screen string
	}{
		{"bracketed yes no question", shellkind.POSIX, "[Y / N]\r\n> "},
		{"bracketed progress fraction", shellkind.POSIX, "[1 / 3]\r\n> "},
		{"bracketed http route", shellkind.POSIX, "[GET /health]\r\n> "},
		{"bracketed action path", shellkind.POSIX, "[Delete /tmp/foo]\r\n> "},
		{"standalone bracketed path", shellkind.POSIX, "[/opt/cursor]\r\n> "},
		{"standalone bracketed health path", shellkind.POSIX, "[/health]\r\n> "},
		{"standalone bracketed tilde path", shellkind.POSIX, "[~/config]\r\n> "},
		{"standalone bracketed host and path", shellkind.POSIX, "[Beelink /opt/cursor]\r\n> "},
		{"bare path output before read prompt", shellkind.POSIX, "/tmp\r\n> "},
		{"bare tilde output before read prompt", shellkind.POSIX, "~\r\n> "},
		{"bare user host without prompt structure", shellkind.POSIX, "root@host\r\n> "},
		{"single-line user host path without prompt terminator", shellkind.POSIX, "root@host:/tmp\r\n> "},
		{"brainy user host path without scm or clock", shellkind.POSIX, "[root@host] [/opt/cursor]\r\n> "},
		{"local brainy user host path without scm or clock", shellkind.POSIX, "root@host [/login]\r\n> "},
		{"brainy header with spaced slash in dir", shellkind.POSIX, "[root@host] [/ Y / N] ○ [13:32:23]\r\n> "},
		{"brainy header with choice bracket before clock", shellkind.POSIX, "[root@host] [/opt/cursor] [Y / N] [13:32:23]\r\n> "},
		{"brainy header with slash bracket before clock", shellkind.POSIX, "[root@host] [/opt/cursor] [GET /health] [13:32:23]\r\n> "},
		{"brainy header with prose after none scm symbol", shellkind.POSIX, "[root@host] [/opt/cursor] ○ Enter choice [13:32:23]\r\n> "},
		{"brainy SCM question before clock", shellkind.POSIX, "[ops@prod] [/srv] ± main Delete deployment? [13:32:23]\r\n> "},
		{"brainy SCM prose before clock", shellkind.POSIX, "[ops@prod] [/srv] ± Enter choice [13:32:23]\r\n> "},
		{"brainy SCM arbitrary text before checkmark", shellkind.POSIX, "[ops@prod] [/srv] ± main Choose action ✓ [13:32:23]\r\n> "},
		{"brainy SCM missing state", shellkind.POSIX, "[ops@prod] [/srv] ± main [13:32:23]\r\n> "},
		{"brainy options before clock", shellkind.POSIX, "[ops@prod] [/srv] [Yes] [No] [13:32:23]\r\n> "},
		{"brainy options after SCM", shellkind.POSIX, "[ops@prod] [/srv] ± main ✓ [Y] [N] [13:32:23]\r\n> "},
		{"brainy repeated environment labels", shellkind.POSIX, "[ops@prod] [/srv] [(Yes)] [(No)] [13:32:23]\r\n> "},
		{"brainy arbitrary label", shellkind.POSIX, "[ops@prod] [/srv] [Confirm] [13:32:23]\r\n> "},
		{"brainy header with invalid clock hour", shellkind.POSIX, "[root@host] [/opt/cursor] ○ [24:00:00]\r\n> "},
		{"brainy header with trailing text after clock", shellkind.POSIX, "[root@host] [/opt/cursor] ○ [13:32:23] extra\r\n> "},
		{"brainy header with token segment before clock", shellkind.POSIX, "[root@host] [/opt/cursor] [token] [13:32:23]\r\n> "},
		{"bracketed user host with password prompt", shellkind.POSIX, "[root@host] Enter your password\r\n> "},
		{"brainy header with password prompt before clock", shellkind.POSIX, "[root@host] [/home/dev] Enter your password [13:32:23]\r\n> "},
		{"brainy header with bracketed password before clock", shellkind.POSIX, "[root@host] [/home/dev] [Enter your password] [13:32:23]\r\n> "},
		{"p10k header with password prompt before clock", shellkind.POSIX, "~/app --- Enter your password at 18:54:03\r\n> "},
		{"p10k header with password prompt before with", shellkind.POSIX, "~/app --- Enter your password with root@host\r\n> "},
		{"p10k header with prose before clock", shellkind.POSIX, "~/app --- Confirm action at 18:54:03\r\n> "},
		{"p10k header with choice bracket before clock", shellkind.POSIX, "~/app --- [Y / N] at 18:54:03\r\n> "},
		{"p10k choice in branch position", shellkind.POSIX, "~/app --- on [Confirm] | at 18:54:03\r\n> "},
		{"p10k question in host position", shellkind.POSIX, "~/app --- with user@host? | at 18:54:03\r\n> "},
		{"p10k header with spaces in dir", shellkind.POSIX, "/tmp Enter choice --- at 18:54:03\r\n> "},
		{"p10k header with invalid clock hour", shellkind.POSIX, "~/app --- at 24:00:00\r\n> "},
		{"bracketed user host with arbitrary text", shellkind.POSIX, "[root@host] waiting for input\r\n> "},
		{"single-line bash PS2 no space after dollar", shellkind.POSIX, "user@host:~$cat <<EOF\r\n> "},
		{"single-line bash PS2 hash", shellkind.POSIX, "root@host:~# echo \"hello\r\n> "},
		{"single-line bash PS2 bracket dollar", shellkind.POSIX, "[root@Beelink] $ for x in 1 2; do\r\n> "},
		{"single-line zsh PS2 percent", shellkind.POSIX, "~ % cat <<EOF\r\n> "},
		{"single-line custom gt prompt PS2", shellkind.POSIX, "root@host> echo \"hello\r\n> "},
		{"bare gt without header", shellkind.POSIX, "> "},
		{"node repl banner", shellkind.POSIX, "Welcome to Node.js v22.0.0.\r\nType \".help\" for more information.\r\n> "},
		{"log timestamp header", shellkind.POSIX, "[2026-12-29 13:32:23] Enter choice\r\n> "},
		{"slash-dated log timestamp header", shellkind.POSIX, "[2026/12/29 13:32:23] Enter choice\r\n> "},
		{"slash date bracket header", shellkind.POSIX, "[12/29/2026]\r\n> "},
		{"question header", shellkind.POSIX, "[root@host] Continue? [Y/n]:\r\n> "},
		{"trailing backslash header", shellkind.POSIX, "root@host:/tmp \\\r\n> "},
		{"zero exit code prefix", shellkind.POSIX, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n0 > "},
		{"leading zero exit code prefix", shellkind.POSIX, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n01 > "},
		{"exit code without space", shellkind.POSIX, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n130> "},
		{"double gt prompt", shellkind.POSIX, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n>> "},
		{"out of range exit code", shellkind.POSIX, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n999 > "},
		{"non-numeric prefix", shellkind.POSIX, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\nfoo > "},
		{"explicit powershell kind", shellkind.PowerShell, "[root@Beelink] [/opt/cursor] ○ [13:32:23]\r\n> "},
	}
	for _, tc := range rejected {
		checkRejected := func(t *testing.T, quiet bool) {
			state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
			term := state.sessions[0].term
			term.shell = kindShell{shell, tc.kind}
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			term.integrated = true
			term.folderIntegrationSeen = true
			term.commandReporting = true
			term.execUnsettled = false
			shell.say(folderSyncMarker(&state.sessions[0], "C") + tc.screen)
			state.Wake()
			if quiet {
				now += aiPromptQuiet + 100*time.Millisecond
			}
			typedBefore := shell.typed()
			exec, err := state.beginExec(tools.TerminalExecArgs{Command: "echo SHOULD_NOT_SEND"})
			if err != nil || exec == nil {
				t.Fatalf("beginExec = %v, %v", exec, err)
			}
			if exec.sent || len(exec.pending) == 0 || shell.typed() != typedBefore {
				t.Fatalf("beginExec sent on %q: sent=%v pending=%d bytes=%d", tc.name, exec.sent, len(exec.pending), len(shell.typed())-len(typedBefore))
			}
			now += aiPromptQuiet + 100*time.Millisecond
			state.checkPendingExec(term)
			if exec.sent || len(exec.pending) == 0 {
				t.Fatalf("checkPendingExec sent on %q: sent=%v pending=%d bytes=%d", tc.name, exec.sent, len(exec.pending), len(shell.typed())-len(typedBefore))
			}
			if got := shell.typed(); got != typedBefore {
				t.Fatalf("shell received bytes %q for %q; want none", got[len(typedBefore):], tc.name)
			}
			now += aiPromptWait + 100*time.Millisecond
			state.failExpiredPendingExec(term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("expired startErr = %v for %q; want errPromptNotReady", exec.startErr, tc.name)
			}
			if got := shell.typed(); got != typedBefore {
				t.Fatalf("shell received bytes %q after expiry for %q; want none", got[len(typedBefore):], tc.name)
			}
		}
		// Check both admission paths. An early request waits for quiet and
		// must still reject the same screen when the pending timer fires.
		t.Run("reject/"+tc.name, func(t *testing.T) { checkRejected(t, true) })
		t.Run("pending/"+tc.name, func(t *testing.T) { checkRejected(t, false) })
	}
}
