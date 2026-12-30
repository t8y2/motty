package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/update"
	"motty/internal/vault"
)

// These public IDs are maintained independently of the catalog implementation.
const expectedPreferenceIDs = `
agent_host_mode agent_mode ai_attachment_text_mib ai_auto_run ai_context_lines
ai_history ai_max_steps ai_redact ai_send_key ai_target_limit
animations_off appearance_follow_terminal auto_log_retention_days auto_output_log background_blur
background_enabled background_global background_hide_application background_output_alerts background_visibility borderless_mode close_action
close_on_end close_window_confirm command_accept_hint command_completion_mode command_history
command_tab_cycle connection_debug_log connection_keepalive_seconds connection_reconnect connection_timeout_seconds
container_shell_mode copy_credential_confirm corners d3d11_low_memory_uploads default_editor
default_ssh_agent_forward default_ssh_auto_record default_ssh_forward_x11 default_ssh_idle_seconds default_ssh_no_history
default_ssh_port default_ssh_prompt_username default_ssh_share_tabs desktop_command_ctrl editor_tab_limit exact_search file_preview_mb
hide_app_navigation highlight_enabled horizontal_tab_width horizontal_tab_width_mode icon_color
interface_background_opacity interface_font interface_text_size keep_windows_on_exit language
linux_ssh_bottom_rows local_start mcp_approval_notify mcp_enabled mcp_mode mcp_port
monitor_panel_auto_open network_proxy number_duplicate_tabs output_log_timestamp output_save_time
rdp_confirm_files rdp_floating_hosts relaunch_action restore_connect session_logs sftp_clear_uploads
sftp_columns sftp_compress_folders sftp_default_sort sftp_directory_tree sftp_download_by_host_date sftp_drop_rz
sftp_follow sftp_keep_times sftp_local_double_click sftp_panel_auto_open sftp_parallel
sftp_path_input sftp_pinned_tab sftp_rename_on_click sftp_terminal_follow sftp_toolbar
sftp_transfer_auto_open share_connections shell_integration sidebar_hidden ssh_agent
startup_enabled startup_reuse sync_auto sz_overwrite tab_double_click
tab_hover_delay_ms tab_icons tab_ip_suffix tab_number_keys tab_numbers tab_orientation
tab_title_mode terminal_alternate_scrollback terminal_bell terminal_blur terminal_clipboard terminal_close_confirm
terminal_command_blocks terminal_copy_on_select terminal_ctrl_c_mode terminal_ctrl_v_paste terminal_ctrl_w_close_tab terminal_cursor
terminal_cursor_blink terminal_cursor_override terminal_cursor_thickness terminal_cursor_trail
terminal_cursor_trail_dwell_ms terminal_cursor_trail_fast_ms terminal_cursor_trail_slow_ms terminal_cursor_trail_threshold terminal_find_background terminal_find_foreground
terminal_find_opacity terminal_find_origin terminal_font_fallbacks terminal_font_family terminal_font_size
terminal_gutter terminal_gutter_date terminal_gutter_millis terminal_input_click terminal_intense terminal_keep_margins terminal_ligatures terminal_line_height_percent
terminal_link_detect terminal_link_plain_click terminal_middle_click_paste terminal_notifications terminal_only terminal_option terminal_padding
terminal_password_hint terminal_paste_confirm terminal_paste_image terminal_paste_line_delay_ms terminal_receive_quiet
terminal_right_click_paste terminal_scheme terminal_scrollback terminal_scrollbar_size terminal_shortcut_priority
terminal_show_latency terminal_toolbar terminal_toolbar_position terminal_transparency terminal_word_separators
terminal_word_wrap theme toast_position tray_icon update_at_start
update_source vertical_tabs_auto_hide vertical_tabs_grouping window_buttons window_toolbar
workspace_max_panes x11_display x11_remote_access x11_server
`

// roundTripTarget chooses a different value in the setting's native format.
func roundTripTarget(s *State, row aiPreference) (any, error) {
	current := settingWireValue(row.current)
	switch choices := row.choices.(type) {
	case []bool:
		return !current.(bool), nil
	case []aiPreferenceChoice:
		for _, choice := range choices {
			if choice.value != current && !(row.id == "ssh_agent" && choice.value == savedAgentCustom) {
				return choice.value, nil
			}
		}
	case []string:
		for _, choice := range choices {
			if choice != current && !(row.id == "ssh_agent" && choice == s.settingsAgentKindLabel(agentKindCustom)) {
				return choice, nil
			}
		}
	case []int:
		for _, choice := range choices {
			if float64(choice) != current {
				return choice, nil
			}
		}
	case map[string]string:
		keys := make([]string, 0, len(choices))
		for key := range choices {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			if key != current {
				return key, nil
			}
		}
	}
	switch v := current.(type) {
	case bool:
		return !v, nil
	case float64:
		switch row.id {
		case "workspace_max_panes":
			if v >= 32 {
				return v - 1, nil
			}
			return v + 1, nil
		case "terminal_find_opacity":
			if v >= 100 {
				return v - 1, nil
			}
			return v + 1, nil
		case "terminal_line_height_percent":
			return v + terminalLineHeightStep, nil
		case "terminal_cursor_trail_fast_ms", "terminal_cursor_trail_slow_ms":
			return v + cursorTrailDecayStepMS, nil
		case "terminal_cursor_trail_threshold":
			return v + cursorTrailThresholdStep, nil
		case "terminal_cursor_trail_dwell_ms":
			return v + cursorTrailDwellStepMS, nil
		case "terminal_scrollback":
			return v + terminalScrollbackStep, nil
		case "interface_background_opacity":
			return 80, nil
		case "terminal_font_size", "interface_text_size", "horizontal_tab_width",
			"terminal_blur", "terminal_transparency", "default_ssh_port", "x11_display",
			"editor_tab_limit", "file_preview_mb", "ai_max_steps", "ai_target_limit", "mcp_port", "connection_timeout_seconds",
			"terminal_paste_line_delay_ms", "background_blur", "background_visibility":
			return v + 1, nil
		}
	case string:
		switch row.id {
		case "terminal_font_family":
			return "classic", nil
		case "interface_font":
			return "Round Trip Interface", nil
		case "terminal_word_separators":
			return v + "|", nil
		case "sftp_columns":
			if strings.Contains(v, "size:1") {
				return strings.Replace(v, "size:1", "size:0", 1), nil
			}
			return strings.Replace(v, "size:0", "size:1", 1), nil
		case "terminal_find_foreground", "terminal_find_background":
			return "#123456", nil
		}
		if strings.HasPrefix(row.id, "shortcut_") {
			if v != "—" {
				return "—", nil
			}
			if row.id == "shortcut_"+shortcutTabNumber.String() {
				return "Ctrl+Alt+Shift+1-9", nil
			}
			return "Ctrl+Alt+Shift+F12", nil
		}
	case []any:
		if strings.HasSuffix(row.id, "_toolbar") {
			next := settingWireValue(v).([]any)
			for _, entry := range next {
				item := entry.(map[string]any)
				if item["key"] != "latency" {
					item["enabled"] = !item["enabled"].(bool)
					return next, nil
				}
			}
		}
		if row.id == "sidebar_hidden" {
			if len(v) > 0 {
				return []string{}, nil
			}
			return []string{sidebarPages[1].page.key()}, nil
		}
		if row.id == "terminal_font_fallbacks" {
			return []string{"Round Trip Mono"}, nil
		}
	case map[string]any:
		if row.id == "terminal_scheme" {
			next := map[string]string{"dark": fmt.Sprint(v["dark"]), "light": fmt.Sprint(v["light"])}
			if next["dark"] == "monokai" {
				next["dark"] = "gruvbox-dark"
			} else {
				next["dark"] = "monokai"
			}
			return next, nil
		}
	}
	return nil, fmt.Errorf("no alternate test value")
}

// roundTripOptions isolates platform services and file pickers in a temporary profile.
func roundTripOptions(t *testing.T) Options {
	t.Helper()
	_, options := newWorld(t)
	dir := filepath.Dir(options.StatePath)
	options.SSHConfigPath = filepath.Join(dir, "ssh", "config")
	options.AIStorePath = filepath.Join(dir, "ai.db")
	options.FontFamilies = func() []string { return []string{"Round Trip Interface"} }
	options.MonoFamilies = func() []string { return []string{"Round Trip Mono"} }
	options.FontWeights = func(string) []int { return nil }
	options.MonoFaceWeights = func(gfx.MonoFace) []int { return nil }
	options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
	options.SetTrayIcon = func(bool) {}
	options.ListenLocal = func(string, string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	options.CheckUpdate = func(*http.Client) (update.Release, error) { return update.Release{}, update.ErrNoRelease }
	login := false
	options.StartAtLogin = &LoginStart{
		Enabled: func() (bool, error) { return login, nil },
		Set:     func(on bool) error { login = on; return nil },
	}
	route := app.SchemeRoute{}
	options.DefaultSchemeRoute = func(string) (app.SchemeRoute, error) { return route, nil }
	options.ClaimSchemeHandler = func(string) error { route = app.SchemeRoute{ThisApp: true}; return nil }
	options.ReleaseSchemeHandler = func(string, string) error { route = app.SchemeRoute{}; return nil }
	picture := filepath.Join(dir, "background.png")
	f, err := os.Create(picture)
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(f, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("create test image: %v, %v", err, closeErr)
	}
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{picture}, nil }
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	return options
}

// roundTripRow finds a public preference in the current window's catalog.
func roundTripRow(s *State, id string) (aiPreference, bool) {
	for _, row := range publicPreferences(s, &s.pristine, false, s.ai.settings) {
		if row.id == id {
			return row, true
		}
	}
	return aiPreference{}, false
}

// checkPreferenceIDs checks the catalog against the public ID snapshot and native groups.
func checkPreferenceIDs(t *testing.T, s *State) {
	t.Helper()
	expected := make(map[string]bool)
	for _, id := range strings.Fields(expectedPreferenceIDs) {
		expected[id] = true
	}
	for mod := detachableModule(0); mod < detachableModuleCount; mod++ {
		expected["module_"+mod.key()] = true
	}
	for _, group := range shortcutGroups {
		for _, action := range group.actions {
			expected["shortcut_"+action.String()] = true
		}
	}
	for _, category := range syncCategories {
		expected["sync_scope_"+strings.ReplaceAll(string(category), "-", "_")] = true
	}
	if s.options.StartAtLogin != nil {
		expected["start_at_login"] = true
	}
	if s.jmsHandlerOffered() {
		expected["jms_handler"] = true
	}
	if s.options.SetGlobalToggleShortcut != nil {
		expected["shortcut_global_toggle"] = true
	}
	if !browserPlatform() && s.syncLeader().sshSync.loaded {
		expected["ssh_config_sync"] = true
	}
	seen := make(map[string]bool)
	for _, row := range publicPreferences(s, &s.pristine, false, s.ai.settings) {
		if seen[row.id] || !expected[row.id] {
			t.Errorf("duplicate or unexpected setting ID %q", row.id)
		}
		seen[row.id] = true
	}
	for id := range expected {
		if !seen[id] {
			t.Errorf("missing setting ID %q", id)
		}
	}
}

// TestAISettingsCatalogCoverage checks every public setting ID on this platform.
func TestAISettingsCatalogCoverage(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	s.sshSyncLoad()
	checkPreferenceIDs(t, s)
}

// roundTripPlatformBlocked lists settings that cannot be exercised on this platform.
func roundTripPlatformBlocked(s *State, id string) bool {
	switch id {
	case "d3d11_low_memory_uploads":
		return !s.options.D3D11Renderer
	case "borderless_mode":
		return browserPlatform() || s.elevated
	case "window_buttons":
		return !s.options.WindowControls
	case "terminal_transparency":
		return !s.canSetTerminalTransparency()
	case "terminal_blur":
		return !s.canSetTerminalTransparency() || !s.options.WindowBlur
	case "interface_font":
		return !s.uiFont.supported
	case "terminal_only":
		return s.elevated
	}
	return false
}

// applyRoundTripSetting sends a setting through the desktop approval and save path.
func applyRoundTripSetting(t *testing.T, s *State, row aiPreference, target any, approve bool) (gate.Result, bool) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": row.id, "value": target, "expected_current": row.current})
	if err != nil {
		t.Fatal(err)
	}
	hub := &AIHub{mode: gate.ModeAllowAll, calls: context.Background(), windows: []*hubWindow{{state: s}}}
	done := make(chan gate.Result, 1)
	go func() {
		if slices.Contains(mcpSettingIDs[:], row.id) {
			done <- desktopSettings(s, nil, nil, true, false)(t.Context(), tools.NameSettingsSet, raw)
		} else {
			done <- hub.dispatch(t.Context(), tools.NameSettingsSet, raw)
		}
	}()
	pumpUntil(t, s, "approval for "+row.id, func() bool { return len(s.ai.approvals) > 0 || len(done) > 0 })
	if len(done) > 0 {
		return <-done, false
	}
	if len(s.ai.approvals) != 1 {
		t.Fatal("expected one approval")
	}
	s.aiAnswerApproval(approve)
	pumpUntil(t, s, "save for "+row.id, func() bool { return len(done) > 0 })
	return <-done, true
}

// TestAISettingsRoundTrip exercises each public setting through approval and a disk reload.
// Set MOTTY_SETTINGS_ROUNDTRIP=1 to run this slower integration test.
func TestAISettingsRoundTrip(t *testing.T) {
	if os.Getenv("MOTTY_SETTINGS_ROUNDTRIP") != "1" {
		t.Skip("set MOTTY_SETTINGS_ROUNDTRIP=1 to run the full settings round trip")
	}
	catalog := newTestState(t, roundTripOptions(t))
	catalog.sshSyncLoad()
	checkPreferenceIDs(t, catalog)
	ids := make([]string, 0)
	for _, row := range publicPreferences(catalog, &catalog.pristine, false, catalog.ai.settings) {
		ids = append(ids, row.id)
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			status, detail := "FAIL", "test did not finish"
			var before, targetValue, after any
			defer func() {
				if p := recover(); p != nil {
					status, detail = "FAIL", fmt.Sprint(p)
					t.Errorf("panic: %v", p)
				}
				b, _ := json.Marshal(map[string]any{"id": id, "status": status, "detail": detail, "before": before, "target": targetValue, "after": after})
				t.Logf("SETTINGS_ROUNDTRIP %s", b)
			}()
			s := newTestState(t, roundTripOptions(t))
			s.sshSyncLoad()
			s.sync.holdBack = true
			s.syncDelay = time.Hour
			switch id {
			case "interface_background_opacity":
				s.chooseAppearanceMode(appearanceCustom)
				if !s.saveResult() {
					t.Fatal("prepare custom theme")
				}
			case "background_visibility", "background_blur":
				if !s.chooseBackground() {
					t.Fatal("prepare background image")
				}
			case "sync_auto":
				s.sync.url = "https://example.invalid"
			case "terminal_receive_quiet":
				s.sftpDownloadDirectory = filepath.Dir(s.options.StatePath)
			}
			row, found := roundTripRow(s, id)
			if !found {
				t.Fatalf("setting missing: %s", id)
			}
			if reason := preferenceUnavailable(s, row); reason != "" {
				if !roundTripPlatformBlocked(s, id) {
					t.Fatalf("unexpected unavailable setting %s: %s", id, reason)
				}
				status, detail = "BLOCKED", reason
				t.Skip(reason)
			}
			before = settingWireValue(row.current)
			target, err := roundTripTarget(s, row)
			targetValue = settingWireValue(target)
			if err != nil || sameSettingValue(row.current, settingWireValue(target)) {
				status, detail = "BLOCKED", fmt.Sprintf("no different target: %v", err)
				t.Errorf("%s", detail)
				return
			}
			result, approved := applyRoundTripSetting(t, s, row, target, true)
			if !approved {
				detail = "before approval: " + result.Text
				t.Error(detail)
				return
			}
			if result.IsError {
				detail = "write: " + result.Text
				t.Error(detail)
				return
			}
			if err := s.reloadSettings(); err != nil {
				detail = "reload: " + err.Error()
				t.Error(detail)
				return
			}
			s.reloadAISettings()
			s.sshSync.loaded = false
			s.sshSyncLoad()
			updated, found := roundTripRow(s, id)
			after = settingWireValue(updated.current)
			expected := settingWireValue(target)
			if !found || !sameSettingValue(updated.current, expected) {
				detail = fmt.Sprintf("after reload: got %v, want %v", settingWireValue(updated.current), expected)
				t.Error(detail)
				return
			}
			if id == "background_enabled" {
				original, err := os.ReadFile(filepath.Join(filepath.Dir(s.options.StatePath), "background.png"))
				if err != nil {
					t.Fatal(err)
				}
				copied, err := os.ReadFile(s.backgroundPath())
				if err != nil || !bytes.Equal(original, copied) {
					t.Fatalf("background copy differs: %v", err)
				}
			}
			if id == "auto_output_log" && target == true && s.autoLog.Directory != filepath.Dir(s.options.StatePath) {
				t.Fatal("output log directory did not persist")
			}
			status, detail = "PASS", "approved, saved and reloaded"
		})
	}
}

// TestAISettingsPickerAndPrerequisites checks cancellations and unavailable inputs.
func TestAISettingsPickerAndPrerequisites(t *testing.T) {
	tests := []struct {
		id       string
		approval bool
		picker   bool
	}{
		{"background_enabled", true, true},
		{"auto_output_log", true, true},
		{"default_editor", true, true},
		{"background_visibility", false, false},
		{"background_blur", false, false},
		{"interface_background_opacity", false, false},
		{"terminal_receive_quiet", false, false},
		{"sync_auto", false, false},
		{"ssh_agent", false, false},
		{"start_at_login", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.id, func(t *testing.T) {
			if tc.id == "default_editor" && !customEditorSupported() {
				t.Skip("custom editor is unavailable on this platform")
			}
			options := roundTripOptions(t)
			pickers := 0
			options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { pickers++; return nil, app.ErrCanceled }
			options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { pickers++; return "", app.ErrCanceled }
			if tc.id == "start_at_login" {
				options.StartAtLogin.Set = func(bool) error { return errors.New("system refused") }
			}
			s := newTestState(t, options)
			if tc.id == "terminal_receive_quiet" {
				s.sftpDownloadDirectory = ""
			}
			row, found := roundTripRow(s, tc.id)
			if !found {
				t.Fatalf("missing setting %s", tc.id)
			}
			var target any
			switch tc.id {
			case "default_editor":
				target = string(editorCustom)
			case "ssh_agent":
				target = savedAgentCustom
			case "background_visibility", "background_blur":
				target = settingWireValue(row.current).(float64) + 1
			case "interface_background_opacity":
				target = 75
			default:
				target = !row.current.(bool)
			}
			result, approval := applyRoundTripSetting(t, s, row, target, true)
			if !result.IsError || approval != tc.approval || (pickers > 0) != tc.picker {
				t.Fatalf("error=%v approval=%v pickers=%d: %s", result.IsError, approval, pickers, result.Text)
			}
			if err := s.reloadSettings(); err != nil {
				t.Fatal(err)
			}
			updated, found := roundTripRow(s, tc.id)
			if !found || !sameSettingValue(updated.current, settingWireValue(row.current)) {
				t.Fatalf("setting changed after failure: %v", updated.current)
			}
		})
	}
}

// TestAISettingsNativePaths checks the local files and forms behind conditional settings.
func TestAISettingsNativePaths(t *testing.T) {
	t.Run("custom_editor", func(t *testing.T) {
		if !customEditorSupported() {
			t.Skip("custom editor is unavailable on this platform")
		}
		options := roundTripOptions(t)
		path := filepath.Join(filepath.Dir(options.StatePath), "editor.exe")
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
		options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
		s := newTestState(t, options)
		row, _ := roundTripRow(s, "default_editor")
		result, approved := applyRoundTripSetting(t, s, row, string(editorCustom), true)
		if !approved || result.IsError {
			t.Fatalf("custom editor: %s", result.Text)
		}
		if err := s.reloadSettings(); err != nil || s.defaultEditor != editorCustom || s.customEditorPath != path {
			t.Fatalf("custom editor did not persist: %v", err)
		}
	})
	t.Run("ssh_agent_path", func(t *testing.T) {
		s := newTestState(t, roundTripOptions(t))
		path := filepath.Join(filepath.Dir(s.options.StatePath), "agent.sock")
		s.openSSHAgentPathForm()
		s.form.set(0, path)
		if message := s.form.run(s, &s.form); message != "" {
			t.Fatal(message)
		}
		if err := s.reloadSettings(); err != nil || s.sshAgent.kind != agentKindCustom || s.sshAgent.path != path {
			t.Fatalf("SSH agent path did not persist: %v", err)
		}
	})
	t.Run("ssh_config_path", func(t *testing.T) {
		options := roundTripOptions(t)
		path := filepath.Join(filepath.Dir(options.StatePath), "ssh-config")
		if err := os.WriteFile(path, []byte("Host test\n"), 0600); err != nil {
			t.Fatal(err)
		}
		options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
		s := newTestState(t, options)
		s.clickSSHSync(hitSettingsSSHSyncFile)
		s.sshSync.loaded = false
		s.sshSyncLoad()
		if s.sshSync.file.Path != path {
			t.Fatal("SSH config path did not persist")
		}
	})
	t.Run("webdav_configuration", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMultiStatus)
		}))
		t.Cleanup(server.Close)
		options := roundTripOptions(t)
		s := newTestState(t, options)
		s.sync.holdBack = true
		path := filepath.Join(filepath.Dir(options.StatePath), "roundtrip-vault.json")
		opened, err := vault.Open(path, options.Keystore)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { vault.Forget(path) })
		s.secrets.vault = opened
		s.openSyncConfigure(syncState{})
		s.form.set(0, server.URL)
		s.form.set(1, "test-user")
		s.form.set(2, "test-service-password")
		s.form.set(3, "motty-test")
		s.form.set(4, "test-backup-password")
		s.form.checked = true
		if message := s.form.run(s, &s.form); message != "" {
			t.Fatal(message)
		}
		pumpUntil(t, s, "local WebDAV check", func() bool { return s.status == s.messages.Tools.SyncTestOK || s.sync.err != "" })
		if s.status != s.messages.Tools.SyncTestOK {
			t.Fatalf("local WebDAV check failed: %s", s.sync.err)
		}
		if err := s.reloadSettings(); err != nil || s.sync.url != server.URL || s.sync.user != "test-user" || s.sync.path != "motty-test" {
			t.Fatalf("WebDAV configuration did not persist: %v", err)
		}
		for _, name := range []string{s.sync.secretName(), s.sync.backupSecretName()} {
			if _, found, err := opened.Get(name); err != nil || !found {
				t.Fatalf("test secret did not persist: %v", err)
			}
		}
	})
}

// TestAISettingsUnexposedInputs verifies that private fields and actions cannot be set by ID.
func TestAISettingsUnexposedInputs(t *testing.T) {
	s := newTestState(t, roundTripOptions(t))
	ids := []string{
		"background_path", "auto_log_directory", "sftp_download_directory", "custom_editor_path",
		"ssh_agent_path", "ssh_config_path", "ssh_config_sync_now", "sync_url", "sync_password",
		"sync_backup_password", "local_shell", "local_startup_commands", "container_shell_command",
		"default_ssh_username", "proxy_profiles", "x11_allowed_hosts", "ai_instructions", "ai_providers",
		"ai_default_model", "ai_cli_providers", "mcp_token", "mcp_agent_command", "app_lock", "vault",
		"interface_theme_colors", "terminal_custom_schemes",
		"highlight_rules", "triggers", "autofill_rules", "session_logs_clear", "backup_export",
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			result, approval := applyRoundTripSetting(t, s, aiPreference{id: id, current: "test"}, "other", false)
			if !result.IsError || approval || result.Text != "unsupported setting" {
				t.Fatalf("expected unsupported setting, got approval=%v: %s", approval, result.Text)
			}
		})
	}
}
