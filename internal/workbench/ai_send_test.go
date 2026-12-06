package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
)

// sendRaw runs a backend Send while the test pumps the window thread, which
// tests do by hand instead of running the application loop.
func sendRaw(t *testing.T, state *State, args tools.TerminalSendArgs) (int, error) {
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
	pumpUntil(t, state, "the raw input to be sent", func() bool {
		select {
		case out = <-done:
			return true
		default:
			return false
		}
	})
	return out.sent, out.err
}

// Raw input is for the places terminal_exec cannot go: a bootloader or a login
// prompt has no prompt to wait for, and the bytes must arrive exactly.
func TestTerminalSendWritesRawInputWithoutAPrompt(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.shell = kindShell{shell, shellkind.Console}
	shell.say("Hit any key to stop autoboot:  2 ")
	pumpUntil(t, state, "the bootloader prompt", func() bool { return strings.Contains(screenText(state, 0), "autoboot") })
	if _, err := state.beginExec(tools.TerminalExecArgs{Command: "printenv"}); !errors.Is(err, errNoConsolePrompt) {
		t.Fatalf("beginExec error = %v; want errNoConsolePrompt", err)
	}

	sent, err := sendRaw(t, state, tools.TerminalSendArgs{Enter: true})
	if err != nil || sent != 1 {
		t.Fatalf("Send(enter) = %d, %v; want one byte", sent, err)
	}
	if typed := shell.typed(); typed != "\r" {
		t.Fatalf("typed %q; want a bare Enter", typed)
	}
	sent, err = sendRaw(t, state, tools.TerminalSendArgs{Data: "\x03"})
	if err != nil || sent != 1 {
		t.Fatalf("Send(ctrl-c) = %d, %v; want one byte", sent, err)
	}
	if typed := shell.typed(); typed != "\r\x03" {
		t.Fatalf("typed %q; want the raw Ctrl-C after the Enter", typed)
	}
}

// One assistant action owns a terminal: raw input must not land inside a
// command whose output is being captured.
func TestTerminalSendRefusesWhileACommandRuns(t *testing.T) {
	state, shell := assistantTestSession(t, &scriptedModel{turn: func(int, llm.Request) []llm.Event { return textTurn("ok") }})
	term := state.sessions[0].term
	term.shell = kindShell{shell, shellkind.Console}
	shell.say("Switch#")
	pumpUntil(t, state, "the console prompt", func() bool { return strings.Contains(screenText(state, 0), "Switch#") })

	exec, err := state.beginExec(tools.TerminalExecArgs{Command: "display hang"})
	if err != nil || exec == nil {
		t.Fatalf("beginExec = %v, %v", exec, err)
	}
	if _, err := sendRaw(t, state, tools.TerminalSendArgs{Enter: true}); !errors.Is(err, errExecBusy) {
		t.Fatalf("Send error = %v; want errExecBusy", err)
	}
	state.sessions[0].term.finishExec(endStop)
}
