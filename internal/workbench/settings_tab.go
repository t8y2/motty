package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The settings page is a tab of the window bar, like a browser's settings tab:
// opening settings adds it at the end of the workspace and file-manager tabs,
// dragging it puts it anywhere among them, and closing it takes it away. While
// it is open the other tabs stay one press away. Its page is the section the
// sidebar's Settings row already opens; the tab is the way the bar shows and
// leaves it.
var (
	hitSettingsTab      = tree.ID(fileTabsHits, "settings-tab")
	hitSettingsTabClose = tree.ID(fileTabsHits, "settings-tab-close")
)

// settingsTabShown says the bar carries the settings tab. With the tabs in the
// sidebar the top bar holds no session tabs, and the sidebar's own Settings row
// is the way in and out, so the tab only exists in the horizontal layout. The
// tab stays open meanwhile and is back when the tabs are moved to the top.
func (state *State) settingsTabShown() bool {
	return state.settingsTab && state.tabOrientation == tabsHorizontal
}

// settingsTabCount is how many tabs the settings page adds to the bar.
func (state *State) settingsTabCount() int {
	if state.settingsTabShown() {
		return 1
	}
	return 0
}

// fileTabCount is how many tabs the bar shows after the workspace tabs: the
// file managers hosted in the window, then the settings page.
func (state *State) fileTabCount() int {
	return state.documentTabCount() + state.settingsTabCount()
}

// settingsTabActive says the settings page is the one in front.
func (state *State) settingsTabActive() bool {
	return state.settingsTabShown() && state.activeSection == sectionSettings
}

// settingsTabIndex is the tab's place among the window's tabs, counted the way
// the number shortcuts count them.
func (state *State) settingsTabIndex() int {
	return state.settingsTabPlace()
}

// activateSettingsTab brings an open settings tab to the front. Pressing the
// tab that is already in front leaves the page as it is.
func (state *State) activateSettingsTab() bool {
	if !state.settingsTabShown() {
		return false
	}
	if state.activeSection != sectionSettings {
		state.openSettings()
	}
	return true
}

// closeSettingsTab takes the settings tab off the bar. When it was in front, the
// tab that filled its place takes over, the way any other tab hands over when
// it closes.
func (state *State) closeSettingsTab() {
	state.closeSettingsSheet()
	if !state.settingsTab {
		return
	}
	wasActive := state.activeSection == sectionSettings
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	shown := state.settingsTabShown()
	place := state.settingsTabPlace()
	state.settingsTab = false
	state.schemeBrowserOpen = false
	if wasActive {
		if !shown || !state.activateTabAfterClose(place) {
			switch {
			case len(state.documentTabs) > 0:
				state.activeDocumentTab = state.documentTabs[len(state.documentTabs)-1].tabID
				state.setActiveSection(sectionDocument)
			case state.deck.ActiveWorkspace() != 0:
				state.setActiveSection(sectionTerminal)
			default:
				state.setActiveSection(sectionHosts)
			}
		}
	}
	// Settings opened from an empty terminal-only window leave a terminal.
	state.openTerminalOnlyHome()
	state.save()
	if invalidate := state.options.Invalidate; invalidate != nil {
		invalidate()
	}
}

// settingsTabHit reports whether id is the settings tab or its close button.
func settingsTabHit(id gfx.ID) bool {
	return id == hitSettingsTab || id == hitSettingsTabClose
}

// declareSettingsTab declares the settings tab in the window bar's tab row, in
// the look of the file-manager tabs beside it: the same fill, edge, number and
// close button. With probe set only the place is declared, for the bar's
// geometry.
func (state *State) declareSettingsTab(probe bool, geometry barGeometry, index int, first, scroll float32) barTab {
	if probe {
		return state.declareWindowTabProbe(geometry, index)
	}
	m, pal := state.messages, state.pal
	entry := barTab{settings: true, id: hitSettingsTab, closeID: hitSettingsTabClose}
	if state.tabNumbers {
		entry.number = tabNumber(index + 1)
	}
	active := state.settingsTabActive()
	hovered := ui.Canvas().Hovered() == hitSettingsTab || ui.Canvas().Hovered() == hitSettingsTabClose
	foreground := pal.muted
	fill, edge := pal.tab, pal.line
	border := float32(1)
	var look activeTabLook
	switch {
	case active:
		look = state.activeTabLook("")
		fill, edge, foreground, border = look.fill, look.edge, look.foreground, look.border
	case hovered:
		fill, foreground = pal.tabHover, pal.text
	}
	entry.base, entry.background, entry.foreground = fill, fill, foreground
	label := m.NavSettings
	entry.label = label
	entry.glided, entry.glideScroll = true, gfx.Point{X: scroll}
	tabOptions := gfx.HitOptions{Role: gfx.RoleTab, Selected: active}
	if state.tabHintAllowed(hitSettingsTab) {
		tabOptions.Hint = label
	}
	entry.box = ui.Row().Size(geometry.widthAt(index), barTabHeight).Shrink(0).MarginSides(0, barGap, 0, first).
		Glide(tabGlideMotion, gfx.Point{X: scroll}).HitOutset(barTabReach, 0, barTabReach, 0).PadSides(0, 3, 0, 4).Items(ui.Center).Radius(radius.item).Border(border, edge).Background(fill).
		HitWith(hitSettingsTab, label, tabOptions).Children(func() {
		if active && look.mark {
			tabActiveMark(look.foreground, false)
		}
		if !state.tabIconsHidden {
			entry.badge = ui.Slot().Size(20, 20).MarginSides(0, 7, 0, 0)
		}
		if entry.number != "" {
			ui.Text(entry.number).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(20).Shrink(0).MarginSides(0, tabNumberGap, 0, 0)
		}
		entry.title = ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(20).Ellipsis()
		ui.Spacer()
		if !active && !hovered {
			ui.Slot().Size(20, 20)
			return
		}
		var closeFill gfx.Color
		if ui.Canvas().Hovered() == hitSettingsTabClose {
			closeFill = pal.line
			if active {
				closeFill = pal.tabCloseHot
				if look.accent {
					closeFill = pal.accentHot
				}
			}
		}
		ui.Row().Size(20, 20).Shrink(0).Center().Radius(radius.item).Background(closeFill).
			HitWith(hitSettingsTabClose, m.LabelCloseTab, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true}).Children(func() {
			ui.Icon(lucideIcons[iconClose]).Size(14, 14).Color(foreground)
		})
	})
	return entry
}
