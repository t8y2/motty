package workbench

import (
	"fmt"
	"reflect"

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
	hitSettingsModifiedFilter   = tree.ID(settingsNavHits, "settings-modified-filter")
	hitSettingsModifiedBack     = tree.ID(settingsHits, "modified-back")
	hitSettingsModifiedResetAll = tree.ID(settingsHits, "modified-reset-all")
	hitSettingsModifiedJump     = tree.Sub(settingsHits, tree.Name("modified-jump"))
	hitSettingsModifiedReset    = tree.Sub(settingsHits, tree.Name("modified-reset"))

	hitSettingsAdvancedGroup = tree.Sub(settingsHits, tree.Name("advanced-group"))
	hitSettingsIconInline    = tree.Sub(settingsHits, tree.Name("icon-color-inline"))

	hitHostTagManage        = tree.ID(settingsHits, "host-tag-manage")
	hitSyncScopeManage      = tree.ID(settingsHits, "sync-scope-manage")
	hitSyncServiceMenu      = tree.ID(settingsHits, "sync-service-menu")
	hitShortcutFilterMod    = tree.ID(settingsHits, "shortcut-filter-modified")
	hitFindSettingsOpen     = tree.ID(settingsHits, "find-settings-open")
	hitAIDefaultModelSelect = tree.ID(settingsHits, "ai-default-model-select")
)

type modifiedSettingItem struct {
	key      string
	category settingsCategory
	label    string
	anchor   string
	advanced settingsAdvancedGroup
}

// markSettingsModifiedDirty flags the cached "Modified N" badge for refresh
// outside steady-state paint loops.
func (state *State) markSettingsModifiedDirty() {
	state.settings.modifiedDirty = true
}

// ensureSettingsModifiedCache refreshes the modified-settings list and badge
// label only when settings changed or the UI language switched, so steady-state
// repaints allocate zero bytes.
func (state *State) ensureSettingsModifiedCache() {
	view := &state.settings
	if view.modifiedReady && !view.modifiedDirty && view.modifiedLang == state.language {
		return
	}
	view.modifiedReady = true
	view.modifiedDirty = false
	view.modifiedLang = state.language
	view.modifiedItems = state.computeModifiedSettings(view.modifiedItems[:0])
	view.modifiedPill = fmt.Sprintf(state.messages.Sections.ModifiedPillFmt, len(view.modifiedItems))
	view.modifiedTitle = fmt.Sprintf(state.messages.Sections.ModifiedTitleFmt, len(view.modifiedItems))
}

func (state *State) computeModifiedSettings(dst []modifiedSettingItem) []modifiedSettingItem {
	saved := state.snapshot()
	pristine := state.pristine
	if pristine.InterfaceTextSize == 0 {
		pristine.InterfaceTextSize = int(interfaceTextSizeDefault)
	}
	fieldIndex := savedFieldIndex()
	curVal := reflect.ValueOf(&saved).Elem()
	defVal := reflect.ValueOf(&pristine).Elem()
	m, tools := state.messages, state.messages.Tools

	specs := [...]struct {
		key      string
		category settingsCategory
		label    string
		anchor   string
		advanced settingsAdvancedGroup
	}{
		{"language", settingsGeneral, m.SettingsLanguage, m.SettingsLanguage, settingsAdvNone},
		{"tray_icon_off", settingsGeneral, tools.GeneralTrayIcon, tools.GeneralTrayIcon, settingsAdvNone},
		{"close_action", settingsGeneral, tools.GeneralClose, tools.GeneralTrayIcon, settingsAdvNone},
		{"keep_windows_on_exit", settingsGeneral, tools.GeneralKeepWindows, tools.GeneralKeepWindows, settingsAdvNone},
		{"close_window_confirm", settingsGeneral, tools.CloseWindowConfirmRow, tools.CloseWindowConfirmRow, settingsAdvNone},
		{"relaunch_action", settingsGeneral, tools.GeneralRelaunch, tools.GeneralRelaunch, settingsAdvGeneral},
		{"d3d11_low_memory_uploads", settingsGeneral, m.SettingsD3D11Memory, m.SettingsD3D11Memory, settingsAdvGeneral},

		{"terminal_only", settingsLayout, m.SettingsInterface, m.SettingsInterface, settingsAdvNone},
		{"tab_orientation", settingsLayout, m.SettingsTabOrientation, m.SettingsTabOrientation, settingsAdvNone},
		{"horizontal_tab_width", settingsLayout, m.SettingsHorizontalTabWidth, m.SettingsTabOrientation, settingsAdvNone},
		{"vertical_tabs_auto_hide", settingsLayout, m.SettingsTabsAutoHide, m.SettingsTabOrientation, settingsAdvNone},
		{"vertical_tabs_grouping", settingsLayout, m.SettingsTabsGrouping, m.SettingsTabOrientation, settingsAdvNone},
		{"tab_title_mode", settingsLayout, tools.TabTitleRow, tools.TabTitleRow, settingsAdvNone},
		{"tab_double_click", settingsLayout, m.SettingsTabDoubleClick, m.SettingsTabDoubleClick, settingsAdvNone},
		{"terminal_toolbar_position", settingsLayout, m.SettingsToolbarPosition, m.SettingsToolbarPosition, settingsAdvNone},
		{"tab_numbers", settingsLayout, m.SettingsTabNumbers, m.SettingsTabNumbers, settingsAdvLayout},
		{"workspace_max_panes", settingsLayout, m.SettingsWorkspaceMaxPanes, m.SettingsWorkspaceMaxPanes, settingsAdvLayout},
		{"background_output_alerts", settingsLayout, m.SettingsOutputAlerts, m.SettingsOutputAlerts, settingsAdvLayout},
		{"toast_position", settingsLayout, m.SettingsToastPosition, m.SettingsToastPosition, settingsAdvLayout},

		{"theme", settingsAppearance, m.SettingsAppearance, m.SettingsAppearance, settingsAdvNone},
		{"appearance_follow_terminal", settingsAppearance, m.SettingsAppearanceFollowTerminal, m.SettingsAppearanceFollowTerminal, settingsAdvNone},
		{"corners", settingsAppearance, m.SettingsCorners, m.SettingsCorners, settingsAdvNone},
		{"icon_color", settingsAppearance, m.SettingsIconColor, m.SettingsIconColor, settingsAdvNone},
		{"interface_text_size", settingsAppearance, m.SettingsTextSize, m.SettingsTextSize, settingsAdvNone},
		{"interface_font", settingsAppearance, m.SettingsInterfaceFont, m.SettingsInterfaceFont, settingsAdvNone},

		{"terminal_transparency", settingsTerminal, m.SettingsTransparency, m.SettingsTransparency, settingsAdvNone},
		{"terminal_font_size", settingsTerminal, m.SettingsTerminalFontSize, m.SettingsTerminalFontSize, settingsAdvNone},
		{"terminal_font_family", settingsTerminal, m.SettingsTerminalFontFamily, m.SettingsTerminalFontFamily, settingsAdvNone},
		{"terminal_line_height_percent", settingsTerminal, tools.LineHeightRow, tools.LineHeightRow, settingsAdvNone},
		{"terminal_ligatures_off", settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigatures, settingsAdvNone},
		{"terminal_padding", settingsTerminal, tools.PaddingRow, tools.PaddingRow, settingsAdvNone},
		{"terminal_cursor", settingsTerminal, tools.CursorShapeRow, tools.CursorShapeRow, settingsAdvNone},
		{"terminal_cursor_steady", settingsTerminal, tools.CursorRow, tools.CursorRow, settingsAdvNone},
		{"terminal_copy_on_select", settingsTerminal, tools.CopyOnSelectRow, tools.CopyOnSelectRow, settingsAdvNone},
		{"terminal_right_click_paste", settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteRow, settingsAdvNone},
		{"terminal_paste_confirm_off", settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmRow, settingsAdvNone},
		{"command_completion_mode", settingsTerminal, m.History.SuggestRow, m.History.SuggestRow, settingsAdvNone},
		{"command_history", settingsTerminal, m.History.SettingsRow, m.History.SettingsRow, settingsAdvNone},
		{"terminal_close_confirm", settingsTerminal, tools.CloseConfirmRow, tools.CloseConfirmRow, settingsAdvNone},
		{"terminal_scrollback", settingsTerminal, m.SettingsTerminalScrollback, m.SettingsTerminalScrollback, settingsAdvTerminal},
		{"terminalOption", settingsTerminal, m.SettingsTerminalOption, m.SettingsTerminalOption, settingsAdvTerminal},
		{"terminal_clipboard", settingsTerminal, m.SettingsTerminalClipboard, m.SettingsTerminalClipboard, settingsAdvTerminal},
		{"terminal_word_separators", settingsTerminal, tools.WordSeparatorsRow, tools.WordSeparatorsRow, settingsAdvTerminal},
		{"network_proxy", settingsTerminal, m.SettingsNetworkProxy, m.SettingsNetworkProxy, settingsAdvTerminal},
		{"container_prefer_bash", settingsTerminal, tools.ContainerPreferBash, tools.ContainerPreferBash, settingsAdvTerminal},

		{"default_ssh_username", settingsConnection, m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHUsername, settingsAdvNone},
		{"default_ssh_port", settingsConnection, m.SettingsDefaultSSHPort, m.SettingsDefaultSSHPort, settingsAdvNone},
		{"connection_timeout_seconds", settingsConnection, m.SettingsConnectionTimeout, m.SettingsConnectionTimeout, settingsAdvNone},
		{"connection_keepalive_seconds", settingsConnection, m.SettingsConnectionKeepAlive, m.SettingsConnectionKeepAlive, settingsAdvNone},
		{"connection_keepalive_off", settingsConnection, m.SettingsConnectionKeepAlive, m.SettingsConnectionKeepAlive, settingsAdvNone},
		{"connection_reconnect", settingsConnection, m.SettingsConnectionReconnect, m.SettingsConnectionReconnect, settingsAdvNone},
		{"close_on_end", settingsConnection, m.SettingsCloseOnEnd, m.SettingsCloseOnEnd, settingsAdvNone},
		{"restore_connect", settingsConnection, m.SettingsRestore, m.SettingsRestore, settingsAdvNone},
		{"ssh_agent", settingsConnection, m.SettingsSSHAgent, m.SettingsSSHAgent, settingsAdvNone},
		{"share_connections", settingsConnection, m.SettingsShare, m.SettingsShare, settingsAdvConnection},

		{"sftp_panel_auto_open", settingsFiles, tools.FilesPanelAutoOpen, tools.FilesPanelAutoOpen, settingsAdvNone},
		{"sftp_follow", settingsFiles, tools.FilesFollow, tools.FilesFollow, settingsAdvNone},
		{"sftp_terminal_follow", settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollow, settingsAdvNone},
		{"sftp_window_order", settingsFiles, tools.FilesWindowOrder, tools.FilesWindowOrder, settingsAdvNone},
		{"sftp_open_mode", settingsFiles, tools.FilesOpenMode, tools.FilesOpenMode, settingsAdvNone},
		{"sftp_directory_tree", settingsFiles, tools.FilesDirectoryTree, tools.FilesDirectoryTree, settingsAdvNone},
		{"default_editor", settingsFiles, tools.FilesEditor, tools.FilesEditor, settingsAdvNone},
		{"sftp_rename_on_click", settingsFiles, m.SettingsFileRenameOnClick, m.SettingsFileRenameOnClick, settingsAdvNone},
		{"sftp_parallel", settingsFiles, tools.FilesParallel, tools.FilesParallel, settingsAdvNone},
		{"sftp_path_input", settingsFiles, tools.FilesPathStyle, tools.FilesPathStyle, settingsAdvFiles},
		{"file_preview_mb", settingsFiles, tools.FilesPreviewLimit, tools.FilesPreviewLimit, settingsAdvFiles},
		{"sftp_clear_uploads", settingsFiles, tools.FilesClearCompleted, tools.FilesClearCompleted, settingsAdvFiles},
		{"sftp_keep_times", settingsFiles, tools.FilesKeepTimes, tools.FilesKeepTimes, settingsAdvFiles},
	}

	seenLabel := ""
	for _, spec := range specs {
		idx, ok := fieldIndex[spec.key]
		if !ok {
			continue
		}
		if reflect.DeepEqual(curVal.Field(idx).Interface(), defVal.Field(idx).Interface()) {
			continue
		}
		if spec.label == seenLabel {
			continue
		}
		seenLabel = spec.label
		dst = append(dst, modifiedSettingItem{
			key: spec.key, category: spec.category,
			label: spec.label, anchor: spec.anchor, advanced: spec.advanced,
		})
	}
	return dst
}

func (state *State) resetSingleModifiedField(key string, category settingsCategory) {
	fieldIndex := savedFieldIndex()
	idx, ok := fieldIndex[key]
	if !ok {
		return
	}
	language, position := state.language, state.terminalToolbarPosition
	saved := state.snapshot()
	reflect.ValueOf(&saved).Elem().Field(idx).Set(reflect.ValueOf(&state.pristine).Elem().Field(idx))
	if key == "connection_keepalive_seconds" || key == "connection_keepalive_off" {
		if idxOff, okOff := fieldIndex["connection_keepalive_off"]; okOff {
			reflect.ValueOf(&saved).Elem().Field(idxOff).Set(reflect.ValueOf(&state.pristine).Elem().Field(idxOff))
		}
		if idxSec, okSec := fieldIndex["connection_keepalive_seconds"]; okSec {
			reflect.ValueOf(&saved).Elem().Field(idxSec).Set(reflect.ValueOf(&state.pristine).Elem().Field(idxSec))
		}
	}
	state.restoreSettings(saved)
	state.validateTerminalFont()
	state.validateInterfaceFont()
	if state.language != language {
		state.applyLanguage()
	}
	if state.terminalToolbarPosition != position {
		state.applyTerminalToolbarPosition()
	}
	switch category {
	case settingsGeneral:
		if state.options.SetTrayIcon != nil {
			state.options.SetTrayIcon(!state.trayIconOff)
		}
	case settingsLayout:
		state.applyTabOrientation()
	case settingsTerminal:
		state.applyTerminalPadding()
		state.applyTerminalGutter()
	case settingsConnection:
		state.applyReconnectPolicy()
	case settingsFiles:
		state.applySFTPSettings()
		state.invalidateSFTPWindows()
	}
	state.markSettingsModifiedDirty()
	state.save()
}

func (state *State) resetAllModifiedSettings() {
	state.ensureSettingsModifiedCache()
	items := append([]modifiedSettingItem(nil), state.settings.modifiedItems...)
	if len(items) == 0 {
		return
	}
	fieldIndex := savedFieldIndex()
	language, position := state.language, state.terminalToolbarPosition
	saved := state.snapshot()
	target := reflect.ValueOf(&saved).Elem()
	source := reflect.ValueOf(&state.pristine).Elem()
	for _, item := range items {
		if idx, ok := fieldIndex[item.key]; ok {
			target.Field(idx).Set(source.Field(idx))
		}
		if item.key == "connection_keepalive_seconds" || item.key == "connection_keepalive_off" {
			if idxOff, okOff := fieldIndex["connection_keepalive_off"]; okOff {
				target.Field(idxOff).Set(source.Field(idxOff))
			}
			if idxSec, okSec := fieldIndex["connection_keepalive_seconds"]; okSec {
				target.Field(idxSec).Set(source.Field(idxSec))
			}
		}
	}
	state.restoreSettings(saved)
	state.validateTerminalFont()
	state.validateInterfaceFont()
	if state.language != language {
		state.applyLanguage()
	}
	if state.terminalToolbarPosition != position {
		state.applyTerminalToolbarPosition()
	}
	state.applyTabOrientation()
	state.applyTerminalPadding()
	state.applyTerminalGutter()
	state.applyReconnectPolicy()
	state.applySFTPSettings()
	state.invalidateSFTPWindows()
	state.settings.onlyModified = false
	state.markSettingsModifiedDirty()
	state.save()
}

// declareModifiedNavPill renders the compact "Modified N" filter pill in the
// top-right of the Settings category rail without steady-state allocations.
func (page *settingsPage) declareModifiedNavPill() {
	state, c, pal := page.state, page.c, page.state.pal
	state.ensureSettingsModifiedCache()
	view := &state.settings
	active := view.onlyModified
	bg, border, fg := pal.surface, withAlpha(pal.line, 0.9), pal.muted
	if active {
		bg, border, fg = pal.accentSoft, pal.accent, pal.accent
	} else if page.canvas().Hovered() == hitSettingsModifiedFilter {
		bg, fg = pal.surfaceSoft, pal.text
	}
	pill := ui.Row(c).Height(24).PadX(9).Center().Radius(12).Background(bg).Border(1, border).Shrink(0)
	page.hitOn(pill, hitSettingsModifiedFilter, view.modifiedPill, gfx.HitOptions{
		Role: gfx.RoleButton, Selected: active, Cursor: gfx.PointerCursorHand,
	})
	pill.Children(func() {
		ui.Text(c, view.modifiedPill).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg)
	})
}

func (state *State) paintModifiedSettingsOverview(page *settingsPage) {
	state.ensureSettingsModifiedCache()
	sec := state.messages.Sections
	items := state.settings.modifiedItems
	if len(items) == 0 {
		page.group("", func() {
			page.hintRow(sec.ModifiedEmpty)
		})
		return
	}
	page.groups(func() {
		page.group(sec.ModifiedGroup, func() {
			for index, item := range items {
				catName := state.settingsCategoryName(item.category)
				page.actionRow(item.label, catName, false,
					components.ButtonAction{ID: hitSettingsModifiedJump.At(index), Label: sec.ModifiedJump, Variant: components.ButtonOutline},
					components.ButtonAction{ID: hitSettingsModifiedReset.At(index), Label: sec.ModifiedReset, Variant: components.ButtonOutline},
				)
			}
		})
	})
}

// advancedGroup declares the single collapsible expert section at the bottom of
// a settings page. When closed it takes only one 50px card header; when opened
// (by click or by Settings Search jump) its rows expand seamlessly inside the
// same card.
func (page *settingsPage) advancedGroup(group settingsAdvancedGroup, title string, rows func()) {
	c, pal, sec := page.c, page.state.pal, page.state.messages.Sections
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

	wrapper := ui.Column(c)
	page.matchAnchor(title, wrapper, shift)
	wrapper.Children(func() {
		ui.Column(c).Background(pal.surface).Radius(radius.surface).Border(1, withAlpha(pal.line, 0.85)).Clip().Children(func() {
			ui.Column(c).Margin(-1).Children(func() {
				head := ui.Row(c).Height(50).PadX(18).Items(ui.Center).Justify(ui.Between).Background(headBg)
				page.hitOn(head, id, title, gfx.HitOptions{
					Role: gfx.RoleButton, Expanded: open, Cursor: gfx.PointerCursorHand,
				})
				head.Children(func() {
					ui.Text(c, title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(22).Grow(1).Ellipsis()
					ui.Row(c).Gap(4).Items(ui.Center).Shrink(0).Children(func() {
						ui.Text(c, actionText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted)
						ui.Icon(c, lucideIcons[chevron]).Size(14, 14).Color(pal.muted)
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
				page.actionRow(m.SettingsHorizontalTabWidth, m.SettingsHorizontalTabWidthDescription, false,
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthDown, Label: "−", Variant: components.ButtonOutline},
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthReset, Label: state.horizontalTabWidthLabel(), Variant: components.ButtonGhost},
					components.ButtonAction{ID: hitSettingsHorizontalTabWidthUp, Label: "+", Variant: components.ButtonOutline})
			} else {
				page.toggleRow(m.SettingsTabsAutoHide, m.SettingsTabsAutoHideDescription, state.verticalTabs.autoHide, hitSettingsVerticalTabsAutoHide)
				page.toggleRow(m.SettingsTabsGrouping, m.SettingsTabsGroupingDescription, state.verticalTabs.grouping, hitSettingsVerticalTabsGrouping)
			}
			tabTitle := state.tabTitleMode
			if tabTitle != tabTitleTerminal && tabTitle != tabTitleDirectory {
				tabTitle = tabTitleConnection
			}
			settingsChoiceRow(page, m.Tools.TabTitleRow, m.Tools.TabTitleDescription, &tabTitle, settingsTabTitleChoices[:], state.settingsTabTitleLabel,
				func() { state.tabTitleMode = tabTitle; state.markSettingsModifiedDirty(); state.save() },
				func() { state.tabTitleMode = tabTitle; state.markSettingsModifiedDirty(); state.save() })
			settingsSelectRow(page, m.SettingsTabDoubleClick, "", &state.tabDoubleClick, settingsTabDoubleClickChoices[:], state.settingsTabDoubleClickLabel, nil,
				func() { state.markSettingsModifiedDirty(); state.save() })
		})

		if !state.terminalOnly {
			page.group(sec.LayoutNavToolbarsGroup, func() {
				state.paintSidebarSettingsRow(page)
				settingsChoiceRow(page, m.SettingsToolbarPosition, m.SettingsToolbarPositionDescription, &state.terminalToolbarPosition, settingsToolbarPositionChoices[:], state.settingsToolbarPositionLabel,
					func() { state.applyTerminalToolbarPosition(); state.markSettingsModifiedDirty(); state.save() }, nil)
				state.paintToolbarSettingsRows(page)
			})
		}

		page.advancedGroup(settingsAdvLayout, sec.LayoutAdvancedGroup, func() {
			page.toggleRow(m.SettingsTabNumbers, "", state.tabNumbers, hitSettingsTabNumbers)
			numberKey := state.tabNumberChoice()
			settingsChoiceRow(page, m.SettingsTabNumberKeys, m.SettingsTabNumberKeysDescription, &numberKey, tabNumberChoices[:], state.tabNumberChoiceLabel,
				func() { state.setTabNumberModifier(numberKey.id()); state.save() }, nil)
			state.paintWorkspacePanesSetting(page)
			page.toggleRow(m.SettingsOutputAlerts, m.SettingsOutputAlertsDescription, state.backgroundOutputAlerts, hitSettingsOutputAlerts)
			settingsSelectRow(page, m.SettingsToastPosition, "", &state.toastPlacement, settingsToastPlacementChoices[:], state.settingsToastPlacementLabel,
				nil, func() { state.markSettingsModifiedDirty(); state.save() })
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
	c, pal, m, sec := page.c, state.pal, state.messages, state.messages.Sections
	page.separator()
	box := ui.Column(c).FillWidth().PadSides(12, 18, 14, 18).Gap(10)
	page.matchAnchor(m.SettingsInterface, box, 0)
	box.Children(func() {
		ui.Text(c, m.SettingsInterface).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
		mode := state.terminalOnly
		drawCard := func(slot int, key string, termOnly bool, label, sub string, thumb func()) {
			selected := state.terminalOnly == termOnly
			border, fill, bw := withAlpha(pal.line, 0.9), pal.workspace, float32(1)
			if selected {
				border, fill, bw = pal.text, pal.surfaceSoft, 2
			}
			card := ui.RadioBase(c.Key(key), &mode, termOnly, label).Column().
				Grow(1).Basis(0).Pad(10).Gap(7).Background(fill).Radius(radius.control).Border(bw, border).
				Hover(ui.Look{}.Background(pal.surfaceSoft)).Pressed(ui.Look{}.Background(pal.surfaceHot)).
				Focus(ui.Look{}.Ring(2, pal.focus))
			card.Children(func() {
				ui.Row(c).FillWidth().Height(48).Radius(radius.item).Border(1, withAlpha(pal.line, 0.8)).Clip().Children(thumb)
				ui.Row(c).FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20)
					if selected {
						ui.Icon(c, lucideIcons[iconCheck]).Size(14, 14).Color(pal.text)
					}
				})
				ui.Paragraph(c, sub, 2).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15)
			})
			state.settings.visualRadioIDs[slot] = card.N().ID
		}

		fullThumb := func() {
			ui.Row(c).Fill().Background(pal.shell).Children(func() {
				ui.Column(c).Width(42).FillHeight().Pad(5).Gap(3).Background(pal.surfaceHot).Children(func() {
					ui.Row(c).Height(4).Width(24).Radius(2).Background(pal.accent)
					ui.Row(c).Height(3).Width(30).Radius(2).Background(withAlpha(pal.muted, 0.45))
					ui.Row(c).Height(3).Width(26).Radius(2).Background(withAlpha(pal.muted, 0.45))
				})
				ui.Row(c).Grow(1).FillHeight().Pad(5).Gap(4).Background(pal.surface).Children(func() {
					ui.Column(c).Grow(2).FillHeight().Radius(3).Background(pal.workspace)
					ui.Column(c).Grow(1).FillHeight().Radius(3).Background(pal.workspace)
				})
			})
		}
		termThumb := func() {
			darkBg := gfx.RGB(20, 24, 32)
			ui.Column(c).Fill().Pad(7).Gap(5).Background(darkBg).Children(func() {
				ui.Row(c).Gap(4).Children(func() {
					ui.Row(c).Size(6, 6).Radius(3).Background(gfx.RGB(255, 95, 87))
					ui.Row(c).Size(6, 6).Radius(3).Background(gfx.RGB(254, 188, 46))
					ui.Row(c).Size(6, 6).Radius(3).Background(gfx.RGB(40, 200, 64))
				})
				ui.Row(c).Height(4).Width(68).Radius(2).Background(gfx.RGB(98, 206, 136))
			})
		}

		if page.width < 460 {
			ui.Column(c).FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "full", false, state.settingsInterfaceLabel(false), sec.LayoutFullSub, fullThumb)
				drawCard(1, "term", true, state.settingsInterfaceLabel(true), sec.LayoutTerminalOnlySub, termThumb)
			})
		} else {
			ui.Row(c).FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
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
	c, pal, m := page.c, state.pal, state.messages
	page.separator()
	box := ui.Column(c).FillWidth().PadSides(12, 18, 14, 18).Gap(10)
	page.matchAnchor(m.SettingsTabOrientation, box, 0)
	box.Children(func() {
		ui.Text(c, m.SettingsTabOrientation).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
		orient := state.tabOrientation
		drawCard := func(slot int, key string, opt tabOrientation, thumb func()) {
			label := state.settingsTabOrientationLabel(opt)
			selected := state.tabOrientation == opt
			border, fill, bw := withAlpha(pal.line, 0.9), pal.workspace, float32(1)
			if selected {
				border, fill, bw = pal.text, pal.surfaceSoft, 2
			}
			card := ui.RadioBase(c.Key(key), &orient, opt, label).Column().
				Grow(1).Basis(0).Pad(10).Gap(7).Background(fill).Radius(radius.control).Border(bw, border).
				Hover(ui.Look{}.Background(pal.surfaceSoft)).Pressed(ui.Look{}.Background(pal.surfaceHot)).
				Focus(ui.Look{}.Ring(2, pal.focus))
			card.Children(func() {
				ui.Row(c).FillWidth().Height(44).Radius(radius.item).Border(1, withAlpha(pal.line, 0.8)).Clip().Children(thumb)
				ui.Row(c).FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(20)
					if selected {
						ui.Icon(c, lucideIcons[iconCheck]).Size(14, 14).Color(pal.text)
					}
				})
			})
			state.settings.visualRadioIDs[2+slot] = card.N().ID
		}

		horizThumb := func() {
			ui.Column(c).Fill().Background(pal.surface).Children(func() {
				ui.Row(c).FillWidth().Height(14).PadX(5).Gap(4).Items(ui.Center).Background(pal.shell).Children(func() {
					ui.Row(c).Width(28).Height(8).Radius(2).Background(pal.surface)
					ui.Row(c).Width(28).Height(8).Radius(2).Background(pal.surfaceHot)
					ui.Row(c).Width(28).Height(8).Radius(2).Background(pal.surfaceHot)
				})
				ui.Row(c).Grow(1).FillWidth().Background(pal.workspace)
			})
		}
		vertThumb := func() {
			ui.Row(c).Fill().Background(pal.surface).Children(func() {
				ui.Column(c).Width(48).FillHeight().Pad(5).Gap(3).Background(pal.shell).Children(func() {
					ui.Row(c).FillWidth().Height(6).Radius(2).Background(pal.surface)
					ui.Row(c).FillWidth().Height(6).Radius(2).Background(pal.surfaceHot)
					ui.Row(c).FillWidth().Height(6).Radius(2).Background(pal.surfaceHot)
				})
				ui.Column(c).Grow(1).FillHeight().Background(pal.workspace)
			})
		}

		if page.width < 420 {
			ui.Column(c).FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "horiz", tabsHorizontal, horizThumb)
				drawCard(1, "vert", tabsVertical, vertThumb)
			})
		} else {
			ui.Row(c).FillWidth().Gap(10).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "horiz", tabsHorizontal, horizThumb)
				drawCard(1, "vert", tabsVertical, vertThumb)
			})
		}
		if orient != state.tabOrientation {
			state.tabOrientation = orient
			state.applyTabOrientation()
			state.markSettingsModifiedDirty()
			state.save()
		}
	})
}

func (state *State) paintAppearanceThemeCards(page *settingsPage) {
	c, pal, m := page.c, state.pal, state.messages
	page.separator()
	box := ui.Column(c).FillWidth().PadSides(12, 18, 14, 18).Gap(10)
	page.matchAnchor(m.SettingsAppearance, box, 0)
	box.Children(func() {
		ui.Text(c, m.SettingsAppearance).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(21)
		mode := state.appearanceMode
		drawCard := func(slot int, key string, opt appearanceMode, thumb func()) {
			label := state.settingsAppearanceLabel(opt)
			selected := state.appearanceMode == opt
			border, fill, bw := withAlpha(pal.line, 0.9), pal.workspace, float32(1)
			if selected {
				border, fill, bw = pal.text, pal.surfaceSoft, 2
			}
			card := ui.RadioBase(c.Key(key), &mode, opt, label).Column().
				Grow(1).Basis(0).Pad(9).Gap(7).Background(fill).Radius(radius.control).Border(bw, border).
				Hover(ui.Look{}.Background(pal.surfaceSoft)).Pressed(ui.Look{}.Background(pal.surfaceHot)).
				Focus(ui.Look{}.Ring(2, pal.focus))
			card.Children(func() {
				ui.Row(c).FillWidth().Height(40).Radius(radius.item).Border(1, withAlpha(pal.line, 0.8)).Clip().Children(thumb)
				ui.Row(c).FillWidth().Items(ui.Center).Justify(ui.Between).Children(func() {
					ui.Text(c, label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(18).Ellipsis()
					if selected {
						ui.Icon(c, lucideIcons[iconCheck]).Size(12, 12).Color(pal.text).Shrink(0)
					}
				})
			})
			state.settings.visualRadioIDs[4+slot] = card.N().ID
		}

		sysThumb := func() {
			ui.Row(c).Fill().Children(func() {
				ui.Column(c).Grow(1).FillHeight().Background(gfx.RGB(244, 244, 247))
				ui.Column(c).Grow(1).FillHeight().Background(gfx.RGB(24, 28, 35))
			})
		}
		lightThumb := func() {
			ui.Row(c).Fill().Background(gfx.RGB(244, 244, 247))
		}
		darkThumb := func() {
			ui.Row(c).Fill().Background(gfx.RGB(24, 28, 35))
		}
		customThumb := func() {
			ui.Row(c).Fill().Children(func() {
				ui.Column(c).Grow(2).FillHeight().Background(gfx.RGB(30, 41, 59))
				ui.Column(c).Grow(1).FillHeight().Background(gfx.RGB(21, 145, 71))
			})
		}

		if page.width < 520 {
			ui.Column(c).FillWidth().Gap(8).FocusGroup(ui.FocusBoth).Children(func() {
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					drawCard(0, "sys", appearanceFollowSystem, sysThumb)
					drawCard(1, "light", appearancePinnedLight, lightThumb)
				})
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					drawCard(2, "dark", appearancePinnedDark, darkThumb)
					drawCard(3, "custom", appearanceCustom, customThumb)
				})
			})
		} else {
			ui.Row(c).FillWidth().Gap(8).FocusGroup(ui.FocusBoth).Children(func() {
				drawCard(0, "sys", appearanceFollowSystem, sysThumb)
				drawCard(1, "light", appearancePinnedLight, lightThumb)
				drawCard(2, "dark", appearancePinnedDark, darkThumb)
				drawCard(3, "custom", appearanceCustom, customThumb)
			})
		}
		if mode != state.appearanceMode {
			state.chooseAppearanceMode(mode)
			state.markSettingsModifiedDirty()
			state.save()
		}
	})
}

// declareSettingsDrawers renders contextual right-hand drawers on the active
// settings page (Host tags management on Connection; Sync content scopes on
// Backup & sync) so dynamic lists never bloat the main settings scroll.
func (state *State) declareSettingsDrawers(c ui.C) {
	if state.settingsSearching() || state.modal != modalNone || state.settings.onlyModified {
		return
	}
	bounds := c.Bounds()
	extent := min(max(bounds.Width*0.38, 380), 480)

	if state.settingsCategory == settingsConnection && state.settings.hostTagsDrawerOpen {
		m := state.messages.HostTags
		ui.Drawer(c, &state.settings.hostTagsDrawerOpen, m.Group, ui.DrawerSpec{
			Side: ui.DrawerRight, Size: extent,
		}, func() {
			state.declareHostTagsDrawerBody(c)
		}, func() {
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				ui.Button(c, m.Add).Hit(hitHostTagAddHits, m.Add)
			})
		})
	}

	if state.settingsCategory == settingsBackup && state.settings.syncScopeDrawerOpen {
		m := state.messages.Tools
		ui.Drawer(c, &state.settings.syncScopeDrawerOpen, m.SyncScopeGroup, ui.DrawerSpec{
			Side: ui.DrawerRight, Size: extent,
		}, func() {
			state.declareSyncScopeDrawerBody(c)
		}, nil)
	}
}

func (state *State) declareHostTagsDrawerBody(c ui.C) {
	m, pal := state.messages.HostTags, state.pal
	entries := state.hostTagInventory()
	scroll := ui.Scroll(c).Grow(1).Basis(0)
	scroll.Children(func() {
		if len(entries) == 0 {
			ui.Text(c, m.Empty).FontSize(metrics.FontSizeM).Color(pal.muted).LineHeight(22)
			return
		}
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			for index, entry := range entries {
				uses := m.UsedByNone
				if entry.hosts > 0 {
					uses = fmt.Sprintf(m.UsedByFmt, entry.hosts)
				}
				if entry.builtin != "" {
					uses = m.BuiltIn + " · " + uses
				}
				ui.Row(c).FillWidth().MinHeight(56).PadSides(8, 12, 8, 12).Gap(10).Items(ui.Center).
					Background(pal.workspace).Radius(radius.control).Border(1, withAlpha(pal.line, 0.85)).Children(func() {
					ui.Column(c).Grow(1).Shrink(1).Children(func() {
						ui.Text(c, entry.name).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(20).Ellipsis()
						ui.Text(c, uses).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(16).Ellipsis()
					})
					ui.Row(c).Gap(6).Shrink(0).Items(ui.Center).Children(func() {
						ui.Button(c, m.Rename).Small().Outline().Hit(hitHostTagRenameList.At(index), m.Rename)
						ui.Button(c, m.Delete).Small().DestructiveOutline().Hit(hitHostTagDeleteList.At(index), m.Delete)
					})
				})
			}
		})
	})
}

func (state *State) declareSyncScopeDrawerBody(c ui.C) {
	m, pal := state.messages.Tools, state.pal
	ui.Column(c).Fill().Gap(10).Children(func() {
		ui.Paragraph(c, m.SyncScopeDescription, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(17)
		scroll := ui.Scroll(c).Grow(1).Basis(0)
		scroll.Children(func() {
			ui.Column(c).FillWidth().Gap(6).Children(func() {
				for index, category := range syncCategories {
					label, description := state.syncCategoryText(category)
					on := state.syncScope.allows(category)
					id := hitSyncCategories.At(index)
					ui.Row(c).FillWidth().MinHeight(52).PadSides(8, 12, 8, 12).Gap(12).Items(ui.Center).
						Background(pal.workspace).Radius(radius.control).Border(1, withAlpha(pal.line, 0.85)).Children(func() {
						ui.Column(c).Grow(1).Shrink(1).Children(func() {
							ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(20)
							if description != "" {
								ui.Paragraph(c, description, 2).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15)
							}
						})
						ui.Switch(c, state.pageFlag(on), "").Label(label).Hit(id, label).Shrink(0)
					})
				}
			})
		})
	})
}

func (state *State) clickSettingsUX(id gfx.ID) bool {
	switch {
	case id == hitSettingsModifiedBack:
		state.settings.onlyModified = false
		return true
	case id == hitSettingsModifiedResetAll:
		state.resetAllModifiedSettings()
		return true
	case id.Scope() == hitSettingsModifiedJump:
		state.ensureSettingsModifiedCache()
		idx := item(id)
		if idx >= 0 && idx < len(state.settings.modifiedItems) {
			target := state.settings.modifiedItems[idx]
			state.settings.onlyModified = false
			state.selectSettingsCategory(target.category)
			if target.advanced != settingsAdvNone {
				state.settings.advOpen[target.advanced] = true
			}
			state.settings.jump = target.anchor
			state.settings.locate = target.anchor
			state.settings.locateSticky = false
			state.settings.locateArmed, state.settings.locateUntil = false, 0
		}
		return true
	case id.Scope() == hitSettingsModifiedReset:
		state.ensureSettingsModifiedCache()
		idx := item(id)
		if idx >= 0 && idx < len(state.settings.modifiedItems) {
			target := state.settings.modifiedItems[idx]
			state.resetSingleModifiedField(target.key, target.category)
		}
		return true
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
				state.markSettingsModifiedDirty()
				state.save()
			}
		}
		return true
	case id == hitHostTagManage:
		state.settings.hostTagsDrawerOpen = !state.settings.hostTagsDrawerOpen
		return true
	case id == hitSyncScopeManage:
		state.settings.syncScopeDrawerOpen = !state.settings.syncScopeDrawerOpen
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
