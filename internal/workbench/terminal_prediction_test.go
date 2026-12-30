package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

// echoed plays what a server does with typed text: it arrives after delay, is
// drawn on the emulator and then judged against the prediction.
func echoed(screen *term.Terminal, prediction *terminalPrediction, output string, now time.Duration) bool {
	screen.Write([]byte(output))
	return prediction.reconcile(screen, now)
}

// slowLink replaces the workbench clock with one the test moves, so that echoes
// can take as long as a long link makes them. The workbench draws no guess where
// the echo beats the next frame, which a test running in microseconds would be.
func slowLink(state *State) (advance func(time.Duration)) {
	now := state.now()
	state.options.Now = func() time.Duration { return now }
	return func(delay time.Duration) { now += delay }
}

func visibleAt(prediction *terminalPrediction, now time.Duration) (string, bool) {
	text, _, visible := prediction.overlay(now)
	return text, visible
}

func containsExact(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func containsSubstring(values []string, sub string) bool {
	for _, value := range values {
		if strings.Contains(value, sub) {
			return true
		}
	}
	return false
}

func TestPredictionStopsBeforeACustomSuggestionColor(t *testing.T) {
	screen := term.New(40, 4, 0)
	screen.SetPromptToken("owner")
	screen.Write([]byte("\x1b]777;motty-suggestion;owner;#d3aa8d\x07"))
	color := term.RGB(0xd3, 0xaa, 0x8d)
	cells := make([]term.Cell, 20)
	for i, r := range "git" {
		cells[i] = term.Cell{R: r}
	}
	for i, r := range " status" {
		cells[3+i] = term.Cell{R: r, FG: color}
	}
	if end := predictionRowEditEnd(screen, cells, 20, 3); end != 3 {
		t.Fatalf("edit end = %d, want 3 before the colored suggestion", end)
	}
}

// Mosh predicts pasted text the way it predicts input: a paste on a row whose
// echo is already proven is drawn before the server answers, keys typed after
// it join the same guess, and once the paste has been echoed the row keeps its
// proof so the next key is drawn at once too.
func TestWorkbenchPastesThroughPredictionAndKeepsTheRowProof(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	shell.say("$ ")
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "a"})
	advance(80 * time.Millisecond)
	shell.say("a")
	state.Wake()
	if _, texts := paintedTexts(state); !containsExact(texts, "$ a") {
		t.Fatalf("row was not proven: %q", texts)
	}

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "docker ps"})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ adocker ps") {
		t.Fatalf("paste on a proven row was not drawn before its echo: %q", texts)
	}
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ adocker psx") {
		t.Fatalf("key typed after the paste did not join its guess: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("docker psx")
	state.Wake()
	if got := screenText(state, 0); !strings.Contains(got, "$ adocker psx") {
		t.Fatalf("echoed paste did not reach the screen: %q", got)
	}
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "y"})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ adocker psxy") {
		t.Fatalf("row proof was lost after the paste echo: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("y")
	state.Wake()

	// A fresh row is unproven: the paste waits for its echo like a first key,
	// and that echo then proves the row for the key typed after the paste.
	shell.say("\r\n$ ")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "ls -l"})
	if _, texts := paintedTexts(state); containsSubstring(texts, "ls -l") {
		t.Fatalf("paste on an unproven row was drawn before its echo: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("ls -l")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "q"})
	if _, texts := paintedTexts(state); !containsExact(texts, "$ ls -lq") {
		t.Fatalf("first key after a paste echo was not drawn at once: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("q")
	state.Wake()

	// The Ctrl+V path goes through the same prediction.
	state.pasteTerminalText(session, " --color")
	if _, texts := paintedTexts(state); !containsExact(texts, "$ ls -lq --color") {
		t.Fatalf("Ctrl+V paste was not drawn before its echo: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say(" --color")
	state.Wake()

	// A paste the model cannot hold still keeps the proven row for the key
	// typed after its echo.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "a\tb"})
	advance(80 * time.Millisecond)
	shell.say("a\tb")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "z"})
	if _, texts := paintedTexts(state); !containsSubstring(texts, "z") {
		t.Fatalf("row proof was lost after an unmodelled paste: %q", texts)
	}
}

// A paste into a prompt that does not echo must stay hidden like the first
// typed character, and output that leaves the screen unchanged cannot prove it.
func TestWorkbenchPastedInputStaysHiddenOnAPasswordPrompt(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	advance := slowLink(state)
	shell.say("Password: ")
	state.Wake()

	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "hunter2"})
	if _, texts := paintedTexts(state); containsSubstring(texts, "hunter2") {
		t.Fatalf("password paste was drawn before any echo proof: %q", texts)
	}
	advance(80 * time.Millisecond)
	shell.say("\x07")
	state.Wake()
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: "x"})
	if _, texts := paintedTexts(state); containsSubstring(texts, "hunter2") {
		t.Fatalf("unchanged screen proved a password prompt: %q", texts)
	}
}

func TestWorkbenchBackspaceKeepsPromptAfterHistoryRecall(t *testing.T) {
	state, _, _, shell := liveSession(t)
	advance := slowLink(state)
	const prompt = "cqlsh:example> "
	const command = "desc school_user;"
	shell.say(prompt)
	state.Wake()
	state.terminalText(state.sessions[0].ID, app.TextEvent{Kind: app.TextInsert, Text: command})
	advance(80 * time.Millisecond)
	shell.say(command)
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	shell.say("\r\nCREATE TABLE school_user (...)\r\n" + prompt)
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	shell.say(command)
	state.Wake()

	shell.input = nil
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace})
	advance(80 * time.Millisecond)
	shell.say("\b \b") // A confirmed erasure proves echo, but it doesn't locate the prompt boundary.
	state.Wake()
	const extra = 5
	for range len(command) - 1 + extra {
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace, Repeat: true})
		if x, ok := state.sessions[0].term.prediction.caretX(state.now()); ok && x < len(prompt) {
			t.Fatalf("predicted cursor crossed the prompt on the recalled line: column %d, prompt ends at %d", x, len(prompt))
		}
	}
	if got, want := string(shell.input), strings.Repeat("\x7f", len(command)+extra); got != want {
		t.Fatalf("Backspaces sent to the shell = %q, want %q", got, want)
	}
	shell.say(strings.Repeat("\b \b", len(command)-1))
	state.Wake()
	if got := screenText(state, 0); !strings.HasSuffix(strings.TrimRight(got, " \n"), strings.TrimRight(prompt, " ")) {
		t.Fatalf("screen after the remote echo = %q, want final prompt %q", got, prompt)
	}
}

func TestWorkbenchPredictsBackspaceWithKnownInputBoundary(t *testing.T) {
	for _, tt := range []struct{ name, prompt string }{
		{name: "typed at column zero"},
		{name: "marked prompt with recalled history", prompt: "$ "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			advance := slowLink(state)
			const command = "abc"
			prompt := tt.prompt
			if prompt != "" {
				session.term.screen.SetPromptToken("owner")
				shell.say("\x1b]133;A;motty=owner\a" + prompt + "\x1b]133;B;motty=owner\a")
				state.Wake()
				key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
			} else {
				state.terminalText(session.ID, app.TextEvent{Kind: app.TextInsert, Text: command})
			}
			advance(80 * time.Millisecond)
			shell.say(command)
			state.Wake()
			for i := range len(command) + 2 {
				key(state, 0, gfx.KeyEvent{Key: gfx.KeyBackspace, Repeat: i > 0})
				if i == 0 && prompt != "" {
					// The unpredicted Up key suspended immediate echo until the first edit is confirmed.
					advance(80 * time.Millisecond)
					shell.say("\b \b")
					state.Wake()
					continue
				}
				want := len(prompt) + max(0, len(command)-i-1)
				if x, ok := session.term.prediction.caretX(state.now()); !ok || x != want {
					t.Fatalf("predicted caret = %d (visible=%v), want %d", x, ok, want)
				}
			}
		})
	}
}
