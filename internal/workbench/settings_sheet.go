package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// A settings sheet is an editor that a settings row opens over the page's
// content, with the category list still beside it: the toolbars' and the
// sidebar's editors. Its header says what it edits, with ‹ Back to the page
// and the editor's actions; Escape goes back too. The page under it keeps its
// scroll, so Back returns to the row that opened the sheet.

var settingsSheetHits = tree.Feature("settings-sheet")

var hitSettingsSheetBack = tree.ID(settingsSheetHits, "back")

// settingsSheet is which editor covers the page, if any.
type settingsSheet uint8

const (
	settingsSheetNone settingsSheet = iota
	settingsSheetToolbar
	settingsSheetSidebar
)

// openSettingsSheet shows an editor over the page, which stays where it is.
func (state *State) openSettingsSheet(sheet settingsSheet, opener gfx.ID) {
	view := &state.settings
	// The row's button that opened it takes the focus back on the way out.
	view.sheetOpener = opener
	view.sheet = sheet
	view.sheetFocus = hitSettingsSheetBack
}

// closeSettingsSheet takes the sheet away, leaving the focus where it is:
// what closed it (a search, a category) has its own.
func (state *State) closeSettingsSheet() {
	state.settings.sheetOpener = gfx.ID{}
	state.leaveSettingsSheet()
}

// backFromSettingsSheet is Back: the page again, with the focus on the row's
// button that opened the sheet.
func (state *State) backFromSettingsSheet() {
	state.leaveSettingsSheet()
}

func (state *State) leaveSettingsSheet() {
	switch state.settings.sheet {
	case settingsSheetSidebar:
		state.sidebarEditor = sidebarSettingsUI{}
	}
	view := &state.settings
	if view.sheet != settingsSheetNone {
		view.sheetFocus = view.sheetOpener
	}
	view.sheet, view.sheetOpener = settingsSheetNone, gfx.ID{}
}

// settingsSheetShown says an editor covers the page.
func (state *State) settingsSheetShown() bool {
	return state.settings.sheet != settingsSheetNone && state.activeSection == sectionSettings
}

// declareSettingsSheet declares the editor in the page's own column: its
// header and its body, which fills what is left.
func (state *State) declareSettingsSheet(margin float32) {
	pal, m := state.pal, state.messages
	var title, hint string
	var actions []components.ButtonAction
	var body func()
	switch state.settings.sheet {
	case settingsSheetToolbar:
		editor := &state.toolbarEditor
		title, hint = state.toolbarGroupName(editor.group), m.Toolbars.Hint
		actions = state.toolbarSheetActions()
		body = editor.body
	case settingsSheetSidebar:
		title, hint = m.SettingsSidebar, m.SettingsSidebarHint
		actions = []components.ButtonAction{{ID: hitSidebarSettingsShowAll, Label: m.SettingsSidebarShowAll, Variant: components.ButtonDefault}}
		body = state.sidebarEditor.body
	default:
		return
	}
	// The actions share the title's line while both fit; in a narrow column
	// they go on a line of their own under it, so the title stays readable.
	canvas, gap := ui.Canvas(), float32(10)
	back := "‹ " + m.SettingsSheetBack
	need := canvas.TextWidth(back, metrics.FontSizeM) + 24 + gap + canvas.TextWidthWeight(title, 20, gfx.WeightBold) + gap
	for _, action := range actions {
		need += canvas.TextWidth(action.Label, metrics.FontSizeM) + 28 + gap
	}
	column := min(state.settings.sheetWidth, settingsColumnMax+2*margin) - 2*margin
	beside := column <= 0 || need <= column
	buttons := func() {
		for _, action := range actions {
			ui.Button(action.Label).Small().Variant(action.Variant).Hit(action.ID, action.Label).Shrink(0)
		}
	}
	// Escape is Back, wherever the focus is in the sheet; an open popup in it,
	// such as a dock zone's list, takes Escape first and closes.
	if canvas := ui.Canvas(); canvas != nil {
		canvas.SetEscapeTarget(hitSettingsSheetBack)
	}
	ui.Column().Fill().DrawOver(func(d *ui.DrawContext) {
		// The header is laid out from the width the last paint gave the
		// column: a new width paints once more with it.
		if d.Rect.Width != state.settings.sheetWidth {
			state.settings.sheetWidth = d.Rect.Width
			d.Canvas.RequestFrame()
		}
	}).Children(func() {
		ui.Row().FillWidth().MinHeight(settingsHeaderHeight).Shrink(0).Justify(ui.Center).Children(func() {
			ui.Column().FillWidth().MaxWidth(settingsColumnMax).MarginSides(settingsPageTop, margin, 12, margin).Gap(8).Children(func() {
				ui.Row().FillWidth().Gap(gap).Items(ui.Center).Children(func() {
					ui.Button(back).Small().Variant(components.ButtonGhost).Hit(hitSettingsSheetBack, m.SettingsSheetBack).Shrink(0).Children(func() {
						ui.Text(back)
					})
					ui.Text(title).FontSize(20).Bold().Color(pal.text).LineHeight(28).Ellipsis().Grow(1)
					if beside {
						buttons()
					}
				})
				if !beside {
					// The actions fold onto more lines in a column too narrow for them.
					ui.Flow().FillWidth().Gap(gap).LineGap(gap).Items(ui.Center).Children(buttons)
				}
			})
		})
		ui.Row().FillWidth().Grow(1).Basis(0).Justify(ui.Center).Children(func() {
			ui.Column().FillWidth().FillHeight().MaxWidth(settingsColumnMax).MarginSides(0, margin, settingsPageBottom, margin).Gap(12).Children(func() {
				ui.Paragraph(hint, 2).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(16).Shrink(0)
				ui.Column().FillWidth().Grow(1).Basis(0).Children(body)
			})
		})
	})
}

// toolbarSheetActions are the toolbar editor's actions in the sheet's header.
func (state *State) toolbarSheetActions() []components.ButtonAction {
	m := state.messages.Toolbars
	return []components.ButtonAction{
		{ID: hitToolbarEnableAll, Label: m.EnableAll, Variant: components.ButtonDefault},
		{ID: hitToolbarDisableAll, Label: m.DisableAll, Variant: components.ButtonDefault},
		{ID: hitToolbarReset, Label: m.Reset, Variant: components.ButtonDefault},
	}
}

// clickSettingsSheet handles the sheet's own button and passes the rest to
// its editor.
func (state *State) clickSettingsSheet(id gfx.ID) bool {
	if !state.settingsSheetShown() {
		return false
	}
	if id == hitSettingsSheetBack {
		state.backFromSettingsSheet()
		return true
	}
	switch state.settings.sheet {
	case settingsSheetToolbar:
		if tree.Within(id.Scope(), toolbarSettingsHits) || id == hitSettingsRDPFloatingHosts {
			state.clickToolbarSettings(id)
			return true
		}
	case settingsSheetSidebar:
		if tree.Within(id.Scope(), sidebarSettingsHits) || id == hitSettingsHideAppNavigation {
			state.clickSidebarSettings(id)
			return true
		}
	}
	return false
}

// settingsSheetKey goes back to the page on Escape.
func (state *State) settingsSheetKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if !state.settingsSheetShown() || state.modal != modalNone {
		return gfx.EventResult{}, false
	}
	// The search field's Escape empties its query first.
	if event.Target == hitSettingsSearch && state.settings.search.RuneCount() > 0 {
		return gfx.EventResult{}, false
	}
	if event.Key != gfx.KeyEscape || event.Release || !state.settingsSheetOwns(event.Target) {
		return gfx.EventResult{}, false
	}
	// A held Escape that closed a popup does not go on to close the sheet.
	if event.Repeat || state.windowPage().Overlay() {
		return gfx.EventResult{Handled: event.Repeat}, event.Repeat
	}
	state.backFromSettingsSheet()
	return gfx.EventResult{Handled: true, Repaint: true}, true
	return gfx.EventResult{}, false
}

// scrollSettingsSheet gives the wheel over the editor's list to the list.
func (state *State) scrollSettingsSheet(event gfx.ScrollEvent) gfx.EventResult {
	// The category list beside the sheet scrolls as ever.
	if pointInRect(event.X, event.Y, state.settings.navRect) {
		return state.scrollSettings(event)
	}
	switch state.settings.sheet {
	case settingsSheetToolbar:
		return state.toolbarSettingsScroll(event)
	case settingsSheetSidebar:
		return state.sidebarSettingsScroll(event)
	}
	return gfx.EventResult{Handled: true}
}

// takeSettingsSheetFocus gives the focus asked for as a sheet opened or
// closed: Back as it opens, the row's button that opened it as it closes.
func (state *State) takeSettingsSheetFocus() {
	view := &state.settings
	if view.sheetFocus.IsZero() {
		return
	}
	if canvas := ui.Canvas(); canvas != nil {
		canvas.RequestFocusOnce(view.sheetFocus)
	}
	view.sheetFocus = gfx.ID{}
}

// settingsSheetOwns says the focus is the sheet's, or the settings page's
// around it, so Escape there is Back: a panel docked beside settings, such as
// the assistant, keeps its own Escape.
func (state *State) settingsSheetOwns(target gfx.ID) bool {
	return target.IsZero() || target == hitSettingsViewport || target == hitSettingsSheetBack ||
		tree.Within(target.Scope(), settingsHits) || tree.Within(target.Scope(), toolbarSettingsHits) ||
		tree.Within(target.Scope(), sidebarSettingsHits) || tree.Within(target.Scope(), settingsSheetHits)
}
