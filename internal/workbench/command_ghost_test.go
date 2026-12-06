package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/cmdhistory"
)

// ghostWorld is a history world whose host already has some commands.
func ghostWorld(t *testing.T, commands ...string) *historyWorld {
	t.Helper()
	h := newHistoryWorld(t, true)
	// Inline suggestions are the subject here; the automatic list has its own
	// tests.
	h.state.history.suggestOff, h.state.history.inlineOff = false, false
	store := h.state.historyStore()
	key := historyKey(&h.state.sessions[0])
	base := time.Now()
	for index, command := range commands {
		if err := store.Record(key, command, base.Add(time.Duration(index)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := store.List(key)
	if err != nil {
		t.Fatal(err)
	}
	// Seed the fixture's prepared cache; real windows fill it off the UI thread.
	h.state.forgetCompletionHistory()
	h.state.history.ghost = map[string][]cmdhistory.Entry{key: entries}

	return h
}

func (h *historyWorld) ghost() (string, bool) { return h.state.commandGhost(&h.state.sessions[0]) }

func (h *historyWorld) key(event gfx.KeyEvent) {
	event.Target = terminalTestHit(h.state, &h.state.sessions[0])
	h.state.Key(event)
	h.state.Wake()
}

func TestGhostFastTypingAfterPrompt(t *testing.T) {
	h := ghostWorld(t, "docker compose up -d", "git checkout main")
	inputGuardPrompt(h.state, &h.state.sessions[0], h.shell, "utf8", "")
	h.clock += 10 * time.Millisecond
	h.type_("git ch")
	if rest, ok := h.ghost(); !ok || rest != "eckout main" {
		t.Fatalf("suggestion = %q, %v, want %q, true", rest, ok, "eckout main")
	}
}

func TestFastTypingIntoRunningProgramIsNotSuggestedOrRecorded(t *testing.T) {
	for _, output := range []string{"Enter query> ", "100%", "user@example.com is down", "diff: a >"} {
		t.Run(output, func(t *testing.T) {
			h := ghostWorld(t, "git checkout main")
			session := &h.state.sessions[0]
			inputGuardPrompt(h.state, session, h.shell, "utf8", "")
			// A command starts running and revokes shell prompt ownership.
			h.shell.say(folderSyncMarker(session, "C") + "\r\n" + output)
			h.state.Wake()
			h.clock += 10 * time.Millisecond
			h.type_("git ch")
			if rest, ok := h.ghost(); ok {
				t.Fatalf("running program output %q offered suggestion %q", output, rest)
			}
			h.type_("\r")
			for _, cmd := range h.remembered(historyKey(session)) {
				if cmd == "git ch" {
					t.Fatalf("running program input %q was recorded in history", cmd)
				}
			}
		})
	}
}

func TestTypingTheStartOfAKnownCommandSuggestsTheRestAndRightArrowTakesIt(t *testing.T) {
	h := ghostWorld(t, "docker compose up -d", "git checkout main")
	h.prompt("deploy@prod:~$ ")
	if rest, ok := h.ghost(); ok {
		t.Fatalf("an empty prompt suggests %q", rest)
	}
	h.type_("git ch")
	if rest, ok := h.ghost(); !ok || rest != "eckout main" {
		t.Fatalf("suggestion = %q, %v", rest, ok)
	}
	before := len(h.shell.input)
	h.key(gfx.KeyEvent{Key: gfx.KeyRight})
	if got := string(h.shell.input[before:]); got != "eckout main" {
		t.Fatalf("the shell got %q, want the rest of the command and no arrow key", got)
	}
	if _, ok := h.ghost(); ok {
		t.Fatal("a complete command still has a suggestion")
	}
	// What was taken is the user's line: Enter remembers it as typed.
	h.type_("\r")
	if got := h.remembered(""); len(got) != 2 || got[0] != "git checkout main" {
		t.Fatalf("remembered %q", got)
	}
}

func TestAConfiguredQuickCommandIsSuggestedInline(t *testing.T) {
	h := ghostWorld(t, "git status")
	h.state.snippets.list = []snippet{{Name: "fetch all", Command: "git fetch --all --prune"}}
	h.prompt("$ ")
	h.type_("git f")
	if rest, ok := h.ghost(); !ok || rest != "etch --all --prune" {
		t.Fatalf("suggestion = %q, %v", rest, ok)
	}
	// A quick command is the user's own configuration, not learned history:
	// it is offered even where learning is off.
	h.state.history.on = false
	if rest, ok := h.ghost(); !ok || rest != "etch --all --prune" {
		t.Fatalf("a quick command needs the history: suggestion = %q, %v", rest, ok)
	}
	h.state.history.on = true
	// A host excluded from history is excluded from every hint.
	h.state.sessions[0].host.NoHistory = true
	if rest, ok := h.ghost(); ok {
		t.Fatalf("an excluded host is offered %q", rest)
	}
	h.state.sessions[0].host.NoHistory = false
	before := len(h.shell.input)
	h.key(gfx.KeyEvent{Key: gfx.KeyRight})
	if got := string(h.shell.input[before:]); got != "etch --all --prune" {
		t.Fatalf("the shell got %q, want the rest of the quick command", got)
	}
}

func TestAQuickCommandThatCannotBeTypedAsOneLineIsNotSuggested(t *testing.T) {
	// One snippet per case: sharing a prefix would make the ambiguity rule,
	// not the rule under test, responsible for the empty suggestion.
	for _, tc := range []struct {
		name    string
		command string
	}{
		{"templated", "git {{branch}}"},
		{"multi-line", "git log\nstatus"},
		{"secret", "git clone https://user:token@example.com/repo"},
		{"too long", "git " + strings.Repeat("x", cmdhistory.MaxCommand)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ghostWorld(t, "ls -la")
			h.state.snippets.list = []snippet{{Name: tc.name, Command: tc.command}}
			h.prompt("$ ")
			h.type_("git ")
			if rest, ok := h.ghost(); ok {
				t.Fatalf("an untypable quick command suggests %q", rest)
			}
		})
	}
}

func TestTwoQuickCommandsWithTheSameStartAreNotGuessed(t *testing.T) {
	h := ghostWorld(t, "ls -la")
	h.state.snippets.list = []snippet{
		{Name: "fetch one", Command: "git fetch one"},
		{Name: "fetch two", Command: "git fetch two"},
	}
	h.prompt("$ ")
	h.type_("git ")
	if rest, ok := h.ghost(); ok {
		t.Fatalf("ambiguous quick commands suggest %q", rest)
	}
}

func TestHistoryWinsOverAQuickCommandInline(t *testing.T) {
	h := ghostWorld(t, "git format-patch main")
	h.state.snippets.list = []snippet{{Name: "fetch", Command: "git fetch --all"}}
	h.prompt("$ ")
	h.type_("git f")
	if rest, ok := h.ghost(); !ok || rest != "ormat-patch main" {
		t.Fatalf("suggestion = %q, %v; want the history entry", rest, ok)
	}
}

func TestInlineSuggestionSettingsHideQuickCommands(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  func(*historyWorld)
	}{
		{"inline off", func(h *historyWorld) { h.state.history.inlineOff = true }},
		{"suggest off", func(h *historyWorld) { h.state.history.suggestOff = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ghostWorld(t, "ls -la")
			tc.off(h)
			h.state.snippets.list = []snippet{{Name: "fetch", Command: "git fetch --all"}}
			h.prompt("$ ")
			h.type_("git f")
			if rest, ok := h.ghost(); ok {
				t.Fatalf("a disabled hint suggests %q", rest)
			}
		})
	}
}

func TestAltRightTakesOneWordOfTheSuggestion(t *testing.T) {
	h := ghostWorld(t, "kubectl get pods -n kube-system")
	h.prompt("$ ")
	h.type_("kubectl ")
	before := len(h.shell.input)
	h.key(gfx.KeyEvent{Key: gfx.KeyRight, Modifiers: gfx.ModifierAlt})
	if got := string(h.shell.input[before:]); got != "get" {
		t.Fatalf("the shell got %q, want one word", got)
	}
	h.key(gfx.KeyEvent{Key: gfx.KeyRight, Modifiers: gfx.ModifierAlt})
	if got := string(h.shell.input[before:]); got != "get pods" {
		t.Fatalf("the shell got %q, want the second word too", got)
	}
}

func TestRightArrowIsTheShellsWhenNothingIsSuggested(t *testing.T) {
	h := ghostWorld(t, "git status")
	h.prompt("$ ")
	h.type_("ls")
	before := len(h.shell.input)
	h.key(gfx.KeyEvent{Key: gfx.KeyRight})
	if got := string(h.shell.input[before:]); got != "\x1b[C" {
		t.Fatalf("the shell got %q, want the arrow key", got)
	}
}

func TestNothingIsSuggestedWhereTheHistoryDoesNotApply(t *testing.T) {
	// Switched off, by the setting or by the history itself.
	h := ghostWorld(t, "git status")
	h.prompt("$ ")
	h.type_("git s")
	h.state.setCompletionMode(completionOff)
	if rest, ok := h.ghost(); ok {
		t.Fatalf("suggestions are off but %q is offered", rest)
	}
	h.state.setCompletionMode(completionInline)
	h.state.history.on = false
	if rest, ok := h.ghost(); ok {
		t.Fatalf("the history is off but %q is offered", rest)
	}
	h.state.history.on = true
	h.state.sessions[0].host.NoHistory = true
	if rest, ok := h.ghost(); ok {
		t.Fatalf("an excluded host is offered %q", rest)
	}

	// A prompt that asks for a secret, even though the answer is echoed.
	h = ghostWorld(t, "git status")
	h.prompt("[sudo] password for deploy: ")
	h.type_("git s")
	if rest, ok := h.ghost(); ok {
		t.Fatalf("an answer to a password prompt is offered %q", rest)
	}

	// A line kept out of the history on purpose.
	h = ghostWorld(t, "git status")
	h.prompt("$ ")
	h.type_(" git s")
	if rest, ok := h.ghost(); ok {
		t.Fatalf("a line starting with a space is offered %q", rest)
	}
}

func TestACommandJustRunIsSuggestedWithoutReloadingTheHistory(t *testing.T) {
	h := ghostWorld(t, "ls")
	h.prompt("$ ")
	h.type_("systemctl status nginx")
	h.type_("\r")
	h.prompt("$ ")
	h.type_("systemctl s")
	if rest, ok := h.ghost(); !ok || rest != "tatus nginx" {
		t.Fatalf("suggestion = %q, %v", rest, ok)
	}
}

func TestTheSuggestionSettingSurvivesARestart(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setCompletionMode(completionOff)
	state.save()
	again := newTestState(t, options)
	if !again.history.suggestOff {
		t.Fatal("turning the suggestions off was forgotten")
	}
}

func TestNoSuggestionIsOfferedWhileBroadcasting(t *testing.T) {
	// Accepting is never typed into several terminals, so showing a suggestion
	// the key could not accept would leave the key doing nothing.
	h := ghostWorld(t, "git status")
	h.prompt("$ ")
	h.type_("git s")
	if _, ok := h.ghost(); !ok {
		t.Fatal("no suggestion before broadcasting")
	}
	h.state.setTabBroadcast(h.state.deck.ActiveWorkspace(), true)
	if rest, ok := h.ghost(); ok {
		t.Fatalf("a broadcasting tab is offered %q", rest)
	}
}

// awaitHistory repaints until the background reader has landed the cache for
// key, as a window's wake-ups do, and fails when it never comes. Asking for
// the ghost itself never starts a read, so the test waits the way a window
// learns of one.
func (h *historyWorld) awaitHistory(t *testing.T, key string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.state.Wake()
		if _, ok := h.state.history.ghost[key]; ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the history of %q was never read", key)
		}
		time.Sleep(time.Millisecond)
	}
}

// A re-run moves a command to the front of the cache and updates its use time,
// so the completion list shows the latest run rather than an older one.
func TestARerunUpdatesTheCachedUseTime(t *testing.T) {
	h := newHistoryWorld(t, true)
	key := historyKey(&h.state.sessions[0])
	old := time.Now().Add(-48 * time.Hour)
	h.state.history.ghost = map[string][]cmdhistory.Entry{
		key: {{Command: "git status", Used: old, Count: 1}},
		"":  {{Command: "git status", Used: old, Count: 1}},
	}
	now := time.Now()
	h.state.noteGhostCommand(key, "git status", now)
	for _, cacheKey := range []string{key, ""} {
		entries := h.state.history.ghost[cacheKey]
		if len(entries) != 1 {
			t.Fatalf("cache %q holds %d entries, want 1", cacheKey, len(entries))
		}
		if !entries[0].Used.Equal(now) {
			t.Fatalf("cache %q keeps Used = %v, want the rerun time %v", cacheKey, entries[0].Used, now)
		}
	}
}

// A command this host has never run, but the user ran on another host, is
// suggested once the host's own history has no match: the same machines often
// share one job (#219). The merged cache is not injected: the background read
// the window requests fills it, and the frame only reads what landed.
func TestACommandFromAnotherHostIsSuggestedWhenThisHostHasNoMatch(t *testing.T) {
	h := ghostWorld(t, "docker compose up -d")
	store := h.state.historyStore()
	if err := store.Record("other-host", "systemctl restart nginx", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	h.prompt("deploy@prod:~$ ")
	// The host's own history still speaks first.
	h.type_("docker co")
	if rest, ok := h.ghost(); !ok || rest != "mpose up -d" {
		t.Fatalf("suggestion = %q, %v; want the host's own command", rest, ok)
	}
	// With no match of its own, what another host knows is offered once the
	// repaint has adopted the read.
	h.type_("\b\b\b\b\b\b\b\b\b")
	h.awaitHistory(t, "")
	h.type_("systemctl re")
	if rest, ok := h.ghost(); !ok || rest != "start nginx" {
		t.Fatalf("suggestion = %q, %v; want the command another host knows", rest, ok)
	}
}

// A host that keeps no history draws no suggestion from anyone else's either,
// and never asks for the merged read.
func TestAHostThatKeepsNoHistoryGetsNoSuggestionFromOtherHosts(t *testing.T) {
	h := ghostWorld(t, "docker compose up -d")
	store := h.state.historyStore()
	if err := store.Record("other-host", "systemctl restart nginx", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	h.state.sessions[0].host.NoHistory = true
	h.state.forgetCompletionHistory()
	delete(h.state.completion.historyPending, "")
	h.prompt("deploy@prod:~$ ")
	h.type_("systemctl re")
	if rest, ok := h.ghost(); ok {
		t.Fatalf("a no-history host was suggested %q", rest)
	}
	if h.state.completion.historyPending[""] {
		t.Fatal("a host that keeps no history asked for the merged history")
	}
}

// A command just remembered joins the merged cache at its front as well, so a
// second host of the same job suggests it before any reload.
func TestACommandJustRunJoinsTheMergedCacheToo(t *testing.T) {
	h := ghostWorld(t, "ls")
	h.awaitHistory(t, "")
	h.state.history.ghost[""] = make([]cmdhistory.Entry, 0)
	h.prompt("$ ")
	h.type_("systemctl status nginx")
	h.type_("\r")
	for _, key := range []string{historyKey(&h.state.sessions[0]), ""} {
		entries := h.state.history.ghost[key]
		if len(entries) == 0 || entries[0].Command != "systemctl status nginx" {
			t.Fatalf("the cache of %q starts with %v, want the command just run", key, entries)
		}
	}
}

// Reading the ghost with no merged cache is a pure read: a frame must not open
// the history or start a worker, so only a wake-up may ask for it.
func TestAskingForTheGhostNeverStartsAHistoryRead(t *testing.T) {
	h := ghostWorld(t, "docker compose up -d")
	h.prompt("$ ")
	h.type_("systemctl re")
	delete(h.state.history.ghost, "")
	delete(h.state.completion.historyPending, "")
	h.state.commandGhost(&h.state.sessions[0])
	if h.state.completion.historyPending[""] {
		t.Fatal("reading the ghost started a history read")
	}
}
