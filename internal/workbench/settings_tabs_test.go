package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/i18n"
)

// settingsSubTabHit finds the strip's tab for a sub-page in a painted canvas.
func settingsSubTabHit(t *testing.T, state *State, canvas *gfx.Canvas, tab settingsTab) gfx.Hit {
	t.Helper()
	label := state.settingsTabLabel(tab)
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && hit.Label == label {
			return hit
		}
	}
	t.Fatalf("no tab %q on the page", label)
	return gfx.Hit{}
}

// settingsTexts is every text the page paints.
func settingsTexts(canvas *gfx.Canvas) map[string]bool {
	texts := map[string]bool{}
	for _, text := range canvas.Texts() {
		texts[text.Value] = true
	}
	return texts
}

// TestSettingsCategoriesWithSubPagesShowOneAtATime paints each category that
// has sub-pages on each of them: the strip shows them all and marks the one
// shown, and a row of one sub-page is not on another.
func TestSettingsCategoriesWithSubPagesShowOneAtATime(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	m := state.messages
	rows := map[settingsTab]string{
		settingsTabTerminalDisplay:  m.SettingsTerminalFontSize,
		settingsTabTerminalInput:    m.SettingsTerminalOption,
		settingsTabTerminalBehavior: m.Tools.TabTitleRow,
		settingsTabTerminalAssist:   m.History.SuggestRow,
		settingsTabAIProviders:      m.AISettings.ProvidersTitle,
		settingsTabAIBehavior:       m.AISettings.ContextLines,
		settingsTabAISafety:         m.AISettings.AutoRun,
		settingsTabAIRoutes:         state.noteText("Failover", "故障转移", "Резервирование"),
		settingsTabBackupSync:       m.Tools.SyncAuto,
		settingsTabBackupScope:      m.Tools.SyncScopeHosts,
		settingsTabBackupFile:       m.Tools.BackupExportRow,
	}
	size := gfx.Size{Width: 1400, Height: 6000}
	for _, category := range []settingsCategory{settingsTerminal, settingsAssistant, settingsBackup} {
		state.selectSettingsCategory(category)
		tabs := settingsTabsOf(category)
		for _, tab := range tabs {
			state.selectSettingsTab(tab)
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			for _, other := range tabs {
				hit := settingsSubTabHit(t, state, &canvas, other)
				if hit.Selected != (other == tab) {
					t.Fatalf("on %q the tab %q is selected=%v", state.settingsTabLabel(tab), hit.Label, hit.Selected)
				}
			}
			texts := settingsTexts(&canvas)
			for other, row := range rows {
				if of, _ := settingsTabCategory(other); of != category {
					continue
				}
				if texts[row] != (other == tab) {
					t.Fatalf("on %q the row %q shows=%v", state.settingsTabLabel(tab), row, texts[row])
				}
			}
		}
	}
	// The categories without sub-pages have no strip.
	state.selectSettingsCategory(settingsGeneral)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && hit.Label == state.settingsTabLabel(settingsTabTerminalDisplay) {
			t.Fatal("General shows a strip of sub-pages")
		}
	}
}

// Each sub-page tab is only as wide as its own label needs, so short names
// keep the same padding as long ones instead of sharing the page width.
func TestSettingsSubPageStripFitsEachTabToItsLabel(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1280, Height: 800})
	short := settingsSubTabHit(t, state, &canvas, settingsTabTerminalDisplay)
	long := settingsSubTabHit(t, state, &canvas, settingsTabTerminalAssist)
	if long.Bounds.Width <= short.Bounds.Width {
		t.Fatalf("tab widths: Display %v, Assist %v; want the short label narrower", short.Bounds.Width, long.Bounds.Width)
	}
	if long.Bounds.X+long.Bounds.Width-short.Bounds.X > 600 {
		t.Fatalf("Tab strip spans %v, want it to hug its labels", long.Bounds.X+long.Bounds.Width-short.Bounds.X)
	}
}

// TestSettingsSubPageIsChosenByItsTabAndRemembered presses a tab of the strip,
// leaves the category and comes back, then restarts: the sub-page chosen is
// shown each time, at its top.
func TestSettingsSubPageIsChosenByItsTabAndRemembered(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	size := gfx.Size{Width: 1280, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	state.settingsScroll = 200
	hit := settingsSubTabHit(t, state, &canvas, settingsTabTerminalBehavior)
	canvas.Reset()
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	if got := state.settingsSubTab(); got != settingsTabTerminalBehavior {
		t.Fatalf("pressing the Behavior tab shows %v", got)
	}
	if state.settingsScroll != 0 {
		t.Fatalf("the new sub-page opened at %v, want its top", state.settingsScroll)
	}
	state.selectSettingsCategory(settingsGeneral)
	state.selectSettingsCategory(settingsTerminal)
	if got := state.settingsSubTab(); got != settingsTabTerminalBehavior {
		t.Fatalf("coming back to Terminal shows %v", got)
	}
	state.selectSettingsCategory(settingsBackup)
	state.selectSettingsTab(settingsTabBackupFile)
	state.save()

	restarted := newTestState(t, options)
	if got := restarted.settingsTabFor(settingsTerminal); got != settingsTabTerminalBehavior {
		t.Fatalf("after a restart Terminal shows %v", got)
	}
	if got := restarted.settingsTabFor(settingsBackup); got != settingsTabBackupFile {
		t.Fatalf("after a restart Backup shows %v", got)
	}
	if got := restarted.settingsTabFor(settingsAssistant); got != settingsTabAIProviders {
		t.Fatalf("after a restart the assistant shows %v, want its first sub-page", got)
	}
}

// Walking search results across sub-pages previews them without saving the
// previewed sub-page as the last choice; choosing a result saves it.
func TestSettingsSearchPreviewKeepsTheSavedSubPage(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalDisplay)
	size := gfx.Size{Width: 1280, Height: 800}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, state.messages.Tools.TabTitleRow)
	canvas.Reset()
	state.Paint(&canvas, size)
	index := -1
	for i := 0; i < state.settings.count; i++ {
		if state.settings.results[i].tab == settingsTabTerminalBehavior {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatalf("search found no Terminal Behavior row among %d results", state.settings.count)
	}
	state.previewSettingsResult(index)
	if got := state.settingsSubTab(); got != settingsTabTerminalBehavior {
		t.Fatalf("preview shows sub-page %v, want Behavior", got)
	}
	if got := state.savedSettingsTabs()["terminal"]; got != "" {
		t.Fatalf("preview saved Terminal sub-page %q, want the default", got)
	}
	if _, ok := state.settingsSubTabsSaved[settingsTerminal]; ok {
		t.Fatal("preview wrote the saved sub-page map")
	}
	state.openSettingsResult()
	if got := state.savedSettingsTabs()["terminal"]; got != "behavior" {
		t.Fatalf("opening the result saved Terminal sub-page %q, want behavior", got)
	}
}

// TestSettingsRestoreDefaultsResetsTheSubPageShown changes an option on two
// Terminal sub-pages and restores the defaults on one: only its option goes
// back.
func TestSettingsRestoreDefaultsResetsTheSubPageShown(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.terminalPad = padRoomy                     // Display
	state.terminalCopyOnSelect = true                // Input & clipboard
	state.terminalBellOff = true                     // Behavior
	state.history.tabCycle = !state.history.tabCycle // Completion & automation
	tabCycle := state.history.tabCycle
	state.selectSettingsTab(settingsTabTerminalInput)
	state.restoreSettingsDefaults(settingsTerminal, state.settingsSubTab())
	if state.terminalCopyOnSelect {
		t.Fatal("restoring Input & clipboard left copy on select on")
	}
	if state.terminalPad != padRoomy || !state.terminalBellOff || state.history.tabCycle != tabCycle {
		t.Fatalf("restoring Input & clipboard reset another sub-page: padding %v, bell off %v, tab cycle %v",
			state.terminalPad, state.terminalBellOff, state.history.tabCycle)
	}
	state.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalDisplay)
	if state.terminalPad == padRoomy {
		t.Fatal("restoring Display left the padding")
	}
}

// TestSettingsSearchOpensTheSubPageOfARow searches for a row of a sub-page the
// category is not on, and opens it: the category shows that sub-page, and the
// result says where the row is.
func TestSettingsSearchOpensTheSubPageOfARow(t *testing.T) {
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
	if got := state.settings.results[found].tab; got != settingsTabTerminalInput {
		t.Fatalf("the result is on %v, want Input & clipboard", got)
	}
	state.settings.selected = found
	want := state.settingsCategoryName(settingsTerminal) + " › " + state.settingsTabLabel(settingsTabTerminalInput)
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
	if state.settingsCategory != settingsTerminal || state.settingsSubTab() != settingsTabTerminalInput {
		t.Fatalf("Enter opened category %v sub-page %v", state.settingsCategory, state.settingsSubTab())
	}
	if !state.settings.declared.located {
		t.Fatalf("%q is not ringed on its sub-page", row)
	}
}

// TestSettingsSearchFindsEveryRowOnItsSubPage holds every index entry of a
// category with sub-pages to its sub-page: the row it names is painted there.
func TestSettingsSearchFindsEveryRowOnItsSubPage(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		state := newTestState(t, testOptions(t))
		state.setLanguage(language)
		state.localShellMenu.loaded = true
		state.Click(hitSettings)
		painted := map[settingsTab]map[string]bool{}
		for _, category := range []settingsCategory{settingsTerminal, settingsAssistant, settingsBackup} {
			state.selectSettingsCategory(category)
			for _, tab := range settingsTabsOf(category) {
				state.selectSettingsTab(tab)
				painted[tab] = map[string]bool{}
				routeTabs := []int{routeSettingsFailover}
				if tab == settingsTabAIRoutes {
					routeTabs = []int{routeSettingsFailover, routeSettingsSchedule, routeSettingsGeneral, routeSettingsHistory}
				}
				savedRouteTab := state.ai.routes.editor.tab
				for _, routeTab := range routeTabs {
					if tab == settingsTabAIRoutes {
						state.ai.routes.editor.tab = routeTab
					}
					var canvas gfx.Canvas
					state.Paint(&canvas, gfx.Size{Width: 1400, Height: 20000})
					for text := range settingsTexts(&canvas) {
						painted[tab][text] = true
					}
				}
				if tab == settingsTabAIRoutes {
					state.ai.routes.editor.tab = savedRouteTab
				}
			}
		}
		state.eachSettingsEntry(func(entry settingsEntry) {
			if len(settingsTabsOf(entry.category)) == 0 {
				return
			}
			if entry.tab == settingsTabNone {
				t.Errorf("%v: %q of category %d has no sub-page", language, entry.anchor, entry.category)
				return
			}
			if !painted[entry.tab][entry.anchor] {
				t.Errorf("%v: %q is not painted on %q", language, entry.anchor, state.settingsTabLabel(entry.tab))
			}
		})
	}
}

// TestSettingsModelSetupOpensTheProvidersSubPage leaves the assistant on
// another sub-page, then opens the model settings from the assistant: the
// providers are shown.
func TestSettingsModelSetupOpensTheProvidersSubPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	state.selectSettingsTab(settingsTabAISafety)
	state.selectSettingsCategory(settingsGeneral)
	state.openAIModelSettings()
	if state.settingsCategory != settingsAssistant || state.settingsSubTab() != settingsTabAIProviders {
		t.Fatalf("model settings opened category %v sub-page %v", state.settingsCategory, state.settingsSubTab())
	}
}

// TestSettingsSubPageShownSurvivesAReload has another window's change read
// back while this window shows a sub-page it did not save: it stays.
func TestSettingsSubPageShownSurvivesAReload(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	saved := state.snapshot()
	saved.SettingsTabs = map[string]string{"terminal": "assist"}
	state.restoreSettings(saved)
	if got := state.settingsSubTab(); got != settingsTabTerminalBehavior {
		t.Fatalf("a reload moved the page to %v", got)
	}
}

// TestSettingsSubPagesShortenOnANarrowPage paints Terminal on a page too
// narrow for the full names: the strip shows the short ones, and they fit.
func TestSettingsSubPagesShortenOnANarrowPage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 760, Height: 620})
	page := state.settings.declared
	texts := settingsTexts(&canvas)
	if texts[state.settingsTabLabel(settingsTabTerminalAssist)] || !texts[state.settingsTabShortLabel(settingsTabTerminalAssist)] {
		t.Fatalf("a narrow page shows the full names")
	}
	for _, text := range canvas.Texts() {
		for _, tab := range settingsTerminalTabs {
			if text.Value == state.settingsTabShortLabel(tab) && text.Bounds.X+text.Bounds.Width > page.headerRow.Rect().Right()+0.5 {
				t.Fatalf("%q runs past the page: %v", text.Value, text.Bounds)
			}
		}
	}
}

// TestSettingsSubPagesAreAListBesideADockedAssistant paints Terminal in the
// smallest window with the assistant docked beside it: the sub-pages are a
// list to choose from, which shows the one shown, and no tab is cut.
func TestSettingsSubPagesAreAListBesideADockedAssistant(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.ai.open = true
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 960, Height: 620})
	list, ok := hitByID(&canvas, hitSettingsTabSelect)
	if !ok {
		t.Fatal("a narrow page shows no list of sub-pages")
	}
	if list.Value != state.settingsTabLabel(settingsTabTerminalBehavior) {
		t.Fatalf("the list shows %q", list.Value)
	}
	for _, hit := range canvas.Hits() {
		if hit.Role == gfx.RoleTab && hit.Label == state.settingsTabShortLabel(settingsTabTerminalAssist) {
			t.Fatal("the strip is still shown beside the list")
		}
	}
}

// TestSettingsSubPageChosenInTheNarrowList picks a sub-page from the list a
// narrow page shows: the page shows it.
func TestSettingsSubPageChosenInTheNarrowList(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	state.ai.open = true
	state.selectSettingsCategory(settingsTerminal)
	size := gfx.Size{Width: 960, Height: 620}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	// The list's value is the shown sub-page; a pick writes the choice the
	// next declaration reads, as the Select does.
	state.settings.tabChoice = settingsTabTerminalAssist
	selectSettingsTabFromChoice(state)
	if got := state.settingsSubTab(); got != settingsTabTerminalAssist {
		t.Fatalf("the pick shows %v", got)
	}
}

// TestSettingsSubPagesOfOtherWindowsAreKept has another window's choice read
// back, then this window saves: the store keeps the other window's choice
// beside this window's own.
func TestSettingsSubPagesOfOtherWindowsAreKept(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.selectSettingsTab(settingsTabTerminalBehavior)
	saved := state.snapshot()
	saved.SettingsTabs = map[string]string{"terminal": "behavior", "backup": "file"}
	state.restoreSettings(saved)
	if got := state.savedSettingsTabs(); got["terminal"] != "behavior" || got["backup"] != "file" {
		t.Fatalf("the next save writes %v", got)
	}
}
