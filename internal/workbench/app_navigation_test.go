package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func TestHideAppNavigationSettingIsAboveTheSidebarPages(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		state := newTestState(t, freshOptions(t))
		state.setLanguage(language)
		state.activeSection, state.settingsCategory = sectionSettings, settingsLayout
		size := gfx.Size{Width: 640, Height: 480}
		canvas, _ := paintAt(state, size)
		if _, ok := hitByID(canvas, hitSettingsHideAppNavigation); ok {
			t.Fatal("the old general-page control is still visible")
		}
		state.Click(hitSidebarSettingsOpen)
		driver := paneDriver(t, state, size)
		toggle := hitOf(t, driver, hitSettingsHideAppNavigation).Bounds
		if toggle.Bottom() > state.sidebarEditor.list.Rect().Y {
			t.Fatal("the visibility switch overlaps the list")
		}
		before := state.hiddenNav
		if err := driver.Click(toggle.X+toggle.Width/2, toggle.Y+toggle.Height/2); err != nil {
			t.Fatal(err)
		}
		if !state.snapshot().HideAppNavigation || !state.appNavigationButtonShown() || state.hiddenNav != before || state.modal != modalSidebarSettings {
			t.Fatal("hiding the sidebar must keep navigation reachable and preserve the page choices")
		}
	}
}

func TestAppNavigationIsOptInAndReachableOnTheHostsPage(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitHome)
	if !state.navigationRailShown() || state.appNavigationButtonShown() {
		t.Fatal("the default changed the application navigation")
	}
	state.restoreSettings(savedState{HideAppNavigation: true, Toolbars: &savedToolbars{Window: []toolbarEntry{
		{Key: "settings", Enabled: true},
		{Key: "local-terminal", Enabled: false},
	}}})
	if !state.appNavigationButtonShown() || state.navigationRailShown() {
		t.Fatal("an older hidden-sidebar preference lost its navigation button")
	}
	state.openToolbarSettings(toolbarWindow)
	editor := paneDriver(t, state, gfx.Size{Width: 1200, Height: 1000})
	toggle := hitOf(t, editor, hitToolbarToggles.At(toolbarEntryIndex(toolbarWindow, "app-navigation"))).Bounds
	if err := editor.Click(toggle.X+toggle.Width/2, toggle.Y+toggle.Height/2); err != nil {
		t.Fatal(err)
	}
	saved := state.snapshot()
	state.restoreSettings(saved)
	if state.appNavigationButtonShown() {
		t.Fatal("restoring an explicitly hidden navigation button enabled it again")
	}
	if err := editor.Click(toggle.X+toggle.Width/2, toggle.Y+toggle.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.appNavigationButtonShown() || state.navigationRailShown() {
		t.Fatal("clicking the navigation switch should enable the button and keep the sidebar hidden")
	}
	state.closeModal()
	for _, width := range []float32{1100, 1400} {
		canvas, _ := paintAt(state, gfx.Size{Width: width, Height: 760})
		nav, shown := hitByID(canvas, hitAppNavigation)
		settings, ready := hitByID(canvas, hitWindowSettings)
		if !shown || !ready || nav.Bounds.Right() > settings.Bounds.X || settings.Bounds.Right() > width {
			t.Fatalf("navigation and settings must fit at width %v, navigation=%+v settings=%+v", width, nav.Bounds, settings.Bounds)
		}
		if _, shown := hitByID(canvas, hitWindowLocalTerminal); shown {
			t.Fatal("hiding navigation ignored the saved toolbar preferences")
		}
	}
	driver := paneDriver(t, state, panelWide)
	hit := hitOf(t, driver, hitAppNavigation).Bounds
	if state.navigationRailShown() {
		t.Fatal("the navigation rail occupied room with the preference enabled")
	}
	if err := driver.Click(hit.X+hit.Width/2, hit.Y+hit.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.navigationRailShown() || !state.paintsHostsPage() {
		t.Fatal("the recovery button did not reveal navigation on the standard hosts page")
	}
	if err := driver.Click(hit.X+hit.Width/2, hit.Y+hit.Height/2); err != nil {
		t.Fatal(err)
	}
	if state.navigationRailShown() || !state.snapshot().HideAppNavigation {
		t.Fatal("the temporary reveal changed the saved preference")
	}
}

func TestAppNavigationMenuDoesNotResizeOrCloseRDP(t *testing.T) {
	state, session, server, _, screen := followState(t, 1, true, panelWide)
	state.openToolbarSettings(toolbarWindow)
	state.clickToolbarSettings(hitToolbarToggles.At(toolbarEntryIndex(toolbarWindow, "app-navigation")))
	state.closeModal()
	screen.paint(panelWide, 0)
	conn := session.conn
	driver := paneDriver(t, state, panelWide)
	hit := hitOf(t, driver, hitAppNavigation).Bounds
	area, requests := session.desk.area, len(server.asked())
	if err := driver.Click(hit.X+hit.Width/2, hit.Y+hit.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.appNavigation.menu || session.desk.area != area || len(server.asked()) != requests || session.conn != conn || !state.terminalPage() {
		t.Fatal("opening navigation interrupted the current desktop")
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if state.appNavigation.menu || session.desk.ended || session.desk.area != area || state.activeSessionID != session.ID {
		t.Fatal("dismissing navigation did not preserve the desktop")
	}
}

func TestHiddenAppNavigationKeepsVerticalSessionTabs(t *testing.T) {
	state, _ := panelState(t, nil)
	state.appNavigation.hide = true
	state.openToolbarSettings(toolbarWindow)
	state.clickToolbarSettings(hitToolbarToggles.At(toolbarEntryIndex(toolbarWindow, "app-navigation")))
	state.closeModal()
	state.tabOrientation = tabsVertical
	state.Click(hitHome)
	canvas, _ := paintAt(state, panelWide)
	if !state.verticalTabsInRail() || !state.navigationRailShown() || state.navPageShown(navPageHosts) {
		t.Fatal("the application pages and session tabs should have independent visibility")
	}
	if _, ok := hitByID(canvas, hitAppNavigation); !ok {
		t.Fatal("application pages are unreachable when the session tabs are vertical")
	}
}

func TestAppNavigationToolbarPlacementAndHidingAreIndependentOfSidebar(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	state.openToolbarSettings(toolbarWindow)
	state.clickToolbarSettings(hitToolbarToggles.At(toolbarEntryIndex(toolbarWindow, "app-navigation")))
	state.closeModal()
	view := openToolbarSchemeView(t, state)
	var buffer [maxBarTools]barTool
	tools := state.toolbarDockTools(toolbarDockTop, &buffer)
	if tools[len(tools)-2].id != hitAppNavigation || tools[len(tools)-1].id != hitWindowSettings {
		t.Fatal("navigation and settings must follow the file tools at the right end")
	}
	rightClickToolbarTool(t, view, hitAppNavigation)
	if err := view.ClickLabel(state.messages.Toolbars.MoveBottomRight); err != nil {
		t.Fatal(err)
	}
	if got := state.toolbarDockZoneFor(toolbarWindow, "app-navigation"); got != toolbarDockBottomRight {
		t.Fatalf("navigation moved to %v", got)
	}
	rightClickToolbarTool(t, view, hitAppNavigation)
	if err := view.ClickLabel(state.messages.Toolbars.Hide); err != nil {
		t.Fatal(err)
	}
	if state.appNavigationButtonShown() || state.appNavigation.hide {
		t.Fatal("hiding the moved button changed the sidebar preference or left the button visible")
	}
}

func TestHidingNavigationButtonRestoresSavedSidebarVisibility(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		state := newTestState(t, freshOptions(t))
		state.Click(hitHome)
		state.appNavigation.hide = hidden
		toggle := hitToolbarToggles.At(toolbarEntryIndex(toolbarWindow, "app-navigation"))
		state.openToolbarSettings(toolbarWindow)
		state.clickToolbarSettings(toggle)
		state.closeModal()
		state.Click(hitAppNavigation)
		if state.appNavigationPagesHidden() == hidden {
			t.Fatalf("button did not toggle the sidebar from hidden=%v", hidden)
		}

		state.toolbarDock.menuTool = hitAppNavigation
		state.chooseToolbarDockMenu(hitToolbarDockHide)
		if state.appNavigationPagesHidden() != hidden {
			t.Fatalf("hiding the button did not restore hidden=%v", hidden)
		}
		state.openToolbarSettings(toolbarWindow)
		state.clickToolbarSettings(toggle)
		state.closeModal()
		if state.appNavigationPagesHidden() != hidden {
			t.Fatalf("enabling the button revived the previous temporary toggle, hidden=%v", hidden)
		}
	}
}
