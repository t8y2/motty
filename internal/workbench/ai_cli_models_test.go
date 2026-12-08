package workbench

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"motty/internal/ai/cli"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func TestCLISettingsOpenAndProviderSelectionRefreshModels(t *testing.T) {
	w := newSettingsWorld(t, newLister("default", "vendor/chat-one"))
	s := w.state
	db, _ := s.aiStore()
	for _, p := range []store.Provider{
		{ID: "cli-a", Name: "A", Kind: store.KindCodexCLI, Enabled: true},
		{ID: "cli-b", Name: "B", Kind: store.KindPiCLI, Enabled: true},
		{ID: "disabled", Name: "Z", Kind: store.KindQoderCLI},
	} {
		if err := db.SaveProvider(p); err != nil {
			t.Fatal(err)
		}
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
	if s.ai.cfg.fetch != second || len(s.aiModelList("cli-a")) != 0 {
		t.Fatal("stale query was published")
	}
	for i, p := range s.ai.providers {
		if p.ID == "disabled" {
			s.aiSelectProvider(i)
		}
	}
	if s.ai.cfg.fetch != nil {
		t.Fatal("disabled provider was automatically queried")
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
	_, texts := w.paint()
	for _, text := range texts {
		if strings.Contains(text, s.messages.AISettings.ModelFilterAvailable+" (") {
			t.Fatal("CLI still claims probe availability", text)
		}
	}
}

func TestCLIModelChoicesExcludeProbeControls(t *testing.T) {
	filters, sorts := aiModelChoices(store.KindClaudeCLI)
	if !slices.Equal(filters, []aiModelFilter{aiModelFilterAll, aiModelFilterEnabled}) || !slices.Equal(sorts, []aiModelSort{aiModelSortDefault, aiModelSortNameAsc}) {
		t.Fatal(filters, sorts)
	}
	filters, sorts = aiModelChoices(store.KindOpenAI)
	if !slices.Contains(filters, aiModelFilterAvailable) || !slices.Contains(sorts, aiModelSortLatencyAsc) {
		t.Fatal("HTTP probe choices changed")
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
	if total, _, _, _ := s.aiModelCounts("cli"); total != 4 {
		t.Fatal(total)
	}
	s.ai.cfg.modelInput.Insert("invoice/manual")
	s.aiAddModel()
	if s.ai.cfg.modelErr != "" || len(s.aiAllChatModels("cli")) != 5 {
		t.Fatal("manual CLI ID rejected", s.ai.cfg.modelErr)
	}
}

func TestCLISavingExistingProviderRefreshesItsCatalog(t *testing.T) {
	w := newSettingsWorld(t, newLister("default", "provider/new-model"))
	s := w.state
	db, _ := s.aiStore()
	if err := db.SaveProvider(store.Provider{ID: "cli", Name: "CLI", Kind: store.KindCodexCLI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s.reloadAI()
	s.ai.cfg.selected = "cli"
	s.aiOpenProviderForm("cli")
	s.aiSubmitProvider()
	if s.ai.cfg.fetch == nil {
		t.Fatal("saving an unchanged CLI configuration did not refresh models")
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

func TestCLIAutomaticRefreshKeepsConversationModel(t *testing.T) {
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
			pumpSettings(t, s, "the automatic CLI refresh", func() bool { return s.ai.cfg.fetch == nil && s.ai.cfg.fetched })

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
