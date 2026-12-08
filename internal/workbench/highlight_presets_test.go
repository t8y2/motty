//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/text"
	"motty/internal/highlight"
)

// presetIndex is where the preset with id stands in the list, or -1.
func presetIndex(state *State, id string) int {
	for index, rule := range state.highlighting.rules {
		if rule.Preset == id {
			return index
		}
	}
	return -1
}

// marks is the colors the compiled rules give line.
func marks(state *State, line string) []highlight.Color {
	out := make([]highlight.Color, len(line))
	state.highlights.Mark([]byte(line), out)
	return out
}

// A preset is turned off and on where it stands, and the choice survives a
// restart; the other presets keep coloring.
func TestAPresetIsTurnedOffInTheListAndStaysOff(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	index := presetIndex(state, "error")
	if index < 0 {
		t.Fatal("the list holds no error preset")
	}
	if marks(state, "error")[0] != highlight.Red {
		t.Fatal("the error preset does not color errors by default")
	}
	state.Click(hitSettingsHighlightManage)
	state.Click(hitRuleManagerToggle.At(index))
	if marks(state, "error")[0] != highlight.None || marks(state, "warning")[0] != highlight.Yellow {
		t.Fatal("turning the error preset off did not stop it alone")
	}
	restarted := newTestState(t, options)
	if at := presetIndex(restarted, "error"); at != index || !restarted.highlighting.rules[at].Off {
		t.Fatalf("the preset came back at %d, off=%v", at, at >= 0 && restarted.highlighting.rules[at].Off)
	}
	if marks(restarted, "error")[0] != highlight.None {
		t.Fatal("the restarted window colors errors again")
	}
}

// A preset's pattern, name and color are the user's to change, and Restore
// default puts back what it ships with, which is saved as no pattern at all so
// a later version's better pattern reaches it.
func TestAnEditedPresetIsKeptAndRestoresItsDefault(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	index := presetIndex(state, "warning")
	state.Click(hitSettingsHighlightManage)
	state.Click(hitRuleManagerEdit.At(index))
	if state.modal != modalHighlightRule {
		t.Fatalf("modal = %d", state.modal)
	}
	if preset, shipped := state.highlightFormShipped(); !preset || !shipped {
		t.Fatal("an untouched preset is not shown as its default")
	}
	state.highlighting.pattern = text.Editor{}
	state.highlighting.pattern.Insert(`\bWARN\b`)
	state.highlighting.name.Insert("Alerts")
	state.highlighting.color = highlight.Magenta
	state.Click(hitHighlightSubmit)
	rule := state.highlighting.rules[index]
	if rule.Preset != "warning" || rule.Name != "Alerts" || rule.Pattern != `\bWARN\b` || rule.Color != highlight.Magenta {
		t.Fatalf("edited preset = %+v", rule)
	}
	if got := marks(state, "WARN deprecated"); got[0] != highlight.Magenta || got[5] != highlight.None {
		t.Fatalf("the edited preset marks %v", got)
	}
	restarted := newTestState(t, options)
	if again := restarted.highlighting.rules[index]; again != rule {
		t.Fatalf("restored %+v, want %+v", again, rule)
	}

	state.Click(hitRuleManagerEdit.At(index))
	if _, shipped := state.highlightFormShipped(); shipped {
		t.Fatal("an edited preset is shown as its default")
	}
	state.Click(hitHighlightReset)
	state.Click(hitHighlightSubmit)
	preset, _ := highlight.PresetByID("warning")
	if got := state.highlighting.rules[index]; got != presetHighlightRule(preset) {
		t.Fatalf("restore default kept %+v", got)
	}
	for _, entry := range state.savedHighlightRules() {
		if entry.Preset == "warning" && entry.Pattern != "" {
			t.Fatalf("a preset at its default is saved with pattern %q", entry.Pattern)
		}
	}
}

// A preset is never deleted: it cannot be chosen for deleting, nor by Select
// all, which chooses the user's rules.
func TestAPresetCannotBeChosenForDeleting(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.addCustomHighlight(highlightRule{Pattern: "mine", Color: highlight.Blue})
	state.Click(hitSettingsHighlightManage)
	state.Click(hitRuleManagerSelect.At(presetIndex(state, "error")))
	if len(state.ruleManager.selected) != 0 {
		t.Fatal("a preset was chosen for deleting")
	}
	state.Click(hitRuleManagerAll)
	state.Click(hitRuleManagerDelete)
	state.Click(hitRuleDeleteConfirm)
	if len(customHighlights(state)) != 0 || len(state.highlighting.rules) != len(highlight.Presets()) {
		t.Fatalf("after deleting all: %+v", state.highlighting.rules)
	}
}

// A file written before the presets were listed held the user's rules, which
// colored text before the shipped ones, and one switch for all the presets.
func TestAStateFileFromBeforeThePresetsKeepsItsMeaning(t *testing.T) {
	_, options := newWorld(t)
	saved := savedState{
		Hosts:            sampleHosts,
		HighlightBuiltin: "off",
		Highlights:       []savedHighlight{{Pattern: "deploy", Color: "blue"}, {Pattern: "error", Color: "cyan"}},
	}
	if err := saveState(options.StatePath, saved); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	rules := state.highlighting.rules
	if len(rules) != 2+len(highlight.Presets()) || rules[0].Pattern != "deploy" || rules[1].Pattern != "error" {
		t.Fatalf("rules = %+v, want the user's two first", rules)
	}
	for _, rule := range rules[2:] {
		if rule.Preset == "" || !rule.Off {
			t.Fatalf("preset %+v is not off as the old switch said", rule)
		}
	}
	if got := marks(state, "error 10.0.0.1"); got[0] != highlight.Cyan || got[6] != highlight.None {
		t.Fatalf("marks = %v, want the user's color and no preset", got)
	}
}

// A preset the file does not name is one left at its default, which takes its
// shipped place among the rules the file orders.
func TestAPresetMissingFromTheFileTakesItsShippedPlace(t *testing.T) {
	_, options := newWorld(t)
	presets := highlight.Presets()
	var entries []savedHighlight
	for index, preset := range presets {
		if index == 2 {
			continue // left at its default, so not written
		}
		order := index
		if index == 0 {
			order = len(presets) // the user moved the first preset to the end
		}
		entries = append(entries, savedHighlight{Preset: preset.ID, Color: preset.Rule.Color.Name(), Order: order})
	}
	entries = append(entries, savedHighlight{Pattern: "mine", Color: "red", Order: 0})
	if err := saveState(options.StatePath, savedState{Hosts: sampleHosts, Highlights: entries}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	rules := state.highlighting.rules
	if rules[0].Pattern != "mine" || rules[2].Preset != presets[2].ID || rules[len(rules)-1].Preset != presets[0].ID {
		t.Fatalf("restored order = %+v", rules)
	}
}

// The list's handles reorder it by dragging and by the arrow keys; the new order
// decides which rule colors text two of them match, and survives a restart.
func TestHighlightRulesReorderByTheirHandles(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.highlighting.rules = state.highlighting.rules[:0]
	state.addCustomHighlight(highlightRule{Pattern: "fail", Color: highlight.Blue})
	state.addCustomHighlight(highlightRule{Pattern: "failed", Color: highlight.Green})
	state.addCustomHighlight(highlightRule{Pattern: "other", Color: highlight.Red})
	state.recompileHighlights()
	if got := marks(state, "failed"); got[0] != highlight.Blue {
		t.Fatalf("the first rule did not win: %v", got)
	}
	view := ruleManagerNativeView(t, state, 1400, 900, 1)
	openRuleManagerNative(t, state, view, hitSettingsHighlightManage)

	hit := func(id gfx.ID) gfx.Hit {
		t.Helper()
		for _, each := range view.Snapshot().Hits {
			if each.ID == id && !each.IsLabel {
				return each
			}
		}
		t.Fatalf("no control %v", id)
		return gfx.Hit{}
	}
	drag(t, view, hit(hitRuleManagerHandles.At(1)).Bounds, hit(hitRuleManagerEdit.At(0)).Bounds)
	if got := customHighlights(state); got[0].Pattern != "failed" || got[1].Pattern != "fail" || got[2].Pattern != "other" {
		t.Fatalf("after the drag: %+v", got)
	}
	if got := marks(state, "failed"); got[0] != highlight.Green {
		t.Fatalf("the moved rule does not win: %v", got)
	}

	// The keyboard moves the row whose handle has the focus.
	clickRuleNative(t, view, hitRuleManagerHandles.At(2))
	if err := view.Keys("Up"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if got := customHighlights(state); got[1].Pattern != "other" || got[2].Pattern != "fail" {
		t.Fatalf("after Up: %+v", got)
	}
	restarted := newTestState(t, options)
	if got := customHighlights(restarted); len(got) != 3 || got[0].Pattern != "failed" || got[1].Pattern != "other" {
		t.Fatalf("restored order = %+v", got)
	}
}

// Every shipped preset has a localized name, and the prompt preset colors plain
// shell prompts by default and can be turned off in the rule list.
func TestPromptPresetIsListedWithANameAndCanBeToggled(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	for _, preset := range highlight.Presets() {
		if state.presetName(preset.ID) == "" {
			t.Errorf("preset %q has no localized name", preset.ID)
		}
	}
	index := presetIndex(state, "prompt")
	if index < 0 {
		t.Fatal("the list holds no prompt preset")
	}
	const line = "ubuntu@prod-01:~$ ls"
	got := marks(state, line)
	if got[0] != highlight.Green || got[16] != highlight.Green || got[17] != highlight.None {
		t.Fatalf("prompt marks = %v", got)
	}
	state.Click(hitSettingsHighlightManage)
	state.Click(hitRuleManagerToggle.At(index))
	if got := marks(state, line); got[0] != highlight.None {
		t.Fatalf("turning the prompt preset off still marked %v", got)
	}
}

// drag presses in from's middle and lets go over to's upper part, as a row is
// dropped before another.
func drag(t *testing.T, view *headless.Session, from, to gfx.Rect) {
	t.Helper()
	x, y := from.X+from.Width/2, from.Y+from.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	for _, step := range []float32{y - 8, to.Y + to.Height*0.1} {
		if err := view.Move(x, step); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if err := view.Release(x, to.Y+to.Height*0.1); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
}
