package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
)

func TestSnippetShortcutReachesTerminalWithShiftedPunctuation(t *testing.T) {
	for _, chord := range []keymap.Chord{
		{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: '-'},
		{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: '`'},
		{Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: '/'},
	} {
		if !snippetShortcutReachesTerminal(chord) {
			t.Fatalf("chord %+v was not seen as reaching the terminal", chord)
		}
	}
}

// Committing an input-method composition whose text matches the preedit must
// still reach the snippet name; otherwise the sidebar keeps the old name.
func TestSnippetInlineNameAppliesCompositionCommitOfMatchingText(t *testing.T) {
	_, options := newWorld(t)
	seedSnippets(t, options, snippet{Name: "唤醒电脑", Command: "echo hi"})
	state := newTestState(t, options)
	state.activeSection = sectionSnippets
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	var field gfx.Hit
	found := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitSnippetInlineName {
			field, found = hit, true
			break
		}
	}
	if !found {
		t.Fatal("the snippet name field is not on screen")
	}
	if err := view.Click(field.Bounds.X+field.Bounds.Width/2, field.Bounds.Y+field.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Driver().SelectText(2, 2); err != nil {
		t.Fatal(err)
	}
	if err := view.Compose("HOME"); err != nil {
		t.Fatal(err)
	}
	if got := state.snippets.list[0].Name; got != "唤醒电脑" {
		t.Fatalf("preedit changed the snippet name to %q", got)
	}
	if err := view.Compose(""); err != nil {
		t.Fatal(err)
	}
	if got := state.snippets.list[0].Name; got != "唤醒HOME电脑" {
		t.Fatalf("snippet name after the composition committed = %q, editor %q", got, state.snippets.inline.name.String())
	}
}
