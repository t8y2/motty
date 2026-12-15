package workbench

import (
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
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
