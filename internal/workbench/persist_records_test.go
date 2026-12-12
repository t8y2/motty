package workbench

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"motty/internal/configstore"
	"motty/internal/monitoring"
)

// Every field of the saved state is either shared between devices or belongs to
// this one. A field added without deciding which would silently be one or the
// other, so each must be named here or in the record tables.
func TestEverySavedStateFieldIsSharedOrKeptOnThisDevice(t *testing.T) {
	ownDevice := map[string]bool{
		"application_theme": true,
		"notes_view":        true, "note_sidebars": true, "recent_connect_sort": true, "recent_connections": true,
		"monitor_panels": true, "monitor_active": true,
		// A command reviewed on one device is never trusted on another.
		"proxy_command_approvals": true,
		"language":                true, "theme": true, "corners": true, "terminal_transparency": true, "terminal_blur": true, "d3d11_low_memory_uploads": true, "icon_color": true, "network_proxy": true, "terminal_font_size": true, "text_scale": true, "interface_text_size": true, "interface_font": true, "interface_font_main_weight": true, "interface_font_bold_weight": true, "terminal_font_face": true, "terminal_font_family": true, "terminal_font_main_weight": true, "terminal_font_bold_weight": true, "terminal_font_fallbacks": true,
		"restore_connect": true, "share_connections": true, "update_check": true, "close_action": true, "keep_windows_on_exit": true, "relaunch_action": true, "tray_hint_shown": true, "update_skipped": true, "ai_panel_width": true, "ai_composer_height": true,
		// Whether the icon shows in this computer's notification area is its
		// own choice, like the close action above.
		"tray_icon_off": true,

		// Which host an update is downloaded from depends on the network this
		// computer is on, like its proxy: another device picks its own.
		"update_source":        true,
		"ssh_browser":          true,
		"connection_debug_log": true,
		"sftp_panel_width":     true, "monitor_panel_width": true,
		// The edge each side panel docks to and its height at the bottom are
		// this window's layout, like the panel widths.
		"panel_docks": true,
		// Legacy mirrors remain local; the canonical values travel in toolbars.
		"terminal_toolbar_position": true,
		"terminal_toolbar_size":     true,
		"terminal_find":             true,
		"workspace":                 true, "active_session": true, "shortcuts": true, "global_toggle_shortcut": true, "identity_files": true, "agent_hosts": true, "agent_host_mode": true, "sessions": true, "deck": true, "sync": true,
		// The generation of default chords this computer's table was reconciled
		// against: which defaults a build ships is not another device's business.
		"shortcut_defaults_generation": true,
		"host_view":                    true, "host_privacy": true, "host_privacy_show_name": true,
		"host_privacy_show_address": true, "host_privacy_show_user": true,
		// The host tree's width and whether it is open are this computer's own
		// layout, like the file panel's width below. The session manager and the
		// terminal multiplexer panel beside the terminals are the same kind of
		// layout.
		"host_side_width": true, "host_tree_open": true,
		"hosts_panel_open": true, "hosts_panel_width": true, "hosts_panel_detailed": true,
		"mux_panel_open": true, "mux_panel_width": true, "mux_kind": true,
		"background": true, "snippet_shortcuts": true,
		"background_output_alerts": true,
		"tab_orientation":          true, "horizontal_tab_width": true, "vertical_tabs_auto_hide": true,

		// Whether the fullscreen desktop's bar stays pinned, and the edge it is
		// docked to, are this computer's own presentation choices, like the
		// sidebar's auto-hide above.
		"desktop_fullscreen_bar_auto_hide": true,
		"desktop_fullscreen_bar_dock":      true,
		"desktop_fullscreen_bar_x":         true,
		"desktop_fullscreen_bar_y":         true,

		"tab_double_click":        true,
		"tab_numbers":             true,
		"vertical_tabs_grouping":  true,
		"vertical_tabs_width":     true,
		"workspace_layouts":       true,
		"sftp_local_bookmarks":    true,
		"sftp_download_directory": true,
		// Uploading on double-click is an explicit choice on this computer.
		"sftp_local_double_click": true,
		// Whether a terminal receive may be saved without asking is a trust
		// choice about this machine's download folder; another device must
		// make its own.
		"terminal_receive_quiet": true,
		"sz_overwrite":           true,
		"default_editor":         true, "custom_editor_path": true,
		"sftp_transfer_filter":   true,
		"forward_bind_addresses": true,
		// Whether the new-tab picker lists its shells expanded is this
		// computer's own picker layout, like the hidden shells below.
		"local_shells_expanded": true,
		"local_shell":           true, "local_start": true, "last_local_directory": true, "ssh_agent": true, "ssh_agent_path": true, "local_proxy_port": true, "terminal_cursor": true,
		// Whether programs may change the cursor shape goes with the shape it
		// would change, which is this computer's own look as well.
		"terminal_cursor_program": true,
		// The commands a computer's local shells type when they start name its own
		// shells and set up its own locale, so another device keeps its own.
		"local_startup_commands": true,
		// Launch arguments name this computer's shell programs, like the
		// startup commands above.
		"local_shell_args": true,
		// Whether the command bar shows, where it docks, which groups it filters
		// and how it orders them are this computer's own layout, not a
		// preference to sync.
		"commands_shown": true, "commands_side": true, "commands_sort": true, "commands_hidden_groups": true, "commands_collapsed_groups": true, "commands_width": true,
		"commands_rows": true, "commands_sidebar_left": true,
		// The shells a computer hides from its pickers name this machine's own
		// programs and distributions; another device hides its own.
		"hidden_shells": true,
		// What a launch opens is chosen per computer: the shells and hosts of
		// this machine, not a preference to carry across devices.
		"startup_disabled": true, "startup_local": true, "startup_shell": true, "startup_hosts": true, "startup_reuse": true,
		"window_x": true, "window_y": true, "window_width": true, "window_height": true, "window_maximized": true,
		// The session journal switch belongs to this computer: another device
		// keeps its own choice, and an older build must not silently drop it.
		"session_logs_off": true, "session_logs_view": true,
		// Which navigation entries and cloud-sync categories this computer
		// hides or excludes: restoreLocal applies both, and the sync scope test
		// holds that one computer's selection never reaches another.
		"hidden_nav": true, "nav_order": true, "sync_excluded": true,
		// The multi-line paste confirmation belongs to this computer. Its
		// absence in a saved state means on, which a shared setting could not
		// express when another device turns it back on.
		"terminal_paste_confirm_off": true,
		// The local-terminal-only interface is how this computer's window is
		// laid out; another device keeps its own host management.
		"terminal_only": true,
		// Ligatures depend on the font this computer has installed, which is
		// its own choice, like the font itself.
		"terminal_ligatures_off": true,
		// Launch arguments and panel edges belong to this computer's setup; the
		// global log paths name servers this window reaches, so they stay here.
		"global_log_paths": true,
		// Hiding the app navigation and floating the RDP host list lay out this
		// computer's window, as terminal_only and hidden_nav do.
		"hide_app_navigation": true, "rdp_floating_hosts": true,
		// The handler jms:// had before Motty claimed it is an application of this
		// computer; another device has its own to hand the scheme back to.
		"jms_handler_previous": true,
		// What was searched for in this computer's terminals, like its shell
		// history: the strings can name hosts, paths or secrets, and another
		// device keeps its own.
		"terminal_find_history": true,
	}
	entity := map[string]bool{}
	for _, field := range entityFields {
		entity[field.field] = true
	}
	kind := reflect.TypeOf(savedState{})
	for index := 0; index < kind.NumField(); index++ {
		name, _, _ := strings.Cut(kind.Field(index).Tag.Get("json"), ",")
		classes := 0
		for _, in := range []bool{ownDevice[name], entity[name], syncedSettings[name], stateVersionFields[name]} {
			if in {
				classes++
			}
		}
		if classes != 1 {
			t.Errorf("saved state field %q is in %d of: this device, a list of records, a shared setting, a version; it must be in exactly one", name, classes)
		}
	}
}

func richState() savedState {
	return savedState{
		Version: stateFileVersion, HostCatalogVersion: hostCatalogSchemaVersion, ShortcutVersion: shortcutSchemaVersion,
		NumberDuplicateTabs: true,
		Language:            "zh-CN", Theme: "dark", NetworkProxy: "system", TabOrientation: "vertical", VerticalTabsAutoHide: true, FullscreenBarAutoHide: true, FullscreenBarDock: "free", FullscreenBarX: 0.25, FullscreenBarY: 0.75, LocalShell: "/opt/local-shell/bin/shell", LocalStartupCommands: map[string]string{"/opt/local-shell/bin/shell": "export LANG=zh_CN.UTF-8"}, TerminalFontSize: 15, TerminalScrollback: 5000, TerminalPadding: "roomy", TerminalWordSeparators: "-/", HiddenHostTags: []string{"dev", "prod"}, CustomHostTags: []string{"staging", "edge"},
		RecentConnectSort: true, RecentConnections: map[string]time.Time{"host_b": time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)},
		SFTPParallel: 2, SFTPTerminalFollow: true, SFTPTransferFilter: 1, CommandHistory: true,
		Hosts: []savedHost{
			{ID: "host_b", Label: "Beta", Address: "b.example.com", User: "me", Port: 22, Group: "prod"},
			{ID: "host_a", Label: "Alpha", Address: "a.example.com", User: "me", Port: 2222, Group: "dev"},
		},
		HostGroups:           []savedHostGroup{{Name: "prod", Collapsed: true}, {Name: "dev"}},
		Snippets:             []savedSnippet{{Name: "update", Command: "apt update"}, {Name: "update", Command: "brew update"}, {Name: "zzz", Command: "ls"}},
		SnippetGroups:        []savedSnippetGroup{{Name: "ops/empty"}},
		Highlights:           []savedHighlight{{Pattern: "ERROR", Color: "red"}, {Pattern: "warn", CaseSensitive: true, Color: "amber"}},
		Forwards:             []savedForward{{Label: "db", HostAddress: "b.example.com", HostUser: "me", HostPort: 22, LocalPort: 5432, DestinationHost: "localhost", DestinationPort: 5432}},
		ForwardBindAddresses: map[string]string{"web": "0.0.0.0"},
		Proxies:              []savedProxy{{TargetAddress: "a.example.com", TargetUser: "me", TargetPort: 2222, JumpAddress: "b.example.com", JumpUser: "me", JumpPort: 22}},
		Autofill:             []savedAutofill{{ID: "r1", Name: "sudo", Pattern: "password", Send: "vault"}},
		SFTPBookmarks:        []savedBookmark{{Host: "host_a", Path: "/var/log"}},
		Shortcuts:            []savedShortcut{{Action: "new-tab", Key: "t", Modifiers: 1}},
		GlobalToggleShortcut: &savedGlobalShortcut{Key: " ", Modifiers: 4},
		OutboundProxy:        &savedOutboundProxy{Kind: "socks5", Address: "127.0.0.1:1080"},
		IdentityFiles:        []string{"/Users/me/.ssh/id_ed25519"},
		Workspace:            "settings",
	}
}

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestAStateComesBackFromItsRecordsAsItWas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	want := richState()
	if err := saveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, report, err := loadState(path)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("%+v, %v", report, err)
	}
	if jsonOf(t, got) != jsonOf(t, want) {
		t.Fatalf("the state changed on the way through the store:\n got %s\nwant %s", jsonOf(t, got), jsonOf(t, want))
	}
}

func TestFormatNineUpgradePreservesHostsAndMonitoringAndBlocksOlderWriters(t *testing.T) {
	for _, panels := range []bool{false, true} {
		t.Run(map[bool]string{false: "upstream", true: "monitoring"}[panels], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.db")
			want := richState()
			if panels {
				want.MonitorPanels = []monitoring.Panel{{ID: "panel", Name: "Production", Hosts: []string{"host_a"}, Interval: 5, Retention: 60}}
				want.MonitorActive = "panel"
			}
			entries, local, _, err := splitState(want, newConfigBase(), nil)
			if err != nil {
				t.Fatal(err)
			}
			old, err := configstore.Open(path, 9)
			if err != nil {
				t.Fatal(err)
			}
			_, err = old.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}})
			if err := errors.Join(err, old.Close()); err != nil {
				t.Fatal(err)
			}
			got, report, err := loadState(path)
			if err != nil || report.outcome != loadOK {
				t.Fatalf("upgrade: %+v, %v", report, err)
			}
			if !reflect.DeepEqual(got.Hosts, want.Hosts) || !reflect.DeepEqual(got.MonitorPanels, want.MonitorPanels) || got.MonitorActive != want.MonitorActive {
				t.Fatalf("upgrade changed hosts or monitoring: %+v", got)
			}
			if err := saveState(path, got); err != nil {
				t.Fatal(err)
			}
			if _, _, err := configstore.ReadOnly(path, 9); !errors.Is(err, configstore.ErrTooNew) {
				t.Fatalf("a format-9 build could overwrite the upgraded configuration: %v", err)
			}
		})
	}
}

func TestFormatTenUpgradeKeepsTheLocalSessionLogSwitchAndBlocksOlderWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	want := richState()
	want.SessionLogsOff = true
	entries, local, _, err := splitState(want, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	old, err := configstore.Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}})
	if err := errors.Join(err, old.Close()); err != nil {
		t.Fatal(err)
	}
	got, report, err := loadState(path)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("upgrade: %+v, %v", report, err)
	}
	if !got.SessionLogsOff {
		t.Fatal("the upgrade lost the local session-log switch")
	}
	if err := saveState(path, got); err != nil {
		t.Fatal(err)
	}
	if _, _, err := configstore.ReadOnly(path, 10); !errors.Is(err, configstore.ErrTooNew) {
		t.Fatalf("a format-10 build could overwrite the upgraded configuration: %v", err)
	}
}

func TestFormatSixteenKeepsTheInterfaceFontAndBlocksOlderWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	want := richState()
	want.InterfaceFont = "Sarasa Gothic"
	if err := saveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, report, err := loadState(path)
	if err != nil || report.outcome != loadOK || got.InterfaceFont != "Sarasa Gothic" {
		t.Fatalf("reload: %q, %+v, %v", got.InterfaceFont, report, err)
	}
	// A format-15 build would rewrite the local state from its own struct and drop
	// the font, so it must refuse the store.
	if _, _, err := configstore.ReadOnly(path, 15); !errors.Is(err, configstore.ErrTooNew) {
		t.Fatalf("a format-15 build could overwrite the configuration: %v", err)
	}

	// A store a format-15 build wrote has no font: it opens with the default.
	older := filepath.Join(t.TempDir(), "config.db")
	state := richState()
	entries, local, _, err := splitState(state, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(older, 15)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}})
	if err := errors.Join(err, store.Close()); err != nil {
		t.Fatal(err)
	}
	got, report, err = loadState(older)
	if err != nil || report.outcome != loadOK || got.InterfaceFont != "" {
		t.Fatalf("an older store: %q, %+v, %v", got.InterfaceFont, report, err)
	}
}

func TestFormatSeventeenKeepsInterfaceFontAndToolbarPositionAndBlocksOlderWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	want := richState()
	want.InterfaceFont = "Sarasa Gothic"
	want.TerminalToolbarPosition = terminalToolbarLeft.String()
	if err := saveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, report, err := loadState(path)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("upgrade: %+v, %v", report, err)
	}
	if got.InterfaceFont != "Sarasa Gothic" || got.TerminalToolbarPosition != terminalToolbarLeft.String() {
		t.Fatalf("the upgrade lost local appearance settings: font %q, toolbar %q",
			got.InterfaceFont, got.TerminalToolbarPosition)
	}
	if err := saveState(path, got); err != nil {
		t.Fatal(err)
	}
	if _, _, err := configstore.ReadOnly(path, 16); !errors.Is(err, configstore.ErrTooNew) {
		t.Fatalf("a format-16 build could overwrite the upgraded configuration: %v", err)
	}

	// A format-16 store knows the interface font but predates the toolbar setting.
	older := filepath.Join(t.TempDir(), "config.db")
	state := richState()
	state.InterfaceFont = "Noto Sans"
	entries, local, _, err := splitState(state, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(older, 16)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}})
	if err := errors.Join(err, store.Close()); err != nil {
		t.Fatal(err)
	}
	got, report, err = loadState(older)
	if err != nil || report.outcome != loadOK || got.InterfaceFont != "Noto Sans" {
		t.Fatalf("an older store: font %q, %+v, %v", got.InterfaceFont, report, err)
	}
	if got.TerminalToolbarPosition != "" {
		t.Fatalf("an older store invented a toolbar position: %q", got.TerminalToolbarPosition)
	}
}

func TestSessionLogCaptureDefaultsOnForAStateThatPredatesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	// A format-10 state never wrote the switch: absent must mean capture on.
	want := richState()
	entries, local, _, err := splitState(want, newConfigBase(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Commit(configstore.Change{Put: entries, Local: map[string][]byte{localKey: local}})
	if err := errors.Join(err, store.Close()); err != nil {
		t.Fatal(err)
	}
	got, report, err := loadState(path)
	if err != nil || report.outcome != loadOK {
		t.Fatalf("load: %+v, %v", report, err)
	}
	if got.SessionLogsOff {
		t.Fatal("a state that never chose the switch disabled capture")
	}
}

func TestOnlyWhatIsSharedBecomesARecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	if err := saveState(path, richState()); err != nil {
		t.Fatal(err)
	}
	store, err := configstore.Open(path, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	records, _ := store.Records()
	for _, record := range records {
		text := string(record.Payload)
		for _, own := range []string{"zh-CN", "dark", "settings", "id_ed25519", "local-shell", "recent_connect_sort", "recent_connections", `"collapsed"`} {
			if strings.Contains(text, own) {
				t.Errorf("%s %s carries %q, which belongs to this device", record.Kind, record.ID, own)
			}
		}
	}
}

func TestChangingOneSettingMovesOnlyItsRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	state := richState()
	if err := saveState(path, state); err != nil {
		t.Fatal(err)
	}
	read := func() map[configstore.Key]configstore.Stamp {
		store, err := configstore.Open(path, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		records, _ := store.Records()
		stamps := map[configstore.Key]configstore.Stamp{}
		for _, record := range records {
			stamps[configstore.Key{Kind: record.Kind, ID: record.ID}] = record.Stamp
		}
		return stamps
	}
	before := read()
	state.TerminalScrollback = 10000
	state.Language = "en"    // this device's own: not a record
	state.SZOverwrite = true // replacing files in this download folder stays local
	if err := saveState(path, state); err != nil {
		t.Fatal(err)
	}
	after := read()
	var moved []string
	for key, stamp := range after {
		if before[key] != stamp {
			moved = append(moved, key.Kind+"/"+key.ID)
		}
	}
	if !reflect.DeepEqual(moved, []string{"setting/terminal_scrollback"}) {
		t.Fatalf("records that moved: %v", moved)
	}
}

func TestDeletingAnItemRemovesItsRecordAndLeavesTheOthersWhereTheyWere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.db")
	state := richState()
	if err := saveState(path, state); err != nil {
		t.Fatal(err)
	}
	state.Hosts = state.Hosts[1:] // Beta goes
	if err := saveState(path, state); err != nil {
		t.Fatal(err)
	}
	got, _, _ := loadState(path)
	if len(got.Hosts) != 1 || got.Hosts[0].ID != "host_a" || len(got.Snippets) != 3 {
		t.Fatalf("hosts %+v, %d snippets", got.Hosts, len(got.Snippets))
	}
}

// Two windows share one store. A window that has not heard of what the other
// added must not delete it when it saves, nor write over what the other changed.
func TestAWindowThatIsBehindDoesNotUndoTheOthersWork(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	first := newTestState(t, options)
	second := newTestState(t, options)

	first.hosts = append(first.hosts, Host{ID: 1, Label: "Added by first", Address: "first.example.com", User: "me", Port: 22})
	first.hosts[0].finish()
	first.save()

	second.terminalScrollback = 10000 // a different change, made without seeing the first
	second.save()

	saved, _, err := loadState(options.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Hosts) != 1 || saved.Hosts[0].Label != "Added by first" {
		t.Fatalf("the second window's save lost the first's host: %+v", saved.Hosts)
	}
	if saved.TerminalScrollback != 10000 {
		t.Fatalf("the second window's own change was not saved: %d", saved.TerminalScrollback)
	}
}

// A computer that has only ever run on its defaults has changed nothing, so it
// has nothing to claim; if it did, its defaults would outrank the settings of the
// computers that were set up before it.
func TestAFreshComputerWritesNoRecordsForItsDefaults(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	state := newTestState(t, options)
	state.save()
	records := func() []configstore.Record {
		store, err := configstore.Open(options.StatePath, configFormat)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		all, _ := store.Records()
		return all
	}
	if got := records(); len(got) != 0 {
		t.Fatalf("a computer on its defaults wrote %d records: %v", len(got), got)
	}

	state.terminalScrollback = 10000
	state.save()
	got := records()
	if len(got) != 1 || got[0].Kind != kindSetting || got[0].ID != "terminal_scrollback" {
		t.Fatalf("one changed setting made %v", got)
	}

	// Putting it back is a change too, and has to reach the other computers.
	state.terminalScrollback = scrollbackLines
	state.save()
	got = records()
	if len(got) != 1 || got[0].Deleted || !strings.Contains(string(got[0].Payload), "5000") {
		t.Fatalf("a setting put back to its default is %v", got)
	}
}

func benchHostsState(b *testing.B, count int) *State {
	b.Helper()
	options := freshOptions(b)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	state := newTestState(b, options)
	for index := 0; index < count; index++ {
		host := Host{ID: state.nextHostID, Label: "host " + strings.Repeat("x", index%7), Address: "h" + string(rune('a'+index%26)) + ".example.com", User: "me", Port: uint16(22 + index)}
		state.nextHostID++
		host.finish()
		state.hosts = append(state.hosts, host)
	}
	state.save()
	return state
}

// Saving happens on the window's thread after nearly every change, so what it
// costs when nothing shared changed (most saves) and when one host did matters.
func BenchmarkSaveNothingShared(b *testing.B) {
	state := benchHostsState(b, 300)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state.save()
	}
}

func BenchmarkSaveOneHostChanged(b *testing.B) {
	state := benchHostsState(b, 300)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state.hosts[10].Label = "renamed " + strings.Repeat("y", i%5)
		state.save()
	}
}

func TestChangedSavedFieldsRecognizesOneFieldChanges(t *testing.T) {
	previous := richState()
	current := richState()
	current.Hosts[1].Label = "renamed"
	changes := changedSavedFields(previous, current)
	if len(changes) != 1 || changes[0].name != "hosts" {
		t.Fatalf("host change = %+v", changes)
	}
	current = richState()
	current.Language = "en"
	changes = changedSavedFields(previous, current)
	if len(changes) != 1 || changes[0].name != "language" {
		t.Fatalf("setting change = %+v", changes)
	}
	current = richState()
	current.HostGroups[0].Collapsed = false
	changes = changedSavedFields(previous, current)
	if len(changes) != 1 || changes[0].name != "host_groups" {
		t.Fatalf("group view change = %+v", changes)
	}
	current = richState()
	current.Hosts[1].Label = "renamed"
	current.Language = "en"
	if changes = changedSavedFields(previous, current); len(changes) != 2 {
		t.Fatalf("mixed change = %+v", changes)
	}
}

func TestEmptySnippetGroupSurvivesSaveAndReload(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(t.TempDir(), "config.db")
	state := newTestState(t, options)
	if !state.createSnippetGroup("Ops/Deploy", "") {
		t.Fatal("createSnippetGroup failed")
	}

	// Verify it is stored as a shared snippet-group record synced with snippets.
	store, err := configstore.Open(options.StatePath, configFormat)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.Records()
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	foundRecord := false
	for _, record := range records {
		if record.Kind == "snippet-group" && record.ID == "Ops/Deploy" {
			foundRecord = true
			if cat, ok := recordSyncCategory(record.Kind); !ok || cat != syncCategorySnippets {
				t.Fatalf("snippet-group sync category = (%q, %v), want (%q, true)", cat, ok, syncCategorySnippets)
			}
		}
	}
	if !foundRecord {
		t.Fatalf("empty snippet group was not persisted as a shared snippet-group record: %+v", records)
	}

	reloaded := newTestState(t, options)
	if len(reloaded.snippets.list) != 0 {
		t.Fatalf("unexpected snippets after reload: %+v", reloaded.snippets.list)
	}
	if !reflect.DeepEqual(reloaded.snippets.customGroups, []string{"Ops/Deploy"}) {
		t.Fatalf("reloaded customGroups = %v, want [Ops/Deploy]", reloaded.snippets.customGroups)
	}
	if !reflect.DeepEqual(reloaded.snippets.groups, []string{"Ops", "Ops/Deploy"}) {
		t.Fatalf("reloaded groups = %v, want [Ops Ops/Deploy]", reloaded.snippets.groups)
	}
}

// Saving one setting is a single-field change; it should not walk the whole
// state. The host benchmark next to it covers the other common single-field
// change.
func BenchmarkSaveOneSettingChanged(b *testing.B) {
	state := benchHostsState(b, 300)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; b.Loop(); index++ {
		state.connectionTimeout = time.Duration(10+index%2) * time.Second
		state.save()
	}
}

// Moving a device-only value (the assistant panel width) should only rewrite
// this device's own JSON object, not the shared records.
func BenchmarkSaveOneDeviceValue(b *testing.B) {
	state := benchHostsState(b, 300)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; b.Loop(); index++ {
		state.ai.panelWidth = 300 + float32(index%2)
		state.save()
	}
}
