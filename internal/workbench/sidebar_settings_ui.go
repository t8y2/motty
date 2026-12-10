package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The Sidebar group of Settings is one row, like the toolbar groups: it names
// the pages the sidebar shows and opens a dialog to choose them. The dialog is
// declared the way the toolbar editor is — the same width, the same card rows
// in a page List, the same footer — so the two read as one settings page.
// Hiding is the entry only, so the page keeps its section, shortcuts and
// command entry.

var sidebarSettingsHits = tree.Feature("sidebar-settings")

var (
	hitSidebarSettingsOpen    = tree.ID(settingsHits, "sidebar-customize")
	hitSidebarSettingsClose   = tree.ID(sidebarSettingsHits, "close")
	hitSidebarSettingsDismiss = tree.ID(sidebarSettingsHits, "dismiss")
	hitSidebarSettingsShowAll = tree.ID(sidebarSettingsHits, "show-all")
	hitSidebarToggles         = tree.Sub(sidebarSettingsHits, tree.Name("toggle"))
	hitSidebarHandles         = tree.Sub(sidebarSettingsHits, tree.Name("handle"))
)

// The dialog's rows are the toolbar editor's card rows and gaps, so a page's
// switch sits where a toolbar entry's does.
const (
	sidebarEntryCardHeight = toolbarEntryCardHeight
	sidebarEntryGap        = toolbarEntryGap
	sidebarEntryHeight     = toolbarEntryHeight
)

type sidebarSettingsUI struct {
	// pages are the rows' pages, in the sidebar's order: Hosts first by
	// default, and every page the user may move or hide.
	pages []sidebarPage
	// rows is the entries' list, declared as a page List: it scrolls with the
	// page's wheel and key routing, as the toolbar editor's does.
	rows ui.ListState
	// body and footer declare the dialog's parts, and current is the C they
	// declare with. They are made once, when the dialog opens, so a paint does
	// not allocate them again; current is only read while the page declares.
	body, footer func()
	current      ui.C
	rowDecl      func(ui.ListRow)
	bodyHeight   float32
	list         ui.Box
	// summary is the switch count under the settings row; the counts and the
	// format it was built from keep a paint from formatting it again.
	summary       string
	summaryShown  int
	summaryTotal  int
	summaryFormat string
}

// sidebarShown counts the sidebar pages on show and the pages the dialog offers.
func (state *State) sidebarShown() (shown, total int) {
	for _, item := range sidebarPages {
		if item.page == navPageHosts {
			continue
		}
		total++
		if !state.hiddenNav.has(item.page) {
			shown++
		}
	}
	return shown, total
}

// paintSidebarSettingsRow declares the General page's Sidebar row: the count the
// dialog's switches add up to, and the way in.
func (state *State) paintSidebarSettingsRow(page *settingsPage) {
	m, editor := state.messages, &state.sidebarEditor
	shown, total := state.sidebarShown()
	if editor.summary == "" || editor.summaryShown != shown || editor.summaryTotal != total || editor.summaryFormat != m.SettingsSidebarShownFmt {
		editor.summary = fmt.Sprintf(m.SettingsSidebarShownFmt, shown, total)
		editor.summaryShown, editor.summaryTotal, editor.summaryFormat = shown, total, m.SettingsSidebarShownFmt
	}
	page.actionRow(m.SettingsSidebar, editor.summary, false,
		components.ButtonAction{ID: hitSidebarSettingsOpen, Label: m.Toolbars.Customize, Variant: components.ButtonOutline})
}

func (state *State) openSidebarSettings() {
	editor := &state.sidebarEditor
	*editor = sidebarSettingsUI{pages: state.navPages()}
	editor.body = func() { state.declareSidebarSettingsBody(editor.current) }
	editor.footer = func() { state.declareSidebarSettingsFooter(editor.current) }
	editor.rowDecl = state.declareSidebarEntry
	editor.rows.Key = func(i int) int { return int(editor.pages[i].page) }
	editor.rows.Label = func(i int) string { return state.navPageLabel(editor.pages[i].page) }
	editor.rows.NoTypeahead = true
	editor.rows.Reorder = func(rows []int, to int) { state.moveSidebarPage(rows[0], to) }
	editor.rows.Handle = hitSidebarHandles
	state.modal = modalSidebarSettings
}

// clickSidebarSettings handles the dialog's switches and buttons.
func (state *State) clickSidebarSettings(id gfx.ID) {
	switch {
	case id == hitSidebarSettingsClose || id == hitSidebarSettingsDismiss:
		state.closeModal()
		return
	case id == hitSidebarSettingsShowAll:
		state.hiddenNav = 0
	case id == hitSettingsHideAppNavigation:
		state.appNavigation = appNavigationState{hide: !state.appNavigation.hide}
		state.enableNavigationForHiddenSidebar()
		state.refitToolbarDock()
	case id.Scope() == hitSidebarToggles:
		page := navPage(item(id))
		if page == navPageHosts || page >= navPageCount {
			return
		}
		state.hiddenNav = state.hiddenNav.set(page, !state.hiddenNav.has(page))
	default:
		return
	}
	state.save()
}

// sidebarSettingsKey closes the dialog on Escape, as the toolbar editor does:
// the page's List owns the keys it routes, so the dialog keeps its own.
func (state *State) sidebarSettingsKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalSidebarSettings {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape && !event.Release && !event.Repeat {
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// sidebarSettingsScroll gives the wheel over the pages to the page's list and
// keeps it from reaching what lies behind the dialog.
func (state *State) sidebarSettingsScroll(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.sidebarEditor.list.Rect()) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

const sidebarVisibilityControlsHeight = 68

// declareSidebarSettings declares the navigation controls and the page list.
func (state *State) declareSidebarSettings(c ui.C) {
	if state.modal != modalSidebarSettings {
		return
	}
	editor, m := &state.sidebarEditor, state.messages
	listHeight := float32(len(editor.pages)) * sidebarEntryHeight
	viewport := dialogViewport(c)
	editor.bodyHeight = min(listHeight+sidebarVisibilityControlsHeight, max(viewport.Height-250, 96))
	editor.current = c
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.SettingsSidebar, Description: m.SettingsSidebarHint,
		Width: formWidth, Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitSidebarSettingsDismiss, CloseID: hitSidebarSettingsClose,
	})
	dialog.Body(editor.body)
	dialog.Footer(editor.footer)
}

// declareSidebarSettingsBody declares the dialog's body: the pages' list in
// the room the dialog leaves for it.
func (state *State) declareSidebarSettingsBody(c ui.C) {
	editor := &state.sidebarEditor
	m, theme := state.messages, c.Theme()
	ui.Column(c).FillWidth().Height(editor.bodyHeight).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Height(sidebarVisibilityControlsHeight).Shrink(0).PadSides(0, 12, 6, 8).Gap(12).Items(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, m.HideAppNavigation).FontSize(theme.Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).Ellipsis()
				ui.Paragraph(c, m.HideAppNavigationDescription, 2).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).LineHeight(16)
			})
			ui.Switch(c, state.pageFlag(state.appNavigation.hide), "").Hit(hitSettingsHideAppNavigation, m.HideAppNavigation).Shrink(0)
		})
		editor.list = ui.List(c, &editor.rows, len(editor.pages), editor.rowDecl).Grow(1).MinHeight(0).FillWidth().
			PadSides(0, 14, 0, 0).AlwaysScrollbars().ScrollbarSize(14).
			Label(state.messages.SettingsSidebar)
	})
}

// declareSidebarSettingsFooter declares the dialog's actions in its footer.
func (state *State) declareSidebarSettingsFooter(c ui.C) {
	m := state.messages
	state.dialogActionFooter(c,
		components.ButtonAction{ID: hitSidebarSettingsShowAll, Label: m.SettingsSidebarShowAll, Variant: components.ButtonOutline},
		components.ButtonAction{ID: hitSidebarSettingsClose, Label: m.Toolbars.Close, Variant: components.ButtonSecondary},
	)
}

// declareSidebarEntry declares one page of the dialog's list: its drag handle,
// icon, name and switch, in a card row the list measures and scrolls. Hosts
// can be moved like any row but not hidden, so its switch is disabled.
func (state *State) declareSidebarEntry(row ui.ListRow) {
	c, editor, theme := row.C, &state.sidebarEditor, state.Theme()
	page := editor.pages[row.Index]
	label := state.navPageLabel(page.page)
	checked := !state.hiddenNav.has(page.page)
	color := theme.Foreground
	if !checked {
		color = theme.MutedForeground
	}
	// The List measures the element it declares. Give it the card and the gap as
	// one row so scrolling reaches the card's whole height at the end.
	row.Element.Height(sidebarEntryHeight).Children(func() {
		ui.Row(c).FillWidth().Height(sidebarEntryCardHeight).MarginBottom(sidebarEntryGap).PadSides(0, 7, 0, 3).Gap(8).Items(ui.Center).
			Radius(theme.Metrics.RadiusControl).Border(1, theme.Border).Background(theme.Background).Children(func() {
			// The handle is named by its row: the list starts a drag from the handle
			// the row's index names (ListState.Handle).
			reorderHandle(c, hitSidebarHandles.At(row.Index), label, false, sidebarEntryCardHeight)
			ui.Row(c).Grow(1).Gap(10).Items(ui.Center).Children(func() {
				ui.Icon(c, lucideIcons[page.icon]).Size(18, 18).Color(color).Shrink(0)
				ui.Text(c, label).FontSize(theme.Metrics.FontSizeM).Color(color).Ellipsis().Grow(1)
				ui.Switch(c, state.pageFlag(checked), "").Hit(hitSidebarToggles.At(int(page.page)), label).
					Disabled(page.page == navPageHosts).Shrink(0)
			})
		})
	})
}
