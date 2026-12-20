package workbench

import (
	"slices"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The settings page is a list of categories on the left and one category's
// groups on the right, so a long page is never one long scroll.

type settingsCategory uint8

// Category numbers are stored in settings_nav. Keep them independent of display order.
const (
	settingsGeneral       settingsCategory = 0
	settingsAppearance    settingsCategory = 1
	settingsTerminal      settingsCategory = 2
	settingsConnection    settingsCategory = 3
	settingsFiles         settingsCategory = 4
	settingsSecurity      settingsCategory = 5
	settingsBackup        settingsCategory = 6
	settingsAssistant     settingsCategory = 7
	settingsMCP           settingsCategory = 8
	settingsShortcuts     settingsCategory = 9
	settingsAbout         settingsCategory = 10
	settingsCategoryCount                  = settingsAbout + 1
)

const (
	sectionTerminalDisplay  = "TerminalDisplay"
	sectionTerminalInput    = "TerminalInput"
	sectionTerminalBehavior = "TerminalBehavior"
	sectionTerminalAssist   = "TerminalAssist"
	sectionAIProviders      = "AIProviders"
	sectionAIBehavior       = "AIBehavior"
	sectionAISafety         = "AISafety"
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

const (
	settingsNavWidthDefault = float32(240)
	settingsSplitWidth      = float32(8)
	settingsNavWidthMin     = float32(180)
	settingsNavWidthMax     = float32(360)
)

// The category rows are a fixed height, so what it takes to reveal one is known
// without laying the list out.
const (
	settingsNavCompactWidth = float32(220)
	settingsNavMargin       = float32(12)
	settingsNavPadLeft      = float32(12)
	settingsNavPadRight     = float32(8)
	settingsNavChildHeight  = float32(30)
	settingsNavIndent       = float32(20)
	settingsNavArrowRoom    = float32(22)
	settingsNavEntryHeight  = float32(36)
	settingsNavEntryGap     = float32(4)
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
	{settingsSecurity, settingsBackup},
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
	state.settings.pageMotion = gfx.Motion{}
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
	view := &state.settings
	setSettingsTarget(view, "", false, false)
	view.expanded = category != settingsAbout
	view.branch, view.groupKey, view.folded = "", "", ""
	view.revealGroup = false
	view.lastPageOffset, view.visibleGroup = 0, ""
	if state.settingsCategory == category {
		return false
	}
	state.settingsCategory = category
	state.schemeBrowserOpen = false
	state.settingsScroll = 0
	state.settings.pageMotion = gfx.Motion{}
	state.settings.aboutCopied = false
	state.ai.cfg.mcpPortError = false
	state.closeSettingsDemo()
	state.revealSettingsCategory()
	if category == settingsAssistant {
		state.aiSettingsOpened()
	}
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
	page.navArea = ui.Column().Width(width).FillHeight()
	page.navArea.Children(func() {
		ui.Text(m.SettingsTitle).FontSize(19).Bold().Color(pal.text).LineHeight(28).MarginSides(26, 8, 10, 22).Shrink(0)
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
			content = max(content, settingsNavListHeight())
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
		page.navList.MarginSides(0, 0, 12, 0)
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
						active := category == state.settingsCategory
						expanded := active && view.expanded && !state.settingsSheetShown()
						page.navRows = append(page.navRows, settingsNavItem{id: id, expanded: expanded})
						label := state.settingsCategoryName(category)
						entry := page.navEntry(id, category.icon(), gfx.Bitmap{}, label, "", false, active)
						page.hitOn(entry, id, label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: active, Expandable: true, Expanded: expanded, Hint: label})
						entry.Children(func() {
							settingsDisclosure(expanded, pal.muted)
						})
						if expanded {
							page.directory = ui.Column().FillWidth().Shrink(0)
						}
					}
				}
			})
		})
		page.navAbout(width)
	})
}

// navAbout declares About at the foot of the column, under a line and outside
// the scroll, so it is in reach however long the list is. It shows the
// application's icon in the color chosen for it, and says when a new version
// is out. The whole foot is the entry's target: the scrolled list ends at its
// top, and no entry hidden under it takes a press there.
func (page *settingsPage) navAbout(width float32) {
	state := page.state
	pal := state.pal
	id := hitSettingsCategoryList.At(int(settingsAbout))
	page.navRows = append(page.navRows, settingsNavItem{id: id})
	label, active := state.settingsCategoryName(settingsAbout), state.settingsCategory == settingsAbout
	tag := ""
	if state.updateIndicatorVisible() {
		tag = state.messages.About.NewVersion
	}
	foot := ui.Column().FillWidth().Shrink(0).PadY(8)
	page.navFoot = foot
	page.area = areaNavFoot
	defer func() { page.area = areaNav }()
	page.hitOn(foot, id, label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: active, Hint: tag})
	foot.Children(func() {
		ui.Divider().Background(withAlpha(pal.line, 0.8)).MarginSides(-8, 0, 8, 0)
		page.navEntry(id, 0, state.iconColor.previewBitmap(), label, tag, !page.navTagFits(width, label, tag), active)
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
	if shorter && view.declared.activeNavRow.Valid() {
		view.revealGroup = true
	}
	focused := canvas.Focused()
	if !shorter || state.settingsSearching() {
		return
	}
	page := &view.declared
	if area, rect, ok := state.settingsControlPlace(canvas, page, focused); ok && area == areaNav && settingsRevealIn(page.navList, rect, &view.navScroll) {
		view.navMotion = gfx.Motion{}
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
	room := width - 2*settingsNavMargin - settingsNavPadLeft - settingsNavPadRight - settingsNavIconSize - settingsNavEntryIconGap - settingsNavTagGap
	need := canvas.TextWidthWeight(label, metrics.FontSizeM, gfx.WeightMedium) +
		canvas.TextWidthWeight(tag, metrics.FontSizeS, gfx.WeightMedium) + 2*settingsNavTagPad
	return need <= room
}

// settingsNavRow shares selection, hover and keyboard focus styling at every depth.
func settingsNavRow(page *settingsPage, id gfx.ID, active, expanded bool) (ui.Box, gfx.Color) {
	pal, canvas := page.state.pal, page.canvas()
	fg, bg := pal.muted, gfx.Color{}
	switch {
	case active:
		fg, bg = pal.text, pal.surfaceHot
	case canvas != nil && canvas.Hovered() == id:
		fg, bg = pal.text, pal.surfaceSoft
	case expanded:
		fg = pal.text
	}
	row := ui.Row().Shrink(0).MarginX(settingsNavMargin).Items(ui.Center).Radius(radius.control).Background(bg)
	if canvas != nil && canvas.FocusVisible() == id {
		row.Stroke(1.5, withAlpha(pal.focus, 0.5))
	}
	return row, fg
}

// navEntry declares one entry of the list and returns it, for the caller to
// make the target: it fills while it is the one shown or under the pointer, and
// its icon and name are brighter then. A picture, when it has one, stands in
// for the icon; a tag, when it has one, sits at the entry's end, as a dot when
// compact. The caller records the target with the page's controls.
func (page *settingsPage) navEntry(id gfx.ID, icon uint8, picture gfx.Bitmap, label, tag string, compact, active bool) ui.Box {
	pal := page.state.pal
	entry, foreground := settingsNavRow(page, id, active, false)
	gap := settingsNavEntryIconGap
	if picture.Width == 0 && page.navWidth < settingsNavCompactWidth {
		gap = 6
	}
	entry.Height(settingsNavEntryHeight).PadSides(0, settingsNavPadRight, 0, settingsNavPadLeft).Gap(gap)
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

// settingsNavItem ties a visible hit to this layout's group, independent of its position.
type settingsNavItem struct {
	id       gfx.ID
	group    *settingsNavGroup
	expanded bool
}

// settingsNavIndex ignores stale focus and clicks on rows no longer visible.
func settingsNavIndex(rows []settingsNavItem, id gfx.ID) int {
	return slices.IndexFunc(rows, func(row settingsNavItem) bool { return row.id == id })
}

// settingsNavGroup records one visible card and its optional parent section.
type settingsNavGroup struct {
	section, title, key string
	card                ui.Box
}

var (
	hitSettingsGroup  = tree.Sub(settingsNavHits, tree.Name("settings-group"))
	hitSettingsBranch = tree.Sub(settingsNavHits, tree.Name("settings-branch"))
	hitSettingsSplit  = tree.ID(settingsNavHits, "resize")
)

// settingsDisclosure draws the direction of an expandable row.
func settingsDisclosure(open bool, color gfx.Color) {
	icon := iconChevronRight
	if open {
		icon = iconChevronDown
	}
	ui.Icon(lucideIcons[icon]).Size(14, 14).Color(color).Shrink(0)
}

// paintSettingsDirectory fills the selected category's slot once its cards are known.
func paintSettingsDirectory(page *settingsPage) {
	if !page.directory.Valid() {
		return
	}
	view := &page.state.settings
	page.area = areaNav
	// Insert the late-declared children directly after their category.
	pos := settingsNavIndex(page.navRows, hitSettingsCategoryList.At(int(page.state.settingsCategory))) + 1
	page.directory.Children(func() {
		for i, group := range page.groupsNav {
			if group.section != "" {
				if i == 0 || group.section != page.groupsNav[i-1].section {
					settingsDirectoryRow(page, pos, i, settingsBranchLabel(page.state, group.section), true)
					pos++
				}
				if view.branch != group.section {
					continue
				}
			}
			settingsDirectoryRow(page, pos, i, group.title, false)
			pos++
		}
	})
	page.area = areaPage
}

// settingsDirectoryRow draws a section or a leaf in the navigation scroll.
func settingsDirectoryRow(page *settingsPage, pos, index int, label string, branch bool) {
	view := &page.state.settings
	group := &page.groupsNav[index]
	scope, key := hitSettingsGroup, group.key
	active := view.groupKey == group.key
	indent := settingsNavIndent + settingsNavArrowRoom
	if branch {
		scope, key = hitSettingsBranch, group.section
		active = view.branch == "" && view.folded == group.section && view.groupKey != ""
		indent = settingsNavIndent
	} else if group.section != "" {
		indent += 16
	}
	if page.navWidth < settingsNavCompactWidth {
		indent -= settingsNavPadLeft
	}
	// The keys come from the fixed settings schema, never from user input.
	if view.navTokens == nil {
		view.navTokens = make(map[string]int)
	}
	token, ok := view.navTokens[key]
	if !ok {
		token = len(view.navTokens)
		view.navTokens[key] = token
	}
	id := scope.At(token)
	expanded := branch && view.branch == group.section
	page.navRows = slices.Insert(page.navRows, pos, settingsNavItem{id, group, expanded})
	row, fg := settingsNavRow(page, id, active, expanded)
	row.Height(settingsNavChildHeight).PadSides(0, settingsNavPadRight, 0, indent)
	if active {
		page.activeNavRow = row
	}
	page.hitOn(row, id, label, gfx.HitOptions{Role: gfx.RoleMenuItem, Selected: active, Expandable: branch, Expanded: expanded, Hint: label})
	row.Children(func() {
		if branch {
			ui.Row().Width(settingsNavArrowRoom).FillHeight().Items(ui.Center).Children(func() { settingsDisclosure(expanded, fg) })
		}
		ui.Text(label).FontSize(metrics.FontSizeS).Color(fg).LineHeight(20).Grow(1).Ellipsis()
	})
}

// savedSettingsNav keeps the user's last explicit choices independent of translations.
type savedSettingsNav struct {
	Width     float32          `json:"width,omitempty"`
	Category  settingsCategory `json:"category,omitempty"`
	Collapsed bool             `json:"collapsed,omitempty"`
	Branch    string           `json:"branch,omitempty"`
}

// validSettingsNav drops a stale branch without changing another window's live selection.
func validSettingsNav(nav savedSettingsNav) savedSettingsNav {
	if nav.Category >= settingsCategoryCount {
		nav.Category = settingsGeneral
	}
	if nav.Category == settingsAbout {
		nav.Collapsed = false
	}
	switch nav.Branch {
	case sectionTerminalDisplay, sectionTerminalInput, sectionTerminalBehavior, sectionTerminalAssist:
		if nav.Category != settingsTerminal {
			nav.Branch = ""
		}
	case sectionAIProviders, sectionAIBehavior, sectionAISafety:
		if nav.Category != settingsAssistant {
			nav.Branch = ""
		}
	default:
		nav.Branch = ""
	}
	return nav
}

// rememberSettingsNav records clicks without writing on every scroll frame.
func rememberSettingsNav(state *State) {
	v := &state.settings
	next := savedSettingsNav{v.navPrefs.Width, state.settingsCategory, state.settingsCategory != settingsAbout && !v.expanded, v.branch}
	if next != v.navPrefs {
		v.navPrefs = next
		state.save()
	}
}

// settingsBranchLabel translates a stored branch key in the current language.
func settingsBranchLabel(state *State, section string) string {
	m := &state.messages
	switch section {
	case sectionTerminalDisplay:
		return m.SettingsSectionTerminalDisplay
	case sectionTerminalInput:
		return m.SettingsSectionTerminalInput
	case sectionTerminalBehavior:
		return m.SettingsSectionTerminalBehavior
	case sectionTerminalAssist:
		return m.SettingsSectionTerminalAssist
	case sectionAIProviders:
		return m.SettingsSectionAIProviders
	case sectionAIBehavior:
		return m.SettingsSectionAIBehavior
	case sectionAISafety:
		return m.SettingsSectionAISafety
	}
	return ""
}

// settingsDirectoryWidth preserves the preferred width when the window shrinks.
func settingsDirectoryWidth(state *State, span float32) float32 {
	v := &state.settings
	if v.splitShown > 0 && v.split.Pos != v.splitShown {
		v.navPrefs.Width = min(max(v.split.Pos, settingsNavWidthMin), settingsNavWidthMax)
		v.splitDirty = true
	}
	if v.splitDirty && !v.split.Dragging() {
		v.splitDirty = false
		state.after(state.save)
	}
	width := v.navPrefs.Width
	if width == 0 {
		width = min(settingsNavWidthDefault, span*0.26)
	}
	limit := span - settingsNarrowArea - settingsSplitWidth
	if limit <= settingsNavWidthMin {
		v.splitShown = 0
		return min(settingsNavWidthMin, max(span*0.26, 150))
	}
	width = min(max(width, settingsNavWidthMin), settingsNavWidthMax, limit)
	v.split.Pos, v.splitShown = width, width
	return width
}

// selectSettingsGroup follows the page while respecting a manually folded section.
func selectSettingsGroup(view *settingsUI, group *settingsNavGroup) {
	view.groupKey, view.branch = group.key, group.section
	if group.section == view.folded {
		view.branch = ""
	}
	view.revealGroup = true
}

// followSettingsDirectory tracks the first visible group unless a jump owns the scroll.
func followSettingsDirectory(canvas *gfx.Canvas, page *settingsPage) {
	view := &page.state.settings
	scroll := page.scroll.ScrollState()
	moved := scroll.Offset != view.lastPageOffset
	view.lastPageOffset = scroll.Offset
	if !page.directory.Valid() || len(page.groupsNav) == 0 {
		view.jumpLocked, view.revealGroup = false, false
		view.visibleGroup = ""
		return
	}
	// A filter or expanding card can move the top group without moving the scroll bar.
	index := 0
	if scroll.Offset >= scroll.Max() && scroll.Max() > 0 {
		index = len(page.groupsNav) - 1
	} else {
		top := page.scroll.Rect().Y + settingsGroupGap
		for i := 1; i < len(page.groupsNav) && page.groupsNav[i].card.Rect().Y <= top; i++ {
			index = i
		}
	}
	group := page.groupsNav[index]
	// Keep a clicked group selected when the page cannot scroll it to the top.
	changed := view.visibleGroup != group.key && (view.groupKey != "" || scroll.Offset > 0)
	removed := view.groupKey != "" && !page.activeNavRow.Valid()
	view.visibleGroup = group.key
	if scroll.Dragging() {
		view.jumpLocked = false
	}
	if view.jumpLocked {
		if !page.anchored && scroll.Offset == page.state.settingsScroll {
			view.jumpLocked = false
		}
	} else if (moved || changed || removed) && view.groupKey != group.key {
		selectSettingsGroup(view, &group)
		canvas.RequestFrame()
		return
	}
	// Search and startup choose their group after this frame's rows were declared.
	if view.revealGroup && !page.anchored {
		view.revealGroup = false
		if !page.activeNavRow.Valid() {
			return
		}
		if settingsRevealIn(page.navList, page.activeNavRow.Rect(), &view.navScroll) {
			view.navMotion = gfx.Motion{}
			canvas.RequestFrame()
		}
	}
}

// settingsNavigationKey walks the visible tree in display order and opens its nodes.
func settingsNavigationKey(state *State, event gfx.KeyEvent) (gfx.EventResult, bool) {
	id := event.Target
	root, branch := id.Scope() == hitSettingsCategoryList, id.Scope() == hitSettingsBranch
	if event.Release || event.Modifiers != 0 || (!root && !branch && id.Scope() != hitSettingsGroup) {
		return gfx.EventResult{}, false
	}
	rows := state.settings.declared.navRows
	i := settingsNavIndex(rows, id)
	if i < 0 {
		return gfx.EventResult{}, false
	}
	result := gfx.EventResult{Handled: true, Repaint: true, FocusVisible: true}
	switch event.Key {
	case gfx.KeyEnter, gfx.KeySpace:
		if !event.Repeat {
			state.clickSettingsCategory(id)
		}
		return result, true
	case gfx.KeyHome:
		result.Focus = rows[0].id
	case gfx.KeyEnd:
		result.Focus = rows[len(rows)-1].id
	case gfx.KeyUp:
		result.Focus = rows[max(0, i-1)].id
	case gfx.KeyDown:
		result.Focus = rows[min(len(rows)-1, i+1)].id
	case gfx.KeyRight:
		if rows[i].expanded && i+1 < len(rows) {
			result.Focus = rows[i+1].id
		} else if branch || root && id != hitSettingsCategoryList.At(int(settingsAbout)) {
			state.clickSettingsCategory(id)
		}
	case gfx.KeyLeft:
		if rows[i].expanded {
			state.clickSettingsCategory(id)
		} else if !root {
			for j := i - 1; j >= 0; j-- {
				parent := rows[j].id
				if parent.Scope() == hitSettingsCategoryList || !branch && parent.Scope() == hitSettingsBranch {
					result.Focus = parent
					break
				}
			}
		}
	default:
		return gfx.EventResult{}, false
	}
	return result, true
}
