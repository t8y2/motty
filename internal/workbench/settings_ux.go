package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// settingsAdvancedGroup names each page-bottom expert accordion so at most one
// clean collapsible section appears at the end of a complex settings category,
// and Settings Search can automatically expand it when jumping to an inner row.
type settingsAdvancedGroup uint8

const (
	settingsAdvNone settingsAdvancedGroup = iota
	settingsAdvGeneral
	settingsAdvLayout
	settingsAdvTerminal
	settingsAdvConnection
	settingsAdvFiles
	settingsAdvAssistant
	settingsAdvShortcuts
	settingsAdvCount
)

var (
	hitSettingsAdvancedGroup = tree.Sub(settingsHits, tree.Name("advanced-group"))
	hitSettingsIconInline    = tree.Sub(settingsHits, tree.Name("icon-color-inline"))

	hitHostTagManage        = tree.ID(settingsHits, "host-tag-manage")
	hitHostTagInlineInput   = tree.ID(hostTagSettingsHits, "inline-input")
	hitSyncScopeManage      = tree.ID(settingsHits, "sync-scope-manage")
	hitSyncScopeEnableAll   = tree.ID(settingsHits, "sync-scope-enable-all")
	hitSyncServiceMenu      = tree.ID(settingsHits, "sync-service-menu")
	hitShortcutFilterMod    = tree.ID(settingsHits, "shortcut-filter-modified")
	hitFindSettingsOpen     = tree.ID(settingsHits, "find-settings-open")
	hitAIDefaultModelSelect = tree.ID(settingsHits, "ai-default-model-select")
)

// advancedGroup declares the single collapsible expert section at the bottom of
// a settings page. When closed it takes only one 50px card header; when opened
// (by click or by Settings Search jump) its rows expand seamlessly inside the
// same card.
func (page *settingsPage) advancedGroup(group settingsAdvancedGroup, title string, rows func()) {
	pal, sec := page.state.pal, page.state.messages.Sections
	shift := float32(0)
	if page.opened > 0 {
		shift = settingsGroupGap
	}
	page.opened++
	page.rows = 0
	open := page.state.settings.advOpen[group]
	id := hitSettingsAdvancedGroup.At(int(group))
	hovered := page.canvas().Hovered() == id
	headBg := gfx.Color{}
	if hovered {
		headBg = pal.surfaceSoft
	}
	actionText, chevron := sec.AdvancedExpand, iconChevronRight
	if open {
		actionText, chevron = sec.AdvancedCollapse, iconChevronDown
	}

	wrapper := ui.Column()
	page.matchAnchor(title, wrapper, shift)
	wrapper.Children(func() {
		ui.Column().Background(pal.surface).Radius(radius.surface).Border(1, withAlpha(pal.line, 0.85)).Clip().Children(func() {
			ui.Column().Margin(-1).Children(func() {
				head := ui.Row().Height(50).PadX(18).Items(ui.Center).Justify(ui.Between).Background(headBg)
				page.hitOn(head, id, title, gfx.HitOptions{
					Role: gfx.RoleButton, Expanded: open, Cursor: gfx.PointerCursorHand,
				})
				head.Children(func() {
					ui.Text(title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(22).Grow(1).Ellipsis()
					ui.Row().Gap(4).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(actionText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted)
						ui.Icon(lucideIcons[chevron]).Size(14, 14).Color(pal.muted)
					})
				})
				if open {
					page.rows = 1
					rows()
				}
			})
		})
	})
}

// paintLayoutSettings declares the dedicated "Layout & tabs" category:
// 1. Visual Workspace Mode cards (Full workbench vs Local-terminal-only)
// 2. Visual Session Tab Layout cards (Horizontal top bar vs Vertical side rail) + unified tab behaviors
// 3. Navigation & toolbars customization
// 4. Single page-bottom advanced accordion (tab numbers, max split panes, background alerts, toast position)
func (state *State) paintLayoutSettings(page *settingsPage) {
	m, sec := state.messages, state.messages.Sections
	page.groups(func() {
		page.group(sec.LayoutModeGroup, func() {
			state.paintWorkspaceModeVisualRow(page)
		})

		page.group(sec.LayoutTabsGroup, func() {
			state.paintTabOrientationVisualRow(page)
			if state.tabOrientation == tabsHorizontal {
				settingsChoiceRow(page, m.SettingsHorizontalTabWidthMode, m.SettingsHorizontalTabWidthModeDescription, &state.horizontalTabWidthMode, settingsHorizontalTabWidthModeChoices[:], state.settingsHorizontalTabWidthModeLabel,
					func() { state.applyHorizontalTabWidthMode(); state.save() }, nil)
				page.actionRow(m.SettingsHorizontalTabWidth, m.SettingsHorizontalTabWidthDescription, false,
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthDown, Label: "−", Variant: components.ButtonDefault},
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthReset, Label: state.horizontalTabWidthLabel(), Variant: components.ButtonGhost},
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthUp, Label: "+", Variant: components.ButtonDefault})
			} else {
				page.toggleRow(m.SettingsTabsAutoHide, m.SettingsTabsAutoHideDescription, state.verticalTabs.autoHide, hitSettingsVerticalTabsAutoHide)
				page.toggleRow(m.SettingsTabsGrouping, m.SettingsTabsGroupingDescription, state.verticalTabs.grouping, hitSettingsVerticalTabsGrouping)
			}
			tabTitle := state.tabTitleMode
			if tabTitle != tabTitleTerminal && tabTitle != tabTitleDirectory {
				tabTitle = tabTitleConnection
			}
			settingsChoiceRow(page, m.Tools.TabTitleRow, m.Tools.TabTitleDescription, &tabTitle, settingsTabTitleChoices[:], state.settingsTabTitleLabel,
				func() { state.tabTitleMode = tabTitle; state.save() },
				func() { state.tabTitleMode = tabTitle; state.save() })
			settingsSelectRow(page, m.SettingsTabDoubleClick, "", &state.tabDoubleClick, settingsTabDoubleClickChoices[:], state.settingsTabDoubleClickLabel, nil,
				state.save)
		})

		if !state.terminalOnly {
			page.group(sec.LayoutNavToolbarsGroup, func() {
				state.paintSidebarSettingsRow(page)
				settingsChoiceRow(page, m.SettingsToolbarPosition, m.SettingsToolbarPositionDescription, &state.terminalToolbarPosition, settingsToolbarPositionChoices[:], state.settingsToolbarPositionLabel,
					func() { state.applyTerminalToolbarPosition(); state.save() }, nil)
				state.paintToolbarSettingsRows(page)
			})
		}

		page.advancedGroup(settingsAdvLayout, sec.LayoutAdvancedGroup, func() {
			page.toggleRow(m.SettingsTabNumbers, "", state.tabNumbers, hitSettingsTabNumbers)
			page.toggleRow(m.SettingsNumberDuplicateTabs, m.SettingsNumberDuplicateTabsDescription, state.numberDuplicateTabs, hitSettingsNumberDuplicateTabs)
			numberKey := state.tabNumberChoice()
			settingsChoiceRow(page, m.SettingsTabNumberKeys, m.SettingsTabNumberKeysDescription, &numberKey, tabNumberChoices[:], state.tabNumberChoiceLabel,
				func() { state.setTabNumberModifier(numberKey.id()); state.save() }, nil)
			state.paintWorkspacePanesSetting(page)
			page.toggleRow(m.SettingsOutputAlerts, m.SettingsOutputAlertsDescription, state.backgroundOutputAlerts, hitSettingsOutputAlerts)
			settingsSelectRow(page, m.SettingsToastPosition, "", &state.toastPlacement, settingsToastPlacementChoices[:], state.settingsToastPlacementLabel,
				nil, state.save)
		})
	})
}

func (state *State) promoteSettingsVisualRadioFocus(result gfx.EventResult) gfx.EventResult {
	if !result.Handled || result.Focus.IsZero() || !result.Activate.IsZero() || state.activeSection != sectionSettings {
		return result
	}
	for _, id := range state.settings.visualRadioIDs {
		if !id.IsZero() && id == result.Focus {
			result.Activate = result.Focus
			return result
		}
	}
	return result
}

func (state *State) paintWorkspaceModeVisualRow(page *settingsPage) {
	pal, m, sec := state.pal, state.messages, state.messages.Sections
	page.separator()
	box := ui.Column().FillWidth().PadSides(12, 18, 14, 18).Gap(10)
	page.matchAnchor(m.SettingsInterface, box, 0)
	box.Children(func() {
		ui.Text(m.SettingsInterface).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
		mode := state.terminalOnly
		drawCard := func(slot int, key string, termOnly bool, label, sub string, thumb func()) {
			selected := state.terminalOnly == termOnly
			border, fill, bw := withAlpha(pal.line, 0.9), pal.workspace, float32(1)
			if selected {
				border, fill, bw = pal.text, pal.surfaceSoft, 2
			}
			ui.Key(key)
			card := ui.RadioBase(&mode, termOnly, label).Column().
				Grow(1).Basis(0).Pad(10).Gap(7).Background(fill).Radius(radius.control).Border(bw, border).
				Hover(ui.Look{}.Background(pal.surfaceSoft)).Pressed(ui.Look{}.Background(pal.surfaceHot)).
				Focus(ui.Look{}.Ring(2, pal.focus))
			card.Children(func() {
				ui.Row().FillWidth().Height(48).Radius(radius.item).Border(1, withAlpha(pal.line, 0.8)).Clip().Children(thumb)
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20)
					if selected {
						ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(pal.text)
					}
				})
				ui.Paragraph(sub, 3).FillWidth().FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15)
			})
			state.settings.visualRadioIDs[slot] = card.N().ID
		}

		fullThumb := func() {
			ui.Row().Fill().Background(pal.shell).Children(func() {
				ui.Column().Width(42).FillHeight().Pad(5).Gap(3).Background(pal.surfaceHot).Children(func() {
					ui.Row().Height(4).Width(24).Radius(2).Background(pal.accent)
					ui.Row().Height(3).Width(30).Radius(2).Background(withAlpha(pal.muted, 0.45))
					ui.Row().Height(3).Width(26).Radius(2).Background(withAlpha(pal.muted, 0.45))
				})
				ui.Row().Grow(1).FillHeight().Pad(5).Gap(4).Background(pal.surface).Children(func() {
					ui.Column().Grow(2).FillHeight().Radius(3).Background(pal.workspace)
					ui.Column().Grow(1).FillHeight().Radius(3).Background(pal.workspace)
				})
			})
		}
		termThumb := func() {
			darkBg := gfx.RGB(20, 24, 32)
			ui.Column().Fill().Pad(7).Gap(5).Background(darkBg).Children(func() {
				ui.Row().Gap(4).Children(func() {
					ui.Row().Size(6, 6).Radius(3).Background(gfx.RGB(255, 95, 87))
					ui.Row().Size(6, 6).Radius(3).Background(gfx.RGB(254, 188, 46))
					ui.Row().Size(6, 6).Radius(3).Background(gfx.RGB(40, 200, 64))
				})
				ui.Row().Height(4).Width(68).Radius(2).Background(gfx.RGB(98, 206, 136))
			})
		}

		if page.width < 460 {
			ui.Column().FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "full", false, state.settingsInterfaceLabel(false), sec.LayoutFullSub, fullThumb)
				drawCard(1, "term", true, state.settingsInterfaceLabel(true), sec.LayoutTerminalOnlySub, termThumb)
			})
		} else {
			ui.Row().FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "full", false, state.settingsInterfaceLabel(false), sec.LayoutFullSub, fullThumb)
				drawCard(1, "term", true, state.settingsInterfaceLabel(true), sec.LayoutTerminalOnlySub, termThumb)
			})
		}
		if mode != state.terminalOnly {
			state.chooseTerminalOnly(mode)
		}
	})
}

func (state *State) paintTabOrientationVisualRow(page *settingsPage) {
	pal, m := state.pal, state.messages
	page.separator()
	box := ui.Column().FillWidth().PadSides(12, 18, 14, 18).Gap(10)
	page.matchAnchor(m.SettingsTabOrientation, box, 0)
	box.Children(func() {
		ui.Text(m.SettingsTabOrientation).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
		orient := state.tabOrientation
		drawCard := func(slot int, key string, opt tabOrientation, thumb func()) {
			label := state.settingsTabOrientationLabel(opt)
			selected := state.tabOrientation == opt
			border, fill, bw := withAlpha(pal.line, 0.9), pal.workspace, float32(1)
			if selected {
				border, fill, bw = pal.text, pal.surfaceSoft, 2
			}
			ui.Key(key)
			card := ui.RadioBase(&orient, opt, label).Column().
				Grow(1).Basis(0).Pad(10).Gap(7).Background(fill).Radius(radius.control).Border(bw, border).
				Hover(ui.Look{}.Background(pal.surfaceSoft)).Pressed(ui.Look{}.Background(pal.surfaceHot)).
				Focus(ui.Look{}.Ring(2, pal.focus))
			card.Children(func() {
				ui.Row().FillWidth().Height(44).Radius(radius.item).Border(1, withAlpha(pal.line, 0.8)).Clip().Children(thumb)
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20)
					if selected {
						ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(pal.text)
					}
				})
			})
			state.settings.visualRadioIDs[2+slot] = card.N().ID
		}

		horizThumb := func() {
			ui.Column().Fill().Background(pal.surface).Children(func() {
				ui.Row().FillWidth().Height(14).PadX(5).Gap(4).Items(ui.Center).Background(pal.shell).Children(func() {
					ui.Row().Width(28).Height(8).Radius(2).Background(pal.surface)
					ui.Row().Width(28).Height(8).Radius(2).Background(pal.surfaceHot)
					ui.Row().Width(28).Height(8).Radius(2).Background(pal.surfaceHot)
				})
				ui.Row().Grow(1).FillWidth().Background(pal.workspace)
			})
		}
		vertThumb := func() {
			ui.Row().Fill().Background(pal.surface).Children(func() {
				ui.Column().Width(48).FillHeight().Pad(5).Gap(3).Background(pal.shell).Children(func() {
					ui.Row().FillWidth().Height(6).Radius(2).Background(pal.surface)
					ui.Row().FillWidth().Height(6).Radius(2).Background(pal.surfaceHot)
					ui.Row().FillWidth().Height(6).Radius(2).Background(pal.surfaceHot)
				})
				ui.Column().Grow(1).FillHeight().Background(pal.workspace)
			})
		}

		if page.width < 420 {
			ui.Column().FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "horiz", tabsHorizontal, horizThumb)
				drawCard(1, "vert", tabsVertical, vertThumb)
			})
		} else {
			ui.Row().FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "horiz", tabsHorizontal, horizThumb)
				drawCard(1, "vert", tabsVertical, vertThumb)
			})
		}
		if orient != state.tabOrientation {
			state.tabOrientation = orient
			state.applyTabOrientation()
			state.save()
		}
	})
}

func (state *State) paintAppearanceThemeCards(page *settingsPage) {
	pal, m := state.pal, state.messages
	page.separator()
	box := ui.Column().FillWidth().PadSides(12, 18, 14, 18).Gap(10)
	page.matchAnchor(m.SettingsAppearance, box, 0)
	box.Children(func() {
		ui.Text(m.SettingsAppearance).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
		mode := state.appearanceMode
		drawCard := func(slot int, key string, opt appearanceMode, thumb func()) {
			label := state.settingsAppearanceLabel(opt)
			selected := state.appearanceMode == opt
			border, fill, bw := withAlpha(pal.line, 0.9), pal.workspace, float32(1)
			if selected {
				border, fill, bw = pal.text, pal.surfaceSoft, 2
			}
			ui.Key(key)
			card := ui.RadioBase(&mode, opt, label).Column().
				Grow(1).Basis(0).Pad(9).Gap(7).Background(fill).Radius(radius.control).Border(bw, border).
				Hover(ui.Look{}.Background(pal.surfaceSoft)).Pressed(ui.Look{}.Background(pal.surfaceHot)).
				Focus(ui.Look{}.Ring(2, pal.focus))
			card.Children(func() {
				ui.Row().FillWidth().Height(40).Radius(radius.item).Border(1, withAlpha(pal.line, 0.8)).Clip().Children(thumb)
				ui.Row().FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(18).Ellipsis()
					if selected {
						ui.Icon(lucideIcons[iconCheck]).Size(12, 12).Color(pal.text).Shrink(0)
					}
				})
			})
			state.settings.visualRadioIDs[4+slot] = card.N().ID
		}

		sysThumb := func() {
			ui.Row().Fill().Children(func() {
				ui.Column().Grow(1).FillHeight().Background(gfx.RGB(244, 244, 247))
				ui.Column().Grow(1).FillHeight().Background(gfx.RGB(24, 28, 35))
			})
		}
		lightThumb := func() {
			ui.Row().Fill().Background(gfx.RGB(244, 244, 247))
		}
		darkThumb := func() {
			ui.Row().Fill().Background(gfx.RGB(24, 28, 35))
		}
		customThumb := func() {
			ui.Row().Fill().Children(func() {
				ui.Column().Grow(2).FillHeight().Background(gfx.RGB(30, 41, 59))
				ui.Column().Grow(1).FillHeight().Background(gfx.RGB(21, 145, 71))
			})
		}

		if page.width < 520 {
			ui.Column().FillWidth().Gap(8).FocusGroup(ui.FocusBoth).Children(func() {
				ui.Row().FillWidth().Gap(8).Children(func() {
					drawCard(0, "sys", appearanceFollowSystem, sysThumb)
					drawCard(1, "light", appearancePinnedLight, lightThumb)
				})
				ui.Row().FillWidth().Gap(8).Children(func() {
					drawCard(2, "dark", appearancePinnedDark, darkThumb)
					drawCard(3, "custom", appearanceCustom, customThumb)
				})
			})
		} else {
			ui.Row().FillWidth().Gap(8).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "sys", appearanceFollowSystem, sysThumb)
				drawCard(1, "light", appearancePinnedLight, lightThumb)
				drawCard(2, "dark", appearancePinnedDark, darkThumb)
				drawCard(3, "custom", appearanceCustom, customThumb)
			})
		}
		if mode != state.appearanceMode {
			state.chooseAppearanceMode(mode)
			state.save()
		}
	})
}

func (state *State) clickSettingsUX(id gfx.ID) bool {
	switch {
	case id.Scope() == hitSettingsAdvancedGroup:
		group := settingsAdvancedGroup(item(id))
		if group > settingsAdvNone && group < settingsAdvCount {
			state.settings.advOpen[group] = !state.settings.advOpen[group]
		}
		return true
	case id.Scope() == hitSettingsIconInline:
		idx := item(id)
		if idx >= 0 && idx < int(iconColorCount) {
			if state.setIconColor(iconColor(idx)) {
				state.save()
			}
		}
		return true
	case id == hitHostTagManage:
		state.settings.hostTagsDrawerOpen = !state.settings.hostTagsDrawerOpen
		state.settings.hostTagErr = ""
		return true
	case id == hitSyncScopeManage:
		state.settings.syncScopeDrawerOpen = !state.settings.syncScopeDrawerOpen
		return true
	case id == hitSyncScopeEnableAll:
		state.syncScope = syncScope{}
		state.sync.err, state.sync.retries, state.sync.runText = "", 0, ""
		state.save()
		state.scheduleSync()
		return true
	case id == hitShortcutFilterMod:
		state.settings.shortcutsOnlyModified = !state.settings.shortcutsOnlyModified
		return true
	case id == hitFindSettingsOpen:
		state.settings.findExpanded = !state.settings.findExpanded
		return true
	case id == hitSyncServiceMenu:
		state.settings.syncServiceMenuOpen = !state.settings.syncServiceMenuOpen
		return true
	}
	return false
}
