package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// shellSuggestionSession opens a terminal whose fake shell can be set up to
// draw an inline suggestion after the cursor, as fish and zsh-autosuggestions
// do. The clock is controlled so the recorder sees the line begin after the
// prompt has been quiet, as it does for a person typing.
func shellSuggestionSession(t *testing.T) (*State, *fakeShell, func(time.Duration)) {
	t.Helper()
	world, options := newWorld(t)
	options.Invalidate = func() {}
	now := time.Duration(0)
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseConnected
		s.ServerVersion = "SSH-2.0-Test"
		s.Method = "password"
	})
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m$ ")
	state.Wake()
	settleSessionBackground(t, state)
	advance := func(d time.Duration) { now += d }
	return state, shell, advance
}

// echoShellWithSuggestion makes the fake shell echo what is typed and, once
// line is on the prompt, draw suggestion in the shell's own grey style after
// the cursor, leaving the cursor at the end of the typed text.
func echoShellWithSuggestion(shell *fakeShell, line, suggestion string) {
	current := ""
	shell.onWrite = func(p []byte) {
		s := string(p)
		if strings.Contains(s, "\x1b") {
			// The shell receives an accept/navigation key meant for its own
			// suggestion; the test asserts on the bytes it was sent.
			return
		}
		current += s
		shell.say("\r$ " + current)
		if current == line {
			shell.say("\x1b[90m" + suggestion + "\x1b[0m" + fmt.Sprintf("\x1b[%dD", len([]rune(suggestion))))
		}
	}
}

func typeTerminalText(state *State, text string) {
	id := state.activeSessionID
	for _, r := range text {
		state.terminalText(id, app.TextEvent{Kind: app.TextInsert, Text: string(r)})
	}
}

// When Motty's automatic list pops up beside the shell's own inline suggestion,
// Right must leave the key to the shell so it accepts the suggestion already on
// screen, instead of typing the list's first row over it.
func TestAcceptKeyTakesTheShellSuggestionBeforeTheUnchosenList(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	state.snippets.list = []snippet{{Name: "acme", Command: "curl https://get.acme.sh | sh"}}
	echoShellWithSuggestion(shell, "curl ", "-fsSL https://antigravity.google/cli/install.sh | bash")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "curl ")
	state.Wake()
	if !state.completion.list.active || !state.completion.list.auto || state.completion.list.selected != -1 {
		t.Fatalf("list active=%v auto=%v selected=%d, want an unselected automatic list",
			state.completion.list.active, state.completion.list.auto, state.completion.list.selected)
	}
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyRight})
	if got := shell.typed()[before:]; got != "\x1b[C" {
		t.Fatalf("Right sent %q to the shell, want the right-arrow key", got)
	}
	if strings.Contains(shell.typed(), "get.acme.sh") {
		t.Fatalf("Right typed the list's first row: %q", shell.typed())
	}
}

// Once the user highlights a list row, the accept key takes that row even
// beside the shell's suggestion.
func TestAcceptKeyTakesAHighlightedListRowBesideTheShellSuggestion(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	state.snippets.list = []snippet{{Name: "acme", Command: "curl https://get.acme.sh | sh"}}
	echoShellWithSuggestion(shell, "curl ", "-fsSL https://antigravity.google/cli/install.sh | bash")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "curl ")
	state.Wake()
	if !state.completion.list.active || state.completion.list.selected != -1 {
		t.Fatalf("list active=%v selected=%d, want an unselected automatic list",
			state.completion.list.active, state.completion.list.selected)
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	if state.completion.list.selected != 0 {
		t.Fatalf("Down selected %d, want 0", state.completion.list.selected)
	}
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyRight})
	if got := shell.typed()[before:]; got != "https://get.acme.sh | sh" {
		t.Fatalf("Right sent %q, want the chosen row's suffix", got)
	}
}

// Without a shell suggestion, the accept key still takes the list's first row.
func TestAcceptKeyStillTakesTheFirstListRowWithoutShellSuggestion(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	state.snippets.list = []snippet{{Name: "acme", Command: "curl https://get.acme.sh | sh"}}
	current := ""
	shell.onWrite = func(p []byte) {
		current += string(p)
		shell.say("\r$ " + current)
	}
	advance(100 * time.Millisecond)
	typeTerminalText(state, "curl ")
	state.Wake()
	if !state.completion.list.active || state.completion.list.selected != -1 {
		t.Fatalf("list active=%v selected=%d, want an unselected automatic list",
			state.completion.list.active, state.completion.list.selected)
	}
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyRight})
	if got := shell.typed()[before:]; got != "https://get.acme.sh | sh" {
		t.Fatalf("Right sent %q, want the list's first row", got)
	}
}

// End is the shipped accept key's inline-suggestion alias, so beside a shell
// suggestion it reaches the shell instead of jumping to the list's last row.
func TestEndReachesTheShellBesideItsSuggestion(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	state.snippets.list = []snippet{{Name: "acme", Command: "curl https://get.acme.sh | sh"}}
	echoShellWithSuggestion(shell, "curl ", "-fsSL https://antigravity.google/cli/install.sh | bash")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "curl ")
	state.Wake()
	if !state.completion.list.active || state.completion.list.selected != -1 {
		t.Fatalf("list active=%v selected=%d, want an unselected automatic list",
			state.completion.list.active, state.completion.list.selected)
	}
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnd})
	if got := shell.typed()[before:]; got != "\x1b[F" {
		t.Fatalf("End sent %q, want the end key for the shell", got)
	}
}

// With Tab cycling off, the default, Tab keeps belonging to the shell.
func TestTabReachesTheShellBesideItsSuggestion(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	state.snippets.list = []snippet{{Name: "acme", Command: "curl https://get.acme.sh | sh"}}
	state.history.tabCycle = false
	echoShellWithSuggestion(shell, "curl ", "-fsSL https://antigravity.google/cli/install.sh | bash")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "curl ")
	state.Wake()
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	if got := shell.typed()[before:]; got != "\t" {
		t.Fatalf("Tab sent %q, want the tab key for the shell", got)
	}
}

// When a shell without integration draws a grey inline suggestion to the left
// of a visible right prompt, the automatic completion list stays open and
// Right keeps reaching the shell to accept the inline suggestion.
func TestAutoListStaysOpenWithGreySuggestionBeforeRightPrompt(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	state.snippets.list = []snippet{{Name: "git-log", Command: "git log --oneline"}}
	shell.say("\r\x1b[2K$ \x1b7\x1b[50G12:00\x1b8")
	state.Wake()
	current := ""
	shell.onWrite = func(p []byte) {
		s := string(p)
		if strings.Contains(s, "\x1b") {
			return
		}
		current += s
		shell.say(s)
	}
	advance(100 * time.Millisecond)
	typeTerminalText(state, "gi")
	state.Wake()
	if !state.completion.list.active || !state.completion.list.auto || state.completion.list.line != "gi" {
		t.Fatalf("before suggestion: active=%v auto=%v line=%q, want active auto list for %q",
			state.completion.list.active, state.completion.list.auto, state.completion.list.line, "gi")
	}
	shell.say("\x1b[90mt status --short\x1b[39m\x1b[16D")
	state.Wake()
	if !state.completion.list.active || !state.completion.list.auto || state.completion.list.line != "gi" {
		t.Fatalf("after grey suggestion before right prompt: active=%v auto=%v line=%q, want list to stay open",
			state.completion.list.active, state.completion.list.auto, state.completion.list.line)
	}
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyRight})
	if got := shell.typed()[before:]; got != "\x1b[C" {
		t.Fatalf("Right sent %q to the shell, want the right-arrow key", got)
	}
}
