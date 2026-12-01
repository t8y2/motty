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
)

// kindShell is a shell that says which family it is, as real shells do.
type kindShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (shell kindShell) Kind() shellkind.Kind { return shell.kind }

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
	done := make(chan gate.ExecResult, 1)
	go func() { done <- state.aiExecWait(exec, 5*time.Second, nil) }()
	var result gate.ExecResult
	pumpUntil(t, state, "the console command to return at the new prompt", func() bool {
		select {
		case result = <-done:
			return true
		default:
			return false
		}
	})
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
	done := make(chan gate.ExecResult, 1)
	go func() { done <- state.aiExecWait(exec, time.Second, nil) }()
	var result gate.ExecResult
	pumpUntil(t, state, "the console command to time out", func() bool {
		select {
		case result = <-done:
			return true
		default:
			return false
		}
	})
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
	done := make(chan gate.ExecResult, 1)
	go func() { done <- state.aiExecWait(exec, 5*time.Second, nil) }()
	var result gate.ExecResult
	pumpUntil(t, state, "the paginated console command to finish", func() bool {
		select {
		case result = <-done:
			return true
		default:
			return false
		}
	})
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
