package workbench

import (
	"github.com/vivaui/viva/gfx"

	"github.com/vivaui/viva/ui"
)

// settingsTab is a sub-page of a settings category. Terminal, the assistant and
// Backup & sync hold more than one screen of rows, so they show one sub-page
// at a time under the page's title; the other categories have none.
type settingsTab int

const (
	settingsTabNone settingsTab = iota

	settingsTabTerminalDisplay
	settingsTabTerminalInput
	settingsTabTerminalBehavior
	settingsTabTerminalAssist

	settingsTabAIProviders
	settingsTabAIBehavior
	settingsTabAISafety

	settingsTabBackupSync
	settingsTabBackupScope
	settingsTabBackupFile
	settingsTabAIRoutes
)

// hitSettingsTabSelect names the list of sub-pages a page too narrow for the
// strip shows instead.
var hitSettingsTabSelect = tree.ID(settingsHits, "sub-page")

// settingsTabStripHeight is the strip of sub-pages under the page's title,
// with the line under its active tab.
const settingsTabStripHeight = float32(36)

// settingsTabStripGap is the room between the strip and the first group.
const settingsTabStripGap = float32(12)

// settingsTabPad is the room a tab of the strip leaves beside its label.
const settingsTabPad = float32(24)

var (
	settingsTerminalTabs = []settingsTab{settingsTabTerminalDisplay, settingsTabTerminalInput, settingsTabTerminalBehavior, settingsTabTerminalAssist}
	settingsAITabs       = []settingsTab{settingsTabAIProviders, settingsTabAIBehavior, settingsTabAISafety, settingsTabAIRoutes}
	settingsBackupTabs   = []settingsTab{settingsTabBackupSync, settingsTabBackupScope, settingsTabBackupFile}
)

// settingsTabsOf lists a category's sub-pages in their order, none for a
// category shown as one page.
func settingsTabsOf(category settingsCategory) []settingsTab {
	switch category {
	case settingsTerminal:
		return settingsTerminalTabs
	case settingsAssistant:
		return settingsAITabs
	case settingsBackup:
		return settingsBackupTabs
	}
	return nil
}

// settingsTabCategory is the category a sub-page belongs to.
func settingsTabCategory(tab settingsTab) (settingsCategory, bool) {
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		for _, of := range settingsTabsOf(category) {
			if of == tab {
				return category, true
			}
		}
	}
	return 0, false
}

// settingsTabKey is a sub-page's name in the saved state.
func settingsTabKey(tab settingsTab) string {
	switch tab {
	case settingsTabTerminalDisplay:
		return "display"
	case settingsTabTerminalInput:
		return "input"
	case settingsTabTerminalBehavior:
		return "behavior"
	case settingsTabTerminalAssist:
		return "assist"
	case settingsTabAIRoutes:
		return "routing"
	case settingsTabAIProviders:
		return "providers"
	case settingsTabAIBehavior:
		return "behavior"
	case settingsTabAISafety:
		return "safety"
	case settingsTabBackupSync:
		return "sync"
	case settingsTabBackupScope:
		return "scope"
	case settingsTabBackupFile:
		return "file"
	}
	return ""
}

// settingsCategoryKey is a category's name in the saved state's sub-pages.
func settingsCategoryKey(category settingsCategory) string {
	switch category {
	case settingsTerminal:
		return "terminal"
	case settingsAssistant:
		return "assistant"
	case settingsBackup:
		return "backup"
	}
	return ""
}

// settingsTabLabel is a sub-page's name as the strip shows it.
func (state *State) settingsTabLabel(tab settingsTab) string {
	m := state.messages
	switch tab {
	case settingsTabTerminalDisplay:
		return m.SettingsTabTerminalDisplay
	case settingsTabTerminalInput:
		return m.SettingsTabTerminalInput
	case settingsTabTerminalBehavior:
		return m.SettingsTabTerminalBehavior
	case settingsTabTerminalAssist:
		return m.SettingsTabTerminalAssist
	case settingsTabAIRoutes:
		return state.noteText("Routing", "AI 路由", "Маршрутизация")
	case settingsTabAIProviders:
		return m.SettingsTabAIProviders
	case settingsTabAIBehavior:
		return m.SettingsTabAIBehavior
	case settingsTabAISafety:
		return m.SettingsTabAISafety
	case settingsTabBackupSync:
		return m.SettingsTabBackupSync
	case settingsTabBackupScope:
		return m.SettingsTabBackupScope
	case settingsTabBackupFile:
		return m.SettingsTabBackupFile
	}
	return ""
}

// settingsTabShortLabel is a sub-page's name for a strip too narrow for its
// full one; the full name stays its accessible name and hint.
func (state *State) settingsTabShortLabel(tab settingsTab) string {
	m := state.messages
	switch tab {
	case settingsTabTerminalInput:
		return m.SettingsTabTerminalInputShort
	case settingsTabTerminalAssist:
		return m.SettingsTabTerminalAssistShort
	case settingsTabAIProviders:
		return m.SettingsTabAIProvidersShort
	case settingsTabAISafety:
		return m.SettingsTabAISafetyShort
	}
	return state.settingsTabLabel(tab)
}

// settingsTabFor is the sub-page a category shows: the one last chosen there,
// else its first.
func (state *State) settingsTabFor(category settingsCategory) settingsTab {
	tabs := settingsTabsOf(category)
	if len(tabs) == 0 {
		return settingsTabNone
	}
	if tab, ok := state.settingsSubTabs[category]; ok {
		for _, of := range tabs {
			if of == tab {
				return tab
			}
		}
	}
	return tabs[0]
}

// settingsSubTab is the sub-page the shown category shows.
func (state *State) settingsSubTab() settingsTab {
	return state.settingsTabFor(state.settingsCategory)
}

// previewSettingsTab shows a sub-page of the shown category without moving the
// page (the search result places it) and without remembering it: browsing
// search results must not change the saved choice. It reports whether the
// shown sub-page changed.
func (state *State) previewSettingsTab(tab settingsTab) bool {
	category, ok := settingsTabCategory(tab)
	if !ok || category != state.settingsCategory || state.settingsSubTab() == tab {
		return false
	}
	if state.settingsSubTabs == nil {
		state.settingsSubTabs = map[settingsCategory]settingsTab{}
	}
	state.ai.cfg.loginCheck = nil
	state.settingsSubTabs[category] = tab
	state.settings.tabChoice = tab
	state.settingsScroll = 0
	state.closeSettingsDemo()
	state.settings.pageMotion = gfx.Motion{}
	state.schemeBrowserOpen = false
	return true
}

// selectSettingsTab shows a sub-page of the shown category at its top and
// remembers it for the next visit. It reports whether the shown sub-page
// changed.
func (state *State) selectSettingsTab(tab settingsTab) bool {
	category, ok := settingsTabCategory(tab)
	if !ok || category != state.settingsCategory {
		return false
	}
	changed := state.previewSettingsTab(tab)
	tabs := settingsTabsOf(category)
	saved, hasSaved := state.settingsSubTabsSaved[category]
	upToDate := (hasSaved && saved == tab) || (!hasSaved && len(tabs) > 0 && tabs[0] == tab)
	if !upToDate {
		if state.settingsSubTabsSaved == nil {
			state.settingsSubTabsSaved = map[settingsCategory]settingsTab{}
		}
		state.settingsSubTabsSaved[category] = tab
		state.saveNavigation()
	}
	return changed
}

// savedSettingsTabs is the sub-pages last chosen, by category, for the saved
// state; a category on its first sub-page is left out. They are the last
// chosen in any window: this window's choices over those it read back.
func (state *State) savedSettingsTabs() map[string]string {
	var saved map[string]string
	for category, tab := range state.settingsSubTabsSaved {
		tabs := settingsTabsOf(category)
		if len(tabs) == 0 || tab == tabs[0] {
			continue
		}
		if saved == nil {
			saved = map[string]string{}
		}
		saved[settingsCategoryKey(category)] = settingsTabKey(tab)
	}
	return saved
}

// readSettingsTabs reads the sub-pages saved by savedSettingsTabs; a name
// this build does not know leaves its category on its first sub-page.
func readSettingsTabs(saved map[string]string) map[settingsCategory]settingsTab {
	var tabs map[settingsCategory]settingsTab
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		name, ok := saved[settingsCategoryKey(category)]
		if !ok || settingsCategoryKey(category) == "" {
			continue
		}
		for _, tab := range settingsTabsOf(category) {
			if settingsTabKey(tab) == name {
				if tabs == nil {
					tabs = map[settingsCategory]settingsTab{}
				}
				tabs[category] = tab
			}
		}
	}
	return tabs
}

// restoreSettingsTabs opens this window's categories on the sub-pages saved,
// at start.
func (state *State) restoreSettingsTabs(saved map[string]string) {
	state.settingsSubTabs = readSettingsTabs(saved)
	state.settingsSubTabsSaved = readSettingsTabs(saved)
}

// reloadSettingsTabs takes the sub-pages another window saved as what the
// next save writes, so a save of this window keeps them; the ones this
// window shows stay.
func (state *State) reloadSettingsTabs(saved map[string]string) {
	state.settingsSubTabsSaved = readSettingsTabs(saved)
}

// settingsTabStrip declares the strip of the shown category's sub-pages under
// the page's title, as an underlined row of tabs. Choosing one shows it.
func (page *settingsPage) settingsTabStrip() {
	state := page.state
	tabs := settingsTabsOf(state.settingsCategory)
	if len(tabs) == 0 {
		return
	}
	// The strip binds to a field of the state that lives across paints, so
	// its roving focus and its press are its own from one paint to the next.
	selectSettingsTabFromChoice(state)
	shown := state.settingsSubTab()
	state.settings.tabChoice = shown
	// The tabs are as wide as their own labels need, next to the page's left
	// edge, rather than sharing the page's width evenly: short names keep the
	// same padding as long ones. A page too narrow for the full names shows
	// the short ones.
	label := state.settingsTabLabel
	if !settingsTabStripFits(page, tabs, label) {
		label = state.settingsTabShortLabel
	}
	if !settingsTabStripFits(page, tabs, label) {
		// Not even the short names fit side by side, as beside a docked
		// assistant in a small window: the sub-pages are a list to choose
		// from, under their full names.
		ui.Select(&state.settings.tabChoice, tabs, state.settingsTabLabel, ui.WithID(hitSettingsTabSelect)).
			Label(state.settingsCategoryName(state.settingsCategory)).FillWidth().Height(32).MarginSides(2, 0, 2, 0)
	} else {
		ui.Tabs(&state.settings.tabChoice, tabs, label).Line().Fit().Height(settingsTabStripHeight)
	}
	if state.settings.tabChoice != shown {
		selectSettingsTabFromChoice(state)
		if canvas := ui.Canvas(); canvas != nil {
			canvas.RequestFrame()
		}
	}
}

// settingsTabStripFits reports whether the tabs fit side by side in the page:
// each label keeps settingsTabPad beside it, as the fitted strip does.
func settingsTabStripFits[T comparable](page *settingsPage, tabs []T, label func(T) string) bool {
	canvas := page.canvas()
	if canvas == nil {
		return true
	}
	var width float32
	for _, tab := range tabs {
		width += canvas.TextWidthWeight(label(tab), metrics.FontSizeM, gfx.WeightMedium) + settingsTabPad
	}
	return width <= page.width
}

// selectSettingsTabFromChoice shows the sub-page the strip or the list was
// set to: a Select writes its pick after the paint that declared it, so the
// next declaration takes it before it shows the page.
func selectSettingsTabFromChoice(state *State) {
	chosen := state.settings.tabChoice
	if category, ok := settingsTabCategory(chosen); ok && category == state.settingsCategory && chosen != state.settingsSubTab() {
		state.selectSettingsTab(chosen)
	}
}
