package workbench

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/agent"
	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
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

// A board that prints an asynchronous kernel record after its prompt is still
// idle at that prompt; the record must not hide it from terminal_exec.
func TestConsoleExecFindsThePromptAboveKernelLogs(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.shell = kindShell{shell, shellkind.Console}
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })
	// printk starts its first record on the prompt's line and continues below.
	shell.say("[   48.035383] usb 1-1: new high-speed USB device\r\n[   48.035383] usb 1-1: New USB device found\r\n")
	pumpUntil(t, state, "the kernel records", func() bool { return strings.Contains(screenText(state, 0), "New USB device found") })
	shell.onWrite = func(p []byte) {
		shell.say("Switch#" + strings.TrimRight(string(p), "\r\n") + "\r\nVersion 1.0\r\nSwitch#")
	}

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v; want the prompt above the kernel records", exec, err)
	}
	result, err := awaitAIExec(t, state, exec, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("aiExecWait: %v", err)
	}
	if result.TimedOut || !strings.Contains(result.Output, "Version 1.0") {
		t.Fatalf("result = %+v; want the command's output", result)
	}
	if typed := shell.typed(); typed != "hostname\r" {
		t.Fatalf("typed %q; want the console command and Enter exactly", typed)
	}
}

// printk can also land after the prompt that ended a command. The command is
// done at the prompt above those records, not at the last line on screen.
func TestConsoleExecEndsAtThePromptAboveKernelLogs(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.shell = kindShell{shell, shellkind.Console}
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "display clock"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	shell.say("display clock\r\n10:04:05\r\nSwitch#\r\n[   52.5] usb 1-1: new device\r\n[   52.6] usb 1-1: found\r\n")
	result, err := awaitAIExec(t, state, exec, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("aiExecWait: %v", err)
	}
	if result.TimedOut || !strings.Contains(result.Output, "10:04:05") {
		t.Fatalf("result = %+v; want the command to return at the prompt above the logs", result)
	}
}

// A command can replace the whole environment: reboot the board, then leave it
// in an initramfs whose prompt shares no text with the old one. The command
// ends when that new prompt is drawn.
func TestConsoleExecEndsAtAPromptThatChangedCompletely(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.shell = kindShell{shell, shellkind.Console}
	shell.say("root@kylin-v10sp1:/#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "kylin-v10sp1") })

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "reboot", TimeoutSeconds: 5})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	shell.say("reboot\r\n[    0.000000] Booting Linux on physical CPU 0x0\r\n[    1.234567] initramfs: mounted rootfs\r\nlocalhost:/#")
	result, err := awaitAIExec(t, state, exec, 5*time.Second, nil)
	if err != nil {
		t.Fatalf("aiExecWait: %v", err)
	}
	if result.TimedOut || !strings.Contains(result.Output, "Booting Linux") {
		t.Fatalf("result = %+v; want the command to return at the new prompt", result)
	}
}

// A console job has no prompt markers to report; after a stop or a timeout its
// readiness must come from the screen, or every such job says "unconfirmed".
func TestConsoleJobReportsReadyFromTheScreen(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.shell = kindShell{shell, shellkind.Console}
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })

	job := &aiJob{t: term, state: gate.JobCancelled}
	if got := job.terminalState(); got != gate.TerminalReady {
		t.Fatalf("terminal_ready = %q; want ready at the device's prompt", got)
	}
	shell.say("\r\nWaiting for a neighbour...\r\n")
	pumpUntil(t, state, "the device output", func() bool { return strings.Contains(screenText(state, 0), "Waiting for a neighbour") })
	if got := job.terminalState(); got != gate.TerminalUnconfirmed {
		t.Fatalf("terminal_ready = %q; want unconfirmed while the screen shows no prompt", got)
	}
}

// A device console prompt is recognized by its shape, because a command that
// reboots the board, enters initramfs or changes the host name leaves a prompt
// that shares no text with the one before it. Ordinary output, a pager tail and
// a password question are not prompts.
func TestConsolePromptShape(t *testing.T) {
	for _, prompt := range []string{
		"<switch>", "[switch]", "[switch-GigabitEthernet1/0/1]", "R1#", "R1(config)#",
		"localhost:/#", "root@kylin-v10sp1:/#", "[admin@MikroTik] >", "asa#", "=>",
		"#", "$", "%", "user@host:~%", "C:\\Users\\board>",
	} {
		if !consolePromptLine(prompt) {
			t.Errorf("consolePromptLine(%q) = false; want a prompt", prompt)
		}
	}
	for _, line := range []string{
		"", "GigabitEthernet1/0/1 up up 1000", "[  OK  ]", "[ INFO ]", "Password:",
		"login:", "Username:", "  ---- More ----", "[   48.035383] usb 1-1: new device",
		"Switch# show version", " Time Zone(Default Zone Name) : UTC+00:00",
	} {
		if consolePromptLine(line) {
			t.Errorf("consolePromptLine(%q) = true; want an ordinary line", line)
		}
	}
}

// Kernel records carry their time in brackets. Only those lines are skipped
// when looking for a prompt the device printed asynchronous output after.
func TestConsoleKernelLogRecords(t *testing.T) {
	for _, line := range []string{
		"[   48.035383] usb 1-1: new high-speed USB device",
		"[0.000000] Booting Linux on physical CPU 0x0",
		"[ 12.3] x",
		"  [  1.2] indented",
	} {
		if !consoleLogLine(line) {
			t.Errorf("consoleLogLine(%q) = false; want a kernel record", line)
		}
	}
	for _, line := range []string{
		"[switch]", "[  OK  ]", "[INFO]", "[]", "[abc]", "[ 12.3", "line [2.3] more",
	} {
		if consoleLogLine(line) {
			t.Errorf("consoleLogLine(%q) = true; want an ordinary line", line)
		}
	}
}

// printk can start a record on the prompt's own line when the prompt was the
// last thing the device drew.
func TestConsolePromptFollowedByAKernelRecord(t *testing.T) {
	for line, want := range map[string]string{
		"localhost:/# [   48.035383] usb 1-1: new device": "localhost:/#",
		"[switch][  1.2] log":                             "[switch]",
	} {
		if got, ok := consolePromptWithLog(line); !ok || got != want {
			t.Errorf("consolePromptWithLog(%q) = %q, %v; want %q", line, got, ok, want)
		}
	}
	for _, line := range []string{
		"GigabitEthernet1/0/1 up up 1000 [  1.2] x",
		"[  1.2] x",
		"R1# show version",
	} {
		if _, ok := consolePromptWithLog(line); ok {
			t.Errorf("consolePromptWithLog(%q) found a prompt", line)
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

// The lines the user types in a child shell, starting with the password sudo
// read, are never reported by the outer shell. They must not keep the
// assistant out of the child's prompt (#2270).
func TestAssistantExecRunsInANestedShellTheUserTypedIn(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	w := &nestedExecWorld{state: state, shell: shell, term: state.sessions[0].term, now: time.Second}
	state.options.Now = func() time.Duration { return w.now }
	session := &state.sessions[0]
	w.term.integrated = true
	w.term.folderIntegrationSeen = true
	w.term.commandReporting = true
	w.term.promptStarted = true
	w.term.promptReady = true
	w.state.typed(session, []byte("sudo su\r"))
	shell.say("sudo su\r\n" + folderSyncMarker(session, "C") + "[sudo] password for zzl: ")
	state.Wake()
	w.state.typed(session, []byte("secret\r"))
	shell.say("\r\nroot@ubuntu24:/home/zzl# ")
	state.Wake()
	w.state.typed(session, []byte("cd /root\r"))
	shell.say("cd /root\r\nroot@ubuntu24:~# ")
	state.Wake()
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "free -h"})
	if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
		t.Fatalf("beginExec = %v, %v; want it typed at the child's prompt (submitted=%d)", exec, err, w.term.submittedLines)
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
// user while the command was running; and the next command must not be typed
// before the child shell has taken that line.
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
	w.tick(100 * time.Millisecond)

	second, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo second"})
	if err != nil || second == nil || second.sent || len(second.pending) == 0 {
		t.Fatalf("second beginExec = %v, %v; want queued while the child has not taken the user's line", second, err)
	}
	// The child reads the queued line as soon as its prompt is drawn.
	w.shell.say("ls\r\nnotes.txt\r\nroot@AT:/home/fsec# ")
	w.state.Wake()
	w.tick(100 * time.Millisecond)
	w.state.checkPendingExec(w.term)
	if second.sent {
		t.Fatal("the command was typed right behind the user's line, before the prompt settled")
	}
	w.tick(aiPromptQuiet)
	w.state.checkPendingExec(w.term)
	if !second.sent {
		t.Fatalf("the command was not typed once the child's prompt settled: startErr=%v", second.startErr)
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

// Partial-key interactions (quitting less with q, Ctrl-D out of a REPL,
// Ctrl-L at an empty prompt, erasing a typed line) leave conservative
// promptDirty debt on the terminal. Once that input is reliably acknowledged
// (a fresh OSC 133 A/B prompt after the command ended, the Ctrl-L redraw, or an
// observed erase) and the owning shell sits quietly with an empty input line,
// terminal_exec must recover instead of failing permanently (#2196).
func TestAssistantExecRecoversFromPartialKeyDebt(t *testing.T) {
	tests := []struct {
		name string
		act  func(w *integratedExecWorld)
	}{
		{
			name: "less-q",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("less README.txt\r"))
				w.shell.say("less README.txt\r\n" + folderSyncMarker(session, "C") + "README body\r\n")
				w.state.Wake()
				w.state.typed(session, []byte("q"))
				w.finishToPrompt()
			},
		},
		{
			name: "ctrl-d-repl",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("python3\r"))
				w.shell.say("python3\r\n" + folderSyncMarker(session, "C") + ">>> ")
				w.state.Wake()
				w.state.typed(session, []byte{4})
				w.shell.say("\r\n")
				w.finishToPrompt()
			},
		},
		{
			name: "ctrl-l-clear",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte{12})
				w.shell.say("\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B"))
				w.state.Wake()
			},
		},
		{
			name: "erased-line",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("rm -rf"))
				w.shell.say("rm -rf")
				w.state.Wake()
				w.state.typed(session, []byte{21}) // Ctrl-U
				w.shell.say("\x1b[6D\x1b[K")
				w.state.Wake()
			},
		},
		{
			// The password line is read by sudo, so the shell never reports it.
			name: "program-consumed-password",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sudo id\r"))
				w.shell.say("sudo id\r\n" + folderSyncMarker(session, "C") + "[sudo] password: ")
				w.state.Wake()
				w.state.typed(session, []byte("secret\r"))
				w.shell.say("\r\nuid=0(root)\r\n")
				w.finishToPrompt()
			},
		},
		{
			name: "program-consumed-answer",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("apt upgrade\r"))
				w.shell.say("apt upgrade\r\n" + folderSyncMarker(session, "C") + "Continue? [Y/n] ")
				w.state.Wake()
				w.state.typed(session, []byte("y\r"))
				w.shell.say("y\r\nDone\r\n")
				w.finishToPrompt()
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// A custom theme prompt that familiarShellPrompt cannot match proves
			// recovery comes from token-bound OSC 133 A/B + InputEmpty.
			w := newIntegratedExecWorld(t, "❯ ")
			tc.act(w)
			w.tick(aiPromptQuiet + 100*time.Millisecond)

			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo ok"})
			if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
				t.Fatalf("exec after %s not sent: exec=%v err=%v dirty=%v sub=%d pending=%v",
					tc.name, exec, err, w.term.promptDirty, w.term.submittedLines, w.term.execInputPending)
			}
			// Completing the command must leave promptReady healed for follow-ups.
			session := &w.state.sessions[0]
			w.shell.say(folderSyncMarker(session, "C") + "ok\r\n")
			w.state.Wake()
			w.term.finishExec(endMarker)
			w.finishToPrompt()
			if !w.term.promptReady {
				t.Fatalf("promptReady did not heal after recovery command: dirty=%v sub=%d", w.term.promptDirty, w.term.submittedLines)
			}
		})
	}
}

// A line a program read (here a sudo password) leaves a count the shell never
// answers. The user's next command at the settled prompt must not inherit it,
// or promptReady never returns for this shell.
func TestUserCommandReleasesALineAProgramRead(t *testing.T) {
	w := newIntegratedExecWorld(t, "❯ ")
	session := &w.state.sessions[0]
	w.state.typed(session, []byte("sudo id\r"))
	w.shell.say("sudo id\r\n" + folderSyncMarker(session, "C") + "[sudo] password: ")
	w.state.Wake()
	w.state.typed(session, []byte("secret\r"))
	w.shell.say("\r\nuid=0(root)\r\n")
	w.finishToPrompt()
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	w.state.typed(session, []byte("ls\r"))
	w.shell.say("ls\r\n" + folderSyncMarker(session, "C"))
	w.state.Wake()
	w.finishToPrompt()
	if !w.term.promptReady {
		t.Fatalf("promptReady after the next command: dirty=%v sub=%d", w.term.promptDirty, w.term.submittedLines)
	}
}

// Even with token-bound OSC 133 A/B markers on screen, terminal_exec must still
// refuse: a partially typed line (cursor at the end or moved home), typing that
// has not been echoed (on a slow link, behind an unrelated window-title update
// or a bare prompt redraw, even while the view is scrolled back), a running
// command, and a line still queued for the shell, such as `read answer`, that
// would consume the assistant's command as its input (#2196).
func TestAssistantExecStillRefusesUnsafeIntegratedPrompt(t *testing.T) {
	tests := []struct {
		name string
		act  func(t *testing.T, w *integratedExecWorld)
	}{
		{
			name: "typed-text",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				w.shell.say("rm -rf")
				w.state.Wake()
			},
		},
		{
			name: "cursor-moved-home",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				w.shell.say("rm -rf\x1b[6D")
				w.state.Wake()
			},
		},
		{
			name: "unechoed-slow-link",
			act: func(t *testing.T, w *integratedExecWorld) {
				_, rows := w.term.screen.Size()
				w.shell.say(strings.Repeat("line\r\n", rows+10))
				w.finishToPrompt()
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				w.term.screen.Scroll(5)
				if w.term.screen.ViewOffset() == 0 {
					t.Fatal("failed to scroll into scrollback")
				}
			},
		},
		{
			name: "unechoed-behind-title-update",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				// Unrelated output arrives before the delayed echo.
				w.shell.say("\x1b]0;user@host: ~\x07")
				w.state.Wake()
				if !w.term.execInputPending {
					t.Fatal("a title update acknowledged unechoed typing")
				}
			},
		},
		{
			name: "unechoed-behind-prompt-redraw",
			act: func(t *testing.T, w *integratedExecWorld) {
				w.state.typed(&w.state.sessions[0], []byte("rm -rf"))
				// A resize redraw repeats the prompt end without a new prompt.
				w.shell.say(folderSyncMarker(&w.state.sessions[0], "B"))
				w.state.Wake()
				if !w.term.execInputPending {
					t.Fatal("a bare prompt redraw acknowledged unechoed typing")
				}
			},
		},
		{
			name: "running-program",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sleep 10\r"))
				w.shell.say("sleep 10\r\n" + folderSyncMarker(session, "C"))
				w.state.Wake()
			},
		},
		{
			name: "queued-read-typeahead",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sleep 1\r"))
				w.shell.say("sleep 1\r\n" + folderSyncMarker(session, "C"))
				w.state.Wake()
				// Typed ahead while sleep runs: the shell reads it as soon as
				// its next prompt is drawn and starts it.
				w.state.typed(session, []byte("read answer\r"))
				w.finishToPrompt()
				w.shell.say("read answer\r\n" + folderSyncMarker(session, "C"))
				w.state.Wake()
			},
		},
		{
			name: "typeahead-after-prompt",
			act: func(t *testing.T, w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sudo id\r"))
				w.shell.say("sudo id\r\n" + folderSyncMarker(session, "C") + "[sudo] password: ")
				w.state.Wake()
				w.state.typed(session, []byte("secret\r"))
				w.finishToPrompt()
				// A line submitted at the prompt the earlier one left counted
				// has not been answered by the shell yet.
				w.state.typed(session, []byte("read answer\r"))
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newIntegratedExecWorld(t, "❯ ")
			tc.act(t, w)
			typedBefore := w.shell.typed()
			w.tick(aiPromptQuiet + 100*time.Millisecond)
			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
			if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
				t.Fatalf("beginExec = %v, %v; want queued", exec, err)
			}
			w.tick(aiPromptWait)
			w.state.checkPendingExec(w.term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
			}
			if got := w.shell.typed(); got != typedBefore {
				t.Fatalf("command was sent despite %s: %q", tc.name, got)
			}
		})
	}
}

// Delayed echo: typing that the server echoes only later must hold the
// assistant until the echo arrives and the line is then erased, and the
// assistant's command must never be typed in between (#2196).
func TestAssistantExecWaitsForDelayedEchoBeforeTyping(t *testing.T) {
	w := newIntegratedExecWorld(t, "❯ ")
	session := &w.state.sessions[0]
	w.state.typed(session, []byte("rm"))
	w.shell.say("\x1b]0;title\x07") // unrelated output first
	w.state.Wake()
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo later"})
	if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
		t.Fatalf("beginExec before the echo = %v, %v; want queued", exec, err)
	}
	typedBefore := w.shell.typed()

	w.shell.say("rm") // the delayed echo
	w.state.Wake()
	w.tick(aiPromptQuiet + 100*time.Millisecond)
	w.state.checkPendingExec(w.term)
	if exec.sent || w.shell.typed() != typedBefore {
		t.Fatal("the assistant typed into a line holding the echoed text")
	}

	w.state.typed(session, []byte{0x7f, 0x7f})
	w.shell.say("\b\b\x1b[K") // the line editor erases it
	w.state.Wake()
	w.tick(aiPromptQuiet + 100*time.Millisecond)
	w.state.checkPendingExec(w.term)
	if !exec.sent || len(exec.pending) != 0 {
		t.Fatalf("the command was not sent once the erase was observed: sent=%v pending=%v dirty=%v sub=%d", exec.sent, w.term.execInputPending, w.term.promptDirty, w.term.submittedLines)
	}
}

// Bracketed paste delivers embedded newlines to the line editor without
// executing them, and key-state events (key release / bare modifier) are not
// typed text; neither may leave submittedLines inflated or promptDirty set (#2196).
func TestBracketedPasteAndKeyStateDoNotCorruptPromptReadiness(t *testing.T) {
	w := newIntegratedExecWorld(t, "$ ")
	session := &w.state.sessions[0]

	// Kitty key release must not dirty the prompt or revoke promptReady.
	w.state.typedKeyState(session, []byte("\x1b[97;1:3u"))
	if !w.term.promptReady || w.term.promptDirty {
		t.Fatalf("typedKeyState dirtied prompt: ready=%v dirty=%v", w.term.promptReady, w.term.promptDirty)
	}

	// Standalone bracketed paste with embedded newline must not count as submitted.
	w.state.typed(session, []byte("\x1b[200~echo one\recho two\x1b[201~"))
	if w.term.submittedLines != 0 || !w.term.promptDirty {
		t.Fatalf("bracketed paste: submitted=%d dirty=%v; want 0, true", w.term.submittedLines, w.term.promptDirty)
	}
	w.state.typed(session, []byte("\r"))
	if w.term.submittedLines != 1 || w.term.promptDirty {
		t.Fatalf("enter after paste: submitted=%d dirty=%v; want 1, false", w.term.submittedLines, w.term.promptDirty)
	}
	w.shell.say(folderSyncMarker(session, "C") + "one\r\ntwo\r\n")
	w.finishToPrompt()
	if !w.term.promptReady || w.term.submittedLines != 0 {
		t.Fatalf("after pasted command finished: ready=%v submitted=%d; want true, 0", w.term.promptReady, w.term.submittedLines)
	}

	// Snippet-style bracketed paste with trailing Enter counts as one submission.
	w.state.typed(session, []byte("\x1b[200~echo a\recho b\x1b[201~\r"))
	if w.term.submittedLines != 1 || w.term.promptDirty {
		t.Fatalf("snippet paste+enter: submitted=%d dirty=%v; want 1, false", w.term.submittedLines, w.term.promptDirty)
	}
	w.shell.say(folderSyncMarker(session, "C") + "a\r\nb\r\n")
	w.finishToPrompt()
	if !w.term.promptReady || w.term.submittedLines != 0 {
		t.Fatalf("after snippet finished: ready=%v submitted=%d; want true, 0", w.term.promptReady, w.term.submittedLines)
	}
}

// Scrolling up into scrollback moves Cursor().Y past rows; execPromptReady must
// inspect the live cursor row so reading scrollback never breaks terminal_exec (#2196).
func TestAssistantExecWorksWhileViewingScrollback(t *testing.T) {
	w := newNestedExecWorld(t)
	_, rows := w.term.screen.Size()
	w.shell.say("\r\n" + strings.Repeat("scrollback line\r\n", rows+25) + "root@AT:/home/fsec# ")
	w.state.Wake()
	w.term.screen.Scroll(20)
	if w.term.screen.ViewOffset() == 0 {
		t.Fatal("failed to enter scrollback view")
	}
	w.tick(aiPromptQuiet + 100*time.Millisecond)

	exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo scrolled"})
	if err != nil || exec == nil || !exec.sent {
		t.Fatalf("beginExec while viewing scrollback = %v, %v; want sent", exec, err)
	}
}

// Nested shells with conda/virtualenv prefixes or macOS zsh prompts must be
// recognized by execPromptReady (#2196).
func TestAssistantExecNestedShellCommonCustomPrompts(t *testing.T) {
	for _, prompt := range []string{"(base) root@AT:/home/fsec# ", "(venv) [root@AT ~]# ", "user@macbook ~ % ", "root@macbook /etc # "} {
		t.Run(strings.TrimSpace(prompt), func(t *testing.T) {
			w := newNestedExecWorld(t)
			w.shell.say("\r\n" + prompt)
			w.state.Wake()
			w.tick(aiPromptQuiet + 100*time.Millisecond)
			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo ok"})
			if err != nil || exec == nil || !exec.sent {
				t.Fatalf("prompt %q: beginExec = %v, %v; want sent", prompt, exec, err)
			}
		})
	}
}

// Clearing the screen via the UI shortcut/menu or via Ctrl-L — including on
// multi-line prompts, Zsh themes that emit OSC 133;B only in zle-line-init,
// Windows ConPTY PowerShell (where 133;B lands at column 0 and PSReadLine's
// Ctrl-L redraw emits no 133 markers), and nested child shells — must keep
// terminal_exec usable (#2371).
func TestAssistantExecAfterClearScreenAndMarkerlessCtrlL(t *testing.T) {
	t.Run("ui-clear-multiline-prompt-after-debt", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "┌──(user@host)-[~/proj]\r\n└─❯ ")
		session := &w.state.sessions[0]
		w.state.typed(session, []byte("less README.txt\r"))
		w.shell.say("less README.txt\r\n" + folderSyncMarker(session, "C") + "body\r\n")
		w.state.Wake()
		w.state.typed(session, []byte("q"))
		w.finishToPrompt()

		w.state.clearScreenShortcut(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo after-ui-clear"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after multi-line ClearScreen = %v, %v; want sent", exec, err)
		}
		w.shell.say(folderSyncMarker(session, "C") + "after-ui-clear\r\n")
		w.state.Wake()
		w.term.finishExec(endMarker)
		w.finishToPrompt()
		if !w.term.promptReady {
			t.Fatalf("promptReady did not heal: dirty=%v sub=%d", w.term.promptDirty, w.term.submittedLines)
		}
	})

	t.Run("ui-clear-after-ctrl-l", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "❯ ")
		session := &w.state.sessions[0]
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()
		w.state.clearScreenShortcut(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo both-clears"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after Ctrl-L + ClearScreen = %v, %v; want sent", exec, err)
		}
	})

	t.Run("zsh-theme-ctrl-l-without-133B", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "~/proj main\r\n❯ ")
		session := &w.state.sessions[0]
		w.state.typed(session, []byte{12})
		// ZLE clear-screen redraws the prompt without precmd (133;A) or zle-line-init (133;B).
		w.shell.say("\x1b[H\x1b[2J~/proj main\r\n❯ ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo zsh-ctrl-l"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after markerless Zsh Ctrl-L = %v, %v; want sent", exec, err)
		}
		w.shell.say(folderSyncMarker(session, "C") + "zsh-ctrl-l\r\n")
		w.state.Wake()
		w.term.finishExec(endMarker)
		w.finishToPrompt()
		if !w.term.promptReady {
			t.Fatalf("promptReady did not heal after Zsh Ctrl-L recovery: dirty=%v sub=%d", w.term.promptDirty, w.term.submittedLines)
		}
	})

	t.Run("consecutive-ctrl-l-without-133B", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "❯ ")
		session := &w.state.sessions[0]
		w.state.typed(session, []byte{12})
		w.tick(50 * time.Millisecond)
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J❯ \x1b[H\x1b[2J❯ ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		// Another Ctrl-L after already settled, plus a UI ClearScreen.
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J❯ ")
		w.state.Wake()
		w.state.clearScreenShortcut(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo double-ctrl-l"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after consecutive Ctrl-L = %v, %v; want sent", exec, err)
		}
	})

	t.Run("powershell-conpty-ctrl-l-and-ui-clear", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		term := session.term
		term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
		term.integrated = true
		term.commandReporting = false
		term.folderIntegrationSeen = false

		// Windows ConPTY flushes 133;A and 133;B at column 0 before painting the prompt text.
		conptyPrompt := folderSyncMarker(session, "A") + folderSyncMarker(session, "B") + "PS C:\\Users\\admin> "
		shell.say(conptyPrompt)
		state.Wake()
		if term.screen.InputEmpty() {
			t.Fatal("expected ConPTY column-0 133;B fixture to have InputEmpty=false")
		}

		// Run a prior user command so submittedLines > 0 (never decremented without 133;C).
		state.typed(session, []byte("dir\r"))
		shell.say("dir\r\nMode  Name\r\n" + conptyPrompt)
		state.Wake()

		// User presses Ctrl-L; PSReadLine redraws without calling prompt (no 133;A/B).
		now += time.Second
		state.typed(session, []byte{12})
		shell.say("\x1b[?25l\x1b[HPS C:\\Users\\admin> \x1b[K\r\n\x1b[K\x1b[H\x1b[20C\x1b[?25h")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		// Also invoke UI ClearScreen twice (the second is a no-op redraw at row 0).
		state.clearScreenShortcut(t)
		state.clearScreenShortcut(t)
		now += aiPromptQuiet + 100*time.Millisecond

		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "Get-Location"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("PowerShell beginExec after Ctrl-L + ClearScreen = %v, %v; want sent", exec, err)
		}
	})

	t.Run("nested-shell-ctrl-l", func(t *testing.T) {
		w := newNestedExecWorld(t)
		session := &w.state.sessions[0]
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2Jroot@AT:/home/fsec# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "id"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("nested shell beginExec after Ctrl-L = %v, %v; want sent", exec, err)
		}
		w.term.finishExec(endMarker)
		w.shell.say("\r\nuid=0(root)\r\nroot@AT:/home/fsec# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		second, err := w.state.beginExec(tools.TerminalExecArgs{Command: "whoami"})
		if err != nil || second == nil || !second.sent {
			t.Fatalf("second nested beginExec after Ctrl-L = %v, %v; want sent", second, err)
		}
	})
}

// Ctrl-L must NOT authorize terminal_exec when typed text was already on or
// pending for the line, when the shell echoed literal ^L instead of redrawing
// a clean prompt, or when a foreground program owns the terminal (#2371).
func TestAssistantExecRefusesUnsafeCtrlL(t *testing.T) {
	tests := []struct {
		name string
		act  func(w *integratedExecWorld)
	}{
		{
			name: "ctrl-l-after-typed-text",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("rm -rf"))
				w.state.typed(session, []byte{12})
				w.shell.say("\x1b[H\x1b[2J❯ ")
				w.state.Wake()
			},
		},
		{
			name: "ctrl-l-echoed-literally",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte{12})
				w.shell.say("^L")
				w.state.Wake()
			},
		},
		{
			name: "ctrl-l-during-running-program",
			act: func(w *integratedExecWorld) {
				session := &w.state.sessions[0]
				w.state.typed(session, []byte("sleep 10\r"))
				w.shell.say("sleep 10\r\n" + folderSyncMarker(session, "C") + "❯ ")
				w.state.Wake()
				w.state.typed(session, []byte{12})
				w.shell.say("\x1b[H\x1b[2J❯ ")
				w.state.Wake()
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newIntegratedExecWorld(t, "❯ ")
			tc.act(w)
			typedBefore := w.shell.typed()
			w.tick(aiPromptQuiet + 100*time.Millisecond)

			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
			if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
				t.Fatalf("%s: beginExec = %v, %v; want queued", tc.name, exec, err)
			}
			w.tick(aiPromptWait)
			w.state.checkPendingExec(w.term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("%s: startErr = %v; want errPromptNotReady", tc.name, exec.startErr)
			}
			if got := w.shell.typed(); got != typedBefore {
				t.Fatalf("%s: command was sent despite unsafe state: %q", tc.name, got)
			}
		})
	}
}

// The console prompt is read after every output chunk while a command runs, so
// the scan over records printed after the prompt must stay cheap.
func BenchmarkConsoleWaitingPrompt(b *testing.B) {
	screen := term.New(120, 24, 0)
	screen.Write([]byte("Switch#"))
	screen.Write([]byte("[   48.035383] usb 1-1: new high-speed USB device number 2 using xhci_hcd\r\n"))
	for range 3 {
		screen.Write([]byte("[   48.041767] usb 1-1: New USB device found, idVendor=1d6b, idProduct=0002\r\n"))
	}
	t := &terminal{screen: screen}
	b.ReportAllocs()
	for b.Loop() {
		if prompt, _, ok := t.consoleWaitingPrompt(); !ok || prompt != "Switch#" {
			b.Fatalf("prompt = %q, %v", prompt, ok)
		}
	}
}

// An assistant command's output is parsed under the same budget as any other
// output, so a command that prints more than one slice takes several frames
// and its completion marker can fall between two of them. The tap holds back
// what may still become the marker, so the command still ends, with everything
// it printed, and the marker never reaches the screen.
func TestAnAssistantCommandEndsWhenItsMarkerIsSplitBetweenSlices(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "find /"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	typed := shell.typed()
	at := strings.Index(typed, "GOPAI_")
	if at < 0 {
		t.Fatalf("the wrapper does not name its marker: %q", typed)
	}
	// The wrapper prints the marker as GOPAI_ and the nonce, side by side.
	nonce := strings.TrimLeft(typed[at+len("GOPAI_"):], " ")
	if cut := strings.IndexByte(nonce, ' '); cut >= 0 {
		nonce = nonce[:cut]
	}
	if nonce == "" {
		t.Fatalf("the wrapper does not carry its nonce: %q", typed)
	}
	// More output than one slice parses, cut so that the slice boundary falls
	// inside the marker: the first slice ends before the marker's end.
	marker := "\nGOPAI_" + nonce + "0\n"
	line := "a line of the command's output\r\n"
	before := pumpSlice - len(marker)/2
	body := strings.Repeat(line, before/len(line)+1)[:before]
	if before >= pumpSlice || before+len(marker) <= pumpSlice {
		t.Fatalf("the test does not split the marker: %d bytes before it", before)
	}
	shell.say(body + marker)
	pumpUntil(t, state, "the command to end", func() bool { return term.exec == nil })
	result := <-exec.done
	if result.ExitCode != 0 || result.TimedOut {
		t.Fatalf("the command ended as %+v, want exit status 0", result)
	}
	if result.Truncated || !strings.Contains(result.Output, "a line of the command's output") {
		t.Fatalf("the captured output is %d bytes, truncated=%v", len(result.Output), result.Truncated)
	}
	if strings.Contains(result.Output, "GOPAI_") {
		t.Fatalf("the marker was captured as output: %q", result.Output)
	}
	if screen := screenText(state, 0); strings.Contains(screen, "GOPAI_") || strings.Contains(screen, "printf") {
		t.Fatalf("the wrapper or its marker reached the screen:\n%s", screen)
	}
}

// Issue #2556: real-world screen clears at [root@XTJQASSOAP01 ~]# after prior
// empty-line keys, coalesced type+erase, Tab/history navigation, rapid Ctrl-L
// repeats across chunked CSI 2J packets, 133;A+133;B redraws without 133;D,
// nested child shells (su - / sudo -i), ConPTY PowerShell edits, and
// non-command-reporting hardened Bash (< 4.4) running `clear` must all keep
// terminal_exec usable, while stalled unacknowledged history recalls remain
// blocked.
func TestAssistantExecAfterDirtyClearScreenScenarios(t *testing.T) {
	t.Run("integrated-empty-line-keys-then-ui-clear-and-ctrl-l", func(t *testing.T) {
		for _, clearViaCtrlL := range []bool{false, true} {
			w := newIntegratedExecWorld(t, "[root@XTJQASSOAP01 ~]# ")
			session := &w.state.sessions[0]
			// User presses Ctrl-U, Backspace, Left arrow, and Escape on an empty prompt.
			w.state.typed(session, []byte{0x15})
			w.state.typed(session, []byte{0x7f})
			w.state.typed(session, []byte("\x1b[D"))
			w.state.typed(session, []byte{0x1b})
			if clearViaCtrlL {
				w.state.typed(session, []byte{12})
				w.shell.say("\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B"))
				w.state.Wake()
			} else {
				w.state.clearScreenShortcut(t)
			}
			w.tick(aiPromptQuiet + 100*time.Millisecond)

			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "uname -a"})
			if err != nil || exec == nil || !exec.sent {
				t.Fatalf("ctrlL=%v: beginExec = %v, %v; want sent", clearViaCtrlL, exec, err)
			}
		}
	})

	t.Run("integrated-coalesced-erase-then-ui-clear-and-tab-then-ctrl-l", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "[root@XTJQASSOAP01 ~]# ")
		session := &w.state.sessions[0]
		// Type and erase arriving in a single remote chunk recovers across local UI ClearScreen.
		w.state.typed(session, []byte("ls"))
		w.state.typed(session, []byte{0x7f, 0x7f})
		w.shell.say("ls\b\b\x1b[K")
		w.state.Wake()
		w.state.clearScreenShortcut(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "pwd"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after coalesced erase + UI clear = %v, %v; want sent", exec, err)
		}
		w.shell.say(folderSyncMarker(session, "C") + "/root\r\n")
		w.state.Wake()
		w.term.finishExec(endMarker)
		w.finishToPrompt()

		// Tab conservatively arms execPendingText; BEL alone does not clear it,
		// whereas a subsequent echoed Ctrl-L redraw to an empty prompt does.
		w.state.typed(session, []byte("\t"))
		w.shell.say("\a")
		w.state.Wake()
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		second, err := w.state.beginExec(tools.TerminalExecArgs{Command: "whoami"})
		if err != nil || second == nil || !second.sent {
			t.Fatalf("beginExec after Tab BEL + echoed Ctrl-L = %v, %v; want sent", second, err)
		}
	})

	t.Run("integrated-rapid-ctrl-l-across-chunked-csi-2j-and-133A-133B", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "[root@XTJQASSOAP01 ~]# ")
		session := &w.state.sessions[0]
		// 1st Ctrl-L completes with 133;A + prompt + 133;B (no 133;D).
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J" + folderSyncMarker(session, "A") + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()
		// 2nd Ctrl-L arrives; server sends \x1b[H\x1b[2J first (cursor at col 0),
		// and 3rd key-repeat Ctrl-L fires mid-packet before the prompt chunk arrives.
		w.tick(20 * time.Millisecond)
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J")
		w.state.Wake()
		w.tick(15 * time.Millisecond)
		w.state.typed(session, []byte{12})
		w.shell.say(w.prompt + folderSyncMarker(session, "B") + "\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "id"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after chunked rapid Ctrl-L = %v, %v; want sent", exec, err)
		}
	})

	t.Run("nested-root-shell-dirty-keys-then-ui-clear-or-ctrl-l", func(t *testing.T) {
		actions := []struct {
			name string
			act  func(t *testing.T, w *nestedExecWorld)
		}{
			{
				name: "erased-line-then-ui-clear",
				act: func(t *testing.T, w *nestedExecWorld) {
					session := &w.state.sessions[0]
					w.state.typed(session, []byte("cd /tmp"))
					w.state.typed(session, []byte{0x15})
					w.shell.say("cd /tmp\x1b[7D\x1b[K")
					w.state.Wake()
					w.state.clearScreenShortcut(t)
				},
			},
			{
				name: "up-down-tab-then-ctrl-l",
				act: func(t *testing.T, w *nestedExecWorld) {
					session := &w.state.sessions[0]
					w.state.typed(session, []byte("\x1b[A"))
					w.shell.say("systemctl status nginx")
					w.state.Wake()
					w.state.typed(session, []byte("\x1b[B\t"))
					w.shell.say("\r\x1b[K[root@XTJQASSOAP01 ~]# \a")
					w.state.Wake()
					w.state.typed(session, []byte{12})
					w.shell.say("\x1b[H\x1b[2J[root@XTJQASSOAP01 ~]# ")
					w.state.Wake()
				},
			},
			{
				name: "empty-backspace-ctrl-u-then-ui-clear",
				act: func(t *testing.T, w *nestedExecWorld) {
					session := &w.state.sessions[0]
					w.state.typed(session, []byte{0x7f, 0x15})
					w.state.clearScreenShortcut(t)
				},
			},
			{
				name: "fast-typing-right-after-command-output-tab-complete-erase-then-ctrl-l",
				act: func(t *testing.T, w *nestedExecWorld) {
					session := &w.state.sessions[0]
					// User runs a command in the nested root shell and begins typing < 50ms
					// after the prompt returns (before aiPromptQuiet has elapsed).
					w.state.typed(session, []byte("ls\r"))
					w.shell.say("ls\r\nbin  etc  var\r\n[root@XTJQASSOAP01 ~]# ")
					w.state.Wake()
					w.tick(20 * time.Millisecond)

					w.state.typed(session, []byte("cd /var/lo\t"))
					w.shell.say("cd /var/log/")
					w.state.Wake()
					w.tick(50 * time.Millisecond)

					w.state.typed(session, []byte("\x15\x7f\x1b[A\x1b[B"))
					w.shell.say("\r\x1b[K[root@XTJQASSOAP01 ~]# ")
					w.state.Wake()
					w.tick(50 * time.Millisecond)

					w.state.typed(session, []byte{12})
					w.shell.say("\x1b[H\x1b[2J[root@XTJQASSOAP01 ~]# ")
					w.state.Wake()
				},
			},
		}
		for _, tc := range actions {
			t.Run(tc.name, func(t *testing.T) {
				w := newNestedExecWorld(t)
				w.shell.say("\r\n[root@XTJQASSOAP01 ~]# ")
				w.state.Wake()
				w.tick(aiPromptQuiet + 100*time.Millisecond)

				tc.act(t, w)
				w.tick(aiPromptQuiet + 100*time.Millisecond)

				exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "hostname"})
				if err != nil || exec == nil || !exec.sent {
					t.Fatalf("%s: beginExec = %v, %v; want sent", tc.name, exec, err)
				}
			})
		}
	})

	t.Run("hardened-bash-without-command-reporting-clear-command", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		term := session.term
		term.integrated = true
		term.commandReporting = false
		term.folderIntegrationSeen = false
		term.commandActive = false
		shell.say("[root@XTJQASSOAP01 ~]# ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		// User types `clear` + Enter: submittedLines becomes 1 with no 133;C/D.
		state.typed(session, []byte("clear\r"))
		shell.say("clear\r\n\x1b[H\x1b[2J[root@XTJQASSOAP01 ~]# ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "uptime"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after clear command without 133;C = %v, %v; want sent", exec, err)
		}
	})

	t.Run("powershell-conpty-edits-then-ui-clear-or-ctrl-l", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		term := session.term
		term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
		term.integrated = true
		term.commandReporting = false

		conptyPrompt := folderSyncMarker(session, "A") + folderSyncMarker(session, "B") + "PS C:\\Users\\admin> "
		shell.say(conptyPrompt)
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		// User types and erases in PSReadLine, then clears via UI ClearScreen.
		state.typed(session, []byte("dir"))
		shell.say("dir")
		state.Wake()
		state.typed(session, []byte{0x1b}) // Escape clears line in PSReadLine
		shell.say("\b\b\b   \b\b\b")
		state.Wake()
		state.clearScreenShortcut(t)
		shell.say("\x1b[?25l\x1b[HPS C:\\Users\\admin> \x1b[K\x1b[?25h")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "Get-Date"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("PowerShell beginExec after Escape + ClearScreen = %v, %v; want sent", exec, err)
		}

		// Post-command typeahead arriving before PowerShell's next prompt function
		// prints OSC 133;A/133;B, then erased with Escape + Ctrl-L, must still recover.
		term.finishExec(endMarker)
		state.typed(session, []byte("Get-ChildItem"))
		shell.say("\r\n" + conptyPrompt + "Get-ChildItem")
		state.Wake()
		now += 150 * time.Millisecond
		state.typed(session, []byte{0x1b})
		shell.say("\rPS C:\\Users\\admin> \x1b[K")
		state.Wake()
		now += 150 * time.Millisecond
		state.typed(session, []byte{12})
		shell.say("\x1b[H\x1b[2JPS C:\\Users\\admin> ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		second, err := state.beginExec(tools.TerminalExecArgs{Command: "Get-Location"})
		if err != nil || second == nil || !second.sent {
			t.Fatalf("PowerShell beginExec after post-exec typeahead + Escape + Ctrl-L = %v, %v; want sent", second, err)
		}
	})

	t.Run("wsl-conpty-bash-col0-133B-dirty-keys-and-rapid-ctrl-l", func(t *testing.T) {
		state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
		now := time.Second
		state.options.Now = func() time.Duration { return now }
		session := &state.sessions[0]
		term := session.term
		term.integrated = true

		// ConPTY flushes OSC 133;A and 133;B at column 0 before painting the WSL Bash prompt,
		// even when Bash reports command starts via OSC 133;C.
		shell.say(folderSyncMarker(session, "C") + "ready\r\n" +
			folderSyncMarker(session, "D;0") +
			folderSyncMarker(session, "A") + folderSyncMarker(session, "B") +
			"[root@XTJQASSOAP01 ~]# ")
		state.Wake()
		now += aiPromptQuiet + 100*time.Millisecond

		// Mixed control+Tab slice (echoing only BEL) and single-frame self-cancelling
		// type+erase (0 bytes emitted by ConPTY frame differencing), followed by two
		// rapid Ctrl-L presses where the 2nd Ctrl-L at row 0 produces 0 ConPTY bytes.
		state.typed(session, []byte("\x15\x7f\t"))
		shell.say("\a")
		state.Wake()
		now += 150 * time.Millisecond

		state.typed(session, []byte("ls\x7f\x7f"))
		now += 150 * time.Millisecond

		state.typed(session, []byte{12})
		shell.say(folderSyncMarker(session, "B") + "\x1b[H\x1b[2J[root@XTJQASSOAP01 ~]# ")
		state.Wake()
		now += 30 * time.Millisecond

		state.typed(session, []byte{12})
		now += aiPromptQuiet + 100*time.Millisecond

		exec, err := state.beginExec(tools.TerminalExecArgs{Command: "echo wsl-ok"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("ConPTY WSL Bash beginExec after dirty keys + rapid Ctrl-L = %v, %v; want sent", exec, err)
		}
	})

	t.Run("post-command-133D-gap-dirty-keys-and-self-cancelling-erase", func(t *testing.T) {
		w := newIntegratedExecWorld(t, "[root@XTJQASSOAP01 ~]# ")
		session := &w.state.sessions[0]

		// A command finishes and prints 133;D;0 before PROMPT_COMMAND finishes 133;A/133;B.
		w.state.typed(session, []byte("true\r"))
		w.shell.say("true\r\n" + folderSyncMarker(session, "C") + folderSyncMarker(session, "D;0"))
		w.state.Wake()

		// Non-inserting/Tab keys arrive in the 133;D -> 133;A gap, then 133;A/133;B arrive,
		// followed by a single-frame self-cancelling type+erase and Ctrl-L.
		w.state.typed(session, []byte("\x15\x7f\t"))
		w.shell.say(folderSyncMarker(session, "A") + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()
		w.tick(150 * time.Millisecond)

		w.state.typed(session, []byte("ls\x7f\x7f"))
		w.tick(150 * time.Millisecond)

		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2J" + w.prompt + folderSyncMarker(session, "B"))
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo gap-ok"})
		if err != nil || exec == nil || !exec.sent {
			t.Fatalf("beginExec after 133;D->133;A gap keys + erase + Ctrl-L = %v, %v; want sent", exec, err)
		}
	})

	t.Run("stalled-history-recall-remains-blocked", func(t *testing.T) {
		w := newNestedExecWorld(t)
		session := &w.state.sessions[0]
		w.shell.say("\r\n[root@XTJQASSOAP01 ~]# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		// Up-arrow pressed on a stalled link with zero server echo must not be overtaken.
		w.state.typed(session, []byte("\x1b[A"))
		w.state.clearScreenShortcut(t)
		typedBefore := w.shell.typed()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent despite unacknowledged history recall: %q", got)
		}
	})

	t.Run("up-or-tab-with-only-osc0-title-or-bel-remains-blocked", func(t *testing.T) {
		t.Run("integrated-up-with-osc0-and-bel", func(t *testing.T) {
			w := newIntegratedExecWorld(t, "[root@XTJQASSOAP01 ~]# ")
			session := &w.state.sessions[0]
			w.state.typed(session, []byte("\x1b[A"))
			// Unrelated window-title OSC 0 and BEL arrive before delayed history echo.
			w.shell.say("\x1b]0;root@XTJQASSOAP01:~\x07\a")
			w.state.Wake()
			typedBefore := w.shell.typed()
			w.tick(aiPromptQuiet + 100*time.Millisecond)

			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
			if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
				t.Fatalf("beginExec = %v, %v; want queued", exec, err)
			}
			w.tick(aiPromptWait)
			w.state.checkPendingExec(w.term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
			}
			if got := w.shell.typed(); got != typedBefore {
				t.Fatalf("command sent despite unacknowledged Up + OSC 0: %q", got)
			}
		})

		t.Run("nested-up-with-osc0-and-bel", func(t *testing.T) {
			for _, clearUI := range []bool{false, true} {
				w := newNestedExecWorld(t)
				session := &w.state.sessions[0]
				w.shell.say("\r\n[root@XTJQASSOAP01 ~]# ")
				w.state.Wake()
				w.tick(aiPromptQuiet + 100*time.Millisecond)

				w.state.typed(session, []byte("\x1b[A"))
				w.shell.say("\x1b]0;root@XTJQASSOAP01:~\x07\a")
				w.state.Wake()
				if clearUI {
					w.state.clearScreenShortcut(t)
				}
				typedBefore := w.shell.typed()
				w.tick(aiPromptQuiet + 100*time.Millisecond)

				exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
				if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
					t.Fatalf("clearUI=%v: beginExec = %v, %v; want queued", clearUI, exec, err)
				}
				w.tick(aiPromptWait)
				w.state.checkPendingExec(w.term)
				if !errors.Is(exec.startErr, errPromptNotReady) {
					t.Fatalf("clearUI=%v: startErr = %v; want errPromptNotReady", clearUI, exec.startErr)
				}
				if got := w.shell.typed(); got != typedBefore {
					t.Fatalf("clearUI=%v: command sent despite unacknowledged Up + OSC 0: %q", clearUI, got)
				}
			}
		})

		t.Run("known-prompt-up-with-osc0-and-bel", func(t *testing.T) {
			state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			session := &state.sessions[0]
			term := session.term
			term.shell = kindShell{fakeShell: shell, kind: shellkind.PowerShell}
			term.integrated = true
			term.commandReporting = false

			shell.say(folderSyncMarker(session, "A") + folderSyncMarker(session, "B") + "PS C:\\Users\\admin> ")
			state.Wake()
			now += aiPromptQuiet + 100*time.Millisecond

			state.typed(session, []byte("\x1b[A"))
			shell.say("\x1b]0;Windows PowerShell\x07\a")
			state.Wake()
			typedBefore := shell.typed()
			now += aiPromptQuiet + 100*time.Millisecond

			exec, err := state.beginExec(tools.TerminalExecArgs{Command: "Write-Output unsafe"})
			if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
				t.Fatalf("beginExec = %v, %v; want queued", exec, err)
			}
			now += aiPromptWait
			state.checkPendingExec(term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
			}
			if got := shell.typed(); got != typedBefore {
				t.Fatalf("command sent despite unacknowledged PowerShell Up + OSC 0: %q", got)
			}
		})

		t.Run("tab-with-only-bel-and-osc0-without-clear-redraw", func(t *testing.T) {
			w := newIntegratedExecWorld(t, "[root@XTJQASSOAP01 ~]# ")
			session := &w.state.sessions[0]
			w.state.typed(session, []byte("\t"))
			w.shell.say("\a\x1b]0;root@XTJQASSOAP01:~\x07")
			w.state.Wake()
			w.state.clearScreenShortcut(t)
			typedBefore := w.shell.typed()
			w.tick(aiPromptQuiet + 100*time.Millisecond)

			exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
			if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
				t.Fatalf("beginExec = %v, %v; want queued", exec, err)
			}
			w.tick(aiPromptWait)
			w.state.checkPendingExec(w.term)
			if !errors.Is(exec.startErr, errPromptNotReady) {
				t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
			}
			if got := w.shell.typed(); got != typedBefore {
				t.Fatalf("command sent despite unacknowledged Tab + BEL/OSC 0: %q", got)
			}
		})
	})
}

func TestAssistantExecRecoversAfterNestedChildProgramExit(t *testing.T) {
	t.Run("tmux-ctrl-b-d", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		// Detach from tmux with Ctrl-B d (no newline), leaving promptDirty set
		// and execEditedAtPrompt false while AltScreen was active.
		w.state.typed(session, []byte{2})
		w.state.typed(session, []byte("d"))
		w.shell.say("\x1b[?1049l[detached (from session 0)]\r\nroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo after-tmux-detach"})
		if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
			t.Fatalf("beginExec after tmux detach = %v, %v (sent=%v pending=%q dirty=%v pendingText=%v)",
				exec, err, exec != nil && exec.sent, exec.pending, w.term.promptDirty, w.term.execPendingText)
		}
		if typed := w.shell.typed(); !strings.Contains(typed, "echo after-tmux-detach") {
			t.Fatalf("command not typed: %q", typed)
		}
	})

	t.Run("tmux-ctrl-d", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte{4})
		w.shell.say("\x1b[?1049l[exited]\r\nroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo after-tmux-eof"})
		if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
			t.Fatalf("beginExec after tmux Ctrl-D = %v, %v (sent=%v dirty=%v)", exec, err, exec != nil && exec.sent, w.term.promptDirty)
		}
	})

	t.Run("less-q", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("less /etc/hosts\r"))
		w.shell.say("less /etc/hosts\r\n\x1b[?1049h\x1b[H127.0.0.1 localhost\r\n:")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte("q"))
		w.shell.say("\x1b[?1049l\r\nroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo after-less"})
		if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
			t.Fatalf("beginExec after less q = %v, %v (sent=%v dirty=%v)", exec, err, exec != nil && exec.sent, w.term.promptDirty)
		}
	})

	t.Run("chunked-altscreen-exit-and-prompt", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte{2})
		w.state.typed(session, []byte("d"))
		for _, chunk := range []string{"\x1b[?104", "9l", "[detached (from session 0)]\r\n", "root@ho", "st:~# "} {
			w.shell.say(chunk)
			w.state.Wake()
		}
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo after-chunked-tmux"})
		if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
			t.Fatalf("beginExec after chunked AltScreen exit = %v, %v (sent=%v dirty=%v leftAlt=%v)",
				exec, err, exec != nil && exec.sent, w.term.promptDirty, w.term.execLeftAltAfterInput)
		}
	})

	t.Run("rollback-on-refused-write", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte{2})
		w.state.typed(session, []byte("d"))
		w.shell.say("\x1b[?1049l[detached (from session 0)]\r\nroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		// First attempt fails to write: releaseSettledInput must be rolled back.
		origShell := w.term.shell
		w.term.shell = refuseWriteShell{w.shell}
		if _, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo refused"}); !errors.Is(err, errExecRefuse) {
			t.Fatalf("beginExec while write refused = %v; want errExecRefuse", err)
		}
		if !w.term.promptDirty || !w.term.execPendingText || !w.term.execInputPending || !w.term.execLeftAltAfterInput {
			t.Fatalf("refused write did not roll back settled debt: dirty=%v pendingText=%v inputPending=%v leftAlt=%v",
				w.term.promptDirty, w.term.execPendingText, w.term.execInputPending, w.term.execLeftAltAfterInput)
		}

		// Once writes are accepted again, recovery still succeeds.
		w.term.shell = origShell
		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo retry-ok"})
		if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
			t.Fatalf("beginExec after rollback = %v, %v (sent=%v)", exec, err, exec != nil && exec.sent)
		}
	})

	t.Run("tmux-detach-then-ctrl-l", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte{2})
		w.state.typed(session, []byte("d"))
		w.shell.say("\x1b[?1049l[detached (from session 0)]\r\nroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		// Pressing Ctrl-L after detaching from tmux must release stale pending text
		// and still allow terminal_exec once the redrawn prompt settles.
		w.state.typed(session, []byte{12})
		w.shell.say("\x1b[H\x1b[2Jroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo after-ctrl-l"})
		if err != nil || exec == nil || !exec.sent || len(exec.pending) != 0 {
			t.Fatalf("beginExec after tmux detach + Ctrl-L = %v, %v (sent=%v dirty=%v pendingText=%v)",
				exec, err, exec != nil && exec.sent, w.term.promptDirty, w.term.execPendingText)
		}
	})

	t.Run("unsafe-inside-tmux-altscreen", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		typedBefore := w.shell.typed()

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec inside tmux = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent while inside tmux AltScreen: %q", got)
		}
	})

	t.Run("unsafe-new-line-id-with-unechoed-typeahead", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		// Slow link: user types "rm -rf ~" at the nested prompt before echo arrives,
		// and async server output (e.g. a background job notice + redrawn prompt)
		// moves the cursor to a brand-new line ID showing a clean prompt.
		w.state.typed(session, []byte("rm -rf ~"))
		oldLineID := w.term.inputLineID
		w.shell.say("\r\n[1]+  Done                    sleep 1\r\nroot@host:~# ")
		w.state.Wake()
		curID, _ := w.term.screen.LiveCursorStamp()
		if curID == oldLineID {
			t.Fatal("precondition failed: async prompt redraw did not move to a new line ID")
		}
		typedBefore := w.shell.typed()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec with new line ID + unechoed typeahead = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent onto unechoed typeahead after async newline: %q", got)
		}
	})

	t.Run("unsafe-unechoed-typeahead-plus-ctrl-d", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		// Slow link: user types text and Ctrl-D on the nested prompt before echo arrives,
		// even if async output moves the cursor to a new line ID.
		w.state.typed(session, []byte("rm -rf"))
		w.state.typed(session, []byte{4})
		w.shell.say("\r\nroot@host:~# ")
		w.state.Wake()
		typedBefore := w.shell.typed()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec with unechoed typeahead + Ctrl-D = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent despite unechoed typeahead + Ctrl-D: %q", got)
		}
	})

	t.Run("unsafe-typeahead-after-tmux-detach", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte{2})
		w.state.typed(session, []byte("d"))
		w.shell.say("\x1b[?1049l[detached (from session 0)]\r\nroot@host:~# ")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		// User starts typing on the restored nested prompt (unechoed), and async
		// output moves the cursor to a new line ID.
		w.state.typed(session, []byte("rm -rf"))
		w.shell.say("\r\nroot@host:~# ")
		w.state.Wake()
		typedBefore := w.shell.typed()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec with typeahead after tmux detach = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent despite typeahead after tmux detach: %q", got)
		}
	})

	t.Run("unsafe-typeahead-after-ctrl-b-d-before-altscreen-exit", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("tmux\r"))
		w.shell.say("tmux\r\n\x1b[?1049h\x1b[Hroot@host:~# \x1b[24;1H[0] 0:bash*")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		// User presses Ctrl-B d and immediately types "rm -rf ~" while the local
		// screen is still in AltScreen; then ?1049l and the nested prompt arrive
		// before the echo of "rm -rf ~".
		w.state.typed(session, []byte{2})
		w.state.typed(session, []byte("d"))
		w.state.typed(session, []byte("rm -rf ~"))
		w.shell.say("\x1b[?1049l[detached (from session 0)]\r\nroot@host:~# ")
		w.state.Wake()
		typedBefore := w.shell.typed()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec with typeahead after Ctrl-B d before ?1049l = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent onto unechoed typeahead typed before ?1049l: %q", got)
		}
	})

	t.Run("unsafe-typeahead-after-less-q-before-altscreen-exit", func(t *testing.T) {
		w := newNestedExecWorld(t)
		w.tick(aiPromptQuiet + 100*time.Millisecond)
		session := &w.state.sessions[0]

		w.state.typed(session, []byte("less /etc/hosts\r"))
		w.shell.say("less /etc/hosts\r\n\x1b[?1049h\x1b[H127.0.0.1 localhost\r\n:")
		w.state.Wake()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		w.state.typed(session, []byte("q"))
		w.state.typed(session, []byte("rm -rf ~"))
		w.shell.say("\x1b[?1049l\r\nroot@host:~# ")
		w.state.Wake()
		typedBefore := w.shell.typed()
		w.tick(aiPromptQuiet + 100*time.Millisecond)

		exec, err := w.state.beginExec(tools.TerminalExecArgs{Command: "echo unsafe"})
		if err != nil || exec == nil || exec.sent || len(exec.pending) == 0 {
			t.Fatalf("beginExec with typeahead after less q before ?1049l = %v, %v; want queued", exec, err)
		}
		w.tick(aiPromptWait)
		w.state.checkPendingExec(w.term)
		if !errors.Is(exec.startErr, errPromptNotReady) {
			t.Fatalf("startErr = %v; want errPromptNotReady", exec.startErr)
		}
		if got := w.shell.typed(); got != typedBefore {
			t.Fatalf("command sent onto unechoed typeahead typed after less q: %q", got)
		}
	})
}

func TestReadTerminalScreenDoesNotTruncateTallTmuxWindow(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	state.Resize(gfx.Size{Width: 1200, Height: 1600})
	term := state.sessions[0].term
	shell.say("\x1b[?1049h\x1b[1;1Hroot@host:~# \x1b[70;1H[0] 0:bash*")
	pumpUntil(t, state, "tall tmux screen", func() bool {
		return term.screen.Modes().AltScreen && strings.Contains(term.screen.Text(), "[0] 0:bash*")
	})
	if gotLines := len(strings.Split(term.screen.Text(), "\n")); gotLines <= tools.DefaultReadLines {
		t.Fatalf("precondition failed: screen lines = %d, want > %d", gotLines, tools.DefaultReadLines)
	}

	backend := &aiBackend{state: state}
	readTerminal := func(args tools.TerminalReadArgs) string {
		t.Helper()
		type res struct {
			text string
			err  error
		}
		done := make(chan res, 1)
		go func() {
			text, err := backend.ReadTerminal(t.Context(), args)
			done <- res{text: text, err: err}
		}()
		var got res
		pumpUntil(t, state, "ReadTerminal", func() bool {
			select {
			case got = <-done:
				return true
			default:
				return false
			}
		})
		if got.err != nil {
			t.Fatalf("ReadTerminal(%+v): %v", args, got.err)
		}
		return got.text
	}

	defaultArgs, err := tools.DecodeTerminalRead([]byte(`{"scope":"screen"}`))
	if err != nil {
		t.Fatalf("DecodeTerminalRead default: %v", err)
	}
	gotDefault := readTerminal(defaultArgs)
	if !strings.Contains(gotDefault, "root@host:~#") || !strings.Contains(gotDefault, "[0] 0:bash*") {
		t.Fatalf("default screen read truncated top prompt on tall tmux window:\n%q", gotDefault)
	}

	// Manually constructed Lines: 60 must still honor 60 and not silently widen to 500.
	gotSixty := readTerminal(tools.TerminalReadArgs{Scope: tools.ScopeScreen, Lines: tools.DefaultReadLines})
	if strings.Contains(gotSixty, "root@host:~#") || !strings.Contains(gotSixty, "[0] 0:bash*") {
		t.Fatalf("manual Lines=60 should stay capped at 60:\n%q", gotSixty)
	}

	explicitArgs, err := tools.DecodeTerminalRead([]byte(`{"scope":"screen","lines":10}`))
	if err != nil {
		t.Fatalf("DecodeTerminalRead explicit: %v", err)
	}
	gotExplicit := readTerminal(explicitArgs)
	if strings.Contains(gotExplicit, "root@host:~#") || !strings.Contains(gotExplicit, "[0] 0:bash*") {
		t.Fatalf("explicit lines=10 should still return only the tail:\n%q", gotExplicit)
	}
}
