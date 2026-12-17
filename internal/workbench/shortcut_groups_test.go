package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func TestShortcutGroupsHoldEveryActionOnce(t *testing.T) {
	seen := map[shortcutAction]int{}
	for _, group := range shortcutGroups {
		for _, action := range group.actions {
			seen[action]++
		}
	}
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		if seen[action] != 1 {
			t.Errorf("action %d is in %d groups", action, seen[action])
		}
	}
}

func TestShortcutFilterNarrowsThePage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsShortcuts)
	paint := func() *gfx.Canvas {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 5000})
		return &canvas
	}
	rows := func(canvas *gfx.Canvas) int {
		n := 0
		for _, hit := range canvas.Hits() {
			if _, ok := hit.ID.In(hitShortcutRowList); ok {
				n++
			}
		}
		return n
	}
	if got := rows(paint()); got != int(shortcutActionCount-1) {
		t.Fatalf("the page lists %d actions, want %d", got, shortcutActionCount-1)
	}
	// By name: only the actions with the word.
	typeFilter(state, "tab")
	canvas := paint()
	if got := rows(canvas); got == 0 || got >= int(shortcutActionCount-1) {
		t.Fatalf("filtering by a name kept %d rows", got)
	}
	if _, ok := hitByID(canvas, hitShortcutRowList.At(int(shortcutNewTab-1))); !ok {
		t.Fatal("filtering by tab hid New tab")
	}
	if _, ok := hitByID(canvas, hitShortcutRowList.At(int(shortcutCopy-1))); ok {
		t.Fatal("filtering by tab kept Copy")
	}
	// By keys: the chord of the command palette, whatever its spacing.
	typeFilter(state, state.shortcuts.labels[shortcutCommandPalette])
	if _, ok := hitByID(paint(), hitShortcutRowList.At(int(shortcutCommandPalette-1))); !ok {
		t.Fatalf("filtering by %q hid the command palette", state.shortcuts.labels[shortcutCommandPalette])
	}
	// Nothing matches: the page says so.
	typeFilter(state, "zzzz-no-such-action")
	canvas = paint()
	if rows(canvas) != 0 {
		t.Fatal("a filter that matches nothing kept rows")
	}
	found := false
	for _, text := range canvas.Texts() {
		found = found || text.Value == state.messages.ShortcutsFilterNone
	}
	if !found {
		t.Fatal("no word that nothing matches")
	}
}

// typeFilter replaces what the page's filter holds, as typing does.
func typeFilter(state *State, value string) {
	state.clearShortcutFilter()
	typeInto(state, hitShortcutFilter, value)
}

func TestShortcutFilterEdges(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsShortcuts)
	// Spaces of any kind and case do not matter, in the name or the keys.
	for _, filter := range []string{"newtab", "NEW  TAB", "new tab"} {
		if !state.shortcutMatches(shortcutNewTab, squeeze(filter)) {
			t.Errorf("%q does not find New tab", filter)
		}
	}
	chord := state.shortcuts.labels[shortcutCommandPalette]
	if !state.shortcutMatches(shortcutCommandPalette, squeeze(chord)) {
		t.Errorf("%q does not find the command palette", chord)
	}
	// An action with no chord is not found by the dash that stands for none.
	state.shortcuts.chords.Unbind(shortcutCopy)
	state.shortcuts.refreshLabels()
	if state.shortcutMatches(shortcutCopy, squeeze(state.shortcuts.labels[shortcutCopy])) {
		t.Error("an unbound action matched its empty chord")
	}
	// Escape in the field empties it; a settings search result does too.
	typeFilter(state, "tab")
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if result := windowKeyRoutes(state, gfx.KeyEvent{Target: hitShortcutFilter, Key: gfx.KeyEscape}); !result.Handled || state.shortcutFilter.RuneCount() != 0 {
		t.Fatalf("Escape left %q", state.shortcutFilter.String())
	}
	typeFilter(state, "tab")
	state.settings.results[0] = settingsEntry{category: settingsShortcuts, anchor: state.shortcutActionLabel(shortcutCopy)}
	state.settings.count = 1
	state.previewSettingsResult(0)
	if state.shortcutFilter.RuneCount() != 0 {
		t.Fatal("a search result left the filter hiding its row")
	}
}
