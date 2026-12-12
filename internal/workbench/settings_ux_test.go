package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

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
