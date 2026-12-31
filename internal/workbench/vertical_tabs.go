package workbench

import (
	"time"

	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/workbench/icons"
)

var (
	hitSettingsTabsHorizontal          = tree.ID(settingsHits, "tabs-horizontal")
	hitSettingsTabsVertical            = tree.ID(settingsHits, "tabs-vertical")
	hitSettingsHorizontalTabWidthDown  = tree.ID(settingsHits, "horizontal-tab-width-down")
	hitSettingsHorizontalTabWidthReset = tree.ID(settingsHits, "horizontal-tab-width-reset")
	hitSettingsHorizontalTabWidthUp    = tree.ID(settingsHits, "horizontal-tab-width-up")
	hitSettingsVerticalTabsAutoHide    = tree.ID(settingsHits, "vertical-tabs-auto-hide")
	hitSettingsVerticalTabsGrouping    = tree.ID(settingsHits, "vertical-tabs-grouping")
	hitSettingsTabIcons                = tree.ID(settingsHits, "tab-icons")
	hitVerticalTabs                    = tree.ID(shellHits, "vertical-tabs")
	hitVerticalTabsBar                 = tree.ID(shellHits, "vertical-tabs-scrollbar")
	hitVerticalTabsResize              = tree.ID(shellHits, "vertical-tabs-resize")
	hitVerticalTabsPin                 = tree.ID(shellHits, "vertical-tabs-pin")
	hitVerticalTabsNew                 = tree.ID(shellHits, "vertical-tabs-new")
	hitVerticalTabGroups               = tree.Sub(shellHits, tree.Name("vertical-tab-group"))
)

const (
	verticalTabsWidth    = navigationWidth
	verticalTabsMinWidth = float32(140)
	verticalTabsGrip     = float32(8)
	verticalTabsRail     = float32(48)
	verticalTabHeight    = float32(34)
	verticalTabsHeader   = float32(40)
	verticalTabsFooter   = float32(42)
	// verticalTabsNavInset is the room the sidebar list keeps from each side of
	// the navigation rail when it is declared inside it.
	verticalTabsNavInset = float32(9)
	// verticalTabsListLeft and verticalTabsListRight are the room between the
	// slot's sides and the tab rows; the hover scrollbar takes the right one.
	verticalTabsListLeft  = float32(6)
	verticalTabsListRight = float32(8)
)

type tabOrientation uint8

const (
	tabsHorizontal tabOrientation = iota
	tabsVertical
)

func (orientation tabOrientation) String() string {
	if orientation == tabsVertical {
		return "vertical"
	}
	return "horizontal"
}

func tabOrientationFromString(value string) tabOrientation {
	if value == "vertical" {
		return tabsVertical
	}
	return tabsHorizontal
}

// horizontalTabWidthMode is how horizontal tabs share the strip. Adaptive, the
// default, sizes each tab to its own title up to the configured maximum, so a
// long name is not cut at a fixed width. Uniform gives every tab the same width,
// as Chrome and Windows Terminal do.
type horizontalTabWidthMode uint8

const (
	tabWidthAdaptive horizontalTabWidthMode = iota
	tabWidthUniform
)

func (mode horizontalTabWidthMode) String() string {
	if mode == tabWidthUniform {
		return "uniform"
	}
	return "adaptive"
}

func horizontalTabWidthModeFromString(value string) horizontalTabWidthMode {
	if value == "uniform" {
		return tabWidthUniform
	}
	return tabWidthAdaptive
}

const (
	horizontalTabWidthDefault = 240
	horizontalTabWidthMin     = 100
	horizontalTabWidthMax     = 500
	horizontalTabWidthStep    = 10
)

func normalizeHorizontalTabWidth(value int) int {
	if value == 0 {
		return horizontalTabWidthDefault
	}
	return min(max(value, horizontalTabWidthMin), horizontalTabWidthMax)
}

func (state *State) horizontalTabMaxWidth() float32 {
	return float32(normalizeHorizontalTabWidth(state.horizontalTabWidth))
}

func (state *State) setHorizontalTabWidth(value int) bool {
	value = normalizeHorizontalTabWidth(value)
	if int(state.horizontalTabMaxWidth()) == value {
		return false
	}
	state.horizontalTabWidth = value
	state.chrome.geometry.valid = false
	return true
}

func (state *State) setHorizontalTabWidthMode(mode horizontalTabWidthMode) bool {
	if state.horizontalTabWidthMode == mode {
		return false
	}
	state.horizontalTabWidthMode = mode
	state.applyHorizontalTabWidthMode()
	return true
}

// applyHorizontalTabWidthMode drops the laid-out bar so the next paint sizes the
// tabs the way the page's choice already wrote.
func (state *State) applyHorizontalTabWidthMode() {
	state.chrome.geometry.valid = false
}

type verticalTabs struct {
	autoHide bool
	grouping bool
	grouped  verticalTabGrouping
	over     bool
	barDrag  bool
	barGrab  float32

	width       float32 // preferred expanded width, zero for the default
	resizing    bool
	resizeX     float32
	resizeWidth float32

	// barGeometry and bounds are what the last paint laid out: the scrollbar the
	// pointer drags, and the sidebar the wheel and the file tab's rail test.
	barGeometry components.ScrollAreaGeometry
	bounds      gfx.Rect
	// slot is the navigation rail's list declaration, kept so Paint can read its
	// settled rectangle for the next paint's page-coordinate geometry. slotRect is
	// that rectangle from the previous paint.
	slot     ui.Box
	slotRect gfx.Rect
	// The Draw callbacks read these values for the paint in progress.
	// scroll and content are the list's offset and extent.
	pageCompact  bool
	pageTerminal bool
	pageOverlay  bool
	pageInset    float32
	scroll       float32
	content      float32
	// The Draw callbacks are method values kept once, so a warm paint allocates
	// none.
	headerDraw    func(*ui.DrawContext)
	footerDraw    func(*ui.DrawContext)
	partsDraw     func(*ui.DrawContext)
	scrollbarDraw func(*ui.DrawContext)
	separatorDraw func(*ui.DrawContext)
	tabs          []barTab
}

func (state *State) setTabOrientation(orientation tabOrientation) bool {
	if state.tabOrientation == orientation {
		return false
	}
	state.tabOrientation = orientation
	state.applyTabOrientation()
	return true
}

// applyTabOrientation lays the tabs out for the orientation the page's choice
// already wrote.
func (state *State) applyTabOrientation() {
	state.resetTabStrip()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
}

func (state *State) resetTabStrip() {
	state.tabStrip = tabStrip{vertical: state.windowTabOrientation() == tabsVertical}
	state.chrome.geometry.valid = false
	state.verticalTabs.over, state.verticalTabs.barDrag, state.verticalTabs.resizing = false, false, false
	state.windowBarScroll = windowBarScroll{}
}

func (state *State) setVerticalTabsAutoHide(autoHide bool) bool {
	if state.verticalTabs.autoHide == autoHide {
		return false
	}
	state.verticalTabs.autoHide = autoHide
	state.verticalTabs.over, state.verticalTabs.resizing = false, false
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	return true
}

// verticalTabsWidthSlot is the animated width of the auto-hide sidebar among the
// values the canvas keeps for hitVerticalTabs.
const verticalTabsWidthSlot = 1

var verticalTabsSlideMotion = gfx.SpringMotion(200*time.Millisecond, 0)

// Hover expansion overlays the workspace; it must never resize a running PTY.
func (state *State) verticalTabsReserve(size gfx.Size) float32 {
	if state.deck.ActiveWorkspace() == 0 || state.borderlessActive() {
		return 0
	}
	return state.verticalTabsColumn(size)
}

// verticalTabsColumn is the width the sidebar takes from the window's own
// content, whether or not a session is open: a page without a deck still keeps
// it beside the workspace. The window bar centres the session's name over what
// is left of the bar, so it needs the column even before a session exists.
func (state *State) verticalTabsColumn(size gfx.Size) float32 {
	if state.tabOrientation != tabsVertical {
		return 0
	}
	if state.verticalTabs.autoHide {
		return min(verticalTabsRail, size.Width*0.4)
	}
	return state.expandedVerticalTabsWidth(size)
}

func (state *State) verticalTabsWidthLimits(size gfx.Size) (float32, float32) {
	maximum := size.Width * 0.4
	if state.verticalTabs.autoHide {
		maximum = size.Width * 0.6
	}
	return min(verticalTabsMinWidth, maximum), maximum
}

func (state *State) expandedVerticalTabsWidth(size gfx.Size) float32 {
	width := state.verticalTabs.width
	if width <= 0 {
		width = verticalTabsWidth
	}
	least, most := state.verticalTabsWidthLimits(size)
	return min(max(width, least), most)
}

func (state *State) setVerticalTabsWidth(width float32) {
	before := state.verticalTabsColumn(state.viewport)
	state.verticalTabs.width = width
	if state.verticalTabsColumn(state.viewport) != before {
		state.Resize(state.viewport)
	}
}

func (state *State) resizeVerticalTabs(width float32, size gfx.Size) {
	least, most := state.verticalTabsWidthLimits(size)
	width = min(max(width, least), most)
	if width != state.expandedVerticalTabsWidth(size) {
		state.setVerticalTabsWidth(width)
	}
}

// verticalTabsResizePointer follows the captured pointer after it leaves the
// divider. Save once at the end so a drag only writes one preference.
func (state *State) verticalTabsResizePointer(event gfx.PointerEvent) gfx.EventResult {
	view := &state.verticalTabs
	if view.resizing && (event.Kind == gfx.PointerExit || event.Target != hitVerticalTabsResize ||
		event.Kind == gfx.PointerMove && !event.Captured) {
		view.resizing = false
		state.save()
	}
	if event.Target != hitVerticalTabsResize || state.modal != modalNone {
		return gfx.EventResult{}
	}
	switch event.Kind {
	case gfx.PointerDown:
		if event.Button != gfx.PointerButtonPrimary {
			return gfx.EventResult{}
		}
		view.resizing = true
		view.resizeX, view.resizeWidth = event.X, view.bounds.Width
	case gfx.PointerMove, gfx.PointerUp:
		if !view.resizing {
			return gfx.EventResult{}
		}
		state.resizeVerticalTabs(view.resizeWidth+event.X-view.resizeX, event.Viewport)
		if event.Kind == gfx.PointerUp {
			view.resizing = false
			state.save()
		}
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (state *State) verticalTabsResizeKey(event gfx.KeyEvent) gfx.EventResult {
	if event.Target != hitVerticalTabsResize || event.Release || event.Modifiers != 0 || state.modal != modalNone {
		return gfx.EventResult{}
	}
	width := state.expandedVerticalTabsWidth(state.viewport)
	switch event.Key {
	case gfx.KeyLeft:
		width -= 16
	case gfx.KeyRight:
		width += 16
	case gfx.KeyHome:
		width, _ = state.verticalTabsWidthLimits(state.viewport)
	case gfx.KeyEnd:
		_, width = state.verticalTabsWidthLimits(state.viewport)
	default:
		return gfx.EventResult{}
	}
	state.resizeVerticalTabs(width, state.viewport)
	state.save()
	return gfx.EventResult{Handled: true, Repaint: true}
}

// trackVerticalTabs records whether the pointer is over the sidebar. The
// sidebar expands under it when auto-hide is on, and the tab list reveals its
// hover scrollbar; both only need the pointer inside the bounds, not a hit.
func (state *State) trackVerticalTabs(event gfx.PointerEvent) bool {
	view := &state.verticalTabs
	if state.windowTabOrientation() != tabsVertical ||
		state.modal != modalNone || state.tabMenu.open || state.tabDrag.pressed || event.Captured {
		return false
	}
	over := view.over
	switch event.Kind {
	case gfx.PointerDown, gfx.PointerMove:
		over = event.Target == hitVerticalTabsResize || pointInRect(event.X, event.Y, view.bounds)
	case gfx.PointerExit:
		over = false
	}
	changed := view.over != over
	view.over = over
	return changed
}

// verticalTabsScrollPointer drags the sidebar's hover scrollbar. The bar paints
// only while the pointer is over the sidebar, so a press on it pins the reveal
// until the drag ends: the list must not lose its bar under the pointer.
func (state *State) verticalTabsScrollPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	view := &state.verticalTabs
	if state.tabOrientation != tabsVertical || (event.Target != hitVerticalTabsBar && !view.barDrag) {
		return gfx.EventResult{}, false
	}
	if event.Kind == gfx.PointerDown && event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}, false
	}
	switch event.Kind {
	case gfx.PointerDown:
		thumb := view.barGeometry.VerticalThumb
		if thumb.Height <= 0 {
			return gfx.EventResult{}, false
		}
		view.barDrag = true
		view.barGrab = thumb.Height / 2
		if pointInRect(event.X, event.Y, thumb) {
			view.barGrab = event.Y - thumb.Y
		}
	case gfx.PointerMove:
		if !view.barDrag {
			return gfx.EventResult{}, false
		}
		// The bar spans the lead too, so its offset counts from the pages' top.
		state.tabStrip.offset = view.barGeometry.VerticalOffsetForThumb(event.Y-view.barGrab) - state.tabStrip.lead
	case gfx.PointerUp:
		view.barDrag = false
	default:
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// fileTabVerticalRailAt reports whether a window point belongs to the vertical
// rail painted over a file-tab page. When auto-hide expands the rail, most of
// its width overlaps the page's fixed content origin; input must stop at the
// rail rather than reaching the file manager beneath it.
func (state *State) fileTabVerticalRailAt(x, y float32) bool {
	return state.tabOrientation == tabsVertical && state.hasHostedTab() &&
		pointInRect(x, y, state.verticalTabs.bounds)
}

// verticalTabsKeyboardFocused says the keyboard has moved into the sidebar. A
// rail of icons is no place to arrive at with Tab, so the sidebar opens while the
// focus ring is on one of its controls, as it does under the pointer. Only a
// visible (keyboard) focus counts: a click leaves focus on the tab and must not
// pin the sidebar open.
func verticalTabsKeyboardFocused(canvas *gfx.Canvas) bool {
	focus := canvas.FocusVisible()
	return focus.Scope() == hitTabList || focus.Scope() == hitVerticalTabGroups || focus == hitVerticalTabsPin || focus == hitVerticalTabsNew || focus == hitVerticalTabsResize
}

// declareVerticalTabsOverlay expands the auto-hiding sidebar over the
// workspace. Its blank surface takes presses so they stay out of the pane
// below it; keyboard focus goes straight to the sidebar's controls.
func (state *State) declareVerticalTabsOverlay() {
	view := &state.verticalTabs
	if !state.sessionNavigationFolded() || !view.autoHide {
		return
	}
	page := ui.PageBounds()
	size := gfx.Size{Width: page.Width, Height: page.Height}
	width := state.verticalTabsReserve(size)
	compact := !view.over && !view.resizing && !state.tabMenu.open && !state.tabDrag.pressed &&
		!verticalTabsKeyboardFocused(ui.Canvas()) && !state.tabInlineActive()
	// Expanding over the workspace leaves the PTY at its settled size.
	target := width
	if !compact {
		target = state.expandedVerticalTabsWidth(size)
	}
	motion := verticalTabsSlideMotion
	if view.resizing {
		motion = gfx.Motion{}
	}
	width = ui.Canvas().Animate(hitVerticalTabs, verticalTabsWidthSlot, target, motion)
	// Only a fully expanded sidebar can be resized without a jump.
	resizable := !compact && width >= target-0.5 && width <= target+0.5
	compact = compact && width <= target+0.5
	if width <= 0 {
		return
	}
	bounds := gfx.Rect{Y: windowBarHeight, Width: width, Height: max(size.Height-windowBarHeight, 0)}
	view.bounds, view.pageTerminal, view.pageOverlay = bounds, state.terminalPage(), true
	view.ensureDraws(state)
	overlay := bounds
	if resizable {
		// Leave the scrollbar inside the sidebar clear of the grip.
		overlay.Width += verticalTabsGrip - 1
	}
	ui.Overlay(ui.OverlaySpec{Band: ui.LayerPaneChrome, Bounds: overlay}).Children(func() {
		ui.Stack().Width(width).FillHeight().Background(state.pal.shell).Clip().Children(func() {
			ui.Slot().Fill().HitWith(hitVerticalTabs, state.messages.TrayTitle,
				gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
			state.declareVerticalTabsContent(bounds, 0, 0, compact)
		})
		if resizable {
			state.verticalTabsGripSlot().Left(width - 1)
		}
	})
}

func (state *State) verticalTabsGripSlot() ui.Box {
	return ui.Slot().Absolute().Top(0).Bottom(0).Width(verticalTabsGrip).
		HitWith(hitVerticalTabsResize, state.messages.VerticalTabsResize,
			gfx.HitOptions{Role: gfx.RoleSeparator, Cursor: gfx.PointerCursorResizeHorizontal})
}

// declareVerticalTabsNav is the session list in the shell sidebar. On a
// management page its navigation rows scroll with the sessions.
func (state *State) declareVerticalTabsNav(width float32) {
	view := &state.verticalTabs
	bounds := view.slotRect
	bounds.Width = width
	view.bounds, view.pageTerminal, view.pageOverlay = bounds, state.terminalPage(), false
	view.ensureDraws(state)
	lead := float32(0)
	if !state.chrome.shellFullPage {
		lead = state.navigationLead()
	}
	view.slot = ui.Column().Grow(1).Basis(0).MarginSides(0, 0, 8, 0).Clip()
	view.slot.Children(func() {
		state.declareVerticalTabsContent(bounds, lead, verticalTabsNavInset, false)
	})
}

// navigationLead is the height of what scrolls ahead of the session rows in the
// rail: the page rows and the sessions' title under them.
func (state *State) navigationLead() float32 {
	pages := 0
	for _, item := range state.navPages() {
		if state.navPageShown(item.page) {
			pages++
		}
	}
	return float32(pages)*(navigationItemHeight+navigationItemGap) + verticalTabsHeader
}

// declareVerticalTabsContent declares the title, the scrolling row list and the
// footer inside c, whose content box is width wide. origin is that box's page
// origin, which the scroll strip keeps for wheel and drag routing; the rows
// themselves are laid out by the page. lead is the height of the rows that
// scroll ahead of the tabs (see tabStrip.lead): the overlay has none and keeps
// the title fixed above the rows; in the rail the page rows are that lead and
// the title scrolls after them.
func (state *State) declareVerticalTabsContent(bounds gfx.Rect, lead, inset float32, compact bool) {
	view, strip := &state.verticalTabs, &state.tabStrip
	view.pageInset = inset
	width, title := bounds.Width, railTitle(lead)
	list := verticalTabListBounds(bounds, inset, title)
	active := state.deck.ActiveWorkspace()
	pitch := verticalTabHeight + barGap
	rows := state.workspaceTabs
	if view.grouping {
		state.rebuildVerticalTabGroups(compact)
		rows = view.grouped.layout
	}
	content := max(float32(len(rows))*pitch-barGap, 0)
	// The navigation rail list is declared before the page has laid it out, so
	// its height comes from the previous paint. A first paint after the rail
	// changed has none: give the strip the window's height, which cannot hide a
	// row this paint. The settled rectangle is read back in the separator draw.
	extent := list
	if extent.Height <= 0 {
		extent.Height = max(ui.PageBounds().Height, 0)
	}
	if strip.lead != lead {
		strip.lead = lead
		if lead > 0 {
			strip.offset = -lead
		} else {
			strip.offset = max(strip.offset, 0)
			strip.hasRevealedIndex = false
		}
	}
	scroll := strip.layout(extent, content+barGap, rows, pitch, verticalTabHeight, active)
	view.pageCompact = compact
	view.scroll, view.content = scroll, content
	view.tabs = view.tabs[:0]
	ui.Column().Fill().Clip().Children(func() {
		if lead == 0 {
			ui.Slot().Height(verticalTabsHeader).Shrink(0).MarginSides(0, inset, 0, inset).Draw(view.headerDraw)
		}
		ui.Column().Grow(1).Basis(0).Shrink(1).Clip().Children(func() {
			ui.Column().Absolute().Left(0).Top(-(scroll + lead)).Width(width).Children(func() {
				if lead > 0 {
					// The page rows bring the rail's own side insets themselves,
					// so they sit as they do with the tabs across the top.
					state.declareNavigationPages()
					ui.Slot().Width(width-2*inset).Height(verticalTabsHeader).Shrink(0).MarginSides(0, 0, 0, inset).Draw(view.headerDraw)
				}
				// The rows keep the room the hover scrollbar takes on the right,
				// inside the rails's insets.
				ui.Column().Fill().MarginSides(0, inset+verticalTabsListRight, 0, inset+verticalTabsListLeft).Children(func() {
					state.declareVerticalTabsRows(list.Width, compact)
				})
			})
		})
		if compact {
			ui.Slot().Height(verticalTabsFooter).Shrink(0).Draw(view.footerDraw)
		} else {
			label := state.messages.LabelNewTab
			ui.Column().Height(verticalTabsFooter).Shrink(0).PadSides(6, 6+inset, 0, 6+inset).Children(func() {
				ui.Button(label).Secondary().Hit(hitVerticalTabsNew, label).FillWidth().Height(30)
			})
		}
		// Painted after the rows, at the page rectangle they occupy: the row
		// details the window draws, the hover scrollbar and the rail's line.
		ui.Slot().Absolute().Left(inset + verticalTabsListLeft).Right(inset + verticalTabsListRight).Top(title).Bottom(verticalTabsFooter).Draw(view.partsDraw)
		ui.Slot().Absolute().Left(inset + verticalTabsListLeft).Right(inset + 1).Top(title).Bottom(verticalTabsFooter).Draw(view.scrollbarDraw)
		ui.Slot().Absolute().Inset(0).Draw(view.separatorDraw)
	})
}

func verticalTabListBounds(bounds gfx.Rect, inset, title float32) gfx.Rect {
	return gfx.Rect{
		X: bounds.X + inset + verticalTabsListLeft, Y: bounds.Y + title,
		Width:  max(bounds.Width-2*inset-verticalTabsListLeft-verticalTabsListRight, 0),
		Height: max(bounds.Height-title-verticalTabsFooter, 0),
	}
}

// railTitle is the height of the title fixed above the rows: the overlay's. In
// the rail the title scrolls with the page rows ahead of the rows.
func railTitle(lead float32) float32 {
	if lead > 0 {
		return 0
	}
	return verticalTabsHeader
}

// ensureDraws makes the sidebar's Draw method values once. A method value in a
// paint would allocate one per frame.
func (view *verticalTabs) ensureDraws(state *State) {
	if view.headerDraw != nil {
		return
	}
	view.headerDraw = state.drawVerticalTabsHeader
	view.footerDraw = state.drawVerticalTabsFooter
	view.partsDraw = state.drawVerticalTabsParts
	view.scrollbarDraw = state.drawVerticalTabsScrollbar
	view.separatorDraw = state.drawVerticalTabsSeparator
}

// declareVerticalTabsRows declares the sidebar's tab rows in the page. width and
// compact are the list's this paint.
func (state *State) declareVerticalTabsRows(width float32, compact bool) {
	view := &state.verticalTabs
	ui.Column().Fill().Children(func() {
		if view.grouping {
			state.declareGroupedVerticalTabs(width, compact)
			return
		}
		for index, workspace := range state.workspaceTabs {
			view.tabs = append(view.tabs, state.declareWorkspaceTab(workspace, width, verticalTabHeight, 0, gfx.Point{Y: view.scroll + state.tabStrip.lead}, true, compact, index+1))
		}
	})
}

// drawVerticalTabsHeader paints the sidebar's name and the auto-hide pin.
func (state *State) drawVerticalTabsHeader(d *ui.DrawContext) {
	view, pal, m := &state.verticalTabs, state.pal, state.messages
	bounds := d.Rect
	if !view.pageCompact {
		d.Canvas.Label(m.TrayTitle, gfx.Rect{X: bounds.X + 8, Y: bounds.Y, Width: max(bounds.Width-48, 0), Height: verticalTabsHeader},
			gfx.TextStyle{Size: metrics.FontSizeS, Color: pal.muted, Weight: gfx.WeightSemibold})
	}
	if view.pageTerminal {
		hint, icon := m.VerticalTabsAutoHide, uint8(iconChevronLeft)
		if view.autoHide {
			hint, icon = m.VerticalTabsPin, iconColumns2
		}
		state.paintIconButton(d.Canvas, hitVerticalTabsPin, icon,
			gfx.Rect{X: bounds.X + bounds.Width - 36, Y: bounds.Y + 6, Width: 28, Height: 28}, hint, false, iconButtonQuiet, pal.shell)
	}
}

// drawVerticalTabsFooter paints the compact sidebar's new-tab icon button; the wide
// sidebar's is a page button.
func (state *State) drawVerticalTabsFooter(d *ui.DrawContext) {
	m := state.messages
	bounds := d.Rect
	button := gfx.Rect{X: bounds.X + 6, Y: bounds.Y + 6, Width: max(bounds.Width-12, 0), Height: 30}
	state.paintIconButton(d.Canvas, hitVerticalTabsNew, iconPlus, button, m.LabelNewTab, false, iconButtonQuiet, state.pal.shell)
}

// drawVerticalTabsParts paints what follows the rows: the path under a tab's
// name, its host badge and light, and a group header's host badge.
func (state *State) drawVerticalTabsParts(d *ui.DrawContext) {
	view := &state.verticalTabs
	state.paintWorkspaceTabParts(d.Canvas, d.Rect, view.tabs)
	if view.grouping {
		state.paintVerticalTabGroupIcons(d.Canvas)
	}
}

// drawVerticalTabsScrollbar paints the hover scrollbar over the row list. The
// window keeps the offset and routes the wheel; this only paints and names the
// bar the pointer drags. The bar spans the lead too, so it stands for the whole
// list the wheel moves.
func (state *State) drawVerticalTabsScrollbar(d *ui.DrawContext) {
	view, m := &state.verticalTabs, state.messages
	lead := state.tabStrip.lead
	view.barGeometry = base.LayoutScrollArea(d.Rect, gfx.Size{Width: d.Rect.Width, Height: view.content + lead},
		base.ScrollAreaLayout{OffsetY: view.scroll + lead, BarSize: scrollbarHoverSize})
	paintScrollbarBar(d.Canvas, state.Theme(), view.barGeometry, true,
		hitVerticalTabsBar, m.VerticalTabsScrollbar, "", view.over || view.barDrag, false)
}

// drawVerticalTabsSeparator records inline list geometry for wheel and drag
// routing and paints the grip edge when the sidebar can be resized.
func (state *State) drawVerticalTabsSeparator(d *ui.DrawContext) {
	view, pal := &state.verticalTabs, state.pal
	bounds := d.Rect
	if !view.pageOverlay {
		// The rail list is laid out now; the declaration had only the previous
		// paint's rectangle. Keep the page-coordinate geometry current for the
		// wheel and the drag, without moving the rows this paint already placed.
		view.bounds = bounds
		lead := state.tabStrip.lead
		list := verticalTabListBounds(bounds, view.pageInset, railTitle(lead))
		state.tabStrip.area, state.tabStrip.origin = list, list.Y
		state.tabStrip.max = max(view.content-list.Height, -lead)
	}
	if view.pageOverlay || !view.autoHide {
		line := pal.line
		if view.resizing || d.Canvas.Hovered() == hitVerticalTabsResize || d.Canvas.FocusVisible() == hitVerticalTabsResize {
			line = pal.accent
		}
		d.Canvas.Fill(gfx.Rect{X: bounds.X + bounds.Width - 1, Y: bounds.Y, Width: 1, Height: bounds.Height}, line)
	}
}

func (state *State) paintWorkspaceTabParts(canvas *gfx.Canvas, strip gfx.Rect, tabs []barTab) {
	canvas.Clip(strip)
	defer canvas.Unclip()
	for index := range tabs {
		tab := &tabs[index]
		if tab.glided {
			// The parts move with the tab they sit on: the same place, so the
			// same offset, as the tab's own group.
			rect := tab.box.Rect()
			canvas.BeginGlide(tab.id, 0, gfx.Point{X: rect.X + tab.glideScroll.X, Y: rect.Y + tab.glideScroll.Y}, tabGlideMotion)
		}
		editing := !tab.compact && state.tabInlineEditing(tab.workspace.ID)
		alert := tab.program != programAlertNone || tab.output != outputAlertNone
		if tab.keepLabelEnd && !alert && !editing {
			bounds := tab.title.Rect()
			label := elideTabLabel(tab.label, func(value string) bool {
				return canvas.TextWidthWeight(value, metrics.FontSizeS, gfx.WeightMedium) <= bounds.Width
			})
			canvas.Label(label, bounds, gfx.TextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium, Color: tab.foreground})
		}
		var session *Session
		if pane, ok := state.deck.Pane(tab.workspace.ID, tab.workspace.ActivePane); ok && pane.SessionID != 0 {
			session, _ = state.sessionByIDPointer(uint32(pane.SessionID))
		}
		if alert && !tab.compact && !editing {
			state.paintTabAlertTitle(canvas, tab, strip)
		}
		if tab.compact || !state.tabIconsHidden {
			badge := tab.badge.Rect()
			if tab.settings {
				icon := gfx.Rect{X: badge.X + (badge.Width-16)/2, Y: badge.Y + (badge.Height-16)/2, Width: 16, Height: 16}
				canvas.DrawIcon(lucideIcons[iconSettings], icon, tab.foreground)
			} else if tab.document {
				icon := icons.FilePenLine
				if tab.documentNote {
					icon = icons.StickyNote
				}
				box := gfx.Rect{X: badge.X + (badge.Width-15)/2, Y: badge.Y + (badge.Height-15)/2, Width: 15, Height: 15}
				canvas.DrawIcon(icon, box, tab.foreground)
			} else if session != nil {
				state.paintTabBadge(canvas, session, badge, tab.background)
			} else if state.tabOrientation == tabsVertical {
				canvas.DrawIcon(lucideIcons[iconTerminal], badge, state.pal.muted)
			}
		}
		if editing {
			// The name field takes the light's room while it is open.
			state.paintTabInlineField(canvas, tab.title.Rect())
		} else if session != nil {
			kind, dot := state.sessionLight(session)
			var light gfx.Rect
			if tab.compact {
				badge := tab.badge.Rect()
				light = gfx.Rect{X: badge.X + badge.Width - 5, Y: badge.Y + badge.Height - 5, Width: 5, Height: 5}
			} else {
				light = tab.light.Rect()
			}
			paintLight(canvas, light.X+light.Width/2, light.Y+light.Height/2, kind, dot, tab.background)
		}
		if tab.compact && tab.program != programAlertNone {
			state.paintCompactProgramAlert(canvas, tab.badge.Rect(), tab.program)
		}
		if tab.workspace.ID != 0 {
			state.openTabMenuOn(canvas, tab.workspace.ID, tab.id, tab.closeID)
		}
		if tab.glided {
			canvas.EndPose()
		}
	}
}
