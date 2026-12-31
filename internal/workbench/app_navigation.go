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
	hide               bool
	temporarilyToggled bool
	menu               bool
	anchor             gfx.Rect
}

func (state *State) appNavigationButtonShown() bool {
	return state.toolbarVisible(toolbarWindow, hitAppNavigation)
}

// Keep a way back to navigation when the sidebar is hidden. A later toolbar
// edit can hide the button again without changing the sidebar preference.
func (state *State) enableNavigationForHiddenSidebar() {
	if !state.appNavigation.hide {
		return
	}
	entries := state.toolbars.customize(toolbarWindow)
	for i := range entries {
		if entries[i].Key == "app-navigation" {
			entries[i].Enabled = true
			return
		}
	}
}

func (state *State) appNavigationPagesHidden() bool {
	if state.terminalOnly || state.elevated {
		return false
	}
	if state.appNavigation.temporarilyToggled && !state.appNavigationUsesMenu() {
		return !state.appNavigation.hide
	}
	return state.appNavigation.hide
}

// sessionNavigationFolded keeps the toolbar menu available when the vertical
// sidebar has folded away its page links.
func (state *State) sessionNavigationFolded() bool {
	return state.verticalTabsInRail() && (state.terminalPage() || state.hasHostedTab())
}

func (state *State) appNavigationUsesMenu() bool {
	return state.terminalPage() || state.hasHostedTab() || state.verticalTabsInRail()
}

func (state *State) toggleAppNavigation() {
	if !state.appNavigationButtonShown() || state.modal != modalNone {
		return
	}
	if state.appNavigationUsesMenu() {
		state.appNavigation.anchor = state.toolbarDockBounds(hitAppNavigation)
		if state.appNavigation.anchor.Width == 0 {
			// Navigation was selected from the top toolbar's overflow menu.
			state.appNavigation.anchor = gfx.Rect{X: state.toolbarDock.menuAt.X, Y: state.toolbarDock.menuAt.Y}
		}
		state.appNavigation.menu = !state.appNavigation.menu
		return
	}
	state.appNavigation.temporarilyToggled = !state.appNavigation.temporarilyToggled
}

func (state *State) declareAppNavigationMenu() {
	nav := &state.appNavigation
	if !nav.menu {
		return
	}
	if !state.appNavigationUsesMenu() || state.modal != modalNone || !state.appNavigationButtonShown() {
		nav.menu = false
		return
	}
	ui.PopupLayer(dialogLayer)
	ui.MenuAt(&nav.menu, nav.anchor, func(menu *ui.MenuItems) {
		for _, page := range state.navPages() {
			if !state.hiddenNav.has(page.page) && menu.Item(state.navPageLabel(page.page)).Clicked() {
				ui.After(func() { state.click(page.id, true) })
			}
		}
		menu.Separator()
		if state.appLockEnabled() && menu.Item(state.messages.AppLock.Lock).Clicked() {
			ui.After(func() { state.click(hitAppLock, true) })
		}
		if menu.Item(state.messages.NavSettings).Clicked() {
			ui.After(func() { state.click(hitSettings, true) })
		}
	})
}
