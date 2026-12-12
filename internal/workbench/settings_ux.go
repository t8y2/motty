package workbench

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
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
	hitHostTagInlineInput   = tree.ID(hostTagSettingsHits, "inline-input")
	hitSyncScopeManage      = tree.ID(settingsHits, "sync-scope-manage")
	hitSyncScopeEnableAll   = tree.ID(settingsHits, "sync-scope-enable-all")
	hitSyncServiceMenu      = tree.ID(settingsHits, "sync-service-menu")
	hitShortcutFilterMod    = tree.ID(settingsHits, "shortcut-filter-modified")
	hitFindSettingsOpen     = tree.ID(settingsHits, "find-settings-open")
	hitAIDefaultModelSelect = tree.ID(settingsHits, "ai-default-model-select")
)

type modifiedSettingItem struct {
	key      string
	keys     []string
	category settingsCategory
	label    string
	anchor   string
	advanced settingsAdvancedGroup
}

type modifiedSavedSpec struct {
	keys     []string
	category settingsCategory
	label    string
	anchor   string
	advanced settingsAdvancedGroup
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
	m, tools, sec := state.messages, state.messages.Tools, state.messages.Sections
	navVisible := !state.terminalOnly
	localShellVis := localShellSettingVisible()

	return []modifiedSavedSpec{
		// General
		{[]string{"language"}, settingsGeneral, m.SettingsLanguage, m.SettingsLanguage, settingsAdvNone},
		{[]string{"tray_icon_off"}, settingsGeneral, tools.GeneralTrayIcon, chooseAnchor(state.options.SetTrayIcon != nil, tools.GeneralTrayIcon, sec.GeneralLifecycleGroup), settingsAdvNone},
		{[]string{"close_action"}, settingsGeneral, tools.GeneralClose, chooseAnchor(state.closeActionVisible(), tools.GeneralClose, sec.GeneralLifecycleGroup), settingsAdvNone},
		{[]string{"keep_windows_on_exit"}, settingsGeneral, tools.GeneralKeepWindows, tools.GeneralKeepWindows, settingsAdvNone},
		{[]string{"close_window_confirm"}, settingsGeneral, tools.CloseWindowConfirmRow, tools.CloseWindowConfirmRow, settingsAdvNone},
		{[]string{"relaunch_action"}, settingsGeneral, tools.GeneralRelaunch, chooseAnchor(state.options.NewWindow != nil, tools.GeneralRelaunch, sec.GeneralLifecycleGroup), settingsAdvGeneral},
		{[]string{"d3d11_low_memory_uploads"}, settingsGeneral, m.SettingsD3D11Memory, chooseAnchor(state.options.D3D11Renderer, m.SettingsD3D11Memory, sec.GeneralLifecycleGroup), settingsAdvGeneral},

		// Layout & tabs
		{[]string{"terminal_only"}, settingsLayout, m.SettingsInterface, m.SettingsInterface, settingsAdvNone},
		{[]string{"tab_orientation"}, settingsLayout, m.SettingsTabOrientation, m.SettingsTabOrientation, settingsAdvNone},
		{[]string{"horizontal_tab_width_mode"}, settingsLayout, m.SettingsHorizontalTabWidthMode, chooseAnchor(state.tabOrientation == tabsHorizontal, m.SettingsHorizontalTabWidthMode, m.SettingsTabOrientation), settingsAdvNone},
		{[]string{"horizontal_tab_width"}, settingsLayout, m.SettingsHorizontalTabWidth, chooseAnchor(state.tabOrientation == tabsHorizontal, m.SettingsHorizontalTabWidth, m.SettingsTabOrientation), settingsAdvNone},
		{[]string{"vertical_tabs_auto_hide"}, settingsLayout, m.SettingsTabsAutoHide, chooseAnchor(state.tabOrientation == tabsVertical, m.SettingsTabsAutoHide, m.SettingsTabOrientation), settingsAdvNone},
		{[]string{"vertical_tabs_grouping"}, settingsLayout, m.SettingsTabsGrouping, chooseAnchor(state.tabOrientation == tabsVertical, m.SettingsTabsGrouping, m.SettingsTabOrientation), settingsAdvNone},
		{[]string{"tab_title_mode", "terminal_tab_title"}, settingsLayout, tools.TabTitleRow, tools.TabTitleRow, settingsAdvNone},
		{[]string{"tab_double_click"}, settingsLayout, m.SettingsTabDoubleClick, m.SettingsTabDoubleClick, settingsAdvNone},
		{[]string{"hidden_nav", "nav_order", "hide_app_navigation"}, settingsLayout, m.SettingsSidebar, chooseAnchor(navVisible, m.SettingsSidebar, m.SettingsInterface), settingsAdvNone},
		{[]string{"terminal_toolbar_position"}, settingsLayout, m.SettingsToolbarPosition, chooseAnchor(navVisible, m.SettingsToolbarPosition, m.SettingsInterface), settingsAdvNone},
		{[]string{"rdp_floating_hosts"}, settingsLayout, m.HostsPanel.FloatRDP, chooseAnchor(navVisible, state.toolbarGroupName(toolbarWindow), m.SettingsInterface), settingsAdvNone},
		{[]string{"terminal_toolbar_size"}, settingsLayout, m.SettingsToolbarSize, chooseAnchor(navVisible, state.toolbarGroupName(toolbarTerminal), m.SettingsInterface), settingsAdvNone},
		{[]string{"number_duplicate_tabs"}, settingsLayout, m.SettingsNumberDuplicateTabs, m.SettingsNumberDuplicateTabs, settingsAdvLayout},
		{[]string{"tab_numbers"}, settingsLayout, m.SettingsTabNumbers, m.SettingsTabNumbers, settingsAdvLayout},
		{[]string{"workspace_max_panes"}, settingsLayout, m.SettingsWorkspaceMaxPanes, m.SettingsWorkspaceMaxPanes, settingsAdvLayout},
		{[]string{"background_output_alerts"}, settingsLayout, m.SettingsOutputAlerts, m.SettingsOutputAlerts, settingsAdvLayout},
		{[]string{"toast_position"}, settingsLayout, m.SettingsToastPosition, m.SettingsToastPosition, settingsAdvLayout},

		// Appearance
		{[]string{"theme"}, settingsAppearance, m.SettingsAppearance, m.SettingsAppearance, settingsAdvNone},
		{[]string{"appearance_follow_terminal"}, settingsAppearance, m.SettingsAppearanceFollowTerminal, m.SettingsAppearanceFollowTerminal, settingsAdvNone},
		{[]string{"animations_off"}, settingsAppearance, m.SettingsAnimationsOff, m.SettingsAnimationsOff, settingsAdvNone},
		{[]string{"corners"}, settingsAppearance, m.SettingsCorners, m.SettingsCorners, settingsAdvNone},
		{[]string{"icon_color"}, settingsAppearance, m.SettingsIconColor, m.SettingsIconColor, settingsAdvNone},
		{[]string{"interface_text_size"}, settingsAppearance, m.SettingsTextSize, m.SettingsTextSize, settingsAdvNone},
		{[]string{"interface_font", "interface_font_main_weight", "interface_font_bold_weight"}, settingsAppearance, m.SettingsInterfaceFont, chooseAnchor(state.interfaceFontRowVisible(), m.SettingsInterfaceFont, sec.AppearanceStyleGroup), settingsAdvNone},

		// Terminal
		{[]string{"terminal_scheme", "terminal_scheme_dark", "terminal_scheme_light"}, settingsTerminal, tools.SchemeGroup, tools.SchemeGroup, settingsAdvNone},
		{[]string{"terminal_transparency"}, settingsTerminal, m.SettingsTransparency, chooseAnchor(state.terminalTransparent(), m.SettingsTransparency, tools.SchemeGroup), settingsAdvNone},
		{[]string{"terminal_blur"}, settingsTerminal, m.SettingsTerminalBlur, chooseAnchor(state.terminalTransparent() && state.options.WindowBlur, m.SettingsTerminalBlur, tools.SchemeGroup), settingsAdvNone},
		{[]string{"background"}, settingsTerminal, tools.BgEnabled, tools.BgEnabled, settingsAdvNone},
		{[]string{"terminal_font_family", "terminal_font_face", "terminal_font_main_weight", "terminal_font_bold_weight"}, settingsTerminal, m.SettingsTerminalFontFamily, m.SettingsTerminalFontFamily, settingsAdvNone},
		{[]string{"terminal_font_size"}, settingsTerminal, m.SettingsTerminalFontSize, m.SettingsTerminalFontSize, settingsAdvNone},
		{[]string{"terminal_line_height_percent", "terminal_line_height"}, settingsTerminal, tools.LineHeightRow, tools.LineHeightRow, settingsAdvNone},
		{[]string{"terminal_ligatures_off"}, settingsTerminal, m.SettingsTerminalLigatures, m.SettingsTerminalLigatures, settingsAdvNone},
		{[]string{"terminal_padding"}, settingsTerminal, tools.PaddingRow, tools.PaddingRow, settingsAdvNone},
		{[]string{"linux_ssh_bottom_rows"}, settingsTerminal, tools.TerminalBottomRows, tools.TerminalBottomRows, settingsAdvNone},
		{[]string{"output_log_timestamp"}, settingsTerminal, tools.OutputLogTimeRow, tools.OutputLogTimeRow, settingsAdvNone},
		{[]string{"terminal_cursor_steady"}, settingsTerminal, tools.CursorRow, tools.CursorRow, settingsAdvNone},
		{[]string{"terminal_cursor"}, settingsTerminal, tools.CursorShapeRow, tools.CursorShapeRow, settingsAdvNone},
		{[]string{"terminal_cursor_thickness"}, settingsTerminal, tools.CursorThicknessRow, chooseAnchor(state.terminalCursorStyle != cursorBlock, tools.CursorThicknessRow, tools.CursorShapeRow), settingsAdvNone},
		{[]string{"terminal_copy_on_select"}, settingsTerminal, tools.CopyOnSelectRow, tools.CopyOnSelectRow, settingsAdvNone},
		{[]string{"terminal_right_click_paste"}, settingsTerminal, tools.RightClickPasteRow, tools.RightClickPasteRow, settingsAdvNone},
		{[]string{"terminal_paste_confirm_off"}, settingsTerminal, tools.PasteConfirmRow, tools.PasteConfirmRow, settingsAdvNone},
		{[]string{"terminal_paste_line_delay_ms"}, settingsTerminal, m.PasteReview.Interval, chooseAnchor(!state.pasteConfirmOff, m.PasteReview.Interval, tools.PasteConfirmRow), settingsAdvNone},
		{[]string{"local_start"}, settingsTerminal, m.SettingsLocalStart, m.SettingsLocalStart, settingsAdvNone},
		{[]string{"local_shell", "hidden_shells"}, settingsTerminal, m.SettingsLocalShell, chooseAnchor(localShellVis, m.SettingsLocalShell, sec.TerminalShellGroup), settingsAdvNone},
		{[]string{"command_completion_mode", "command_suggest_off", "command_inline_suggest_off"}, settingsTerminal, m.History.SuggestRow, m.History.SuggestRow, settingsAdvNone},
		{[]string{"command_history"}, settingsTerminal, m.History.SettingsRow, m.History.SettingsRow, settingsAdvNone},
		{[]string{"highlight_off"}, settingsTerminal, tools.HighlightEnabled, tools.HighlightEnabled, settingsAdvNone},
		{[]string{"terminal_close_confirm"}, settingsTerminal, tools.CloseConfirmRow, tools.CloseConfirmRow, settingsAdvNone},
		{[]string{"terminal_find"}, settingsTerminal, m.FindSettings.Title, m.FindSettings.Title, settingsAdvTerminal},
		{[]string{"terminal_scrollback"}, settingsTerminal, m.SettingsTerminalScrollback, m.SettingsTerminalScrollback, settingsAdvTerminal},
		{[]string{"terminal_font_fallbacks"}, settingsTerminal, tools.FontFallbackRow, tools.FontFallbackRow, settingsAdvTerminal},
		{[]string{"terminal_intense"}, settingsTerminal, tools.IntenseRow, tools.IntenseRow, settingsAdvTerminal},
		{[]string{"terminal_gutter"}, settingsTerminal, tools.GutterRow, tools.GutterRow, settingsAdvTerminal},
		{[]string{"terminal_scrollbar_size"}, settingsTerminal, m.SettingsTerminalScrollbarSize, m.SettingsTerminalScrollbarSize, settingsAdvTerminal},
		{[]string{"terminal_cursor_program"}, settingsTerminal, tools.CursorProgramRow, tools.CursorProgramRow, settingsAdvTerminal},
		{[]string{"terminal_clipboard"}, settingsTerminal, m.SettingsTerminalClipboard, m.SettingsTerminalClipboard, settingsAdvTerminal},
		{[]string{"terminalOption"}, settingsTerminal, m.SettingsTerminalOption, m.SettingsTerminalOption, settingsAdvTerminal},
		{[]string{"terminal_word_separators"}, settingsTerminal, tools.WordSeparatorsRow, tools.WordSeparatorsRow, settingsAdvTerminal},
		{[]string{"network_proxy"}, settingsTerminal, m.SettingsNetworkProxy, m.SettingsNetworkProxy, settingsAdvTerminal},
		{[]string{"terminal_input_click_off"}, settingsTerminal, tools.InputClickRow, tools.InputClickRow, settingsAdvTerminal},
		{[]string{"terminal_link_plain_click"}, settingsTerminal, tools.LinkPlainClickRow, tools.LinkPlainClickRow, settingsAdvTerminal},
		{[]string{"terminal_paste_image"}, settingsTerminal, tools.PasteImageRow, tools.PasteImageRow, settingsAdvTerminal},
		{[]string{"command_tab_cycle"}, settingsTerminal, m.Completion.TabCycleRow, m.Completion.TabCycleRow, settingsAdvTerminal},
		{[]string{"command_accept_hint_off"}, settingsTerminal, m.Completion.AcceptHintRow, m.Completion.AcceptHintRow, settingsAdvTerminal},
		{[]string{"local_startup_commands", "local_shell_args"}, settingsTerminal, m.SettingsLocalStartupCommands, chooseAnchor(localShellVis, m.SettingsLocalStartupCommands, sec.TerminalAdvancedGroup), settingsAdvTerminal},
		{[]string{"terminal_password_hint"}, settingsTerminal, tools.PasswordHintRow, tools.PasswordHintRow, settingsAdvTerminal},
		{[]string{"container_shell_mode"}, settingsTerminal, tools.ContainerShellRow, tools.ContainerShellRow, settingsAdvTerminal},
		{[]string{"container_shell_command"}, settingsTerminal, tools.ContainerShellCustomRow, chooseAnchor(state.containerShellMode == containerShellCustom, tools.ContainerShellCustomRow, tools.ContainerShellRow), settingsAdvTerminal},
		{[]string{"terminal_show_latency"}, settingsTerminal, tools.LatencyRow, tools.LatencyRow, settingsAdvTerminal},
		{[]string{"terminal_bell_off"}, settingsTerminal, tools.BellRow, tools.BellRow, settingsAdvTerminal},
		{[]string{"terminal_notifications"}, settingsTerminal, tools.NotifyRow, tools.NotifyRow, settingsAdvTerminal},

		// Connection
		{[]string{"default_ssh_username"}, settingsConnection, m.SettingsDefaultSSHUsername, m.SettingsDefaultSSHUsername, settingsAdvNone},
		{[]string{"default_ssh_port"}, settingsConnection, m.SettingsDefaultSSHPort, m.SettingsDefaultSSHPort, settingsAdvNone},
		{[]string{"connection_timeout_seconds"}, settingsConnection, m.SettingsConnectionTimeout, m.SettingsConnectionTimeout, settingsAdvNone},
		{[]string{"connection_keepalive_seconds", "connection_keepalive_off"}, settingsConnection, m.SettingsConnectionKeepAlive, m.SettingsConnectionKeepAlive, settingsAdvNone},
		{[]string{"connection_reconnect"}, settingsConnection, m.SettingsConnectionReconnect, m.SettingsConnectionReconnect, settingsAdvNone},
		{[]string{"connection_debug_log"}, settingsConnection, m.SettingsSSHDebugLog, m.SettingsSSHDebugLog, settingsAdvNone},
		{[]string{"close_on_end"}, settingsConnection, m.SettingsCloseOnEnd, m.SettingsCloseOnEnd, settingsAdvNone},
		{[]string{"restore_connect"}, settingsConnection, m.SettingsRestore, m.SettingsRestore, settingsAdvNone},
		{[]string{"startup_disabled"}, settingsConnection, m.SettingsStartupEnable, m.SettingsStartupEnable, settingsAdvNone},
		{[]string{"startup_local", "startup_shell", "startup_hosts"}, settingsConnection, m.SettingsStartupRow, chooseAnchor(state.startupEnabled, m.SettingsStartupRow, m.SettingsStartupEnable), settingsAdvNone},
		{[]string{"startup_reuse"}, settingsConnection, m.SettingsStartupReuse, chooseAnchor(state.startupEnabled, m.SettingsStartupReuse, m.SettingsStartupEnable), settingsAdvNone},
		{[]string{"ssh_agent", "ssh_agent_path"}, settingsConnection, m.SettingsSSHAgent, m.SettingsSSHAgent, settingsAdvNone},
		{[]string{"share_connections"}, settingsConnection, m.SettingsShare, m.SettingsShare, settingsAdvConnection},
		{[]string{"ssh_browser"}, settingsConnection, m.SettingsSSHBrowser, m.SettingsSSHBrowser, settingsAdvConnection},

		// Files
		{[]string{"sftp_panel_auto_open"}, settingsFiles, tools.FilesPanelAutoOpen, tools.FilesPanelAutoOpen, settingsAdvNone},
		{[]string{"sftp_follow"}, settingsFiles, tools.FilesFollow, tools.FilesFollow, settingsAdvNone},
		{[]string{"sftp_terminal_follow"}, settingsFiles, tools.FilesTerminalFollow, tools.FilesTerminalFollow, settingsAdvNone},
		{[]string{"sftp_default_sort"}, settingsFiles, tools.FilesDefaultSort, tools.FilesDefaultSort, settingsAdvNone},
		{[]string{"sftp_window_order"}, settingsFiles, tools.FilesWindowOrder, tools.FilesWindowOrder, settingsAdvNone},
		{[]string{"sftp_open_mode"}, settingsFiles, tools.FilesOpenMode, tools.FilesOpenMode, settingsAdvNone},
		{[]string{"sftp_directory_tree"}, settingsFiles, tools.FilesDirectoryTree, tools.FilesDirectoryTree, settingsAdvNone},
		{[]string{"default_editor"}, settingsFiles, tools.FilesEditor, tools.FilesEditor, settingsAdvNone},
		{[]string{"custom_editor_path"}, settingsFiles, tools.FilesCustomEditor, chooseAnchor(state.defaultEditor == editorCustom, tools.FilesCustomEditor, tools.FilesEditor), settingsAdvNone},
		{[]string{"sftp_download_directory"}, settingsFiles, tools.FilesDownloadDirectory, tools.FilesDownloadDirectory, settingsAdvNone},
		{[]string{"terminal_receive_quiet"}, settingsFiles, tools.FilesReceiveQuiet, chooseAnchor(state.sftpDownloadDirectory != "", tools.FilesReceiveQuiet, tools.FilesDownloadDirectory), settingsAdvNone},
		{[]string{"sftp_rename_on_click"}, settingsFiles, m.SettingsFileRenameOnClick, m.SettingsFileRenameOnClick, settingsAdvNone},
		{[]string{"sz_overwrite"}, settingsFiles, tools.FilesSZOverwrite, tools.FilesSZOverwrite, settingsAdvNone},
		{[]string{"sftp_parallel"}, settingsFiles, tools.FilesParallel, tools.FilesParallel, settingsAdvNone},
		{[]string{"sftp_path_input"}, settingsFiles, tools.FilesPathStyle, tools.FilesPathStyle, settingsAdvFiles},
		{[]string{"sftp_local_double_click"}, settingsFiles, tools.FilesLocalDoubleClick, tools.FilesLocalDoubleClick, settingsAdvFiles},
		{[]string{"sftp_columns"}, settingsFiles, tools.FilesColumns, tools.FilesColumns, settingsAdvFiles},
		{[]string{"file_preview_mb"}, settingsFiles, tools.FilesPreviewLimit, tools.FilesPreviewLimit, settingsAdvFiles},
		{[]string{"sftp_transfer_auto_open_off"}, settingsFiles, tools.FilesTransferAutoOpen, tools.FilesTransferAutoOpen, settingsAdvFiles},
		{[]string{"sftp_clear_uploads"}, settingsFiles, tools.FilesClearCompleted, tools.FilesClearCompleted, settingsAdvFiles},
		{[]string{"sftp_download_by_host_date"}, settingsFiles, tools.FilesDownloadByHostDate, tools.FilesDownloadByHostDate, settingsAdvFiles},
		{[]string{"sftp_keep_times"}, settingsFiles, tools.FilesKeepTimes, tools.FilesKeepTimes, settingsAdvFiles},

		// MCP (savedState-backed default host policy)
		{[]string{"agent_host_mode"}, settingsMCP, m.AISettings.AgentHosts, m.AISettings.AgentHosts, settingsAdvNone},

		// Security
		{[]string{"session_logs_off"}, settingsSecurity, m.SessionLogs.SettingsCaptureRow, m.SessionLogs.SettingsCaptureRow, settingsAdvNone},

		// Backup & sync
		{[]string{"sync_excluded"}, settingsBackup, tools.SyncScopeGroup, tools.SyncScopeGroup, settingsAdvNone},

		// Keyboard shortcuts
		{[]string{"global_toggle_shortcut"}, settingsShortcuts, m.ShortcutGlobalToggle, chooseAnchor(state.options.SetGlobalToggleShortcut != nil, m.ShortcutGlobalToggle, sec.ShortcutsGlobalGroup), settingsAdvNone},
		{[]string{"desktop_command_ctrl_off"}, settingsShortcuts, m.ShortcutsDesktopCommandCtrl, chooseAnchor(primaryModifier == gfx.ModifierMeta, m.ShortcutsDesktopCommandCtrl, sec.ShortcutsGlobalGroup), settingsAdvNone},
		{[]string{"terminal_shortcut_priority"}, settingsShortcuts, m.ShortcutsTerminalPriority, m.ShortcutsTerminalPriority, settingsAdvNone},

		// About
		{[]string{"update_source"}, settingsAbout, tools.GeneralUpdateSource, tools.GeneralUpdateSource, settingsAdvNone},
		{[]string{"update_check"}, settingsAbout, tools.GeneralUpdateStartup, tools.GeneralUpdateStartup, settingsAdvNone},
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

func syncToolbarSavedFields(saved *savedState) {
	if saved.Toolbars != nil {
		saved.Toolbars.Position = saved.TerminalToolbarPosition
		saved.Toolbars.Size = saved.TerminalToolbarSize
	}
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
			key: spec.keys[0], keys: spec.keys, category: spec.category,
			label: spec.label, anchor: spec.anchor, advanced: spec.advanced,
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
			anchor:   m.Themes.InterfaceBackgroundOpacity,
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
			advanced: settingsAdvLayout,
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
		dst = append(dst, modifiedSettingItem{key: "ai:max_steps", category: settingsAssistant, label: aiMsg.MaxSteps, anchor: aiMsg.MaxSteps, advanced: settingsAdvAssistant})
	}
	if aiCur.maxTargets != 0 && aiCur.maxTargets != aiDef.maxTargets {
		dst = append(dst, modifiedSettingItem{key: "ai:max_targets", category: settingsAssistant, label: aiMsg.TargetLimit, anchor: aiMsg.TargetLimit, advanced: settingsAdvAssistant})
	}
	if aiCur.contextLines != aiDef.contextLines {
		dst = append(dst, modifiedSettingItem{key: "ai:context_lines", category: settingsAssistant, label: aiMsg.ContextLines, anchor: aiMsg.ContextLines, advanced: settingsAdvAssistant})
	}
	if aiCur.maxTextBytes != 0 && (aiCur.maxTextBytes>>20) != (aiDef.maxTextBytes>>20) {
		dst = append(dst, modifiedSettingItem{key: "ai:attachment_text_mib", category: settingsAssistant, label: aiMsg.AttachmentTextLimit, anchor: aiMsg.AttachmentTextLimit, advanced: settingsAdvAssistant})
	}
	if aiCur.redact != aiDef.redact {
		dst = append(dst, modifiedSettingItem{key: "ai:redact", category: settingsAssistant, label: aiMsg.Redact, anchor: aiMsg.Redact, advanced: settingsAdvAssistant})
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

func (state *State) resetShortcutActionToDefault(action shortcutAction) {
	if action <= shortcutNone || action >= shortcutActionCount {
		return
	}
	want := defaultShortcuts().chords.Chord(action)
	if want == (keymap.Chord{}) {
		state.shortcuts.unbind(action)
		return
	}
	if conflict := state.shortcuts.boundAction(want); conflict != shortcutNone && conflict != action {
		state.shortcuts.unbind(conflict)
	}
	state.shortcuts.bind(action, want)
}

func (state *State) resetAIModifiedSetting(key string) bool {
	def := defaultAISettings()
	put := func(dbKey, val string, fallback func()) {
		if !state.aiPut(dbKey, val) {
			state.ai.cfg.notice = ""
			fallback()
			state.aiSettingsChanged()
		}
	}
	switch key {
	case "ai:auto_up_to":
		put("ai.auto_up_to", aiRiskSetting(def.autoUpTo), func() { state.ai.settings.autoUpTo = def.autoUpTo })
	case "ai:send_key":
		put("ai.send_key", def.sendKey.String(), func() { state.ai.settings.sendKey = def.sendKey })
	case "ai:keep_history":
		put("ai.keep_history", "true", func() { state.ai.settings.keepHistory = def.keepHistory })
	case "ai:max_steps":
		state.ai.cfg.stepsEditing = false
		put("ai.max_steps", strconv.Itoa(def.maxSteps), func() { state.ai.settings.maxSteps = def.maxSteps })
		state.ai.cfg.stepsInput.SetSelection(text.Range{Start: 0, End: state.ai.cfg.stepsInput.RuneCount()})
		state.ai.cfg.stepsInput.Insert(strconv.Itoa(def.maxSteps))
	case "ai:max_targets":
		put("ai.max_targets", strconv.Itoa(def.maxTargets), func() { state.ai.settings.maxTargets = def.maxTargets })
	case "ai:context_lines":
		put("ai.context_lines", strconv.Itoa(def.contextLines), func() { state.ai.settings.contextLines = def.contextLines })
	case "ai:attachment_text_mib":
		put("ai.attachment_text_mib", strconv.Itoa(def.maxTextBytes>>20), func() { state.ai.settings.maxTextBytes = def.maxTextBytes })
	case "ai:redact":
		put("ai.redact", "true", func() { state.ai.settings.redact = def.redact })
	case "ai:mcp_enabled":
		put("ai.mcp.enabled", "false", func() { state.ai.settings.mcpEnabled = def.mcpEnabled })
	case "ai:mcp_port":
		state.ai.cfg.mcpPortEditing = false
		put("ai.mcp.port", "0", func() { state.ai.settings.mcpPort = 0 })
		state.ai.cfg.mcpPortInput.SetSelection(text.Range{Start: 0, End: state.ai.cfg.mcpPortInput.RuneCount()})
	case "ai:mcp_mode":
		put("ai.mcp.mode", "observe", func() { state.ai.settings.mcpMode = def.mcpMode })
	case "ai:agent_mode":
		put("ai.agent.mode", "observe", func() { state.ai.settings.agentMode = def.agentMode })
	default:
		return false
	}
	return true
}

func (state *State) applyPostRestoreEffects() {
	state.validateTerminalFont()
	state.validateInterfaceFont()
	if state.options.SetTrayIcon != nil {
		state.options.SetTrayIcon(!state.trayIconOff)
	}
	state.applyMetrics()
	state.applyTabOrientation()
	state.applyTerminalPadding()
	state.applyTerminalGutter()
	state.rebuildTerminalLook()
	state.applyReconnectPolicy()
	state.applySFTPSettings()
	state.invalidateSFTPWindows()
	if state.updateAtStart {
		state.scheduleUpdateCheck(state.update.firstDelay)
	} else {
		state.stopUpdateCheck()
	}
}

func (state *State) resetModifiedItem(item modifiedSettingItem) {
	if state.resetAIModifiedSetting(item.key) {
		state.markSettingsModifiedDirty()
		return
	}
	switch {
	case item.key == "application_theme:opacity":
		state.applicationTheme.Opacity = nil
		state.applicationThemeUI.opacity.Value = 100
		state.refreshApplicationTheme()
		state.markSettingsModifiedDirty()
		state.save()
		return
	case item.key == "application_theme:colors":
		savedOpacity := state.applicationTheme.Opacity
		state.applicationTheme.Colors = nil
		state.applicationTheme.Opacity = savedOpacity
		state.refreshApplicationTheme()
		state.markSettingsModifiedDirty()
		state.save()
		return
	case strings.HasPrefix(item.key, "toolbars:"):
		if idx, err := strconv.Atoi(strings.TrimPrefix(item.key, "toolbars:")); err == nil && idx >= int(toolbarWindow) && idx <= int(toolbarSFTP) {
			group := toolbarGroup(idx)
			state.toolbars.layouts[group] = nil
			state.resetToolbarDockGroup(group)
			state.toolbarDockChanged()
			state.markSettingsModifiedDirty()
			return
		}
	case item.key == "sync:manual":
		state.sync.manual = false
		state.sync.err, state.sync.retries, state.sync.runText = "", 0, ""
		state.markSettingsModifiedDirty()
		state.save()
		state.scheduleSync()
		return
	case item.key == "shortcut:tab_number":
		state.resetShortcutActionToDefault(shortcutTabNumber)
		state.markSettingsModifiedDirty()
		state.save()
		return
	case strings.HasPrefix(item.key, "shortcut:"):
		if idx, err := strconv.ParseUint(strings.TrimPrefix(item.key, "shortcut:"), 10, 8); err == nil {
			state.resetShortcutActionToDefault(shortcutAction(idx))
			state.markSettingsModifiedDirty()
			state.save()
			return
		}
	case item.key == "background":
		state.removeBackground()
		state.markSettingsModifiedDirty()
		return
	}

	keys := item.keys
	if len(keys) == 0 {
		for _, spec := range state.modifiedSavedStateSpecs() {
			if slices.Contains(spec.keys, item.key) {
				keys = spec.keys
				break
			}
		}
		if len(keys) == 0 {
			keys = []string{item.key}
		}
	}
	fieldIndex := savedFieldIndex()
	language, position := state.language, state.terminalToolbarPosition
	saved := state.snapshot()
	pristine := state.normalizedPristine()
	target := reflect.ValueOf(&saved).Elem()
	source := reflect.ValueOf(&pristine).Elem()
	changed := false
	for _, k := range keys {
		if idx, ok := fieldIndex[k]; ok {
			target.Field(idx).Set(source.Field(idx))
			changed = true
		}
	}
	if !changed {
		return
	}
	if state.elevated {
		saved.TerminalOnly = state.terminalOnly
	}
	syncToolbarSavedFields(&saved)
	state.restoreSettings(saved)
	if state.language != language {
		state.applyLanguage()
	}
	if state.terminalToolbarPosition != position {
		state.applyTerminalToolbarPosition()
	}
	state.applyPostRestoreEffects()
	state.markSettingsModifiedDirty()
	state.save()
}

func (state *State) resetSingleModifiedField(key string, category settingsCategory) {
	state.resetModifiedItem(modifiedSettingItem{key: key, category: category})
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
	pristine := state.normalizedPristine()
	target := reflect.ValueOf(&saved).Elem()
	source := reflect.ValueOf(&pristine).Elem()
	hasSaved := false
	resetBackground := false
	var resetToolbarGroups []toolbarGroup

	for _, item := range items {
		switch {
		case state.resetAIModifiedSetting(item.key):
		case item.key == "application_theme:opacity":
			if saved.ApplicationTheme != nil {
				saved.ApplicationTheme.Opacity = nil
			}
			state.applicationTheme.Opacity = nil
			state.applicationThemeUI.opacity.Value = 100
			hasSaved = true
		case item.key == "application_theme:colors":
			if saved.ApplicationTheme != nil {
				saved.ApplicationTheme.Colors = nil
			}
			state.applicationTheme.Colors = nil
			hasSaved = true
		case strings.HasPrefix(item.key, "toolbars:"):
			if idx, err := strconv.Atoi(strings.TrimPrefix(item.key, "toolbars:")); err == nil && idx >= int(toolbarWindow) && idx <= int(toolbarSFTP) {
				resetToolbarGroups = append(resetToolbarGroups, toolbarGroup(idx))
			}
		case item.key == "sync:manual":
			if saved.Sync != nil {
				saved.Sync.Manual = false
			}
			state.sync.manual = false
			state.sync.err, state.sync.retries, state.sync.runText = "", 0, ""
			hasSaved = true
		case item.key == "shortcut:tab_number":
			state.resetShortcutActionToDefault(shortcutTabNumber)
			saved.Shortcuts = state.snapshot().Shortcuts
			hasSaved = true
		case strings.HasPrefix(item.key, "shortcut:"):
			if idx, err := strconv.ParseUint(strings.TrimPrefix(item.key, "shortcut:"), 10, 8); err == nil {
				state.resetShortcutActionToDefault(shortcutAction(idx))
				saved.Shortcuts = state.snapshot().Shortcuts
				hasSaved = true
			}
		case item.key == "background":
			resetBackground = true
		default:
			for _, k := range item.keys {
				if idx, ok := fieldIndex[k]; ok {
					target.Field(idx).Set(source.Field(idx))
					hasSaved = true
				}
			}
		}
	}
	if resetBackground {
		state.removeBackground()
	}
	if hasSaved {
		if state.elevated {
			saved.TerminalOnly = state.terminalOnly
		}
		syncToolbarSavedFields(&saved)
		state.restoreSettings(saved)
		if state.language != language {
			state.applyLanguage()
		}
		if state.terminalToolbarPosition != position {
			state.applyTerminalToolbarPosition()
		}
		state.applyPostRestoreEffects()
		state.save()
	}
	if len(resetToolbarGroups) > 0 {
		for _, group := range resetToolbarGroups {
			state.toolbars.layouts[group] = nil
			state.resetToolbarDockGroup(group)
		}
		state.toolbarDockChanged()
	}
	state.settings.onlyModified = false
	state.markSettingsModifiedDirty()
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
					components.ButtonAction{ID: hitSettingsModifiedReset.At(index), Label: sec.ModifiedReset, Variant: components.ButtonDefault},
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
			page.toggleRow(m.SettingsNumberDuplicateTabs, m.SettingsNumberDuplicateTabsDescription, state.numberDuplicateTabs, hitSettingsNumberDuplicateTabs)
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
			state.markSettingsModifiedDirty()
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
			state.markSettingsModifiedDirty()
			state.save()
		}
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
			if target.category == settingsShortcuts && state.settings.shortcutsOnlyModified {
				state.settings.shortcutsOnlyModified = false
			}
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
			state.resetModifiedItem(target)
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
