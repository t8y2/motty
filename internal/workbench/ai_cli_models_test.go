package workbench

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/cli"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

// TestCLISettingsOpenAndProviderSelectionRefreshModels checks automatic discovery and cancellation.
func TestCLISettingsOpenAndProviderSelectionRefreshModels(t *testing.T) {
	w := newSettingsWorld(t, newLister("default", "vendor/chat-one"))
	s := w.state
	db, _ := s.aiStore()
	for _, p := range []store.Provider{
		{ID: "cli-a", Name: "A", Kind: store.KindCodexCLI, Enabled: true},
		{ID: "cli-b", Name: "B", Kind: store.KindPiCLI, Enabled: true},
		{ID: "cached", Name: "Cached", Kind: store.KindOpenCodeCLI, Enabled: true},
		{ID: "manual-api", Name: "Manual API", Kind: store.KindOpenAI, Enabled: true},
		{ID: "disabled", Name: "Z", Kind: store.KindQoderCLI},
	} {
		if err := db.SaveProvider(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveModels("cached", []store.Model{{ProviderID: "cached", Name: "vendor/cached"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("manual-api", []store.Model{{ProviderID: "manual-api", Name: "default", Manual: true}}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.ai.cfg.selected = "cli-a"
	s.aiSettingsOpened()
	first := s.ai.cfg.fetch
	if first == nil || first.providerID != "cli-a" {
		t.Fatal("opening settings did not start CLI discovery")
	}
	for i, p := range s.ai.providers {
		if p.ID == "cli-b" {
			s.aiSelectProvider(i)
		}
	}
	second := s.ai.cfg.fetch
	if second == nil || second == first || second.providerID != "cli-b" {
		t.Fatal("provider selection did not replace discovery")
	}
	s.aiFetchDone(first, []llm.ModelInfo{{ID: "default"}, {ID: "wrong-provider"}}, nil, "")
	if models := s.aiModelList("cli-a"); s.ai.cfg.fetch != second || len(models) != 1 || models[0].Name != "default" {
		t.Fatal("stale query was published")
	}
	for _, id := range []string{"disabled", "cached", "manual-api", "cli-a"} {
		for i, p := range s.ai.providers {
			if p.ID == id {
				s.aiSelectProvider(i)
			}
		}
		if s.ai.cfg.fetch != nil {
			t.Fatalf("provider %q was automatically queried", id)
		}
	}
}

func TestCLIModelCatalogPreservesSelectionAndExplainsDiscovery(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: store.KindClaudeCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("cli", []store.Model{{ProviderID: "cli", Name: "manual/custom", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("cli", "manual/custom"); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.ai.cfg.selected = "cli"
	fetch := &aiFetch{providerID: "cli", cancel: func() {}}
	s.ai.cfg.fetch = fetch
	s.aiFetchDone(fetch, []llm.ModelInfo{{ID: "default"}, {ID: "vendor/chat-one"}, {ID: "vendor/chat-two"}}, nil, "")
	if !s.aiIsDefault("cli", "manual/custom") || len(s.aiModelList("cli")) != 4 {
		t.Fatal("refresh discarded the saved selection", s.aiModelList("cli"))
	}
	status, failed := s.aiModelsStatus()
	if failed || status != fmt.Sprintf(s.messages.AISettings.CLIModelsFetchedFmt, 2) {
		t.Fatal("metadata mislabeled", status)
	}
	models := s.aiFilteredModels("cli")
	for row, model := range models {
		if model.Name == "vendor/chat-two" {
			s.aiUseModel(row)
		}
	}
	if !s.aiIsDefault("cli", "vendor/chat-two") {
		t.Fatal("discovered model was not selectable")
	}
	fetch = &aiFetch{providerID: "cli", cancel: func() {}}
	s.ai.cfg.fetch = fetch
	s.aiFetchDone(fetch, nil, errors.New("cli: model_discovery_failed"), "")
	if !s.aiIsDefault("cli", "vendor/chat-two") || len(s.aiModelList("cli")) != 4 {
		t.Fatal("failure discarded the catalog")
	}
}

func TestCLIModelRefreshFailureDoesNotLeakSubprocessDetails(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	if text := w.state.aiCLIError("cli: model_discovery_failed"); text != w.state.messages.AISettings.CLIErrModels {
		t.Fatal(text)
	}
}

func TestCLIModelIDsAreOpaqueAndRefreshKeepsDisabledEntries(t *testing.T) {
	w := newSettingsWorld(t, newLister())
	s := w.state
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("cli", []store.Model{{ProviderID: "cli", Name: "manual/disabled"}}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.ai.cfg.selected = "cli"
	fetch := &aiFetch{providerID: "cli", cancel: func() {}}
	s.ai.cfg.fetch = fetch
	s.aiFetchDone(fetch, []llm.ModelInfo{{ID: "default"}, {ID: "invoice/gpt-5"}, {ID: "custom/embedding-chat"}}, nil, "")
	if got := s.aiFilteredModels("cli"); len(got) != 4 {
		t.Fatalf("opaque CLI IDs or saved entry lost: %v", got)
	}
	if total, _ := s.aiModelsOf("cli"); total != 4 {
		t.Fatal(total)
	}
	if total, _ := s.aiModelsOf("cli"); total != 4 {
		t.Fatal(total)
	}
	s.ai.cfg.modelInput.Insert("invoice/manual")
	s.aiAddModel()
	if s.ai.cfg.modelErr != "" || len(s.aiAllChatModels("cli")) != 5 {
		t.Fatal("manual CLI ID rejected", s.ai.cfg.modelErr)
	}
}

// TestCLISavingExistingProviderKeepsItsCatalog checks that saving preserves cached models.
func TestCLISavingExistingProviderKeepsItsCatalog(t *testing.T) {
	w := newSettingsWorld(t, newLister("default", "provider/new-model"))
	s := w.state
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("cli", []store.Model{{ProviderID: "cli", Name: "cached", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.ai.cfg.selected = "cli"
	s.aiOpenProviderForm("cli")
	s.aiSubmitProvider()
	if s.ai.cfg.fetch != nil || !s.aiModelAvailable("cli", "cached") {
		t.Fatal("saving an unchanged CLI configuration did not reuse its catalog")
	}
}

// TestAIRefreshEmptyCatalogPersists records successful empty catalogs across restarts.
func TestAIRefreshEmptyCatalogPersists(t *testing.T) {
	for _, kind := range []string{store.KindClaudeCLI, store.KindOpenAI} {
		t.Run(kind, func(t *testing.T) {
			now := time.Date(2026, time.June, 1, 12, 34, 56, 0, time.UTC)
			fake := newLister()
			if kind == store.KindClaudeCLI {
				fake = newLister("default")
			}
			w := newSettingsWorldWith(t, fake, func(options *Options) {
				options.WallNow = func() time.Time { return now }
			})
			s := w.state
			provider := store.Provider{ID: "provider", Name: "Provider", Kind: kind, Enabled: true}
			if err := w.db(t).SaveProvider(provider); err != nil {
				t.Fatal(err)
			}
			s.selectSettingsCategory(settingsGeneral)
			s.reloadAI()
			s.aiSettingsOpened()
			if s.ai.cfg.fetch != nil {
				t.Fatal("opening unrelated settings started a model refresh")
			}
			s.selectSettingsCategory(settingsAssistant)
			if kind == store.KindOpenAI {
				_, attempted := aiAutoRefreshAttempted.Load(s.aiAutoRefreshKey(provider.ID))
				if s.ai.cfg.fetch != nil || attempted {
					t.Fatal("opening settings without a key fetched or consumed an automatic attempt")
				}
				if err := s.secrets.vault.Set(aiKeySecretName(provider.ID), testSecretKey); err != nil {
					t.Fatal(err)
				}
				provider.HasKey = true
				if err := w.db(t).SaveProvider(provider); err != nil {
					t.Fatal(err)
				}
				s.reloadAI()
				s.aiSettingsOpened()
			}
			pumpSettings(t, s, "the first refresh", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })

			refreshedAt := now
			aiAutoRefreshAttempted.Delete([2]string{w.options.AIStorePath, "provider"})
			w.state = w.open(t)
			s = w.state
			provider, ok := s.aiProviderByID("provider")
			if !ok || !provider.ModelsRefreshedAt.Equal(refreshedAt) || s.ai.cfg.fetch != nil {
				t.Fatalf("reopened provider = %+v, refreshed at %v, fetch = %v", provider, provider.ModelsRefreshedAt, s.ai.cfg.fetch)
			}
			_, texts := w.paint()
			if !contains(texts, s.messages.AISettings.ModelsRefresh) {
				t.Fatal("the shared refresh button is missing")
			}
			if !strings.Contains(strings.Join(texts, " "), refreshedAt.Local().Format("2006-01-02 15:04:05")) {
				t.Fatal("the saved refresh time is missing from settings")
			}

			now = now.Add(time.Hour)
			fake.err = errors.New("refresh failed")
			s.Click(hitAISetFetchModels)
			pumpSettings(t, s, "the failed manual refresh", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })
			provider, _ = s.aiProviderByID("provider")
			if _, failed := s.aiModelsStatus(); !failed || !provider.ModelsRefreshedAt.Equal(refreshedAt) {
				t.Fatalf("failed refresh changed the recorded success time to %v", provider.ModelsRefreshedAt)
			}
		})
	}
}

func TestCLIRefreshRemovesStaleDiscoveredModelsAndKeepsUserChoices(t *testing.T) {
	for _, kind := range []string{store.KindCodexCLI, store.KindClaudeCLI, store.KindOpenCodeCLI, store.KindPiCLI, store.KindQoderCLI} {
		t.Run(kind, func(t *testing.T) {
			w := newSettingsWorld(t, newLister())
			s := w.state
			db := w.db(t)
			if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: kind, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			s.ai.cfg.selected = "cli"
			refresh := func(models ...llm.ModelInfo) {
				fetch := &aiFetch{providerID: "cli", cancel: func() {}}
				s.ai.cfg.fetch = fetch
				s.aiFetchDone(fetch, models, nil, "")
			}
			refresh(llm.ModelInfo{ID: "default"}, llm.ModelInfo{ID: "obsolete"}, llm.ModelInfo{ID: "chosen"})
			if !s.aiModelAvailable("cli", "obsolete") {
				t.Fatal("new catalog model was not immediately selectable")
			}
			models := append(s.aiModelList("cli"), store.Model{ProviderID: "cli", Name: "manual/disabled"})
			if err := db.SaveModels("cli", models); err != nil {
				t.Fatal(err)
			}
			if err := db.SetDefaultModel("cli", "chosen"); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			refresh(llm.ModelInfo{ID: "default"})
			got := s.aiModelList("cli")
			if len(got) != 3 || got[0].Name != "chosen" || got[1].Name != "default" ||
				got[2].Name != "manual/disabled" || got[2].Enabled || !s.aiIsDefault("cli", "chosen") {
				t.Fatalf("stale discovery survived or user choice was lost: %+v", got)
			}
		})
	}
}

// TestCLIManualRefreshKeepsConversationModel checks refresh with a cached catalog and a pinned model.
func TestCLIManualRefreshKeepsConversationModel(t *testing.T) {
	for _, tc := range []struct {
		name         string
		err          error
		wantObsolete bool
	}{
		{name: "complete catalog omits the pinned model"},
		{name: "unsupported discovery keeps the cached catalog", err: cli.ErrModelsUnsupported, wantObsolete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newLister("default")
			fake.err = tc.err
			w := newSettingsWorld(t, fake)
			s, db := w.state, w.db(t)
			if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: store.KindClaudeCLI, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			if err := db.SaveModels("cli", []store.Model{
				{ProviderID: "cli", Name: "default", Enabled: true},
				{ProviderID: "cli", Name: "vendor/chosen", Enabled: true, Discovered: true},
				{ProviderID: "cli", Name: "vendor/stale", Enabled: true, Discovered: true},
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetDefaultModel("cli", "default"); err != nil {
				t.Fatal(err)
			}
			s.reloadAI()
			conv, err := db.CreateConversation("Existing conversation", "")
			if err != nil {
				t.Fatal(err)
			}
			s.aiOpenConversation(conv.ID)
			providerIndex, modelIndex := aiScopeModelIndex(t, s, "vendor/chosen")
			s.aiChooseModel(providerIndex, modelIndex)
			s.ai.cfg.selected = "cli"
			s.aiSettingsOpened()
			if s.ai.cfg.fetch != nil {
				t.Fatal("opening settings refreshed a cached catalog")
			}
			s.Click(hitAISetFetchModels)
			pumpSettings(t, s, "the manual CLI refresh", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })

			provider, model, err := s.aiModel()
			if err != nil || provider.ID != "cli" || model != "vendor/chosen" || !s.ai.modelPinned {
				t.Errorf("conversation changed to %q/%q (pinned=%v): %v", provider.ID, model, s.ai.modelPinned, err)
			}
			if !s.aiIsDefault("cli", "default") {
				t.Error("refresh changed the global default")
			}
			if got := s.aiModelAvailable("cli", "vendor/stale"); got != tc.wantObsolete {
				t.Errorf("unreferenced model retained = %v, want %v", got, tc.wantObsolete)
			}
			status, failed := s.aiModelsStatus()
			if failed || (status == s.messages.AISettings.CLIModelsUnsupported) != tc.wantObsolete {
				t.Errorf("status = %q, failed = %v; unsupported = %v", status, failed, tc.wantObsolete)
			}
		})
	}
}
