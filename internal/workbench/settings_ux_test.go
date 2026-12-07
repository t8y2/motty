package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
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
	searchSettings(t, state, state.messages.Tools.ContainerPreferBash)
	if state.settings.count == 0 {
		t.Fatal("search did not find ContainerPreferBash")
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
	if _, ok := hitByID(&canvas, hitSettingsContainerBash); !ok {
		t.Fatal("hitSettingsContainerBash is still not painted after search auto-expanded Terminal advanced group")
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
		}
		state.settings.onlyModified = true
		var modCanvas gfx.Canvas
		state.Paint(&modCanvas, size)
		state.settings.onlyModified = false
	}
}

