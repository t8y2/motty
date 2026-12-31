package workbench

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"motty/internal/cmdhistory"
	"motty/internal/completion"
	"motty/internal/pathcomp"

	"github.com/vivaui/viva/gfx"
)

func TestHistoryCompletionShowsCommandBeforeEnter(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	before := len(shell.typed())
	typeTerminalText(state, "motty-test")
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	state.Wake()
	if got := shell.typed()[before:]; got != command {
		t.Fatalf("Up sent %q, want %q without Enter", got, command)
	}
	if !strings.Contains(screenText(state, 0), command) {
		t.Fatal("selected history command missing from the terminal")
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if got := shell.typed()[before:]; got != command+"\r" {
		t.Fatalf("after Enter sent %q, want the command submitted once", got)
	}
}

func TestHistoryCompletionArrowSelectionFlushesBeforeShellKey(t *testing.T) {
	for _, tc := range []struct {
		name    string
		key     gfx.Key
		encoded string
	}{
		{"Enter", gfx.KeyEnter, "\r"},
		{"Tab", gfx.KeyTab, "\t"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkHistoryCompletionBeforeShellKey(t, tc.key, tc.encoded)
		})
	}
}

func checkHistoryCompletionBeforeShellKey(t *testing.T, shellKey gfx.Key, encoded string) {
	t.Helper()
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	state.history.tabCycle = false
	const prefix = "motty-test "
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: prefix + "alpha"}, {Command: prefix + "beta"}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, prefix)
	state.Wake()

	rows := state.completion.list.candidates
	if len(rows) < 2 || !rows[0].FromHistory || !rows[1].FromHistory {
		t.Fatalf("expected two history rows, got %+v", rows)
	}
	first, second := rows[0].Insert, rows[1].Insert
	// Keep the first edit in flight while the user moves to the second row.
	shell.onWrite = nil
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	if got := shell.typed()[before:]; got != first {
		t.Fatalf("first Down sent %q, want %q", got, first)
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyDown})
	if got := shell.typed()[before:]; got != first {
		t.Fatalf("second Down sent %q before echo, want %q", got, first)
	}
	backspace := session.term.deleteKeys.EraseByte()
	key(state, 0, gfx.KeyEvent{Key: shellKey})
	want := first + strings.Repeat(string(backspace), len(first)) + second + encoded
	if got := shell.typed()[before:]; got != want {
		t.Fatalf("after shell key sent %q, want %q", got, want)
	}
}

// TestHistoryCompletionArrowKeepsListUnderPendingEcho reproduces a blocked
// flow: typing one more character after the list opened leaves that char's echo
// pending, so the snapshot captured before draining output no longer matches the
// prompt version. An arrow onto a history row must keep the key with the list
// instead of returning false (which closes the list and forwards the arrow to
// the shell, letting readline walk its own history over the typed prefix).
func TestHistoryCompletionArrowKeepsListUnderPendingEcho(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "motty-test")
	state.Wake()
	// One more typed char whose echo never lands while the next key is pressed.
	shell.onWrite = nil
	typeTerminalText(state, " ")
	state.Wake()
	rows := state.completion.list.candidates
	var row int
	for i, c := range rows {
		if c.FromHistory {
			row = i
			break
		}
	}
	if row >= len(rows) || !rows[row].FromHistory {
		t.Fatalf("expected a history row, got %+v", rows)
	}
	// Land the arrow on the history row.
	list := &state.completion.list
	list.selected = row
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	// The arrow must not be forwarded to the shell as a bare escape sequence.
	if got := shell.typed()[before:]; strings.Contains(got, "\x1b[A") {
		t.Fatalf("Up was forwarded to the shell as %q; the list should keep it", got)
	}
	if !list.active {
		t.Fatal("list was closed by the arrow; it should keep the key")
	}
}

// TestHistoryCompletionArrowKeepsListWhenDrainRebuilds covers the case where
// the arrow's drain lands the pending echo and rebuilds the candidate list. The
// move ran against the pre-drain list, so its highlighted row no longer names a
// candidate; the arrow must still keep the list open and off the shell instead
// of failing the stale row check and forwarding the escape sequence.
func TestHistoryCompletionArrowKeepsListWhenDrainRebuilds(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "motty-test")
	state.Wake()
	// Type one more char and hold its echo back so the list is stale when the
	// arrow arrives, then let the echo land during the arrow's drain.
	typeTerminalText(state, " ")
	state.Wake()
	rows := state.completion.list.candidates
	var row int
	for i, c := range rows {
		if c.FromHistory {
			row = i
			break
		}
	}
	if row >= len(rows) || !rows[row].FromHistory {
		t.Fatalf("expected a history row, got %+v", rows)
	}
	list := &state.completion.list
	list.selected = row
	// Restore echoing so the arrow's takeOutput drains the queued echo and the
	// rebuild resets the selection.
	echoShellWithSuggestion(shell, "motty-test ", "")
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	if got := shell.typed()[before:]; strings.Contains(got, "\x1b[A") {
		t.Fatalf("Up was forwarded to the shell as %q; the list should keep it after the rebuild", got)
	}
	if !list.active {
		t.Fatal("list was closed by the arrow after a rebuild; it should keep the key")
	}
	_ = session
}

// TestHistoryCompletionEnterFallsThroughAfterTypingOverRow reproduces the
// second blocked flow: after an arrow recalls a history command, typing an edit
// ends the cycle but leaves list.selected pointing at the history row. Enter
// before that edit's echo arrives then takes the selected-row accept path,
// fails the stale snapshot, and consumes the key — so the shell gets the typed
// text with no "\r". Enter must fall through to the shell when acceptance
// cannot be proven.
func TestHistoryCompletionEnterFallsThroughAfterTypingOverRow(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const command = "motty-test status"
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(session): {{Command: command}},
		"":                  nil,
	}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	// Type enough of the command that its history row is the only candidate, so
	// Up lands on it and recalls the full command onto the prompt.
	typeTerminalText(state, "motty-test")
	state.Wake()
	rows := state.completion.list.candidates
	if len(rows) != 1 || !rows[0].FromHistory {
		t.Fatalf("expected a single history row, got %+v", rows)
	}
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyUp})
	state.Wake()
	if !strings.Contains(screenText(state, 0), command) {
		t.Fatal("Up did not recall the history command onto the prompt")
	}
	// The history row is now on the prompt. Type an edit whose echo is pending.
	shell.onWrite = nil
	typeTerminalText(state, "x")
	state.Wake()
	before := len(shell.typed())
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	got := shell.typed()[before:]
	if !strings.HasSuffix(got, "\r") {
		t.Fatalf("Enter swallowed the submit; shell got %q, want it to end with \\r", got)
	}
	_ = session
}

func TestCommandHistoryBeforePathArgument(t *testing.T) {
	for _, command := range []string{"cd", "cat", "less"} {
		t.Run(command, func(t *testing.T) {
			state, shell, advance := shellSuggestionSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			state.history.on = true
			want := command + " /tmp/example"
			state.history.ghost = map[string][]cmdhistory.Entry{historyKey(session): {{Command: want}}, "": nil}
			echoShellWithSuggestion(shell, "", "")
			advance(100 * time.Millisecond)
			check := func(prefix string) {
				t.Helper()
				for _, row := range state.completion.list.candidates {
					if row.Text == want && prefix+row.Insert == want {
						return
					}
				}
				t.Fatalf("missing history completion for %q after typing %q", want, prefix)
			}
			if command == "cd" {
				typeTerminalText(state, "c")
				state.Wake()
				check("c")
				typeTerminalText(state, "d")
			} else {
				typeTerminalText(state, command)
			}
			state.Wake()
			check(command)
			// A directory can fill every slot. Its arrival must not evict
			// the matching command, even when the list is rebuilt.
			session.term.folderIntegrationSeen = true
			session.term.promptReturned = true
			session.startDirectory = "/tmp"
			pc := state.pathCompletionFor(session)
			entries := make([]pathcomp.Entry, pathcomp.MaxCandidates)
			for i := range entries {
				entries[i] = pathcomp.Entry{Name: "dir" + strconv.Itoa(i), Dir: true}
			}
			pc.cache["/tmp"] = &pathListing{entries: entries, fetched: true, epoch: session.term.inputGuard.epoch}
			state.completionRebuild(session)
			check(command)
			typeTerminalText(state, " ")
			state.Wake()
			// In the argument the directory leads, and the matching command
			// keeps a row below it even though the directory fills the cap.
			rows := state.completion.list.candidates
			if len(rows) == 0 || rows[0].Insert != "dir0/" {
				t.Fatal("expected the directory listing first after the space")
			}
			history := -1
			for i, row := range rows {
				if row.Text == want && command+" "+row.Insert == want {
					history = i
				}
			}
			if history < 0 {
				t.Fatalf("missing history completion for %q after the space", want)
			}
			for _, row := range rows[history+1:] {
				if row.Kind == completion.KindPath {
					t.Fatal("history row placed above a directory row")
				}
			}
		})
	}
}

// Without shell integration there is no directory to list, and the history of
// the command still continues after the space, as it does for any other
// command (#3609).
func TestCommandHistoryInPathArgumentWithoutDirectory(t *testing.T) {
	state, shell, advance := shellSuggestionSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.history.on = true
	const want = "less /var/log/syslog"
	state.history.ghost = map[string][]cmdhistory.Entry{historyKey(session): {{Command: want}}, "": nil}
	echoShellWithSuggestion(shell, "", "")
	advance(100 * time.Millisecond)
	typeTerminalText(state, "less /v")
	state.Wake()
	if ctx, ok := pathcomp.Parse("less /v"); !ok || !ctx.Path || ctx.Separate {
		t.Fatal("expected a path argument")
	}
	for _, row := range state.completion.list.candidates {
		if row.Text == want && "less /v"+row.Insert == want {
			return
		}
	}
	t.Fatalf("missing history completion in the path argument, rows %+v", state.completion.list.candidates)
}
