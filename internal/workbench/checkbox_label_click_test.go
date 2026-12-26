package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/store"
	"motty/internal/aiproviderimport"
	"motty/internal/autofill"
)

func openWorkbenchHeadless(t *testing.T, state *State) *headless.Session {
	t.Helper()
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		TextInput: windowTextInput(state), Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(view.Close)
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	return view
}

// windowTextInput resolves the editor of a focused hit as the real window does
// (cmd/motty's resolveInput): the page owns a ui.TextField's editor, and the
// workbench's custom-painted fields name theirs here. Without it a headless
// window gives those fields no native editing, so a runtime press on one has no
// editor to place the caret or the selection in.
func windowTextInput(state *State) func(app.TextInputContext) *app.TextInput {
	return func(context app.TextInputContext) *app.TextInput {
		if context.Terminal {
			return state.TerminalInput(context)
		}
		for _, resolve := range []func(app.TextInputContext) *app.TextInput{
			state.SFTPInput, state.SFTPTabInput, state.DocumentTabInput, state.RemoteToolsInput,
			state.TerminalFindInput, state.TerminalWordInput, state.AIPanelInput, state.NotesInput,
		} {
			if input := resolve(context); input != nil {
				return input
			}
		}
		editor := state.EditorFor(context.ID)
		if editor == nil {
			return nil
		}
		return &app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
	}
}

func findPaintedText(t *testing.T, view *headless.Session, want string) gfx.Rect {
	t.Helper()
	snapshot := view.Snapshot()
	for _, item := range snapshot.Texts {
		if item.Value == want {
			return item.Bounds
		}
	}
	t.Fatalf("painted text %q not found on screen", want)
	return gfx.Rect{}
}

func clickRectCenter(t *testing.T, view *headless.Session, r gfx.Rect) {
	t.Helper()
	if err := view.Click(r.X+r.Width/2, r.Y+r.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}

func TestPasswordDialogSaveBoxLabelClickTogglesSave(t *testing.T) {
	w, options := newWorld(t)
	options.Keystore = &memKeys{}
	state := newTestState(t, options)
	fake := connect(t, state, w)
	askForPassword(state, fake, 1)
	if state.modal != modalPassword || !state.secrets.canSave {
		t.Fatalf("modal=%v canSave=%v, want password modal with save option", state.modal, state.secrets.canSave)
	}

	view := openWorkbenchHeadless(t, state)
	labelRect := findPaintedText(t, view, state.messages.PasswordSave)
	if state.secrets.save {
		t.Fatal("save checkbox started checked, want unchecked")
	}

	clickRectCenter(t, view, labelRect)
	if !state.secrets.save {
		t.Fatalf("clicking %q label did not check the save box", state.messages.PasswordSave)
	}

	clickRectCenter(t, view, labelRect)
	if state.secrets.save {
		t.Fatalf("clicking %q label a second time did not uncheck the save box", state.messages.PasswordSave)
	}
}

func TestAIImportCandidateRowLabelClickTogglesSelection(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.activeSection = sectionSettings
	state.ai.cfg.dialog = aiDialogImport
	state.aiImportShowPreview([]aiproviderimport.Candidate{
		{
			Name:    "OpenAI Primary",
			Kind:    store.KindOpenAI,
			BaseURL: "https://api.openai.com/v1",
			Key:     "sk-test-key",
			Models:  []string{"gpt-4o"},
		},
	})
	if !state.ai.cfg.importSelected[0] {
		t.Fatal("importable candidate did not start selected")
	}

	view := openWorkbenchHeadless(t, state)
	nameRect := findPaintedText(t, view, "OpenAI Primary")

	clickRectCenter(t, view, nameRect)
	if state.ai.cfg.importSelected[0] {
		t.Fatal("clicking candidate name did not uncheck the candidate")
	}

	clickRectCenter(t, view, nameRect)
	if !state.ai.cfg.importSelected[0] {
		t.Fatal("clicking candidate name a second time did not re-check the candidate")
	}
}

func TestNotesHostPickerCardLabelClickTogglesHost(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.activeSection = sectionNotes
	state.addNote(&state.notes)
	n := state.noteContent()

	view := openWorkbenchHeadless(t, state)
	var openRect gfx.Rect
	foundOpen := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitNoteHostsOpen {
			openRect, foundOpen = hit.Bounds, true
			break
		}
	}
	if !foundOpen {
		t.Fatal("linked hosts picker button not found")
	}
	clickRectCenter(t, view, openRect)

	cardLabel := noteHostLabel(noteHostFor(state.hosts[0]))
	cardRect := findPaintedText(t, view, cardLabel)
	hostKey := state.hosts[0].CatalogID

	if noteHasHost(noteWords(n.tags.String()), hostKey) {
		t.Fatal("host started selected in notes picker")
	}

	clickRectCenter(t, view, cardRect)
	if !noteHasHost(noteWords(n.tags.String()), hostKey) {
		t.Fatalf("clicking host card label %q did not select host %q", cardLabel, hostKey)
	}

	clickRectCenter(t, view, cardRect)
	if noteHasHost(noteWords(n.tags.String()), hostKey) {
		t.Fatalf("clicking host card label %q a second time did not unselect host %q", cardLabel, hostKey)
	}
}

func TestRuleManagerLabelClicksToggleSelectionWithoutAffectingRowControls(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.autofillRules.rules = []*autofill.Rule{
		{ID: "r1", Name: "Auto Confirm", Pattern: "continue?", Send: autofill.SendText, Enabled: true},
		{ID: "r2", Name: "Auto Yes", Pattern: "[y/N]", Send: autofill.SendText, Enabled: true},
	}
	state.openRuleManager(ruleDeleteAutofill)

	view := openWorkbenchHeadless(t, state)

	// Clicking a rule's name toggles its selection without toggling its switch.
	nameRect := findPaintedText(t, view, "Auto Confirm")
	clickRectCenter(t, view, nameRect)
	if !state.ruleManager.selected[0] {
		t.Fatal("clicking rule name did not select the rule")
	}
	if !state.autofillRules.rules[0].Enabled {
		t.Fatal("clicking rule name unexpectedly toggled the rule's switch")
	}

	// Clicking the header count text toggles select-all.
	countText := fmt.Sprintf(state.messages.RuleManagement.CountFmt, len(state.autofillRules.rules))
	countRect := findPaintedText(t, view, countText)
	clickRectCenter(t, view, countRect)
	if len(state.ruleManager.selected) != 2 {
		t.Fatalf("after clicking %q, selected count = %d, want 2", countText, len(state.ruleManager.selected))
	}
	clickRectCenter(t, view, countRect)
	if len(state.ruleManager.selected) != 0 {
		t.Fatalf("after clicking %q a second time, selected count = %d, want 0", countText, len(state.ruleManager.selected))
	}

	// Clicking the row's switch still toggles Enabled without selecting the row.
	var switchRect gfx.Rect
	foundSwitch := false
	for _, hit := range view.Snapshot().Hits {
		if hit.ID == hitAutofillToggleList.At(0) {
			switchRect, foundSwitch = hit.Bounds, true
			break
		}
	}
	if !foundSwitch {
		t.Fatal("rule switch hit not found")
	}
	clickRectCenter(t, view, switchRect)
	if state.autofillRules.rules[0].Enabled {
		t.Fatal("clicking rule switch did not disable the rule")
	}
	if state.ruleManager.selected[0] {
		t.Fatal("clicking rule switch unexpectedly selected the rule")
	}
}
