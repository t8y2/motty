package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"motty/internal/i18n"
)

func searchSettings(t *testing.T, state *State, query string) *gfx.Canvas {
	t.Helper()
	state.Click(hitSettings)
	typeInto(state, hitSettingsSearch, query)
	canvas, _ := paintedTexts(state)
	return canvas
}

func TestSearchOpensLockShortcutSettingsRow(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.Chinese)
	name := state.messages.AppLock.Lock
	searchSettings(t, state, name)
	found := false
	for index, row := range state.settings.results[:state.settings.count] {
		if row.category == settingsShortcuts && row.label == name {
			state.Click(hitSettingsResultList.At(index))
			found = true
			break
		}
	}
	if !found || state.settingsCategory != settingsShortcuts {
		t.Fatalf("could not reach the keyboard shortcut for %q", name)
	}
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1200, Height: 840}
	state.Paint(&canvas, size)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	chord := keymap.Chord{Modifiers: primaryModifier | gfx.ModifierShift, Char: 'l'}
	action := state.shortcuts.actionFor(chord)
	if action == shortcutNone || state.shortcutActionLabel(action) != name {
		t.Fatal("the default lock shortcut is missing")
	}
	row, ok := hitByID(&canvas, hitShortcutRowList.At(int(action-1)))
	if !ok || row.Label != chord.Label() || row.Bounds.Y < 0 || row.Bounds.Y >= size.Height {
		t.Fatal("the lock shortcut is not visible after selecting its search result")
	}
	state.Click(row.ID)
	if state.modal != modalShortcutCapture || state.shortcutCapture != action {
		t.Fatal("the lock shortcut row did not open the key recorder")
	}
}

func TestSearchingSettingsListsMatchesInTheCategoryList(t *testing.T) {
	state := newTestState(t, testOptions(t))
	canvas := searchSettings(t, state, "font")
	if !state.settingsSearching() {
		t.Fatal("searching for a font found nothing")
	}
	// The rows a reader looks for by that word are among the results; how many
	// others mention it in their description is not the page's promise.
	for _, want := range []string{
		state.messages.SettingsInterfaceFont, state.messages.SettingsTerminalFontSize,
		state.messages.SettingsTerminalFontFamily, state.messages.Tools.FontFallbackRow,
	} {
		found := false
		for index := 0; index < state.settings.count; index++ {
			if state.settings.results[index].label == want {
				found = true
			}
		}
		if !found {
			t.Errorf("searching for a font did not find %q", want)
		}
	}
	// Each match is a row of the category list, named for the setting and
	// showing the category it lives in under it. No category is listed while
	// the matches are.
	for index := 0; index < state.settings.count; index++ {
		entry := state.settings.results[index]
		hit, ok := hitByID(canvas, hitSettingsResultList.At(index))
		if !ok || hit.Label != entry.label || hit.Role != gfx.RoleMenuItem {
			t.Fatalf("result %d hit = %+v, %v: it should be the row for %q", index, hit, ok, entry.label)
		}
		category := state.settingsCategoryName(entry.category)
		found := false
		for _, text := range canvas.Texts() {
			if text.Value == category &&
				text.Bounds.X >= hit.Bounds.X && text.Bounds.Right() <= hit.Bounds.Right() &&
				text.Bounds.Y >= hit.Bounds.Y && text.Bounds.Bottom() <= hit.Bounds.Bottom() {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("result %d (%q) does not name its category %q in its own row", index, entry.label, category)
		}
	}
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		if _, ok := hitByID(canvas, hitSettingsCategoryList.At(int(category))); ok {
			t.Fatalf("category %d is still in the list while the results are up", category)
		}
	}
	// Case does not matter, and a setting whose name is the rest of the word is
	// still found.
	typeInto(state, hitSettingsSearch, " FONT SIZE")
	paintedTexts(state)
	if !state.settingsSearching() || state.settings.count == 0 {
		t.Fatal("an upper-case search found nothing")
	}
	found := false
	for index := 0; index < state.settings.count; index++ {
		if state.settings.results[index].label == state.messages.SettingsTerminalFontSize {
			found = true
		}
	}
	if !found {
		t.Fatalf("results = %+v", state.settings.results[:state.settings.count])
	}
	// A new query starts the list over: nothing is chosen and the list is at
	// its top.
	if state.settings.selected != -1 || state.settings.navScroll != 0 {
		t.Fatalf("new query kept selection %d and scroll %v", state.settings.selected, state.settings.navScroll)
	}
}

func TestSearchFindsShortcutsByNameOrChordAndTextInTheOtherLanguage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, state.shortcuts.labels[shortcutCloseTab])
	if state.settings.count == 0 || state.settings.results[0].category != settingsShortcuts {
		t.Fatalf("results = %+v", state.settings.results[:state.settings.count])
	}

	state.setLanguage(i18n.Chinese)
	state.settings.search = *text.NewEditor("保活")
	paintedTexts(state)
	if state.settings.count != 1 || state.settings.results[0].label != state.messages.SettingsConnectionKeepAlive {
		t.Fatalf("results = %+v", state.settings.results[:state.settings.count])
	}
	// Changing language while the box is full rebuilds the results in it.
	state.setLanguage(i18n.English)
	paintedTexts(state)
	if state.settings.count != 0 {
		t.Fatalf("Chinese text matched English results: %+v", state.settings.results[:state.settings.count])
	}
}

func TestChoosingAResultPreviewsItAndLeavesTheSearchOnlyWhenOpened(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 520}
	typeInto(state, hitSettingsSearch, state.messages.AISettings.ClearHistory)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	// Other "clear" actions are listed too; pick the assistant's own row rather
	// than relying on it being the first match.
	result := -1
	for index := 0; index < state.settings.count; index++ {
		if state.settings.results[index].category == settingsAssistant {
			result = index
			break
		}
	}
	if result < 0 {
		t.Fatalf("results = %+v", state.settings.results[:state.settings.count])
	}
	state.Click(hitSettingsResultList.At(result))
	// A press previews: the query and the list stay, the page is the entry's
	// category, and the row is chosen.
	if state.settingsCategory != settingsAssistant || state.settings.search.RuneCount() == 0 || !state.settingsSearching() {
		t.Fatalf("category %d, query %q", state.settingsCategory, state.settings.search.String())
	}
	if state.settings.selected != result || state.settings.locate != state.messages.AISettings.ClearHistory {
		t.Fatalf("selected %d, ring %q", state.settings.selected, state.settings.locate)
	}
	// The first paint scrolls and asks for the paint that shows the scroll; the
	// animation that carries it out settles, and then nothing asks for frames.
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if _, scheduled := canvas.NextFrame(); !scheduled {
		t.Fatal("scrolling to a result did not ask for the paint that shows it")
	}
	// A scrollbar left showing fades on the frame clock, so the clock is what the
	// test advances: with the page still, the frames stop.
	now := time.Duration(0)
	settled := false
	for paint := 0; paint < 120; paint++ {
		canvas = gfx.Canvas{}
		canvas.SetClock(func() time.Duration { return now })
		state.Paint(&canvas, size)
		if _, scheduled := canvas.NextFrame(); !scheduled {
			settled = true
			break
		}
		now += 50 * time.Millisecond
	}
	if !settled {
		t.Fatal("the page kept asking for frames after it had scrolled")
	}
	if state.settingsScroll == 0 {
		t.Fatal("the page was not scrolled to the group")
	}
	// The exact row is on screen, and ringed: the group's own title is not what
	// a result for a row inside it points at.
	rowVisible := false
	for _, text := range canvas.Texts() {
		if text.Value == state.messages.AISettings.ClearHistory && text.Bounds.Y >= 0 && text.Bounds.Y < size.Height {
			rowVisible = true
		}
	}
	if !rowVisible || !state.settings.declared.located {
		t.Fatalf("the clear-history row is not located: visible %t, ringed %t", rowVisible, state.settings.declared.located)
	}
	// The page keeps its own title while the matches are listed.
	title := false
	for _, text := range canvas.Texts() {
		if text.Value == state.messages.AISettings.Title {
			title = true
		}
	}
	if !title {
		t.Fatal("the previewed category is not titled with its own name")
	}

	// Enter opens the chosen match: the search is left on the page it found,
	// and the ring stays for a moment.
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch}); !result.Handled {
		t.Fatal("Enter did not open the chosen result")
	}
	if state.settingsCategory != settingsAssistant || state.settingsSearching() || state.settings.search.RuneCount() != 0 {
		t.Fatalf("after opening: category %d, searching %t, query %q",
			state.settingsCategory, state.settingsSearching(), state.settings.search.String())
	}
	canvas = gfx.Canvas{}
	canvas.SetClock(func() time.Duration { return now })
	state.Paint(&canvas, size)
	// The first paint lands the page; the ring is drawn on the one after it.
	canvas = gfx.Canvas{}
	canvas.SetClock(func() time.Duration { return now })
	state.Paint(&canvas, size)
	if state.settings.locate == "" || !state.settings.declared.located {
		t.Fatal("opening a result did not ring the setting")
	}
	if state.settings.locateUntil <= now {
		t.Fatalf("the ring was not given its moment: until %v, now %v", state.settings.locateUntil, now)
	}
	// The flash ends by itself and asks for no more frames.
	now = state.settings.locateUntil + 50*time.Millisecond
	canvas = gfx.Canvas{}
	canvas.SetClock(func() time.Duration { return now })
	state.Paint(&canvas, size)
	if state.settings.locate != "" {
		t.Fatal("the ring did not end")
	}
	if _, scheduled := canvas.NextFrame(); scheduled {
		t.Fatal("the page kept asking for frames after the ring ended")
	}
}

func TestSearchBoxKeys(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, "keepalive")
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEscape, Target: hitSettingsSearch}); !result.Handled || state.settings.search.RuneCount() != 0 {
		t.Fatalf("Escape: %+v, text %q", result, state.settings.search.String())
	}
	if state.settingsSearching() || state.settings.locate != "" {
		t.Fatal("Escape left the search or its ring behind")
	}
	typeInto(state, hitSettingsSearch, "keepalive")
	paintedTexts(state)
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch}); !result.Handled ||
		state.settingsCategory != settingsConnection || state.settings.search.RuneCount() != 0 || state.settingsSearching() {
		t.Fatalf("Enter: %+v, category %d, query %q", result, state.settingsCategory, state.settings.search.String())
	}
	// Choosing a category by hand also leaves a search.
	typeInto(state, hitSettingsSearch, "font")
	paintedTexts(state)
	state.Click(hitSettingsCategoryList.At(int(settingsGeneral)))
	if state.settings.search.RuneCount() != 0 || state.settingsCategory != settingsGeneral {
		t.Fatalf("query %q category %d", state.settings.search.String(), state.settingsCategory)
	}
}

// TestArrowKeysWalkTheSearchResultsWithoutLeavingTheSearch keeps the list's
// preview model: the arrows choose a match and the page follows, but the query
// and the list stay until Escape or Enter.
func TestArrowKeysWalkTheSearchResultsWithoutLeavingTheSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, "font")
	if state.settings.selected != -1 {
		t.Fatalf("a fresh search chose row %d before the user moved", state.settings.selected)
	}
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitSettingsSearch}); !result.Handled {
		t.Fatal("Down did not take the search box's key")
	}
	if state.settings.selected != 0 || !state.settingsSearching() || state.settings.search.String() != "font" {
		t.Fatalf("after Down: selected %d, searching %t, query %q",
			state.settings.selected, state.settingsSearching(), state.settings.search.String())
	}
	if want := state.settings.results[0].category; state.settingsCategory != want {
		t.Fatalf("Down previewed category %d, want %d", state.settingsCategory, want)
	}
	if state.settings.locate != state.settings.results[0].anchor {
		t.Fatalf("Down did not ring %q", state.settings.results[0].anchor)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitSettingsSearch})
	if state.settings.selected != 1 || state.settings.search.String() != "font" {
		t.Fatalf("second Down: selected %d, query %q", state.settings.selected, state.settings.search.String())
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: hitSettingsSearch})
	if state.settings.selected != 0 {
		t.Fatalf("Up: selected %d", state.settings.selected)
	}
	// Typing while a result is chosen starts the list over on the new query and
	// leaves the page where the preview put it.
	previous := state.settingsCategory
	typeInto(state, hitSettingsSearch, " size")
	paintedTexts(state)
	if state.settings.selected != -1 || !state.settingsSearching() || state.settings.locate != "" {
		t.Fatalf("typing: selected %d, searching %t, ring %q",
			state.settings.selected, state.settingsSearching(), state.settings.locate)
	}
	if state.settingsCategory != previous {
		t.Fatalf("typing moved the page from category %d to %d", previous, state.settingsCategory)
	}
	// Enter opens the first match of the new query and leaves the search.
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch}); !result.Handled {
		t.Fatal("Enter did not open the first match")
	}
	if state.settingsSearching() || state.settings.selected != -1 || state.settings.search.RuneCount() != 0 {
		t.Fatalf("after Enter: searching %t, selected %d, query %q",
			state.settingsSearching(), state.settings.selected, state.settings.search.String())
	}
}

// TestTheSearchBoxOffersToClearTheQuery covers the small action the reference
// design puts at the end of the field.
func TestTheSearchBoxOffersToClearTheQuery(t *testing.T) {
	state := newTestState(t, testOptions(t))
	canvas := searchSettings(t, state, "font")
	clearHit, ok := hitByLabelAny(canvas, state.messages.SearchClear)
	if !ok {
		t.Fatal("a full search box has no clear action")
	}
	clickInEventPass(t, state, gfx.Size{Width: 1400, Height: 900}, clearHit.ID)
	if state.settings.search.RuneCount() != 0 || state.settingsSearching() {
		t.Fatalf("the clear action left query %q", state.settings.search.String())
	}
	canvas, _ = paintedTexts(state)
	if _, ok := hitByLabelAny(canvas, state.messages.SearchClear); ok {
		t.Fatal("the clear action is still there on an empty box")
	}
}

// TestSearchResultsPaintAddsNoAllocations keeps the steady-paint promise for
// the search itself: a category page paints with a few allocations of its own,
// and the list of matches and the ring must add none to them.
func TestSearchResultsPaintAddsNoAllocations(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	typeInto(state, hitSettingsSearch, "Con")
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	paint := func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	paint()
	// The steady state: a match chosen, its page previewed and its row ringed.
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitSettingsSearch})
	paint()
	paint()
	results := state.settings.count
	withSearch := testing.AllocsPerRun(100, paint)
	// The same page with the query cleared: the difference is what the matches
	// and the ring cost.
	state.clearSettingsSearch()
	paint()
	paint()
	without := testing.AllocsPerRun(100, paint)
	if withSearch != without {
		t.Fatalf("search paint allocates %v, the same page without the search %v (%d results)", withSearch, without, results)
	}
}

func TestContainerShellSettingIsSearchableAndSaved(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	if state.containerShellMode != containerShellAuto {
		t.Fatalf("new settings container shell mode = %v, want auto", state.containerShellMode)
	}
	searchSettings(t, state, state.messages.Tools.ContainerShellRow)
	if state.settings.count != 1 || state.settings.results[0].category != settingsTerminal {
		t.Fatalf("container shell setting search results: %+v", state.settings.results[:state.settings.count])
	}
	state.containerShellMode = containerShellCustom
	state.saveContainerShellCommand("bash -l")
	reopened := newTestState(t, options)
	if reopened.containerShellMode != containerShellCustom || reopened.containerShellCommand != "bash -l" || reopened.containerShellField.Text() != "bash -l" {
		t.Fatalf("reopened container shell = mode:%v cmd:%q field:%q", reopened.containerShellMode, reopened.containerShellCommand, reopened.containerShellField.Text())
	}
	searchSettings(t, reopened, reopened.messages.Tools.ContainerShellCustomRow)
	foundCustom := false
	for _, item := range reopened.settings.results[:reopened.settings.count] {
		if item.category == settingsTerminal && item.label == reopened.messages.Tools.ContainerShellCustomRow {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Fatalf("custom container command search results: %+v", reopened.settings.results[:reopened.settings.count])
	}
	if got := parseContainerShellMode("", true); got != containerShellBash {
		t.Fatalf("legacy container_prefer_bash migration = %v, want bash", got)
	}
}

func TestCustomEditorSettingAppearsInSearchWhenAvailable(t *testing.T) {
	state := newTestState(t, testOptions(t))
	if !state.customEditorSettingVisible() {
		state.defaultEditor = editorCustom
		state.customEditorPath = "/Applications/Editor.app"
	}
	searchSettings(t, state, state.messages.Tools.FilesCustomEditor)
	if state.settings.count != 1 || state.settings.results[0].category != settingsFiles ||
		state.settings.results[0].label != state.messages.Tools.FilesCustomEditor {
		t.Fatalf("custom editor results = %+v", state.settings.results[:state.settings.count])
	}
}

func TestFilesSettingsPlaceDirectoryTreeAfterOpenMode(t *testing.T) {
	state := newTestState(t, testOptions(t))
	var labels []string
	state.eachSettingsEntry(func(entry settingsEntry) {
		if entry.category == settingsFiles {
			labels = append(labels, entry.label)
		}
	})
	openMode, directoryTree := -1, -1
	for index, label := range labels {
		switch label {
		case state.messages.Tools.FilesOpenMode:
			openMode = index
		case state.messages.Tools.FilesDirectoryTree:
			directoryTree = index
		}
	}
	if openMode < 0 || directoryTree != openMode+1 {
		t.Fatalf("files settings order = %q; directory tree must immediately follow open mode", labels)
	}
}

func TestSearchingSessionLogSettingsDoesNotShowFormatVerbs(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, state.messages.SessionLogs.SettingsStorageRow)
	found := false
	for _, result := range state.settings.results[:state.settings.count] {
		if result.label == state.messages.SessionLogs.SettingsStorageRow {
			found = true
			if strings.Contains(result.description, "%d") || strings.Contains(result.description, "%s") {
				t.Fatalf("search result renders an unformatted storage string: %q", result.description)
			}
		}
	}
	if !found {
		t.Fatal("session log storage setting is absent from search")
	}
}

func TestEveryEntryOfTheSearchIndexPointsAtSomethingThePageDraws(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	var entries []settingsEntry
	state.eachSettingsEntry(func(entry settingsEntry) { entries = append(entries, entry) })
	if len(entries)*4 > maxSettingsEntries*3 {
		t.Fatalf("%d entries fill more than three quarters of the %d-slot index; raise it before the rest spills out", len(entries), maxSettingsEntries)
	}
	// Tall enough for the longest page (Terminal ran past 3400 once the find,
	// highlight and background image rows joined it): a page draws only what is
	// in view.
	size := gfx.Size{Width: 1400, Height: 6000}
	for _, entry := range entries {
		state.selectSettingsCategory(entry.category)
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		drawn := false
		for _, text := range canvas.Texts() {
			if text.Value == entry.anchor {
				drawn = true
			}
		}
		if !drawn {
			t.Errorf("category %d never draws %q, so a result for %q could not scroll to it", entry.category, entry.anchor, entry.label)
		}
		if strings.TrimSpace(entry.label) == "" {
			t.Errorf("an entry has no label: %+v", entry)
		}
	}
}

// TestSearchFindsTheLineSpacingSetting keeps the new terminal row in the search
// index; it paints even when the setting cannot be found by name.
func TestSearchFindsTheLineSpacingSetting(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		t.Run(language.String(), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(language)
			searchSettings(t, state, state.messages.Tools.LineHeightRow)
			if state.settings.count == 0 || state.settings.results[0].label != state.messages.Tools.LineHeightRow {
				t.Fatalf("searching %q returned %+v", state.messages.Tools.LineHeightRow, state.settings.results[:state.settings.count])
			}
		})
	}
}

// TestSearchFindsTheCloseWindowQuestion keeps the switch that decides whether
// closing a window with sessions asks first on the page's terminal category.
func TestSearchFindsTheCloseWindowQuestion(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		t.Run(language.String(), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(language)
			searchSettings(t, state, state.messages.Tools.CloseWindowConfirmRow)
			if state.settings.count != 1 || state.settings.results[0].label != state.messages.Tools.CloseWindowConfirmRow {
				t.Fatalf("searching %q returned %+v", state.messages.Tools.CloseWindowConfirmRow, state.settings.results[:state.settings.count])
			}
			if category := state.settings.results[0].category; category != settingsTerminal {
				t.Fatalf("the row is in category %d, want the terminal settings", category)
			}
		})
	}
}

func TestSearchFindsCustomInstructionsSetting(t *testing.T) {
	state := newTestState(t, testOptions(t))
	searchSettings(t, state, state.messages.AISettings.Instructions)
	for i := 0; i < state.settings.count; i++ {
		if state.settings.results[i].category == settingsAssistant && state.settings.results[i].label == state.messages.AISettings.Instructions {
			return
		}
	}
	t.Fatalf("searching %q returned %+v", state.messages.AISettings.Instructions, state.settings.results[:state.settings.count])
}
