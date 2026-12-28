package workbench

import (
	"encoding/json"
	"fmt"
	"strings"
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

func TestSnippetCommandScrollbar(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.snippets.list = []snippet{
		{Name: "Script", Command: "echo start\n" + strings.Repeat("echo line\n", 100) + "echo end"},
		{Name: "Clock", Command: "date"},
	}
	state.activeSection = sectionSnippets
	state.refreshSnippets()
	view := openWorkbenchHeadless(t, state)
	barID := view.Snapshot().Tree.Sub(hitSnippetInlineCommand.Scope(), hitSnippetInlineCommand.Name()).At(0)
	bar := paintedRect(t, view, barID)
	x, y := bar.X+bar.Width/2, bar.Y+bar.Height-6
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, bar.Y); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, bar.Y); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("echo start") || view.HasText("echo end") {
		t.Fatal("dragging the command thumb up did not reveal the first line")
	}
	if err := view.Scroll(gfx.ScrollEvent{X: x, Y: y, DeltaY: 3000}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("echo end") {
		t.Fatal("scrolling down did not reveal the last line")
	}
	clickRectCenter(t, view, paintedRect(t, view, state.snippetTreeRowIDForSnippet(1)))
	if _, ok := hitByIDSnapshot(view.Snapshot().Hits, barID); ok {
		t.Fatal("a single-line command kept the scrollbar")
	}
}

func TestSnippetCommandSwitchThroughDrawer(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.snippets.list = []snippet{
		{Name: "Script", Command: strings.Repeat("echo line\n", 100) + "echo end"},
		{Name: "Clock", Command: "date"},
	}
	state.activeSection = sectionSnippets
	state.refreshSnippets()
	view := openWorkbenchHeadless(t, state)
	if err := view.Resize(540, 900); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("echo end") {
		t.Fatal("long command not visible")
	}
	clickRectCenter(t, view, paintedRect(t, view, hitSnippetTreeToggle))
	clickRectCenter(t, view, paintedRect(t, view, state.snippetTreeRowIDForSnippet(1)))
	if state.snippets.treeDrawer || !view.HasText("date") || view.HasText("echo end") {
		t.Fatal("choosing Clock in the drawer did not replace the long command")
	}
}

func TestSnippetInlineGroupWheelStaysInPicker(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.snippets.list = []snippet{{Name: "Script", Command: strings.Repeat("echo line\n", 100) + "echo end"}}
	for i := range 24 {
		state.snippets.list = append(state.snippets.list, snippet{Name: fmt.Sprintf("cmd-%02d", i), Command: "date", Group: fmt.Sprintf("grp-%02d", i)})
	}
	state.activeSection = sectionSnippets
	state.refreshSnippets()
	view := openWorkbenchHeadless(t, state)
	clickRectCenter(t, view, paintedRect(t, view, hitSnippetInlineGroupTrigger))

	// The bottom of the list covers the command. A trackpad gesture at
	// the top of the list must not scroll that command behind it.
	row := paintedRect(t, view, hitSnippetInlineGroupChoices.At(5))
	wheel := gfx.ScrollEvent{X: row.X + row.Width/2, Y: row.Y + row.Height/2, DeltaY: -120, Precise: true}
	if err := view.Scroll(wheel); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !view.HasText("echo end") {
		t.Error("the command scrolled behind the group picker")
	}
	wheel.DeltaY, wheel.Precise = 1000, false
	if err := view.Scroll(wheel); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	clickRectCenter(t, view, paintedRect(t, view, hitSnippetInlineGroupChoices.At(23)))
	if got := state.snippets.list[0].Group; got != "grp-23" {
		t.Fatalf("selected group = %q, want grp-23", got)
	}
}

func TestSnippetBarHintIsPerCommand(t *testing.T) {
	state, _, _, shell := liveSession(t)
	command := strings.Repeat("echo line\n", 8) + "echo end"
	state.commands.shown = true
	state.snippets.list = []snippet{
		{Name: "Script", Command: command},
		{Name: "Clock", Command: "date"},
	}
	state.refreshSnippets()
	canvas, _ := paintedTexts(state)
	if got := canvasHint(canvas, hitCommandsTag.At(0)); got != commandChipPreview(command) {
		t.Fatalf("existing script preview = %q", got)
	}
	state.focusInlineSnippet(0)
	state.Click(hitSnippetInlineBarHint)
	state.setActiveSection(sectionTerminal)

	for _, placement := range commandsPlacementChoices {
		state.commands.placement = placement
		canvas, _ := paintedTexts(state)
		hit, ok := hitByID(canvas, hitCommandsTag.At(0))
		if !ok || hit.Label != "Script" || hit.Hint != "" {
			t.Fatalf("placement %d: script button = %+v, found %v", placement, hit, ok)
		}
		if got := canvasHint(canvas, hitCommandsTag.At(1)); got != "date" {
			t.Fatalf("placement %d: other button hint = %q", placement, got)
		}
	}
	state.Click(hitCommandsTag.At(0))
	if got := shell.typed(); got != strings.ReplaceAll(command, "\n", "\r") {
		t.Fatalf("sent %q instead of the complete script", got)
	}

	reopened := newTestState(t, state.options)
	reopened.focusInlineSnippet(0)
	if !reopened.snippets.inline.loadedSnap.NoBarHint {
		t.Fatal("reopening lost the hidden preview")
	}
	reopened.Click(hitSnippetInlineBarHint)
	if reopened.snippets.list[0].NoBarHint {
		t.Fatal("could not re-enable the preview")
	}
}

func TestSnippetBarHintInNewDraft(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.startInlineSnippetDraft("")
	inline := &state.snippets.inline
	if !inline.loadedSnap.NoBarHint {
		t.Fatal("new commands should start without a hover preview")
	}
	state.Click(hitSnippetInlineBarHint)
	inline.name.Insert("Clock")
	inline.command.Insert("date")
	state.applyInlineSnippetEdits()
	state.flushInlineSnippetSave()
	if list := newTestState(t, options).snippets.list; len(list) != 1 || list[0].NoBarHint {
		t.Fatalf("preview selected before the first save was lost: %+v", list)
	}
}

func TestSnippetBarHintRejectsOversizedRecord(t *testing.T) {
	// Fill the editor's entire record budget with a command that still fits
	// while the default preview flag is omitted.
	entry := snippet{Name: "x"}
	data, err := json.Marshal(entry.saved(0))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := json.Marshal(recordPayload{Ord: 1 << 62, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	entry.Command = strings.Repeat("a", maxSnippetCommand-len(envelope))
	if !snippetRecordFits(entry, 0) {
		t.Fatal("original command must fit before hiding its preview")
	}

	_, options := newWorld(t)
	t.Run("toggle", func(t *testing.T) {
		state := newTestState(t, options)
		state.snippets.list = []snippet{entry}
		state.refreshSnippets()
		if err := state.saveWithResult(); err != nil {
			t.Fatal(err)
		}
		state.focusInlineSnippet(0)
		state.Click(hitSnippetInlineBarHint)
		if state.snippets.list[0].NoBarHint || state.snippets.inline.loadedSnap.NoBarHint {
			t.Errorf("rejected change hid the preview: %s", state.status)
		}
		if got := state.snippets.inline.error; got != state.messages.Tools.SnippetErrorTooLong {
			t.Errorf("expected command length error, got %q", got)
		}
		state.commands.shown = true
		if err := state.saveWithResult(); err != nil {
			t.Errorf("rejected change blocked a later save: %v", err)
		}
	})

	reopened := newTestState(t, options)
	if list := reopened.snippets.list; len(list) != 1 || !snippetsSameContent(list[0], entry) {
		t.Error("original command or preview changed on disk")
	}
	if !reopened.commands.shown {
		t.Error("later setting was lost on reopen")
	}
}
