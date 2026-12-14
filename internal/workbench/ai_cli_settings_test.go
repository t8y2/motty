package workbench

import (
	"github.com/vivaui/viva/text"
	"motty/internal/ai/cli"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/i18n"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestCodexModelDiscovery covers automatic fetch, display, selection and refresh.
func TestCodexModelDiscovery(t *testing.T) {
	fake := newLister()
	fake.models = []llm.ModelInfo{
		{ID: "default"}, {ID: "codex-model-one", DisplayName: "Codex One"},
		{ID: "codex-model-two", DisplayName: "Codex Two"},
	}
	world := newSettingsWorldWith(t, fake, nil)
	s := world.state
	s.aiOpenProviderForm("")
	for i, preset := range aiPresets {
		if preset.kind == store.KindCodexCLI {
			s.aiChoosePreset(i)
			break
		}
	}
	s.aiSubmitProvider()
	pumpSettings(t, s, "the Codex catalog", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })

	providers := s.aiMenuProviders()
	if len(providers) != 1 || len(providers[0].models) != 3 {
		t.Fatalf("expected all discovered models to be immediately selectable, got %+v", providers)
	}
	provider := providers[0]
	if provider.models[0].label != "Codex One" || provider.models[0].name != "codex-model-one" {
		t.Fatalf("model label and ID = %+v", provider.models[0])
	}
	s.aiChooseModel(0, 0)
	if _, model, err := s.aiModel(); err != nil || model != "codex-model-one" {
		t.Fatalf("selected model = %q, %v", model, err)
	}
	if label, _ := s.aiModelText(); !strings.Contains(label, "Codex One") {
		t.Fatalf("conversation label = %q", label)
	}

	db := world.db(t)
	models := s.aiModelList(provider.id)
	models = append(models, store.Model{ProviderID: provider.id, Name: "manual-model"})
	if err := db.SaveModels(provider.id, models); err != nil {
		t.Fatal(err)
	}
	if err := db.SetModelEnabled(provider.id, "codex-model-one", false); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()

	fake.models, fake.err = []llm.ModelInfo{{ID: "default"}}, cli.ErrModelDiscovery
	s.aiFetchModels()
	pumpSettings(t, s, "the failed refresh", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })
	if _, failed := s.aiModelsStatus(); !failed || !s.aiModelAvailable(provider.id, "codex-model-two") {
		t.Fatal("a failed refresh should report the error and retain the catalog")
	}

	fake.models = []llm.ModelInfo{{ID: "default"}, {ID: "codex-model-one", DisplayName: "Codex One Updated"}}
	fake.err = nil
	s.aiFetchModels()
	pumpSettings(t, s, "the updated catalog", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })
	_, current, err := s.aiModel()
	if err != nil || current != "default" {
		t.Fatalf("expected the CLI default to survive the refresh, got %q, %v", current, err)
	}
	models = s.aiModelList(provider.id)
	if len(models) != 3 || models[0].DisplayName != "Codex One Updated" || models[0].Enabled ||
		models[1].Name != "default" || models[2].Name != "manual-model" {
		t.Fatalf("unexpected models after refresh: %+v", models)
	}
}

// TestCLIProvidersRememberModels verifies independent in-use filters and the
// explicit settings action that changes the new-conversation provider.
func TestCLIProvidersRememberModels(t *testing.T) {
	fake := newLister("default", "opencode-custom")
	world := newSettingsWorld(t, fake)
	state, db := world.state, world.db(t)
	for _, provider := range []store.Provider{
		{ID: "codex", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true},
		{ID: "opencode", Name: "OpenCode", Kind: store.KindOpenCodeCLI, Enabled: true},
	} {
		if err := db.SaveProvider(provider); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveModels(provider.ID, []store.Model{
			{ProviderID: provider.ID, Name: "default"},
			{ProviderID: provider.ID, Name: provider.ID + "-custom", Enabled: true},
		}); err != nil {
			t.Fatal(err)
		}
	}
	httpProvider := store.Provider{ID: "http", Name: "A HTTP", Kind: store.KindOpenAI, Enabled: true}
	if err := db.SaveProvider(httpProvider); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels(httpProvider.ID, []store.Model{{Name: "gpt-http", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	if provider, model, err := state.aiModel(); err != nil || provider.ID != "codex" || model != "default" {
		t.Fatalf("routing before saving a selection = %q/%q, %v", provider.ID, model, err)
	}
	if err := db.SetDefaultModel("codex", "codex-custom"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	providerIndex, modelIndex := aiScopeModelIndex(t, state, "codex-custom")
	state.aiChooseModel(providerIndex, modelIndex)
	driver := modalEventDriverSize(t, state, 1400, 900)
	clickPaintedHit(t, driver, hitAISetProviderRow.At(2))
	pumpSettings(t, state, "OpenCode model refresh", func() bool { return state.ai.cfg.fetch == nil })
	if active := state.ai.settings.defaultProvider; active != "codex" {
		t.Fatalf("browsing OpenCode changed the preferred provider to %q", active)
	}
	clickPaintedHit(t, driver, hitAISetProviderUse.At(2))
	if hit, ok := hitByIDInSnapshot(driver.Snapshot(), hitAISetProviderUse.At(2)); !ok || !hit.Selected || !hit.Disabled {
		t.Fatalf("the provider selected for new conversations = %+v", hit)
	}
	if provider, model, err := state.aiModel(); err != nil || provider.ID != "codex" || model != "codex-custom" {
		t.Fatalf("routing for the existing conversation = %q/%q, %v", provider.ID, model, err)
	}
	state.ai.cfg.selected = ""
	state.reloadAI()
	state.aiNewConversation()
	if provider, model, err := state.aiModel(); err != nil || provider.ID != "opencode" || model != "default" {
		t.Fatalf("routing for the new conversation = %q/%q, %v", provider.ID, model, err)
	}

	state.ai.cfg.modelFilter = aiModelFilterInUse
	for id, want := range map[string]string{"codex": "codex-custom", "opencode": "default"} {
		if models := state.aiFilteredModels(id); len(models) != 1 || models[0].Name != want {
			t.Fatalf("in-use filter for %s = %v, want %s", id, models, want)
		}
	}
	state.ai.cfg.modelFilter = aiModelFilterAll
	driver = modalEventDriverSize(t, state, 1400, 900)
	clickPaintedHit(t, driver, hitAISetModelUse.At(1))
	if provider, model, err := state.aiModel(); err != nil || provider.ID != "opencode" || model != "opencode-custom" {
		t.Fatalf("routing after explicitly selecting OpenCode = %q/%q, %v", provider.ID, model, err)
	}
	if hit, ok := hitByIDInSnapshot(driver.Snapshot(), hitAISetModelUse.At(1)); !ok || !hit.Selected || !hit.Disabled || hit.Label != state.messages.AISettings.ModelDefault {
		t.Fatalf("the active model's use button = %+v", hit)
	}
	state.aiInspectProvider("codex")
	driver = modalEventDriverSize(t, state, 1400, 900)
	if hit, ok := hitByIDInSnapshot(driver.Snapshot(), hitAISetModelUse.At(1)); !ok || !hit.Selected || !hit.Disabled || hit.Label != state.messages.AISettings.ModelDefault {
		t.Fatalf("Codex should mark its own selection as in use: %+v", hit)
	}
	for _, language := range []i18n.Language{i18n.Chinese, i18n.TraditionalChinese} {
		state.messages = i18n.For(language)
		driver = modalEventDriverSize(t, state, 1400, 900)
		if hit, ok := hitByIDInSnapshot(driver.Snapshot(), hitAISetModelUse.At(1)); !ok || hit.Hint != "使用中" {
			t.Fatalf("selected model tooltip for %v = %q, want 使用中", language, hit.Hint)
		}
	}
	clickPaintedHit(t, driver, hitAISetModelUse.At(0))
	if active, selections, err := db.ModelSelections(); err != nil || active != "opencode" || selections["opencode"] != "opencode-custom" || selections["codex"] != "default" {
		t.Fatalf("persisted selections = %q, %v, %v", active, selections, err)
	}
	clickPaintedHit(t, driver, hitAISetProviderSwitch.At(2))
	state.aiNewConversation()
	if provider, model, err := state.aiModel(); err != nil || provider.ID != "codex" || model != "default" {
		t.Fatalf("routing with OpenCode disabled = %q/%q, %v", provider.ID, model, err)
	}
	clickPaintedHit(t, driver, hitAISetProviderSwitch.At(2))
	state.aiNewConversation()
	if provider, model, err := state.aiModel(); err != nil || provider.ID != "opencode" || model != "opencode-custom" {
		t.Fatalf("routing with OpenCode restored = %q/%q, %v", provider.ID, model, err)
	}
}

func TestCLIFormReflectsAutomaticPathWithoutPinningIt(t *testing.T) {
	for _, tc := range []struct{ kind, program string }{
		{"codex-cli", "codex"}, {"claude-code-cli", "claude"}, {"opencode-cli", "opencode"}, {"qoder-cli", "qodercli"}, {"cursor-cli", "cursor-agent"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			bin := t.TempDir()
			program := tc.program
			if runtime.GOOS == "windows" {
				program += ".exe"
			}
			path := filepath.Join(bin, program)
			if err := os.WriteFile(path, nil, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin)
			w := newSettingsWorld(t, newLister("default"))
			s := w.state
			p := store.Provider{ID: "automatic", Name: "Local agent", Kind: tc.kind, Enabled: true}
			if err := w.db(t).SaveProvider(p); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			s.aiOpenProviderForm(p.ID)
			if got := s.ai.cfg.cliPath.String(); got != path {
				t.Fatalf("automatic lookup did not populate the path input: got %q, want %q", got, path)
			}
			_, texts := w.paint()
			if !strings.Contains(strings.Join(texts, "|"), path) {
				t.Fatal("resolved path was not rendered")
			}
			if stored, _ := s.aiProviderByID(p.ID); stored.CLIPath != "" {
				t.Fatal("opening the form changed the saved automatic path")
			}
			s.aiSubmitProvider()
			s.cancelAIFetch()
			if stored, _ := s.aiProviderByID(p.ID); stored.CLIPath != "" {
				t.Fatal("saving an untouched discovered path pinned the executable")
			}
			s.aiOpenProviderForm(p.ID)
			s.ai.cfg.cliPath.SetSelection(text.Range{Start: 0, End: s.ai.cfg.cliPath.RuneCount()})
			s.ai.cfg.cliPath.Insert("/manual path/agent")
			s.aiSubmitProvider()
			s.cancelAIFetch()
			if stored, _ := s.aiProviderByID(p.ID); stored.CLIPath != "/manual path/agent" {
				t.Fatal("manual override was not saved")
			}
		})
	}
}

func TestCLIFormHidesHTTPInputsAndRoundTripsPath(t *testing.T) {
	for _, kind := range []string{"claude-code-cli", "codex-cli", "opencode-cli", "pi-cli", "qoder-cli", "cursor-cli"} {
		t.Run(kind, func(t *testing.T) {
			w := newSettingsWorld(t, newLister("default"))
			s := w.state
			s.Click(hitAISetProviderAdd)
			preset := -1
			for i, p := range aiPresets {
				if p.kind == kind {
					preset = i
					break
				}
			}
			if preset < 0 {
				t.Fatal("CLI preset missing", kind)
			}
			s.aiChoosePreset(preset)
			if s.EditorFor(hitAISetFormURL) != nil || s.EditorFor(hitAISetFormKey) != nil {
				t.Fatal("HTTP editor exposed")
			}
			w.typeInto(t, hitAISetFormCLIPath, "/local path/agent")
			_, texts := w.paint()
			joined := strings.Join(texts, "|")
			if strings.Contains(joined, s.messages.AISettings.FormKey) || strings.Contains(joined, s.messages.AISettings.FormBaseURL) {
				t.Fatal("HTTP fields painted", joined)
			}
			s.Click(hitAISetFormSubmit)
			s.cancelAIFetch()
			if s.ai.cfg.dialog != aiDialogNone || len(s.ai.providers) != 1 {
				t.Fatal("save failed", s.ai.cfg.formErr)
			}
			p := s.ai.providers[0]
			if p.Kind != kind || p.CLIPath != "/local path/agent" || p.HasKey || p.BaseURL != "" {
				t.Fatal(p)
			}
			p.Name = "Renamed provider"
			if err := w.db(t).SaveProvider(p); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			s.aiOpenProviderForm(p.ID)
			if s.ai.cfg.cliPath.String() != "/local path/agent" {
				t.Fatal("edit lost local path")
			}
			_, editTexts := w.paint()
			identityShown := false
			for _, value := range editTexts {
				if strings.HasPrefix(value, s.messages.AISettings.FormEditTitle+" (") && strings.Contains(value, aiPresets[preset].label) {
					identityShown = true
				}
			}
			if !identityShown {
				t.Fatal("editing a renamed CLI provider hides its type")
			}
		})
	}
}

func TestUnknownProviderDoesNotFallBackToOpenAI(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	w.state.options.AIProvider = nil
	p := w.state.aiProvider(store.Provider{Kind: "not-a-provider"})
	if _, err := p.Models(t.Context()); err == nil || !strings.Contains(err.Error(), "unsupported_provider") {
		t.Fatal(err)
	}
}

func TestCLIModelRefreshDoesNotClaimRemoteDiscovery(t *testing.T) {
	w := newSettingsWorld(t, newLister("default"))
	s := w.state
	db, _ := s.aiStore()
	db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: store.KindClaudeCLI, Enabled: true})
	s.reloadAI()
	s.ai.cfg.selected = "cli"
	s.ai.cfg.fetched = true
	s.ai.cfg.fetchCount = 0
	text, failed := s.aiModelsStatus()
	if failed || text != s.messages.AISettings.CLIModelsNote {
		t.Fatal("static default mislabeled as discovery", text)
	}
}

// TestClaudeModelDescription checks that the description is shown and selection still uses the alias.
func TestClaudeModelDescription(t *testing.T) {
	fake := newLister()
	description := "Opus 5.5"
	fake.models = []llm.ModelInfo{{ID: "default"}, {ID: "opus", DisplayName: description}}
	world := newSettingsWorld(t, fake)
	s := world.state
	if err := world.db(t).SaveProvider(store.Provider{ID: "cli", Name: "Claude", Kind: store.KindClaudeCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.ai.cfg.selected = "cli"
	s.aiFetchModels()
	pumpSettings(t, s, "the Claude catalog", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })
	_, texts := world.paint()
	if !contains(texts, description) || !contains(texts, "opus") {
		t.Fatalf("expected both the model alias and description: %v", texts)
	}
	s.Click(hitAISetModelUse.At(1))
	if _, model, err := s.aiModel(); err != nil || model != "opus" {
		t.Fatalf("selected model = %q, %v", model, err)
	}
}

func TestSwitchingCLIPresetsDropsThePreviousExecutable(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	s.aiOpenProviderForm("")
	claude, codex := -1, -1
	for i, preset := range aiPresets {
		switch preset.kind {
		case store.KindClaudeCLI:
			claude = i
		case store.KindCodexCLI:
			codex = i
		}
	}
	if claude < 0 || codex < 0 {
		t.Fatal("CLI presets missing")
	}
	s.aiChoosePreset(claude)
	s.ai.cfg.cliPath.Insert("/opt/claude")
	s.aiChoosePreset(codex)
	if got := s.ai.cfg.cliPath.String(); strings.Contains(got, "/opt/claude") {
		t.Fatalf("switching from Claude Code CLI to Codex CLI kept path %q", got)
	}
}

func TestDeletingKeylessCLIProviderDoesNotUnlockTheVault(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	path, _ := os.Executable()
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: "codex-cli", CLIPath: path, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	if err := s.secrets.vault.LegacyForTests("master password"); err != nil {
		t.Fatal(err)
	}
	s.secrets.declined = true
	s.secrets.vault.DropKeyForTests()
	s.aiDeleteProvider("cli")
	if s.modal != modalNone {
		t.Fatalf("deleting a keyless CLI provider opened modal %d", s.modal)
	}
	if _, ok := s.aiProviderByID("cli"); ok {
		t.Fatal("keyless CLI provider was not deleted")
	}
}
