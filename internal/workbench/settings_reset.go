package workbench

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
)

// Restore defaults puts one settings page's options back to what a state with
// nothing saved holds (State.pristine). It is the page's options only: the
// records a page also lists (hosts, credentials, highlight and autofill rules,
// proxy profiles, snippets, shortcuts) are the user's data, and the proxy
// settings carry an address and a password, so none of them is touched.

var hitSettingsRestoreDefaults = tree.ID(settingsHits, "restore-defaults")

// settingsDefaults names what a page's Restore defaults resets: the saved
// fields by their keys in savedState, and the few options that share a record
// with something the page keeps (extra).
type settingsDefaults struct {
	fields []string
	extra  func(saved *savedState, pristine *savedState)
}

var (
	generalDefaults = settingsDefaults{
		fields: []string{
			"language", "terminal_only", "hidden_nav", "nav_order", "sftp_rename_on_click",
			"background_output_alerts", "d3d11_low_memory_uploads", "tray_icon_off", "jms_handler_previous", "jms_handler_pending", "jms_handler_pending_handler", "close_action", "keep_windows_on_exit", "relaunch_action",
			"workspace_max_panes", "hide_app_navigation", "rdp_floating_hosts", "rdp_confirm_files", "module_windows", "toast_position",
		},
		extra: func(saved, pristine *savedState) {
			// The tools' layout and docking go back; where the terminal's tools sit
			// is Appearance's choice and stays in the same record.
			layout := savedToolbars{PanelSides: true}
			if pristine.Toolbars != nil {
				layout = *pristine.Toolbars
			}
			if saved.Toolbars != nil {
				layout.Position, layout.Size = saved.Toolbars.Position, saved.Toolbars.Size
			}
			saved.Toolbars = &layout
		},
	}
	appearanceDefaults = settingsDefaults{
		fields: []string{
			"theme", "application_theme", "appearance_follow_terminal", "animations_off", "terminal_transparency", "terminal_blur", "corners", "window_buttons", "icon_color", "logo_size",
			"interface_text_size", "interface_font", "interface_font_main_weight", "interface_font_bold_weight",
			"terminal_toolbar_position", "tab_orientation", "tab_icons_hidden", "horizontal_tab_width", "horizontal_tab_width_mode", "tab_hover_delay_ms",
			"vertical_tabs_auto_hide", "vertical_tabs_grouping",
		},
		extra: func(saved, pristine *savedState) {
			if saved.Toolbars != nil && pristine.Toolbars != nil {
				saved.Toolbars.Position = pristine.Toolbars.Position
			}
		},
	}
	// Terminal resets the sub-page shown; together the four are what the page
	// reset before it had sub-pages.
	terminalDisplayDefaults = settingsDefaults{fields: []string{
		"terminal_scheme", "terminal_scheme_dark", "terminal_scheme_light",
		"terminal_font_size", "terminal_font_size_base", "terminal_font_face", "terminal_font_family",
		"terminal_font_main_weight", "terminal_font_bold_weight", "terminal_font_fallbacks", "terminal_ligatures_off", "terminal_wheel_zoom_off", "terminal_intense",
		"terminal_line_height", "terminal_line_height_percent",
		"terminal_cursor", "terminal_cursor_program", "terminal_cursor_steady", "terminal_cursor_thickness",
		"terminal_cursor_trail", "terminal_cursor_trail_dwell_ms", "terminal_cursor_trail_threshold", "terminal_cursor_trail_fast_ms", "terminal_cursor_trail_slow_ms",
		"terminal_padding", "terminal_gutter", "terminal_gutter_millis", "terminal_scrollback", "terminal_scrollback_unlimited", "terminal_scrollbar_size", "terminal_word_wrap_off", "linux_ssh_bottom_rows",
		"terminal_sixel_compat_mode",
		"terminal_command_blocks",
	}}
	terminalInputDefaults = settingsDefaults{fields: []string{
		"terminalOption", "terminal_ctrl_v_paste_off",
		"terminal_input_click_off", "terminal_right_click_paste", "terminal_middle_click_paste_off", "terminal_link_detection_off", "terminal_link_plain_click", "terminal_copy_on_select", "terminal_word_separators",
		"terminal_clipboard", "terminal_paste_confirm_off", "terminal_paste_line_delay_ms", "terminal_paste_image",
	}}
	terminalBehaviorDefaults = settingsDefaults{fields: []string{
		"tab_title_mode", "terminal_tab_title", "tab_double_click", "tab_numbers", "number_duplicate_tabs",
		"terminal_bell_off", "terminal_notifications", "terminal_show_latency",
		"terminal_close_confirm", "close_window_confirm", "copy_credential_confirm",
		"local_shell", "local_start", "container_shell_mode", "container_shell_command",
		// The record every device shipped before the container shell replaced it:
		// Restore clears it so a migrated bash keeps nothing behind, and no row
		// names it, because the page shows the mode and the command it saved.
		"container_prefer_bash",
		"output_save_time", "output_log_timestamp", "auto_output_log", "terminal_find",
	}}
	terminalAssistDefaults = settingsDefaults{fields: []string{
		"command_history", "command_suggest_off", "command_inline_suggest_off", "command_accept_hint_off", "command_completion_mode", "command_tab_cycle",
		"terminal_password_hint",
	}}
	connectionDefaults = settingsDefaults{fields: []string{
		"connection_timeout_seconds", "default_ssh_port", "default_ssh_username", "default_ssh_prompt_username", "connection_keepalive_seconds", "connection_keepalive_off",
		"default_ssh_forward_x11", "default_ssh_agent_forward", "default_ssh_share_tabs", "default_ssh_no_history", "default_ssh_auto_record",
		"default_ssh_idle_seconds",
		"ssh_save_password_by_default", "ssh_accept_new_host_keys",
		"connection_reconnect", "close_on_end", "restore_connect", "share_connections", "startup_local", "startup_shell",
		"startup_hosts", "startup_disabled", "startup_reuse", "ssh_agent", "ssh_agent_path", "network_proxy",
		"ssh_browser", "connection_debug_log", "monitor_panel_auto_open",
		"x11_server", "x11_remote_access", "x11_display", "x11_allowed_hosts",
	}}
	filesDefaults = settingsDefaults{fields: []string{
		"sftp_parallel", "sftp_keep_times", "sftp_compress_folders", "sftp_follow", "sftp_terminal_follow", "sftp_path_input",
		"sftp_panel_auto_open", "sftp_clear_uploads", "sftp_transfer_auto_open_off", "sftp_pinned_tab", "sftp_directory_tree",
		"sftp_default_sort", "sftp_local_double_click",
		"sftp_window_order", "sftp_open_mode", "file_preview_mb", "sftp_columns", "sftp_download_directory",
		"terminal_receive_quiet", "sz_overwrite", "sftp_drop_rz_off", "sftp_download_by_host_date",
		"default_editor", "custom_editor_path",
	}}
)

// settingsDefaultsFor is what a category's Restore defaults resets, on the
// sub-page shown for a category that has them; the other categories have no
// such button.
func settingsDefaultsFor(category settingsCategory, tab settingsTab) (*settingsDefaults, bool) {
	switch category {
	case settingsGeneral:
		return &generalDefaults, true
	case settingsAppearance:
		return &appearanceDefaults, true
	case settingsTerminal:
		switch tab {
		case settingsTabTerminalInput:
			return &terminalInputDefaults, true
		case settingsTabTerminalBehavior:
			return &terminalBehaviorDefaults, true
		case settingsTabTerminalAssist:
			return &terminalAssistDefaults, true
		}
		return &terminalDisplayDefaults, true
	case settingsConnection:
		return &connectionDefaults, true
	case settingsFiles:
		return &filesDefaults, true
	}
	return nil, false
}

// savedFieldIndex maps a savedState field's key to its place in the struct.
var savedFieldIndex = sync.OnceValue(func() map[string]int {
	kind := reflect.TypeFor[savedState]()
	index := make(map[string]int, kind.NumField())
	for field := range kind.NumField() {
		name, _, _ := strings.Cut(kind.Field(field).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			index[name] = field
		}
	}
	return index
})

// apply puts the category's options in saved back to those of pristine.
func (defaults *settingsDefaults) apply(saved, pristine *savedState) {
	index := savedFieldIndex()
	target, source := reflect.ValueOf(saved).Elem(), reflect.ValueOf(pristine).Elem()
	for _, name := range defaults.fields {
		if field, ok := index[name]; ok {
			target.Field(field).Set(source.Field(field))
		}
	}
	if defaults.extra != nil {
		defaults.extra(saved, pristine)
	}
}

// confirmRestoreSettingsDefaults asks before the shown page's options are
// replaced: they are many, and a choice made over a long time is not coming back.
func (state *State) confirmRestoreSettingsDefaults() {
	category, tab := state.settingsCategory, state.settingsSubTab()
	if _, ok := settingsDefaultsFor(category, tab); !ok {
		return
	}
	m := state.messages
	// A page of sub-pages resets the one shown, and says which.
	body := m.SettingsRestoreDefaultsBody
	if tab != settingsTabNone {
		body = fmt.Sprintf(m.SettingsRestoreDefaultsTabBody, state.settingsTabLabel(tab))
	}
	state.openForm(formDialog{
		title: m.SettingsRestoreDefaultsTitle, description: body, submit: m.SettingsRestoreDefaults,
		run: func(state *State, _ *formDialog) string {
			state.restoreSettingsDefaults(category, tab)
			return ""
		},
	})
}

// restoreSettingsDefaults replaces the category's options with the defaults and
// applies them as a settings reload would, then saves. Everything else in the
// state goes through unchanged.
func (state *State) restoreSettingsDefaults(category settingsCategory, tab settingsTab) {
	defaults, ok := settingsDefaultsFor(category, tab)
	if !ok {
		return
	}
	language, position := state.language, state.terminalToolbarPosition
	saved := state.snapshot()
	defaults.apply(&saved, &state.pristine)
	if state.elevated {
		saved.TerminalOnly = state.terminalOnly // an elevated window is only ever a terminal
	}
	state.restoreSettings(saved)
	// The marks and the page's Restore count follow what was just put back,
	// before the save reads it again.
	state.refreshChangedSettings(saved)
	state.validateTerminalFont()
	state.validateInterfaceFont()
	// The page's own choices apply what they wrote to what is already open; so
	// does the page's restore.
	if state.language != language {
		state.applyLanguage()
	}
	if state.terminalToolbarPosition != position {
		state.applyTerminalToolbarPosition()
	}
	switch category {
	case settingsGeneral:
		state.jmsHandlerFeedback = jmsHandlerFeedback{}
		state.jmsHandlerPendingPrevious = ""
		state.jmsHandlerQueried = false
		if state.options.SetTrayIcon != nil {
			state.options.SetTrayIcon(!state.trayIconOff)
		}
	case settingsTerminal:
		state.applyTerminalPadding()
		state.applyTerminalGutter()
		state.applyTerminalScrollback()
		if tab == settingsTabTerminalBehavior {
			// The number keys are a shortcut, kept with the others; the row that
			// chooses them is on this page, so its reset brings their default
			// back too, unless another action now holds that chord.
			state.setTabNumberModifier(hitSettingsTabNumbersPrimary)
		}
	case settingsConnection:
		state.applyReconnectPolicy()
	case settingsFiles:
		state.applySFTPSettings()
		state.chrome.geometry.valid = false
		state.leaveHiddenPinnedSFTPTab()
		state.invalidateSFTPWindows()
	}
	state.save()
}
