package workbench

import (
	"encoding/json"
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

// settingsTexts is every text the page paints.
func settingsTexts(canvas *gfx.Canvas) map[string]bool {
	texts := map[string]bool{}
	for _, text := range canvas.Texts() {
		texts[text.Value] = true
	}
	return texts
}

// TestSettingsKeyInterruptsJumpAndReveal checks that a key moves from the visible offset once.
func TestSettingsKeyInterruptsJumpAndReveal(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.settingsContent, state.settingsScroll = 1200, 600
	view := &state.settings
	view.pageView, view.pageShown = 400, 200
	view.jumpLocked, view.revealing = true, true
	result, ok := state.settingsScrollKey(gfx.KeyEvent{Target: hitSettingsViewport, Key: gfx.KeyDown})
	if !ok || !result.Repaint || view.jumpLocked || view.revealing {
		t.Fatal("arrow key did not interrupt both scroll requests")
	}
	if want := view.pageShown + settingsKeyStep; state.settingsScroll != want {
		t.Fatalf("scroll = %v, want %v", state.settingsScroll, want)
	}
}

// TestSettingsSearchOpensTerminalRow checks navigation to a row below the fold.
func TestSettingsSearchOpensTerminalRow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1280, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	row := state.messages.Tools.CopyOnSelectRow
	typeInto(state, hitSettingsSearch, row)
	canvas.Reset()
	state.Paint(&canvas, size)
	found := -1
	for index := range state.settings.count {
		if state.settings.results[index].anchor == row {
			found = index
		}
	}
	if found < 0 {
		t.Fatalf("searching %q does not find it", row)
	}
	state.settings.selected = found
	want := state.settingsCategoryName(settingsTerminal)
	// The result names the path in full to assistive technology; a narrow
	// list cuts the words it draws.
	said := false
	for _, hit := range canvas.Hits() {
		if hit.Label == row && hit.Role == gfx.RoleMenuItem && hit.Description == want {
			said = true
		}
	}
	if !said {
		t.Fatalf("the result does not say %q", want)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch})
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if state.settingsScroll == 0 {
		t.Fatal("search left the terminal page at the top")
	}
	if state.settingsCategory != settingsTerminal {
		t.Fatalf("Enter opened category %v", state.settingsCategory)
	}
	if !state.settings.expanded || state.settings.branch != sectionTerminalInput || !state.settings.declared.activeNavRow.Valid() {
		t.Fatalf("expected the input group, got branch %q and group %q", state.settings.branch, state.settings.groupKey)
	}
	if !state.settings.declared.located {
		t.Fatalf("%q is not ringed on the page", row)
	}
}

// TestSettingsSinglePageSearch checks that each indexed row is rendered.
func TestSettingsSinglePageSearch(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		state := newTestState(t, testOptions(t))
		state.setLanguage(language)
		state.localShellMenu.loaded = true
		state.Click(hitSettings)
		painted := map[settingsCategory]map[string]bool{}
		for _, category := range []settingsCategory{settingsTerminal, settingsAssistant, settingsBackup} {
			state.selectSettingsCategory(category)
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 20000})
			painted[category] = settingsTexts(&canvas)
		}
		state.eachSettingsEntry(func(entry settingsEntry) {
			if rows, ok := painted[entry.category]; ok && !rows[entry.anchor] {
				t.Errorf("%v: %q is not painted on %q", language, entry.anchor, state.settingsCategoryName(entry.category))
			}
		})
	}
}

// TestSettingsDirectoryJump walks both levels of Terminal and checks its group ring.
func TestSettingsDirectoryJump(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.Click(hitSettingsCategoryList.At(int(settingsTerminal)))
	size := gfx.Size{Width: 1080, Height: 800}
	var canvas gfx.Canvas
	paint := func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	paint()
	m := state.messages
	var input gfx.ID
	for _, label := range []string{m.SettingsSectionTerminalInput, m.SettingsSecClipboard} {
		var target gfx.ID
		for _, hit := range canvas.Hits() {
			if hit.Label == label && (hit.ID.Scope() == hitSettingsGroup || hit.ID.Scope() == hitSettingsBranch) {
				target = hit.ID
				break
			}
		}
		if target.IsZero() {
			t.Fatalf("no directory entry for %q", label)
		}
		if target.Scope() == hitSettingsBranch {
			input = target
		}
		state.Click(target)
		paint()
		paint()
		page := state.settings.declared
		if !page.located || state.settingsScroll <= 0 || !state.settings.locateArmed {
			t.Fatalf("%q: scroll=%v located=%v armed=%v", label, state.settingsScroll, page.located, state.settings.locateArmed)
		}
	}
	offset := state.settingsScroll
	state.Click(input)
	paint()
	if state.settings.branch != "" || state.settingsScroll != offset {
		t.Fatal("clicking the branch again should only collapse it")
	}
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 10, Precise: true})
	paint()
	paint()
	if state.settings.branch != "" || !state.settings.declared.activeNavRow.Valid() {
		t.Fatal("a wheel notch reopened the folded branch or lost its highlight")
	}
	state.scrollSettings(gfx.ScrollEvent{DeltaY: 20000, Precise: true})
	paint()
	paint()
	groups := state.settings.declared.groupsNav
	if state.settings.groupKey != groups[len(groups)-1].key || state.settings.branch != sectionTerminalAssist {
		t.Fatal("the bottom of the page did not select the last group")
	}
	offset = state.settingsScroll
	state.Click(hitSettingsCategoryList.At(int(settingsTerminal)))
	paint()
	if state.settings.expanded || state.settingsScroll != offset {
		t.Fatal("collapsing the category changed the page or left its groups open")
	}
}

// BenchmarkSettingsDirectoryScroll paints Terminal while the viewport crosses groups.
func BenchmarkSettingsDirectoryScroll(b *testing.B) {
	state := newTestState(b, testOptions(b))
	state.localShellMenu.loaded = true
	state.Click(hitSettings)
	state.Click(hitSettingsCategoryList.At(int(settingsTerminal)))
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1280, Height: 800}
	state.Paint(&canvas, size)
	b.ReportAllocs()
	for b.Loop() {
		state.settingsScroll += 48
		if state.settingsScroll >= state.settingsContent-state.settings.pageView {
			state.settingsScroll = 0
		}
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}

// TestSettingsDirectoryKeys exercises the same tree actions via keyboard focus.
func TestSettingsDirectoryKeys(t *testing.T) {
	state, view := openSettingsNavSession(t, 800)
	root := hitSettingsCategoryList.At(int(settingsTerminal))
	settingsNavTabTo(t, view, root, 0)
	for _, key := range []gfx.Key{gfx.KeyRight, gfx.KeyDown, gfx.KeyDown, gfx.KeyRight} {
		if err := view.Driver().Key(key, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if state.settings.branch != sectionTerminalInput || view.Snapshot().Focused.Scope() != hitSettingsBranch {
		t.Fatalf("expected input branch, got %q with focus %v", state.settings.branch, view.Snapshot().Focused)
	}
	if err := view.Driver().Key(gfx.KeyLeft, 0); err != nil {
		t.Fatal(err)
	}
	if state.settings.branch != "" {
		t.Fatal("Left did not collapse the branch")
	}
}

// TestSettingsDirectoryIdentity checks that translations preserve group keys and filtering drops hidden selections.
func TestSettingsDirectoryIdentity(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.Click(hitSettingsCategoryList.At(int(settingsShortcuts)))
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1100, Height: 1600}
	state.setLanguage(i18n.English)
	state.Paint(&canvas, size)
	view := &state.settings
	keys := make([]string, len(view.declared.groupsNav))
	target := -1
	for i, group := range view.declared.groupsNav {
		keys[i] = group.key
		if group.title == state.messages.ShortcutsGroupCommon {
			target = i
		}
	}
	if target < 0 {
		t.Fatal("missing common shortcuts")
	}
	state.setLanguage(i18n.Chinese)
	canvas.Reset()
	state.Paint(&canvas, size)
	for i, group := range view.declared.groupsNav {
		if group.key != keys[i] {
			t.Fatalf("translation changed group %d from %q to %q", i, keys[i], group.key)
		}
	}
	var id gfx.ID
	for _, row := range view.declared.navRows {
		if row.group != nil && row.group.key == keys[target] {
			id = row.id
			break
		}
	}
	if id.IsZero() {
		t.Fatal("missing directory row")
	}
	state.Click(id)
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if view.groupKey != keys[target] {
		t.Fatal("group click did not select the common shortcuts")
	}
	// Remove the target before the next layout can consume its jump.
	state.Click(id)
	typeFilter(state, "zzzz-no-such-action")
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if view.groupKey == keys[target] || !view.declared.activeNavRow.Valid() {
		t.Fatal("selection stayed on a filtered group")
	}
	if view.jump != "" || view.locate != "" || view.revealGroup {
		t.Fatal("a hidden group kept its pending navigation")
	}
	if _, handled := settingsNavigationKey(state, gfx.KeyEvent{Target: id, Key: gfx.KeyEnter}); handled {
		t.Fatal("Enter activated a filtered group")
	}
}

// TestSettingsDirectoryInitialExpansion preserves an explicit collapse across restarts.
func TestSettingsDirectoryInitialExpansion(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	if !state.settings.expanded {
		t.Fatal("the default category should open expanded")
	}
	state.Click(hitSettingsCategoryList.At(int(settingsGeneral)))
	if state.settings.expanded || !state.settings.navPrefs.Collapsed {
		t.Fatal("collapsing the category was not remembered")
	}
	saved := state.snapshot()
	data, err := json.Marshal(saved.SettingsNav)
	if err != nil {
		t.Fatal(err)
	}
	saved.SettingsNav = savedSettingsNav{}
	if err := json.Unmarshal(data, &saved.SettingsNav); err != nil {
		t.Fatal(err)
	}
	restored := newTestState(t, testOptions(t))
	restored.restore(saved)
	restored.Click(hitSettings)
	if restored.settings.expanded {
		t.Fatal("the saved category should remain collapsed")
	}
}

// TestSettingsDirectoryRestore keeps a saved section in its own category and opens external links expanded.
func TestSettingsDirectoryRestore(t *testing.T) {
	nav := savedSettingsNav{Category: settingsAssistant, Branch: sectionTerminalInput}
	if validSettingsNav(nav).Branch != "" {
		t.Fatal("restored a terminal section under the assistant")
	}
	nav.Branch = sectionAIProviders
	if validSettingsNav(nav) != nav {
		t.Fatal("lost the saved assistant section")
	}
	state := newTestState(t, testOptions(t))
	state.openAIModelSettings()
	if !state.settings.expanded || state.settingsCategory != settingsAssistant {
		t.Fatal("external model settings link left the directory closed")
	}
}
