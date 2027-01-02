package workbench

import (
	"testing"
	"time"
	"unicode/utf8"

	"motty/internal/pathcomp"

	"github.com/vivaui/viva/gfx"
)

// uniqueDirectorySession opens a session whose path completion can list a
// chain of single-child directories and echoes typed edits. hold pauses the
// echo of an edit so a test can press Tab again before the shell answers.
func uniqueDirectorySession(t *testing.T) (*State, *fakeShell, func(time.Duration), func() string, func(bool), func()) {
	t.Helper()
	state, shell, advance := shellSuggestionSession(t)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("active session not found")
	}
	state.history.tabCycle = true
	session.term.folderIntegrationSeen = true
	session.term.promptReturned = true
	session.startDirectory = "/home"
	pc := state.pathCompletionFor(session)
	if pc == nil {
		t.Fatal("path completion unavailable")
	}
	epoch := session.term.inputGuard.epoch
	for dir, entries := range map[string][]pathcomp.Entry{
		"/home":                    {{Name: "One", Dir: true}},
		"/home/One":                {{Name: "Two", Dir: true}},
		"/home/One/Two":            {{Name: "Three", Dir: true}},
		"/home/One/Two/Three":      {{Name: "Four", Dir: true}},
		"/home/One/Two/Three/Four": nil,
	} {
		pc.cache[dir] = &pathListing{entries: entries, fetched: true, epoch: epoch}
		pc.order = append(pc.order, dir)
	}
	current := ""
	hold := false
	shell.onWrite = func(p []byte) {
		for _, r := range string(p) {
			switch r {
			case 0x15:
				current = ""
			case 0x7f, 0x08:
				if current != "" {
					_, size := utf8.DecodeLastRuneInString(current)
					current = current[:len(current)-size]
				}
			default:
				if r >= 0x20 {
					current += string(r)
				}
			}
		}
		if !hold {
			shell.say("\r$ " + current)
		}
	}
	line := func() string { return current }
	pause := func(on bool) { hold = on }
	release := func() { shell.say("\r$ " + current) }
	return state, shell, advance, line, pause, release
}

// A single-child directory completes to its one child on each Tab, as the
// shell's own menu-complete does. The finished row must not leave the list
// cycling over itself (#4752).
func TestTabCycleCompletesUniqueDirectoriesInSequence(t *testing.T) {
	state, _, advance, line, _, _ := uniqueDirectorySession(t)
	advance(100 * time.Millisecond)
	typeTerminalText(state, "cd /home/O")
	state.Wake()
	if !state.completion.list.active || len(state.completion.list.candidates) != 1 {
		t.Fatalf("initial list active=%v candidates=%+v", state.completion.list.active, state.completion.list.candidates)
	}
	want := []string{
		"cd /home/One/",
		"cd /home/One/Two/",
		"cd /home/One/Two/Three/",
		"cd /home/One/Two/Three/Four/",
	}
	for step, target := range want {
		key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
		state.Wake()
		if got := line(); got != target {
			t.Fatalf("Tab %d left line %q, want %q (list active=%v candidates=%+v)",
				step+1, got, target, state.completion.list.active, state.completion.list.candidates)
		}
	}
}

// Tab presses made while the completed directory's echo is still on its way
// wait for it and then advance one level each.
func TestTabCycleQueuesUniqueDirectoriesWhileEchoIsPending(t *testing.T) {
	state, shell, advance, line, pause, release := uniqueDirectorySession(t)
	advance(100 * time.Millisecond)
	typeTerminalText(state, "cd /home/O")
	state.Wake()
	if !state.completion.list.active || len(state.completion.list.candidates) != 1 {
		t.Fatalf("initial list active=%v candidates=%+v", state.completion.list.active, state.completion.list.candidates)
	}
	pause(true)
	// Tab completes One/ without its echo; the next two Tabs arrive first.
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	if got := line(); got != "cd /home/One/" {
		t.Fatalf("line after held first Tab = %q, want %q", got, "cd /home/One/")
	}
	if !state.completion.list.chain || state.completion.list.chainTabs != 2 {
		t.Fatalf("chain=%v chainTabs=%d, want true and 2", state.completion.list.chain, state.completion.list.chainTabs)
	}
	// Let each echo land; every landing advances one queued Tab.
	release()
	state.Wake()
	if got := line(); got != "cd /home/One/Two/" {
		t.Fatalf("line after second echo = %q, want %q", got, "cd /home/One/Two/")
	}
	release()
	state.Wake()
	if got := line(); got != "cd /home/One/Two/Three/" {
		t.Fatalf("line after third echo = %q, want %q", got, "cd /home/One/Two/Three/")
	}
	release()
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyTab})
	state.Wake()
	if got := line(); got != "cd /home/One/Two/Three/Four/" {
		t.Fatalf("line after final Tab = %q, want %q", got, "cd /home/One/Two/Three/Four/")
	}
	_ = shell
}
