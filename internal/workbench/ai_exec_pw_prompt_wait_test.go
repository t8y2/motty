package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
)

// A command the assistant runs that reaches an account password prompt must keep
// waiting for the user instead of being interrupted at the deadline: the
// prompt is there for a person, and Ctrl-C would erase it before they can type.
// The wait ends normally once the password is entered and the command returns.
func TestAssistantExecWaitsForAPasswordInsteadOfTimingOut(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	shell.onWrite = func(p []byte) {
		echo := strings.ReplaceAll(string(p), "\n", "\r\n")
		shell.say(echo + "[sudo] password for ops: ")
	}
	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "sudo -v", TimeoutSeconds: 1})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	state.Wake()
	if !exec.awaitingInput.Load() {
		t.Fatalf("the sudo prompt did not mark the command as waiting for input:\n%s", screenText(state, 0))
	}
	if !state.aiAwaitingPasswordInput() {
		t.Fatal("aiAwaitingPasswordInput = false while the terminal shows a sudo prompt")
	}

	// A short deadline must not abort a command that is waiting for the password.
	outcome := make(chan aiExecOutcome, 1)
	go func() {
		result, err := state.aiExecWait(exec, 40*time.Millisecond, nil)
		outcome <- aiExecOutcome{result: result, err: err}
	}()
	select {
	case got := <-outcome:
		t.Fatalf("aiExecWait gave up while the sudo prompt was showing: %+v", got)
	case <-time.After(300 * time.Millisecond):
	}

	// The user answers the prompt; the command finishes and the wait returns.
	shell.say("\r\nuid=0(root)\r\n")
	state.Wake()
	if exec.awaitingInput.Load() {
		t.Fatal("an answered prompt still counts as waiting for input")
	}
	term.finishExec(endMarker)

	pumpUntil(t, state, "the assistant command to finish", func() bool {
		select {
		case got := <-outcome:
			if got.err != nil {
				t.Fatalf("aiExecWait: %v", got.err)
			}
			return true
		default:
			return false
		}
	})
}

// A command that is not sitting at an account prompt must not be marked as
// waiting for a password: ordinary output and a shell prompt keep the normal deadline.
func TestAssistantExecDoesNotWaitForOrdinaryOutput(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	shell.onWrite = func(p []byte) {
		echo := strings.ReplaceAll(string(p), "\n", "\r\n")
		shell.say(echo + "total 0\r\ndrwxr-xr-x  2 root root 0\r\n$ ")
	}
	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "ls -l"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	state.Wake()
	if exec.awaitingInput.Load() {
		t.Fatalf("ordinary output was mistaken for a password prompt:\n%s", screenText(state, 0))
	}
	if state.aiAwaitingPasswordInput() {
		t.Fatal("aiAwaitingPasswordInput = true for a normal command")
	}
	term.finishExec(endMarker)
}

// The panel must say why the run is paused: while a command sits at an account
// prompt, the run status names the terminal password instead of the generic
// "running tool" line.
func TestAssistantRunStatusNamesTheWaitingPassword(t *testing.T) {
	state, _ := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.exec = &aiExec{}
	term.exec.awaitingInput.Store(true)
	defer func() { term.exec = nil }()
	state.ai.pendingRun = &aiPendingRun{stats: aiRunStats{phase: aiRunUsingTool, startedAt: state.now()}}

	status, _ := state.aiRunStatusText()
	if !strings.Contains(status, state.messages.AIPanel.RunAwaitingPassword) {
		t.Fatalf("run status = %q; want it to name the waiting password", status)
	}
}
