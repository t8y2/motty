package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hitSettingsHideAppNavigation = tree.ID(settingsHits, "hide-app-navigation")
	hitAppNavigation             = tree.ID(shellHits, "show-app-navigation")
)

type appNavigationState struct {
	hide     bool
	revealed bool
	menu     bool
}

func (state *State) appNavigationButtonShown() bool {
	return state.appNavigation.hide && !state.terminalOnly && !state.elevated
}

func (state *State) appNavigationPagesHidden() bool {
	return state.appNavigationButtonShown() && (!state.appNavigation.revealed || state.appNavigationUsesMenu())
}

func (state *State) appNavigationUsesMenu() bool {
	return state.terminalPage() || state.activeSFTPWindow() != nil || state.verticalTabsInRail()
}

func (state *State) toggleAppNavigation() {
	if !state.appNavigationButtonShown() || state.modal != modalNone {
		return
	}
	if state.appNavigationUsesMenu() {
		state.appNavigation.menu = !state.appNavigation.menu
		return
	}
	state.appNavigation.revealed = !state.appNavigation.revealed
}

func (state *State) declareAppNavigationButton(c ui.C, probe bool) {
	if !state.appNavigationButtonShown() {
		return
	}
	if probe {
		ui.Slot(c).Size(barButtonSize, barButtonSize).Shrink(0)
		return
	}
	nav := &state.appNavigation
	useMenu := state.appNavigationUsesMenu()
	if !useMenu || state.modal != modalNone {
		nav.menu = false
	}
	open := nav.menu || !useMenu && nav.revealed
	label, style := state.messages.ShowAppNavigation, iconButtonQuiet
	if open {
		label, style = state.messages.HideAppNavigation, iconButtonActive
	}
	button := state.declareIconButtonWithOptions(c, hitAppNavigation, iconPanelsTopLeft, label, false, style, 16,
		gfx.HitOptions{Expandable: true, Expanded: open}).Size(barButtonSize, barButtonSize).Shrink(0)
	if !nav.menu {
		return
	}
	ui.PopupLayer(c, dialogLayer)
	ui.Menu(c, button, &nav.menu, func(menu *ui.MenuItems) {
		for _, page := range state.navPages() {
			if !state.hiddenNav.has(page.page) && menu.Item(state.navPageLabel(page.page)).Clicked() {
				c.After(func() { state.click(page.id, true) })
			}
		}
		menu.Separator()
		if state.appLockEnabled() && menu.Item(state.messages.AppLock.Lock).Clicked() {
			c.After(func() { state.click(hitAppLock, true) })
		}
		if menu.Item(state.messages.NavSettings).Clicked() {
			c.After(func() { state.click(hitSettings, true) })
		}
	})
}
