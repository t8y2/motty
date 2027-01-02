package workbench

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/i18n"
	"motty/internal/update"
)

// aiPreference exposes only the values selected for a public settings row.
type aiPreference struct {
	id, title, section       string
	category                 settingsCategory
	tab                      settingsTab
	current, stored, choices any
	setBool                  func(bool)
}

type aiPreferenceChoice struct {
	value, label string
}

// aiChoiceKey names native options independently of the interface language.
func aiChoiceKey(option any) string {
	switch v := option.(type) {
	case appearanceMode:
		return [...]string{"dark", "light", "system", "custom"}[v]
	case cornerStyle:
		return [...]string{"rounded", "square"}[v]
	case windowButtonStyle:
		return [...]string{"desktop", "traffic_lights"}[v]
	case agentKind:
		return [...]string{"system", savedAgentOnePassword, savedAgentBitwarden, savedAgentCustom}[v]
	case agentHostMode:
		return [...]string{"follow", "none", "all"}[v]
	case gate.Mode:
		switch v {
		case gate.ModeObserve:
			return "observe"
		case gate.ModeAllowAll:
			return "allow-all"
		}
		return "ask"
	case completionMode:
		return [...]string{"off", "list", "inline"}[v]
	case tabNumberChoice:
		return [...]string{"none", "primary", "alt", "primary_shift"}[v]
	}
	if key := fmt.Sprint(option); key != "" {
		return key
	}
	return "default"
}

// aiChoiceLabels pairs stable native values with the settings page's labels.
func aiChoiceLabels[T any](options []T, label func(T) string) []aiPreferenceChoice {
	labels := make([]aiPreferenceChoice, len(options))
	for i, option := range options {
		labels[i] = aiPreferenceChoice{aiChoiceKey(option), label(option)}
	}
	return labels
}

// publicPreferences pairs live values with their saved equivalents. The desktop
// uses its pristine snapshot for defaults. A headless reader supplies its profile.
// Never snapshot the running window here: snapshot also flushes pending edits.
func publicPreferences(s *State, p *savedState, headless bool, live aiSettings) []aiPreference {
	m, t := s.messages, s.messages.Tools
	items := make([]aiPreference, 0, 224)
	var category settingsCategory
	var tab settingsTab
	var section string
	add := func(id, title string, current, stored any, choices ...any) {
		row := aiPreference{id: id, title: title, category: category, tab: tab, section: section, current: current, stored: stored}
		if len(choices) > 0 {
			row.choices = choices[0]
			if options, ok := row.choices.([]aiPreferenceChoice); ok {
				for _, option := range options {
					if current == option.label {
						row.current = option.value
					}
					if stored == option.label {
						row.stored = option.value
					}
				}
			}
		} else if _, ok := current.(bool); ok {
			row.choices = []bool{false, true}
		}
		items = append(items, row)
	}

	addBool := func(id, title string, field *bool, stored bool, inverted bool) {
		current := *field
		if inverted {
			current = !current
		}
		add(id, title, current, stored)
		items[len(items)-1].setBool = func(value bool) {
			if inverted {
				value = !value
			}
			*field = value
		}
	}

	category = settingsGeneral
	section = m.SettingsSecLanguage
	lang := i18n.English
	for _, l := range settingsLanguageChoices {
		if p.Language == l.String() {
			lang = l
		}
	}
	add("language", m.SettingsLanguage, s.settingsLanguageLabel(s.language), s.settingsLanguageLabel(lang), aiChoiceLabels(settingsLanguageChoices[:], s.settingsLanguageLabel))
	add("terminal_only", m.SettingsInterface, s.settingsInterfaceLabel(s.terminalOnly), s.settingsInterfaceLabel(p.TerminalOnly), aiChoiceLabels(settingsInterfaceChoices[:], s.settingsInterfaceLabel))
	section = m.SettingsSecStartExit
	if !headless && s.options.StartAtLogin != nil {
		add("start_at_login", t.GeneralLogin, s.loginOn, false)
	}
	if !headless && s.jmsHandlerOffered() {
		add("jms_handler", t.GeneralJMSHandler, s.jmsHandlerThisApp, false)
	}
	add("tray_icon", t.GeneralTrayIcon, !s.trayIconOff, !p.TrayIconOff)
	add("close_action", t.GeneralClose, s.settingsCloseLabel(s.closeAction), s.settingsCloseLabel(closeActionFromString(p.CloseAction)), aiChoiceLabels(settingsCloseChoices[:], s.settingsCloseLabel))
	add("keep_windows_on_exit", t.GeneralKeepWindows, s.settingsKeepWindowsLabel(s.keepWindows), s.settingsKeepWindowsLabel(keepWindowsPolicyFromString(p.KeepWindowsOnExit)), aiChoiceLabels(settingsKeepWindowsChoices[:], s.settingsKeepWindowsLabel))
	add("relaunch_action", t.GeneralRelaunch, s.settingsRelaunchLabel(s.relaunchAction), s.settingsRelaunchLabel(relaunchActionFromString(p.RelaunchAction)), aiChoiceLabels(settingsRelaunchChoices[:], s.settingsRelaunchLabel))
	section = m.SettingsSecNotify
	add("background_output_alerts", m.SettingsOutputAlerts, s.backgroundOutputAlerts, p.BackgroundOutputAlerts)
	add("toast_position", m.SettingsToastPosition, s.settingsToastPlacementLabel(s.toastPlacement), s.settingsToastPlacementLabel(toastPlacementFromString(p.ToastPlacement)), aiChoiceLabels(settingsToastPlacementChoices[:], s.settingsToastPlacementLabel))
	section = m.SettingsSecWorkspace
	add("workspace_max_panes", m.SettingsWorkspaceMaxPanes, s.workspaceMaxPanes, normalizeWorkspacePanes(p.WorkspaceMaxPanes))
	add("exact_search", m.SettingsSearchMode, s.settingsSearchModeLabel(s.exactSearch), s.settingsSearchModeLabel(p.ExactSearch), aiChoiceLabels(settingsSearchModeChoices[:], s.settingsSearchModeLabel))
	section = m.SettingsSecToolbars
	var bars toolbarPreferences
	bars.restore(p.Toolbars)
	add("window_toolbar", m.Toolbars.Window, s.toolbars.entries(toolbarWindow), bars.entries(toolbarWindow))
	add("terminal_toolbar", m.Toolbars.Terminal, s.toolbars.entries(toolbarTerminal), bars.entries(toolbarTerminal))
	add("sftp_toolbar", m.Toolbars.SFTP, s.toolbars.entries(toolbarSFTP), bars.entries(toolbarSFTP))
	add("terminal_toolbar_position", m.SettingsToolbarPosition, s.settingsToolbarPositionLabel(s.terminalToolbarPosition), s.settingsToolbarPositionLabel(terminalToolbarPositionFromString(p.TerminalToolbarPosition)), aiChoiceLabels(settingsToolbarPositionChoices[:], s.settingsToolbarPositionLabel))
	add("sidebar_hidden", m.SettingsSidebar, append([]string{}, s.hiddenNav.savedKeys()...), append([]string{}, hiddenNavPages(p.HiddenNav).savedKeys()...))
	add("hide_app_navigation", m.HideAppNavigation, s.appNavigation.hide, p.HideAppNavigation)
	add("rdp_floating_hosts", m.HostsPanel.FloatRDP, s.rdpFloatingHosts, p.RDPFloatingHosts)

	section = m.ModuleWindows.Group
	for mod := detachableModule(0); mod < detachableModuleCount; mod++ {
		mode := mod.defaultMode()
		if p.ModuleWindows != nil {
			mode = moduleWindowModeFromSaved(mod, *p.ModuleWindows.field(mod))
		}
		add("module_"+mod.key(), s.moduleLabel(mod), s.moduleWindowModeLabel(s.moduleWindowMode(mod)), s.moduleWindowModeLabel(mode), []aiPreferenceChoice{{"main", m.ModuleWindows.ModeMain}, {"window", m.ModuleWindows.ModeWindow}})
	}
	category = settingsAppearance
	section = m.SettingsSecTheme
	add("theme", m.SettingsAppearance, s.settingsAppearanceLabel(s.appearanceMode), s.settingsAppearanceLabel(appearanceModeFromString(p.Theme)), aiChoiceLabels(settingsAppearanceChoices[:], s.settingsAppearanceLabel))
	add("appearance_follow_terminal", m.SettingsAppearanceFollowTerminal, s.appearanceFollowTerminal, p.AppearanceFollowTerminal)
	add("animations_off", m.SettingsAnimationsOff, s.animationsOff, p.AnimationsOff)
	section = m.SettingsSecShape
	add("corners", m.SettingsCorners, s.settingsCornerLabel(s.cornerStyle), s.settingsCornerLabel(cornerStyleFromString(p.Corners)), aiChoiceLabels(settingsCornerChoices[:], s.settingsCornerLabel))
	add("icon_color", m.SettingsIconColor, s.iconColor.saved(), iconColorFromString(p.IconColor).saved(), iconColorNames[:])
	section = m.SettingsSecText
	add("interface_text_size", m.SettingsTextSize, s.interfaceTextSize, normalizeInterfaceTextSize(p.InterfaceTextSize))
	add("interface_font", m.SettingsInterfaceFont, cmp.Or(s.uiFont.family, "default"), cmp.Or(p.InterfaceFont, "default"))
	section = m.SettingsSecWindow
	opacity := 100
	if p.ApplicationTheme != nil && p.ApplicationTheme.Opacity != nil {
		opacity = *p.ApplicationTheme.Opacity
	}
	add("interface_background_opacity", m.Themes.InterfaceBackgroundOpacity, s.applicationOpacity(), opacity)
	add("window_buttons", m.SettingsWindowButtons, s.settingsWindowButtonLabel(s.windowButtons), s.settingsWindowButtonLabel(windowButtonStyleFromString(p.WindowButtons)), aiChoiceLabels(settingsWindowButtonChoices[:], s.settingsWindowButtonLabel))
	add("terminal_transparency", m.SettingsTransparency, int(s.terminalTransparency.Value), p.TerminalTransparency)
	add("terminal_blur", m.SettingsTerminalBlur, int(s.terminalBlur.Value), p.TerminalBlur)
	section = m.SettingsSecTabs
	add("tab_orientation", m.SettingsTabOrientation, s.settingsTabOrientationLabel(s.tabOrientation), s.settingsTabOrientationLabel(tabOrientationFromString(p.TabOrientation)), aiChoiceLabels(settingsTabOrientationChoices[:], s.settingsTabOrientationLabel))
	add("tab_icons", m.SettingsTabIcons, !s.tabIconsHidden, !p.TabIconsHidden)
	add("tab_hover_delay_ms", m.SettingsTabHover, s.tabHoverDelayMS, normalizeTabHoverDelay(p.TabHoverDelayMS), settingsTabHoverDelayChoices[:])
	add("horizontal_tab_width_mode", m.SettingsHorizontalTabWidthMode, s.settingsHorizontalTabWidthModeLabel(s.horizontalTabWidthMode), s.settingsHorizontalTabWidthModeLabel(horizontalTabWidthModeFromString(p.HorizontalTabWidthMode)), aiChoiceLabels(settingsHorizontalTabWidthModeChoices[:], s.settingsHorizontalTabWidthModeLabel))
	add("horizontal_tab_width", m.SettingsHorizontalTabWidth, int(s.horizontalTabMaxWidth()), normalizeHorizontalTabWidth(p.HorizontalTabWidth))
	add("vertical_tabs_auto_hide", m.SettingsTabsAutoHide, s.verticalTabs.autoHide, p.VerticalTabsAutoHide)
	add("vertical_tabs_grouping", m.SettingsTabsGrouping, s.verticalTabs.grouping, p.VerticalTabsGrouping)

	category = settingsShortcuts
	if !headless && s.options.SetGlobalToggleShortcut != nil {
		section = m.ShortcutsGlobalGroup
		add("shortcut_global_toggle", m.ShortcutGlobalToggle, s.globalToggleLabel(), chordLabel(defaultGlobalToggleShortcut()))
	}
	section = ""
	addBool("terminal_shortcut_priority", m.ShortcutsTerminalPriority, &s.terminalShortcutPriority, p.TerminalShortcutPriority, false)
	addBool("terminal_ctrl_w_close_tab", m.ShortcutsCtrlWCloseTab, &s.terminalCtrlWCloseTab, p.TerminalCtrlWCloseTab, false)
	section = m.ShortcutsDesktopGroup
	addBool("desktop_command_ctrl", m.ShortcutsDesktopCommandCtrl, &s.desktopCommandCtrlOff, !p.DesktopCommandCtrlOff, true)
	keys := restoreShortcuts(p.Shortcuts)
	for _, group := range shortcutGroups {
		section = group.title(s)
		for _, action := range group.actions {
			add("shortcut_"+action.String(), s.shortcutActionLabel(action), s.shortcuts.labels[action], keys.labels[action])
		}
	}

	category, tab = settingsTerminal, settingsTabTerminalDisplay
	section = t.SchemeGroup
	add("terminal_scheme", t.SchemeGroup, map[string]string{"dark": s.terminalSchemes[appearanceDark], "light": s.terminalSchemes[appearanceLight]}, map[string]string{"dark": cmp.Or(p.TerminalSchemeDark, defaultSchemeID), "light": cmp.Or(p.TerminalSchemeLight, defaultSchemeID)})
	section = m.SettingsSecFont
	add("terminal_font_size", m.SettingsTerminalFontSize, int(s.terminalFontSizeBase), int(normalizeTerminalFontSize(float32(p.TerminalFontSize))))
	font := "system"
	if terminalFontFaceFromString(p.TerminalFontFace) == gfx.MonoClassic {
		font = "classic"
	}
	currentFont := s.fonts.family
	if currentFont == "" {
		currentFont = "system"
		if s.fonts.classic {
			currentFont = "classic"
		}
	}
	add("terminal_font_family", m.SettingsTerminalFontFamily, currentFont, cmp.Or(p.TerminalFontFamily, font))
	add("terminal_font_fallbacks", t.FontFallbackRow, append([]string{}, s.fonts.fallbacks...), append([]string{}, p.TerminalFontFallbacks...))
	addBool("terminal_ligatures", m.SettingsTerminalLigatures, &s.terminalLigaturesOff, !p.TerminalLigaturesOff, true)
	add("terminal_command_blocks", m.SettingsTerminalCommandBlocks, s.terminalCommandBlocks, p.TerminalCommandBlocks)
	add("terminal_intense", t.IntenseRow, s.settingsIntenseLabel(s.terminalIntense), s.settingsIntenseLabel(terminalIntenseFromString(p.TerminalIntense)), aiChoiceLabels(settingsIntenseChoices[:], s.settingsIntenseLabel))
	percent := p.TerminalLineHeightPercent
	if percent == 0 {
		percent = terminalLineHeightDefault
	}
	add("terminal_line_height_percent", t.LineHeightRow, int(s.terminalLineHeight.Value), percent)
	section = m.SettingsSecCursor
	addBool("terminal_cursor_blink", t.CursorRow, &s.terminalCursorSteady, !p.TerminalCursorSteady, true)
	add("terminal_cursor", t.CursorShapeRow, s.settingsCursorStyleLabel(s.terminalCursorStyle), s.settingsCursorStyleLabel(terminalCursorStyleFromString(p.TerminalCursor)), aiChoiceLabels(settingsCursorStyleChoices[:], s.settingsCursorStyleLabel))
	add("terminal_cursor_thickness", t.CursorThicknessRow, s.settingsCursorThicknessLabel(s.terminalCursorThickness), s.settingsCursorThicknessLabel(cursorThicknessFromString(p.TerminalCursorThickness)), aiChoiceLabels(settingsCursorThicknessChoices[:], s.settingsCursorThicknessLabel))
	add("terminal_cursor_trail", t.CursorTrailRow, s.settingsCursorTrailLabel(s.terminalCursorTrail), s.settingsCursorTrailLabel(cursorTrailModeFromString(p.TerminalCursorTrail)), aiChoiceLabels(settingsCursorTrailChoices[:], s.settingsCursorTrailLabel))
	trailFast := normalizeCursorTrailFastMS(p.TerminalCursorTrailFastMS)
	trailSlow := normalizeCursorTrailSlowMS(p.TerminalCursorTrailSlowMS, trailFast)
	add("terminal_cursor_trail_dwell_ms", t.CursorTrailDwellRow, normalizeCursorTrailDwellMS(int(s.terminalCursorTrailDwell.Value)), normalizeCursorTrailDwellMS(p.TerminalCursorTrailDwellMS))
	add("terminal_cursor_trail_threshold", t.CursorTrailThresholdRow, normalizeCursorTrailThreshold(int(s.terminalCursorTrailThreshold.Value)), normalizeCursorTrailThreshold(p.TerminalCursorTrailThreshold))
	add("terminal_cursor_trail_fast_ms", t.CursorTrailFastRow, normalizeCursorTrailFastMS(int(s.terminalCursorTrailFast.Value)), trailFast)
	add("terminal_cursor_trail_slow_ms", t.CursorTrailSlowRow, normalizeCursorTrailSlowMS(int(s.terminalCursorTrailSlow.Value), normalizeCursorTrailFastMS(int(s.terminalCursorTrailFast.Value))), trailSlow)
	add("terminal_cursor_override", t.CursorProgramRow, !s.terminalCursorProgram, !p.TerminalCursorProgram)
	section = m.SettingsSecLayout
	add("terminal_padding", t.PaddingRow, s.settingsPaddingLabel(s.terminalPad), s.settingsPaddingLabel(terminalPadFromString(p.TerminalPadding)), aiChoiceLabels(settingsPaddingChoices[:], s.settingsPaddingLabel))
	add("terminal_gutter", t.GutterRow, s.settingsGutterLabel(s.terminalGutter), s.settingsGutterLabel(terminalGutterFromString(p.TerminalGutter)), aiChoiceLabels(settingsGutterChoices[:], s.settingsGutterLabel))
	add("terminal_gutter_date", t.GutterDate, s.terminalGutterDate, p.TerminalGutterDate)
	add("terminal_gutter_millis", t.GutterMillis, s.terminalGutterMillis, p.TerminalGutterMillis)
	add("terminal_scrollback", m.SettingsTerminalScrollback, s.terminalScrollback, normalizeTerminalScrollback(p.TerminalScrollback))
	add("terminal_scrollbar_size", m.SettingsTerminalScrollbarSize, s.settingsScrollbarSizeLabel(s.terminalScrollbarSize), s.settingsScrollbarSizeLabel(scrollbarSizeFromString(p.TerminalScrollbarSize)), aiChoiceLabels(settingsScrollbarSizeChoices[:], s.settingsScrollbarSizeLabel))
	add("terminal_word_wrap", t.MenuWordWrap, !s.terminalWordWrapOff, !p.TerminalWordWrapOff)
	add("linux_ssh_bottom_rows", t.TerminalBottomRows, s.terminalBottomRows, p.TerminalBottomRows, settingsTerminalBottomRows[:])
	add("terminal_alternate_scrollback", t.AltScrollback, s.terminalAlternateScrollback, p.TerminalAlternateScrollback)
	add("terminal_keep_margins", t.TerminalKeepMargins, s.terminalKeepMargins, p.TerminalKeepMargins)
	section = t.BgGroup
	bg := p.Background
	visibility, blur := 20, 0
	if bg != nil {
		if bg.Visibility != nil {
			visibility = *bg.Visibility
		}
		if bg.Blur != nil {
			blur = *bg.Blur
		}
	}
	add("background_enabled", t.BgEnabled, s.bg.set && !s.bg.disabled, bg != nil && !bg.Disabled)
	addBool("background_global", t.BgGlobal, &s.bg.global, bg != nil && bg.Global, false)
	addBool("background_hide_application", t.BgHideApplication, &s.bg.hideApplicationBackground, bg != nil && bg.HideApplicationBackground, false)
	add("background_visibility", t.BgVisibility, int(s.bg.visibility.Value), visibility)
	add("background_blur", t.BgBlur, int(s.bg.blur.Value), blur)

	tab = settingsTabTerminalInput
	section = m.SettingsSecKeyboard
	add("terminal_option", m.SettingsTerminalOption, s.settingsOptionLabel(s.terminalOption), s.settingsOptionLabel(terminalOptionModeFromString(p.TerminalOption)), aiChoiceLabels(settingsOptionChoices[:], s.settingsOptionLabel))
	add("terminal_ctrl_c_mode", m.SettingsTerminalCtrlCMode, s.terminalCtrlCLabel(s.terminalCtrlCMode), s.terminalCtrlCLabel(normalizeTerminalCtrlCMode(terminalCtrlCMode(p.TerminalCtrlCMode))), aiChoiceLabels(terminalCtrlCChoices[:], s.terminalCtrlCLabel))
	addBool("terminal_ctrl_v_paste", t.CtrlVPasteRow, &s.terminalCtrlVPasteOff, !p.TerminalCtrlVPasteOff, true)
	section = m.SettingsSecMouse
	addBool("terminal_input_click", t.InputClickRow, &s.terminalInputClickOff, !p.TerminalInputClickOff, true)
	addBool("terminal_right_click_paste", t.RightClickPasteRow, &s.terminalRightClickPaste, p.TerminalRightClickPaste, false)
	addBool("terminal_middle_click_paste", t.MiddleClickPasteRow, &s.terminalMiddleClickPasteOff, !p.TerminalMiddleClickPasteOff, true)
	add("terminal_link_detect", t.LinkDetectRow, !s.terminalLinkDetectionOff, !p.TerminalLinkDetectionOff)
	addBool("terminal_link_plain_click", t.LinkPlainClickRow, &s.terminalLinkPlainClick, p.TerminalLinkPlainClick, false)
	addBool("terminal_backspace_selection", t.BackspaceSelectionRow, &s.terminalBackspaceSelection, p.TerminalBackspaceSelection, false)
	addBool("terminal_copy_on_select", t.CopyOnSelectRow, &s.terminalCopyOnSelect, p.TerminalCopyOnSelect, false)
	add("terminal_word_separators", t.WordSeparatorsRow, s.terminalWordSeparators, p.TerminalWordSeparators)
	section = m.SettingsSecClipboard
	add("terminal_clipboard", m.SettingsTerminalClipboard, s.settingsClipboardLabel(s.terminalClipboard), s.settingsClipboardLabel(terminalClipboardPolicyFromString(p.TerminalClipboard)), aiChoiceLabels(settingsClipboardChoices[:], s.settingsClipboardLabel))
	add("terminal_paste_confirm", t.PasteConfirmRow, !s.pasteConfirmOff, !p.TerminalPasteConfirmOff)
	delay := p.TerminalPasteLineDelayMS
	if delay < 1 || delay > maxPasteLineDelayMS {
		delay = defaultPasteLineDelayMS
	}
	add("terminal_paste_line_delay_ms", m.PasteReview.Interval, s.pasteLineDelayMS, delay)
	add("terminal_paste_image", t.PasteImageRow, !s.pasteImageOff, p.TerminalPasteImage != "off")
	add("terminal_paste_files", m.PasteFiles.SettingRow, s.settingsPasteFilesLabel(s.terminalPasteFiles), s.settingsPasteFilesLabel(terminalPasteFilesPolicyFromString(p.TerminalPasteFiles)), aiChoiceLabels(settingsPasteFilesChoices[:], s.settingsPasteFilesLabel))
	tab = settingsTabTerminalBehavior
	section = m.SettingsSecTabs
	add("tab_title_mode", t.TabTitleRow, s.settingsTabTitleLabel(s.tabTitleMode), s.settingsTabTitleLabel(p.TabTitleMode), aiChoiceLabels(settingsTabTitleChoices[:], s.settingsTabTitleLabel))
	choices := map[string]string{}
	for _, action := range settingsTabDoubleClickChoices {
		choices[action.String()] = s.settingsTabDoubleClickLabel(action)
	}
	add(tools.TabDoubleClick, m.SettingsTabDoubleClick, s.tabDoubleClick, tabDoubleClickFromString(p.TabDoubleClick), choices)
	add("tab_numbers", m.SettingsTabNumbers, s.tabNumbers, p.TabNumbers)
	binding := keys.chords.Chord(shortcutTabNumber)
	modifier := ""
	for _, option := range s.tabNumberOptions() {
		if mods, ok := tabNumberModifiers(option.ID); ok && mods == binding.Modifiers {
			modifier = option.Label
		}
	}
	add("tab_number_keys", m.SettingsTabNumberKeys, s.tabNumberChoiceLabel(s.tabNumberChoice()), modifier, aiChoiceLabels(tabNumberChoices[:], s.tabNumberChoiceLabel))
	addBool("tab_ip_suffix", m.SettingsTabIPSuffix, &s.tabIPSuffix, p.TabIPSuffix, false)
	addBool("number_duplicate_tabs", m.SettingsNumberDuplicateTabs, &s.numberDuplicateTabs, p.NumberDuplicateTabs, false)
	section = m.SettingsSecAlerts
	addBool("terminal_bell", t.BellRow, &s.terminalBellOff, !p.TerminalBellOff, true)
	add("terminal_notifications", t.NotifyRow, s.notificationMode != terminalNotifyOff, p.TerminalNotifications != string(terminalNotifyOff))
	add("terminal_show_latency", t.LatencyRow, s.terminalShowLatency, p.TerminalShowLatency)
	section = m.SettingsSecConfirm
	addBool("terminal_close_confirm", t.CloseConfirmRow, &s.closeConfirmOff, p.TerminalCloseConfirm != "off", true)
	addBool("close_window_confirm", t.CloseWindowConfirmRow, &s.closeWindowConfirmOff, p.CloseWindowConfirm != "off", true)
	addBool("copy_credential_confirm", t.CopyCredentialConfirmRow, &s.copyCredentialConfirmOff, p.CopyCredentialConfirm != "off", true)
	section = m.SettingsSecLocal
	add("local_start", m.SettingsLocalStart, s.settingsLocalStartLabel(s.localStart), s.settingsLocalStartLabel(localStartPolicyFromString(p.LocalStart)), aiChoiceLabels(settingsLocalStartChoices[:], s.settingsLocalStartLabel))
	section = t.RemoteTabContainers
	add("container_shell_mode", t.ContainerShellRow, s.settingsContainerShellLabel(s.containerShellMode), s.settingsContainerShellLabel(parseContainerShellMode(p.ContainerShellMode, p.ContainerPreferBash)), aiChoiceLabels(settingsContainerShellChoices[:], s.settingsContainerShellLabel))
	section = m.SettingsSecOutputLog
	add("auto_output_log", t.AutoLogRow, s.autoLog.Enabled, p.AutoLog.Enabled && p.AutoLog.Directory != "")
	add("auto_log_retention_days", t.AutoLogRetention, s.autoLog.retention(), p.AutoLog.retention(), []int{7, 30, 90, -1})
	addBool("output_save_time", t.OutputSaveTimeRow, &s.outputSaveTime, p.OutputSaveTime, false)
	add("output_log_timestamp", t.OutputLogTimeRow, s.settingsOutputLogTimeLabel(s.outputLogTimestamp), s.settingsOutputLogTimeLabel(outputLogTimeFormat(p.OutputLogTimestamp)), aiChoiceLabels(settingsOutputLogTimeChoices[:], s.settingsOutputLogTimeLabel))
	section = m.FindSettings.Title
	find := p.TerminalFind.normalized()
	add("terminal_find_foreground", m.FindSettings.Foreground, s.terminalFindPrefs.Foreground, find.Foreground)
	add("terminal_find_background", m.FindSettings.Background, s.terminalFindPrefs.Background, find.Background)
	add("terminal_find_opacity", m.FindSettings.Opacity, s.terminalFindPrefs.Opacity, find.Opacity)
	add("terminal_find_origin", m.FindSettings.Origin, s.findOriginLabel(s.terminalFindPrefs.Origin), s.findOriginLabel(find.Origin), aiChoiceLabels(terminalFindOrigins[:], s.findOriginLabel))

	tab = settingsTabTerminalAssist
	section = m.Completion.Group
	mode := completionList
	if p.CommandCompletionMode == "inline" {
		mode = completionInline
	} else if p.CommandCompletionMode == "off" || p.CommandCompletionMode == "" && p.CommandSuggestOff {
		mode = completionOff
	}
	add("command_completion_mode", m.History.SuggestRow, s.settingsCompletionLabel(s.completionMode()), s.settingsCompletionLabel(mode), aiChoiceLabels(settingsCompletionChoices[:], s.settingsCompletionLabel))
	addBool("command_tab_cycle", m.Completion.TabCycleRow, &s.history.tabCycle, p.CommandTabCycle, false)
	add("command_accept_hint", m.Completion.AcceptHintRow, !s.history.acceptHintOff, !p.CommandAcceptHintOff)
	add("command_history", m.History.SettingsRow, s.history.on, p.CommandHistory)
	section = t.HighlightGroup
	add("highlight_enabled", t.HighlightEnabled, !s.highlighting.off, !p.HighlightOff)
	section = m.Autofill.Group
	add("terminal_password_hint", t.PasswordHintRow, !s.passwordHintOff, p.TerminalPasswordHint != "off")

	category, tab = settingsConnection, settingsTabNone
	section = m.SettingsSecHostDefaults
	port := p.DefaultSSHPort
	if !validSSHPort(port) {
		port = defaultPort
	}
	add("default_ssh_port", m.SettingsDefaultSSHPort, s.defaultSSHPort, port)
	addBool("default_ssh_prompt_username", m.SettingsPromptSSHUsername, &s.sshPromptUsername, p.DefaultSSHPromptUsername, false)
	section = m.SettingsSecReliability
	timeout, keepAlive := connectionTimes(*p)
	seconds := func(options []time.Duration) []int {
		values := make([]int, len(options))
		for i, v := range options {
			values[i] = int(v / time.Second)
		}
		return values
	}
	add("connection_timeout_seconds", m.SettingsConnectionTimeout, int(s.connectionTimeout/time.Second), int(timeout/time.Second))
	add("connection_keepalive_seconds", m.SettingsConnectionKeepAlive, int(s.connectionKeepAlive/time.Second), int(keepAlive/time.Second), seconds(settingsKeepAliveChoices[:]))
	add("connection_reconnect", m.SettingsConnectionReconnect, s.settingsReconnectLabel(s.connectionReconnect), s.settingsReconnectLabel(reconnectPolicyFromString(p.ConnectionReconnect)), aiChoiceLabels(settingsReconnectChoices[:], s.settingsReconnectLabel))
	add("share_connections", m.SettingsShare, s.shareConnections != shareConnectionsOff, shareConnectionsPolicyFromString(p.ShareConnections) != shareConnectionsOff)
	add("connection_debug_log", m.SettingsSSHDebugLog, s.sshDebugLogEnabled(), p.ConnectionDebugLog)
	section = m.SettingsSecLifecycle
	add("close_on_end", m.SettingsCloseOnEnd, s.settingsCloseOnEndLabel(s.closeOnEnd), s.settingsCloseOnEndLabel(closeOnEndPolicyFromString(p.CloseOnEnd)), aiChoiceLabels(settingsCloseOnEndChoices[:], s.settingsCloseOnEndLabel))
	add("restore_connect", m.SettingsRestore, s.settingsRestoreLabel(s.restoreConnect), s.settingsRestoreLabel(restoreConnectPolicyFromString(p.RestoreConnect)), aiChoiceLabels(settingsRestoreChoices[:], s.settingsRestoreLabel))
	addBool("startup_enabled", m.SettingsStartupEnable, &s.startupEnabled, !p.StartupDisabled, false)
	addBool("startup_reuse", m.SettingsStartupReuse, &s.startupReuse, p.StartupReuse, false)
	addBool("monitor_panel_auto_open", m.SettingsMonitorAutoOpen, &s.monitorPanelAutoOpen, p.MonitorPanelAutoOpen, false)
	section = m.SettingsSecProxy
	add("network_proxy", m.SettingsNetworkProxy, s.settingsNetworkProxyLabel(s.networkProxy), s.settingsNetworkProxyLabel(networkProxyModeFromString(p.NetworkProxy)), aiChoiceLabels(settingsNetworkProxyChoices[:], s.settingsNetworkProxyLabel))
	section = m.SettingsSecSSH
	add("ssh_agent", m.SettingsSSHAgent, s.settingsAgentKindLabel(s.sshAgent.kind), s.settingsAgentKindLabel(agentChoiceFromSaved(p.SSHAgent, p.SSHAgentPath).kind), aiChoiceLabels(settingsAgentKindChoices[:], s.settingsAgentKindLabel))
	if !headless && !browserPlatform() {
		owner := s.syncLeader()
		if owner.sshSync.loaded {
			add("ssh_config_sync", m.SSHSync.ToggleRow, owner.sshSync.file.Enabled, false)
		}
	}
	addBool("shell_integration", m.SettingsShellIntegration, &s.shellIntegrationOff, !p.ShellIntegrationOff, true)
	section = m.SettingsSecX11
	add("x11_server", m.X11Server, s.settingsX11ServerLabel(s.x11Server), s.settingsX11ServerLabel(x11ServerModeFromString(p.X11Server)), aiChoiceLabels(settingsX11ServerChoices[:], s.settingsX11ServerLabel))
	add("x11_remote_access", m.X11RemoteAccess, s.settingsX11RemoteLabel(s.x11RemoteMode), s.settingsX11RemoteLabel(x11RemoteAccessFromString(p.X11RemoteAccess)), aiChoiceLabels(settingsX11RemoteAccessChoices[:], s.settingsX11RemoteLabel))
	add("x11_display", m.X11RemoteDisplay, s.x11Display, normalizeX11Display(p.X11Display))
	section = m.SettingsSSHNewHostDefaults
	addBool("default_ssh_forward_x11", t.X11Forward, &s.sshHostDefaults.forwardX11, p.DefaultSSHForwardX11, false)
	addBool("default_ssh_agent_forward", t.AgentForward, &s.sshHostDefaults.agentForward, p.DefaultSSHAgentForward, false)
	addBool("default_ssh_share_tabs", t.ShareTabs, &s.sshHostDefaults.shareTabs, p.DefaultSSHShareTabs, false)
	addBool("default_ssh_no_history", m.History.HostNoRecord, &s.sshHostDefaults.noHistory, p.DefaultSSHNoHistory, false)
	addBool("default_ssh_auto_record", t.AutoRecord, &s.sshHostDefaults.autoRecord, p.DefaultSSHAutoRecord, false)
	var idleSeconds []int
	for _, preset := range sshDefaultIdleKeepAliveChoices {
		idleSeconds = append(idleSeconds, int(preset.duration()/time.Second))
	}
	add("default_ssh_idle_seconds", t.IdleKeepAliveField, int(s.sshHostDefaults.idleKeepAlive.duration()/time.Second), int(sshDefaultIdleKeepAlive(p.DefaultSSHIdleSeconds).duration()/time.Second), idleSeconds)

	category = settingsFiles
	section = m.SettingsSecSFTPPanel
	addBool("sftp_panel_auto_open", t.FilesPanelAutoOpen, &s.sftpPanelAutoOpen, p.SFTPPanelAutoOpen, false)
	add("sftp_follow", t.FilesFollow, !s.sftpFollowOff, p.SFTPFollow != "off")
	addBool("sftp_terminal_follow", t.FilesTerminalFollow, &s.sftpTerminalFollow, p.SFTPTerminalFollow, false)
	section = m.SettingsSecDualPane
	add("sftp_directory_tree", t.FilesDirectoryTree, s.sftpDirectoryTree, p.SFTPDirectoryTree)
	add("sftp_pinned_tab", t.FilesPinnedTab, s.sftpPinnedTab, p.SFTPPinnedTab)
	section = m.SettingsSecFileList
	addBool("sftp_rename_on_click", m.SettingsFileRenameOnClick, &s.sftpRenameOnClick, p.SFTPRenameOnClick, false)
	add("sftp_columns", t.FilesColumns, s.sftpColumns.settingsValue(), restoreSFTPColumnPreferences(p.SFTPColumns).settingsValue())
	add("sftp_path_input", t.FilesPathStyle, s.settingsPathLabel(s.sftpPathInput), s.settingsPathLabel(p.SFTPPathInput), aiChoiceLabels(settingsPathChoices[:], s.settingsPathLabel))
	sorts := []aiPreferenceChoice{{"name", t.FilesSortName}, {"created_desc", t.FilesSortCreatedDesc}, {"created_asc", t.FilesSortCreatedAsc}, {"modified_desc", t.FilesSortModifiedDesc}, {"modified_asc", t.FilesSortModifiedAsc}, {"size_asc", t.FilesSortSizeAsc}, {"size_desc", t.FilesSortSizeDesc}}
	sort := p.SFTPDefaultSort
	if sort < 0 || sort >= len(sorts) {
		sort = 0
	}
	add("sftp_default_sort", t.FilesDefaultSort, sorts[s.sftpDefaultSort].label, sorts[sort].label, sorts)
	add("sftp_local_double_click", t.FilesLocalDoubleClick, s.localDoubleClickLabel(s.sftpLocalDoubleClick), s.localDoubleClickLabel(p.SFTPLocalDoubleClick), aiChoiceLabels(settingsLocalDoubleClickChoices[:], s.localDoubleClickLabel))
	add("file_preview_mb", t.FilesPreviewLimit, s.filePreviewMB, normalizeFilePreviewMB(p.FilePreviewMB))
	section = m.SettingsSecEditor
	add("editor_tab_limit", t.FilesEditorTabLimit, s.editorTabLimit, normalizeEditorTabLimit(p.EditorTabLimit))
	if !browserPlatform() {
		editorChoices := []aiPreferenceChoice{{string(editorMotty), s.editorChoiceName(editorMotty)}, {"none", s.editorChoiceName(editorNone)}}
		for _, editor := range editors {
			editorChoices = append(editorChoices, aiPreferenceChoice{string(editor.id), s.editorChoiceName(editor.id)})
		}
		if customEditorChoice() || s.defaultEditor == editorCustom {
			editorChoices = append(editorChoices, aiPreferenceChoice{string(editorCustom), s.editorChoiceName(editorCustom)})
		}
		storedEditor, _ := migrateDefaultEditor(*p)
		add("default_editor", t.FilesEditor, s.editorChoiceName(s.defaultEditor), s.editorChoiceName(storedEditor), editorChoices)
	}
	section = m.SettingsSecRemoteDesktop
	addBool("rdp_confirm_files", m.SettingsRDPConfirmFiles, &s.rdpConfirmFiles, p.RDPConfirmFiles, false)
	section = m.SettingsSecTransfer
	addBool("sftp_transfer_auto_open", t.FilesTransferAutoOpen, &s.sftpTransferAutoOpenOff, !p.SFTPTransferAutoOpenOff, true)
	addBool("sftp_clear_uploads", t.FilesClearCompleted, &s.sftpClearCompleted, p.SFTPClearCompleted, false)
	parallel := p.SFTPParallel
	if !slices.Contains(settingsParallelChoices[:], parallel) {
		parallel = DefaultSFTPParallel
	}
	add("sftp_parallel", t.FilesParallel, s.sftpParallel, parallel, settingsParallelChoices[:])
	add("sftp_keep_times", t.FilesKeepTimes, !s.sftpKeepTimesOff, p.SFTPKeepTimes != "off")
	addBool("sftp_compress_folders", t.FilesCompressFolders, &s.sftpCompressFolders, p.SFTPCompressFolders, false)
	addBool("sftp_drop_rz", t.FilesDropRZ, &s.sftpDropRZOff, !p.SFTPDropRZOff, true)
	section = m.SettingsSecDownload
	add("terminal_receive_quiet", t.FilesReceiveQuiet, s.terminalReceiveQuiet, p.TerminalReceiveQuiet && p.SFTPDownloadDirectory != sftpDownloadAsk)
	addBool("sz_overwrite", t.FilesSZOverwrite, &s.szOverwrite, p.SZOverwrite, false)
	addBool("sftp_download_by_host_date", t.FilesDownloadByHostDate, &s.sftpDownloadByHostDate, p.SFTPDownloadByHostDate, false)

	// AI preferences live in a separate database, outside the headless profile.
	if !headless {
		a, defaults := m.AISettings, defaultAISettings()
		category, tab = settingsAssistant, settingsTabAIBehavior
		section = m.SettingsSecChat
		add("ai_context_lines", a.ContextLines, live.contextLines, defaults.contextLines, aiContextChoices[:])
		add("ai_attachment_text_mib", a.AttachmentTextLimit, live.maxTextBytes>>20, defaults.maxTextBytes>>20, aiTextLimitChoices[:])
		add("ai_send_key", a.SendKey, s.settingsAISendKeyLabel(live.sendKey), s.settingsAISendKeyLabel(defaults.sendKey), aiChoiceLabels(settingsAISendKeyChoices[:], s.settingsAISendKeyLabel))
		section = m.SettingsSecHistory
		add("ai_history", a.History, live.keepHistory, defaults.keepHistory)
		tab = settingsTabAISafety
		section = m.SettingsSecRun
		add("ai_auto_run", a.AutoRun, s.aiRiskLabel(live.autoUpTo), s.aiRiskLabel(defaults.autoUpTo), aiChoiceLabels(aiRiskChoices[:], s.aiRiskLabel))
		add("ai_max_steps", a.MaxSteps, live.maxSteps, defaults.maxSteps)
		add("ai_target_limit", a.TargetLimit, live.maxTargets, defaults.maxTargets)
		section = m.SettingsSecPrivacy
		add("ai_redact", a.Redact, live.redact, defaults.redact)
		category, tab = settingsMCP, settingsTabNone
		section = a.MCPHTTPTitle
		add("mcp_enabled", a.MCPEnable, live.mcpEnabled, defaults.mcpEnabled)
		section = a.MCPSecPermissions
		add("mcp_mode", a.MCPMode, s.aiMCPModeLabel(live.mcpMode), s.aiMCPModeLabel(defaults.mcpMode), aiChoiceLabels(aiMCPModeChoices[:], s.aiMCPModeLabel))
		if !browserPlatform() {
			add("mcp_approval_notify", a.MCPQuietApproval, live.mcpQuietApproval, defaults.mcpQuietApproval)
			add("agent_mode", a.AgentMode, s.aiAgentModeLabel(live.agentMode), s.aiAgentModeLabel(defaults.agentMode), aiChoiceLabels(aiAgentModeChoices[:], s.aiAgentModeLabel))
		}
		section = a.MCPSecScope
		add("agent_host_mode", a.AgentHosts, s.agentHostModeLabel(s.effectiveAgentHostMode()), s.agentHostModeLabel(agentHostModeFromSaved(p.AgentHostMode)), aiChoiceLabels(agentHostModeChoices[:], s.agentHostModeLabel))
		section = a.MCPSecService
		if !browserPlatform() {
			add("mcp_port", a.MCPPort, live.mcpPort, defaults.mcpPort)
		}
	}
	category, tab = settingsSecurity, settingsTabNone
	section = m.SessionLogs.SettingsGroup
	add("session_logs", m.SessionLogs.SettingsCaptureRow, !s.sessionLogsOff, !p.SessionLogsOff)
	category, tab = settingsBackup, settingsTabBackupSync
	section = m.SettingsSecSyncStatus
	add("sync_auto", t.SyncAuto, !s.sync.manual, p.Sync == nil || !p.Sync.Manual)
	tab, section = settingsTabBackupScope, t.SyncScopeGroup
	scope := migrateSyncScope(newSyncScope(p.SyncExcluded), p.SyncScopeGeneration)
	for _, key := range syncCategories {
		title, _ := s.syncCategoryText(key)
		add("sync_scope_"+strings.ReplaceAll(string(key), "-", "_"), title, s.syncScope.allows(key), scope.allows(key))
	}
	category, tab = settingsUpdates, settingsTabNone
	section = ""
	add("update_source", t.GeneralUpdateSource, s.settingsUpdateSourceLabel(s.update.source), s.settingsUpdateSourceLabel(update.ParseSource(p.UpdateSource)), aiChoiceLabels(settingsUpdateSourceChoices[:], s.settingsUpdateSourceLabel))
	add("update_at_start", t.GeneralUpdateStartup, s.updateAtStart, p.UpdateCheck != "off")
	if s.supportsInPlaceUpdate() {
		addBool("update_auto_download", t.GeneralUpdateAutoDownload, &s.updateAutoDownload, p.UpdateAutoDownload, false)
	}
	return items
}
