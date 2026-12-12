//go:build windows || darwin || linux

package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
)

func TestSettingsUXHeadlessFlowsAndScreenshots(t *testing.T) {
	shotDir := os.Getenv("MOTTY_SETTINGS_UX_SCREENSHOTS")
	var demoRoot string
	if shotDir != "" {
		if err := os.MkdirAll(shotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		demoRoot = "/tmp/motty-demo"
		_ = os.RemoveAll(demoRoot)
		if err := os.MkdirAll(demoRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(demoRoot) })
	}

	lister := newLister(
		"gpt-5.4",
		"gpt-5.4-mini",
		"o4-mini",
		"gpt-4.1",
		"gpt-4.1-mini",
		"gpt-4.1-nano",
		"o3",
		"o3-pro",
		"text-embedding-3-large",
	)
	world := newSettingsWorldWith(t, lister, func(opts *Options) {
		if demoRoot != "" {
			opts.StatePath = filepath.Join(demoRoot, "config.db")
			opts.KnownHostsPath = filepath.Join(demoRoot, "known_hosts")
			opts.AIStorePath = filepath.Join(demoRoot, "ai.db")
		}
	})
	state := world.state
	state.setLanguage(i18n.Chinese)
	state.saveDefaultSSHUsername("deploy")
	_ = state.addHostTag("web")
	_ = state.addHostTag("staging")
	state.tabNumbers = true
	state.setIconColor(iconBlue)
	state.save()

	world.addOpenAI(t, "Anthropic", "https://api.anthropic.com/v1", "sk-demo-0002")
	world.addOpenAI(t, "OpenAI", "https://api.openai.com/v1", "sk-demo-0001")
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "fetch OpenAI models", func() bool { return state.ai.cfg.fetch == nil })
	for i := range state.ai.models {
		state.ai.models[i].Enabled = true
	}

	state.Click(hitSettings)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1360, Height: 880, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnScroll: state.Scroll, OnShortcut: state.Shortcut, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	settle := func() {
		t.Helper()
		if err := view.Wait(40 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	shot := func(name string) {
		t.Helper()
		settle()
		if shotDir != "" {
			if err := view.Screenshot(filepath.Join(shotDir, name+".png")); err != nil {
				t.Fatal(err)
			}
		}
	}
	clickHit := func(id gfx.ID) {
		t.Helper()
		hit, found := hitByIDSnapshot(view.Snapshot().Hits, id)
		if !found {
			t.Fatalf("missing hit %v", id)
		}
		if err := view.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}

	chooseCategory := func(cat settingsCategory) {
		t.Helper()
		clickHit(hitSettingsCategoryList.At(int(cat)))
		settle()
	}

	// 1. Layout & tabs: visual schematic radio cards + 4-section left nav + Modified pill.
	chooseCategory(settingsLayout)
	shot("01-layout-visual-cards")

	// 2. Appearance: visual theme cards + 6 inline native icon-color swatches.
	chooseCategory(settingsAppearance)
	shot("02-appearance-swatches")

	// 3. Connection: inline Host Tags disclosure panel with quick-add bar and 2-column tag cards.
	chooseCategory(settingsConnection)
	if err := view.Driver().Scroll(gfx.ScrollEvent{X: 800, Y: 450, DeltaY: 600, Precise: true}); err != nil {
		t.Fatal(err)
	}
	settle()
	clickHit(hitHostTagManage)
	settle()
	if err := view.Driver().Scroll(gfx.ScrollEvent{X: 800, Y: 450, DeltaY: 400, Precise: true}); err != nil {
		t.Fatal(err)
	}
	shot("03-connection-inline-tags")

	// 4. Backup & sync: inline 2x6 symmetric Sync Scope toggle grid + Enable-all action.
	state.toggleSyncCategory(syncCategoryNotes)
	chooseCategory(settingsBackup)
	clickHit(hitSyncScopeManage)
	shot("05-backup-inline-sync-grid")

	// 5. AI Assistant: searchable height-capped Default Reply Model Combobox over Master-Detail workbench.
	chooseCategory(settingsAssistant)
	if err := view.ClickLabel(state.messages.Sections.AIDefaultModelRow); err != nil {
		t.Fatal(err)
	}
	shot("04-ai-combobox-split")
	_ = view.Keys("Escape")
	settle()

	// 6. Terminal: right-side Color Scheme Drawer inset cleanly below window titlebar.
	chooseCategory(settingsTerminal)
	clickHit(hitSchemeBrowseAll)
	shot("06-terminal-scheme-drawer")
}
