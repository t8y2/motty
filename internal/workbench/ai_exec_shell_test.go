package workbench

import (
	"errors"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
)

// kindShell is a shell that says which family it is, as real shells do.
type kindShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (shell kindShell) Kind() shellkind.Kind { return shell.kind }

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

func TestTerminalExecTypesWhatTheShellUnderstands(t *testing.T) {
	tests := []struct {
		kind   shellkind.Kind
		prefix string
	}{
		{shellkind.POSIX, "{ hostname\n}; printf"},
		{shellkind.Unknown, "{ hostname\n}; printf"},
		{shellkind.PowerShell, "$global:LASTEXITCODE = 0;"},
	}
	for _, tc := range tests {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		term := state.sessions[0].term
		term.shell = kindShell{shell, tc.kind}
		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
		if err != nil || exec == nil {
			t.Fatalf("%v: beginExec = %v, %v", tc.kind, exec, err)
		}
		if typed := shell.typed(); !strings.HasPrefix(typed, tc.prefix) {
			t.Errorf("%v: typed %q, want it to start with %q", tc.kind, typed, tc.prefix)
		}
	}
}

func TestTerminalExecRefusesAShellItCannotWrapWithoutTypingAnything(t *testing.T) {
	for _, kind := range []shellkind.Kind{shellkind.Cmd, shellkind.Fish, shellkind.Nushell} {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		term := state.sessions[0].term
		term.shell = kindShell{shell, kind}
		_, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
		var unsupported capture.ErrUnsupportedShell
		if !errors.As(err, &unsupported) || unsupported.Kind != kind {
			t.Fatalf("%v: beginExec error = %v, want ErrUnsupportedShell", kind, err)
		}
		if shell.typed() != "" {
			t.Errorf("%v: the command was typed anyway: %q", kind, shell.typed())
		}
		if term.exec != nil {
			t.Errorf("%v: a refused command left an execution waiting", kind)
		}
	}
}

// A Telnet or serial device console has no shell wrapper and no exit status. The
// command must go in exactly as a person would type it, and the prompt coming
// back must end the capture without leaking the prompt into the output.
func TestTerminalExecSendsAConsoleCommandVerbatimAndWaitsForItsPrompt(t *testing.T) {
	model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
		if index == 0 {
			return toolTurn("terminal_exec", `{"command":"hostname"}`)
		}
		return textTurn("collected")
	}}
	state, shell := assistantTestSession(t, model)
	term := state.sessions[0].term
	shell.say("Switch#")
	state.Wake()
	term.shell = kindShell{shell, shellkind.Console}
	shell.onWrite = func(p []byte) {
		command := strings.TrimRight(string(p), "\r\n")
		shell.say("Switch#" + command + "\r\nVersion 1.0\r\nSwitch#")
	}

	ask(state, "collect the device information", agent.ModeAgent)
	pumpUntil(t, state, "the console command to finish", func() bool { return state.ai.run == nil })

	if typed := shell.typed(); typed != "hostname\r" {
		t.Fatalf("typed %q; want the console command and Enter exactly", typed)
	}
	last := model.requests[len(model.requests)-1]
	result := last.Messages[len(last.Messages)-1]
	if result.Role != llm.RoleTool || !strings.Contains(result.Text, "Version 1.0") ||
		!strings.Contains(result.Text, "exit status unknown") {
		t.Fatalf("tool result sent to the model = %+v", result)
	}
	if screen := screenText(state, 0); strings.Contains(screen, "GOPAI_") ||
		strings.Contains(screen, "printf") || strings.Contains(screen, "};") {
		t.Fatalf("a shell wrapper leaked into the device console:\n%s", screen)
	}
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

// The visible terminal must show the command the assistant asked for, not the
// zsh-redrawn capture wrapper.
func TestAssistantExecReplacesAZshRedrawnWrapperEcho(t *testing.T) {
	model := &scriptedModel{turn: func(index int, request llm.Request) []llm.Event {
		if index == 0 {
			return toolTurn("terminal_exec", `{"command":"df -h"}`)
		}
		return textTurn("done")
	}}
	state, shell := assistantTestSession(t, model)
	zshEchoShell(shell)
	ask(state, "check free disk space", agent.ModeAgent)
	pumpUntil(t, state, "the command to finish", func() bool { return state.ai.run == nil })

	screen := screenText(state, 0)
	if !strings.Contains(screen, "df -h") {
		t.Fatalf("the logical command is not visible:\n%s", screen)
	}
	for _, leak := range []string{"GOPAI_", "printf", "};", "cursh>"} {
		if strings.Contains(screen, leak) {
			t.Fatalf("the capture wrapper leaked %q into the terminal:\n%s", leak, screen)
		}
	}
}

func TestAssistantExecWaitsForACleanPromptBeforeTyping(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = false
	term.folderIntegrationSeen = true
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false
	token := term.folderToken
	term.screen.Write([]byte("\x1b]133;A;motty=" + token + "\x07"))
	if !term.promptStarted {
		t.Fatal("PromptStart did not run")
	}
	oldID := term.screen.Row(term.screen.Cursor().Y).ID

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "free -h"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if exec.sent || len(exec.pending) == 0 {
		t.Fatalf("the command was not queued: sent=%v pending=%q", exec.sent, exec.pending)
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("the command was typed before PromptReady: %q", typed)
	}

	term.screen.Write([]byte("\r\n$ \x1b]133;B;motty=" + token + "\x07"))
	if exec.pending != nil || !exec.sent {
		t.Fatalf("the command was not sent at PromptReady: sent=%v pending=%q", exec.sent, exec.pending)
	}
	if typed := shell.typed(); !strings.Contains(typed, "free -h") {
		t.Fatalf("the waiting command was not sent: %q", typed)
	}
	afterID := term.screen.Row(term.screen.Cursor().Y).ID
	if afterID == oldID {
		t.Fatalf("the prompt redraw did not move to a new row: %d", afterID)
	}
	if _, ok := term.aiRows[afterID]; !ok {
		t.Fatalf("the AI gutter was not marked on the row used at send time: %d", afterID)
	}
	if _, ok := term.aiRows[oldID]; ok {
		t.Fatalf("the AI gutter was marked on the row captured before the redraw: %d", oldID)
	}
}

func TestAssistantExecWaitsForAnIntegratedShellToDrawItsPrompt(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = false
	term.folderIntegrationSeen = false
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if exec.sent || len(exec.pending) == 0 {
		t.Fatalf("the command was sent before the shell drew its prompt: sent=%v pending=%q", exec.sent, exec.pending)
	}
	term.exec.pendingDue = term.recordingNow() - 1
	state.failExpiredPendingExec(term)
	if _, err := state.aiExecWait(exec, time.Second, nil); !errors.Is(err, errPromptNotReady) {
		t.Fatalf("aiExecWait error = %v; want errPromptNotReady", err)
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("an early command touched the shell: %q", typed)
	}
}

func TestAssistantExecTypesWithoutWaitingForShellIntegration(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = false
	term.folderIntegrationSeen = false
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if exec.pending != nil || !exec.sent {
		t.Fatalf("an unintegrated shell waited instead of typing: sent=%v pending=%q", exec.sent, exec.pending)
	}
	if typed := shell.typed(); !strings.Contains(typed, "hostname") {
		t.Fatalf("the command was not typed: %q", typed)
	}
}

func TestAssistantExecDoesNotJoinAPartiallyTypedLine(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = true
	term.folderIntegrationSeen = true
	term.promptStarted = true
	term.promptReady = false
	term.promptDirty = true
	term.inputLine = true

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if exec.sent || len(exec.pending) == 0 {
		t.Fatalf("the command was sent into a partially typed line: sent=%v pending=%q", exec.sent, exec.pending)
	}
	term.exec.pendingDue = term.recordingNow() - 1
	state.failExpiredPendingExec(term)
	if _, err := state.aiExecWait(exec, time.Second, nil); !errors.Is(err, errPromptNotReady) {
		t.Fatalf("aiExecWait error = %v; want errPromptNotReady", err)
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("a refused command touched the shell: %q", typed)
	}
}

func TestAssistantExecCancelWhilePendingDoesNotTouchTheLine(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = true
	term.folderIntegrationSeen = true
	term.promptStarted = true
	term.promptReady = false
	term.promptDirty = true
	term.inputLine = true

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	cancel := make(chan struct{})
	close(cancel)
	if _, err := awaitAIExec(t, state, exec, time.Hour, cancel); !errors.Is(err, errPromptNotReady) {
		t.Fatalf("aiExecWait error = %v; want errPromptNotReady", err)
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("cancel touched the shell: %q", typed)
	}
}

// A device changes the prompt text when a command enters another view:
// <Switch> becomes [Switch], [Switch] becomes [Switch-GigabitEthernet1/0/1],
// and so on. The command has returned when that new prompt is on screen even
// though it is not byte-identical to the one it started from.
func TestConsoleExecEndsWhenTheViewChangesThePrompt(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })
	term.shell = kindShell{shell, shellkind.Console}

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "system-view"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	shell.say("system-view\r\n[Switch]")
	result, err := awaitAIExec(t, state, exec, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("aiExecWait: %v", err)
	}
	if result.TimedOut || result.ExitCode != -1 {
		t.Fatalf("result = %+v; want the command to return at the new prompt", result)
	}
	if result.Output != "" {
		t.Fatalf("output = %q; want the prompt kept out of it", result.Output)
	}
	if typed := shell.typed(); strings.Contains(typed, "\x03") {
		t.Fatalf("the command sent an interrupt to the device: %q", typed)
	}
	if screen := screenText(state, 0); !strings.Contains(screen, "[Switch]") {
		t.Fatalf("the new prompt is not on screen:\n%s", screen)
	}
}

// An interrupt to a device console is not a cancel: on some devices it steps
// back a view and on the top-level view it closes the session. A timeout must
// report itself without changing the device's state.
func TestConsoleExecTimeoutDoesNotInterruptTheDevice(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })
	term.shell = kindShell{shell, shellkind.Console}

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "show processes", TimeoutSeconds: 1})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	shell.say("show processes\r\n")
	result, err := awaitAIExec(t, state, exec, time.Second, nil)
	if err != nil {
		t.Fatalf("aiExecWait: %v", err)
	}
	if !result.TimedOut {
		t.Fatalf("result = %+v; want a timeout", result)
	}
	if typed := shell.typed(); strings.Contains(typed, "\x03") {
		t.Fatalf("the timeout interrupted the device: %q", typed)
	}
}

// A paginated command stops at a "--More--" tail with no prompt on screen. The
// console answers the pager so the command can run to its prompt, instead of
// waiting for the timeout and then interrupting the device.
func TestConsoleExecAdvancesDevicePagination(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })
	term.shell = kindShell{shell, shellkind.Console}
	pages := []string{
		"GigabitEthernet1/0/1 up up 1000",
		"GigabitEthernet1/0/2 up up 1000",
		"GigabitEthernet1/0/3 up up 1000",
	}
	page := 0
	shell.onWrite = func(p []byte) {
		switch {
		case strings.HasPrefix(string(p), "display interface brief"):
			shell.say("display interface brief\r\n" + pages[0] + "\r\n  ---- More ----")
		case string(p) == " ":
			page++
			if page < len(pages)-1 {
				shell.say("\r\x1b[K" + pages[page] + "\r\n  ---- More ----")
				return
			}
			shell.say("\r\x1b[K" + pages[page] + "\r\nSwitch#")
		}
	}

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "display interface brief"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	result, err := awaitAIExec(t, state, exec, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("aiExecWait: %v", err)
	}
	if result.TimedOut || result.ExitCode != -1 {
		t.Fatalf("result = %+v; want the command to return at its prompt", result)
	}
	if typed := shell.typed(); typed != "display interface brief\r  " {
		t.Fatalf("typed %q; want the command and one space per page", typed)
	}
	for _, page := range pages {
		if !strings.Contains(result.Output, page) {
			t.Fatalf("output lost %q:\n%s", page, result.Output)
		}
	}
	if strings.Contains(result.Output, "More") {
		t.Fatalf("the pager tail leaked into the output:\n%s", result.Output)
	}
}

func TestConsolePromptMovedBetweenViews(t *testing.T) {
	tests := []struct {
		before, after string
		want          bool
	}{
		{"<Switch>", "[Switch]", true},
		{"<Switch>", "[Switch-GigabitEthernet1/0/1]", true},
		{"[Switch-GigabitEthernet1/0/1]", "[Switch]", true},
		{"R1#", "R1(config)#", true},
		{"R1(config-if)#", "R1(config)#", true},
		{"R1(config)#", "R1(config-router)#", true},
		{"[admin@MikroTik] >", "[admin@MikroTik] /interface>", true},
		{"<Switch>", "Switch uptime is 5 weeks", false},
		{"<Old>", "<New>", false},
		{"Router#", "Router uptime is 5 weeks", false},
	}
	for _, tc := range tests {
		if got := consolePromptMoved(tc.before, tc.after); got != tc.want {
			t.Errorf("consolePromptMoved(%q, %q) = %v; want %v", tc.before, tc.after, got, tc.want)
		}
	}
}

func TestConsolePagerTails(t *testing.T) {
	for _, tail := range []string{"  ---- More ----", "--More--", "---(more 25%)---", "Press any key to continue"} {
		if !consolePagerTail(tail) {
			t.Errorf("consolePagerTail(%q) = false; want a pager tail", tail)
		}
	}
	for _, line := range []string{"<Switch>", "GigabitEthernet1/0/1 up", "More"} {
		if consolePagerTail(line) {
			t.Errorf("consolePagerTail(%q) = true; want an ordinary line", line)
		}
	}
}

func TestConsoleExecRefusesToTypeWithoutAPromptToWaitFor(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	state.sessions[0].term.shell = kindShell{shell, shellkind.Console}
	_, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if !errors.Is(err, errNoConsolePrompt) {
		t.Fatalf("beginExec error = %v; want errNoConsolePrompt", err)
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("typed %q into a terminal with no prompt", typed)
	}
}

// While a command waits for a clean prompt it has not started: what the shell
// prints in the meantime is the user's own, so it must not take the assistant's
// gutter mark, whatever the previous assistant command left behind.
func TestAssistantExecDoesNotMarkTheUsersOutputWhileItWaits(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = false
	term.folderIntegrationSeen = true
	term.promptStarted = false
	term.promptReady = false
	term.promptDirty = false
	term.inputLine = false
	token := term.folderToken
	term.screen.Write([]byte("\x1b]133;A;motty=" + token + "\x07"))

	// An earlier assistant command left its block behind: the mark's front sits
	// where that command ended, above everything the user does from here on.
	term.aiRows = map[uint64]struct{}{}
	term.aiFront = term.cursorLine()
	term.aiGeneration = term.screen.BufferGeneration()

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "free -h"})
	if err != nil || exec == nil || len(exec.pending) == 0 {
		t.Fatalf("beginExec = %v, %v; want a queued command", exec, err)
	}
	shell.say("\r\nthe user's own output\r\nand some more\r\n")
	state.Wake()
	if len(term.aiRows) != 0 {
		t.Fatalf("%d rows took the assistant's mark while the command had not started", len(term.aiRows))
	}
	if typed := shell.typed(); typed != "" {
		t.Fatalf("the command was typed before the prompt was ready: %q", typed)
	}
}

func TestASecondAssistantCommandCanFollowTheFirst(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = true
	term.folderIntegrationSeen = true
	term.promptStarted = true
	term.promptReady = true
	term.promptDirty = false
	term.inputLine = true
	term.submittedLines = 0
	token := term.folderToken

	first, err := state.beginExec(tools.TerminalExecArgs{Command: "echo first"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	term.screen.Write([]byte("\x1b]133;C;motty=" + token + "\x07"))
	term.finishExec(endMarker)
	term.screen.Write([]byte("\x1b]133;D;0;motty=" + token + "\x07"))
	term.screen.Write([]byte("\x1b]133;A;motty=" + token + "\x07$ "))
	term.screen.Write([]byte("\x1b]133;B;motty=" + token + "\x07"))
	if !term.promptIdle() {
		t.Fatalf("the shell is not idle after the first command: submitted=%d dirty=%v ready=%v", term.submittedLines, term.promptDirty, term.promptReady)
	}

	second, err := state.beginExec(tools.TerminalExecArgs{Command: "echo second"})
	if err != nil || second == nil || !second.sent {
		t.Fatalf("second beginExec = %v, %v; want it sent", second, err)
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

// A prompt that carries no marker is proven by the screen, not refused: the
// child shell cannot report its prompt, and the user asked for the command to
// run in it.
func TestAssistantExecRunsInANestedShellWithoutAPromptMarker(t *testing.T) {
	w := newNestedExecWorld(t)
	w.tick(aiPromptQuiet + 100*time.Millisecond)
	if w.term.promptIdle() {
		t.Fatal("the fixture still proves an integrated prompt; it must be a nested shell")
	}
	exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo nested"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if len(exec.pending) != 0 || !exec.sent {
		t.Fatalf("a nested shell's prompt was not proven: pending=%q sent=%v", exec.pending, exec.sent)
	}
	if typed := w.shell.typed(); !strings.Contains(typed, "echo nested") {
		t.Fatalf("the command was not typed: %q", typed)
	}
}

// A nested shell never emits OSC 133;C or 133;D for commands executed inside
// it. Finishing the first command via its completion marker must release the
// submittedLines count that sendAssistant added, otherwise every subsequent
// command fails with errPromptNotReady (#2166).
func TestAssistantExecRunsMultipleCommandsInANestedShell(t *testing.T) {
	w := newNestedExecWorld(t)
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	for _, cmd := range []string{"echo first", "echo second", "echo third"} {
		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: cmd})
		if err != nil || exec == nil {
			t.Fatalf("%q: beginExec = %v, %v", cmd, exec, err)
		}
		if len(exec.pending) != 0 || !exec.sent {
			t.Fatalf("%q: nested prompt not ready: pending=%q sent=%v submitted=%d", cmd, exec.pending, exec.sent, w.term.submittedLines)
		}
		w.term.finishExec(endMarker)
		w.shell.say("\r\nroot@AT:/home/fsec# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)
	}
}

// Even when an integrated shell has commandReporting enabled, a command that
// completes via its marker without a preceding OSC 133;C/D must not leave
// submittedLines stuck above zero and block promptReady on the next prompt.
func TestAssistantExecReleasesSubmittedLineWhenCommandStartIsMissing(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = true
	term.folderIntegrationSeen = true
	term.promptStarted = true
	term.promptReady = true
	term.promptDirty = false
	term.inputLine = true
	term.submittedLines = 0
	token := term.folderToken

	first, err := state.beginExec(tools.TerminalExecArgs{Command: "echo first"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	term.finishExec(endMarker)
	term.screen.Write([]byte("\x1b]133;A;motty=" + token + "\x07$ "))
	term.screen.Write([]byte("\x1b]133;B;motty=" + token + "\x07"))
	if !term.promptIdle() {
		t.Fatalf("shell is not idle after first command without 133;C: submitted=%d ready=%v", term.submittedLines, term.promptReady)
	}

	second, err := state.beginExec(tools.TerminalExecArgs{Command: "echo second"})
	if err != nil || second == nil || !second.sent {
		t.Fatalf("second beginExec = %v, %v; want it sent", second, err)
	}
}

// Releasing the assistant's own submitted line on completion must only remove
// the one line sendAssistant added, preserving any typeahead submitted by the
// user while the command was running.
func TestAssistantExecPreservesUserTypeaheadOnFinish(t *testing.T) {
	w := newNestedExecWorld(t)
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	first, err := w.state.beginExec(tools.TerminalExecArgs{Command: "sleep 1"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	w.state.typed(&w.state.sessions[0], []byte("ls\r"))
	w.term.finishExec(endMarker)
	if w.term.submittedLines != 1 {
		t.Fatalf("submittedLines = %d; want 1 for the user's queued line", w.term.submittedLines)
	}
	w.shell.say("\r\nroot@AT:/home/fsec# ")
	w.state.Wake()
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	second, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo second"})
	if err != nil || second == nil || second.sent || len(second.pending) == 0 {
		t.Fatalf("second beginExec = %v, %v; want queued while user typeahead is pending", second, err)
	}
}

// When a sent command times out in a nested shell and is interrupted with
// Ctrl-C, its submittedLines entry must be released so the next command can run
// once the prompt returns.
func TestAssistantExecReleasesSubmittedLineAfterTimeoutInterrupt(t *testing.T) {
	w := newNestedExecWorld(t)
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	first, err := w.state.beginExec(tools.TerminalExecArgs{Command: "sleep 60"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	w.term.finishExec(endTimeout)
	if w.term.submittedLines != 0 {
		t.Fatalf("submittedLines = %d after timeout interrupt; want 0", w.term.submittedLines)
	}
	w.shell.say("^C\r\nroot@AT:/home/fsec# ")
	w.state.Wake()
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	second, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo recovered"})
	if err != nil || second == nil || !second.sent {
		t.Fatalf("second beginExec = %v, %v; want it sent after interrupt recovery", second, err)
	}
}

// When a second command arrives immediately after the first finishes in a nested
// shell, it waits only for the prompt quiet window and then sends cleanly.
func TestAssistantExecQueuesImmediateSecondNestedCommandUntilPromptSettles(t *testing.T) {
	w := newNestedExecWorld(t)
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	first, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo first"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	w.term.finishExec(endMarker)
	w.shell.say("\r\nroot@AT:/home/fsec# ")
	w.state.Wake()

	second, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo second"})
	if err != nil || second == nil || second.sent || len(second.pending) == 0 {
		t.Fatalf("second beginExec = %v, %v; want queued until quiet window", second, err)
	}
	w.tick(aiPromptQuiet)
	w.state.checkPendingExec(w.term)
	if !second.sent || len(second.pending) != 0 {
		t.Fatalf("second command did not send after quiet window: sent=%v pending=%q err=%v", second.sent, second.pending, second.startErr)
	}
}

// When an integrated shell already reported OSC 133;C for the assistant command,
// finishExec(endMarker) must not decrement submittedLines a second time and
// swallow a command the user queued afterwards.
func TestAssistantExecDoesNotDoubleDecrementAfterCommandStart(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.integrated = true
	term.commandReporting = true
	term.folderIntegrationSeen = true
	term.promptStarted = true
	term.promptReady = true
	term.promptDirty = false
	term.inputLine = true
	term.submittedLines = 0
	token := term.folderToken

	first, err := state.beginExec(tools.TerminalExecArgs{Command: "sleep 1"})
	if err != nil || first == nil || !first.sent {
		t.Fatalf("first beginExec = %v, %v; want it sent", first, err)
	}
	term.screen.Write([]byte("\x1b]133;C;motty=" + token + "\x07"))
	state.typed(&state.sessions[0], []byte("ls\r"))
	term.finishExec(endMarker)
	if term.submittedLines != 1 {
		t.Fatalf("submittedLines = %d after 133;C + user typeahead + endMarker; want 1", term.submittedLines)
	}
}

// A prompt that arrived just now may belong to a program that is still writing,
// so the screen alone proves it only once the terminal has been quiet.
func TestAssistantExecWaitsForANestedPromptToSettle(t *testing.T) {
	w := newNestedExecWorld(t)
	exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo nested"})
	if err != nil || exec == nil || len(exec.pending) == 0 || exec.sent {
		t.Fatalf("beginExec = %v, %v; want a queued command", exec, err)
	}
	w.tick(100 * time.Millisecond)
	w.state.checkPendingExec(w.term)
	if exec.sent {
		t.Fatalf("the command was typed %v after the prompt, before the quiet window", 100*time.Millisecond)
	}
	w.tick(aiPromptQuiet)
	w.state.checkPendingExec(w.term)
	if len(exec.pending) != 0 || !exec.sent {
		t.Fatalf("the nested prompt was not accepted after it settled: pending=%q sent=%v", exec.pending, exec.sent)
	}
}

// A program's own prompt, or a line the user has already begun typing, is not a
// shell waiting for a line: the command must still be refused.
func TestAssistantExecRefusesToTypeAtANestedShellsProgram(t *testing.T) {
	tests := []struct {
		name string
		draw func(w *nestedExecWorld)
	}{
		{"repl prompt", func(w *nestedExecWorld) { w.shell.say(">>> ") }},
		{"partially typed line", func(w *nestedExecWorld) { w.state.typed(&w.state.sessions[0], []byte("rm -rf")) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newNestedExecWorld(t)
			tc.draw(w)
			w.state.Wake()
			typedBefore := w.shell.typed()
			w.tick(aiPromptQuiet + 100*time.Millisecond)
			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo not-here"})
			if err != nil || exec == nil || len(exec.pending) == 0 || exec.sent {
				t.Fatalf("beginExec = %v, %v; want a queued command", exec, err)
			}
			w.tick(aiPromptWait)
			w.state.checkPendingExec(w.term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
			}
			if typed := w.shell.typed(); typed != typedBefore {
				t.Fatalf("the command was typed into a program: %q", typed)
			}
		})
	}
}

func TestShellOpenedClearsIntegratedForUnintegratedLocalShell(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	session := &state.sessions[0]
	session.term.integrated = true
	session.term.folderIntegrationSeen = false
	session.term.promptStarted = false
	session.term.promptReady = false
	session.term.inputLine = false

	state.shellOpened(session, integratedShell{fakeShell: shell, integrated: false}, nil)
	if session.term.integrated {
		t.Fatal("shellOpened left integrated=true for an unintegrated shell")
	}
	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "pwd"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if !exec.sent || len(exec.pending) != 0 {
		t.Fatalf("unintegrated local shell queued instead of sending: sent=%v pending=%q", exec.sent, exec.pending)
	}
}

func TestLocalShellConfigMarksIntegratedOnlyWhenWrapped(t *testing.T) {
	report := sshconn.ShellConfig{IntegrateShell: true, IntegrationToken: "tok"}
	if got := (&localConn{shell: "/bin/zsh"}).shellConfig(report, "darwin"); !got.Integrated {
		t.Fatal("darwin /bin/zsh without user args should be marked Integrated")
	}
	if got := (&localConn{shell: "/bin/zsh", args: []string{"-f"}}).shellConfig(report, "darwin"); got.Integrated {
		t.Fatal("darwin /bin/zsh with user args must not be marked Integrated")
	}
	if got := (&localConn{shell: "/opt/homebrew/bin/fish"}).shellConfig(report, "darwin"); got.Integrated {
		t.Fatal("darwin fish must not be marked Integrated")
	}
}
