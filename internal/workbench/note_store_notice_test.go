//go:build !js

package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/text"
	"motty/internal/configstore"
	"motty/internal/i18n"
)

func noteNoticeFixture(t *testing.T) (*State, *app.Driver) {
	t.Helper()
	state := newTestState(t, freshOptions(t))
	state.Click(hitNotes)
	state.Click(hitNoteAdd)
	if state.notes.selected == "" || len(state.notes.list) != 1 {
		t.Fatal("fixture did not create an actual note")
	}
	if err := state.saveWithResult(); err != nil {
		t.Fatalf("initial fixture save: %v", err)
	}
	return state, modalEventDriverSize(t, state, 1400, 900)
}

// Fail saves through a closed handle without losing the live database.
func noteNoticeRefusal(t *testing.T, state *State) *configstore.Store {
	t.Helper()
	good := state.store()
	bad, err := configstore.Open(state.options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err = bad.Close(); err != nil {
		t.Fatal(err)
	}
	state.persisted.store = bad
	t.Cleanup(func() { state.persisted.store = good })
	return good
}

func paintedNoteText(t *testing.T, driver *app.Driver) string {
	t.Helper()
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, text := range driver.Snapshot().Texts {
		out.WriteString(text.Value)
		out.WriteByte('\n')
	}
	return out.String()
}

func TestNoteSaveNoticeLanguageRecovery(t *testing.T) {
	for _, target := range []i18n.Language{i18n.English, i18n.Chinese} {
		t.Run(target.String(), func(t *testing.T) {
			state, driver := noteNoticeFixture(t)
			good := noteNoticeRefusal(t, state)
			state.notes.body.Insert("synthetic unsaved note body")
			err := state.saveWithResult()
			if err == nil {
				t.Fatal("controlled refusal not reached")
			}
			originalNotice := state.noteSaveFailure()
			detail := err.Error()
			before := paintedNoteText(t, driver)
			if !state.hasUnsavedNotes() || detail == "" || !strings.Contains(before, originalNotice) || !strings.Contains(before, "Cause: ") || !strings.Contains(before, detail) {
				t.Fatalf("first refusal not visibly established: detail=%q unsaved=%v", detail, state.hasUnsavedNotes())
			}
			if target != i18n.English {
				state.Click(hitSettings)
				clickSettingsChoice(t, state, state.settingsLanguageLabel(target))
				if state.language != target {
					t.Fatalf("settings language click failed: %v", state.language)
				}
				state.Click(hitNotes)
				if state.activeSection != sectionNotes || !state.hasUnsavedNotes() {
					t.Fatal("note view or pending edit lost on switching")
				}
				after := paintedNoteText(t, driver)
				if strings.Contains(after, originalNotice) || !strings.Contains(after, state.noteSaveFailure()) || !strings.Contains(after, "原因："+detail) {
					t.Errorf("notice did not follow language while preserving storage cause")
				}
				if _, err := state.backupDocument(); err == nil || err.Error() != state.noteSaveFailure() {
					t.Errorf("backup did not report the localized save error: %v", err)
				}
			}
			state.persisted.store = good
			if err := state.saveWithResult(); err != nil {
				t.Fatalf("recovery write failed: %v", err)
			}
			if state.hasUnsavedNotes() {
				t.Fatal("recovery did not clear pending edit")
			}
			saved, _, err := loadState(state.options.StatePath)
			if err != nil || len(saved.Notes) != 1 || saved.Notes[0].Body != "synthetic unsaved note body" {
				t.Fatalf("saved body not recovered: err=%v notes=%d", err, len(saved.Notes))
			}
			after := paintedNoteText(t, driver)
			if strings.Contains(after, originalNotice) || strings.Contains(after, state.noteSaveFailure()) || strings.Contains(after, detail) || state.notes.saveDetail != "" {
				t.Error("successful save retained a storage refusal notice")
			}
		})
	}
}

func TestNoteSaveNoticeNoWriteIsNotRefusalOrRecovery(t *testing.T) {
	state, driver := noteNoticeFixture(t)
	state.pauseSave++
	state.notes.body.Insert("paused edit")
	if err := state.saveWithResult(); err == nil {
		t.Fatal("paused save unexpectedly reached store")
	}
	if state.notes.saveDetail != "" || strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		state.pauseSave--
		t.Fatal("pause invented storage refusal")
	}
	state.pauseSave--
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	state.notes.body.SetMarkedText("composing", text.Range{})
	if _, ok := state.notes.body.Composition(); !ok {
		t.Fatal("IME fixture not composing")
	}
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || len(saved.Notes) != 1 || saved.Notes[0].Body != "paused edit" {
		t.Fatalf("unfinished composition changed the saved body: %v", err)
	}
	if state.notes.saveDetail != "" || strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		t.Fatal("unflushed IME invented storage refusal")
	}
	state.notes.body.CancelComposition()
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	good := noteNoticeRefusal(t, state)
	state.notes.body.Insert("refused edit")
	if err := state.saveWithResult(); err == nil || state.notes.saveDetail == "" {
		t.Fatal("real refusal not reached")
	}
	detail := state.notes.saveDetail
	state.persisted.store = nil
	if err := state.saveWithResult(); err == nil || state.notes.saveDetail != detail {
		t.Error("missing store lost the original cause")
	}
	state.persisted.store = good
	state.pauseSave++
	err = state.saveWithResult()
	state.pauseSave--
	if err == nil || state.notes.saveDetail != detail || !strings.Contains(paintedNoteText(t, driver), detail) {
		t.Error("paused retry lost the original cause")
	}
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	if state.notes.saveDetail != "" || strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		t.Error("successful write did not remove prior refusal")
	}
}

func TestNoteSaveNoticeRetryWhileComposing(t *testing.T) {
	state, driver := noteNoticeFixture(t)
	good := noteNoticeRefusal(t, state)
	state.notes.body.Insert("retry")
	if err := state.saveWithResult(); err == nil || state.notes.saveDetail == "" {
		t.Fatal("missing initial refusal")
	}
	state.notes.body.SetMarkedText("unfinished", text.Range{})
	state.persisted.store = good
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || len(saved.Notes) != 1 || saved.Notes[0].Body != "retry" || !state.hasUnsavedNotes() {
		t.Fatalf("expected the refused text, but not the composition, in the store: %v", err)
	}
	state.notes.body.CancelComposition()
	if state.hasUnsavedNotes() || strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		t.Error("cancelling the composition left a warning on a saved note")
	}
}

func TestNoteSaveNoticeSidebarFolderRename(t *testing.T) {
	state, _ := noteNoticeFixture(t)
	n := &state.noteSidebarState().content
	n.selected = state.notes.selected
	n.noteDraft = state.noteBuffer(n.selected)
	state.beginNoteInline(n, "", true, true)
	n.view.inline.Insert("first")
	if !state.commitNoteInline(n) || state.hasUnsavedNotes() {
		t.Fatal("could not create folder")
	}
	good := noteNoticeRefusal(t, state)
	state.beginNoteInline(n, n.folder, true, false)
	n.view.inline.Insert("renamed")
	if !state.commitNoteInline(n) || !state.hasUnsavedNotes() {
		t.Fatal("expected pending folder change")
	}
	if message, _ := state.noteNotice(n); message != state.noteSaveFailure() {
		t.Errorf("sidebar did not report the refused rename: %q", message)
	}
	state.persisted.store = good
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	if message, _ := state.noteNotice(n); message != "" {
		t.Errorf("sidebar still reports %q after recovery", message)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || len(saved.NoteFolders) != 1 || saved.NoteFolders[0].Name != "renamed" {
		t.Fatalf("folder rename not persisted: %v", err)
	}
}

func TestNoteSaveNoticeRecoveryWithAnotherDraft(t *testing.T) {
	state, driver := noteNoticeFixture(t)
	other := state.notes.noteDraft
	state.Click(hitNoteAdd)
	id := state.notes.selected
	good := noteNoticeRefusal(t, state)
	state.notes.body.Insert("retry this note")
	if err := state.saveWithResult(); err == nil || state.notes.saveDetail == "" {
		t.Fatal("missing initial refusal")
	}
	other.body.SetMarkedText("unfinished", text.Range{})
	state.persisted.store = good
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || len(saved.Notes) != 2 || !state.hasUnsavedNotes() {
		t.Fatalf("expected two records and one pending edit: %v", err)
	}
	for _, n := range saved.Notes {
		if n.ID == id && n.Body != "retry this note" || n.ID != id && n.Body != "" {
			t.Fatalf("unexpected saved body %q", n.Body)
		}
	}
	if strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		t.Error("another draft kept a warning on the saved note")
	}
	other.body.CancelComposition()
}

func TestNoteSaveNoticeRevertedPin(t *testing.T) {
	state, driver := noteNoticeFixture(t)
	noteNoticeRefusal(t, state)
	state.Click(hitNotePin)
	if !state.hasUnsavedNotes() || state.notes.saveDetail == "" {
		t.Fatal("missing refusal after pinning")
	}
	state.chooseLanguage(i18n.Chinese)
	state.Click(hitNotePin)
	if err := state.saveWithResult(); err == nil || state.hasUnsavedNotes() {
		t.Fatal("expected only the language change to remain unsaved")
	}
	if state.notes.saveDetail != "" || strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		t.Error("unrelated save failure kept the warning after unpinning")
	}
}

func TestNoteSaveNoticePreservesUnrelatedErrors(t *testing.T) {
	state, driver := noteNoticeFixture(t)
	good := noteNoticeRefusal(t, state)
	state.notes.body.Insert("refused edit")
	if err := state.saveWithResult(); err == nil || state.notes.saveDetail == "" {
		t.Fatal("real refusal not reached")
	}
	const viewError = "synthetic unrelated view error"
	const draftError = "synthetic unrelated draft validation"
	state.notes.error = viewError
	if got := paintedNoteText(t, driver); !strings.Contains(got, state.noteSaveFailure()) || !strings.Contains(got, state.notes.saveDetail) {
		t.Error("view status hid the save refusal or its cause")
	}
	state.notes.problem = draftError
	// Backup has already validated the draft. Neither earlier message
	// explains why the snapshot could not be written.
	if _, err := state.backupDocument(); err == nil || err.Error() != state.noteSaveFailure() {
		t.Errorf("backup should report the save refusal, got %v", err)
	}
	if err := state.saveWithResult(); err == nil {
		t.Fatal("controlled refusal not reached on retry")
	}
	if state.notes.error != viewError || state.notes.problem != draftError || !strings.Contains(paintedNoteText(t, driver), draftError) {
		t.Fatal("storage failure overwrote or displaced unrelated error")
	}
	state.persisted.store = good
	if err := state.saveWithResult(); err != nil {
		t.Fatal(err)
	}
	if state.notes.error != viewError || state.notes.problem != draftError || !strings.Contains(paintedNoteText(t, driver), draftError) {
		t.Fatal("recovery removed or displaced unrelated error")
	}
	if state.notes.saveDetail != "" || strings.Contains(paintedNoteText(t, driver), state.noteSaveFailure()) {
		t.Error("recovery retained storage failure detail beside unrelated error")
	}
	state.notes.problem = ""
	if !strings.Contains(paintedNoteText(t, driver), viewError) {
		t.Error("unrelated view error no longer available")
	}
}
