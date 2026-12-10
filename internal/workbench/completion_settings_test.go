package workbench

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/configstore"
	"motty/internal/i18n"
)

func TestInlineSettingDisablesGhostButKeepsManualCompletion(t *testing.T) {
	w := newCompletionWorld(t)
	seedGhost(w, "git status")
	w.type_("git statu")
	if _, ok := w.state.commandGhost(w.session); !ok {
		t.Fatal("the history did not offer a suggestion before disabling inline suggestions")
	}
	var saved savedState
	if err := json.Unmarshal([]byte(`{"command_inline_suggest_off":true}`), &saved); err != nil {
		t.Fatal(err)
	}
	w.state.restoreShared(saved)
	if rest, ok := w.state.commandGhost(w.session); ok {
		t.Fatalf("inline suggestions are disabled but %q is still offered", rest)
	}
	w.state.openCompletions()
	if !w.state.completion.list.active || len(w.state.completion.list.candidates) == 0 {
		t.Fatal("disabling inline suggestions also disabled the manual completion list")
	}
	// Off stops the automatic menu and the ghost, not the shortcut.
	w.state.setCompletionMode(completionOff)
	if w.state.completion.list.active {
		t.Fatal("turning command completion off left the list open")
	}
	w.state.openCompletions()
	if !w.state.completion.list.active || len(w.state.completion.list.candidates) == 0 {
		t.Fatal("the shortcut no longer opens the list under Off")
	}
}

func TestAutomaticCompletionEnablesShellIntegrationWithoutFileSync(t *testing.T) {
	for _, mode := range []completionMode{completionList, completionInline} {
		t.Run(mode.persistName(), func(t *testing.T) {
			state, session, fake, _ := openTestSFTP(t)
			state.sftpFollowOff, state.sftpTerminalFollow = true, false
			state.tabTitleMode = tabTitleConnection
			state.history.on = false
			state.setCompletionMode(mode)
			session.term.shell.Close()
			session.term.shell = nil
			state.openShell(session)
			fake.mu.Lock()
			config := fake.configs[len(fake.configs)-1]
			fake.mu.Unlock()
			if !config.IntegrateShell || config.IntegrationToken == "" {
				t.Fatal("automatic completion has no prompt reports when file sync is off")
			}
		})
	}
}

func TestAutomaticOptionCompletionWorksWithoutHistoryOrFileSync(t *testing.T) {
	w := newCompletionWorld(t)
	w.state.sftpFollowOff, w.state.sftpTerminalFollow = true, false
	w.state.tabTitleMode = tabTitleConnection
	w.state.history.on = false
	w.state.setCompletionMode(completionList)
	for _, input := range []string{"g", "r", "e", "p", " ", "-"} {
		w.type_(input)
	}
	waitCompletionList(t, w)
	for _, want := range []string{"-A", "-i", "-n"} {
		found := false
		for _, candidate := range w.state.completion.list.candidates {
			if candidate.Text == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("grep - lacks %q in %v", want, listTexts(w))
		}
	}
}

func TestCompletionControlsAndKeysHaveSeparateSettingsHomes(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		t.Run(language.String(), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(language)
			state.Click(hitSettings)
			state.selectSettingsCategory(settingsTerminal)
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 2400})
			for _, mode := range settingsCompletionChoices {
				label := state.settingsCompletionLabel(mode)
				hit, ok := settingsChoiceInRow(&canvas, state.messages.History.SuggestRow, label)
				if !ok || !canvasHasText(&canvas, label) {
					t.Fatalf("completion mode %q is not offered", label)
				}
				if want := label == state.settingsCompletionLabel(completionList); hit.Selected != want {
					t.Errorf("mode %q selected=%v, want %v by default", label, hit.Selected, want)
				}
			}
			state.selectSettingsCategory(settingsShortcuts)
			state.Click(hitSettingsAdvancedGroup.At(int(settingsAdvShortcuts)))
			canvas.Reset()
			// The page draws the rows in view only, and the completion keys come
			// last, after every configurable shortcut: the window holds them all.
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 4000})
			if _, ok := hitByID(&canvas, hitShortcutRowList.At(int(shortcutCompletion-1))); !ok {
				t.Fatal("the shortcut for opening completions is not visible")
			}
			if !canvasHasText(&canvas, state.messages.Completion.Open) {
				t.Fatal("the configurable shortcut does not explain that it opens completions")
			}
			for _, help := range state.completionKeys() {
				if !canvasHasText(&canvas, help.label) || !canvasHasText(&canvas, help.keys) {
					t.Errorf("keyboard shortcuts do not explain %q: %q", help.label, help.keys)
				}
				for _, hit := range canvas.Hits() {
					if hit.Label == help.label {
						t.Errorf("fixed completion behavior %q is presented as an interactive shortcut", help.label)
					}
				}
			}
		})
	}
}

func TestCompletionModeIsChosenAndPersistsInSettings(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	cases := []struct {
		mode                  completionMode
		suggestOff, inlineOff bool
	}{
		{completionList, false, true},
		{completionOff, true, true},
		{completionInline, false, false},
	}
	for _, c := range cases {
		clickSettingsChoiceInRow(t, state, state.messages.History.SuggestRow, state.settingsCompletionLabel(c.mode))
		if state.completionMode() != c.mode || state.history.suggestOff != c.suggestOff || state.history.inlineOff != c.inlineOff {
			t.Fatalf("mode after %v = %v (suggestOff=%v inlineOff=%v)", c.mode, state.completionMode(), state.history.suggestOff, state.history.inlineOff)
		}
		again := newTestState(t, options)
		if again.completionMode() != c.mode {
			t.Fatalf("mode %v did not survive a restart: %v", c.mode, again.completionMode())
		}
	}
}

func TestCompletionModeRoundTripsThroughTheSettingsFile(t *testing.T) {
	for _, mode := range settingsCompletionChoices {
		state := newTestState(t, testOptions(t))
		state.setCompletionMode(mode)
		saved := state.snapshot()
		if saved.CommandCompletionMode != mode.persistName() {
			t.Fatalf("mode %v saved as %q", mode, saved.CommandCompletionMode)
		}
		other := newTestState(t, testOptions(t))
		other.restoreShared(saved)
		if other.completionMode() != mode {
			t.Fatalf("mode %v read back as %v", mode, other.completionMode())
		}
	}
}

func TestEarlierCompletionPreferencesKeepTheirMeaning(t *testing.T) {
	for _, c := range []struct {
		record string
		want   completionMode
	}{
		// The old third mode had the list and inline text; the automatic list
		// is its successor. Inline-only is new and named explicitly.
		{`{}`, completionList},
		{`{"command_suggest_off":true}`, completionOff},
		{`{"command_inline_suggest_off":true}`, completionList},
		{`{"command_completion_mode":"inline"}`, completionInline},
		{`{"command_completion_mode":"list"}`, completionList},
	} {
		var saved savedState
		if err := json.Unmarshal([]byte(c.record), &saved); err != nil {
			t.Fatal(err)
		}
		state := newTestState(t, testOptions(t))
		state.restoreShared(saved)
		if state.completionMode() != c.want {
			t.Errorf("%s reads as mode %v, want %v", c.record, state.completionMode(), c.want)
		}
	}
}

func TestCompletionCatalogStaysUnloadedWhileCompletionIsOff(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setCompletionMode(completionOff)
	state.completion = completionUI{}
	state.Wake()
	if state.completion.catalogLoading || state.completion.catalog != nil {
		t.Fatal("the catalog was decoded although completion is off")
	}
	state.setCompletionMode(completionList)
	if !state.completion.catalogLoading {
		t.Fatal("turning completion on did not load the catalog")
	}
	state.closeCompletionWorkers()
}

func TestInlinePreferenceUsesAnIndependentSharedRecord(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.history.inlineOff = true
	entries, local, _, err := splitState(state.snapshot(), newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var record *configstore.Entry
	for index := range entries {
		if entry := &entries[index]; entry.Kind == kindSetting && entry.ID == "command_inline_suggest_off" {
			record = entry
		}
	}
	if record == nil {
		t.Fatal("the inline preference is not its own shared setting")
	}
	saved, _, err := joinState(entries, local)
	if err != nil || !saved.CommandInlineSuggestOff || saved.CommandSuggestOff {
		t.Fatalf("shared record round trip: inlineOff=%v completionOff=%v err=%v", saved.CommandInlineSuggestOff, saved.CommandSuggestOff, err)
	}
	var own map[string]json.RawMessage
	if err := json.Unmarshal(local, &own); err != nil {
		t.Fatal(err)
	}
	if _, ok := own[record.ID]; ok {
		t.Fatal("a shared inline preference was also written as device-local state")
	}
}

func TestCompletionKeyHelpIsSearchableInShortcuts(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, "Alt+→")
	if state.settings.count != 1 || state.settings.results[0].category != settingsShortcuts || state.settings.results[0].label != state.messages.Completion.KeysAcceptWord {
		t.Fatalf("word acceptance search results: %+v", state.settings.results[:state.settings.count])
	}
}

func canvasHasText(canvas *gfx.Canvas, value string) bool {
	for _, text := range canvas.Texts() {
		if text.Value == value {
			return true
		}
	}
	return false
}

func TestNewRemovesLegacyDownloadedCatalog(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "completion", "catalog.bin")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("stale snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	options := testOptions(t)
	options.StatePath = filepath.Join(dir, "state.json")
	newTestState(t, options)
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy catalog still present: %v", err)
	}
}
