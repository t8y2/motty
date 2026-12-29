package workbench

import (
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
)

// Settings use a centered column of titled sections with hairline dividers.
// The regular row height is a minimum so translated labels can wrap.
const (
	settingsColumnMax = float32(760)
	settingsRowHeight = float32(51)
	settingsRowPadX   = float32(2)
	settingsGroupGap  = float32(24)
	// The row's own padding completes the 12px indent below its heading.
	settingsGroupInset = float32(12) - settingsRowPadX
	settingsDescLines  = 2
	// settingsChangedMarkWidth is how wide the stripe is that marks a row whose
	// option is not its default, and settingsChangedMarkInset how far into the
	// row it sits.
	settingsChangedMarkWidth = float32(3)
	settingsChangedMarkInset = float32(3)
	// settingsValueMax caps how wide the value a row names is drawn before it is
	// cut: a long font family must not push the row's own name out of the card.
	settingsValueMax = float32(180)
	// settingsChoiceMax is the largest number of options a choice row offers.
	settingsChoiceMax = 5
	// settingsWordsMin is the room a row's name and explanation need beside its
	// control; a row that would leave them less puts the control under them.
	settingsWordsMin = float32(150)
	// settingsNarrowArea is the width of the content beside the category list
	// below which the page's side margins shrink to half.
	settingsNarrowArea = float32(480)
)

// settingsNavWidth keeps the category list compact while leaving room for
// the localized labels and the new-version badge.
func settingsNavWidth(width float32, language i18n.Language) float32 {
	nav := max(width*0.26, 150)
	switch language {
	case i18n.Chinese, i18n.TraditionalChinese:
		return min(nav, 214)
	case i18n.Russian:
		// Only borrow extra space if the page can keep its full margins.
		return min(max(nav, width-settingsNarrowArea-1), 252)
	default:
		return min(nav, 224)
	}
}

// settingsPageMargin is the page's margin on each side: a narrow window (the
// assistant open beside the settings) keeps the room for the rows.
func settingsPageMargin(areaWidth float32) float32 {
	if areaWidth < settingsNarrowArea {
		return 16
	}
	return min(48, max(32, areaWidth*0.06))
}

// settingsControlKind is how a recorded control is painted.
type settingsControlKind uint8

const (
	controlHit            settingsControlKind = iota // the slot is a pointer target
	controlWordSeparators                            // the terminal's word-selection separators
	controlSwatches                                  // a strip of round color dots
	controlLabel                                     // the words of a row, which label the control beside them
	controlLogo                                      // the product wordmark in a slot
)

// settingsControl is one control of the page, recorded while the page is
// declared and painted into its slot once the page has been laid out: a flex
// frame paints when it ends, and the keyboard visits controls in the order they
// are painted, so everything interactive is painted here, in the order the page
// declares it. The arrays are copies, so a record holds no pointer into the
// section that made it, and the records live in slices the page reuses.
type settingsControl struct {
	kind     settingsControlKind
	slot     ui.Box
	id       gfx.ID
	label    string
	on       bool
	disabled bool
	style    aiButtonStyle
	hit      gfx.HitOptions
	// first and count name the control's swatches in the page's arena.
	first, count int
	// area is the part of the page the control lies in: its paint and its hit
	// are clipped to that part, so a row scrolled under the fixed header takes
	// no press from it.
	area settingsControlArea
}

// settingsControlArea names which part of the page a control belongs to.
type settingsControlArea uint8

const (
	areaPage    settingsControlArea = iota // the scrolling column of groups
	areaNav                                // the category column and the search results
	areaHeader                             // the fixed title row
	areaNavFoot                            // About, fixed under the category list
)

// settingsPage declares the settings page. The sections call group and the row
// methods inside it; every control they name is recorded in the state and painted
// by paintSettingsControls after the page has ended.
type settingsPage struct {
	state *State
	// scroll is the column of groups, whose content height the wheel clamps to.
	scroll ui.Box
	// width is the available column width, excluding the indent inside a titled group.
	width float32
	// rowHeight is the height of the rows of the groups being declared.
	rowHeight float32
	// controlWidth, when set, is the width of the buttons of an action row.
	controlWidth float32
	// choiceOptions is scratch room for the labels of one choice row, reused
	// between rows so measuring them allocates nothing.
	choiceOptions [settingsChoiceMax]components.SegmentOption
	hasRow        bool // whether the next row needs a divider
	opened        int  // groups declared so far
	// navList is the scrolling column of categories, whose height and content
	// say how far the list can be scrolled.
	navList ui.Box

	// anchor is what the search result being opened asked to scroll to, once the
	// declaration has met it; anchorShift is the room above it that the scroll
	// leaves. locateBox is the same kind of match for the ring the search draws
	// while a result is chosen.
	anchor      ui.Box
	anchored    bool
	anchorShift float32
	locateBox   ui.Box
	located     bool
	// anchors, when set, collects every row and group name the page offers to
	// the search, so a test can hold the search index to what is painted;
	// anchorOrder, when set, collects them in the order they are painted.
	anchors     map[string]bool
	anchorOrder *[]string
	// anchorAs, when set, is the name the next rows offer the search in place
	// of their own: for a row named by what it holds rather than by words.
	anchorAs string
	// unanchored rows are not the place a search opens: a table that only
	// shows what keys do, whose names repeat the settings that change them.
	unanchored bool
	// demo, when set, is the demo of the next row declared; demoRow is the
	// open demo's row.
	demo    settingsDemo
	demoRow ui.Box
	// demoHint is an extra line under the next demo row's name, for a row
	// whose explanation changes with its value: a demo row hides its
	// description, but this hint is still shown while it is set.
	demoHint string
	// demoBody is the open demo panel's body, for where the panel lies.
	demoBody ui.Box

	// area is where the controls being declared lie. navArea is the whole
	// category column, title and search field included; headerRow is the fixed
	// title row above the scroll.
	area               settingsControlArea
	navArea, headerRow ui.Box
	// navFoot is the fixed foot of the category column, which holds About.
	navFoot ui.Box

	// keys are the saved fields the row declared next edits; changed holds the
	// options of this page the saved state holds away from the defaults, and
	// marked the rows that show one, for the stripe painted after the layout.
	keys    []string
	changed []string
	marked  []markedRow
}

// markedRow is a row the page marks, with the words it names: the stripe paints
// from the box, and the words say which row changed to a reader and to a test.
type markedRow struct {
	row   ui.Box
	label string
}

// The room above the page's title and below its last group. The title row
// stands above the scroll; settingsHeaderHeight is that row with its margins:
// the top room, the 34px title line and the 30px below it.
const (
	settingsPageTop      = float32(38)
	settingsPageBottom   = float32(28)
	settingsHeaderHeight = settingsPageTop + 34 + 30
)

// settingsHeaderHeightOf is the fixed header of a category's page: the title
// row, and the strip of its sub-pages under it when it has them.
func settingsHeaderHeightOf(category settingsCategory) float32 {
	if len(settingsTabsOf(category)) > 0 {
		return settingsHeaderHeight + settingsTabStripHeight + settingsTabStripGap
	}
	return settingsHeaderHeight
}

// settingsWorkspacePart names the settings content's container in the workbench
// page. The page declares it at the section workspace's rectangle, so the
// category list, the page's scroll and every control they name are the
// workbench's: its keyboard, pointer, wheel and text routing reach them, and the
// settings need no page of their own.
const settingsWorkspacePart = "settings-workspace"

// settingsWorkspaceBounds is the rectangle the shell gives the section
// workspace, less its border: the settings content fills it. The shell lays that
// slot out with flex; this is the same rectangle, computed before the page has
// been laid out so the settings can be declared in it.
func (state *State) settingsWorkspaceBounds(window gfx.Rect) gfx.Rect {
	chrome := &state.chrome
	left := state.toolbarDockSideReserveFor(true, false) + state.sectionCardLeft() + chrome.shellCardAssistant
	return gfx.Rect{
		X:      left,
		Y:      windowBarHeight,
		Width:  max(window.Width-left-chrome.shellCardRight, 0),
		Height: max(window.Height-windowBarHeight-state.toolbarDockBottomReserve(false)-state.sectionCardBottom(), 0),
	}.Inset(gfx.All(workspaceBorder))
}

// declareSettingsWorkspace declares the settings content in the workbench page:
// the category list on the left and the scrolling column of groups on the right,
// inside a container the page names by Part at the workspace slot. The page then
// owns the scrolls, the Choices and the controls they name.
func (state *State) declareSettingsWorkspace(cardRadius float32) {
	view := &state.settings
	bounds := state.settingsWorkspaceBounds(ui.PageBounds())
	// The header stands above the scroll, so the scroll has the rest: its own
	// height, not the workspace's, bounds the page's offset.
	header := settingsHeaderHeightOf(state.settingsCategory)
	view.pageView = max(bounds.Height-header, 0)
	maxScroll := max(state.settingsContent-view.pageView, 0)
	if clamped := min(max(state.settingsScroll, 0), maxScroll); clamped != state.settingsScroll {
		state.settingsScroll = clamped
		view.pageMotion = gfx.Motion{} // a correction, not a wheel gesture
	}
	// The wheel wrote a target; the page lays out a value on its way there.
	// Animate keeps that value between paints, and the motion the wheel left in
	// the view is what carries it frame after frame: passing it again with the
	// same target changes nothing. A programmatic jump clears it, so the next
	// paint lands at once. Without a frame clock (tests, static previews)
	// Animate returns the target, so those paint the settled position.
	pageShown := state.settingsScroll
	if canvas := ui.Canvas(); canvas != nil {
		pageShown = canvas.Animate(hitSettingsPageScroll, 0, state.settingsScroll, view.pageMotion)
	}
	view.pageShown = min(pageShown, maxScroll)

	pal := state.pal
	navWidth := settingsNavWidth(bounds.Width, state.language)
	areaWidth := max(bounds.Width-navWidth-1, 0)
	title := state.settingsCategoryName(state.settingsCategory)

	view.controls, view.actions, view.colors = view.controls[:0], view.actions[:0], view.colors[:0]
	state.takeSettingsSheetFocus()
	view.pictures = view.pictures[:0]
	// What this page's Restore button would put back, which is also what its rows
	// mark: the page's options the saved state holds away from the defaults.
	view.changedKeys = view.changedKeys[:0]
	if defaults, ok := settingsDefaultsFor(state.settingsCategory, state.settingsSubTab()); ok {
		for _, key := range state.changedSettings {
			name, _, _ := strings.Cut(key, ".")
			if slices.Contains(defaults.fields, name) {
				view.changedKeys = append(view.changedKeys, key)
			}
		}
	}
	margin := settingsPageMargin(areaWidth)
	page := settingsPage{state: state, width: min(settingsColumnMax, max(areaWidth-2*margin, 0)), rowHeight: settingsRowHeight, anchors: view.anchors, anchorOrder: view.anchorOrder, changed: view.changedKeys}
	// The search's results are built in the category list, before the page:
	// they need to know now whether the models' rows stack at this width,
	// whichever category is shown.
	state.noteAIModelsStacked(&page)
	// The wheel in settings.go owns the targets; each area starts at the value
	// the page shows on the way to one, and the paint clamps the target
	// afterwards.
	// Settings is a sibling of the workspace slot. Clip its contents to
	// the inner edge of the card so the navigation fill respects its corners.
	ui.Part(settingsWorkspacePart)
	content := ui.Stack().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height)
	content.Radius(max(cardRadius-workspaceBorder, 0)).Clip().Children(func() {
		ui.Row().Fill().Children(func() {
			page.nav(navWidth)
			ui.Column().Width(1).FillHeight().Background(withAlpha(pal.line, 0.8))
			// The header and the scroll share one viewport region: a press on the
			// fixed title row is the viewport's as much as the scrolling room is.
			ui.Column().Grow(1).Basis(0).FillHeight().
				HitWith(hitSettingsViewport, title, gfx.HitOptions{Role: gfx.RoleGroup, SkipTab: true}).Children(func() {
				if state.settingsSheetShown() {
					state.declareSettingsSheet(margin)
					return
				}
				// The title and the page-wide actions stay put while the groups
				// scroll beneath them, so a quick wheel to either end does not
				// carry them away and back.
				page.headerRow = ui.Row().FillWidth().Height(header).Shrink(0).Justify(ui.Center)
				page.headerRow.Children(func() {
					ui.Column().FillWidth().MaxWidth(settingsColumnMax).MarginSides(settingsPageTop, margin, 0, margin).Children(func() {
						page.area = areaHeader
						page.header(title)
						// A category of sub-pages shows them under its title, in
						// the header, so they stay in reach while the page scrolls.
						page.settingsTabStrip()
						page.area = areaPage
					})
				})
				// The page draws its own bar, while the press on the page's empty
				// room is the viewport's: the arrows and Home/End page it from there.
				page.scroll = ui.ScrollAt(view.pageShown).Grow(1).Basis(0).FillWidth().Items(ui.Center).
					Scrollbars().ScrollbarSize(catalogBarGutter).
					ScrollbarIDs(hitSettingsPageBar, gfx.ID{}).ScrollbarLabels(title, "")
				page.scroll.Children(func() {
					ui.Column().FillWidth().MaxWidth(settingsColumnMax).MarginSides(0, margin, settingsPageBottom, margin).Children(func() {
						state.paintSettingsCategory(&page)
					})
				})
			})
		})
	})
	view.declared = page
	// The complete color collection is a Drawer of this same page, over the
	// quick picks; it takes the page's pointer, keyboard and wheel while open.
	if state.settingsCategory == settingsTerminal && state.modal == modalNone && state.schemeBrowserOpen {
		state.declareSchemeDrawer()
	}
}

// paintSettingsDetails paints what the settings declared into its slots once the
// workbench page has laid it out: the controls recorded during the declaration,
// the scroll offsets the layout settled, and the scroll a search result asked
// for. The page itself already painted the cards and the scrolling columns.
func (state *State) paintSettingsDetails(canvas *gfx.Canvas) {
	view := &state.settings
	page := &view.declared
	if state.settingsSheetShown() {
		// A sheet covers the page, which was not declared: it keeps the scroll
		// it had, for Back. The category list beside it is laid out as ever.
		view.navContent, view.navView = page.navList.Content(), page.navList.Rect().Height
		view.navRect = page.navList.Rect()
		state.followSettingsNavFocus(canvas)
		if focused := canvas.Focused(); focused != view.pageFocus {
			view.pageFocus = focused
			if area, target, ok := state.settingsControlPlace(canvas, page, focused); ok && area == areaNav {
				settingsRevealIn(page.navList, target, &view.navScroll)
			}
		}
		state.adoptSettingsBarDrag(canvas, page.navList, &view.navScroll, &view.navMotion)
		state.paintSettingsControls(canvas)
		// The ▶s are under the sheet: a hover on one has nothing to open.
		view.demoHover.pending = settingsDemoNone
		return
	}
	state.settingsContent = page.scroll.Content()
	state.followSettingsFocus(canvas, page)
	// The scroll's own height, once laid out, is the room the page shows.
	if room := page.scroll.Rect().Height; room > 0 {
		view.pageView = room
	}
	view.navContent, view.navView = page.navList.Content(), page.navList.Rect().Height
	view.navRect = page.navList.Rect()
	state.followSettingsNavFocus(canvas)
	if shorter := view.navView < view.navShownView; shorter && view.selected >= 0 && state.settingsSearching() {
		// A window that got shorter may have hidden the chosen result that was
		// in view; one the reader scrolled away from stays away.
		top := float32(view.selected) * settingsNavResultStep()
		wasShown := top >= view.navScroll && top+settingsNavResultHeight() <= view.navScroll+view.navShownView
		if wasShown && top+settingsNavResultHeight() > view.navScroll+view.navView {
			view.reveal = true
		}
	}
	view.navShownView = view.navView
	if view.reveal {
		// The results changed under the chosen one; the list now knows how
		// tall they are, and the next paint shows it scrolled to it.
		view.reveal = false
		state.revealSettingsResult()
		canvas.RequestFrame()
	}
	// The layout clamps an area to its content. That correction belongs to the
	// target, not to the animated value the paint laid out: writing the shaken
	// value back would stop the motion part way. A clamp the user did not ask
	// for lands on the next paint.
	if maxScroll := max(state.settingsContent-view.pageView, 0); state.settingsScroll > maxScroll {
		state.settingsScroll = maxScroll
		view.pageMotion = gfx.Motion{}
		canvas.RequestFrame()
	}
	if maxNav := max(view.navContent-view.navView, 0); view.navScroll > maxNav {
		view.navScroll = maxNav
		view.navMotion = gfx.Motion{}
		canvas.RequestFrame()
	}
	// A press on a bar moved the area's own offset, which the page owns and
	// would otherwise overwrite from its target on the next declaration: take
	// the offset the pointer gave it, so the thumb and the page stay together.
	if state.adoptSettingsBarDrag(canvas, page.scroll, &state.settingsScroll, &view.pageMotion) {
		view.locateFollow = false // the reader moved the page off the preview
	}
	state.adoptSettingsBarDrag(canvas, page.navList, &view.navScroll, &view.navMotion)
	state.paintSettingsControls(canvas)
	state.paintSettingsChanged(canvas, page)
	state.settingsDemoPlaced(canvas, page)
	state.settingsDemoHovered(canvas)

	// The offset the rows were laid out at: a page that got shorter has it
	// clamped below the one the declaration asked for, a bar dragged this
	// frame has already moved the scroll's own offset past it, and the layout
	// rounds it to place the rows, so a glide's fractions must not read as a
	// row that moved.
	shown := float32(math.Round(float64(page.scroll.N().Scroll)))
	if page.anchored {
		view.jump = ""
		// Asked to scroll to a setting: it is known where it is now that the page
		// is laid out; one more paint shows the page there. The row sits at the
		// offset the layout settled, which is clamped to this category's content:
		// a jump from a deeper page of another category asked for more than this
		// page has, and measuring from that would leave the row under the header.
		contentY := page.anchor.Rect().Y - page.scroll.Rect().Y + shown
		state.settingsScroll = settingsAnchorScroll(page, contentY, page.anchorShift)
		view.pageMotion = gfx.Motion{}
		view.jumped = true
		view.locateTop, view.locateShift, view.locateFollow = contentY, page.anchorShift, true
	} else if view.locateFollow && page.located {
		// A result being previewed, or opened with Enter, follows its row while
		// the reader leaves the page where the search put it: rows coming or
		// going above it, as a provider's models arriving do, or a window made
		// shorter, would otherwise take it out of view. Moving the page
		// themselves, or going to another category, ends that.
		row, viewport := page.locateBox.Rect(), page.scroll.Rect()
		contentY := row.Y - viewport.Y + shown
		// Rows above it came or went, or an edge cuts it: it is placed where
		// the search put it. One taller than the view, or at the end of the
		// page, stays where placing it puts it.
		moved := math.Abs(float64(contentY-view.locateTop)) > 0.5
		cut := row.Y < viewport.Y-0.5 || row.Bottom() > viewport.Bottom()+0.5
		view.locateTop = contentY
		if next := settingsAnchorScroll(page, contentY, view.locateShift); (moved || cut) && math.Abs(float64(next-shown)) > 0.5 {
			state.settingsScroll = next
			view.pageMotion = gfx.Motion{}
			view.jumped = true
		}
	}
	if view.jumped {
		view.jumped = false
		canvas.RequestFrame()
	}
	// The ring is drawn over the settled page: a paint that is still on its way
	// to the anchor would ring the row where it is about to leave.
	state.paintSettingsLocate(canvas, page)
}

// followSettingsFocus brings the control the keyboard's focus moved to into
// view, in the page's column or in the category list. Both scrolls own their
// offsets (ScrollAt), so the framework's own reveal would be overwritten by the
// next declaration, and the framework cannot place a Choice's segment it
// scrolled away. A focus that has not moved is left where the reader scrolled,
// and a wheel or a bar drag while one is being brought into view ends it. A
// dialog, the colors drawer or an open dropdown keeps its focus to itself.
func (state *State) followSettingsFocus(canvas *gfx.Canvas, page *settingsPage) {
	view := &state.settings
	focused := canvas.Focused()
	if focused != view.pageFocus {
		view.pageFocus = focused
		// The keyboard's focus is brought into view, as the framework does; a
		// control the pointer focused is where the pointer is already. The
		// scroll areas themselves hold no control to show.
		_, _, _, visible := canvas.Interaction()
		view.revealing = visible && !focused.IsZero() && focused != hitSettingsViewport && focused != hitSettingsPageBar
	}
	if !view.revealing {
		return
	}
	if state.modal != modalNone || state.schemeBrowserOpen || !canvas.TrappedFocusScope().IsZero() {
		view.revealing = false
		return
	}
	area, target, ok := state.settingsControlPlace(canvas, page, focused)
	if !ok {
		view.revealing = false
		return
	}
	switch area {
	case areaPage:
		ok = settingsRevealIn(page.scroll, target, &state.settingsScroll)
		view.pageMotion = gfx.Motion{}
		if ok {
			view.locateFollow = false // the focus took the page off the preview
		}
	case areaNav:
		ok = settingsRevealIn(page.navList, target, &view.navScroll)
		view.navMotion = gfx.Motion{}
	default:
		ok = false
	}
	if !ok {
		// In view, at the end of the scroll, or not in either scroll.
		view.revealing = false
		return
	}
	canvas.RequestFrame()
}

// settingsRevealIn moves *target so that the control at rect, as this paint
// laid it out in the scroll area, is inside the area's view, and reports
// whether it moved it. rect is the whole control, the part the scroll hid
// included, or a zero-size point on the edge the control went out by.
func settingsRevealIn(area ui.Box, rect gfx.Rect, target *float32) bool {
	if !area.Valid() {
		return false
	}
	view := area.Rect()
	scroll := area.ScrollState()
	shown := scroll.Offset
	const room = 8
	next := shown
	switch {
	case rect.Height <= 0 && rect.Y <= view.Y:
		next = shown - settingsRowHeight
	case rect.Height <= 0 && rect.Y >= view.Y+view.Height:
		next = shown + settingsRowHeight
	case rect.Y < view.Y+room:
		next = shown - (view.Y + room - rect.Y)
	case rect.Y+rect.Height > view.Y+view.Height-room:
		next = shown + min(rect.Y+rect.Height-(view.Y+view.Height-room), rect.Y-(view.Y+room))
	}
	next = min(max(next, 0), scroll.Max())
	if next == shown {
		return false
	}
	*target = next
	return true
}

// settingsControlPlace is which scroll the focused control lies in and where
// this paint laid it out. The page's own record keeps the whole control, the
// part a scroll hid too, and the area it was declared in; a label shares its
// switch's identity but is not the control, so it is skipped. A framework
// control (a Choice's segment, a Select) is found by its hit, which a scroll
// cuts to the part it leaves in view, inside one of the two scrolls.
func (state *State) settingsControlPlace(canvas *gfx.Canvas, page *settingsPage, id gfx.ID) (settingsControlArea, gfx.Rect, bool) {
	for index := range state.settings.controls {
		if control := &state.settings.controls[index]; control.id == id && control.kind != controlLabel {
			return control.area, control.slot.Rect(), true
		}
	}
	rect, ok := canvas.HitBounds(id)
	if !ok {
		return 0, gfx.Rect{}, false
	}
	inside := func(area ui.Box) bool {
		if !area.Valid() {
			return false
		}
		view := area.Rect()
		return rect.X >= view.X && rect.X < view.X+view.Width && rect.Y >= view.Y && rect.Y <= view.Y+view.Height
	}
	switch {
	case inside(page.scroll):
		return areaPage, rect, true
	case inside(page.navList):
		return areaNav, rect, true
	}
	return 0, gfx.Rect{}, false
}

// settingsAnchorScroll is the page offset that shows a row whose content top is
// contentY below the fixed header, with the room above it the matched element
// leaves; it is clamped to what the category's content allows.
func settingsAnchorScroll(page *settingsPage, contentY, shift float32) float32 {
	return min(max(contentY-settingsPageTop-8-shift, 0), page.scroll.ScrollState().Max())
}

// adoptSettingsBarDrag takes the offset a press on one of the page's bars gave
// its scroll area, for a page that keeps its own offsets: without it the next
// declaration would put the bar back where the page was. A drag is the reader's
// own placement, so it lands at once rather than as a wheel's glide.
//
// It reports whether the drag moved the area.
func (state *State) adoptSettingsBarDrag(canvas *gfx.Canvas, area ui.Box, target *float32, motion *gfx.Motion) bool {
	if !area.Valid() {
		return false
	}
	bar := area.ScrollState()
	if !bar.Dragging() || bar.Offset == *target {
		return false
	}
	*target = bar.Offset
	*motion = gfx.Motion{}
	state.settings.revealing = false
	canvas.RequestFrame()
	return true
}

// paintSettingsControls paints the controls the page recorded into their slots,
// in the order they were declared.
func (state *State) paintSettingsControls(canvas *gfx.Canvas) {
	page := &state.settings.declared
	open, area := false, areaPage
	for index := range state.settings.controls {
		control := &state.settings.controls[index]
		rect := control.slot.Rect()
		// The layout has ended, and with it the scroll's own clip: these paints
		// would otherwise reach over the fixed header, and a hit declared there
		// after the header's buttons would take their press.
		if !open || control.area != area {
			if open {
				canvas.Unclip()
			}
			if control.area == areaHeader || control.area == areaNavFoot {
				canvas.Clip(page.areaRect(control.area))
			} else {
				// A scroll's clip: a control scrolled out of view stays a stop of
				// the keyboard, which followSettingsFocus then brings into view.
				canvas.ClipScroll(page.areaRect(control.area), 0)
			}
			open, area = true, control.area
		}
		switch control.kind {
		case controlHit:
			canvas.HitWithOptions(control.id, rect, control.label, control.hit)
		case controlLabel:
			canvas.HitLabel(control.id, rect, control.label, control.disabled)
		case controlWordSeparators:
			state.paintWordSeparatorsInput(canvas, rect)
		case controlSwatches:
			// The dots are the drawing: a strip of circles a pitch apart.
			for slot, color := range state.settings.colors[control.first : control.first+control.count] {
				canvas.Rounded(gfx.Rect{X: rect.X + float32(slot)*swatchPitch, Y: rect.Y, Width: swatchSize, Height: swatchSize}, swatchSize/2, color)
			}
		case controlLogo:
			state.paintLockup(canvas, rect)
		}
	}
	if open {
		canvas.Unclip()
	}
}

// paintSettingsChanged marks every row whose option is not its default with a
// stripe down its left edge. The stripe is cut where the row leaves the page's
// viewport, the way the search's ring is, so a row scrolled half out of sight
// marks only the half that shows.
func (state *State) paintSettingsChanged(canvas *gfx.Canvas, page *settingsPage) {
	if len(page.marked) == 0 {
		return
	}
	viewport, ink := page.scroll.Rect(), withAlpha(state.pal.accent, 0.8)
	for _, marked := range page.marked {
		rect := marked.row.Rect()
		top, bottom := max(rect.Y+10, viewport.Y), min(rect.Bottom()-10, viewport.Bottom())
		if rect.Width <= 0 || bottom <= top {
			continue
		}
		canvas.Rounded(gfx.Rect{X: rect.X + settingsChangedMarkInset, Y: top, Width: settingsChangedMarkWidth, Height: bottom - top},
			settingsChangedMarkWidth/2, ink)
	}
}

// areaRect is the rectangle a control of the area may paint and be hit in.
func (page *settingsPage) areaRect(area settingsControlArea) gfx.Rect {
	switch area {
	case areaNav:
		// Every control recorded for the nav lies in its scrolling list; the
		// search field above it paints and takes its own hit.
		return page.navList.Rect()
	case areaHeader:
		return page.headerRow.Rect()
	case areaNavFoot:
		return page.navFoot.Rect()
	}
	return page.scroll.Rect()
}

// header is the page's title and, for a category with a page-wide action, that
// action against the right edge.
func (page *settingsPage) header(title string) {
	pal := page.state.pal
	row := ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Gap(10).MarginSides(0, 0, 30, 0)
	row.Children(func() {
		ui.Text(title).FontSize(22).Bold().Color(pal.text).LineHeight(34).Ellipsis().EllipsisTooltip(true)
		switch page.state.settingsCategory {
		case settingsGeneral, settingsAppearance, settingsTerminal, settingsConnection, settingsFiles:
			// The stripe is the signal: the button names no count it does not draw.
			label := page.state.messages.SettingsRestoreDefaults
			ui.Button(label).Icon(lucideIcons[iconHistory]).Outline().Hit(hitSettingsRestoreDefaults, label).Shrink(0).Height(32).FontSize(metrics.FontSizeM - 1)
		case settingsShortcuts:
			messages := page.state.messages
			hasGlobal := page.state.options.SetGlobalToggleShortcut != nil && page.state.globalToggleChoice.Valid()
			page.headerButtons(
				components.ButtonAction{ID: hitShortcutClearAll, Label: messages.ShortcutsClearAll, Variant: components.ButtonDefault, Disabled: !page.state.shortcuts.anyBound() && !hasGlobal},
				components.ButtonAction{ID: hitShortcutReset, Label: messages.ShortcutsReset, Variant: components.ButtonDefault},
			)
		}
	})
}

// headerButtons are the page-wide actions in the title row. They are recorded
// like a row's buttons, so the keyboard reaches them and the page paints them in
// place.
func (page *settingsPage) headerButtons(actions ...components.ButtonAction) {
	slot := ui.Row().Height(34).Shrink(0).Items(ui.Center).Justify(ui.End)
	page.buttons(slot, false, actions...)
}

// canvas is the page's canvas: a control paints from it and a label is measured
// with it. Reading it from the Frame is not declaring layout.
func (page *settingsPage) canvas() *gfx.Canvas { return ui.Canvas() }

func (state *State) paintSettingsCategory(page *settingsPage) {
	switch state.settingsCategory {
	case settingsGeneral:
		state.paintGeneralSettings(page)
	case settingsAppearance:
		state.paintAppearanceSettings(page)
	case settingsTerminal:
		state.paintTerminalSettings(page)
	case settingsConnection:
		state.paintConnectionSettings(page)
	case settingsFiles:
		state.paintFilesSettings(page)
	case settingsSecurity:
		state.paintSecuritySettings(page)
	case settingsBackup:
		state.paintBackupSettings(page)
	case settingsAssistant:
		state.paintAISettings(page)
	case settingsMCP:
		state.paintMCPSettings(page)
	case settingsShortcuts:
		state.paintShortcutSettings(page)
	case settingsUpdates:
		state.paintUpdatesSettings(page)
	case settingsAbout:
		state.paintAboutSettings(page)
	}
}

func (state *State) paintGeneralSettings(page *settingsPage) {
	messages := state.messages
	page.groups(func() {
		page.group(messages.SettingsSecLanguage, func() {
			page.editing("language")
			settingsChoiceRow(page, messages.SettingsLanguage, "", &state.language, settingsLanguageChoices[:], state.settingsLanguageLabel,
				func() { state.languageChosen = true; state.applyLanguage(); state.save() },
				func() {
					if !state.languageChosen {
						state.languageChosen = true
						state.save()
					}
				})
			// The choice shows the interface in effect; choosing the other one asks
			// first, so the row only moves once the switch is confirmed.
			terminalOnly := state.terminalOnly
			page.editing("terminal_only")
			settingsChoiceRow(page, messages.SettingsInterface, "", &terminalOnly, settingsInterfaceChoices[:], state.settingsInterfaceLabel,
				func() { state.chooseTerminalOnly(terminalOnly) }, nil)
		})
		page.group(messages.SettingsSecStartExit, func() {
			if state.options.StartAtLogin != nil {
				state.paintLoginSetting(page)
			}
			if state.options.SetTrayIcon != nil {
				state.paintTrayIconSetting(page)
			}
			if state.closeActionVisible() {
				page.editing("close_action")
				settingsChoiceRow(page, messages.Tools.GeneralClose, "", &state.closeAction, settingsCloseChoices[:], state.settingsCloseLabel,
					func() { state.save() }, nil)
			}
			page.editing("keep_windows_on_exit")
			settingsChoiceRow(page, messages.Tools.GeneralKeepWindows, "", &state.keepWindows, settingsKeepWindowsChoices[:], state.settingsKeepWindowsLabel,
				func() { state.save() }, nil)
			if state.options.NewWindow != nil {
				page.editing("relaunch_action")
				settingsChoiceRow(page, messages.Tools.GeneralRelaunch, "", &state.relaunchAction, settingsRelaunchChoices[:], state.settingsRelaunchLabel,
					func() { state.save() }, nil)
			}
			state.paintJMSHandlerSetting(page)
		})
		page.group(messages.SettingsSecNotify, func() {
			page.editing("background_output_alerts")
			page.demoToggleRow(settingsDemoOutputAlerts, messages.SettingsOutputAlerts, messages.SettingsOutputAlertsDescription, state.backgroundOutputAlerts, hitSettingsOutputAlerts)
			page.editing("toast_position")
			settingsSelectRow(page, messages.SettingsToastPosition, "", &state.toastPlacement, settingsToastPlacementChoices[:], state.settingsToastPlacementLabel,
				nil, func() { state.save() })
		})
		page.group(messages.SettingsSecWorkspace, func() {
			state.paintWorkspacePanesSetting(page)
			page.editing("exact_search")
			settingsChoiceRow(page, messages.SettingsSearchMode, messages.SettingsSearchModeDescription, &state.exactSearch, settingsSearchModeChoices[:], state.settingsSearchModeLabel,
				func() { state.applySearchMode(); state.save() }, nil)
		})
		// The toolbars and the sidebar are not in the terminal-only window,
		// so their layouts wait, untouched, for the full one.
		if !state.terminalOnly {
			page.group(messages.SettingsSecToolbars, func() {
				state.paintToolbarSettingsRows(page)
				settingsPictureRow(page, hitSettingsPictureToolbar, messages.SettingsToolbarPosition, "", &state.terminalToolbarPosition, settingsToolbarPositionChoices[:], state.settingsToolbarPositionLabel,
					settingsPictureCard, state.pictureToolbarPosition, func() { state.applyTerminalToolbarPosition(); state.save() })
				state.paintSidebarSettingsRow(page)
				state.paintModuleWindowsSettingsRow(page)
			})
		}
		state.paintDiagnosticsSetting(page)
	})
}

// settingsAppearanceTabsAnchor names Appearance's Tabs section for the search:
// the custom look's colors have a row of the same name above it.
const settingsAppearanceTabsAnchor = "\x00appearance-tabs"

func (state *State) paintAppearanceSettings(page *settingsPage) {
	messages := state.messages
	page.groups(func() {
		page.group(messages.SettingsSecTheme, func() {
			state.paintAppearanceMode(page)
			page.editing("appearance_follow_terminal")
			page.toggleRow(messages.SettingsAppearanceFollowTerminal, "", state.appearanceFollowTerminal, hitSettingsAppearanceFollowTerminal)
			page.editing("animations_off")
			page.toggleRow(messages.SettingsAnimations, "", !state.animationsOff, hitSettingsAnimationsOff)
		})
		state.paintApplicationThemeSettings(page)
		page.group(messages.SettingsSecShape, func() {
			page.editing("corners")
			settingsChoiceRow(page, messages.SettingsCorners, "", &state.cornerStyle, settingsCornerChoices[:], state.settingsCornerLabel,
				func() { state.applyMetrics(); state.save() }, nil)
			state.paintIconColorSetting(page)
			settingsChoiceRow(page, messages.SettingsLogoSize, "", &state.logoSize, logoSizeChoices[:], state.logoSizeLabel,
				func() { state.save() }, nil)
		})
		page.group(messages.SettingsSecText, func() {
			if state.interfaceFontRowVisible() {
				state.paintInterfaceFontSetting(page)
			}
			page.editing("interface_text_size")
			page.actionRow(messages.SettingsTextSize, "", false,
				components.ButtonAction{ID: hitSettingsTextSizeDown, Label: "−", Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSettingsTextSizeReset, Label: state.interfaceTextSizeLabel(), Variant: components.ButtonGhost},
				components.ButtonAction{ID: hitSettingsTextSizeUp, Label: "+", Variant: components.ButtonDefault})
		})
		// The interface's opacity is the custom look's, the terminal's the
		// transparent one's, and the window buttons are the platform's where
		// Motty draws them: with none of them, the section has no row to show.
		if state.appearanceMode == appearanceCustom || state.canSetTerminalTransparency() || state.options.WindowControls {
			page.group(messages.SettingsSecWindow, func() {
				if state.options.WindowControls {
					page.editing("window_buttons")
					settingsChoiceRow(page, messages.SettingsWindowButtons, "", &state.windowButtons, settingsWindowButtonChoices[:], state.settingsWindowButtonLabel,
						func() { state.save() }, nil)
				}
				state.paintApplicationOpacity(page)
				if state.canSetTerminalTransparency() {
					state.paintTerminalTransparencySetting(page)
					state.paintTerminalBlurSetting(page)
				}
			})
		}
		page.groupAt(settingsAppearanceTabsAnchor, messages.SettingsSecTabs, func() {
			page.editing("tab_orientation")
			settingsPictureRow(page, hitSettingsPictureTabs, messages.SettingsTabOrientation, "", &state.tabOrientation, settingsTabOrientationChoices[:], state.settingsTabOrientationLabel,
				settingsPictureCard, state.pictureTabOrientation, func() { state.applyTabOrientation(); state.save() })
			page.editing("tab_icons_hidden")
			page.toggleRow(messages.SettingsTabIcons, "", !state.tabIconsHidden, hitSettingsTabIcons)
			page.editing("tab_hover_delay_ms")
			settingsSelectRow(page, messages.SettingsTabHover, "", &state.tabHoverDelayMS, settingsTabHoverDelayChoices[:], state.settingsTabHoverDelayLabel, nil,
				func() {
					state.tabHover = windowTabHover{}
					state.save()
				})
			if state.tabOrientation == tabsHorizontal {
				page.editing("horizontal_tab_width_mode")
				settingsChoiceRow(page, messages.SettingsHorizontalTabWidthMode, "", &state.horizontalTabWidthMode, settingsHorizontalTabWidthModeChoices[:], state.settingsHorizontalTabWidthModeLabel,
					func() { state.applyHorizontalTabWidthMode(); state.save() }, nil)
				page.editing("horizontal_tab_width")
				page.actionRow(messages.SettingsHorizontalTabWidth, "", false,
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthDown, Label: "−", Variant: components.ButtonDefault},
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthReset, Label: state.horizontalTabWidthLabel(), Variant: components.ButtonGhost},
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthUp, Label: "+", Variant: components.ButtonDefault})
			} else {
				page.editing("vertical_tabs_auto_hide")
				page.toggleRow(messages.SettingsTabsAutoHide, "", state.verticalTabs.autoHide, hitSettingsVerticalTabsAutoHide)
				page.editing("vertical_tabs_grouping")
				page.toggleRow(messages.SettingsTabsGrouping, "", state.verticalTabs.grouping, hitSettingsVerticalTabsGrouping)
			}
			if !state.terminalOnly {
				page.editing("terminal_toolbar_position")
				settingsPictureRow(page, hitSettingsPictureToolbar, messages.SettingsToolbarPosition, "", &state.terminalToolbarPosition, settingsToolbarPositionChoices[:], state.settingsToolbarPositionLabel,
					settingsPictureCard, state.pictureToolbarPosition, func() { state.applyTerminalToolbarPosition(); state.save() })
			}
		})
	})
}

func (state *State) paintTerminalTransparencySetting(page *settingsPage) {
	slider := &state.terminalTransparency
	label := state.messages.SettingsTransparency
	// No label association: a slider is dragged, so the row's blank space must not press it.
	page.editing("terminal_transparency")
	page.lineFor(gfx.ID{}, label, "", 182, func() {
		ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
			wasDragging := slider.Dragging()
			control := ui.Slider(slider).Range(0, 100).Step(1).Label(label).Hit(hitTerminalTransparency, label).Grow(1).Shrink(1)
			// The page routes slider keys by the state ID; match the explicit row hit.
			slider.ID = hitTerminalTransparency
			changed := control.Changed()
			if !slider.Dragging() && (wasDragging || changed) {
				state.save()
			}
			ui.Text(strconv.Itoa(int(slider.Value)) + "%").FontSize(metrics.FontSizeS).Color(state.pal.muted).MinWidth(metrics.ScaledText(36)).Shrink(0).TextEnd()
		})
	})
}

// defaultTerminalBlur is what the switch turns on where the platform picks
// the blur strength itself.
const defaultTerminalBlur = 50

// paintTerminalBlurSetting puts the blur beside the transparency it belongs to.
// Platforms that honor a radius show one; the others get a switch, because a
// system material or compositor effect has a strength the application cannot
// set.
func (state *State) paintTerminalBlurSetting(page *settingsPage) {
	if !state.options.WindowBlur {
		return
	}
	m := state.messages
	if state.options.WindowBlurRadius {
		page.editing("terminal_blur")
		page.lineFor(gfx.ID{}, m.SettingsTerminalBlur, "", 182, func() {
			ui.Row().Grow(1).Gap(8).Items(ui.Center).Children(func() {
				slider := &state.terminalBlur
				wasDragging := slider.Dragging()
				control := ui.Slider(slider).Range(0, app.BlurRadiusMax).Step(1).Label(m.SettingsTerminalBlur).Hit(hitTerminalBlur, m.SettingsTerminalBlur).Grow(1).Shrink(1)
				slider.ID = hitTerminalBlur
				changed := control.Changed()
				if !slider.Dragging() && (wasDragging || changed) {
					state.save()
				}
				ui.Text(strconv.Itoa(int(slider.Value))).FontSize(metrics.FontSizeS).Color(state.pal.muted).MinWidth(metrics.ScaledText(36)).Shrink(0).TextEnd()
			})
		})
		return
	}
	description := ""
	if runtime.GOOS == "linux" {
		description = m.SettingsTerminalBlurDescription
	}
	page.editing("terminal_blur")
	page.toggleRow(m.SettingsTerminalBlur, description, state.terminalBlur.Value > 0, hitTerminalBlur)
}

func (state *State) wheelZoomLabel() string {
	if primaryModifier == gfx.ModifierMeta {
		return state.messages.SettingsTerminalWheelZoomMac
	}
	return state.messages.SettingsTerminalWheelZoom
}

func (state *State) paintTerminalSettings(page *settingsPage) {
	page.groups(func() {
		switch state.settingsSubTab() {
		case settingsTabTerminalInput:
			state.paintTerminalInputTab(page)
		case settingsTabTerminalBehavior:
			state.paintTerminalBehaviorTab(page)
		case settingsTabTerminalAssist:
			state.paintTerminalAssistTab(page)
		default:
			state.paintTerminalDisplayTab(page)
		}
	})
}

// paintTerminalDisplayTab is Terminal › Display: how a terminal looks.
func (state *State) paintTerminalDisplayTab(page *settingsPage) {
	messages := state.messages
	state.paintSchemeSettings(page)
	page.group(messages.SettingsSecFont, func() {
		page.editing("terminal_font_size", "terminal_font_size_base")
		page.actionRow(messages.SettingsTerminalFontSize, "", false,
			components.ButtonAction{ID: hitSettingsFontSizeDown, Label: "−", Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitSettingsFontSizeReset, Label: state.fontSizeLabel(), Variant: components.ButtonGhost},
			components.ButtonAction{ID: hitSettingsFontSizeUp, Label: "+", Variant: components.ButtonDefault})
		state.paintTerminalLineHeightSetting(page)
		// The font picker also writes the face it resolved and the two weights.
		page.editing("terminal_font_family", "terminal_font_face", "terminal_font_main_weight", "terminal_font_bold_weight")
		page.valueActionRow(messages.SettingsTerminalFontFamily, "", state.fontName(), false,
			components.ButtonAction{ID: hitSettingsFontPick, Label: state.messages.Tools.FontChoose, Variant: components.ButtonDefault})
		page.editing("terminal_font_fallbacks")
		page.actionRow(state.messages.Tools.FontFallbackRow, state.fallbackDescription(), false, state.fallbackActions()...)
		page.editing("terminal_ligatures_off")
		page.demoToggleRow(settingsDemoLigatures, messages.SettingsTerminalLigatures, messages.SettingsTerminalLigaturesDescription, !state.terminalLigaturesOff, hitSettingsLigatures)
		page.editing("terminal_wheel_zoom_off")
		page.toggleRow(state.wheelZoomLabel(), "", !state.terminalWheelZoomOff, hitSettingsTerminalWheelZoom)
		page.editing("terminal_command_blocks")
		page.toggleRow(messages.SettingsTerminalCommandBlocks, "", state.terminalCommandBlocks, hitSettingsCommandBlocks)
		page.editing("terminal_intense")
		settingsPictureRow(page, hitSettingsPictureIntense, state.messages.Tools.IntenseRow, "", &state.terminalIntense, settingsIntenseChoices[:], state.settingsIntenseLabel,
			settingsPictureCard, state.pictureIntense, func() { state.rebuildTerminalLook(); state.save() })
	})
	page.group(messages.SettingsSecCursor, func() {
		page.editing("terminal_cursor")
		settingsPictureRow(page, hitSettingsPictureCursor, state.messages.Tools.CursorShapeRow, "", &state.terminalCursorStyle, settingsCursorStyleChoices[:], state.settingsCursorStyleLabel,
			settingsPictureCard, state.pictureCursorStyle, func() { state.applyTerminalCursorStyle(); state.save() })
		page.editing("terminal_cursor_thickness")
		settingsChoiceRow(page, state.messages.Tools.CursorThicknessRow, "", &state.terminalCursorThickness, settingsCursorThicknessChoices[:], state.settingsCursorThicknessLabel,
			func() { state.save() }, nil)
		state.paintCursorTrailSettings(page)
		page.editing("terminal_cursor_steady")
		page.toggleRow(state.messages.Tools.CursorRow, "", !state.terminalCursorSteady, hitSettingsCursorToggle)
		page.editing("terminal_cursor_program")
		page.toggleRow(state.messages.Tools.CursorProgramRow, "", !state.terminalCursorProgram, hitSettingsCursorProgram)
	})
	page.group(messages.SettingsSecLayout, func() {
		page.editing("terminal_padding")
		settingsChoiceRow(page, state.messages.Tools.PaddingRow, "", &state.terminalPad, settingsPaddingChoices[:], state.settingsPaddingLabel,
			func() { state.applyTerminalPadding(); state.save() }, nil)
		page.editing("terminal_gutter")
		settingsPictureRow(page, hitSettingsPictureGutter, state.messages.Tools.GutterRow, "", &state.terminalGutter, settingsGutterChoices[:], state.settingsGutterLabel,
			settingsPictureCard, state.pictureGutter, func() { state.applyTerminalGutter(); state.save() })
		page.editing("terminal_gutter_date")
		page.toggleRow(state.messages.Tools.GutterDate, "", state.terminalGutterDate, hitSettingsGutterDate)
		page.editing("terminal_gutter_millis")
		page.toggleRow(state.messages.Tools.GutterMillis, "", state.terminalGutterMillis, hitSettingsGutterMillis)
		state.paintScrollbackSetting(page)
		state.paintScrollbackUnlimitedSetting(page)
		page.editing("terminal_scrollbar_size")
		settingsChoiceRow(page, messages.SettingsTerminalScrollbarSize, "", &state.terminalScrollbarSize, settingsScrollbarSizeChoices[:], state.settingsScrollbarSizeLabel,
			func() { state.save() }, nil)
		page.editing("terminal_word_wrap_off")
		page.toggleRow(messages.Tools.MenuWordWrap, "", !state.terminalWordWrapOff, hitSettingsWordWrap)
		page.editing("linux_ssh_bottom_rows")
		settingsChoiceRow(page, messages.Tools.TerminalBottomRows, "", &state.terminalBottomRows, settingsTerminalBottomRows[:], strconv.Itoa,
			func() { state.applyTerminalPadding(); state.save() }, nil)
		page.editing("terminal_keep_margins")
		page.toggleRow(messages.Tools.TerminalKeepMargins, messages.Tools.TerminalKeepMarginsDescription, state.terminalKeepMargins, hitSettingsKeepMargins)
		page.editing("terminal_sixel_compat_mode")
		page.toggleRow(messages.SettingsSixelCompatMode, "", state.terminalSixelCompatMode, hitSettingsSixelCompatMode)
	})
	state.paintBackgroundSettings(page)
}

// paintTerminalInputTab is Terminal › Input & clipboard: what the keyboard,
// the mouse and the clipboard do in a terminal.
func (state *State) paintTerminalInputTab(page *settingsPage) {
	messages := state.messages
	page.group(messages.SettingsSecKeyboard, func() {
		page.editing("terminalOption")
		settingsChoiceRow(page, messages.SettingsTerminalOption, "", &state.terminalOption, settingsOptionChoices[:], state.settingsOptionLabel,
			func() { state.save() }, nil)
		settingsChoiceRow(page, messages.SettingsTerminalCtrlCMode, messages.SettingsTerminalCtrlCDescription, &state.terminalCtrlCMode, terminalCtrlCChoices[:], state.terminalCtrlCLabel,
			func() { state.cancelCtrlCArm(); state.save() }, nil)
		if platformPastesOnCtrlV() {
			page.editing("terminal_ctrl_v_paste_off")
			page.toggleRow(state.messages.Tools.CtrlVPasteRow, "", !state.terminalCtrlVPasteOff, hitSettingsCtrlVPaste)
		}
	})
	page.group(messages.SettingsSecMouse, func() {
		page.editing("terminal_input_click_off")
		page.demoToggleRow(settingsDemoClickMove, state.messages.Tools.InputClickRow, state.messages.Tools.InputClickDescription, !state.terminalInputClickOff, hitSettingsInputClick)
		if state.terminalRightClickPaste {
			page.demoHint = messages.Tools.RightPasteShiftHint
		}
		page.editing("terminal_right_click_paste")
		page.demoToggleRow(settingsDemoRightPaste, state.messages.Tools.RightClickPasteRow, state.messages.Tools.RightClickPasteDescription, state.terminalRightClickPaste, hitSettingsRightClickPaste)
		page.editing("terminal_middle_click_paste_off")
		page.demoToggleRow(settingsDemoMiddlePaste, state.messages.Tools.MiddleClickPasteRow, state.messages.Tools.MiddleClickPasteDescription, !state.terminalMiddleClickPasteOff, hitSettingsMiddleClickPaste)
		page.editing("terminal_link_detection_off")
		page.toggleRow(messages.Tools.LinkDetectRow, "", !state.terminalLinkDetectionOff, hitSettingsLinkDetect)
		page.editing("terminal_link_plain_click")
		page.demoToggleRow(settingsDemoLinkClick, state.messages.Tools.LinkPlainClickRow, state.messages.Tools.LinkPlainClickDescription, state.terminalLinkPlainClick, hitSettingsLinkPlainClick)
		page.editing("terminal_copy_on_select")
		page.demoToggleRow(settingsDemoCopyOnSelect, state.messages.Tools.CopyOnSelectRow, "", state.terminalCopyOnSelect, hitSettingsCopyOnSelect)
		page.editing("terminal_word_separators")
		page.wordSeparatorsRow()
	})
	page.group(messages.SettingsSecClipboard, func() {
		page.demo = settingsDemoClipboard
		page.editing("terminal_clipboard")
		settingsChoiceRow(page, messages.SettingsTerminalClipboard, messages.SettingsTerminalClipboardDescription, &state.terminalClipboard, settingsClipboardChoices[:], state.settingsClipboardLabel,
			func() { state.save() }, nil)
		page.editing("terminal_paste_confirm_off")
		page.demoToggleRow(settingsDemoPasteConfirm, state.messages.Tools.PasteConfirmRow, state.messages.Tools.PasteConfirmDescription, !state.pasteConfirmOff, hitSettingsPasteConfirmToggle)
		state.paintPasteLineDelaySetting(page)
		if !state.pasteImageOff {
			page.demoHint = messages.Tools.PasteImageHint
		}
		page.editing("terminal_paste_image")
		page.demoToggleRow(settingsDemoPasteImage, state.messages.Tools.PasteImageRow, state.messages.Tools.PasteImageDescription, !state.pasteImageOff, hitSettingsPasteImageToggle)
	})
}

// paintTerminalBehaviorTab is Terminal › Behavior: tabs, alerts, the questions
// asked before closing, the local terminal and what is logged and found.
func (state *State) paintTerminalBehaviorTab(page *settingsPage) {
	messages := state.messages
	page.group(messages.SettingsSecTabs, func() {
		tabTitle := state.tabTitleMode
		if tabTitle != tabTitleTerminal && tabTitle != tabTitleDirectory {
			tabTitle = tabTitleConnection
		}
		// The mode records the title it edits beside it, so the row names both.
		page.editing("tab_title_mode", "terminal_tab_title")
		settingsChoiceRow(page, state.messages.Tools.TabTitleRow, "", &tabTitle, settingsTabTitleChoices[:], state.settingsTabTitleLabel,
			func() { state.tabTitleMode = tabTitle; state.save() },
			func() { state.tabTitleMode = tabTitle; state.save() })
		// What a tab does and how it is numbered, beside how it is named.
		page.editing("tab_double_click")
		settingsSelectRow(page, messages.SettingsTabDoubleClick, "", &state.tabDoubleClick, settingsTabDoubleClickChoices[:], state.settingsTabDoubleClickLabel, nil,
			func() { state.save() })
		page.editing("tab_numbers")
		page.toggleRow(messages.SettingsTabNumbers, "", state.tabNumbers, hitSettingsTabNumbers)
		page.editing("tab_ip_suffix")
		page.toggleRow(messages.SettingsTabIPSuffix, "", state.tabIPSuffix, hitSettingsTabIPSuffix)
		page.editing("number_duplicate_tabs")
		page.toggleRow(messages.SettingsNumberDuplicateTabs, "", state.numberDuplicateTabs, hitSettingsNumberDuplicateTabs)
		numberKey := state.tabNumberChoice()
		settingsChoiceRow(page, messages.SettingsTabNumberKeys, "", &numberKey, tabNumberChoices[:],
			func(choice tabNumberChoice) string { return state.tabNumberChoiceLabel(choice) + "+1–9" },
			func() { state.setTabNumberModifier(numberKey.id()); state.save() }, nil)
	})
	page.group(messages.SettingsSecAlerts, func() {
		page.editing("terminal_bell_off")
		page.toggleRow(state.messages.Tools.BellRow, "", !state.terminalBellOff, hitSettingsBellToggle)
		page.editing("terminal_notifications")
		if state.terminalDockBadgeAvailable() {
			mode := state.notificationMode
			settingsChoiceRow(page, messages.Tools.NotifyRow, state.terminalNotificationDescription(), &mode, terminalNotificationChoices[:], state.terminalNotificationLabel,
				func() { state.setNotificationMode(mode); state.save() }, nil)
		} else {
			page.toggleRow(messages.Tools.NotifyRow, state.terminalNotificationDescription(), state.notificationMode != terminalNotifyOff, hitSettingsNotifyToggle)
		}
		page.editing("terminal_show_latency")
		page.toggleRow(state.messages.Tools.LatencyRow, "", state.terminalShowLatency, hitSettingsLatencyToggle)
	})
	page.group(messages.SettingsSecConfirm, func() {
		page.editing("terminal_close_confirm")
		page.toggleRow(state.messages.Tools.CloseConfirmRow, "", !state.closeConfirmOff, hitSettingsCloseConfirmToggle)
		page.editing("close_window_confirm")
		page.toggleRow(state.messages.Tools.CloseWindowConfirmRow, "", !state.closeWindowConfirmOff, hitSettingsCloseWindowConfirmToggle)
		page.editing("copy_credential_confirm")
		page.toggleRow(state.messages.Tools.CopyCredentialConfirmRow, "", !state.copyCredentialConfirmOff, hitSettingsCopyCredentialConfirmToggle)
	})
	page.group(messages.SettingsSecLocal, func() {
		state.paintLocalShellSetting(page)
		state.paintLocalStartSetting(page)
	})
	page.group(messages.Tools.RemoteTabContainers, func() {
		state.paintContainerShellSetting(page)
	})
	page.group(messages.SettingsSecOutputLog, func() {
		page.toggleRow(messages.Tools.AltScrollback, messages.Tools.AltScrollbackDescription, state.terminalAlternateScrollback, hitSettingsAlternateScrollback)
		state.paintAutoLog(page)
		page.editing("output_save_time")
		page.toggleRow(messages.Tools.OutputSaveTimeRow, messages.Tools.OutputSaveTimeDescription, state.outputSaveTime, hitSettingsOutputSaveTime)
		page.editing("output_log_timestamp")
		settingsChoiceRow(page, state.messages.Tools.OutputLogTimeRow, "", &state.outputLogTimestamp, settingsOutputLogTimeChoices[:], state.settingsOutputLogTimeLabel,
			func() { state.save() }, nil)
	})
	state.paintTerminalFindSettingsGroup(page)
}

// paintTerminalAssistTab is Terminal › Completion & automation: what the
// terminal suggests, colors and fills in.
func (state *State) paintTerminalAssistTab(page *settingsPage) {
	messages := state.messages
	page.group(messages.Completion.Group, func() {
		completion := state.completionMode()
		page.demo = settingsDemoCompletion
		// Choosing a completion mode also records the two switches it replaced, so
		// the row names them: whichever of the three the choice moved, it is this
		// row that changed.
		page.editing("command_completion_mode", "command_suggest_off", "command_inline_suggest_off")
		settingsChoiceRow(page, messages.History.SuggestRow, messages.History.SuggestDescription, &completion, settingsCompletionChoices[:], state.settingsCompletionLabel,
			func() { state.setCompletionMode(completion); state.save() }, nil)
		page.editing("command_tab_cycle")
		page.demoToggleRow(settingsDemoTabCycle, messages.Completion.TabCycleRow, messages.Completion.TabCycleDescription, state.history.tabCycle, hitSettingsCompletionTab)
		page.editing("command_accept_hint_off")
		page.toggleRow(messages.Completion.AcceptHintRow, "", !state.history.acceptHintOff, hitSettingsCompletionHint)
		page.editing("command_history")
		page.toggleRow(messages.History.SettingsRow, messages.History.SettingsDescription, state.history.on, hitSettingsHistoryToggle)
		page.actionRow(messages.History.ClearRow, "", false,
			components.ButtonAction{ID: hitSettingsHistoryClear, Label: messages.History.Clear, Variant: components.ButtonDefault})
	})
	state.paintHighlightSettings(page)
	state.paintAutofillSettings(page)
	state.paintTriggerSettings(page)
}

func (state *State) paintContainerShellSetting(page *settingsPage) {
	if canvas := page.canvas(); !canvas.NativeTextMenu() && state.containerShellMode == containerShellCustom {
		if _, clicked := canvas.ClickTarget(); clicked {
			before := state.containerShellField.Text()
			ui.After(func() {
				if value := state.containerShellField.Text(); value != before {
					state.saveContainerShellCommand(value)
				}
			})
		}
	}
	m := state.messages.Tools
	// The record saves the mode and, for a mode of its own, the command: the file
	// no longer holds the container_prefer_bash every device shipped, which is
	// read once to migrate it, so the rows name the fields the file saves.
	page.editing("container_shell_mode")
	settingsSelectRow(page, m.ContainerShellRow, "",
		&state.containerShellMode, settingsContainerShellChoices[:], state.settingsContainerShellLabel, nil,
		func() { state.save() })
	if state.containerShellMode == containerShellCustom {
		page.editing("container_shell_command")
		page.lineFor(hitSettingsContainerShellCommand, m.ContainerShellCustomRow, m.ContainerShellCustomDescription, 220, func() {
			ui.TextField(&state.containerShellField, m.ContainerShellCustomRow, m.RemoteShellCustomPlaceholder, ui.WithID(hitSettingsContainerShellCommand)).
				FillWidth().Height(32)
		})
	}
}

var (
	hitSettingsSSHDefaultUsername       = tree.ID(settingsHits, "ssh-default-username")
	hitSettingsSSHPromptUsername        = tree.ID(settingsHits, "ssh-prompt-username")
	hitSettingsSSHSavePasswordByDefault = tree.ID(settingsHits, "ssh-save-password-by-default")
	hitSettingsSSHAcceptNewHostKeys     = tree.ID(settingsHits, "ssh-accept-new-host-keys")
)

func (state *State) paintConnectionSettings(page *settingsPage) {
	// The page's edit menu can change the field during a click pass without
	// delivering a native text event.
	if canvas := page.canvas(); !canvas.NativeTextMenu() {
		if _, clicked := canvas.ClickTarget(); clicked {
			before := state.sshUsernameField.Text()
			ui.After(func() {
				if value := state.sshUsernameField.Text(); value != before {
					state.saveDefaultSSHUsername(value)
				}
			})
		}
	}
	messages := state.messages
	page.groups(func() {
		page.group(messages.SettingsSecHostDefaults, func() {
			page.editing("default_ssh_username")
			placeholder := defaultSSHHostUser
			if state.sshPromptUsername {
				placeholder = messages.FieldUserAskedOnConnect
			}
			page.lineFor(hitSettingsSSHDefaultUsername, messages.SettingsDefaultSSHUsername, "", 160, func() {
				ui.TextField(&state.sshUsernameField, messages.SettingsDefaultSSHUsername, placeholder, ui.WithID(hitSettingsSSHDefaultUsername)).
					FillWidth().Height(32)
			})
			page.editing("default_ssh_prompt_username")
			page.toggleRow(messages.SettingsPromptSSHUsername, "", state.sshPromptUsername, hitSettingsSSHPromptUsername)
			page.editing("default_ssh_port")
			page.lineWith(messages.SettingsDefaultSSHPort, "", 84, func() {
				state.sshPortEdit.declare(hitSettingsSSHDefaultPort, messages.SettingsDefaultSSHPort, 84, state.defaultSSHPort, 0)
			})
		})
		page.group(messages.SettingsSecReliability, func() {
			page.editing("connection_timeout_seconds")
			page.lineWith(messages.SettingsConnectionTimeout, messages.SettingsConnectionTimeoutDescription, 84, func() {
				state.connectionTimeoutEdit.declare(hitSettingsConnectionTimeout, messages.SettingsConnectionTimeout, 84, int(state.connectionTimeout/time.Second), 3)
			})
			page.editing("connection_keepalive_seconds", "connection_keepalive_off")
			settingsChoiceRow(page, messages.SettingsConnectionKeepAlive, "", &state.connectionKeepAlive, settingsKeepAliveChoices[:], state.settingsKeepAliveLabel,
				func() { state.save() }, nil)
			page.demo = settingsDemoReconnect
			page.editing("connection_reconnect")
			settingsChoiceRow(page, messages.SettingsConnectionReconnect, messages.SettingsConnectionReconnectDescription, &state.connectionReconnect, settingsReconnectChoices[:], state.settingsReconnectLabel,
				func() { state.applyReconnectPolicy(); state.save() }, nil)
			page.editing("share_connections")
			page.demoToggleRow(settingsDemoShare, messages.SettingsShare, messages.SettingsShareDescription, state.shareConnections != shareConnectionsOff, hitSettingsShareToggle)
			page.editing("connection_debug_log")
			page.toggleRow(messages.SettingsSSHDebugLog, "", state.sshDebugLogEnabled(), hitSettingsSSHDebugToggle)
		})
		page.group(messages.SettingsSecLifecycle, func() {
			page.demo = settingsDemoCloseOnEnd
			page.editing("close_on_end")
			settingsChoiceRow(page, messages.SettingsCloseOnEnd, "", &state.closeOnEnd, settingsCloseOnEndChoices[:], state.settingsCloseOnEndLabel,
				func() { state.save() }, nil)
			page.demo = settingsDemoRestore
			page.editing("restore_connect")
			settingsChoiceRow(page, messages.SettingsRestore, messages.SettingsRestoreDescription, &state.restoreConnect, settingsRestoreChoices[:], state.settingsRestoreLabel,
				func() { state.save() }, nil)
			state.paintStartupSettings(page)
			page.editing("monitor_panel_auto_open")
			page.toggleRow(messages.SettingsMonitorAutoOpen, "", state.monitorPanelAutoOpen, hitSettingsMonitorAutoOpen)
		})
		page.group(messages.SettingsSecProxy, func() {
			page.editing("network_proxy")
			settingsChoiceRow(page, messages.SettingsNetworkProxy, "", &state.networkProxy, settingsNetworkProxyChoices[:], state.settingsNetworkProxyLabel,
				func() { state.save() }, nil)
			state.paintOutboundProxyRow(page)
			state.paintProxyProfileSettings(page)
		})
		page.group(messages.SettingsSecSSH, func() {
			page.editing("global_login_command")
			page.actionRow(messages.Tools.GlobalLoginCommand, messages.Tools.GlobalLoginDescription, false,
				components.ButtonAction{ID: hitSettingsGlobalLogin, Label: messages.SettingsLocalStartupEdit, Variant: components.ButtonDefault})
			page.editing("ssh_save_password_by_default")
			page.toggleRow(messages.SettingsSSHSavePasswordByDefault, "", state.sshSavePasswordByDefault, hitSettingsSSHSavePasswordByDefault)
			page.editing("ssh_accept_new_host_keys")
			trustHint := ""
			if state.acceptNewHostKeys {
				trustHint = messages.SettingsSSHAcceptNewHostKeysDescription
			}
			if !browserPlatform() && state.syncLeader().sshSyncOn() {
				if trustHint != "" {
					trustHint += " "
				}
				trustHint += messages.SettingsSSHSyncedHostKeysHint
			}
			page.toggleRow(messages.SettingsSSHAcceptNewHostKeys, trustHint, state.acceptNewHostKeys, hitSettingsSSHAcceptNewHostKeys)
			state.paintSSHAgentRow(page)
			state.paintSSHBrowserSetting(page)
			state.paintSSHSyncSettings(page)
			page.toggleRow(messages.SettingsShellIntegration, messages.SettingsShellIntegrationDescription, !state.shellIntegrationOff, hitSettingsShellIntegration)
		})
		page.group(messages.NavHosts, func() {
			state.paintHostTagSettings(page)
		})
		page.group(messages.SettingsSecX11, func() {
			state.paintX11RemoteSettings(page)
		})
		state.paintSSHHostDefaultsSettings(page)
	})
}

// groups declares the groups of a category, a column with room between them.
func (page *settingsPage) groups(children func()) {
	ui.Column().Gap(settingsGroupGap).Children(children)
}

// group lays out a section with dividers between its rows.
func (page *settingsPage) group(title string, rows func()) {
	page.groupAt(title, title, rows)
}

// groupAt is group whose card a search result reaches by anchor, which need
// not be its title: a group named as one of its own rows is, so the result
// goes on to the row.
func (page *settingsPage) groupAt(anchor, title string, rows func()) {
	pal := page.state.pal
	shift := float32(0)
	if page.opened > 0 {
		shift = settingsGroupGap
	}
	page.opened++
	page.hasRow = false
	wrapper := ui.Column()
	page.matchAnchor(anchor, wrapper, shift)
	wrapper.Children(func() {
		if title == "" {
			rows()
			return
		}
		ui.Paragraph(title, 0).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(18).MarginSides(0, 0, 8, 0)
		width := page.width
		page.width = max(width-settingsGroupInset, 0)
		ui.Column().MarginSides(0, 0, 0, settingsGroupInset).Children(rows)
		page.width = width
	})
}

// matchAnchor notes the box when its label is what a search result asked the page
// to scroll to, or to ring; shift is the room the group gap puts between the box
// and the place the scroll was once measured at.
func (page *settingsPage) matchAnchor(label string, box ui.Box, shift float32) {
	if page.unanchored {
		return
	}
	if page.anchorAs != "" {
		label = page.anchorAs
	}
	if page.anchors != nil && label != "" {
		if !page.anchors[label] && page.anchorOrder != nil {
			*page.anchorOrder = append(*page.anchorOrder, label)
		}
		page.anchors[label] = true
	}
	// The first row of a name is the one a search opens and rings; the jump is
	// spent once the page is laid out, since a declaration can be run twice.
	view := &page.state.settings
	if !page.anchored && view.jump != "" && label == view.jump {
		page.anchor, page.anchored, page.anchorShift = box, true, shift
	}
	if !page.located && view.locate != "" && label == view.locate {
		page.locateBox, page.located = box, true
	}
}

// A divider occupies no layout space. The next row begins on its line.
func (page *settingsPage) separator() {
	if page.hasRow {
		ui.Column().Height(1).MarginSides(0, 0, -1, 0).Background(withAlpha(page.state.pal.line, 0.65))
	}
	page.hasRow = true
}

// rowOf opens a row of a card of the given height.
func (page *settingsPage) rowOf(height float32) ui.Box {
	page.separator()
	row := ui.Row().Height(height).Items(ui.Center)
	page.markRow(row, "")
	return row
}

// growRow opens a row of a card that is at least as tall as a normal row but
// grows with what it holds: for words the application does not write, such as
// the reason a sync failed. The padding gives a longer text the same room above
// and below it that a normal row's lines have.
func (page *settingsPage) growRow() ui.Box { return page.growRowLabeled("") }

// growRowLabeled is growRow of a row the page marks, with the words the row
// names: a setting's row knows its name after its frame is declared.
func (page *settingsPage) growRowLabeled(label string) ui.Box {
	page.separator()
	row := ui.Row().MinHeight(page.rowHeight).Items(ui.Center).PadY(6)
	page.markRow(row, label)
	return row
}

// editing names the saved fields the row declared next edits: the page marks
// that row when the saved state holds any of them away from its default, so the
// user sees which settings they changed. One option often saves more than one
// field (a font and its weights, a mode and the legacy record beside it), and
// the row names them all so a change to whichever the dialog writes marks the
// row that edits them. A row that is not declared through the page's row
// builders marks itself with markRow, and a row declared with no name is never
// marked; markRow takes the names of the declaration made before it.
func (page *settingsPage) editing(keys ...string) { page.keys = keys }

// markRow notes a row as showing a changed option, and takes the names editing
// gave it: the names of one option belong to one row.
func (page *settingsPage) markRow(row ui.Box, label string) {
	keys, marked := page.keys, false
	page.keys = nil
	for _, key := range keys {
		if slices.Contains(page.changed, key) {
			marked = true
			break
		}
	}
	if !marked {
		return
	}
	page.marked = append(page.marked, markedRow{row: row, label: label})
}

// hintRow is words that explain the rows around them, with no control of their
// own. It grows with the text rather than clipping it.
func (page *settingsPage) hintRow(description string) {
	page.growRow().PadX(settingsRowPadX).Children(func() {
		ui.Paragraph(description, 0).FontSize(metrics.FontSizeS).Color(page.state.pal.muted)
	})
}

// line is one row of a group: the name and explanation on the left, wrapping to
// the room the control leaves, and a slot of controlWidth on the right, which it
// returns. In a card too narrow for its name and its control, the control keeps
// to the card (the name has no room and is not drawn) instead of hanging out of it.
func (page *settingsPage) line(label, description string, controlWidth float32) ui.Box {
	return page.lineWith(label, description, controlWidth, nil)
}

// lineWith is line whose control slot holds what inside declares, against its
// right edge.
func (page *settingsPage) lineWith(label, description string, controlWidth float32, inside func()) ui.Box {
	return page.lineFor(gfx.ID{}, label, description, controlWidth, inside)
}

// lineFor is lineWith whose words are the label of the control with that
// identity, as a Field's label is: pressing them focuses and clicks it, as for
// a field or a color picker. Switches do not label their rows this way: their
// words are plain text (see lineWith and switchBox). A zero identity makes the
// words plain text.
func (page *settingsPage) lineFor(labelFor gfx.ID, label, description string, controlWidth float32, inside func()) ui.Box {
	return page.lineSlot(labelFor, label, description, controlWidth, false, inside)
}

// lineSlot lets the description grow to its full height. A wrapping
// control also measures its height at the width reserved for the slot.
func (page *settingsPage) lineSlot(labelFor gfx.ID, label, description string, controlWidth float32, wrapping bool, inside func()) ui.Box {
	pal := page.state.pal
	const padX, gap = settingsRowPadX, float32(24)
	inner := max(page.width-2*padX, 0)
	// A control that leaves the name less than settingsWordsMin goes under the
	// name instead of squeezing it out of the card. Without a width of its own the
	// control is estimated at the share it may take.
	estimate := controlWidth
	if estimate <= 0 {
		estimate = page.width * 0.6
	}
	// A ▶ beside the name takes from the words' room.
	room := inner - gap - estimate
	if page.demo != settingsDemoNone {
		room -= 24
	}
	stacked := room < settingsWordsMin
	var control ui.Box
	var row ui.Box
	// A setting with a demo has a ▶ beside its name instead of words under
	// it: the demo says it.
	demo := page.demo
	page.demo = settingsDemoNone
	hint := page.demoHint
	page.demoHint = ""
	// name is the box that labels the row's control: the words, or beside a
	// ▶ the name alone, so the ▶ keeps its own press.
	var name ui.Box
	words := func() {
		if demo == settingsDemoNone {
			ui.Paragraph(label, 0).FontSize(metrics.FontSizeM - 1).Weight(gfx.WeightRegular).Color(pal.text)
			if description != "" {
				ui.Paragraph(description, 0).FontSize(metrics.FontSizeS).Color(pal.muted).MarginSides(1, 0, 0, 0)
			}
			return
		}
		ui.Column().FillWidth().Children(func() {
			ui.Row().Items(ui.Center).Children(func() {
				// The name wraps in a narrow card rather than being cut by the ▶.
				name = ui.Paragraph(label, 2).FontSize(metrics.FontSizeM - 1).Weight(gfx.WeightRegular).Color(pal.text).Shrink(1)
				page.settingsDemoButton(demo, label)
			})
			// A demo row leaves out its description, but an explanation
			// that changes with the value keeps its own line under the name.
			if hint != "" {
				ui.Paragraph(hint, 0).FontSize(metrics.FontSizeS).Color(pal.muted).MarginSides(1, 0, 0, 0)
			}
		})
	}
	withDemo := func() {
		if demo != settingsDemoNone {
			page.settingsDemoPanel(demo, row)
		}
	}
	slot := func(limit float32) {
		control = ui.Row().Shrink(0).Justify(ui.End).Items(ui.Center)
		if wrapping {
			control.MinHeight(34)
		} else {
			control.Height(34)
		}
		if controlWidth > 0 {
			// The stacking decision already reserved the label's minimum
			// width. Only a slot with no measured width needs the share cap.
			control.Width(controlWidth)
		} else {
			control.MaxWidth(limit) // the buttons' own width, as far as the words allow
		}
	}
	if stacked {
		page.separator()
		row = ui.Column().MinHeight(page.rowHeight).PadSides(8, padX, 8, padX).Gap(6)
		page.markRow(row, label)
		page.matchAnchor(label, row, 0)
		row.Children(func() {
			text := ui.Column().FillWidth().Children(words)
			if name.Valid() {
				text = name
			}
			page.labels(labelFor, text, label, false)
			slot(inner)
			control.FillWidth()
			if inside != nil {
				control.Children(inside)
			}
		})
		withDemo()
		return control
	}
	row = page.growRowLabeled(label)
	page.matchAnchor(label, row, 0)
	row.PadX(padX).Gap(gap).Children(func() {
		text := ui.Column().Grow(1).Children(words)
		if name.Valid() {
			text = name
		}
		page.labels(labelFor, text, label, false)
		slot(page.width * 0.6)
		if inside != nil {
			control.Children(inside)
		}
	})
	withDemo()
	return control
}

// rowFrame is a setting's name and explanation with a slot for its control,
// right-aligned.
func (page *settingsPage) rowFrame(label, description string) ui.Box {
	return page.rowFrameFor(label, description, 0)
}

// rowFrameFor is rowFrame for a control that needs at least minWidth: what the
// words are left with is what the control does not take.
func (page *settingsPage) rowFrameFor(label, description string, minWidth float32) ui.Box {
	return page.line(label, description, max(min(float32(300), max(float32(190), page.width*0.40)), minWidth))
}

// settingsChoiceWidth asks Viva for the same width Choice will use, so
// the page can decide whether to stack the row before declaring it.
func settingsChoiceWidth[T comparable](page *settingsPage, choices []T, name func(T) string, fontSize float32) float32 {
	options := page.choiceOptions[:0]
	for _, choice := range choices {
		options = append(options, components.SegmentOption{Label: name(choice)})
	}
	// Leave a comfortable target for one- and two-character options.
	theme := page.state.Theme().WithFontSize(fontSize)
	return max(60*float32(len(choices)), components.SegmentedControlWidth(page.canvas(), theme, options))
}

// settingsChoiceRow is a row whose control is a page Choice: value is what the
// choice writes, and changed runs after the user picks an option, when value
// already holds it.
func settingsChoiceRow[T comparable](page *settingsPage, label, description string, value *T, choices []T, name func(T) string, changed, same func()) {
	settingsChoiceWithAction(page, label, description, value, choices, name, changed, same, nil)
}

// Keep all the options visible. First move the control below its label,
// then wrap a companion action away from it. Only when the whole row is
// too narrow for equal segments do we need a vertical radio group.
func settingsChoiceWithAction[T comparable](page *settingsPage, label, description string, value *T, choices []T, name func(T) string, changed, same, action func()) {
	size := metrics.FontSizeM - 2
	need := settingsChoiceWidth(page, choices, name, size)
	width := need
	vertical := width > page.width-2*settingsRowPadX
	if action != nil {
		width = max(width, page.width*0.6)
	}
	control := func() {
		previous := *value
		var clicked bool
		if vertical {
			ui.RadioGroup().Gap(2).Children(func() {
				for i, option := range choices {
					ui.KeyInt(i)
					if ui.Radio(value, option, name(option)).Clicked() {
						clicked = true
					}
				}
			})
		} else {
			choice := ui.Choice(value, choices, name).Width(need).FontSize(size).Radius(min(8, radius.control*1.5)).SegmentStyle(page.state.pal.settingsSegments())
			_, clicked = choice.ChosenIndex()
		}
		if *value != previous {
			changed()
		} else if clicked && same != nil {
			// Clicking the current language explicitly pins a system default.
			same()
		}
	}
	if action == nil {
		page.lineSlot(gfx.ID{}, label, description, width, vertical, control)
		return
	}
	page.lineSlot(gfx.ID{}, label, description, width, true, func() {
		gap := page.state.Theme().Metrics.GapItem
		ui.Flow().FillWidth().Items(ui.Center).Justify(ui.End).Gap(gap).LineGap(gap).Children(func() {
			action()
			control()
		})
	})
}

// settingsSelectRow is a row whose control is a page Select: value is what the select
// writes, and changed runs once the paint that delivered the choice is over. dress
// may give the select a hint or a placeholder.
func settingsSelectRow[T comparable](page *settingsPage, label, description string, value *T, choices []T, name func(T) string, dress func(ui.Box) ui.Box, changed func()) {
	controlWidth := max(min(float32(300), max(float32(190), page.width*0.40)), 0)
	controlWidth = min(controlWidth, max(page.width-60, 0))
	page.lineWith(label, description, controlWidth, func() {
		selector := ui.Select(value, choices, name).Label(label).Width(controlWidth)
		if dress != nil {
			selector = dress(selector)
		}
		if selector.Changed() && changed != nil {
			ui.After(changed)
		}
	})
}

// toggleRow is a setting that is on or off: a switch, which one press flips. The
// id stays the same in both states, so the keyboard's place in the page does not
// move when it is pressed.
func (page *settingsPage) toggleRow(label, description string, on bool, id gfx.ID) {
	// The control is only a switch: the rest of the row is for the words, which
	// are plain text and never flip the switch.
	page.lineWith(label, description, aiSwitchWidth, func() {
		page.switchSlot(id, on, false, label)
	})
}

// demoToggleRow is toggleRow for a setting that has a demo beside its name.
func (page *settingsPage) demoToggleRow(demo settingsDemo, label, description string, on bool, id gfx.ID) {
	page.demo = demo
	page.toggleRow(label, description, on, id)
}

// actionRow is a settings row whose control is buttons, not a choice.
func (page *settingsPage) actionRow(label, description string, disabled bool, actions ...components.ButtonAction) {
	page.buttons(page.line(label, description, page.actionWidth()), disabled, actions...)
}

// actionRowFlow is actionRow whose buttons fold onto a line under the first
// when the card is too narrow for all of them, the row growing to hold them:
// for a row of more choices than a narrow window puts side by side. Each line
// keeps to the right edge, so the last button still sits at the corner.
func (page *settingsPage) actionRowFlow(label, description string, disabled bool, actions ...components.ButtonAction) {
	slot := page.lineSlot(gfx.ID{}, label, description, page.actionWidth(), true, nil)
	page.flowButtons(slot, disabled, actions...)
}

// actionWidth is the room the buttons of an action row take: their own, unless the
// page sets one (a search result's row leaves room for its explanation).
func (page *settingsPage) actionWidth() float32 { return page.controlWidth }

// Keep the current value beside the buttons, leaving the label room to wrap.
func (page *settingsPage) valueActionRow(label, description, value string, disabled bool, actions ...components.ButtonAction) {
	gap := page.state.Theme().Metrics.GapItem
	size := metrics.FontSizeM - 1
	valueWidth := min(page.canvas().TextWidthWeight(value, size, gfx.WeightMedium), settingsValueMax)
	var buttons ui.Box
	page.lineWith(label, description, page.actionWidth(), func() {
		ui.Text(value).FontSize(size).Weight(gfx.WeightMedium).Color(page.state.pal.muted).
			Ellipsis().EllipsisTooltip(true).MaxWidth(valueWidth).Grow(1).TextEnd().MarginSides(0, gap, 0, 0)
		buttons = ui.Row().Height(34).Shrink(0).Justify(ui.End).Items(ui.Center)
	})
	page.buttons(buttons, disabled, actions...)
}

// Show the effective family and weights on the picker itself. A long
// family may shorten visually but keeps its full accessible name.
func (state *State) paintInterfaceFontSetting(page *settingsPage) {
	name := state.interfaceFontInEffect()
	m := state.messages
	// The font picker also writes the two weights, so they belong to this row.
	page.editing("interface_font", "interface_font_main_weight", "interface_font_bold_weight")
	page.lineWith(m.SettingsInterfaceFont, state.interfaceFontDescription(), 0, func() {
		ui.Button(name).Outline().Height(32).MaxWidth(settingsValueMax).Shrink(1).
			Hit(hitInterfaceFontChoose, m.SettingsInterfaceFont+" "+name).Disabled(!state.uiFont.supported).
			Children(func() {
				ui.Row().Gap(8).Items(ui.Center).Children(func() {
					ui.Text(name).FontSize(metrics.FontSizeM - 1).Weight(gfx.WeightMedium).Ellipsis().EllipsisTooltip(true).Shrink(1)
					ui.Icon(lucideIcons[iconChevronDown]).Size(14, 14).Shrink(0)
				})
			})
	})
}

// labels records that the words in the box are the label of the control, when
// there is one.
func (page *settingsPage) labels(control gfx.ID, words ui.Box, label string, disabled bool) {
	if !control.IsZero() {
		page.add(settingsControl{kind: controlLabel, slot: words, id: control, label: label, disabled: disabled})
	}
}

// add records a control to be painted into its slot.
func (page *settingsPage) add(control settingsControl) {
	view := &page.state.settings
	control.area = page.area
	view.controls = append(view.controls, control)
}

// buttons declares the actions as small page buttons against the right edge of
// slot, in the order given, so the last one sits at the corner. They keep the
// application's identities: a press is the central click handler's.
func (page *settingsPage) buttons(slot ui.Box, disabled bool, actions ...components.ButtonAction) {

	slot.Children(func() {
		ui.Row().Gap(page.state.Theme().Metrics.GapItem).Items(ui.Center).Children(func() {
			page.smallButtons(disabled, actions)
		})
	})
}

// flowButtons is buttons whose buttons fold onto a line under the first in a
// slot too narrow for all of them; the slot must be as tall as they are then
// (page.lineSlot with wrapping), which is what tells the row to grow.
func (page *settingsPage) flowButtons(slot ui.Box, disabled bool, actions ...components.ButtonAction) {

	slot.Children(func() {
		gap := page.state.Theme().Metrics.GapItem
		ui.Flow().Gap(gap).LineGap(gap).FillWidth().Items(ui.Center).Justify(ui.End).Children(func() {
			page.smallButtons(disabled, actions)
		})
	})
}

// smallButtons declares the page's small buttons one after another.
func (page *settingsPage) smallButtons(disabled bool, actions []components.ButtonAction) {

	for _, action := range actions {
		button := ui.Button(action.Label).Small().Hit(action.ID, action.Label)
		button = button.Variant(action.Variant)
		button.Disabled(disabled || action.Disabled)
	}
}

// switchSlot declares a switch with the application's identity and returns it.
func (page *settingsPage) switchSlot(id gfx.ID, on, disabled bool, label string) ui.Box {
	return page.state.switchBox(id, page.state.pageFlag(on), label).Disabled(disabled)
}

// button declares a small button with the application's identity and returns it.
func (page *settingsPage) button(id gfx.ID, label string, style aiButtonStyle, disabled bool) ui.Box {
	button := ui.Button(label).Small().Hit(id, label)
	switch style {
	case aiButtonPrimary:
		button = button.Primary()
	case aiButtonDanger:
		button = button.DangerOutline()
	default:
		button = button.Outline()
	}
	return button.Disabled(disabled)
}

// hitOn makes the box a pointer target once the page has been laid out.
func (page *settingsPage) hitOn(box ui.Box, id gfx.ID, label string, options gfx.HitOptions) {
	page.add(settingsControl{kind: controlHit, slot: box, id: id, label: label, hit: options})
}
