package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/cmdhistory"
)

func TestCommandComposerHistory(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := state.composerSession()
	state.history.on = true
	state.history.suggestOff = true
	state.history.ghost = map[string][]cmdhistory.Entry{
		historyKey(s): {{Command: "pwd"}, {Command: "date"}},
		"":            {{Command: "other host"}},
	}
	before := shell.typed()
	state.loadCommandDraft(s, "草稿 draft")
	driver := paneDriver(t, state, gfx.Size{Width: 1024, Height: 680})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(driver.Paint())
	field := s.term.draftField()
	field.Select(2, 2)
	key := func(k gfx.Key, want string) {
		t.Helper()
		check(driver.Key(k, 0))
		if field.Text() != want || shell.typed() != before {
			t.Fatalf("key %v: draft %q, want %q; shell %q", k, field.Text(), want, shell.typed())
		}
	}
	key(gfx.KeyUp, "pwd")
	key(gfx.KeyUp, "date")
	key(gfx.KeyUp, "date")
	key(gfx.KeyDown, "pwd")
	key(gfx.KeyDown, "草稿 draft")
	if field.GetEditor().Caret() != 2 {
		t.Fatal("draft caret not restored")
	}
	key(gfx.KeyUp, "pwd")
	check(driver.Type(" -P"))
	key(gfx.KeyDown, "pwd -P")
	key(gfx.KeyUp, "pwd")
	key(gfx.KeyDown, "pwd -P")
	key(gfx.KeyUp, "pwd")
	state.resetHistorySuggestions()
	if field.Text() != "pwd -P" {
		t.Fatalf("clearing history left %q", field.Text())
	}
	state.history.ghost = map[string][]cmdhistory.Entry{historyKey(s): {{Command: "pwd"}}, "": {{Command: "other host"}}}
	s.host.NoHistory = true
	key(gfx.KeyUp, "pwd -P")
	s.host.NoHistory = false
	state.history.on = false
	key(gfx.KeyUp, "pwd -P")
	state.history.on = true
	s.host.CatalogID = "another"
	state.history.ghost["another"] = nil
	key(gfx.KeyUp, "pwd -P")
}

func TestCommandComposerHistoryVerticalEditing(t *testing.T) {
	state, _, _, _ := liveSession(t)
	s := state.composerSession()
	state.history.on = true
	state.history.ghost = map[string][]cmdhistory.Entry{historyKey(s): {{Command: "pwd"}}}
	driver := paneDriver(t, state, gfx.Size{Width: 1024, Height: 680})
	for _, draft := range []string{"first\nlast", strings.Repeat("wrapped ", 25)} {
		state.loadCommandDraft(s, draft)
		if err := driver.Paint(); err != nil {
			t.Fatal(err)
		}
		field := s.term.draftField()
		editor := field.GetEditor()
		end := editor.Caret()
		if err := driver.Key(gfx.KeyUp, 0); err != nil {
			t.Fatal(err)
		}
		if field.Text() != draft || editor.Caret() >= end {
			t.Fatal("Up did not move within the draft")
		}
		field.Select(1, 1)
		if err := driver.Key(gfx.KeyUp, gfx.ModifierShift); err != nil {
			t.Fatal(err)
		}
		if field.Text() != draft || editor.Selection().Start == editor.Selection().End {
			t.Fatal("Shift+Up did not extend the selection")
		}
		field.Select(0, 0)
		editor.SetMarkedText("候选", text.Range{})
		if state.composerHistoryKey(gfx.KeyEvent{Key: gfx.KeyUp, Target: hitComposeInput.At(int(s.ID))}).Handled || !editor.CompositionActive() {
			t.Fatal("history took an IME arrow")
		}
		editor.CancelComposition()
	}
}

func TestCommandComposerHistoryAfterEcho(t *testing.T) {
	state, _, _, shell := liveSession(t)
	s := state.composerSession()
	state.history.on = true
	key := historyKey(s)
	state.history.ghost = map[string][]cmdhistory.Entry{key: nil}
	shell.say("tester@host:~$ ")
	state.Wake()
	state.loadCommandDraft(s, "echo ok")
	state.submitComposer(s)
	shell.say("echo ")
	state.Wake()
	if got := state.commandGhostEntries(s); len(got) != 0 {
		t.Fatalf("early record: %v", got)
	}
	shell.say("ok\r\nok\r\ntester@host:~$ ")
	state.Wake()
	if got := state.commandGhostEntries(s); len(got) != 1 || got[0].Command != "echo ok" {
		t.Fatalf("missing verified echo: %v", got)
	}
	shell.refuse = true
	state.loadCommandDraft(s, "date")
	state.submitComposer(s)
	shell.say("date\r\ntester@host:~$ ")
	state.Wake()
	if got := state.commandGhostEntries(s); len(got) != 1 || s.term.draftField().Text() != "date" {
		t.Fatalf("refused send: %v, draft %q", got, s.term.draftField().Text())
	}
}
