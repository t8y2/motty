package workbench

import (
	"fmt"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"reflect"
	"strconv"
)

var (
	hitSettingsModifiedFilter = tree.ID(settingsNavHits, "settings-modified-filter")
	hitSettingsModifiedJump   = tree.Sub(settingsHits, tree.Name("modified-jump"))
)

type modifiedSettingItem struct {
	key      string
	category settingsCategory
	label    string
	anchor   string
}

type modifiedSavedSpec struct {
	keys     []string
	category settingsCategory
	label    string
	anchor   string
}

func chooseAnchor(visible bool, exact, fallback string) string {
	if visible {
		return exact
	}
	return fallback
}

// modifiedSavedStateSpecs enumerates every user-editable preference backed by
// savedState fields (except composite pointer structs Toolbars and
// ApplicationTheme, which are decomposed per sub-control in
// computeModifiedSettings). Keeping this as one table lets tests assert by
// reflection that every field in settings_reset.go and savedState is accounted
// for.
func (state *State) modifiedSavedStateSpecs() []modifiedSavedSpec {
	m, tools := state.messages, state.messages.Tools
	navVisible := !state.terminalOnly
	localShellVis := localShellSettingVisible()

	return []modifiedSavedSpec{
		// General
		{[]string{"language"}, settingsGeneral, m.SettingsLanguage, m.SettingsLanguage},
		{[]string{"tray_icon_off"}, settingsGeneral, tools.GeneralTrayIcon, chooseAnchor(state.options.SetTrayIcon != nil, tools.GeneralTrayIcon, tools.GeneralKeepWindows)},
		{[]string{"close_action"}, settingsGeneral, tools.GeneralClose, chooseAnchor(state.closeActionVisible(), tools.GeneralClose, tools.GeneralKeepWindows)},
		{[]string{"keep_windows_on_exit"}, settingsGeneral, tools.GeneralKeepWindows, tools.GeneralKeepWindows},
		{[]string{"close_window_confirm"}, settingsGeneral, tools.CloseWindowConfirmRow, tools.CloseWindowConfirmRow},
		{[]string{"relaunch_action"}, settingsGeneral, tools.GeneralRelaunch, chooseAnchor(state.options.NewWindow != nil, tools.GeneralRelaunch, tools.GeneralKeepWindows)},
		{[]string{"d3d11_low_memory_uploads"}, settingsGeneral, m.SettingsD3D11Memory, chooseAnchor(state.options.D3D11Renderer, m.SettingsD3D11Memory, tools.GeneralKeepWindows)},

		// Layout & tabs
		{[]string{"terminal_only"}, settingsLayout, m.SettingsInterface, m.SettingsInterface},
		{[]string{"tab_orientation"}, settingsLayout, m.SettingsTabOrientation, m.SettingsTabOrientation},
		{[]string{"horizontal_tab_width_mode"}, settingsLayout, m.SettingsHorizontalTabWidthMode, chooseAnchor(state.tabOrientation == tabsHorizontal, m.SettingsHorizontalTabWidthMode, m.SettingsTabOrientation)},
		{[]string{"horizontal_tab_width"}, settingsLayout, m.SettingsHorizontalTabWidth, chooseAnchor(state.tabOrientation == tabsHorizontal, m.SettingsHorizontalTabWidth, m.SettingsTabOrientation)},
		{[]string{"vertical_tabs_auto_hide"}, settingsLayout, m.SettingsTabsAutoHide, chooseAnchor(state.tabOrientation == tabsVertical, m.SettingsTabsAutoHide, m.SettingsTabOrientation)},
		{[]string{"vertical_tabs_grouping"}, settingsLayout, m.SettingsTabsGrouping, chooseAnchor(state.tabOrientation == tabsVertical, m.SettingsTabsGrouping, m.SettingsTabOrientation)},
		{[]string{"tab_title_mode", "terminal_tab_title"}, settingsLayout, tools.TabTitleRow, tools.TabTitleRow},
		{[]string{"tab_double_click"}, settingsLayout, m.SettingsTabDoubleClick, m.SettingsTabDoubleClick},
		{[]string{"tab_hover_delay_ms"}, settingsLayout, m.SettingsTabHover, m.SettingsTabHover},
		{[]string{"hidden_nav", "nav_order", "hide_app_navigation"}, settingsLayout, m.SettingsSidebar, chooseAnchor(navVisible, m.SettingsSidebar, m.SettingsInterface)},
		{[]string{"terminal_toolbar_position"}, settingsLayout, m.SettingsToolbarPosition, chooseAnchor(navVisible, m.SettingsToolbarPosition, m.SettingsInterface)},
		{[]string{"rdp_floating_hosts"}, settingsLayout, m.HostsPanel.FloatRDP, chooseAnchor(navVisible, state.toolbarGroupName(toolbarWindow), m.SettingsInterface)},
		{[]string{"terminal_toolbar_size"}, settingsLayout, m.SettingsToolbarSize, chooseAnchor(navVisible, state.toolbarGroupName(toolbarTerminal), m.SettingsInterface)},
		{[]string{"number_duplicate_tabs"}, settingsLayout, m.SettingsNumberDuplicateTabs, m.SettingsNumberDuplicateTabs},
		{[]string{"tab_numbers"}, settingsLayout, m.SettingsTabNumbers, m.SettingsTabNumbers},
		{[]string{"workspace_max_panes"}, settingsLayout, m.SettingsWorkspaceMaxPanes, m.SettingsWorkspaceMaxPanes},
		{[]string{"background_output_alerts"}, settingsLayout, m.SettingsOutputAlerts, m.SettingsOutputAlerts},
		{[]string{"toast_position"}, settingsLayout, m.SettingsToastPosition, m.SettingsToastPosition},

		// Appearance
		{[]string{"theme"}, settingsAppearance, m.SettingsAppearance, m.SettingsAppearance},
		{[]string{"appearance_follow_terminal"}, settingsAppearance, m.SettingsAppearanceFollowTerminal, m.SettingsAppearanceFollowTerminal},
		{[]string{"animations_off"}, settingsAppearance, m.SettingsAnimationsOff, m.SettingsAnimationsOff},
		{[]string{"corners"}, settingsAppearance, m.SettingsCorners, m.SettingsCorners},
		{[]string{"icon_color"}, settingsAppearance, m.SettingsIconColor, m.SettingsIconColor},
		{[]string{"interface_text_size"}, settingsAppearance, m.SettingsTextSize, m.SettingsTextSize},
		{[]string{"interface_font", "interface_font_main_weight", "interface_font_bold_weight"}, settingsAppearance, m.SettingsInterfaceFont, chooseAnchor(state.interfaceFontRowVisible(), m.SettingsInterfaceFont, m.SettingsTextSize)},

		// Terminal
		{[]string{"terminal_scheme", "terminal_scheme_dark", "terminal_scheme_light"}, settingsTerminal, tools.SchemeGroup, tools.SchemeGroup},
		{[]string{"terminal_transparency"}, settingsTerminal, m.SettingsTransparency, chooseAnchor(state.terminalTransparent(), m.SettingsTransparency, tools.SchemeGroup)},
		{[]string{"terminal_blur"}, settingsTerminal, m.SettingsTerminalBlur, chooseAnchor(state.terminalTransparent() && state.options.WindowBlur, m.SettingsTerminalBlur, tools.SchemeGroup)},
		{[]string{"background"}, settingsTerminal, tools.BgEnabled, tools.BgEnabled},
		{[]string{"terminal_font_family", "terminal_font_face", "terminal_font_main_weight", "terminal_font_bold_weight"}, settingsTerminal, m.SettingsTerminalFontFamily, m.SettingsTerminalFontFamily},
		{[]string{"terminal_font_size"}, settingsTerminal, m.SettingsTerminalFontSize, m.SettingsTerminalFontSize},
		{[]string{"terminal_line_height_percent", "terminal_line_height"}, settingsTerminal, tools.LineHeightRow, tools.LineHeightRow},
		{[]string{"terminal_ligatures_off"}, settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigatures},
		{[]string{"terminal_padding"}, settingsTerminal, tools.PaddingRow, tools.PaddingRow},
		{[]string{"linux_ssh_bottom_rows"}, settingsTerminal, tools.TerminalBottomRows, tools.TerminalBottomRows},
		{[]string{"output_log_timestamp"}, settingsTerminal, tools.OutputLogTimeRow, tools.OutputLogTimeRow},
		{[]string{"terminal_cursor_steady"}, settingsTerminal, tools.CursorRow, tools.CursorRow},
		{[]string{"terminal_cursor"}, settingsTerminal, tools.CursorShapeRow, tools.CursorShapeRow},
		{[]string{"terminal_cursor_thickness"}, settingsTerminal, tools.CursorThicknessRow, chooseAnchor(state.terminalCursorStyle != cursorBlock, tools.CursorThicknessRow, tools.CursorShapeRow)},
		{[]string{"terminal_copy_on_select"}, settingsTerminal, tools.CopyOnSelectRow, tools.CopyOnSelectRow},
		{[]string{"terminal_right_click_paste"}, settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteRow},
		{[]string{"terminal_paste_confirm_off"}, settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmRow},
		{[]string{"terminal_paste_line_delay_ms"}, settingsTerminal, m.PasteReview.Interval, chooseAnchor(!state.pasteConfirmOff, m.PasteReview.Interval, tools.PasteConfirmRow)},
		{[]string{"local_start"}, settingsTerminal, m.SettingsLocalStart, m.SettingsLocalStart},
		{[]string{"local_shell", "hidden_shells"}, settingsTerminal, m.SettingsLocalShell, chooseAnchor(localShellVis, m.SettingsLocalShell, m.SettingsLocalStart)},
		{[]string{"command_completion_mode", "command_suggest_off", "command_inline_suggest_off"}, settingsTerminal, m.History.SuggestRow, m.History.SuggestRow},
		{[]string{"command_history"}, settingsTerminal, m.History.SettingsRow, m.History.SettingsRow},
		{[]string{"highlight_off"}, settingsTerminal, tools.HighlightEnabled, tools.HighlightEnabled},
		{[]string{"terminal_close_confirm"}, settingsTerminal, tools.CloseConfirmRow, tools.CloseConfirmRow},
		{[]string{"terminal_find"}, settingsTerminal, m.FindSettings.Title, m.FindSettings.Title},
		{[]string{"terminal_scrollback"}, settingsTerminal, m.SettingsTerminalScrollback, m.SettingsTerminalScrollback},
		{[]string{"terminal_font_fallbacks"}, settingsTerminal, tools.FontFallbackRow, tools.FontFallbackRow},
		{[]string{"terminal_intense"}, settingsTerminal, tools.IntenseRow, tools.IntenseRow},
		{[]string{"terminal_gutter"}, settingsTerminal, tools.GutterRow, tools.GutterRow},
		{[]string{"terminal_word_wrap_off"}, settingsTerminal, tools.MenuWordWrap, tools.MenuWordWrap},
		{[]string{"terminal_scrollbar_size"}, settingsTerminal, m.SettingsTerminalScrollbarSize, m.SettingsTerminalScrollbarSize},
		{[]string{"terminal_cursor_program"}, settingsTerminal, tools.CursorProgramRow, tools.CursorProgramRow},
		{[]string{"terminal_clipboard"}, settingsTerminal, m.SettingsTerminalClipboard, m.SettingsTerminalClipboard},
		{[]string{"terminalOption"}, settingsTerminal, m.SettingsTerminalOption, m.SettingsTerminalOption},
		{[]string{"terminal_word_separators"}, settingsTerminal, tools.WordSeparatorsRow, tools.WordSeparatorsRow},
		{[]string{"network_proxy"}, settingsTerminal, m.SettingsNetworkProxy, m.SettingsNetworkProxy},
		{[]string{"terminal_input_click_off"}, settingsTerminal, tools.InputClickRow, tools.InputClickRow},
		{[]string{"terminal_link_plain_click"}, settingsTerminal, tools.LinkPlainClickRow, tools.LinkPlainClickRow},
		{[]string{"terminal_paste_image"}, settingsTerminal, tools.PasteImageRow, tools.PasteImageRow},
		{[]string{"command_tab_cycle"}, settingsTerminal, m.Completion.TabCycleRow, m.Completion.TabCycleRow},
		{[]string{"command_accept_hint_off"}, settingsTerminal, m.Completion.AcceptHintRow, m.Completion.AcceptHintRow},
		{[]string{"local_startup_commands", "local_shell_args"}, settingsTerminal, m.SettingsLocalStartupCommands, chooseAnchor(localShellVis, m.SettingsLocalStartupCommands, m.SettingsLocalStart)},
		{[]string{"terminal_password_hint"}, settingsTerminal, tools.PasswordHintRow, tools.PasswordHintRow},
		{[]string{"container_shell_mode"}, settingsTerminal, tools.ContainerShellRow, tools.ContainerShellRow},
		{[]string{"container_shell_command"}, settingsTerminal, tools.ContainerShellCustomRow, chooseAnchor(state.containerShellMode == containerShellCustom, tools.ContainerShellCustomRow, tools.ContainerShellRow)},
		{[]string{"terminal_show_latency"}, settingsTerminal, tools.LatencyRow, tools.LatencyRow},
		{[]string{"terminal_bell_off"}, settingsTerminal, tools.BellRow, tools.BellRow},
		{[]string{"terminal_notifications"}, settingsTerminal, tools.NotifyRow, tools.NotifyRow},

		// Connection
		{[]string{"default_ssh_username"}, settingsConnection, m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHUsername},
		{[]string{"default_ssh_port"}, settingsConnection, m.SettingsDefaultSSHPort, m.SettingsDefaultSSHPort},
		{[]string{"connection_timeout_seconds"}, settingsConnection, m.SettingsConnectionTimeout, m.SettingsConnectionTimeout},
		{[]string{"connection_keepalive_seconds", "connection_keepalive_off"}, settingsConnection, m.SettingsConnectionKeepAlive, m.SettingsConnectionKeepAlive},
		{[]string{"connection_reconnect"}, settingsConnection, m.SettingsConnectionReconnect, m.SettingsConnectionReconnect},
		{[]string{"connection_debug_log"}, settingsConnection, m.SettingsSSHDebugLog, m.SettingsSSHDebugLog},
		{[]string{"close_on_end"}, settingsConnection, m.SettingsCloseOnEnd, m.SettingsCloseOnEnd},
		{[]string{"restore_connect"}, settingsConnection, m.SettingsRestore, m.SettingsRestore},
		{[]string{"startup_disabled"}, settingsConnection, m.SettingsStartupEnable, m.SettingsStartupEnable},
		{[]string{"startup_local", "startup_shell", "startup_hosts"}, settingsConnection, m.SettingsStartupRow, chooseAnchor(state.startupEnabled, m.SettingsStartupRow, m.SettingsStartupEnable)},
		{[]string{"startup_reuse"}, settingsConnection, m.SettingsStartupReuse, chooseAnchor(state.startupEnabled, m.SettingsStartupReuse, m.SettingsStartupEnable)},
		{[]string{"ssh_agent", "ssh_agent_path"}, settingsConnection, m.SettingsSSHAgent, m.SettingsSSHAgent},
		{[]string{"share_connections"}, settingsConnection, m.SettingsShare, m.SettingsShare},
		{[]string{"ssh_browser"}, settingsConnection, m.SettingsSSHBrowser, m.SettingsSSHBrowser},

		// Files
		{[]string{"sftp_panel_auto_open"}, settingsFiles, tools.FilesPanelAutoOpen, tools.FilesPanelAutoOpen},
		{[]string{"sftp_follow"}, settingsFiles, tools.FilesFollow, tools.FilesFollow},
		{[]string{"sftp_terminal_follow"}, settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollow},
		{[]string{"sftp_default_sort"}, settingsFiles, tools.FilesDefaultSort, tools.FilesDefaultSort},
		{[]string{"sftp_window_order"}, settingsFiles, tools.FilesWindowOrder, tools.FilesWindowOrder},
		{[]string{"sftp_open_mode"}, settingsFiles, tools.FilesOpenMode, tools.FilesOpenMode},
		{[]string{"sftp_directory_tree"}, settingsFiles, tools.FilesDirectoryTree, tools.FilesDirectoryTree},
		{[]string{"default_editor"}, settingsFiles, tools.FilesEditor, tools.FilesEditor},
		{[]string{"custom_editor_path"}, settingsFiles, tools.FilesCustomEditor, chooseAnchor(state.defaultEditor == editorCustom, tools.FilesCustomEditor, tools.FilesEditor)},
		{[]string{"sftp_download_directory"}, settingsFiles, tools.FilesDownloadDirectory, tools.FilesDownloadDirectory},
		{[]string{"terminal_receive_quiet"}, settingsFiles, tools.FilesReceiveQuiet, chooseAnchor(state.sftpDownloadDirectory != "", tools.FilesReceiveQuiet, tools.FilesDownloadDirectory)},
		{[]string{"sftp_rename_on_click"}, settingsFiles, m.SettingsFileRenameOnClick, m.SettingsFileRenameOnClick},
		{[]string{"sz_overwrite"}, settingsFiles, tools.FilesSZOverwrite, tools.FilesSZOverwrite},
		{[]string{"sftp_parallel"}, settingsFiles, tools.FilesParallel, tools.FilesParallel},
		{[]string{"sftp_path_input"}, settingsFiles, tools.FilesPathStyle, tools.FilesPathStyle},
		{[]string{"sftp_local_double_click"}, settingsFiles, tools.FilesLocalDoubleClick, tools.FilesLocalDoubleClick},
		{[]string{"sftp_columns"}, settingsFiles, tools.FilesColumns, tools.FilesColumns},
		{[]string{"file_preview_mb"}, settingsFiles, tools.FilesPreviewLimit, tools.FilesPreviewLimit},
		{[]string{"sftp_transfer_auto_open_off"}, settingsFiles, tools.FilesTransferAutoOpen, tools.FilesTransferAutoOpen},
		{[]string{"sftp_clear_uploads"}, settingsFiles, tools.FilesClearCompleted, tools.FilesClearCompleted},
		{[]string{"sftp_download_by_host_date"}, settingsFiles, tools.FilesDownloadByHostDate, tools.FilesDownloadByHostDate},
		{[]string{"sftp_keep_times"}, settingsFiles, tools.FilesKeepTimes, tools.FilesKeepTimes},

		// MCP (savedState-backed default host policy)
		{[]string{"agent_host_mode"}, settingsMCP, m.AISettings.AgentHosts, m.AISettings.AgentHosts},

		// Security
		{[]string{"session_logs_off"}, settingsSecurity, m.SessionLogs.SettingsCaptureRow, m.SessionLogs.SettingsCaptureRow},

		// Backup & sync
		{[]string{"sync_excluded"}, settingsBackup, tools.SyncScopeGroup, tools.SyncScopeGroup},

		// Keyboard shortcuts
		{[]string{"global_toggle_shortcut"}, settingsShortcuts, m.ShortcutGlobalToggle, chooseAnchor(state.options.SetGlobalToggleShortcut != nil, m.ShortcutGlobalToggle, m.ShortcutsTerminalPriority)},
		{[]string{"desktop_command_ctrl_off"}, settingsShortcuts, m.ShortcutsDesktopCommandCtrl, chooseAnchor(primaryModifier == gfx.ModifierMeta, m.ShortcutsDesktopCommandCtrl, m.ShortcutsTerminalPriority)},
		{[]string{"terminal_shortcut_priority"}, settingsShortcuts, m.ShortcutsTerminalPriority, m.ShortcutsTerminalPriority},

		// About
		{[]string{"update_source"}, settingsAbout, tools.GeneralUpdateSource, tools.GeneralUpdateSource},
		{[]string{"update_check"}, settingsAbout, tools.GeneralUpdateStartup, tools.GeneralUpdateStartup},
	}
}

func (state *State) toolbarGroupModified(group toolbarGroup) bool {
	entries := state.toolbars.entries(group)
	defaults := toolbarDefaults[group]
	if len(entries) != len(defaults) {
		return true
	}
	for i := range entries {
		if entries[i].Key != defaults[i].Key {
			return true
		}
		if group == toolbarTerminal && entries[i].Key == "latency" {
			continue
		}
		if entries[i].Enabled != defaults[i].Enabled {
			return true
		}
	}
	if group <= toolbarTerminal && state.toolbars.dock != nil {
		idx := 0
		for _, dockEntry := range state.toolbars.dock {
			if dockEntry.Group != group {
				continue
			}
			if dockEntry.Zone != state.defaultToolbarDockZoneFor(group, dockEntry.Key) {
				return true
			}
			if idx < len(defaults) && dockEntry.Key != defaults[idx].Key {
				return true
			}
			idx++
		}
	}
	return false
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

func normalizeSavedForModified(s savedState) savedState {
	if s.InterfaceTextSize == 0 {
		s.InterfaceTextSize = int(interfaceTextSizeDefault)
	}
	s.HorizontalTabWidth = normalizeHorizontalTabWidth(s.HorizontalTabWidth)
	return s
}

func (state *State) normalizedPristine() savedState {
	pristine := normalizeSavedForModified(state.pristine)
	// State.pristine is captured before restore() applies savedState{}, where
	// UpdateCheck != "off" enables startup update checks on non-elevated windows.
	if !state.elevated {
		pristine.UpdateCheck = updateCheckString(true)
	}
	return pristine
}

func savedValueEqual(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Slice, reflect.Map:
		if a.Len() == 0 && b.Len() == 0 {
			return true
		}
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}

func (state *State) computeModifiedSettings(dst []modifiedSettingItem) []modifiedSettingItem {
	saved := normalizeSavedForModified(state.snapshot())
	pristine := state.normalizedPristine()
	fieldIndex := savedFieldIndex()
	curVal := reflect.ValueOf(&saved).Elem()
	defVal := reflect.ValueOf(&pristine).Elem()
	m, tools := state.messages, state.messages.Tools
	aiMsg := m.AISettings
	navVisible := !state.terminalOnly

	for _, spec := range state.modifiedSavedStateSpecs() {
		modified := false
		for _, k := range spec.keys {
			if idx, ok := fieldIndex[k]; ok {
				if !savedValueEqual(curVal.Field(idx), defVal.Field(idx)) {
					modified = true
					break
				}
			}
		}
		if !modified {
			continue
		}
		dst = append(dst, modifiedSettingItem{
			key: spec.keys[0], category: spec.category,
			label: spec.label, anchor: spec.anchor,
		})
	}

	// Decomposed composite savedState preferences: Toolbars (per toolbar group)
	// and ApplicationTheme (opacity vs custom palette colors).
	for group := toolbarWindow; group <= toolbarSFTP; group++ {
		if state.toolbarGroupModified(group) {
			name := state.toolbarGroupName(group)
			dst = append(dst, modifiedSettingItem{
				key:      "toolbars:" + strconv.Itoa(int(group)),
				category: settingsLayout,
				label:    name,
				anchor:   chooseAnchor(navVisible, name, m.SettingsInterface),
			})
		}
	}
	if state.applicationTheme.Opacity != nil && *state.applicationTheme.Opacity != 100 {
		dst = append(dst, modifiedSettingItem{
			key:      "application_theme:opacity",
			category: settingsAppearance,
			label:    m.Themes.InterfaceBackgroundOpacity,
			anchor:   chooseAnchor(state.appearanceMode == appearanceCustom, m.Themes.InterfaceBackgroundOpacity, m.SettingsAppearance),
		})
	}
	if len(state.applicationTheme.Colors) > 0 {
		dst = append(dst, modifiedSettingItem{
			key:      "application_theme:colors",
			category: settingsAppearance,
			label:    m.Themes.InterfaceColors,
			anchor:   chooseAnchor(state.appearanceMode == appearanceCustom, m.Themes.InterfaceColors, m.SettingsAppearance),
		})
	}

	// Cloud sync auto-sync switch (stored on sync.manual when a service is configured).
	if state.sync.configured() && state.sync.manual {
		dst = append(dst, modifiedSettingItem{
			key:      "sync:manual",
			category: settingsBackup,
			label:    tools.SyncAuto,
			anchor:   tools.SyncAuto,
		})
	}

	// Keyboard shortcuts: tab-number modifier lives on Layout & tabs; all other
	// customized action chords live on Keyboard shortcuts.
	defShortcuts := defaultShortcuts()
	if state.shortcuts.chords.Chord(shortcutTabNumber) != defShortcuts.chords.Chord(shortcutTabNumber) {
		dst = append(dst, modifiedSettingItem{
			key:      "shortcut:tab_number",
			category: settingsLayout,
			label:    m.SettingsTabNumberKeys,
			anchor:   m.SettingsTabNumberKeys,
		})
	}
	for action := shortcutAction(1); action < shortcutActionCount; action++ {
		if action == shortcutTabNumber {
			continue
		}
		if state.shortcuts.chords.Chord(action) != defShortcuts.chords.Chord(action) {
			label := state.shortcutActionLabel(action)
			dst = append(dst, modifiedSettingItem{
				key:      "shortcut:" + strconv.Itoa(int(action)),
				category: settingsShortcuts,
				label:    label,
				anchor:   label,
			})
		}
	}

	// AI Assistant & MCP preferences (stored in the AI SQLite store).
	aiCur, aiDef := state.ai.settings, defaultAISettings()
	if aiCur.autoUpTo != aiDef.autoUpTo {
		dst = append(dst, modifiedSettingItem{key: "ai:auto_up_to", category: settingsAssistant, label: aiMsg.AutoRun, anchor: aiMsg.AutoRun})
	}
	if aiCur.sendKey != aiDef.sendKey {
		dst = append(dst, modifiedSettingItem{key: "ai:send_key", category: settingsAssistant, label: aiMsg.SendKey, anchor: aiMsg.SendKey})
	}
	if aiCur.keepHistory != aiDef.keepHistory {
		dst = append(dst, modifiedSettingItem{key: "ai:keep_history", category: settingsAssistant, label: aiMsg.History, anchor: aiMsg.History})
	}
	if aiCur.maxSteps != 0 && aiCur.maxSteps != aiDef.maxSteps {
		dst = append(dst, modifiedSettingItem{key: "ai:max_steps", category: settingsAssistant, label: aiMsg.MaxSteps, anchor: aiMsg.MaxSteps})
	}
	if aiCur.maxTargets != 0 && aiCur.maxTargets != aiDef.maxTargets {
		dst = append(dst, modifiedSettingItem{key: "ai:max_targets", category: settingsAssistant, label: aiMsg.TargetLimit, anchor: aiMsg.TargetLimit})
	}
	if aiCur.contextLines != aiDef.contextLines {
		dst = append(dst, modifiedSettingItem{key: "ai:context_lines", category: settingsAssistant, label: aiMsg.ContextLines, anchor: aiMsg.ContextLines})
	}
	if aiCur.maxTextBytes != 0 && (aiCur.maxTextBytes>>20) != (aiDef.maxTextBytes>>20) {
		dst = append(dst, modifiedSettingItem{key: "ai:attachment_text_mib", category: settingsAssistant, label: aiMsg.AttachmentTextLimit, anchor: aiMsg.AttachmentTextLimit})
	}
	if aiCur.redact != aiDef.redact {
		dst = append(dst, modifiedSettingItem{key: "ai:redact", category: settingsAssistant, label: aiMsg.Redact, anchor: aiMsg.Redact})
	}
	if aiCur.mcpEnabled != aiDef.mcpEnabled {
		dst = append(dst, modifiedSettingItem{key: "ai:mcp_enabled", category: settingsMCP, label: aiMsg.MCPEnable, anchor: aiMsg.MCPEnable})
	}
	if aiCur.mcpPort != aiDef.mcpPort {
		dst = append(dst, modifiedSettingItem{key: "ai:mcp_port", category: settingsMCP, label: aiMsg.MCPPort, anchor: chooseAnchor(aiCur.mcpEnabled, aiMsg.MCPPort, aiMsg.MCPEnable)})
	}
	if aiCur.mcpMode != aiDef.mcpMode {
		dst = append(dst, modifiedSettingItem{key: "ai:mcp_mode", category: settingsMCP, label: aiMsg.MCPMode, anchor: chooseAnchor(aiCur.mcpEnabled, aiMsg.MCPMode, aiMsg.MCPEnable)})
	}
	if aiCur.agentMode != aiDef.agentMode {
		dst = append(dst, modifiedSettingItem{key: "ai:agent_mode", category: settingsMCP, label: aiMsg.AgentMode, anchor: aiMsg.AgentMode})
	}

	return dst
}

// declareModifiedNavPill renders the compact "Modified N" filter pill in the
// top-right of the Settings category rail without steady-state allocations.
func (page *settingsPage) declareModifiedNavPill() {
	state, pal := page.state, page.state.pal
	state.ensureSettingsModifiedCache()
	view := &state.settings
	active := view.onlyModified
	bg, border, fg := pal.surface, withAlpha(pal.line, 0.9), pal.muted
	if active {
		bg, border, fg = pal.accentSoft, pal.accent, pal.accent
	} else if page.canvas().Hovered() == hitSettingsModifiedFilter {
		bg, fg = pal.surfaceSoft, pal.text
	}
	pill := ui.Row().Height(24).PadX(9).Center().Radius(12).Background(bg).Border(1, border).Shrink(0)
	page.hitOn(pill, hitSettingsModifiedFilter, view.modifiedPill, gfx.HitOptions{
		Role: gfx.RoleButton, Selected: active, Cursor: gfx.PointerCursorHand,
	})
	pill.Children(func() {
		ui.Text(view.modifiedPill).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(fg)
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
					components.ButtonAction{ID: hitSettingsModifiedJump.At(index), Label: sec.ModifiedJump, Variant: components.ButtonDefault},
				)
			}
		})
	})
}
