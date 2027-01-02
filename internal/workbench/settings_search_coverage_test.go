package workbench

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/i18n"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
)

// paintedSettingsAnchors paints every category tall enough to hold all of it
// and collects the row and group names each one offers to the search.
func paintedSettingsAnchors(state *State) map[settingsCategory]map[string]bool {
	return paintedSettingsAnchorsAt(state, 1400)
}

// paintedSettingsAnchorsAt is paintedSettingsAnchors for a window that wide.
func paintedSettingsAnchorsAt(state *State, width float32) map[settingsCategory]map[string]bool {
	painted := map[settingsCategory]map[string]bool{}
	for category := settingsCategory(0); category < settingsCategoryCount; category++ {
		state.selectSettingsCategory(category)
		names := map[string]bool{}
		// A category with sub-pages shows one at a time: each is painted, and
		// the category holds what they paint together.
		tabs := settingsTabsOf(category)
		if len(tabs) == 0 {
			tabs = []settingsTab{settingsTabNone}
		}
		for _, tab := range tabs {
			if tab != settingsTabNone {
				state.selectSettingsTab(tab)
			}
			routeTabs := []int{routeSettingsFailover}
			if tab == settingsTabAIRoutes {
				routeTabs = []int{routeSettingsFailover, routeSettingsSchedule, routeSettingsGeneral, routeSettingsHistory}
			}
			savedRouteTab := state.ai.routes.editor.tab
			for _, routeTab := range routeTabs {
				if tab == settingsTabAIRoutes {
					state.ai.routes.editor.tab = routeTab
				}
				state.settings.anchors = names
				var canvas gfx.Canvas
				state.Paint(&canvas, gfx.Size{Width: width, Height: 20000})
				state.settings.anchors = nil
			}
			if tab == settingsTabAIRoutes {
				state.ai.routes.editor.tab = savedRouteTab
			}
		}
		painted[category] = names
	}
	return painted
}

// settingsSearchStates are the states whose pages paint rows the default
// state does not: each must be found as well as the default ones.
var settingsSearchStates = []struct {
	name    string
	prepare func(t *testing.T, options *Options)
	apply   func(t *testing.T, state *State)
	// width, when set, is the window's width, for rows a narrow page lays out
	// apart.
	width float32
	// expect names rows the state paints that the default one does not, so
	// the test fails if the state stops painting them.
	expect func(state *State) map[settingsCategory][]string
}{
	{name: "default"},
	{
		name: "active sync server",
		apply: func(t *testing.T, state *State) {
			state.sync.url = "https://dav.example.invalid/backups"
		},
		expect: func(state *State) map[settingsCategory][]string {
			m := state.messages.Tools
			return map[settingsCategory][]string{settingsBackup: {m.SyncRow, m.SyncAddServer}}
		},
	},
	{
		name: "custom appearance",
		apply: func(t *testing.T, state *State) {
			state.appearanceMode = appearanceCustom
			state.applicationThemeUI.advanced = true
		},
		expect: func(state *State) map[settingsCategory][]string {
			themes := state.messages.Themes
			return map[settingsCategory][]string{settingsAppearance: {
				themes.InterfaceColors, themes.ThemeActions,
				applicationColors[0].label(themes), applicationColors[len(applicationColors)-1].label(themes),
			}}
		},
	},
	{
		name: "CLI provider and global shortcut",
		prepare: func(t *testing.T, options *Options) {
			options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
			// The assistant's page fetches a new provider's models; answer it
			// here rather than running a command-line client.
			options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
			options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
		},
		expect: func(state *State) map[settingsCategory][]string {
			ai := state.messages.AISettings
			return map[settingsCategory][]string{
				settingsAssistant: {ai.CLIAuthTitle, settingsCLIAuthAnchor, settingsModelsAnchor},
				settingsShortcuts: {state.messages.ShortcutsGlobalGroup},
			}
		},
		apply: func(t *testing.T, state *State) {
			db, err := state.aiStore()
			if err != nil {
				t.Fatal(err)
			}
			if err := db.SaveProvider(store.Provider{ID: "cli", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetPreferredProvider("cli"); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			state.ai.cfg.selected = "cli"
		},
	},
	{
		name: "provider with models and no host tags",
		prepare: func(t *testing.T, options *Options) {
			options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
			options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
		},
		apply: func(t *testing.T, state *State) {
			db, err := state.aiStore()
			if err != nil {
				t.Fatal(err)
			}
			if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			// More models than the list shows folded, so it has its expand row.
			var models []store.Model
			for index := range aiModelPreviewSize + 2 {
				models = append(models, store.Model{Name: fmt.Sprintf("gpt-%02d", index), Enabled: true})
			}
			if err := db.SaveModels("web", models); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			for _, tag := range builtinHostTags {
				state.hiddenHostTags = append(state.hiddenHostTags, tag.key)
			}
		},
		expect: func(state *State) map[settingsCategory][]string {
			ai := state.messages.AISettings
			return map[settingsCategory][]string{
				settingsAssistant: {ai.ProviderAdd, ai.ModelSearchPH, ai.ModelSortLabel, ai.ModelExpandAll, ai.ModelAdd},
			}
		},
	},
	{
		name:  "narrow page with the models expanded",
		width: 760, // Stack the filter and sort even with the shorter Chinese labels.
		prepare: func(t *testing.T, options *Options) {
			options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
			options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
		},
		apply: func(t *testing.T, state *State) {
			db, err := state.aiStore()
			if err != nil {
				t.Fatal(err)
			}
			if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			// More models than the list shows folded, so it has its expand row.
			var models []store.Model
			for index := range aiModelPreviewSize + 2 {
				models = append(models, store.Model{Name: fmt.Sprintf("gpt-%02d", index), Enabled: true})
			}
			if err := db.SaveModels("web", models); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			state.ai.cfg.modelsExpanded = true
		},
		expect: func(state *State) map[settingsCategory][]string {
			ai := state.messages.AISettings
			return map[settingsCategory][]string{
				settingsAssistant: {settingsModelFilterAnchor, ai.ModelSortLabel, ai.ModelCollapse},
			}
		},
	},
	{
		// The assistant's store did not open: its page shows the error, and
		// no add-provider row or provider's rows.
		name: "assistant store failed",
		apply: func(t *testing.T, state *State) {
			state.ai.storeTried, state.ai.storeErr = true, fmt.Errorf("the database is locked")
		},
	},
	{
		name:  "no password vault",
		apply: func(t *testing.T, state *State) { state.secrets.vault = nil },
	},
	{
		name: "AI routing probe without cooldown",
		apply: func(t *testing.T, state *State) {
			if _, err := state.aiStore(); err != nil {
				t.Fatal(err)
			}
			state.ai.routes.Policy.Cool = false
			state.ai.routes.Policy.Probe = true
			state.ai.routes.editor.draft = nil
			state.ai.routes.nextRefresh = time.Now().Add(time.Hour)
		},
		expect: func(state *State) map[settingsCategory][]string {
			return map[settingsCategory][]string{settingsAssistant: {
				state.noteText("Check original model", "检查转移前模型是否恢复", "Проверять исходную модель"),
				state.noteText("Interval (min)", "探测间隔（分钟）", "Интервал (мин)"),
				state.noteText("Automatically return when idle", "恢复后空闲时自动切回", "Возвращаться при простое"),
			}}
		},
	},
	{
		// The user's own names are rows the search does not offer, even one
		// named like a setting.
		name: "tags and proxies named like settings",
		apply: func(t *testing.T, state *State) {
			state.customHostTags = append(state.customHostTags, state.messages.SettingsSSHBrowser)
			state.proxyProfiles = append(state.proxyProfiles, proxyProfile{ID: "p1", Name: state.messages.Tools.LatencyRow, Kind: sshconn.ProxyHTTPConnect, Address: "127.0.0.1:8080"})
		},
	},
}

// TestSettingsSearchFindsEveryRowThePagesPaint holds the search index and the
// pages to each other: every row and group a page paints can be searched for,
// and every entry of the index finds the row it names on its page.
func TestSettingsSearchFindsEveryRowThePagesPaint(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.English, i18n.TraditionalChinese, i18n.Russian} {
		for _, setup := range settingsSearchStates {
			t.Run(fmt.Sprint(language)+"/"+setup.name, func(t *testing.T) {
				options := testOptions(t)
				if setup.prepare != nil {
					setup.prepare(t, &options)
				}
				state := newTestState(t, options)
				state.setLanguage(language)
				state.localShellMenu.loaded = true
				if setup.apply != nil {
					setup.apply(t, state)
				}
				state.Click(hitSettings)
				width := setup.width
				if width == 0 {
					width = 1400
				}
				painted := paintedSettingsAnchorsAt(state, width)
				if setup.expect != nil {
					for category, names := range setup.expect(state) {
						for _, name := range names {
							if !painted[category][name] {
								t.Errorf("the state paints no %q on category %d", name, category)
							}
						}
					}
				}

				indexed := map[settingsCategory]map[string]bool{}
				var stale, twice []string
				// Several results may open one row (a row's own buttons do), but
				// the same result twice shows the reader one row twice.
				listed := map[settingsEntry]bool{}
				state.eachSettingsEntry(func(entry settingsEntry) {
					if indexed[entry.category] == nil {
						indexed[entry.category] = map[string]bool{}
					}
					key := settingsEntry{category: entry.category, label: entry.label, anchor: entry.anchor, tab: entry.tab, routeTab: entry.routeTab}
					if listed[key] {
						twice = append(twice, fmt.Sprintf("%s › %s", state.settingsCategoryName(entry.category), entry.label))
					}
					listed[key] = true
					indexed[entry.category][entry.anchor] = true
					if !painted[entry.category][entry.anchor] {
						stale = append(stale, fmt.Sprintf("%s › %s", state.settingsCategoryName(entry.category), entry.anchor))
					}
				})
				var missing []string
				for category, names := range painted {
					for name := range names {
						if !indexed[category][name] {
							missing = append(missing, fmt.Sprintf("%s › %s", state.settingsCategoryName(category), name))
						}
					}
				}
				sort.Strings(missing)
				sort.Strings(stale)
				if len(missing) > 0 {
					t.Errorf("%d painted rows the search does not find:\n  %s", len(missing), strings.Join(missing, "\n  "))
				}
				if len(stale) > 0 {
					t.Errorf("%d search entries with no row of that name on their page:\n  %s", len(stale), strings.Join(stale, "\n  "))
				}
				if len(twice) > 0 {
					t.Errorf("%d search entries listed twice:\n  %s", len(twice), strings.Join(twice, "\n  "))
				}
			})
		}
	}
}

// settingsSearchEnter types a query into the box and presses Enter, which
// opens the first match, then paints until the page has scrolled to it.
func settingsSearchEnter(t *testing.T, state *State, query string, size gfx.Size) string {
	t.Helper()
	state.clearSettingsSearch()
	state.selectSettingsCategory(settingsGeneral)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, query)
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settings.count == 0 {
		t.Fatalf("%q found nothing", query)
	}
	// Enter opens the first match; it names the row the page rings.
	opened := state.settings.results[0].anchor
	if result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch}); !result.Handled {
		t.Fatalf("%q: the box did not take Enter", query)
	}
	if state.settingsSearching() {
		t.Fatalf("%q: Enter left the search up", query)
	}
	if state.settings.locate != opened {
		t.Fatalf("%q: Enter rings %q, the first match is %q", query, state.settings.locate, opened)
	}
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	return opened
}

// TestSettingsSearchEnterOpensTheRowsItNowFinds types the names of rows the
// search used to miss, and a few that newer rows hold inside them, and presses
// Enter: the page shows the row's category scrolled to it, with the row ringed.
func TestSettingsSearchEnterOpensTheRowsItNowFinds(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.English, i18n.TraditionalChinese, i18n.Russian} {
		t.Run(fmt.Sprint(language), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(language)
			state.localShellMenu.loaded = true
			state.Click(hitSettings)
			m := state.messages
			cases := []struct {
				query    string
				category settingsCategory
				anchor   string
			}{
				{m.Tools.LatencyRow, settingsTerminal, m.Tools.LatencyRow},
				{m.SettingsSSHBrowser, settingsConnection, m.SettingsSSHBrowser},
				{m.Tools.BackupGroupSync, settingsBackup, m.SettingsTabBackupSync},
				{m.AISettings.AttachmentTextLimit, settingsAssistant, m.AISettings.AttachmentTextLimit},
				{m.SessionLogs.ClearAll, settingsSecurity, m.SessionLogs.SettingsStorageRow},
				{m.SessionLogs.ClearUnfavorited, settingsSecurity, m.SessionLogs.SettingsStorageRow},
				// Newer rows whose names hold these: the row of that very name
				// still opens.
				{m.Tools.SchemeGroup, settingsTerminal, m.Tools.SchemeGroup},
				{m.SettingsAppearance, settingsAppearance, m.SettingsAppearance},
				// Doubled spaces still find the row of that name first.
				{strings.ReplaceAll(m.SessionLogs.ClearAll, " ", "  "), settingsSecurity, m.SessionLogs.SettingsStorageRow},
			}
			if primaryModifier == gfx.ModifierMeta {
				cases = append(cases, struct {
					query    string
					category settingsCategory
					anchor   string
				}{m.ShortcutsDesktopGroup, settingsShortcuts, m.ShortcutsDesktopGroup})
			}
			size := gfx.Size{Width: 1200, Height: 700}
			for _, c := range cases {
				opened := settingsSearchEnter(t, state, c.query, size)
				page := &state.settings.declared
				if state.settingsCategory != c.category || opened != c.anchor {
					t.Errorf("%q: Enter opened %q on category %d, want %q on %d", c.query, opened, state.settingsCategory, c.anchor, c.category)
					continue
				}
				row, view := page.locateBox.Rect(), page.scroll.Rect()
				if !page.located || row.Y < view.Y-0.5 || row.Y >= view.Y+view.Height {
					t.Errorf("%q: the row %q at %v is not ringed in the page %v", c.query, c.anchor, row, view)
				}
			}
		})
	}
}

// TestSettingsSearchFindsTheAssistantRowsOfARestoredPage restores the window on
// the settings page, as a launch does, and searches before the assistant's page
// was ever opened: its provider rows are found once its data is in.
func TestSettingsSearchFindsTheAssistantRowsOfARestoredPage(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	options.Invalidate = func() {}
	seed := newTestState(t, options)
	db, err := seed.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPreferredProvider("cli"); err != nil {
		t.Fatal(err)
	}
	seed.Close()

	state := newTestState(t, options)
	t.Cleanup(state.Close)
	// What the saved section does: the page is up, nothing opened it.
	state.activeSection, state.settingsTab = sectionSettings, true
	state.settingsCategory = settingsShortcuts
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	query := state.messages.AISettings.CLIAuthTitle
	typeInto(state, hitSettingsSearch, query)
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
		state.Wake()
	}
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if entry := state.settings.results[index]; entry.category == settingsAssistant && entry.anchor == query {
			return
		}
	}
	t.Fatalf("%q found %d results on a restored page, none of them the assistant's", query, state.settings.count)
}

func TestSettingsSearchLoadsAssistantOnlyWhileNeeded(t *testing.T) {
	state := restoredAssistantState(t, settingsShortcuts)
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	query := state.messages.AISettings.CLIAuthTitle
	typeInto(state, hitSettingsSearch, query)
	canvas.Reset()
	state.Paint(&canvas, size)
	state.clearSettingsSearch()
	state.Wake()
	if state.ai.storeTried {
		t.Fatal("a cleared search loaded the assistant database")
	}

	typeInto(state, hitSettingsSearch, query)
	canvas.Reset()
	state.Paint(&canvas, size)
	state.Wake()
	canvas.Reset()
	state.Paint(&canvas, size)
	for _, entry := range state.settings.results[:state.settings.count] {
		if entry.category == settingsAssistant && entry.anchor == query {
			return
		}
	}
	t.Fatal("searching again did not find the assistant's rows")
}

// settingsPreviewSettled paints until the previewed row has been reached, and
// reports whether it is ringed inside the page and its result inside the list.
func settingsPreviewSettled(t *testing.T, state *State, size gfx.Size) {
	t.Helper()
	var canvas gfx.Canvas
	for range 4 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	view := &state.settings
	if view.selected < 0 {
		t.Fatal("no result is chosen")
	}
	result, ok := hitByID(&canvas, hitSettingsResultList.At(view.selected))
	list := view.navRect
	if !ok || result.Offscreen || result.Bounds.Y < list.Y-0.5 || result.Bounds.Y+result.Bounds.Height > list.Y+list.Height+0.5 {
		t.Fatalf("the chosen result %v (ok %v) is not in the list %v", result.Bounds, ok, list)
	}
	page := &view.declared
	row, viewport := page.locateBox.Rect(), page.scroll.Rect()
	if !page.located || view.locate != view.results[view.selected].anchor || row.Bottom() <= viewport.Y || row.Y >= viewport.Bottom() {
		t.Fatalf("%q is not ringed in the page: ringed %v, row %v, page %v", view.results[view.selected].anchor, page.located, row, viewport)
	}
}

// TestSettingsSearchKeepsTheChosenResultWhenTheRowsChange previews a row of the
// Appearance page below where the custom look's colors go, in a short window,
// then switches the look both ways with the words up: the results are rebuilt,
// the same one stays chosen, and both its result and its row stay in view.
func TestSettingsSearchKeepsTheChosenResultWhenTheRowsChange(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 330}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	// The text size row is below the colors; "interface" also matches the
	// custom look's rows, which come before it in the list.
	target := state.messages.SettingsTextSize
	typeInto(state, hitSettingsSearch, "interface")
	canvas.Reset()
	state.Paint(&canvas, size)
	chosen := -1
	for index := range state.settings.count {
		if state.settings.results[index].anchor == target {
			chosen = index
		}
	}
	if chosen < 0 {
		t.Fatalf("%q is not among the matches", target)
	}
	state.previewSettingsResult(chosen)
	settingsPreviewSettled(t, state, size)
	entry := state.settings.results[state.settings.selected]
	before := state.settings.count

	// The custom look adds its colors before the row, in the list and on the page.
	state.appearanceMode = appearanceCustom
	state.applicationThemeUI.advanced = true
	settingsPreviewSettled(t, state, size)
	if state.settings.count <= before || state.settings.results[state.settings.selected] != entry {
		t.Fatalf("the custom look gave %d then %d matches, chosen %q", before, state.settings.count, state.settings.results[state.settings.selected].label)
	}
	// And leaving it takes them away again: the page gets shorter under it.
	state.appearanceMode = appearancePinnedDark
	settingsPreviewSettled(t, state, size)
	if state.settings.count != before || state.settings.results[state.settings.selected] != entry {
		t.Fatalf("back to a set look: %d matches (want %d), chosen %q", state.settings.count, before, state.settings.results[state.settings.selected].label)
	}

	// A chosen row that goes away takes its preview with it.
	state.appearanceMode = appearanceCustom
	settingsPreviewSettled(t, state, size)
	for index := range state.settings.count {
		if state.settings.results[index].anchor == state.messages.Themes.InterfaceColors {
			state.previewSettingsResult(index)
		}
	}
	state.appearanceMode = appearancePinnedDark
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settings.selected != -1 || state.settings.locate != "" {
		t.Fatalf("a result whose row is gone is still chosen: %d, ringing %q", state.settings.selected, state.settings.locate)
	}
}

// TestSettingsSearchPreviewFollowsRowsThatArriveAboveIt previews the assistant's
// instructions, then has the provider's models arrive above them, which the
// index does not see: the page follows the row.
func TestSettingsSearchPreviewFollowsRowsThatArriveAboveIt(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Models to begin with, more than the list folds to: the list, its sort
	// and its expand row are there before the preview, so the ones arriving
	// later change no row the index holds.
	var first []store.Model
	for index := range aiModelPreviewSize + 1 {
		first = append(first, store.Model{Name: fmt.Sprintf("model-%02d", index), Enabled: true})
	}
	if err := db.SaveModels("web", first); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.modelsExpanded = true
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 520}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	ai := state.messages.AISettings
	typeInto(state, hitSettingsSearch, ai.Instructions)
	canvas.Reset()
	state.Paint(&canvas, size)
	found := -1
	for index := range state.settings.count {
		if state.settings.results[index].anchor == ai.Instructions {
			found = index
		}
	}
	if found < 0 {
		t.Fatalf("%q is not found", ai.Instructions)
	}
	state.previewSettingsResult(found)
	settingsPreviewSettled(t, state, size)
	shape := state.settingsIndexShape()

	var models []store.Model
	for index := range 24 {
		models = append(models, store.Model{Name: fmt.Sprintf("model-%02d", index), Enabled: true})
	}
	if err := db.SaveModels("web", models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.modelsExpanded = true
	if state.settingsIndexShape() != shape {
		t.Fatal("the models changed the index's shape; the test wants a change it cannot see")
	}
	settingsPreviewSettled(t, state, size)
}

// TestSettingsSearchFollowsTheChosenProvider keeps the words up while the
// assistant's provider changes: a provider that signs in through its own
// command line has a sign-in row to find, one that does not has none.
func TestSettingsSearchFollowsTheChosenProvider(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []store.Provider{
		{ID: "cli", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true},
		{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true},
		{ID: "claude", Name: "Claude", Kind: store.KindClaudeCLI, Enabled: true},
		{ID: "kiro", Name: "Kiro", Kind: store.KindKiroCLI, Enabled: true},
	} {
		if err := db.SaveProvider(provider); err != nil {
			t.Fatal(err)
		}
	}
	state.reloadAI()
	state.ai.cfg.selected = "cli"
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	ai := state.messages.AISettings
	typeInto(state, hitSettingsSearch, ai.CLIAuthLogin)
	signIn := func() bool {
		canvas.Reset()
		state.Paint(&canvas, size)
		for index := range state.settings.count {
			if state.settings.results[index].anchor == settingsCLIAuthAnchor {
				return true
			}
		}
		return false
	}
	if !signIn() {
		t.Fatal("no sign-in row is found for a command-line provider")
	}
	state.ai.cfg.selected = "web"
	if signIn() {
		t.Fatal("a sign-in row is still found after choosing a provider without one")
	}
	// Codex and Kiro sign in with a device code.
	state.clearSettingsSearch()
	typeInto(state, hitSettingsSearch, ai.CLIAuthDevice)
	state.ai.cfg.selected = "cli"
	if !signIn() {
		t.Fatal("the device-code words do not find Codex's sign-in row")
	}
	state.ai.cfg.selected = "kiro"
	if !signIn() {
		t.Fatal("the device-code words do not find Kiro's sign-in row")
	}
	state.ai.cfg.selected = "claude"
	if signIn() {
		t.Fatal("the device-code words find a provider that has no device code")
	}
}

// restoredAssistantState is a window restored on a settings page with a saved
// command-line provider whose data nothing has loaded yet, as at a launch.
func restoredAssistantState(t *testing.T, category settingsCategory) *State {
	t.Helper()
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	options.Invalidate = func() {}
	seed := newTestState(t, options)
	db, err := seed.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPreferredProvider("cli"); err != nil {
		t.Fatal(err)
	}
	seed.Close()
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	state.activeSection, state.settingsTab = sectionSettings, true
	state.settingsCategory = category
	return state
}

// TestSettingsSearchAfterTheMCPPageQueuedTheLoad paints the MCP page first,
// which queues the assistant's load, then searches before it runs: the
// assistant's rows are found once it has.
func TestSettingsSearchAfterTheMCPPageQueuedTheLoad(t *testing.T) {
	state := restoredAssistantState(t, settingsMCP)
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if !state.ai.cfg.loadPosted || state.ai.storeTried {
		t.Fatalf("the MCP page did not queue the load: posted %v, opened %v", state.ai.cfg.loadPosted, state.ai.storeTried)
	}
	query := state.messages.AISettings.CLIAuthTitle
	typeInto(state, hitSettingsSearch, query)
	canvas.Reset()
	state.Paint(&canvas, size)
	state.Wake()
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if entry := state.settings.results[index]; entry.anchor == query {
			return
		}
	}
	t.Fatalf("%q found %d results after the load, none of them the assistant's", query, state.settings.count)
}

// TestSettingsSearchKeepsTheChoiceWhileTheAssistantLoads chooses a result
// before the assistant's data is in: when it arrives the list holds the new
// rows and is still on the chosen result.
func TestSettingsSearchKeepsTheChoiceWhileTheAssistantLoads(t *testing.T) {
	state := restoredAssistantState(t, settingsShortcuts)
	state.setLanguage(i18n.English)
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	// "CLI" is in rows of other pages; the assistant's sign-in rows come with
	// its data.
	typeInto(state, hitSettingsSearch, "cli")
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settings.count < 2 || state.ai.storeTried {
		t.Fatalf("%d matches, loaded %v; want two before the load", state.settings.count, state.ai.storeTried)
	}
	state.moveSettingsResult(1)
	state.moveSettingsResult(1)
	chosen := state.settings.results[state.settings.selected]
	if chosen.category == settingsAssistant || chosen.category == settingsMCP || state.ai.storeTried {
		t.Fatalf("choosing %q (category %d) loaded the assistant already", chosen.label, chosen.category)
	}
	before := state.settings.count
	state.Wake()
	canvas.Reset()
	state.Paint(&canvas, size)
	if !state.ai.storeTried || state.settings.count <= before {
		t.Fatalf("the load added nothing: loaded %v, %d then %d matches", state.ai.storeTried, before, state.settings.count)
	}
	if index := state.settings.selected; index < 0 || state.settings.results[index] != chosen || state.settings.locate != chosen.anchor {
		t.Fatalf("the load moved the choice off %q: selected %d, ringing %q", chosen.label, index, state.settings.locate)
	}
}

// TestSettingsSearchFollowsARebindAndTheTray keeps the words up while what the
// rows say changes: a rebound shortcut is found under its new keys only, and
// the close row leaves the results with the tray icon.
func TestSettingsSearchFollowsARebindAndTheTray(t *testing.T) {
	options := testOptions(t)
	inTray := true
	options.StatusArea = func() bool { return inTray }
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	found := func(query string, want func(settingsEntry) bool) bool {
		state.clearSettingsSearch()
		typeInto(state, hitSettingsSearch, query)
		canvas.Reset()
		state.Paint(&canvas, size)
		for index := range state.settings.count {
			if want(state.settings.results[index]) {
				return true
			}
		}
		return false
	}
	find := state.shortcutActionLabel(shortcutFind)
	isFind := func(entry settingsEntry) bool { return entry.anchor == find && entry.category == settingsShortcuts }
	before := state.shortcuts.labels[shortcutFind]
	if before == "" || !found(before, isFind) {
		t.Fatalf("the find shortcut is not found under %q", before)
	}
	// Rebind it with the words still in the box: the find row matched only by
	// its old keys, so it leaves the results.
	if state.settings.search.String() != before {
		t.Fatalf("the box holds %q", state.settings.search.String())
	}
	state.shortcuts.bind(shortcutFind, keymap.Chord{Key: gfx.KeyF12})
	after := state.shortcuts.labels[shortcutFind]
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if isFind(state.settings.results[index]) {
			t.Fatalf("the find shortcut is still found under %q after rebinding it to %q", before, after)
		}
	}
	if !found(after, isFind) {
		t.Fatalf("the find shortcut is not found under its new keys %q", after)
	}

	close := state.messages.Tools.GeneralClose
	isClose := func(entry settingsEntry) bool { return entry.anchor == close }
	if !found(close, isClose) {
		t.Fatalf("%q is not found with the tray icon shown", close)
	}
	inTray = false
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if isClose(state.settings.results[index]) {
			t.Fatalf("%q is still found after the tray icon went away", close)
		}
	}
}

// TestSettingsSearchFindsTheGlobalShortcutByItsKeys finds the global toggle
// under the keys it is bound to.
func TestSettingsSearchFindsTheGlobalShortcutByItsKeys(t *testing.T) {
	options := testOptions(t)
	options.SetGlobalToggleShortcut = func(app.GlobalShortcut, bool) error { return nil }
	state := newTestState(t, options)
	state.globalToggleText = "Ctrl+Alt+M"
	state.Click(hitSettings)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1200, Height: 700}
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, "ctrl+alt+m")
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if state.settings.results[index].anchor == state.messages.ShortcutGlobalToggle {
			return
		}
	}
	t.Fatalf("the global toggle is not found under its keys; %d matches", state.settings.count)
}

// TestSettingsSearchJumpOnAPageThatGotShorter scrolls far down a long page,
// then has the page get shorter in the same paint that opens a result: the
// jump is measured from where the layout actually put the page, so the first
// paint after it already shows the row.
func TestSettingsSearchJumpOnAPageThatGotShorter(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.appearanceMode = appearanceCustom
	state.applicationThemeUI.advanced = true
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	size := gfx.Size{Width: 1200, Height: 330}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	state.settingsScroll = state.settingsContent
	state.settings.pageMotion = gfx.Motion{}
	canvas.Reset()
	state.Paint(&canvas, size)
	if state.settings.pageShown < 600 {
		t.Fatalf("the page only scrolled to %v", state.settings.pageShown)
	}
	// The look goes back to a set one and the text size row is asked for, in
	// one paint.
	state.appearanceMode = appearancePinnedDark
	state.settings.jump = state.messages.SettingsTextSize
	state.settings.locate = state.messages.SettingsTextSize
	canvas.Reset()
	state.Paint(&canvas, size)
	canvas.Reset()
	state.Paint(&canvas, size)
	page := &state.settings.declared
	row, viewport := page.locateBox.Rect(), page.scroll.Rect()
	if !page.located || row.Bottom() <= viewport.Y || row.Y >= viewport.Bottom() {
		t.Fatalf("the jump missed the row: row %v, page %v, offset %v", row, viewport, state.settings.pageShown)
	}
}

// TestSettingsSearchTakingTheWordsAwayEndsThePreview previews a row, then
// takes the words out of the box without its clear button, in each way a
// reader does: the preview ends with them.
func TestSettingsSearchTakingTheWordsAwayEndsThePreview(t *testing.T) {
	for _, way := range []struct {
		name  string
		empty func(box *text.Editor)
	}{
		{"select all and delete", func(box *text.Editor) {
			box.ReplaceRange(text.Range{Start: 0, End: box.RuneCount()}, "")
		}},
		{"backspace by backspace", func(box *text.Editor) {
			for box.RuneCount() > 0 {
				box.ReplaceRange(text.Range{Start: box.RuneCount() - 1, End: box.RuneCount()}, "")
			}
		}},
		{"spaces in its place", func(box *text.Editor) {
			box.ReplaceRange(text.Range{Start: 0, End: box.RuneCount()}, "   ")
		}},
	} {
		t.Run(way.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.Click(hitSettings)
			size := gfx.Size{Width: 1200, Height: 520}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			typeInto(state, hitSettingsSearch, state.messages.Tools.LatencyRow)
			canvas.Reset()
			state.Paint(&canvas, size)
			state.previewSettingsResult(0)
			canvas.Reset()
			state.Paint(&canvas, size)
			way.empty(&state.settings.search)
			canvas.Reset()
			state.Paint(&canvas, size)
			view := &state.settings
			if view.selected != -1 || view.locateSticky || view.locate != "" || view.jump != "" {
				t.Fatalf("the preview stayed: selected %d, sticky %v, ringing %q, jump %q", view.selected, view.locateSticky, view.locate, view.jump)
			}
		})
	}
}

// TestSettingsSearchPreviewIgnoresFractionsOfTheOffset previews a row, then
// has the page shown a fraction of a pixel to either side of a whole one, as
// a touchpad leaves it: the row is still where it was, in view, and the page
// is left exactly where it is.
func TestSettingsSearchPreviewIgnoresFractionsOfTheOffset(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 520}
	var canvas gfx.Canvas
	paint := func() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	paint()
	target := state.messages.Tools.LatencyRow
	typeInto(state, hitSettingsSearch, target)
	paint()
	state.previewSettingsResult(0)
	for range 3 {
		paint()
	}
	settled := state.settingsScroll
	for _, offset := range []float32{settled + 0.49, settled + 0.51, settled - 0.49} {
		state.settingsScroll, state.settings.pageMotion = offset, gfx.Motion{}
		paint()
		paint()
		if state.settingsScroll != offset {
			t.Fatalf("the page was moved to %v from %v", state.settingsScroll, offset)
		}
	}
}

// TestSettingsSearchShorterWindowKeepsTheChosenResult chooses a result low in
// the list and makes the window shorter: the list follows the choice.
func TestSettingsSearchShorterWindowKeepsTheChosenResult(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	tall, short := gfx.Size{Width: 1200, Height: 900}, gfx.Size{Width: 1200, Height: 620}
	var canvas gfx.Canvas
	state.Paint(&canvas, tall)
	typeInto(state, hitSettingsSearch, "terminal")
	canvas.Reset()
	state.Paint(&canvas, tall)
	shownAt := int(state.settings.navView/settingsNavResultStep()) - 1
	if state.settings.count <= shownAt {
		t.Fatalf("%d matches; want more than %d", state.settings.count, shownAt)
	}
	state.previewSettingsResult(shownAt)
	settingsPreviewSettled(t, state, tall)
	settingsPreviewSettled(t, state, short)
}

// previewSettingsRow searches for a row's name and previews the match on that
// row, then paints until the page has reached it.
func previewSettingsRow(t *testing.T, state *State, anchor string, size gfx.Size) {
	t.Helper()
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, anchor)
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if state.settings.results[index].anchor == anchor {
			state.previewSettingsResult(index)
			for range 3 {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
			return
		}
	}
	t.Fatalf("no result opens %q", anchor)
}

// TestSettingsSearchPreviewLetsTheReaderLeave previews a row, then moves the
// page away from it in each way a reader does, then has rows arrive above it:
// the page stays where the reader put it.
func TestSettingsSearchPreviewLetsTheReaderLeave(t *testing.T) {
	for _, way := range []struct {
		name  string
		leave func(state *State)
	}{
		{"wheel", func(state *State) {
			rect := state.settings.declared.scroll.Rect()
			state.scrollSettings(gfx.ScrollEvent{X: rect.X + 20, Y: rect.Y + 20, DeltaY: -4000, Precise: true})
		}},
		{"home key", func(state *State) {
			state.settingsScrollKey(gfx.KeyEvent{Key: gfx.KeyHome, Target: hitSettingsViewport})
		}},
	} {
		t.Run(way.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(i18n.English)
			state.Click(hitSettings)
			size := gfx.Size{Width: 1200, Height: 520}
			previewSettingsRow(t, state, state.messages.Tools.LatencyRow, size)
			if state.settingsScroll == 0 {
				t.Fatal("the preview left the page at its top; the test wants it scrolled")
			}
			way.leave(state)
			left := state.settingsScroll
			if left != 0 {
				t.Fatalf("leaving put the page at %v, want its top", left)
			}
			var canvas gfx.Canvas
			for range 3 {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
			if state.settingsScroll != left {
				t.Fatalf("the page was pulled back to the preview: %v, left at %v", state.settingsScroll, left)
			}
			// Rows arrive above the previewed one.
			state.containerShellMode = containerShellCustom
			for range 3 {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
			if state.settingsScroll != left {
				t.Fatalf("the page went back to the preview: %v, left at %v", state.settingsScroll, left)
			}
		})
	}
}

// TestSettingsSearchPreviewSurvivesADraggedBar previews a row and drags the
// page's bar away from it: the page stays where the drag put it.
func TestSettingsSearchPreviewSurvivesADraggedBar(t *testing.T) {
	state, view := openSettingsSearchSession(t, 520)
	previewSettingsRow(t, state, state.messages.Tools.LatencyRow, gfx.Size{Width: 1000, Height: 520})
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	// The bar shows under the pointer at the page's edge.
	driver := view.Driver()
	page := state.settings.declared.scroll.Rect()
	if err := driver.Move(page.X+page.Width-4, page.Y+page.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	bar, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsPageBar)
	if !ok {
		t.Fatal("the page has no bar under the pointer")
	}
	// Press the thumb where the page's offset puts it, and drag it to the
	// top of the bar.
	x := bar.Bounds.X + bar.Bounds.Width/2
	pageView := page.Height
	content := state.settingsContent
	thumb := max(bar.Bounds.Height*pageView/content, 16)
	y := bar.Bounds.Y + (bar.Bounds.Height-thumb)*state.settingsScroll/(content-pageView) + thumb/2
	if err := driver.Press(x, y, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x, y-bar.Bounds.Height); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x, y-bar.Bounds.Height, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if state.settingsScroll > 100 {
		t.Fatalf("the drag to the top left the page at %v", state.settingsScroll)
	}
}

// TestSettingsSearchPreviewFollowsAShorterWindow previews a row near the end
// of a long page, then makes the window shorter: the row stays in view.
func TestSettingsSearchPreviewFollowsAShorterWindow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	tall := gfx.Size{Width: 1200, Height: 900}
	previewSettingsRow(t, state, state.messages.FindSettings.Preview, tall)
	settingsPreviewSettled(t, state, tall)
	settingsPreviewSettled(t, state, gfx.Size{Width: 1200, Height: 620})
}

// TestSettingsSearchPreviewKeepsAGroupsRoomWhenItFollows previews a group
// that is not the page's first in a short window, then has many rows arrive
// above it, taking it out of view: the page follows it and shows it with the
// room above it that the first jump left.
func TestSettingsSearchPreviewKeepsAGroupsRoomWhenItFollows(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 420}
	// The assistant behaviour group moved to a sub-page of its own; Models is
	// a group past the first on the sub-page the models arrive on.
	group := state.messages.AISettings.ModelsTitle
	previewSettingsRow(t, state, group, size)
	page := &state.settings.declared
	first := page.locateBox.Rect().Y - page.scroll.Rect().Y
	if state.settings.locateShift == 0 {
		t.Fatal("the group's match leaves no room above it; the test wants one that does")
	}
	var models []store.Model
	for index := range 40 {
		models = append(models, store.Model{Name: fmt.Sprintf("model-%02d", index), Enabled: true})
	}
	if err := db.SaveModels("web", models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.modelsExpanded = true
	var canvas gfx.Canvas
	for range 4 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if again := page.locateBox.Rect().Y - page.scroll.Rect().Y; math.Abs(float64(again-first)) > 1 {
		t.Fatalf("the group came back %vpx down the page, the first jump put it %vpx down", again, first)
	}
}

// TestSettingsSearchRingsTheFirstOfTwoRowsOfOneName previews the find settings,
// whose group and reset row share their name: the ring is on the group.
func TestSettingsSearchRingsTheFirstOfTwoRowsOfOneName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 700}
	title := state.messages.FindSettings.Title
	previewSettingsRow(t, state, title, size)
	if row := state.settings.declared.locateBox.Rect(); row.Height < 3*settingsRowHeight {
		t.Fatalf("the ring is on a %vpx row, not on the find settings' group", row.Height)
	}
}

// openSettingsSearchSession opens settings in a headless window of the given
// height.
func openSettingsSearchSession(t *testing.T, height int) (*State, *headless.Session) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Motty", Width: 1000, Height: height, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
		Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { view.Close() })
	return state, view
}

// TestSettingsSearchPreviewGivesWayToTheFocus previews a row at the top of its
// page, then gives the keyboard's focus to a control far below it, out of
// view: the page brings the focus into view and stays there, rather than the
// preview pulling it back each time the row leaves the view. The control is
// one the page records, which keeps its place while scrolled out of view.
func TestSettingsSearchPreviewGivesWayToTheFocus(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1280, Height: 620}
	about := state.messages.About
	previewSettingsRow(t, state, about.Version, size)
	if !state.settings.locateFollow {
		t.Fatal("the preview does not follow its row")
	}
	start := state.settingsScroll
	var target gfx.ID
	for _, control := range state.settings.controls {
		if control.area == areaPage && control.kind == controlHit && control.label == about.Viva {
			target = control.id
		}
	}
	if target.IsZero() {
		t.Fatalf("the About page has no %q control to focus", about.Viva)
	}
	var canvas gfx.Canvas
	var trail []float32
	for range 40 {
		canvas.Reset()
		canvas.SetInteraction(gfx.ID{}, gfx.ID{}, target, true)
		state.Paint(&canvas, size)
		trail = append(trail, state.settingsScroll)
	}
	for index := 1; index < len(trail); index++ {
		if trail[index] < trail[index-1] {
			t.Fatalf("the page was pulled back up while the focus was brought into view: %v", trail)
		}
	}
	if last := trail[len(trail)-1]; last <= start {
		t.Fatalf("the page stayed at %v and left the focus out of view: %v", start, trail)
	}
	view := state.settings.declared.scroll.Rect()
	for _, control := range state.settings.controls {
		if control.id == target && control.kind == controlHit {
			if rect := control.slot.Rect(); rect.Y < view.Y || rect.Bottom() > view.Bottom() {
				t.Fatalf("the focus at %v is out of the page's view %v: %v", rect, view, trail)
			}
		}
	}
	if state.settings.locateFollow {
		t.Fatal("the preview still follows its row after the focus took the page")
	}
}

// TestSettingsSearchEnterFollowsRowsThatArriveAboveIt opens a row with Enter,
// then has many rows arrive above it once its ring has ended: the page keeps
// the row in view, as a preview does.
func TestSettingsSearchEnterFollowsRowsThatArriveAboveIt(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	ai := state.messages.AISettings
	settingsSearchEnter(t, state, ai.AttachmentTextLimit, size)
	// The ring of the opened row runs its time and ends.
	var now time.Duration
	var canvas gfx.Canvas
	canvas.SetClock(func() time.Duration { return now })
	paint := func() {
		canvas.Reset()
		canvas.BeginFrame()
		state.Paint(&canvas, size)
	}
	paint()
	now += settingsLocateHold + time.Second
	paint()
	paint()
	var models []store.Model
	for index := range 9 {
		models = append(models, store.Model{Name: fmt.Sprintf("gpt-%02d", index), Enabled: true})
	}
	if err := db.SaveModels("web", models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.modelsExpanded = true
	for range 4 {
		paint()
	}
	page := &state.settings.declared
	if !page.located {
		t.Fatal("the page no longer follows the opened row once its ring ended")
	}
	row, viewport := page.locateBox.Rect(), page.scroll.Rect()
	if row.Y < viewport.Y-0.5 || row.Bottom() > viewport.Bottom()+0.5 {
		t.Fatalf("the opened row %v left the page %v", row, viewport)
	}
}

// TestSettingsSearchPreviewPlacesARowAShorterWindowCuts previews a row, then
// makes the window just short enough to cut it: the page places it again
// rather than leaving a sliver of it showing.
func TestSettingsSearchPreviewPlacesARowAShorterWindowCuts(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	tall := gfx.Size{Width: 1200, Height: 900}
	previewSettingsRow(t, state, state.messages.FindSettings.Preview, tall)
	page := &state.settings.declared
	row := page.locateBox.Rect()
	var canvas gfx.Canvas
	// Just short enough that the page's bottom cuts the row's.
	cut := gfx.Size{Width: tall.Width, Height: tall.Height - (page.scroll.Rect().Bottom() - row.Y) + 6}
	for range 4 {
		canvas.Reset()
		state.Paint(&canvas, cut)
	}
	row, viewport := page.locateBox.Rect(), page.scroll.Rect()
	if row.Y < viewport.Y-0.5 || row.Bottom() > viewport.Bottom()+0.5 {
		t.Fatalf("the row %v is cut by the page %v", row, viewport)
	}
}

// TestSettingsSearchPreviewSurvivesADraggedResultBar previews a row, drags the
// results' bar, then makes the window shorter: the page still follows its row.
func TestSettingsSearchPreviewSurvivesADraggedResultBar(t *testing.T) {
	state, view := openSettingsSearchSession(t, 900)
	driver := view.Driver()
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	box, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsSearch)
	if !ok {
		t.Fatal("no search box")
	}
	if err := driver.Click(box.Bounds.X+box.Bounds.Width/2, box.Bounds.Y+box.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	// A word many rows hold, so the results scroll.
	if err := driver.Type("terminal"); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if state.settings.count < 20 {
		t.Fatalf("the search found %d rows; the test wants a list that scrolls", state.settings.count)
	}
	// A row low on the Terminal page, which a shorter window takes out of view.
	found := -1
	for index := range state.settings.count {
		if state.settings.results[index].anchor == state.messages.Tools.LatencyRow {
			found = index
		}
	}
	if found < 0 {
		t.Fatalf("no result opens %q", state.messages.Tools.LatencyRow)
	}
	state.previewSettingsResult(found)
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	list := state.settings.navRect
	if err := driver.Move(list.X+list.Width-4, list.Y+list.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	bar, ok := hitByIDSnapshot(view.Snapshot().Hits, hitSettingsNavBar)
	if !ok {
		t.Fatal("the results have no bar under the pointer; the test wants a list that scrolls")
	}
	x := bar.Bounds.X + bar.Bounds.Width/2
	if err := driver.Press(x, bar.Bounds.Y+2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := driver.Move(x, bar.Bounds.Y+bar.Bounds.Height-2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Release(x, bar.Bounds.Y+bar.Bounds.Height-2, gfx.PointerButtonPrimary); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if !state.settings.locateFollow {
		t.Fatal("dragging the results' bar ended the page's follow")
	}
	if err := view.Resize(1000, 620); err != nil {
		t.Fatal(err)
	}
	if err := view.Settle(50*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	page := &state.settings.declared
	row, viewport := page.locateBox.Rect(), page.scroll.Rect()
	if !page.located || row.Bottom() <= viewport.Y || row.Y >= viewport.Bottom() {
		t.Fatalf("the previewed row %v left the page %v", row, viewport)
	}
}

// TestSettingsSearchFindsTheModelSort finds the sort of a provider's models,
// which the page shows once it has some.
func TestSettingsSearchFindsTheModelSort(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("web", []store.Model{{Name: "gpt-01", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	if !paintedSettingsAnchors(state)[settingsAssistant][state.messages.AISettings.ModelSortLabel] {
		t.Fatal("the page paints no model sort; the test wants a provider with models")
	}
	settingsSearchEnter(t, state, state.messages.AISettings.ModelSortLabel, gfx.Size{Width: 1200, Height: 620})
	if !state.settings.declared.located {
		t.Fatal("the model sort is not ringed")
	}
}

// TestSettingsSearchKeepsTheChoiceWhenItsProviderIsRenamed chooses the sign-in
// row of a provider, then renames the provider: the row is the same row, so
// it stays chosen though its words changed.
func TestSettingsSearchKeepsTheChoiceWhenItsProviderIsRenamed(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	provider := store.Provider{ID: "cli", Name: "Work", Kind: store.KindCodexCLI, Enabled: true}
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	if err := db.SetPreferredProvider("cli"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "cli"
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, state.messages.AISettings.CLIAuthTitle)
	canvas.Reset()
	state.Paint(&canvas, size)
	found := -1
	for index := range state.settings.count {
		if state.settings.results[index].anchor == settingsCLIAuthAnchor {
			found = index
		}
	}
	if found < 0 {
		t.Fatal("no result opens the sign-in row")
	}
	state.previewSettingsResult(found)
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	provider.Name = "Office"
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	view := &state.settings
	if view.selected < 0 || view.results[view.selected].anchor != settingsCLIAuthAnchor {
		t.Fatalf("the renamed provider's row is no longer chosen (chosen %d)", view.selected)
	}
	if !strings.Contains(view.results[view.selected].label, "Office") {
		t.Fatalf("the chosen result still reads %q", view.results[view.selected].label)
	}
}

// TestSettingsSearchReopenedSettingsStartAtTheTop opens a row with Enter,
// closes the Settings tab once the ring has ended, then opens Settings again:
// the page starts at its top, and nothing pulls it back to the old row.
func TestSettingsSearchReopenedSettingsStartAtTheTop(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	settingsSearchEnter(t, state, state.messages.Tools.LatencyRow, size)
	if state.settingsScroll == 0 {
		t.Fatal("Enter left the page at its top; the test wants it scrolled")
	}
	var now time.Duration
	var canvas gfx.Canvas
	canvas.SetClock(func() time.Duration { return now })
	paint := func() {
		canvas.Reset()
		canvas.BeginFrame()
		state.Paint(&canvas, size)
	}
	paint()
	now += settingsLocateHold + time.Second
	paint()
	state.closeSettingsTab()
	paint()
	state.openSettings()
	for range 4 {
		paint()
	}
	if state.settingsScroll != 0 {
		t.Fatalf("the reopened page went to %v, want its top", state.settingsScroll)
	}
}

// TestSettingsSearchKeepsTheChoiceAmongResultsOfOnePlace chooses one of two
// results that open the same row, then changes something that rebuilds the
// results: the one chosen stays chosen, not the first of the two.
func TestSettingsSearchKeepsTheChoiceAmongResultsOfOnePlace(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	m := state.messages
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, m.SettingsSidebar)
	canvas.Reset()
	state.Paint(&canvas, size)
	found := -1
	for index := range state.settings.count {
		if entry := state.settings.results[index]; entry.label == m.HideAppNavigation && entry.anchor == m.SettingsSidebar {
			found = index
		}
	}
	if found < 0 {
		t.Fatal("no result for hiding the navigation opens the sidebar row")
	}
	state.previewSettingsResult(found)
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	// Rebuild the results with the same words.
	state.settings.shape.closeAction = !state.settings.shape.closeAction
	canvas.Reset()
	state.Paint(&canvas, size)
	view := &state.settings
	if view.selected < 0 || view.results[view.selected].label != m.HideAppNavigation {
		t.Fatalf("the chosen result is now %d", view.selected)
	}
}

// TestSettingsSearchKeepsTheModelsRowWhenItsProviderIsRenamed chooses the row
// of a provider's models, then renames the provider: it stays chosen.
func TestSettingsSearchKeepsTheModelsRowWhenItsProviderIsRenamed(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	provider := store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, state.messages.AISettings.ModelsRefresh) // words the row keeps
	canvas.Reset()
	state.Paint(&canvas, size)
	found := -1
	for index := range state.settings.count {
		if state.settings.results[index].anchor == settingsModelsAnchor {
			found = index
		}
	}
	if found < 0 {
		t.Fatal("no result opens the models row")
	}
	state.previewSettingsResult(found)
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	provider.Name = "Office"
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	view := &state.settings
	if view.selected < 0 || view.results[view.selected].anchor != settingsModelsAnchor {
		t.Fatalf("the renamed provider's models are no longer chosen (chosen %d)", view.selected)
	}
}

// TestSettingsSearchReopenedSettingsForgetTheSearch chooses a result, closes
// the Settings tab and opens it again: the box is empty and Enter in it opens
// nothing of the old search.
func TestSettingsSearchReopenedSettingsForgetTheSearch(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	previewSettingsRow(t, state, state.messages.Tools.LatencyRow, size)
	state.closeSettingsTab()
	state.openSettings()
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if state.settings.selected >= 0 || state.settings.search.String() != "" {
		t.Fatalf("the reopened page kept the search %q, chosen %d", state.settings.search.String(), state.settings.selected)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSettingsSearch})
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if state.settingsScroll != 0 {
		t.Fatalf("Enter in the empty box moved the page to %v", state.settingsScroll)
	}
}

// TestSettingsSearchPreviewStaysPutAsRowsArriveAboveIt previews a row, then
// adds a row above it at a time: the row stays where the preview put it.
func TestSettingsSearchPreviewStaysPutAsRowsArriveAboveIt(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	models := []store.Model{{Name: "gpt-00", Enabled: true}}
	if err := db.SaveModels("web", models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 900}
	ai := state.messages.AISettings
	previewSettingsRow(t, state, ai.AttachmentTextLimit, size)
	page := &state.settings.declared
	first := page.locateBox.Rect().Y
	var canvas gfx.Canvas
	for index := 1; index <= 3; index++ {
		models = append(models, store.Model{Name: fmt.Sprintf("gpt-%02d", index), Enabled: true})
		if err := db.SaveModels("web", models); err != nil {
			t.Fatal(err)
		}
		state.reloadAI()
		for range 3 {
			canvas.Reset()
			state.Paint(&canvas, size)
		}
		if again := page.locateBox.Rect().Y; math.Abs(float64(again-first)) > 1 {
			t.Fatalf("after %d more models the row is at %v, the preview put it at %v", index, again, first)
		}
	}
}

// TestSettingsSearchRingsTheModelSortOnANarrowPage opens the model sort on a
// page too narrow for the filter and the sort on one row: the ring is on the
// row that holds the sort, not the filter above it.
func TestSettingsSearchRingsTheModelSortOnANarrowPage(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("web", []store.Model{{Name: "gpt-01", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 900, Height: 620}
	state.selectSettingsCategory(settingsAssistant)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if !state.ai.cfg.modelsStacked {
		t.Fatal("the page is wide enough for the filter and the sort on one row; the test wants them stacked")
	}
	settingsSearchEnter(t, state, state.messages.AISettings.ModelSortLabel, size)
	canvas.Reset()
	state.Paint(&canvas, size)
	sort, ok := hitByID(&canvas, hitAISetModelSort)
	if !ok {
		t.Fatal("the sort select is not painted")
	}
	row := state.settings.declared.locateBox.Rect()
	if sort.Bounds.Y < row.Y || sort.Bounds.Y+sort.Bounds.Height > row.Bottom()+0.5 {
		t.Fatalf("the ring %v is not on the sort %v", row, sort.Bounds)
	}
}

// TestSettingsSearchFindsTheStackedModelFilterBeforeTheAssistantPage searches
// for the models' filter on a page too narrow for the filter and the sort on
// one row, while another category shows and the assistant's page has never
// been painted: the filter's own row is among the results.
func TestSettingsSearchFindsTheStackedModelFilterBeforeTheAssistantPage(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.AIProvider = func(store.Provider) llm.Provider { return quietModel{} }
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "web", Name: "Work", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("web", []store.Model{{Name: "gpt-01", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.setLanguage(i18n.English)
	state.Click(hitSettings)
	size := gfx.Size{Width: 900, Height: 620}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if state.settingsCategory == settingsAssistant {
		t.Fatal("Settings opened on the assistant's page; the test wants another one")
	}
	typeInto(state, hitSettingsSearch, state.messages.AISettings.ModelFilterEnabled)
	canvas.Reset()
	state.Paint(&canvas, size)
	for index := range state.settings.count {
		if state.settings.results[index].anchor == settingsModelFilterAnchor {
			return
		}
	}
	t.Fatalf("no result opens the stacked models filter among %d results", state.settings.count)
}

// TestSettingsSearchListsAPageInItsOrder holds the index to the order the
// pages paint their rows, so a query that matches many rows of a page, its
// name say, lists them from the top of the page down.
func TestSettingsSearchListsAPageInItsOrder(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		state := newTestState(t, testOptions(t))
		state.setLanguage(language)
		state.localShellMenu.loaded = true
		state.Click(hitSettings)
		painted := map[settingsCategory]map[settingsTab]map[int][]string{}
		for category := settingsCategory(0); category < settingsCategoryCount; category++ {
			state.selectSettingsCategory(category)
			tabs := settingsTabsOf(category)
			if len(tabs) == 0 {
				tabs = []settingsTab{settingsTabNone}
			}
			painted[category] = map[settingsTab]map[int][]string{}
			for _, tab := range tabs {
				if tab != settingsTabNone {
					state.selectSettingsTab(tab)
				}
				routeTabs := []int{routeSettingsFailover}
				if tab == settingsTabAIRoutes {
					routeTabs = []int{routeSettingsFailover, routeSettingsSchedule, routeSettingsGeneral, routeSettingsHistory}
				}
				savedRouteTab := state.ai.routes.editor.tab
				painted[category][tab] = map[int][]string{}
				for _, routeTab := range routeTabs {
					if tab == settingsTabAIRoutes {
						state.ai.routes.editor.tab = routeTab
					}
					var order []string
					state.settings.anchors, state.settings.anchorOrder = map[string]bool{}, &order
					var canvas gfx.Canvas
					state.Paint(&canvas, gfx.Size{Width: 1400, Height: 20000})
					state.settings.anchors, state.settings.anchorOrder = nil, nil
					painted[category][tab][routeTab] = order
				}
				if tab == settingsTabAIRoutes {
					state.ai.routes.editor.tab = savedRouteTab
				}
			}
		}
		// Each entry's place on its page must not come before the one listed
		// ahead of it on the same page.
		last := map[settingsCategory]map[settingsTab]map[int]int{}
		state.eachSettingsEntry(func(entry settingsEntry) {
			routeTab := 0
			if entry.tab == settingsTabAIRoutes {
				routeTab = entry.routeTab
			}
			order := painted[entry.category][entry.tab][routeTab]
			at := slices.Index(order, entry.anchor)
			if at < 0 {
				return // the coverage test reports an entry with no row
			}
			if last[entry.category] == nil {
				last[entry.category] = map[settingsTab]map[int]int{}
			}
			if last[entry.category][entry.tab] == nil {
				last[entry.category][entry.tab] = map[int]int{}
			}
			before, seen := last[entry.category][entry.tab][routeTab]
			if seen && at < before {
				t.Errorf("%v: %s › %q is listed after %q, which the page paints below it",
					language, state.settingsCategoryName(entry.category), entry.anchor, order[before])
			}
			if !seen || at > before {
				last[entry.category][entry.tab][routeTab] = at
			}
		})
	}
}

func TestSettingsSearchFindsAIRoutingRowsOnInnerTabs(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.English, i18n.TraditionalChinese, i18n.Russian} {
		t.Run(fmt.Sprint(language), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(language)
			state.localShellMenu.loaded = true
			if _, err := state.aiStore(); err != nil {
				t.Fatal(err)
			}
			state.Click(hitSettings)
			size := gfx.Size{Width: 1200, Height: 620}
			source := state.noteText("Source models", "生效范围", "Исходные модели")
			schedule := state.noteText("Schedule", "时段路由", "Расписание")
			cases := []struct {
				query    string
				anchor   string
				routeTab int
			}{
				{state.noteText("Time windows", "时段优先级", "Интервалы времени"), state.noteText("Time windows", "时段优先级", "Интервалы времени"), routeSettingsSchedule},
				{state.noteText("Retention (days)", "保留天数", "Срок хранения (дни)"), state.noteText("Retention (days)", "保留天数", "Срок хранения (дни)"), routeSettingsGeneral},
				{state.noteText("This conversation", "仅当前会话", "Только этот чат"), state.noteText("This conversation", "仅当前会话", "Только этот чат"), routeSettingsHistory},
				{source, source, routeSettingsFailover},
				{source + " / " + schedule, source, routeSettingsSchedule},
			}
			for _, c := range cases {
				opened := settingsSearchEnter(t, state, c.query, size)
				if opened != c.anchor {
					t.Fatalf("%q: Enter opened %q, want %q", c.query, opened, c.anchor)
				}
				if state.settingsCategory != settingsAssistant || state.settingsSubTab() != settingsTabAIRoutes || state.ai.routes.editor.tab != c.routeTab {
					t.Fatalf("%q: landed on category %d tab %v route tab %d, want route tab %d", c.query, state.settingsCategory, state.settingsSubTab(), state.ai.routes.editor.tab, c.routeTab)
				}
				page := &state.settings.declared
				if !page.located {
					t.Fatalf("%q: row %q is not ringed", c.query, c.anchor)
				}
				row, view := page.locateBox.Rect(), page.scroll.Rect()
				if row.Y < view.Y-0.5 || row.Y >= view.Y+view.Height {
					t.Fatalf("%q: row %q at %v is outside the page %v", c.query, c.anchor, row, view)
				}
			}
		})
	}
}

func TestSettingsSearchPreviewsAIRoutingRowsOnInnerTabs(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	state.localShellMenu.loaded = true
	if _, err := state.aiStore(); err != nil {
		t.Fatal(err)
	}
	state.Click(hitSettings)
	size := gfx.Size{Width: 1200, Height: 620}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, "Source models")
	canvas.Reset()
	state.Paint(&canvas, size)
	found := -1
	for index := range state.settings.count {
		entry := state.settings.results[index]
		if entry.anchor == "Source models" && entry.routeTab == routeSettingsSchedule {
			found = index
		}
	}
	if found < 0 {
		t.Fatal("no Source models result opens the Schedule inner tab")
	}
	state.previewSettingsResult(found)
	for range 3 {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	if state.ai.routes.editor.tab != routeSettingsSchedule {
		t.Fatalf("preview left route tab %d, want Schedule", state.ai.routes.editor.tab)
	}
	if state.settings.locate != "Source models" || !state.settings.declared.located {
		t.Fatalf("preview did not ring Source models on Schedule (locate %q, located %t)", state.settings.locate, state.settings.declared.located)
	}
}

// TestSettingsSearchFindsAIRoutingRowsAfterTheStoreLoads searches on a restored
// settings page before the assistant's store was opened: the routing rows
// arrive once the store and the routing settings it holds are read in.
func TestSettingsSearchFindsAIRoutingRowsAfterTheStoreLoads(t *testing.T) {
	options := testOptions(t)
	options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	state.localShellMenu.loaded = true
	state.activeSection, state.settingsTab = sectionSettings, true
	state.settingsCategory = settingsShortcuts
	size := gfx.Size{Width: 1200, Height: 700}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	typeInto(state, hitSettingsSearch, "Time windows")
	canvas.Reset()
	state.Paint(&canvas, size)
	found := func() bool {
		for index := range state.settings.count {
			entry := state.settings.results[index]
			if entry.category == settingsAssistant && entry.label == "Time windows" && entry.routeTab == routeSettingsSchedule {
				return true
			}
		}
		return false
	}
	if found() {
		t.Fatal("routing rows were found before the assistant's store loaded")
	}
	state.Wake()
	canvas.Reset()
	state.Paint(&canvas, size)
	if !found() {
		t.Fatal("searching on a restored page did not find the routing rows once the store loaded")
	}
}

func TestSettingsSearchFormerRussianLabels(t *testing.T) {
	opts := freshOptions(t)
	opts.OpenContentWindow = func(app.Config, *gfx.Canvas) (*app.ContentWindow, error) {
		t.Fatal("search opened a module window")
		return nil, nil
	}
	s := newTestState(t, opts)
	s.setLanguage(i18n.Russian)
	s.tabOrientation = tabsVertical
	s.localShellMenu.loaded = true
	s.Click(hitSettings)
	m := s.messages
	check := func(query, want string) {
		t.Helper()
		if got := settingsSearchEnter(t, s, query, gfx.Size{Width: 1200, Height: 700}); got != want {
			t.Errorf("%q opened %q, want %q", query, got, want)
		}
	}
	check("Поведение окон модулей", m.ModuleWindows.Group)
	check("поведение окон", m.ModuleWindows.Group)
	check("Группировать вертикальные вкладки", m.SettingsTabsGrouping)
	check("Удалённый буфер обмена (OSC 52)", m.SettingsTerminalClipboard)
	check("По умолчанию показывать панель SFTP", m.Tools.FilesPanelAutoOpen)
	check("Предельный размер файла для предпросмотра", m.Tools.FilesPreviewLimit)
	check("Наблюдение", m.AISettings.MCPMode)
	if !browserPlatform() {
		check("Синхронизировать сейчас", m.SSHSync.NowRow)
		check("Локальная папка для передачи файлов", m.AISettings.MCPTransferDirectory)
	}
}

func TestSettingsSearchMiddleClickChoiceLabels(t *testing.T) {
	for _, test := range []struct {
		language i18n.Language
		queries  []string
	}{
		{i18n.Chinese, []string{"打开菜单", "中键粘贴"}},
		{i18n.English, []string{"Menu", "Paste", "Off"}},
		{i18n.Russian, []string{"Выкл."}},
	} {
		s := newTestState(t, freshOptions(t))
		s.setLanguage(test.language)
		s.Click(hitSettings)
		want := s.messages.Tools.MiddleClickRow
		for _, query := range test.queries {
			s.clearSettingsSearch()
			s.settings.search.Insert(query)
			s.settingsSearching()
			found := false
			for _, row := range s.settings.results[:s.settings.count] {
				if row.label == want {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s search %q did not find %q", test.language, query, want)
			}
		}
	}
}

func TestSettingsSearchOldLabelsAndTabMode(t *testing.T) {
	s := newTestState(t, freshOptions(t))
	s.Click(hitSettings)
	s.setLanguage(i18n.Chinese)
	m := s.messages
	for query, want := range map[string]string{
		"终端上下文":  m.AISettings.ContextLines,
		"主机数量上限": m.AISettings.TargetLimit,
		"文件预览上限": m.Tools.FilesPreviewLimit,
	} {
		s.clearSettingsSearch()
		s.settings.search.Insert(query)
		if !s.settingsSearching() || s.settings.count != 1 || s.settings.results[0].label != want {
			t.Errorf("search for %q did not uniquely identify %q", query, want)
		}
	}
	s.clearSettingsSearch()
	s.settings.search.Insert("Tab")
	for _, cycle := range []bool{false, true, false} {
		s.history.tabCycle = cycle
		if !s.settingsSearching() {
			t.Fatal("Tab search inactive")
		}
		var foundCycle, foundShell bool
		for _, row := range s.settings.results[:s.settings.count] {
			switch row.label {
			case m.Completion.KeysCycle:
				foundCycle = true
				if row.description != m.Completion.KeysCycleHint {
					t.Errorf("missing Tab completion hint: %+v", row)
				}
			case m.Completion.KeysShell:
				foundShell = true
			}
		}
		if foundCycle != cycle || foundShell == cycle {
			t.Errorf("tabCycle=%v: cycle=%v shell=%v", cycle, foundCycle, foundShell)
		}
	}
}
