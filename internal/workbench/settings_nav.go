package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The settings page is a list of categories on the left and one category's
// groups on the right, so a long page is never one long scroll.

type settingsCategory uint8

const (
	settingsGeneral settingsCategory = iota
	settingsAppearance
	settingsTerminal
	settingsConnection
	settingsFiles
	settingsSecurity
	settingsBackup
	settingsAssistant
	settingsMCP
	settingsShortcuts
	settingsUpdates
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

const settingsNavWidthMax = float32(252)

// The category rows are a fixed height, so what it takes to reveal one is known
// without laying the list out.
const (
	settingsNavEntryHeight = float32(36)
	settingsNavEntryGap    = float32(4)
	// settingsNavDividerRoom is a divider between two groups of the list: a line
	// with room above and below it, on top of the list's own gaps.
	settingsNavDividerRoom = float32(9)
	settingsNavIconSize    = float32(18)
	// The entry's icon sits a gap from its name; a tag sits closer, and its
	// words have a little padding of their own.
	settingsNavEntryIconGap = float32(12)
	settingsNavTagGap       = float32(6)
	settingsNavTagPad       = float32(6)
)

// settingsNavGroups is the order the list shows the categories in: what the
// application looks like and how it is driven, the work in the terminal and
// its files, the assistant, then the user's data. A line parts the groups; they
// carry no names, since the entries already say what they hold. About is not in
// the scrolling list: it stays at the foot of the column, under every group.
// The order is the list's alone; the categories keep their values, which the
// search and the saved state refer to.
var settingsNavGroups = [...][]settingsCategory{
	{settingsGeneral, settingsAppearance, settingsShortcuts},
	{settingsTerminal, settingsConnection, settingsFiles},
	{settingsAssistant, settingsMCP},
	{settingsSecurity, settingsBackup, settingsUpdates},
}

// settingsNavEntryTop is where a category's entry starts in the scrolling list,
// and false for About, which is not in it. The entries and dividers are fixed
// heights, so it is known without laying the list out.
func settingsNavEntryTop(category settingsCategory) (float32, bool) {
	top := float32(0)
	for group, entries := range settingsNavGroups {
		if group > 0 {
			top += settingsNavDividerRoom + settingsNavEntryGap
		}
		for _, entry := range entries {
			if entry == category {
				return top, true
			}
			top += settingsNavEntryHeight + settingsNavEntryGap
		}
	}
	return 0, false
}

// settingsNavListHeight is the height of the whole category list, which the
// scroll is clamped to when the list comes back from a search: the content the
// last paint measured was the results'.
func settingsNavListHeight() float32 {
	last := settingsNavGroups[len(settingsNavGroups)-1]
	top, _ := settingsNavEntryTop(last[len(last)-1])
	return top + settingsNavEntryHeight + 8
}

func (category settingsCategory) icon() uint8 {
	switch category {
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
	case settingsUpdates:
		return iconRefresh
	case settingsAbout:
		return iconInfo
	}
	return iconSettings
}

// settingsCategoryName is a category's name, in the list and as the page's title.
func (state *State) settingsCategoryName(category settingsCategory) string {
	m := state.messages.Tools
	switch category {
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
	case settingsUpdates:
		return m.CatUpdates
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
	if category != state.settingsCategory {
		state.closeSettingsSheet()
		state.clearShortcutFilter()
	}
	if localShellSettingVisible() && category == settingsTerminal && !state.localShellMenu.loaded {
		state.refreshLocalShells()
	}
	if category == settingsFiles {
		state.refreshEditors()
	}
	if category == settingsGeneral {
		state.jmsHandlerQueried = false
	}
	if state.settingsCategory == category {
		return false
	}
	state.settingsCategory = category
	state.schemeBrowserOpen = false
	state.settingsScroll = 0
	state.settings.locateFollow = false // a search's row is followed on its own page only
	state.settings.pageMotion = gfx.Motion{}
	state.settings.aboutCopied = false
	state.closeSettingsDemo()
	state.revealSettingsCategory()
	state.aiSettingsOpened()
	return true
}

// nav declares the category list: the page's title, the search box and one entry
// per category, in a column of the given width. The entries live in a scroll of
// their own: with enough categories the list is taller than the window, and it
// must stay usable however short the window is. While a query is up the same
// scroll holds the matches instead of the categories.
func (page *settingsPage) nav(width float32) {
	state := page.state
	view := &state.settings
	pal, m := state.pal, state.messages
	page.area = areaNav
	defer func() { page.area = areaPage }()
	page.navArea = ui.Column().Width(width).FillHeight().EllipsisTooltip(true).EllipsisTooltipOn(ui.TooltipRight)
	page.navArea.Children(func() {
		ui.Text(m.SettingsTitle).FontSize(19).Bold().Color(pal.text).LineHeight(28).MarginSides(26, 8, 10, 22).Shrink(0).Ellipsis()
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
		content := view.navContent
		if !searching {
			content = settingsNavListHeight()
		}
		navMax := max(content-view.navView, 0)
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
			ui.Column().Gap(settingsNavEntryGap).MarginSides(0, 0, 8, 0).Shrink(0).Children(func() {
				for group, entries := range settingsNavGroups {
					if group > 0 {
						ui.Divider().Background(withAlpha(pal.line, 0.8)).MarginSides(4, 24, 4, 24)
					}
					for _, category := range entries {
						id := hitSettingsCategoryList.At(int(category))
						label := state.settingsCategoryName(category)
						tag, compact := "", false
						if category == settingsUpdates && state.updateIndicatorVisible() {
							tag = state.messages.About.NewVersion
							compact = !page.navTagFits(width, label, tag)
						}
						page.hitOn(page.navEntry(id, category.icon(), gfx.Bitmap{}, label, tag, compact, category == state.settingsCategory), id,
							label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: category == state.settingsCategory, Hint: tag})
					}
				}
			})
		})
		page.navAbout()
	})
}

// navAbout declares About at the foot of the column, under a line and outside
// the scroll, so it is in reach however long the list is. It shows the
// application's icon in the color chosen for it. The whole foot is the entry's
// target: the scrolled list ends at its top, and no entry hidden under it takes
// a press there.
func (page *settingsPage) navAbout() {
	state := page.state
	pal := state.pal
	id := hitSettingsCategoryList.At(int(settingsAbout))
	label, active := state.settingsCategoryName(settingsAbout), state.settingsCategory == settingsAbout
	foot := ui.Column().FillWidth().Shrink(0).PadY(8)
	page.navFoot = foot
	page.area = areaNavFoot
	defer func() { page.area = areaNav }()
	page.hitOn(foot, id, label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: active})
	foot.Children(func() {
		ui.Divider().Background(withAlpha(pal.line, 0.8)).MarginSides(-8, 0, 8, 0)
		page.navEntry(id, 0, state.iconColor.previewBitmap(), label, "", false, active)
	})
}

// revealSettingsCategory moves the category list so the chosen category is in
// view, using the room the list had when it was last painted. The list holds
// search results instead while a query is up, so there is nothing to reveal.
func (state *State) revealSettingsCategory() {
	if state.settingsSearching() {
		return
	}
	view := &state.settings
	view.navMotion = gfx.Motion{} // a reveal is a jump, not a wheel
	if view.navView <= 0 {
		return
	}
	if top, listed := settingsNavEntryTop(state.settingsCategory); listed {
		state.revealSettingsNavEntry(top)
	}
}

// followSettingsNavFocus keeps the entry the focus is on in view when the list
// gets shorter under it, as a window made smaller does; bringing the entry into
// view as the focus arrives is followSettingsFocus's. The focus counts whether
// it shows a ring or not: a press or a closed popup puts it back without one.
// A list that shrinks to nothing has no room to reveal in, so the height it
// gets back is measured against the last one it had.
func (state *State) followSettingsNavFocus(canvas *gfx.Canvas) {
	view := &state.settings
	if view.navView <= 0 {
		return
	}
	shorter := view.navFocusView > 0 && view.navView < view.navFocusView
	view.navFocusView = view.navView
	focused := canvas.Focused()
	if !shorter || state.settingsSearching() || focused.Scope() != hitSettingsCategoryList {
		return
	}
	if top, listed := settingsNavEntryTop(settingsCategory(uint32(item(focused)))); listed && state.revealSettingsNavEntry(top) {
		canvas.RequestFrame()
	}
}

// revealSettingsNavEntry moves the category list so the entry starting at top is
// whole in view, and reports whether that moved the list.
func (state *State) revealSettingsNavEntry(top float32) bool {
	view := &state.settings
	if view.navView <= 0 {
		return false
	}
	before := view.navScroll
	bottom := top + settingsNavEntryHeight
	switch {
	case top < view.navScroll || view.navView < settingsNavEntryHeight:
		// An entry taller than the list shows its top.
		view.navScroll = top
	case bottom > view.navScroll+view.navView:
		view.navScroll = bottom - view.navView
	}
	view.navScroll = max(view.navScroll, 0)
	if view.navScroll != before {
		view.navMotion = gfx.Motion{}
		return true
	}
	return false
}

// navTagFits reports whether a tag leaves an entry of the column's width room
// for its name. Where it would not, the entry shows a dot for it instead, and
// the words stay the entry's hint.
func (page *settingsPage) navTagFits(width float32, label, tag string) bool {
	canvas := page.canvas()
	if tag == "" || canvas == nil {
		return true
	}
	// The entry's margins and padding, the picture and its gap, and the
	// narrower gap before the tag; the tag's own padding is in need.
	room := width - 24 - 20 - settingsNavIconSize - settingsNavEntryIconGap - settingsNavTagGap
	need := canvas.TextWidthWeight(label, metrics.FontSizeM, gfx.WeightMedium) +
		canvas.TextWidthWeight(tag, metrics.FontSizeS, gfx.WeightMedium) + 2*settingsNavTagPad
	return need <= room
}

// navEntry declares one entry of the list and returns it, for the caller to
// make the target: it fills while it is the one shown or under the pointer, and
// its icon and name are brighter then. A picture, when it has one, stands in
// for the icon; a tag, when it has one, sits at the entry's end, as a dot when
// compact. The caller records the target with the page's controls.
func (page *settingsPage) navEntry(id gfx.ID, icon uint8, picture gfx.Bitmap, label, tag string, compact, active bool) ui.Box {
	pal := page.state.pal
	canvas := page.canvas()
	hovered := canvas != nil && canvas.Hovered() == id
	foreground, background := pal.muted, gfx.Color{}
	switch {
	case active:
		foreground, background = pal.text, pal.surfaceHot
	case hovered:
		foreground, background = pal.text, pal.surfaceSoft
	}
	entry := ui.Row().Height(settingsNavEntryHeight).Shrink(0).MarginX(12).PadSides(0, 8, 0, 12).Gap(settingsNavEntryIconGap).Items(ui.Center).Radius(radius.control).Background(background)
	if canvas != nil && canvas.FocusVisible() == id {
		entry = entry.Stroke(1.5, withAlpha(pal.focus, 0.5))
	}
	entry.Children(func() {
		if picture.Width > 0 {
			ui.Image(picture).Size(settingsNavIconSize, settingsNavIconSize).Shrink(0)
		} else {
			ui.Icon(lucideIcons[icon]).Color(foreground)
		}
		ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(foreground).LineHeight(22).Grow(1).Ellipsis()
		switch {
		case tag != "" && compact:
			// The dot is only a mark: the entry's own hint names the tag, under
			// the pointer as the window's tooltip and to assistive technology.
			ui.Row().Size(8, 8).Shrink(0).Radius(4).Background(pal.success).MarginSides(0, 0, 0, settingsNavTagGap-settingsNavEntryIconGap)
		case tag != "":
			ui.Badge(tag).Height(20).PadX(settingsNavTagPad).PadY(0).Items(ui.Center).Radius(10).Shrink(0).
				MarginSides(0, 0, 0, settingsNavTagGap-settingsNavEntryIconGap).
				Background(withAlpha(pal.success, 0.14)).Children(func() {
				ui.Text(tag).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.success)
			})
		}
	})
	return entry
}
