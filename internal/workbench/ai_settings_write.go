package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/snippetimport"
)

// settingWireValue converts named enums and typed collections to the JSON shapes sent to the model.
func settingWireValue(v any) any {
	data, _ := json.Marshal(v)
	var result any
	_ = json.Unmarshal(data, &result)
	return result
}

// sameSettingValue compares the live value with a decoded tool argument, independent of object key order.
func sameSettingValue(current, value any) bool {
	return reflect.DeepEqual(settingWireValue(current), value)
}

// preferenceUnavailable reports settings that cannot currently be changed in this window.
func preferenceUnavailable(s *State, row aiPreference) string {
	switch row.id {
	case "d3d11_low_memory_uploads":
		if !s.options.D3D11Renderer {
			return "requires the Direct3D 11 renderer"
		}
	case "terminal_only":
		if s.elevated {
			return "unavailable in an elevated window"
		}
	case "interface_font":
		if !s.uiFont.supported {
			return "interface fonts cannot be changed on this platform"
		}
	case "borderless_mode":
		if !s.canSetBorderless() {
			return "requires a non-elevated desktop window"
		}
	case "window_buttons":
		if !s.options.WindowControls {
			return "window controls are managed by the platform"
		}
	case "interface_background_opacity":
		if s.appearanceMode != appearanceCustom {
			return "select a custom theme first"
		}
	case "terminal_transparency", "terminal_blur":
		if !s.canSetTerminalTransparency() || row.id == "terminal_blur" && !s.options.WindowBlur {
			return "window transparency or blur is unavailable on this platform"
		}
	case "background_enabled", "background_global", "background_hide_application", "background_visibility", "background_blur",
		"auto_output_log", "auto_log_retention_days":
		if browserPlatform() {
			return "unavailable in the browser"
		}
		if (row.id == "background_visibility" || row.id == "background_blur") && !s.bg.set {
			return "choose a background image first"
		}
	case "terminal_receive_quiet":
		if !s.terminalReceiveQuiet && s.sftpDownloadDirectory == "" {
			return "choose a download directory first"
		}
	case "sync_auto":
		if !s.sync.configured() {
			return "configure synchronization first"
		}
	}
	return ""
}

// checkedPreference resolves only public IDs and rejects stale proposals before and after approval.
func checkedPreference(s *State, a tools.SettingsArgs) (aiPreference, error) {
	live := s.ai.settings
	if strings.HasPrefix(a.ID, "ai_") || strings.HasPrefix(a.ID, "mcp_") || a.ID == "agent_mode" {
		var err error
		if live, err = preferenceAIValues(s); err != nil {
			return aiPreference{}, fmt.Errorf("AI settings unavailable")
		}
	}
	for _, row := range publicPreferences(s, &s.pristine, false, live) {
		if row.id != a.ID {
			continue
		}
		if reason := preferenceUnavailable(s, row); reason != "" {
			return aiPreference{}, fmt.Errorf("setting unavailable: %s", reason)
		}
		if !sameSettingValue(row.current, a.Expected) {
			return aiPreference{}, fmt.Errorf("value_conflict: search again")
		}
		return row, nil
	}
	return aiPreference{}, fmt.Errorf("unsupported setting")
}

// preferenceSummary displays the exact change with native labels and relevant consequences.
func preferenceSummary(s *State, row aiPreference, target any) string {
	label := func(v any) string {
		if on, ok := v.(bool); ok {
			if row.id == "animations_off" {
				on = !on // The approval shows the visible animation toggle.
			}
			if on {
				return s.messages.AIPanel.SettingsOn
			}
			return s.messages.AIPanel.SettingsOff
		}
		if labels, ok := row.choices.(map[string]string); ok {
			return labels[fmt.Sprint(v)]
		}
		if options, ok := row.choices.([]aiPreferenceChoice); ok {
			for _, option := range options {
				if v == option.value {
					return option.label
				}
			}
		}
		if row.id == "interface_font" && v == "default" {
			return s.messages.SettingsInterfaceFontDefault
		}
		if row.id == "terminal_font_family" {
			switch v {
			case "system":
				return s.messages.SettingsTerminalFontSystem
			case "classic":
				return s.messages.SettingsTerminalFontClassic
			}
		}
		if str, ok := v.(string); ok && row.id != "terminal_word_separators" {
			return str
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	change := fmt.Sprintf(s.messages.AIPanel.SettingsChangeFmt, label(row.current), label(target))
	a := s.messages.AISettings
	var note string
	switch row.id {
	case "ai_auto_run":
		note = a.AutoRunDesc
	case "ai_redact", "ai_history", "command_history", "auto_output_log", "session_logs", "connection_debug_log", "default_ssh_auto_record", "default_ssh_no_history":
		note = s.messages.AIPanel.SettingsPrivacy
	case "mcp_enabled":
		note = a.MCPEnableDesc
	case "mcp_mode":
		if target == aiChoiceKey(gate.ModeAllowAll) {
			note = a.MCPAllowAllWarning
		} else {
			note = s.messages.AIPanel.SettingsAccess
		}
	case "agent_mode":
		if target == aiChoiceKey(gate.ModeAllowAll) {
			note = a.AgentAllowAllWarning
		} else {
			note = s.messages.AIPanel.SettingsAccess
		}
	case "agent_host_mode":
		note = s.messages.AIPanel.SettingsHosts
	case "x11_remote_access", "default_ssh_forward_x11", "default_ssh_agent_forward", "terminal_clipboard", "terminal_paste_confirm", "copy_credential_confirm", "ssh_config_sync", "ssh_agent", "mcp_port":
		note = s.messages.AIPanel.SettingsAccess
	case "auto_log_retention_days", "sz_overwrite", "terminal_scrollback":
		note = s.messages.AIPanel.SettingsLoss
	default:
		if strings.HasPrefix(row.id, "sync_") {
			note = s.messages.AIPanel.SettingsSync
		}
	}
	if note != "" {
		change += "\n" + note
	}
	return "[" + strings.Join(preferencePath(s, row), "] → [") + "]\n" + change
}

// preparePreference checks the catalog type and choices without running the edit.
// Only the closure rebuilt after approval may touch the application or its stores.
func preparePreference(s *State, row aiPreference, value any, ctx context.Context) (func() bool, error) {
	invalid := fmt.Errorf("invalid value for %s: use the type and choices from settings_search", row.id)
	if value == nil || reflect.TypeOf(settingWireValue(row.current)) != reflect.TypeOf(value) {
		return nil, invalid
	}
	str, _ := value.(string)
	if strings.ContainsFunc(str, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	}) {
		return nil, invalid
	}
	n, _ := value.(float64)
	num := int(n)
	if float64(num) != n {
		return nil, invalid
	}
	on, _ := value.(bool)
	idx := 0
	switch choices := row.choices.(type) {
	case []aiPreferenceChoice:
		idx = slices.IndexFunc(choices, func(choice aiPreferenceChoice) bool { return choice.value == str })
		if idx < 0 {
			return nil, invalid
		}
	case []string:
		idx = slices.Index(choices, str)
		if idx < 0 {
			return nil, invalid
		}
	case []int:
		if !slices.Contains(choices, num) {
			return nil, invalid
		}
	case map[string]string:
		if _, ok := choices[str]; !ok {
			return nil, invalid
		}
	}
	if row.setBool != nil {
		return func() bool {
			before := row.current.(bool)
			row.setBool(on)
			if !s.saveResult() {
				row.setBool(before)
				return false
			}
			if row.id == "update_auto_download" && on {
				s.currentUpdateRun().autoTried = ""
				s.maybeAutoDownloadUpdate()
			}
			return true
		}, nil
	}
	// These settings have their own stores or native save/rollback paths.
	put := func(key, val string) (func() bool, error) {
		return func() bool {
			return s.aiPut(key, val)
		}, nil
	}
	switch row.id {
	case "ai_auto_run":
		return put("ai.auto_up_to", aiRiskSetting(aiRiskChoices[idx]))
	case "ai_redact":
		return put("ai.redact", onOff(on))
	case "ai_history":
		return put("ai.history", onOff(on))
	case "ai_context_lines":
		return put("ai.context_lines", strconv.Itoa(num))
	case "ai_attachment_text_mib":
		return put("ai.attachment_text_mib", strconv.Itoa(num))
	case "ai_send_key":
		return put("ai.send_key", settingsAISendKeyChoices[idx].String())
	case "ai_max_steps":
		if num != aiClampSteps(num) {
			return nil, invalid
		}
		return put("ai.max_steps", strconv.Itoa(num))
	case "ai_target_limit":
		if num < aiTargetsMin || num > aiTargetsMax {
			return nil, invalid
		}
		return put("ai.max_targets", strconv.Itoa(num))
	case "mcp_enabled":
		return func() bool { return s.setMCPEnabled(on) }, nil
	case "mcp_approval_notify":
		return put(mcpQuietApprovalSetting, onOff(on))
	case "mcp_port":
		if num == 0 {
			return put("ai.mcp.fixed_port", "")
		}
		if _, err := parseMCPFixedPort(strconv.Itoa(num)); err != nil {
			return nil, invalid
		}
		return put("ai.mcp.fixed_port", strconv.Itoa(num))
	case "mcp_mode", "agent_mode":
		key, modes := mcpModeKey(), aiMCPModeChoices[:]
		if row.id == "agent_mode" {
			key, modes = agentModeSetting, aiAgentModeChoices[:]
		}
		mode := modes[idx]
		switch mode {
		case gate.ModeObserve:
			return put(key, AgentModeReadOnly)
		case gate.ModeAsk:
			return put(key, AgentModeCommands)
		case gate.ModeAllowAll:
			return put(key, AgentModeAllowAll)
		}
		return nil, invalid
	case "agent_host_mode":
		return func() bool {
			mode := agentHostModeChoices[idx]
			s.applyAgentHostMode(mode)
			return s.effectiveAgentHostMode() == mode
		}, nil
	case "start_at_login":
		return func() bool {
			if s.options.StartAtLogin.Set(on) != nil {
				return false
			}
			s.loginOn = on
			return true
		}, nil
	case "jms_handler":
		return s.toggleJMSHandler, nil
	case "ssh_config_sync":
		return func() bool {
			s.clickSSHSync(hitSettingsSSHSyncToggle)
			return s.syncLeader().sshSync.file.Enabled == on
		}, nil
	case "command_history":
		return s.toggleHistory, nil
	case "sftp_follow":
		return func() bool { return s.toggleSFTPFollow(nil) }, nil
	case "auto_output_log":
		if on && s.autoLog.Directory == "" && s.options.OpenDirectory == nil {
			return nil, fmt.Errorf("choose an output log folder first")
		}
		return func() bool { return changeAutoLogContext(s, true, ctx) }, nil
	case "connection_debug_log":
		return func() bool {
			// Connections read the atomic switch even while the window is saving.
			s.pendingSSHDebugLog = &on
			ok := s.saveResult()
			s.pendingSSHDebugLog = nil
			if ok {
				s.setSSHDebugLog(on)
			}
			return ok
		}, nil
	case "x11_remote_access", "x11_display":
		if row.id == "x11_display" && !validX11Display(num) {
			return nil, invalid
		}
		return func() bool {
			mode, display := s.x11RemoteMode, s.x11Display
			if row.id == "x11_display" {
				s.x11Display = num
			} else {
				s.x11RemoteMode = settingsX11RemoteAccessChoices[idx]
			}
			if !s.saveResult() {
				s.x11RemoteMode, s.x11Display = mode, display
				return false
			}
			s.applyX11RemoteAccess()
			return true
		}, nil
	case "update_source":
		return func() bool {
			before := s.update.source
			s.update.source = settingsUpdateSourceChoices[idx]
			if !s.saveResult() {
				s.update.source = before
				return false
			}
			s.refreshUpdateSource()
			return true
		}, nil
	case "background_enabled":
		if on && !s.bg.set && s.options.OpenFiles != nil {
			return func() bool { return chooseBackgroundContext(s, ctx) }, nil
		}
	case "default_editor":
		if str == string(editorCustom) && s.customEditorPath == "" && s.options.OpenFiles != nil {
			return func() bool { return chooseCustomEditorContext(s, ctx) }, nil
		}
	case "terminal_scrollback":
		if normalizeTerminalScrollback(num) != num {
			return nil, invalid
		}
		return func() bool {
			before := s.terminalScrollback
			s.terminalScrollback = num
			if !s.saveResult() {
				s.terminalScrollback = before
				return false
			}
			s.applyTerminalScrollback()
			return true
		}, nil
	case "auto_log_retention_days":
		return func() bool {
			before := s.autoLog
			cfg := before
			cfg.Days = num
			s.autoLog = cfg
			if !s.saveResult() {
				s.autoLog = before
				return false
			}
			s.autoLog = before
			s.applyAutoLog(cfg)
			return true
		}, nil
	case "session_logs":
		return func() bool {
			before := s.sessionLogsOff
			s.sessionLogsOff = !on
			if !s.saveResult() {
				s.sessionLogsOff = before
				return false
			}
			s.sessionLogsOff = before
			s.setSessionLogsOff(!on)
			return true
		}, nil
	case "ssh_agent":
		kind := settingsAgentKindChoices[idx]
		if kind == agentKindCustom {
			return nil, fmt.Errorf("select the custom agent path in Settings")
		}
		return func() bool {
			before := s.sshAgent
			s.setSSHAgent(agentChoice{kind: kind})
			if !s.saveResult() {
				s.sshAgent = before
				return false
			}
			return true
		}, nil
	case "terminal_paste_confirm":
		return func() bool {
			before := s.pasteConfirmOff
			s.pasteConfirmOff = !on
			if !s.saveResult() {
				s.pasteConfirmOff = before
				return false
			}
			if !on {
				s.cancelAllPasteQueues()
			}
			return true
		}, nil
	case "sync_auto":
		if !s.sync.configured() {
			return nil, fmt.Errorf("configure sync first")
		}
		return func() bool {
			before := s.sync.manual
			s.sync.manual = !on
			if !s.saveResult() {
				s.sync.manual = before
				return false
			}
			s.sync.err, s.sync.retries, s.sync.runText = "", 0, ""
			if on {
				s.scheduleSync()
			} else {
				s.stopSyncTimer()
			}
			return true
		}, nil
	}
	if strings.HasPrefix(row.id, "sync_scope_") {
		for _, key := range syncCategories {
			if row.id == "sync_scope_"+strings.ReplaceAll(string(key), "-", "_") {
				return func() bool { return s.toggleSyncCategory(key) }, nil
			}
		}
		return nil, invalid
	}
	change, err := preferenceMutation(s, row, value, idx)
	if err != nil {
		return nil, err
	}
	return func() bool {
		if !change() {
			return false
		}
		if !s.saveResult() {
			return false
		}
		return true
	}, nil
}

// preferenceMutation binds a validated public setting to its native window state and live effects.
func preferenceMutation(s *State, row aiPreference, value any, idx int) (func() bool, error) {
	invalid := fmt.Errorf("invalid value or unmet prerequisite for %s", row.id)
	str, _ := value.(string)
	on, _ := value.(bool)
	n, _ := value.(float64)
	num := int(n)
	var change func()
	switch row.id {
	case "language":
		change = func() { s.chooseLanguage(settingsLanguageChoices[idx]) }
	case "terminal_only":
		change = func() {
			s.setTerminalOnly(settingsInterfaceChoices[idx])
			if settingsInterfaceChoices[idx] {
				s.openTerminalOnlyHome()
			}
		}
	case "tray_icon":
		change = func() {
			s.trayIconOff = !on
			if s.options.SetTrayIcon != nil {
				s.options.SetTrayIcon(on)
			}
		}
	case "close_action":
		change = func() { s.closeAction = settingsCloseChoices[idx] }
	case "keep_windows_on_exit":
		change = func() { s.keepWindows = settingsKeepWindowsChoices[idx] }
	case "relaunch_action":
		change = func() { s.relaunchAction = settingsRelaunchChoices[idx] }
	case "background_output_alerts":
		change = func() { s.backgroundOutputAlerts = on; s.clearOutputAlerts() }
	case "toast_position":
		change = func() { s.toastPlacement = settingsToastPlacementChoices[idx] }
	case "workspace_max_panes":
		if normalizeWorkspacePanes(num) != num {
			return nil, invalid
		}
		change = func() { s.setWorkspaceMaxPanes(num) }
	case "exact_search":
		change = func() {
			s.exactSearch = settingsSearchModeChoices[idx]
			s.applySearchMode()
		}
	case "hide_app_navigation":
		change = func() {
			s.appNavigation = appNavigationState{hide: on}
			s.enableNavigationForHiddenSidebar()
			s.refitToolbarDock()
		}
	case "rdp_floating_hosts":
		change = func() {
			s.rdpFloatingHosts = on
			s.chrome.geometry.valid = false
			s.dockDragPanel = 0
			s.fitTerminals()
			s.fitSFTP(s.viewport)
		}
	case "theme":
		change = func() { s.chooseAppearanceMode(settingsAppearanceChoices[idx]) }
	case "appearance_follow_terminal":
		change = func() { s.appearanceFollowTerminal = on; s.rebuildTerminalLook(); s.invalidateRemoteToolsWindows() }
	case "animations_off":
		change = func() { s.setAnimationsOff(on) }
	case "corners":
		change = func() { s.cornerStyle = settingsCornerChoices[idx]; s.applyMetrics() }
	case "icon_color":
		change = func() { s.setIconColor(iconColorFromString(str)) }
	case "interface_text_size":
		if int(normalizeInterfaceTextSize(num)) != num {
			return nil, invalid
		}
		change = func() { s.setInterfaceTextSize(interfaceTextSize(num)) }
	case "interface_font":
		if str == "default" {
			str = ""
		} else if str == "" || strings.TrimSpace(str) != str || s.options.FontFamilies == nil || !slices.Contains(s.options.FontFamilies(), str) {
			return nil, invalid
		}
		change = func() { s.setInterfaceFont(str, s.uiFont.main, s.uiFont.bold) }
	case "interface_background_opacity":
		if s.appearanceMode != appearanceCustom || num < 0 || num > 100 {
			return nil, fmt.Errorf("requires a custom theme and 0-100 opacity")
		}
		change = func() {
			s.applicationThemeUI.opacity.Value = float32(num)
			s.applicationTheme.Opacity = &num
			if num == 100 {
				s.applicationTheme.Opacity = nil
			}
		}
	case "borderless_mode":
		change = func() { s.setBorderless(on) }
	case "window_buttons":
		change = func() { s.windowButtons = settingsWindowButtonChoices[idx] }
	case "terminal_transparency":
		if num < 0 || num > 100 {
			return nil, invalid
		}
		change = func() { s.terminalTransparency.Value = float32(num) }
	case "terminal_blur":
		if num < 0 || num > app.BlurRadiusMax {
			return nil, invalid
		}
		change = func() { s.terminalBlur.Value = float32(num) }
	case "tab_orientation":
		change = func() { s.setTabOrientation(settingsTabOrientationChoices[idx]) }
	case "tab_icons":
		change = func() { s.tabIconsHidden = !on; s.chrome.geometry.valid = false; s.fileWindows.invalidate() }
	case "tab_hover_delay_ms":
		change = func() { s.tabHoverDelayMS = num; s.tabHover = windowTabHover{} }
	case "horizontal_tab_width_mode":
		change = func() {
			s.horizontalTabWidthMode = settingsHorizontalTabWidthModeChoices[idx]
			s.applyHorizontalTabWidthMode()
		}
	case "horizontal_tab_width":
		if normalizeHorizontalTabWidth(num) != num {
			return nil, invalid
		}
		change = func() { s.setHorizontalTabWidth(num) }
	case "vertical_tabs_auto_hide":
		change = func() { s.setVerticalTabsAutoHide(on) }
	case "vertical_tabs_grouping":
		change = func() { s.setVerticalTabsGrouping(on) }
	case "terminal_toolbar_position":
		change = func() { s.setTerminalToolbarPosition(settingsToolbarPositionChoices[idx]) }
	case "terminal_font_size":
		if int(normalizeTerminalFontSize(float32(num))) != num {
			return nil, fmt.Errorf("font size must be %g-%g", terminalFontSizeMin, terminalFontSizeMax)
		}
		change = func() { s.setTerminalFontSizeSetting(float32(num)) }
	case "terminal_command_blocks":
		change = func() { s.applyTerminalCommandBlocks(on) }
	case "terminal_intense":
		change = func() { s.terminalIntense = settingsIntenseChoices[idx]; s.rebuildTerminalLook() }
	case "terminal_line_height_percent":
		if num < terminalLineHeightMin || num > terminalLineHeightMax || num%terminalLineHeightStep != 0 {
			return nil, invalid
		}
		change = func() { s.terminalLineHeight.Value = float32(num) }
	case "terminal_cursor":
		change = func() { s.terminalCursorStyle = settingsCursorStyleChoices[idx]; s.applyTerminalCursorStyle() }
	case "terminal_cursor_thickness":
		change = func() { s.terminalCursorThickness = settingsCursorThicknessChoices[idx] }
	case "terminal_cursor_trail":
		change = func() { s.setTerminalCursorTrail(settingsCursorTrailChoices[idx]) }
	case "terminal_cursor_trail_dwell_ms":
		if num < cursorTrailDwellMinMS || num > cursorTrailDwellMaxMS {
			return nil, invalid
		}
		change = func() { s.terminalCursorTrailDwell.Value = float32(num) }
	case "terminal_cursor_trail_threshold":
		if num < cursorTrailThresholdMin || num > cursorTrailThresholdMax {
			return nil, invalid
		}
		change = func() { s.terminalCursorTrailThreshold.Value = float32(num) }
	case "terminal_cursor_trail_fast_ms":
		if num < cursorTrailFastMinMS || num > cursorTrailFastMaxMS || num%cursorTrailDecayStepMS != 0 {
			return nil, invalid
		}
		change = func() {
			s.terminalCursorTrailFast.Value = float32(num)
			if int(s.terminalCursorTrailSlow.Value) < num {
				s.terminalCursorTrailSlow.Value = float32(num)
			}
		}
	case "terminal_cursor_trail_slow_ms":
		if num < cursorTrailSlowMinMS || num > cursorTrailSlowMaxMS || num%cursorTrailDecayStepMS != 0 {
			return nil, invalid
		}
		change = func() {
			fast := normalizeCursorTrailFastMS(int(s.terminalCursorTrailFast.Value))
			s.terminalCursorTrailSlow.Value = float32(max(num, fast))
		}
	case "terminal_cursor_override":
		change = func() { s.terminalCursorProgram = !on; s.applyTerminalCursorStyle() }
	case "terminal_padding":
		change = func() { s.terminalPad = settingsPaddingChoices[idx]; s.applyTerminalPadding() }
	case "terminal_gutter":
		change = func() { s.setTerminalGutter(settingsGutterChoices[idx]) }
	case "terminal_gutter_date":
		change = func() { s.setTerminalGutterDate(on) }
	case "terminal_gutter_millis":
		change = func() { s.setTerminalGutterMillis(on) }
	case "terminal_scrollbar_size":
		change = func() { s.terminalScrollbarSize = settingsScrollbarSizeChoices[idx] }
	case "terminal_word_wrap":
		change = func() { s.setTerminalWordWrap(!on) }
	case "linux_ssh_bottom_rows":
		change = func() { s.terminalBottomRows = num; s.applyTerminalPadding() }
	case "terminal_alternate_scrollback":
		change = func() { s.terminalAlternateScrollback = on; s.applyTerminalScrollback() }
	case "terminal_keep_margins":
		change = func() { s.terminalKeepMargins = on; s.applyTerminalPadding() }
	case "background_enabled":
		if !s.bg.set {
			return nil, fmt.Errorf("choose a background image first")
		}
		change = func() { s.bg.disabled = !on }
	case "background_visibility":
		if !s.bg.set || num < 0 || num > 100 {
			return nil, invalid
		}
		change = func() { s.bg.visibility.Value = float32(num) }
	case "background_blur":
		if !s.bg.set || num < 0 || num > 40 {
			return nil, invalid
		}
		change = func() {
			s.bg.blur.Value = float32(num)
			if s.bg.pix != nil {
				s.reblurBackground(s.bg.serial)
			}
		}
	case "terminal_ctrl_c_mode":
		change = func() { s.terminalCtrlCMode = terminalCtrlCChoices[idx]; s.cancelCtrlCArm() }
	case "terminal_option":
		change = func() { s.terminalOption = settingsOptionChoices[idx] }
	case "terminal_link_detect":
		change = func() { s.setTerminalLinkDetection(on) }
	case "terminal_word_separators":
		change = func() { s.terminalWordSeparators = str; s.terminalWordEditor = *text.NewEditor(str) }
	case "terminal_clipboard":
		change = func() { s.terminalClipboard = settingsClipboardChoices[idx] }
	case "terminal_paste_line_delay_ms":
		if num < 1 || num > maxPasteLineDelayMS {
			return nil, invalid
		}
		change = func() { s.pasteLineDelayMS = num }
	case "terminal_paste_image":
		change = func() { s.setPasteImage(on) }
	case "tab_title_mode":
		change = func() { s.tabTitleMode = settingsTabTitleChoices[idx] }
	case "tab_numbers":
		change = func() { s.setTabNumbers(on) }
	case "tab_number_keys":
		return func() bool { return s.setTabNumberModifier(tabNumberChoices[idx].id()) }, nil
	case "terminal_notifications":
		change = func() { s.setNotifications(on) }
	case "terminal_show_latency":
		change = func() { s.terminalShowLatency = on; s.syncLatencyToolbarEntry() }
	case "local_start":
		change = func() { s.localStart = settingsLocalStartChoices[idx] }
	case "container_shell_mode":
		change = func() { s.containerShellMode = settingsContainerShellChoices[idx] }
	case "output_log_timestamp":
		change = func() { s.outputLogTimestamp = settingsOutputLogTimeChoices[idx] }
	case "command_completion_mode":
		change = func() { s.setCompletionMode(settingsCompletionChoices[idx]) }
	case "command_accept_hint":
		change = func() {
			s.history.acceptHintOff = !on
			if !on {
				s.ghostMenu.open = false
			}
		}
	case "highlight_enabled":
		change = func() { s.setHighlighting(on) }
	case "terminal_password_hint":
		change = func() { s.setPasswordHint(on) }
	case "default_ssh_port":
		if !validSSHPort(num) {
			return nil, invalid
		}
		change = func() { s.defaultSSHPort = num }
	case "connection_timeout_seconds":
		if !validConnectionTimeoutSeconds(num) {
			return nil, invalid
		}
		change = func() { s.connectionTimeout = time.Duration(num) * time.Second }
	case "connection_keepalive_seconds":
		change = func() { s.connectionKeepAlive = time.Duration(num) * time.Second }
	case "connection_reconnect":
		change = func() { s.connectionReconnect = settingsReconnectChoices[idx]; s.applyReconnectPolicy() }
	case "share_connections":
		change = func() {
			if on {
				s.setShareConnections(shareConnectionsOn)
			} else {
				s.setShareConnections(shareConnectionsOff)
			}
		}
	case "close_on_end":
		change = func() { s.closeOnEnd = settingsCloseOnEndChoices[idx] }
	case "restore_connect":
		change = func() { s.restoreConnect = settingsRestoreChoices[idx] }
	case "network_proxy":
		change = func() { s.networkProxy = settingsNetworkProxyChoices[idx] }
	case "x11_server":
		change = func() { s.x11Server = settingsX11ServerChoices[idx] }
	case "default_ssh_idle_seconds":
		change = func() { s.sshHostDefaults.idleKeepAlive = sshDefaultIdleKeepAlive(num) }
	case "sftp_directory_tree":
		change = func() {
			s.sftpDirectoryTree = on
			if w := s.sftpWorkspace; w != nil && !w.closed {
				w.setDirectoryTreeDefault(on)
			}
		}
	case "sftp_pinned_tab":
		change = func() {
			s.sftpPinnedTab = on
			s.sftpPinnedTabDismissed = false
			if !on {
				s.sftpPinnedTabRevealed = false
			}
			s.chrome.geometry.valid = false
			s.leaveHiddenPinnedSFTPTab()
		}
	case "sftp_columns":
		columns := restoreSFTPColumnPreferences(str)
		// A customized layout is persisted with the "custom," marker; callers
		// may pass the canonical layout with or without it.
		if strings.TrimPrefix(columns.String(), sftpColumnCustomizedPrefix) !=
			strings.TrimPrefix(str, sftpColumnCustomizedPrefix) {
			return nil, invalid
		}
		change = func() { s.sftpColumns = columns; s.sftpColumnNameMinWidth = 0 }
	case "sftp_path_input":
		change = func() { s.sftpPathInput = settingsPathChoices[idx] }
	case "sftp_default_sort":
		change = func() { s.sftpDefaultSort = idx }
	case "sftp_local_double_click":
		change = func() { s.sftpLocalDoubleClick = settingsLocalDoubleClickChoices[idx] }
	case "editor_tab_limit":
		if num != normalizeEditorTabLimit(num) {
			return nil, invalid
		}
		change = func() { s.editorTabLimit = num }
	case "file_preview_mb":
		if num < minFilePreviewMB {
			return nil, invalid
		}
		change = func() { s.filePreviewMB = num }
	case "default_editor":
		editor := editorMotty
		switch str {
		case string(editorMotty):
		case "none":
			editor = editorNone
		case string(editorVSCode), string(editorZed):
			editor = ExternalEditor(str)
		case string(editorCustom):
			if s.customEditorPath == "" {
				return nil, fmt.Errorf("choose a custom editor first")
			}
			editor = editorCustom
		default:
			return nil, invalid
		}
		change = func() { s.chooseDefaultEditor(editor) }
	case "sftp_parallel":
		change = func() { s.sftpParallel = num; s.applySFTPSettings() }
	case "sftp_keep_times":
		change = func() { s.sftpKeepTimesOff = !on; s.applySFTPSettings() }
	case "terminal_receive_quiet":
		if on && s.sftpDownloadDirectory == "" {
			return nil, fmt.Errorf("choose a download directory first")
		}
		change = func() { s.terminalReceiveQuiet = on }
	case "update_at_start":
		change = func() {
			s.updateAtStart = on
			if on {
				s.scheduleUpdateCheck(s.update.firstDelay)
			} else {
				s.stopUpdateCheck()
			}
		}
	case tools.TabDoubleClick:
		change = func() { s.tabDoubleClick = tabDoubleClickAction(str) }
	case "terminal_find_foreground", "terminal_find_background", "terminal_find_opacity", "terminal_find_origin":
		prefs := s.terminalFindPrefs
		switch row.id {
		case "terminal_find_foreground":
			prefs.Foreground = str
		case "terminal_find_background":
			prefs.Background = str
		case "terminal_find_opacity":
			prefs.Opacity = num
		case "terminal_find_origin":
			prefs.Origin = terminalFindOrigins[idx]
		}
		if prefs.normalized() != prefs {
			return nil, invalid
		}
		change = func() { s.applyFindPreferences(prefs) }
	case "window_toolbar", "terminal_toolbar", "sftp_toolbar":
		group := toolbarWindow
		if row.id == "terminal_toolbar" {
			group = toolbarTerminal
		} else if row.id == "sftp_toolbar" {
			group = toolbarSFTP
		}
		data, _ := json.Marshal(value)
		var entries []toolbarEntry
		if json.Unmarshal(data, &entries) != nil || !sameSettingValue(normalizeToolbar(group, entries), value) {
			return nil, invalid
		}
		change = func() {
			s.toolbars.layouts[group] = entries
			if group == toolbarTerminal {
				for _, e := range entries {
					if e.Key == "latency" {
						s.terminalShowLatency = e.Enabled
					}
				}
			}
			s.refitToolbarDock()
		}
	case "sidebar_hidden", "terminal_font_fallbacks":
		data, _ := json.Marshal(value)
		var names []string
		if json.Unmarshal(data, &names) != nil {
			return nil, invalid
		}
		if row.id == "sidebar_hidden" {
			hidden := hiddenNavPages(names)
			if !slices.Equal(hidden.savedKeys(), names) {
				return nil, invalid
			}
			change = func() { s.hiddenNav = hidden }
		} else {
			if !slices.Equal(cleanFallbackFonts(names, s.fonts.family), names) {
				return nil, invalid
			}
			for _, name := range names {
				if !s.installedFamily(name) {
					return nil, invalid
				}
			}
			change = func() { s.fonts.fallbacks = names; s.applyTerminalFace() }
		}
	case "terminal_scheme":
		obj, _ := value.(map[string]any)
		dark, dok := obj["dark"].(string)
		light, lok := obj["light"].(string)
		if !dok || !lok || len(obj) != 2 || s.normalizeSchemeID(dark) != dark || s.normalizeSchemeID(light) != light {
			return nil, invalid
		}
		change = func() {
			s.terminalSchemes[appearanceDark] = dark
			s.terminalSchemes[appearanceLight] = light
			s.rebuildTerminalLook()
		}
	case "terminal_font_family":
		var entry fontEntry
		switch str {
		case "system":
			entry.face = gfx.MonoSystem
		case "classic":
			entry.face = gfx.MonoClassic
		default:
			if str == "" || !s.installedFamily(str) || gfx.MonoFamily(str) == gfx.MonoSystem {
				return nil, invalid
			}
			entry.family = str
		}
		change = func() { s.useTerminalFont(entry) }
	default:
		if strings.HasPrefix(row.id, "shortcut_") {
			return preferenceShortcut(s, row.id, str)
		}
		for mod := detachableModule(0); mod < detachableModuleCount; mod++ {
			if row.id == "module_"+mod.key() {
				change = func() { s.moduleWindows.modes[mod] = moduleWindowModeChoices[idx] }
				break
			}
		}
		if change == nil {
			return nil, fmt.Errorf("unsupported setting: %s", row.id)
		}
	}
	return func() bool { change(); return true }, nil
}

// parsePreferenceChord accepts the settings page's display labels.
func parsePreferenceChord(label string) (keymap.Chord, bool) {
	for _, pair := range [][2]string{{"Middle click", "mouse_middle"}, {"Mouse back", "mouse_back"}, {"Mouse forward", "mouse_forward"}, {"1-9", "1"}} {
		if strings.HasSuffix(strings.ToLower(label), strings.ToLower(pair[0])) {
			label = label[:len(label)-len(pair[0])] + pair[1]
			break
		}
	}
	return snippetimport.ParseChord(label)
}

// preferenceShortcut parses the labels shown by the settings page and checks native conflicts.
func preferenceShortcut(s *State, id, label string) (func() bool, error) {
	invalid := fmt.Errorf("invalid or conflicting shortcut: use a chord such as Ctrl+Shift+P or — to clear")
	var chord keymap.Chord
	if label != "—" {
		var ok bool
		chord, ok = parsePreferenceChord(label)
		if !ok || s.snippetNamed(chord) != "" {
			return nil, invalid
		}
	}
	if id == "shortcut_global_toggle" {
		if label == "—" {
			return s.unbindGlobalToggleShortcut, nil
		}
		global, ok := chordToGlobalShortcut(chord)
		if !ok || chord.Label() != label || s.shortcuts.boundAction(chord) != shortcutNone {
			return nil, invalid
		}
		return func() bool {
			if err := s.bindGlobalToggleShortcut(chord, global, toggleEdit); err != nil {
				return false
			}
			if s.options.GlobalShortcutPortal == nil {
				s.setGlobalToggleChord(chord)
				s.clearGlobalShortcutError()
			}
			return true
		}, nil
	}
	for _, group := range shortcutGroups {
		for _, action := range group.actions {
			if id != "shortcut_"+action.String() {
				continue
			}
			if label == "—" {
				return func() bool { return s.shortcuts.unbind(action) }, nil
			}
			if labelFor(action, chord) != label || chord == s.globalToggleChoice || action == shortcutAcceptSuggestion && !validForAcceptSuggestion(chord) {
				return nil, invalid
			}
			if other := s.shortcuts.boundAction(chord); other != shortcutNone && other != action {
				return nil, invalid
			}
			if action == shortcutTabNumber {
				if !tabNumberChord(chord) {
					return nil, invalid
				}
				for digit := byte('1'); digit <= '9'; digit++ {
					if s.tabNumberDigitTaken(keymap.Chord{Modifiers: chord.Modifiers, Char: digit}) {
						return nil, invalid
					}
				}
			}
			return func() bool { _, ok := s.shortcuts.bind(action, chord); return ok }, nil
		}
	}
	return nil, invalid
}
