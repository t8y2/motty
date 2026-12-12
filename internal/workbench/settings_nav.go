package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

// The settings page is a list of categories on the left and one category's
// groups on the right, so a long page is never one long scroll.

type settingsCategory uint8

const (
	settingsGeneral settingsCategory = iota
	settingsLayout
	settingsAppearance
	settingsTerminal
	settingsConnection
	settingsFiles
	settingsAssistant
	settingsMCP
	settingsSecurity
	settingsBackup
	settingsShortcuts
	settingsAbout
	settingsCategoryCount
)

// settingsNavHits is the place of the controls this file paints.
var settingsNavHits = tree.Feature("settings-nav")

// hitSettingsCategoryList starts the ids of the category entries.
var hitSettingsCategoryList = tree.Sub(settingsNavHits, tree.Name("settings-category"))

// hitSettingsPageScroll and hitSettingsNavScroll name the two scrolling areas
// to the canvas's transitions: the wheel writes their targets, and the
// declaration asks what to lay out on the way there. Neither is a pointer
// target; the page's viewport names itself below.
var (
	hitSettingsPageScroll = tree.ID(settingsNavHits, "settings-page-scroll")
	hitSettingsNavScroll  = tree.ID(settingsNavHits, "settings-nav-scroll")
)

// hitSettingsViewport is the page's scroll viewport as a region: a press on the
// page's empty room gives it the keyboard, and the arrows and Home/End then page
// it, as the host form's body does. It is no Tab stop: the page keys work from
// any control of the page, and a region that draws no focus ring would be an
// invisible stop in the ring.
var hitSettingsViewport = tree.ID(settingsHits, "viewport")

// hitSettingsPageBar and hitSettingsNavBar name the bars of the two scrolling
// areas, so a handler or a test watches the one it means.
var (
	hitSettingsPageBar = tree.ID(settingsHits, "page-bar")
	hitSettingsNavBar  = tree.ID(settingsHits, "nav-bar")
)

const settingsNavWidthMax = float32(212)

// The category rows and section headings have fixed heights, so what it takes
// to reveal one is known without laying the list out.
const (
	settingsNavEntryHeight   = float32(31)
	settingsNavSectionHeight = float32(19)
	settingsNavEntryGap      = float32(2)
)

func (category settingsCategory) icon() uint8 {
	switch category {
	case settingsLayout:
		return iconPanelsTopLeft
	case settingsAppearance:
		return iconSun
	case settingsTerminal:
		return iconTerminal
	case settingsConnection:
		return iconLink
	case settingsFiles:
		return iconFolderOpen
	case settingsSecurity:
		return iconLock
	case settingsBackup:
		return iconArchive
	case settingsAssistant:
		return iconBot
	case settingsMCP:
		return iconPlug
	case settingsShortcuts:
		return iconKeyboard
	case settingsAbout:
		return iconInfo
	}
	return iconSettings
}

// settingsCategorySectionTitle returns the lightweight group heading painted
// immediately above the first category of each section, or "" for the rest.
func settingsCategorySectionTitle(m *i18n.Messages, category settingsCategory) string {
	switch category {
	case settingsGeneral:
		return m.Sections.NavBasics
	case settingsTerminal:
		return m.Sections.NavWorkbench
	case settingsAssistant:
		return m.Sections.NavIntelligence
	case settingsSecurity:
		return m.Sections.NavSystem
	}
	return ""
}

func settingsSectionHeadersBefore(category settingsCategory) int {
	switch {
	case category >= settingsSecurity:
		return 4
	case category >= settingsAssistant:
		return 3
	case category >= settingsTerminal:
		return 2
	default:
		return 1
	}
}

// settingsCategoryName is a category's name, in the list and as the page's title.
func (state *State) settingsCategoryName(category settingsCategory) string {
	m := state.messages.Tools
	switch category {
	case settingsLayout:
		return state.messages.Sections.CatLayout
	case settingsAppearance:
		return m.CatAppearance
	case settingsTerminal:
		return m.CatTerminal
	case settingsConnection:
		return m.CatConnection
	case settingsFiles:
		return m.CatFiles
	case settingsSecurity:
		return m.CatSecurity
	case settingsBackup:
		return m.CatBackup
	case settingsAssistant:
		return state.messages.AISettings.Title
	case settingsMCP:
		return m.CatMCP
	case settingsShortcuts:
		return state.messages.SettingsShortcuts
	case settingsAbout:
		return state.messages.About.Title
	}
	return m.CatGeneral
}

// openSettingsCategory opens settings on a category at its top. An open tab keeps
// its scroll, and selecting the category it already shows changes nothing, so
// the top is set here rather than left to either of them. Opening a category
// from elsewhere in the application leaves a search behind.
func (state *State) openSettingsCategory(category settingsCategory) {
	state.openSettings()
	state.clearSettingsSearch()
	state.settings.onlyModified = false
	state.selectSettingsCategory(category)
	state.settingsScroll = 0
}

func (state *State) selectSettingsCategory(category settingsCategory) bool {
	if category == settingsSecurity && state.settingsCategory != category && state.appProtection != nil {
		state.appProtection.supportChecked = false
	}
	if category >= settingsCategoryCount {
		return false
	}
	if localShellSettingVisible() && category == settingsTerminal && !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	if category == settingsFiles {
		state.refreshEditors()
	}
	state.settings.hostTagsDrawerOpen = false
	state.settings.syncScopeDrawerOpen = false
	if state.settingsCategory == category {
		return false
	}
	state.settingsCategory = category
	state.schemeBrowserOpen = false
	state.settingsScroll = 0
	state.settings.pageMotion = gfx.Motion{}
	state.settings.aboutCopied = false
	state.revealSettingsCategory()
	if category == settingsAssistant {
		state.aiSettingsOpened()
	}
	return true
}

// nav declares the category list: the page's title, the modified-items pill,
// the search box and one entry per category grouped under four lightweight
// section headings.
func (page *settingsPage) nav(width float32) {
	state := page.state
	view := &state.settings
	pal, m := state.pal, state.messages
	ui.Column().Width(width).FillHeight().Children(func() {
		ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).MarginSides(16, 12, 6, 18).Shrink(0).Children(func() {
			ui.Text(m.SettingsTitle).FontSize(18).Bold().Color(pal.text).LineHeight(26).Ellipsis()
			page.declareModifiedNavPill()
		})
		if !view.searchBound {
			view.searchField.Bind(&view.search)
			view.searchBound = true
		}
		if view.searchKey == nil {
			view.searchKey = func(event gfx.KeyEvent) gfx.EventResult {
				result, _ := state.settingsSearchKey(event)
				return result
			}
		}
		// The field takes the keys itself: a text field otherwise moves its own
		// caret on Up and Down, and the list below would never see them.
		// The box is kept while its words and whether it has a query to clear
		// stay the same; the field keeps its own text and caret.
		input := struct {
			placeholder, clear string
			query              bool
		}{m.Tools.SearchPlaceholder, m.SearchClear, view.search.RuneCount() > 0}
		ui.MemoOn(input, func() {
			field := ui.TextField(&view.searchField, m.Tools.SearchPlaceholder, m.Tools.SearchPlaceholder, ui.WithID(hitSettingsSearch)).
				Icon(lucideIcons[iconSearch]).FillWidth().Height(38).OnKey(view.searchKey)
			if view.search.RuneCount() > 0 {
				field = field.Action(lucideIcons[iconClose], m.SearchClear)
				if field.ActionClicked() {
					state.clearSettingsSearch()
				}
			}
		}).FillWidth().Height(38).MarginSides(0, 12, 12, 12).Shrink(0)
		// The box may have changed the results above; the list is declared after
		// it so the scroll can be clamped and laid out against what it holds now.
		searching := state.settingsSearching()
		navMax := max(view.navContent-view.navView, 0)
		if clamped := min(max(view.navScroll, 0), navMax); clamped != view.navScroll {
			view.navScroll = clamped
			view.navMotion = gfx.Motion{}
		}
		navShown := view.navScroll
		if canvas := ui.Canvas(); canvas != nil {
			navShown = canvas.Animate(hitSettingsNavScroll, 0, view.navScroll, view.navMotion)
		}
		view.navShown = min(navShown, navMax)
		page.navList = ui.ScrollAt(view.navShown).FillWidth().Grow(1).Basis(0).
			Scrollbars().ScrollbarSize(catalogBarGutter).
			ScrollbarIDs(hitSettingsNavBar, gfx.ID{}).ScrollbarLabels(m.SettingsTitle, "")
		page.navList.Children(func() {
			if searching {
				state.paintSettingsSearchResults(page)
				return
			}
			ui.Column().Gap(settingsNavEntryGap).MarginSides(0, 0, 4, 0).Shrink(0).Children(func() {
				for category := settingsCategory(0); category < settingsCategoryCount; category++ {
					if heading := settingsCategorySectionTitle(&m, category); heading != "" {
						ui.Row().Height(settingsNavSectionHeight).Shrink(0).MarginX(12).PadSides(2, 8, 0, 10).Items(ui.Center).Children(func() {
							ui.Text(heading).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.faint).LineHeight(16).Ellipsis()
						})
					}
					page.navEntry(hitSettingsCategoryList.At(int(category)), category.icon(), state.settingsCategoryName(category), !view.onlyModified && category == state.settingsCategory)
				}
			})
		})
	})
}

// revealSettingsCategory moves the category list so the chosen category is in
// view, using the room the list had when it was last painted.
func (state *State) revealSettingsCategory() {
	if state.settingsSearching() {
		return
	}
	view := &state.settings
	view.navMotion = gfx.Motion{} // a reveal is a jump, not a wheel
	if view.navView <= 0 {
		return
	}
	headers := float32(settingsSectionHeadersBefore(state.settingsCategory))
	top := float32(state.settingsCategory)*(settingsNavEntryHeight+settingsNavEntryGap) +
		headers*(settingsNavSectionHeight+settingsNavEntryGap)
	bottom := top + settingsNavEntryHeight
	if state.settingsCategory == settingsGeneral {
		top = 0
	}
	switch {
	case top < view.navScroll:
		view.navScroll = top
	case bottom > view.navScroll+view.navView:
		view.navScroll = bottom - view.navView
	}
	view.navScroll = max(view.navScroll, 0)
}

// navEntry declares one entry of the list: it fills while it is the one shown or
// under the pointer, and its icon and name are brighter then.
func (page *settingsPage) navEntry(id gfx.ID, icon uint8, label string, active bool) {
	pal := page.state.pal
	hovered := page.canvas().Hovered() == id
	foreground, background := pal.muted, gfx.Color{}
	switch {
	case active:
		foreground, background = pal.text, pal.surfaceHot
	case hovered:
		foreground, background = pal.text, pal.surfaceSoft
	}
	entry := ui.Row().Height(settingsNavEntryHeight).Shrink(0).MarginX(12).PadSides(0, 8, 0, 12).Gap(10).Items(ui.Center).Radius(radius.control).Background(background)
	page.hitOn(entry, id, label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: active})
	entry.Children(func() {
		ui.Icon(lucideIcons[icon]).Color(foreground)
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(foreground).LineHeight(22).Grow(1).Ellipsis()
	})
}
