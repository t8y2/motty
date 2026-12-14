package workbench

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/i18n"
)

func TestSettingsModifiedFilterJumpsAndResetsSingleAndAll(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.Chinese)
	state.Click(hitSettings)

	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	pill, ok := hitByID(&canvas, hitSettingsModifiedFilter)
	if !ok {
		t.Fatal("modified-settings pill is missing from the category header")
	}
	if len(state.settings.modifiedItems) != 0 {
		t.Fatalf("fresh profile should have 0 modified items, got %+v", state.settings.modifiedItems)
	}

	state.tabNumbers = true
	state.sftpRenameOnClick = true
	state.cornerStyle = cornersSquare
	state.save()

	state.Click(hitSettingsModifiedFilter)
	if !state.settings.onlyModified {
		t.Fatal("clicking the modified pill did not enter the modified overview")
	}
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsModifiedJump.At(0)); !ok {
		t.Fatalf("modified overview painted no jump actions for %d items (pill was %q)", len(state.settings.modifiedItems), pill.Label)
	}

	// Resetting one item from the overview leaves the others intact.
	before := len(state.settings.modifiedItems)
	state.Click(hitSettingsModifiedReset.At(before - 1))
	state.ensureSettingsModifiedCache()
	if got := len(state.settings.modifiedItems); got != before-1 {
		t.Fatalf("single modified reset left %d items, want %d", got, before-1)
	}

	// Locating an item inside a collapsed advanced group leaves the overview,
	// switches category, auto-expands the advanced group and scrolls to it.
	for idx, item := range state.settings.modifiedItems {
		if item.key == "tab_numbers" {
			state.Click(hitSettingsModifiedJump.At(idx))
			break
		}
	}
	if state.settings.onlyModified || state.settingsCategory != settingsLayout || !state.settings.advOpen[settingsAdvLayout] {
		t.Fatalf("jump to modified advanced item: onlyModified=%v category=%d advOpen=%v",
			state.settings.onlyModified, state.settingsCategory, state.settings.advOpen[settingsAdvLayout])
	}

	// Resetting all returns every tracked modified setting to pristine defaults.
	state.Click(hitSettingsModifiedFilter)
	state.Click(hitSettingsModifiedResetAll)
	state.ensureSettingsModifiedCache()
	if len(state.settings.modifiedItems) != 0 || state.tabNumbers || state.sftpRenameOnClick || state.cornerStyle == cornersSquare {
		t.Fatalf("reset all left modified=%v tabNumbers=%v rename=%v corners=%v",
			state.settings.modifiedItems, state.tabNumbers, state.sftpRenameOnClick, state.cornerStyle)
	}
}

func TestSettingsSearchAutoExpandsAdvancedGroupsAndOpensContextualDrawers(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setLanguage(i18n.Chinese)

	// 1. Searching an item inside Terminal's bottom advanced group expands it on preview/open.
	searchSettings(t, state, state.messages.Tools.InputClickRow)
	if state.settings.count == 0 {
		t.Fatal("search did not find InputClickRow")
	}
	state.Click(hitSettingsResultList.At(0))
	if state.settingsCategory != settingsTerminal || !state.settings.advOpen[settingsAdvTerminal] {
		t.Fatalf("previewing advanced terminal result: category=%d advOpen=%v",
			state.settingsCategory, state.settings.advOpen[settingsAdvTerminal])
	}
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&canvas, size)
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsInputClick); !ok {
		t.Fatal("hitSettingsInputClick is still not painted after search auto-expanded Terminal advanced group")
	}

	// 2. Searching a sync content scope jumps to Backup & sync and opens the Sync Scope drawer on open.
	state.clearSettingsSearch()
	searchSettings(t, state, state.messages.Tools.SyncScopeSnippets)
	if state.settings.count == 0 {
		t.Fatal("search did not find SyncScopeSnippets")
	}
	state.Key(gfx.KeyEvent{Target: hitSettingsSearch, Key: gfx.KeyEnter})
	if state.settingsCategory != settingsBackup || !state.settings.syncScopeDrawerOpen {
		t.Fatalf("opening sync scope search result: category=%d drawer=%v",
			state.settingsCategory, state.settings.syncScopeDrawerOpen)
	}
	canvas.Reset()
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitSyncCategories.At(0)); !ok {
		t.Fatal("sync scope switches were not painted inside the right-hand drawer")
	}
}

func TestSettingsConditionalMasterSwitchesHideSubordinateControlsWhenOff(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.Click(hitSettings)
	size := gfx.Size{Width: 1400, Height: 2000}
	var canvas gfx.Canvas

	// Connection: SSH config sync file/now rows hidden when off; startup host picker hides when toggled off and returns when on.
	state.selectSettingsCategory(settingsConnection)
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsSSHSyncFile); ok {
		t.Fatal("SSH sync file chooser should be hidden while SSH sync is off")
	}
	if state.startupEnabled {
		state.Click(hitSettingsStartupEnable)
	}
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsStartupHosts); ok {
		t.Fatal("startup host picker should be hidden while startup connect is off")
	}
	state.Click(hitSettingsStartupEnable)
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsStartupHosts); !ok {
		t.Fatal("startup host picker did not appear when startup connect was enabled")
	}

	// Files: custom editor path row hidden unless custom editor is chosen.
	state.selectSettingsCategory(settingsFiles)
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitSettingsCustomEditorChoose); ok {
		t.Fatal("custom editor path row should be hidden while system/built-in editor is chosen")
	}

	// Shortcuts: Modified-only filter hides unmodified defaults and shows customized ones.
	state.selectSettingsCategory(settingsShortcuts)
	state.Click(hitShortcutFilterMod)
	canvas.Reset()
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitShortcutRowList.At(int(shortcutNewTab-1))); ok {
		t.Fatal("unmodified shortcut should be hidden while Modified-only filter is active")
	}
}

func TestSettingsAllCategoriesPaintCleanlyAcrossExpandedAndDrawerStates(t *testing.T) {
	world := newSettingsWorld(t, newLister("gpt-5", "claude-4"))
	state := world.state
	world.addOpenAI(t, "Gateway", "https://api.example.com/v1", "sk-test")
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "fetch", func() bool { return state.ai.cfg.fetch == nil })
	state.tabNumbers = true
	state.bg.set = true
	state.startupEnabled = true
	state.ai.settings.mcpEnabled = true
	state.save()

	for _, size := range []gfx.Size{{Width: 1400, Height: 900}, {Width: 720, Height: 640}} {
		for adv := settingsAdvGeneral; adv < settingsAdvCount; adv++ {
			state.settings.advOpen[adv] = true
		}
		state.settings.findExpanded = true
		for cat := settingsCategory(0); cat < settingsCategoryCount; cat++ {
			state.selectSettingsCategory(cat)
			if cat == settingsTerminal {
				state.schemeBrowserOpen = true
			}
			if cat == settingsConnection {
				state.settings.hostTagsDrawerOpen = true
			}
			if cat == settingsBackup {
				state.settings.syncScopeDrawerOpen = true
				state.settings.syncServiceMenuOpen = true
			}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			canvas.Reset()
			state.Paint(&canvas, size)
			state.schemeBrowserOpen = false
		}
		state.settings.onlyModified = true
		var modCanvas gfx.Canvas
		state.Paint(&modCanvas, size)
		state.settings.onlyModified = false
	}

	// Verify inline Host Tag quick-add works in place without popping a modal,
	// while an empty inline field still opens the traditional add-tag form.
	state.selectSettingsCategory(settingsConnection)
	state.settings.hostTagsDrawerOpen = true
	state.settings.hostTagInput.Insert("灰度")
	state.Click(hitHostTagAddHits)
	if state.modal != modalNone {
		t.Fatalf("inline quick-add unexpectedly opened modal %v", state.modal)
	}
	foundGray := false
	for _, entry := range state.hostTagInventory() {
		if entry.name == "灰度" {
			foundGray = true
			break
		}
	}
	if !foundGray || state.settings.hostTagInput.String() != "" {
		t.Fatalf("inline quick-add did not save tag or clear input: inventory=%v input=%q",
			state.hostTagInventory(), state.settings.hostTagInput.String())
	}

	// Verify Sync Scope inline Enable-All button restores disabled scopes in one click.
	state.selectSettingsCategory(settingsBackup)
	state.settings.syncScopeDrawerOpen = true
	state.Click(hitSyncCategories.At(0))
	if state.syncScope.allows(syncCategories[0]) {
		t.Fatal("toggling first sync category did not disable it")
	}
	var syncCanvas gfx.Canvas
	state.Paint(&syncCanvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&syncCanvas, hitSyncScopeEnableAll); !ok {
		t.Fatal("Enable-All button should appear when sync scope panel is expanded with disabled items")
	}
	state.Click(hitSyncScopeEnableAll)
	if !state.syncScope.allows(syncCategories[0]) {
		t.Fatal("Enable-All button did not re-enable all sync scopes")
	}

	// Verify Settings secondary modals paint cleanly under strict -tags dev checks.
	openers := []func(){
		state.openSidebarSettings,
		func() { state.openToolbarSettings(toolbarTerminal) },
		state.openSFTPColumnSettings,
		state.openOutboundProxyDialog,
		func() { state.openProxyProfileDialog("") },
		state.openIconColorPicker,
	}
	for _, open := range openers {
		open()
		var dialogCanvas gfx.Canvas
		state.Paint(&dialogCanvas, gfx.Size{Width: 1400, Height: 900})
		state.closeModal()
	}
}

func TestEverySavedStatePreferenceIsCoveredByModifiedOverview(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	index := savedFieldIndex()

	tracked := map[string]string{}
	for _, spec := range state.modifiedSavedStateSpecs() {
		if len(spec.keys) == 0 {
			t.Fatalf("modified spec %q has no savedState keys", spec.label)
		}
		for _, key := range spec.keys {
			if _, ok := index[key]; !ok {
				t.Errorf("modified spec %q references unknown savedState key %q", spec.label, key)
			}
			if prev, dup := tracked[key]; dup {
				t.Errorf("savedState key %q is claimed by both %q and %q", key, prev, spec.label)
			}
			tracked[key] = spec.label
		}
	}

	// Decomposed composite preference fields handled directly in computeModifiedSettings.
	decomposed := map[string]bool{
		"toolbars":          true,
		"application_theme": true,
		"shortcuts":         true,
	}

	// 1. Every field reset by any category's Restore Defaults button must be
	// tracked in the Modified overview.
	for cat := settingsCategory(0); cat < settingsCategoryCount; cat++ {
		defaults, ok := settingsDefaultsFor(cat)
		if !ok {
			continue
		}
		for _, field := range defaults.fields {
			if _, ok := tracked[field]; !ok && !decomposed[field] {
				t.Errorf("category %d Restore Defaults field %q is missing from computeModifiedSettings", cat, field)
			}
		}
	}

	// 2. Every JSON key on savedState must be explicitly accounted for: either
	// tracked in Modified or documented here as user entity data, window/view
	// geometry, or a read-only legacy migration field.
	nonPreferenceKeys := map[string]bool{
		// Schema versions & read-only legacy migration fields.
		"version": true, "shortcut_version": true, "shortcut_defaults_generation": true,
		"container_prefer_bash": true, "host_catalog_version": true, "text_scale": true, "sftp_panel_side": true, "highlight_builtin": true,

		// User entity records, credentials, and collections (not preference defaults).
		"hosts": true, "host_groups": true, "hidden_host_tags": true, "custom_host_tags": true,
		"identity_files": true, "credentials": true, "proxy_profiles": true, "outbound_proxy": true,
		"forwards": true, "forward_bind_addresses": true, "proxies": true,
		"snippets": true, "snippet_groups": true, "snippet_shortcuts": true,
		"autofill_rules": true, "highlights": true, "custom_schemes": true,
		"notes": true, "note_folders": true, "sftp_bookmarks": true, "sftp_local_bookmarks": true,
		"workspace_templates": true, "sync": true, "ai_providers": true, "ai_cli_providers": true,
		"agent_hosts": true, "proxy_command_approvals": true, "jms_handler_previous": true,

		// Window/panel geometry, open sessions, and per-view runtime state outside Settings.
		"window_x": true, "window_y": true, "window_width": true, "window_height": true, "window_maximized": true,
		"sessions": true, "active_session": true, "workspace": true, "deck": true, "workspace_layouts": true,
		"recent_connect_sort": true, "recent_connections": true, "local_shells_expanded": true, "last_local_directory": true,
		"monitor_panels": true, "monitor_active": true, "monitor_panel_width": true,
		"vertical_tabs_width": true, "ai_panel_width": true, "ai_composer_height": true,
		"sftp_panel_width": true, "panel_docks": true,
		"terminal_find_history": true, "desktop_fullscreen_bar_auto_hide": true, "desktop_fullscreen_bar_dock": true,
		"desktop_fullscreen_bar_x": true, "desktop_fullscreen_bar_y": true,
		"sftp_hidden_off": true, "sftp_local_show_hidden": true, "sftp_transfer_filter": true,
		"notes_view": true, "note_sidebars": true, "session_logs_view": true,
		"host_view": true, "host_order": true, "hidden_host_fields": true, "host_side_width": true,
		"host_tree_open": true, "hosts_panel_detailed": true, "hosts_panel_open": true, "hosts_panel_width": true,
		"mux_panel_open": true, "mux_panel_width": true, "mux_kind": true,
		"host_privacy": true, "host_privacy_show_name": true, "host_privacy_show_address": true, "host_privacy_show_user": true,
		"commands_shown": true, "commands_side": true, "commands_sidebar_left": true,
		"commands_hidden_groups": true, "commands_collapsed_groups": true, "commands_sort": true,
		"commands_width": true, "commands_rows": true,
		"local_proxy_port": true, "tray_hint_shown": true, "update_skipped": true,
	}

	savedType := reflect.TypeFor[savedState]()
	for i := range savedType.NumField() {
		name, _, _ := strings.Cut(savedType.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		_, isTracked := tracked[name]
		isDecomposed := decomposed[name]
		isNonPref := nonPreferenceKeys[name]
		count := 0
		if isTracked {
			count++
		}
		if isDecomposed {
			count++
		}
		if isNonPref {
			count++
		}
		if count == 0 {
			t.Errorf("savedState field %q is neither tracked in computeModifiedSettings nor classified in nonPreferenceKeys", name)
		} else if count > 1 {
			t.Errorf("savedState field %q is classified in multiple sets (tracked=%v decomposed=%v nonPref=%v)",
				name, isTracked, isDecomposed, isNonPref)
		}
	}
}

func TestModifiedResetAllRollsBackOnAIWriteFailure(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	if !state.aiPut(aiHistorySetting, "off") || !state.aiPut("ai.redact", "off") {
		t.Fatal(state.ai.cfg.notice)
	}
	state.sync.url = "https://dav.example.com/motty"
	state.sync.manual = true
	shortcut := keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeyF9}
	state.shortcuts.bind(shortcutNewTab, shortcut)
	state.save()
	state.Click(hitSettingsModifiedFilter)
	before := world.changed

	db, err := sql.Open("sqlite", world.options.AIStorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_second_reset BEFORE UPDATE ON settings
		WHEN EXISTS (SELECT 1 FROM settings WHERE key IN ('ai.history', 'ai.redact') AND value = 'on')
		BEGIN SELECT RAISE(ABORT, 'second reset failed'); END`); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSettingsModifiedResetAll)
	if !state.sync.manual || state.shortcuts.chords.Chord(shortcutNewTab) != shortcut {
		t.Error("failed reset changed sync or shortcuts")
	}
	if world.changed != before || state.ai.settings.keepHistory || state.ai.settings.redact {
		t.Error("failed reset published a partial AI settings change")
	}
	for _, key := range []string{aiHistorySetting, "ai.redact"} {
		if got, found, err := state.ai.store.Setting(key); err != nil || !found || got != "off" {
			t.Errorf("%s after failed reset = %q, found=%v, err=%v", key, got, found, err)
		}
	}
	if !state.settings.onlyModified || len(state.fileNotices.items) != 1 || state.fileNotices.items[0].detail != state.messages.ActionFeedback.ChangeSaveFailed {
		t.Error("the Modified overview did not report the failed reset")
	}
	if _, err := db.Exec(`DROP TRIGGER fail_second_reset`); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSettingsModifiedResetAll)
	if world.changed != before+1 || !state.ai.settings.keepHistory || !state.ai.settings.redact || state.sync.manual || state.settings.onlyModified {
		t.Error("retry did not apply the complete reset with one AI settings notification")
	}
}

func TestEveryModifiedSettingDetectsLocatesMatchingRowAndResets(t *testing.T) {
	newConfiguredState := func(t *testing.T) *State {
		t.Helper()
		opts := freshOptions(t)
		opts.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
		opts.SetTrayIcon = func(bool) {}
		opts.StatusArea = func() bool { return true }
		opts.NewWindow = func() error { return nil }
		opts.D3D11Renderer = true
		opts.Invalidate = func() {}
		s := newTestState(t, opts)
		s.setLanguage(i18n.Chinese)
		s.Click(hitSettings)
		s.ensureSettingsModifiedCache()
		if len(s.settings.modifiedItems) != 0 {
			t.Fatalf("expected 0 modified items at start, got %+v", s.settings.modifiedItems)
		}
		return s
	}

	verifyDetectLocateAndReset := func(t *testing.T, state *State, wantKey string, cleanup func(*State)) gfx.Rect {
		t.Helper()
		state.markSettingsModifiedDirty()
		state.Click(hitSettingsModifiedFilter)
		if !state.settings.onlyModified {
			state.settings.onlyModified = true
		}
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1400, Height: 1200}
		state.Paint(&canvas, size)

		idx := -1
		for i, item := range state.settings.modifiedItems {
			if item.key == wantKey {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("modified item %q was not detected; items=%+v", wantKey, state.settings.modifiedItems)
		}
		target := state.settings.modifiedItems[idx]
		if target.label == "" || target.anchor == "" {
			t.Fatalf("modified item %q has empty label=%q or anchor=%q", wantKey, target.label, target.anchor)
		}

		// Locate jumps to the owning category, expands any collapsed group, and
		// matches an actual painted row/group box on that page.
		state.Click(hitSettingsModifiedJump.At(idx))
		if state.settings.onlyModified || state.settingsCategory != target.category {
			t.Fatalf("locate %q: onlyModified=%v category=%v want=%v",
				wantKey, state.settings.onlyModified, state.settingsCategory, target.category)
		}
		canvas.Reset()
		state.Paint(&canvas, size)
		canvas.Reset()
		state.Paint(&canvas, size)
		if !state.settings.declared.located {
			t.Fatalf("locate %q (category %v) failed to match anchor %q on painted page",
				wantKey, target.category, target.anchor)
		}
		locatedRect := state.settings.declared.locateBox.Rect()
		if locatedRect.Width <= 0 || locatedRect.Height <= 0 {
			t.Fatalf("locate %q matched empty box %+v for anchor %q", wantKey, locatedRect, target.anchor)
		}

		// Reset restores the item to its default and removes it from Modified.
		state.Click(hitSettingsModifiedFilter)
		canvas.Reset()
		state.Paint(&canvas, size)
		resetIdx := -1
		for i, item := range state.settings.modifiedItems {
			if item.key == wantKey {
				resetIdx = i
				break
			}
		}
		if resetIdx < 0 {
			t.Fatalf("modified item %q disappeared before reset", wantKey)
		}
		state.Click(hitSettingsModifiedReset.At(resetIdx))
		if cleanup != nil {
			cleanup(state)
		}
		state.markSettingsModifiedDirty()
		state.ensureSettingsModifiedCache()
		for _, item := range state.settings.modifiedItems {
			if item.key == wantKey {
				t.Fatalf("resetting %q left it modified: %+v", wantKey, item)
			}
		}
		return locatedRect
	}

	// Explicit regression for the two review items:
	// 1) terminal_input_click_off appears, locates InputClickRow under Terminal advanced, and resets.
	// 2) close_action anchors to GeneralClose rather than GeneralTrayIcon.
	t.Run("review_regressions", func(t *testing.T) {
		state := newConfiguredState(t)
		state.terminalInputClickOff = true
		state.save()
		verifyDetectLocateAndReset(t, state, "terminal_input_click_off", nil)
		if state.terminalInputClickOff {
			t.Fatal("terminalInputClickOff was not reset to false")
		}

		state.trayIconOff = true
		state.save()
		trayRect := verifyDetectLocateAndReset(t, state, "tray_icon_off", nil)

		state.closeAction = pickOther(state.closeAction, settingsCloseChoices[:])
		state.save()
		state.markSettingsModifiedDirty()
		state.ensureSettingsModifiedCache()
		if len(state.settings.modifiedItems) != 1 || state.settings.modifiedItems[0].anchor != state.messages.Tools.GeneralClose {
			t.Fatalf("close_action anchor = %+v, want %q", state.settings.modifiedItems, state.messages.Tools.GeneralClose)
		}
		closeRect := verifyDetectLocateAndReset(t, state, "close_action", nil)
		if closeRect.Y <= trayRect.Y {
			t.Fatalf("close_action located at Y=%v, expected below tray_icon_off Y=%v", closeRect.Y, trayRect.Y)
		}

		// When the platform has no status area, close_action falls back to the
		// GeneralLifecycleGroup header so Locate still highlights a painted target.
		noTray := newTestState(t, freshOptions(t))
		noTray.setLanguage(i18n.Chinese)
		noTray.Click(hitSettings)
		noTray.closeAction = pickOther(noTray.closeAction, settingsCloseChoices[:])
		noTray.save()
		verifyDetectLocateAndReset(t, noTray, "close_action", nil)
	})

	// Exhaustively exercise every spec in modifiedSavedStateSpecs().
	probe := newConfiguredState(t)
	specs := probe.modifiedSavedStateSpecs()
	mutators := map[string]struct {
		apply   func(t *testing.T, s *State)
		cleanup func(s *State)
	}{
		"language":             {apply: func(_ *testing.T, s *State) { s.languageChosen = true; s.setLanguage(i18n.English) }},
		"tray_icon_off":        {apply: func(_ *testing.T, s *State) { s.trayIconOff = !s.trayIconOff }},
		"close_action":         {apply: func(_ *testing.T, s *State) { s.closeAction = pickOther(s.closeAction, settingsCloseChoices[:]) }},
		"keep_windows_on_exit": {apply: func(_ *testing.T, s *State) { s.keepWindows = pickOther(s.keepWindows, settingsKeepWindowsChoices[:]) }},
		"close_window_confirm": {apply: func(_ *testing.T, s *State) { s.closeWindowConfirmOff = true }},
		"relaunch_action": {apply: func(_ *testing.T, s *State) {
			s.relaunchAction = pickOther(s.relaunchAction, settingsRelaunchChoices[:])
		}},
		"d3d11_low_memory_uploads": {apply: func(_ *testing.T, s *State) { s.d3d11LowMemoryUploads = true }},
		"terminal_only":            {apply: func(_ *testing.T, s *State) { s.terminalOnly = true }},
		"tab_orientation": {apply: func(_ *testing.T, s *State) {
			s.tabOrientation = pickOther(s.tabOrientation, settingsTabOrientationChoices[:])
		}},
		"horizontal_tab_width_mode": {apply: func(_ *testing.T, s *State) { s.setHorizontalTabWidthMode(tabWidthUniform) }},
		"horizontal_tab_width":      {apply: func(_ *testing.T, s *State) { s.horizontalTabWidth = 220 }},
		"vertical_tabs_auto_hide":   {apply: func(_ *testing.T, s *State) { s.verticalTabs.autoHide = true }},
		"vertical_tabs_grouping":    {apply: func(_ *testing.T, s *State) { s.verticalTabs.grouping = true }},
		"tab_title_mode":            {apply: func(_ *testing.T, s *State) { s.tabTitleMode = pickOther(s.tabTitleMode, settingsTabTitleChoices[:]) }},
		"tab_double_click": {apply: func(_ *testing.T, s *State) {
			s.tabDoubleClick = pickOther(s.tabDoubleClick, settingsTabDoubleClickChoices[:])
		}},
		"hidden_nav": {apply: func(_ *testing.T, s *State) { s.appNavigation.hide = true }},
		"terminal_toolbar_position": {apply: func(_ *testing.T, s *State) {
			s.terminalToolbarPosition = pickOther(s.terminalToolbarPosition, settingsToolbarPositionChoices[:])
		}},
		"rdp_floating_hosts":         {apply: func(_ *testing.T, s *State) { s.rdpFloatingHosts = true }},
		"terminal_toolbar_size":      {apply: func(_ *testing.T, s *State) { s.terminalToolbarSize = terminalToolbarLarge }},
		"tab_numbers":                {apply: func(_ *testing.T, s *State) { s.tabNumbers = true }},
		"workspace_max_panes":        {apply: func(_ *testing.T, s *State) { s.workspaceMaxPanes = 8 }},
		"background_output_alerts":   {apply: func(_ *testing.T, s *State) { s.backgroundOutputAlerts = true }},
		"toast_position":             {apply: func(_ *testing.T, s *State) { s.toastPlacement = toastBottomLeft }},
		"theme":                      {apply: func(_ *testing.T, s *State) { s.chooseAppearanceMode(appearancePinnedLight) }},
		"appearance_follow_terminal": {apply: func(_ *testing.T, s *State) { s.appearanceFollowTerminal = true }},
		"corners":                    {apply: func(_ *testing.T, s *State) { s.cornerStyle = pickOther(s.cornerStyle, settingsCornerChoices[:]) }},
		"icon_color":                 {apply: func(_ *testing.T, s *State) { s.setIconColor(iconBlue) }},
		"interface_text_size":        {apply: func(_ *testing.T, s *State) { s.interfaceTextSize = 16 }},
		"interface_font":             {apply: func(_ *testing.T, s *State) { s.uiFont.family = "Menlo" }},
		"terminal_scheme":            {apply: func(_ *testing.T, s *State) { s.terminalSchemes[appearanceDark] = "dracula" }},
		"terminal_transparency":      {apply: func(_ *testing.T, s *State) { s.terminalTransparency.Value = 25 }},
		"background": {apply: func(t *testing.T, s *State) {
			if err := os.MkdirAll(filepath.Dir(s.backgroundPath()), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(s.backgroundPath(), []byte("bg"), 0o644); err != nil {
				t.Fatal(err)
			}
			s.bg.set = true
			s.bg.name = "demo.png"
		}},
		"terminal_font_family":         {apply: func(_ *testing.T, s *State) { s.fonts.family = "Monaco" }},
		"terminal_font_size":           {apply: func(_ *testing.T, s *State) { s.terminalFontSize = 18 }},
		"terminal_line_height_percent": {apply: func(_ *testing.T, s *State) { s.terminalLineHeight.Value = 135 }},
		"terminal_ligatures_off":       {apply: func(_ *testing.T, s *State) { s.terminalLigaturesOff = true }},
		"terminal_padding":             {apply: func(_ *testing.T, s *State) { s.terminalPad = pickOther(s.terminalPad, settingsPaddingChoices[:]) }},
		"terminal_cursor_steady":       {apply: func(_ *testing.T, s *State) { s.terminalCursorSteady = true }},
		"terminal_cursor": {apply: func(_ *testing.T, s *State) {
			s.terminalCursorStyle = pickOther(s.terminalCursorStyle, settingsCursorStyleChoices[:])
		}},
		"terminal_cursor_thickness": {apply: func(_ *testing.T, s *State) {
			s.terminalCursorThickness = pickOther(s.terminalCursorThickness, settingsCursorThicknessChoices[:])
		}},
		"terminal_copy_on_select":      {apply: func(_ *testing.T, s *State) { s.terminalCopyOnSelect = true }},
		"terminal_right_click_paste":   {apply: func(_ *testing.T, s *State) { s.terminalRightClickPaste = true }},
		"terminal_paste_confirm_off":   {apply: func(_ *testing.T, s *State) { s.pasteConfirmOff = true }},
		"terminal_paste_line_delay_ms": {apply: func(_ *testing.T, s *State) { s.pasteLineDelayMS = 35 }},
		"local_start":                  {apply: func(_ *testing.T, s *State) { s.localStart = pickOther(s.localStart, settingsLocalStartChoices[:]) }},
		"local_shell":                  {apply: func(_ *testing.T, s *State) { s.localShell = "/bin/sh" }},
		"command_completion_mode": {apply: func(_ *testing.T, s *State) {
			s.setCompletionMode(pickOther(s.completionMode(), settingsCompletionChoices[:]))
		}},
		"command_history":         {apply: func(_ *testing.T, s *State) { s.history.on = !s.history.on }},
		"highlight_off":           {apply: func(_ *testing.T, s *State) { s.highlighting.off = true }},
		"terminal_close_confirm":  {apply: func(_ *testing.T, s *State) { s.closeConfirmOff = true }},
		"terminal_find":           {apply: func(_ *testing.T, s *State) { s.terminalFindPrefs.Opacity = 65 }},
		"terminal_scrollback":     {apply: func(_ *testing.T, s *State) { s.terminalScrollback = 12000 }},
		"terminal_font_fallbacks": {apply: func(_ *testing.T, s *State) { s.fonts.fallbacks = []string{"Menlo"} }},
		"terminal_intense": {apply: func(_ *testing.T, s *State) {
			s.terminalIntense = pickOther(s.terminalIntense, settingsIntenseChoices[:])
		}},
		"terminal_gutter": {apply: func(_ *testing.T, s *State) { s.terminalGutter = pickOther(s.terminalGutter, settingsGutterChoices[:]) }},
		"terminal_scrollbar_size": {apply: func(_ *testing.T, s *State) {
			s.terminalScrollbarSize = pickOther(s.terminalScrollbarSize, settingsScrollbarSizeChoices[:])
		}},
		"terminal_cursor_program": {apply: func(_ *testing.T, s *State) { s.terminalCursorProgram = true }},
		"terminal_clipboard": {apply: func(_ *testing.T, s *State) {
			s.terminalClipboard = pickOther(s.terminalClipboard, settingsClipboardChoices[:])
		}},
		"terminalOption":           {apply: func(_ *testing.T, s *State) { s.terminalOption = pickOther(s.terminalOption, settingsOptionChoices[:]) }},
		"terminal_word_separators": {apply: func(_ *testing.T, s *State) { s.terminalWordSeparators = ":/." }},
		"network_proxy": {apply: func(_ *testing.T, s *State) {
			s.networkProxy = pickOther(s.networkProxy, settingsNetworkProxyChoices[:])
		}},
		"terminal_input_click_off":     {apply: func(_ *testing.T, s *State) { s.terminalInputClickOff = true }},
		"terminal_link_plain_click":    {apply: func(_ *testing.T, s *State) { s.terminalLinkPlainClick = true }},
		"terminal_paste_image":         {apply: func(_ *testing.T, s *State) { s.pasteImageOff = true }},
		"command_tab_cycle":            {apply: func(_ *testing.T, s *State) { s.history.tabCycle = !s.history.tabCycle }},
		"command_accept_hint_off":      {apply: func(_ *testing.T, s *State) { s.history.acceptHintOff = true }},
		"local_startup_commands":       {apply: func(_ *testing.T, s *State) { s.localStartupCommands = map[string]string{"/bin/zsh": "echo hi"} }},
		"terminal_password_hint":       {apply: func(_ *testing.T, s *State) { s.passwordHintOff = true }},
		"container_shell_mode":         {apply: func(_ *testing.T, s *State) { s.containerShellMode = containerShellBash }},
		"container_shell_command":      {apply: func(_ *testing.T, s *State) { s.containerShellCommand = "bash -l" }},
		"number_duplicate_tabs":        {apply: func(_ *testing.T, s *State) { s.numberDuplicateTabs = !s.numberDuplicateTabs }},
		"animations_off":               {apply: func(_ *testing.T, s *State) { s.animationsOff = !s.animationsOff }},
		"linux_ssh_bottom_rows":        {apply: func(_ *testing.T, s *State) { s.terminalBottomRows = 2 }},
		"output_log_timestamp":         {apply: func(_ *testing.T, s *State) { s.outputLogTimestamp = outputLogTimeSeconds }},
		"terminal_blur":                {apply: func(_ *testing.T, s *State) { s.terminalBlur.Value = 25 }},
		"sftp_default_sort":            {apply: func(_ *testing.T, s *State) { s.sftpDefaultSort = 1 }},
		"sftp_local_double_click":      {apply: func(_ *testing.T, s *State) { s.sftpLocalDoubleClick = localDoubleClickUpload }},
		"sz_overwrite":                 {apply: func(_ *testing.T, s *State) { s.szOverwrite = !s.szOverwrite }},
		"desktop_command_ctrl_off":     {apply: func(_ *testing.T, s *State) { s.desktopCommandCtrlOff = !s.desktopCommandCtrlOff }},
		"global_toggle_shortcut":       {apply: func(_ *testing.T, s *State) { s.setGlobalToggleChord(keymap.Chord{}) }},
		"terminal_show_latency":        {apply: func(_ *testing.T, s *State) { s.terminalShowLatency = true }},
		"terminal_bell_off":            {apply: func(_ *testing.T, s *State) { s.terminalBellOff = true }},
		"terminal_notifications":       {apply: func(_ *testing.T, s *State) { s.notifyOff = true }},
		"default_ssh_username":         {apply: func(_ *testing.T, s *State) { s.defaultSSHUsername = "ops" }},
		"default_ssh_port":             {apply: func(_ *testing.T, s *State) { s.defaultSSHPort = 2222 }},
		"connection_timeout_seconds":   {apply: func(_ *testing.T, s *State) { s.connectionTimeout = 45 * time.Second }},
		"connection_keepalive_seconds": {apply: func(_ *testing.T, s *State) { s.connectionKeepAlive = 0 }},
		"connection_reconnect": {apply: func(_ *testing.T, s *State) {
			s.connectionReconnect = pickOther(s.connectionReconnect, settingsReconnectChoices[:])
		}},
		"connection_debug_log": {apply: func(_ *testing.T, s *State) { s.setSSHDebugLog(true) }},
		"close_on_end":         {apply: func(_ *testing.T, s *State) { s.closeOnEnd = pickOther(s.closeOnEnd, settingsCloseOnEndChoices[:]) }},
		"restore_connect": {apply: func(_ *testing.T, s *State) {
			s.restoreConnect = pickOther(s.restoreConnect, settingsRestoreChoices[:])
		}},
		"startup_disabled":        {apply: func(_ *testing.T, s *State) { s.startupEnabled = false }},
		"startup_local":           {apply: func(_ *testing.T, s *State) { s.startupLocal = !s.startupLocal }},
		"startup_reuse":           {apply: func(_ *testing.T, s *State) { s.startupReuse = true }},
		"ssh_agent":               {apply: func(_ *testing.T, s *State) { s.sshAgent = agentChoiceFromSaved("1password", "") }},
		"share_connections":       {apply: func(_ *testing.T, s *State) { s.shareConnections = shareConnectionsOff }},
		"ssh_browser":             {apply: func(_ *testing.T, s *State) { s.sshBrowser = "chrome" }},
		"sftp_panel_auto_open":    {apply: func(_ *testing.T, s *State) { s.sftpPanelAutoOpen = true }},
		"sftp_follow":             {apply: func(_ *testing.T, s *State) { s.sftpFollowOff = true }},
		"sftp_terminal_follow":    {apply: func(_ *testing.T, s *State) { s.sftpTerminalFollow = true }},
		"sftp_window_order":       {apply: func(_ *testing.T, s *State) { s.sftpWindowOrder = sftpRemoteLeft }},
		"sftp_open_mode":          {apply: func(_ *testing.T, s *State) { s.sftpOpenMode = sftpOpenTab }},
		"sftp_directory_tree":     {apply: func(_ *testing.T, s *State) { s.sftpDirectoryTree = !s.sftpDirectoryTree }},
		"default_editor":          {apply: func(_ *testing.T, s *State) { s.defaultEditor = editorCustom }},
		"custom_editor_path":      {apply: func(_ *testing.T, s *State) { s.customEditorPath = "/usr/bin/vim" }},
		"sftp_download_directory": {apply: func(t *testing.T, s *State) { s.sftpDownloadDirectory = t.TempDir() }},
		"terminal_receive_quiet": {
			apply: func(t *testing.T, s *State) {
				s.sftpDownloadDirectory = t.TempDir()
				s.terminalReceiveQuiet = true
			},
			cleanup: func(s *State) { s.sftpDownloadDirectory = "" },
		},
		"sftp_rename_on_click": {apply: func(_ *testing.T, s *State) { s.sftpRenameOnClick = true }},
		"sftp_parallel":        {apply: func(_ *testing.T, s *State) { s.sftpParallel = 1 }},
		"sftp_path_input":      {apply: func(_ *testing.T, s *State) { s.sftpPathInput = !s.sftpPathInput }},
		"sftp_columns": {apply: func(_ *testing.T, s *State) {
			s.sftpColumns.setEnabled(sftpColumnOwner, !s.sftpColumns.enabled(sftpColumnOwner))
		}},
		"file_preview_mb":             {apply: func(_ *testing.T, s *State) { s.filePreviewMB = 12 }},
		"sftp_transfer_auto_open_off": {apply: func(_ *testing.T, s *State) { s.sftpTransferAutoOpenOff = true }},
		"sftp_clear_uploads":          {apply: func(_ *testing.T, s *State) { s.sftpClearCompleted = true }},
		"sftp_download_by_host_date":  {apply: func(_ *testing.T, s *State) { s.sftpDownloadByHostDate = true }},
		"sftp_keep_times":             {apply: func(_ *testing.T, s *State) { s.sftpKeepTimesOff = true }},
		"agent_host_mode":             {apply: func(_ *testing.T, s *State) { s.agentHostMode = pickOther(s.agentHostMode, agentHostModeChoices[:]) }},
		"session_logs_off":            {apply: func(_ *testing.T, s *State) { s.sessionLogsOff = true }},
		"sync_excluded":               {apply: func(_ *testing.T, s *State) { s.syncScope = s.syncScope.toggled(syncCategoryNotes) }},
		"terminal_shortcut_priority":  {apply: func(_ *testing.T, s *State) { s.terminalShortcutPriority = true }},
		"update_source": {apply: func(_ *testing.T, s *State) {
			s.update.source = pickOther(s.update.source, settingsUpdateSourceChoices[:])
		}},
		"update_check": {apply: func(_ *testing.T, s *State) { s.updateAtStart = !s.updateAtStart }},
	}

	for _, spec := range specs {
		key := spec.keys[0]
		m, ok := mutators[key]
		if !ok {
			t.Fatalf("missing regression mutator for modifiedSavedStateSpecs entry %q", key)
		}
		t.Run("saved_"+key, func(t *testing.T) {
			state := newConfiguredState(t)
			m.apply(t, state)
			verifyDetectLocateAndReset(t, state, key, m.cleanup)
		})
	}

	// Decomposed & external preference stores: Toolbars, ApplicationTheme,
	// Cloud Sync auto-sync, Shortcuts, and AI/MCP preferences.
	aiCases := []struct{ item, key, value string }{
		{"ai:auto_up_to", "ai.auto_up_to", "medium"},
		{"ai:send_key", "ai.send_key", "ctrl-enter"},
		{"ai:keep_history", "ai.history", "off"},
		{"ai:max_steps", "ai.max_steps", "45"},
		{"ai:max_targets", "ai.max_targets", "5"},
		{"ai:context_lines", "ai.context_lines", "120"},
		{"ai:attachment_text_mib", "ai.attachment_text_mib", "8"},
		{"ai:redact", "ai.redact", "off"},
		{"ai:mcp_enabled", "ai.mcp.enabled", "on"},
		{"ai:mcp_port", "ai.mcp.fixed_port", "18999"},
		{"ai:mcp_mode", "ai.mcp.mode", "ask"},
		{"ai:agent_mode", "ai.mcp.stdio.mode", "ask"},
	}
	for _, setting := range aiCases {
		t.Run(setting.key, func(t *testing.T) {
			state := newConfiguredState(t)
			if !state.aiPut(setting.key, setting.value) {
				t.Fatal(state.ai.cfg.notice)
			}
			verifyDetectLocateAndReset(t, state, setting.item, nil)
			state.reloadAISettings()
			if got := state.ai.settings; got != defaultAISettings() {
				t.Fatalf("AI settings after reloading %s: %+v", setting.key, got)
			}
		})
	}

	t.Run("decomposed_and_external_preferences", func(t *testing.T) {
		state := newConfiguredState(t)

		// Toolbars
		entries := state.toolbars.customize(toolbarWindow)
		entries[0].Enabled = !entries[0].Enabled
		verifyDetectLocateAndReset(t, state, "toolbars:0", nil)

		// ApplicationTheme opacity & custom colors
		op := 75
		state.applicationTheme.Opacity = &op
		verifyDetectLocateAndReset(t, state, "application_theme:opacity", nil)

		state.chooseAppearanceMode(appearanceCustom)
		state.applicationTheme.Colors = map[string]string{"accent": "#3B82F6"}
		verifyDetectLocateAndReset(t, state, "application_theme:colors", func(s *State) {
			s.chooseAppearanceMode(appearancePinnedDark)
		})

		// Sync auto-sync manual flag
		state.sync.url = "https://dav.example.com/motty"
		state.sync.manual = true
		verifyDetectLocateAndReset(t, state, "sync:manual", func(s *State) {
			s.sync = syncState{}
		})

		// Tab-number modifier & general keyboard shortcut
		state.setTabNumberModifier(hitSettingsTabNumbersAlt)
		verifyDetectLocateAndReset(t, state, "shortcut:tab_number", nil)

		state.shortcuts.bind(shortcutNewTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeyF9})
		verifyDetectLocateAndReset(t, state, "shortcut:"+strconv.Itoa(int(shortcutNewTab)), nil)

		// Steady-state paint allocations remain 0 once warm.
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1400, Height: 900}
		state.Paint(&canvas, size)
		allocs := testing.AllocsPerRun(50, func() {
			canvas.Reset()
			state.Paint(&canvas, size)
		})
		if allocs != 0 {
			t.Fatalf("steady-state Settings paint allocated %.2f times per frame, want 0", allocs)
		}
	})

	t.Run("bulk_reset_all_across_every_store", func(t *testing.T) {
		state := newConfiguredState(t)
		state.terminalInputClickOff = true
		state.closeAction = pickOther(state.closeAction, settingsCloseChoices[:])
		state.horizontalTabWidth = 220
		state.terminalToolbarPosition = pickOther(state.terminalToolbarPosition, settingsToolbarPositionChoices[:])
		state.applyTerminalToolbarPosition()
		state.terminalToolbarSize = terminalToolbarLarge
		winEntries := state.toolbars.customize(toolbarWindow)
		winEntries[0].Enabled = !winEntries[0].Enabled
		termEntries := state.toolbars.customize(toolbarTerminal)
		termEntries[0].Enabled = !termEntries[0].Enabled
		state.chooseAppearanceMode(appearanceCustom)
		op := 75
		state.applicationTheme.Opacity = &op
		state.applicationTheme.Colors = map[string]string{"accent": "#3B82F6"}
		if err := os.MkdirAll(filepath.Dir(state.backgroundPath()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(state.backgroundPath(), []byte("bg"), 0o644); err != nil {
			t.Fatal(err)
		}
		state.bg.set, state.bg.name = true, "demo.png"
		state.sync.url = "https://dav.example.com/motty"
		state.sync.manual = true
		state.syncScope = state.syncScope.toggled(syncCategoryNotes)
		state.setTabNumberModifier(hitSettingsTabNumbersAlt)
		state.shortcuts.bind(shortcutNewTab, keymap.Chord{Modifiers: gfx.ModifierControl | gfx.ModifierAlt, Key: gfx.KeyF9})
		state.terminalShortcutPriority = true
		state.agentHostMode = pickOther(state.agentHostMode, agentHostModeChoices[:])
		state.sessionLogsOff = true
		state.updateAtStart = !state.updateAtStart
		if !state.aiPut("ai.mcp.port", "18998") {
			t.Fatal(state.ai.cfg.notice)
		}
		for _, setting := range aiCases {
			if !state.aiPut(setting.key, setting.value) {
				t.Fatal(state.ai.cfg.notice)
			}
		}
		state.save()

		state.Click(hitSettingsModifiedFilter)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if len(state.settings.modifiedItems) < 18 {
			t.Fatalf("expected >=18 heterogeneous modified items, got %d: %+v",
				len(state.settings.modifiedItems), state.settings.modifiedItems)
		}
		state.Click(hitSettingsModifiedResetAll)
		state.reloadAISettings()
		for key, want := range map[string]string{
			"ai.history": "on", "ai.mcp.fixed_port": "", "ai.mcp.stdio.mode": "observe", "ai.mcp.port": "18998",
		} {
			if got, found, err := state.ai.store.Setting(key); err != nil || !found || got != want {
				t.Errorf("%s after Reset All = %q, found=%v, err=%v, want %q", key, got, found, err, want)
			}
		}
		state.markSettingsModifiedDirty()
		state.ensureSettingsModifiedCache()
		if len(state.settings.modifiedItems) != 0 {
			t.Fatalf("Reset All left modified items behind: %+v", state.settings.modifiedItems)
		}
	})
}

func pickOther[T comparable](current T, choices []T) T {
	for _, choice := range choices {
		if choice != current {
			return choice
		}
	}
	return current
}
