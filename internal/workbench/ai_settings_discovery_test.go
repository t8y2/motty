package workbench

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

// catalogModel answers model discovery from a fixed list; with block set it
// waits in Models until released or cancelled, and reports when Models returns.
type catalogModel struct {
	quietModel
	mu       sync.Mutex
	names    []string
	block    chan struct{}
	calls    int
	finished chan struct{}
}

func (m *catalogModel) Models(ctx context.Context) ([]llm.ModelInfo, error) {
	m.mu.Lock()
	m.calls++
	block, finished := m.block, m.finished
	m.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
		}
	}
	out := make([]llm.ModelInfo, 0, len(m.names))
	for _, name := range m.names {
		out = append(out, llm.ModelInfo{ID: name})
	}
	if finished != nil {
		defer close(finished)
	}
	return out, nil
}

func (m *catalogModel) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

// discoveryState is a painted window with one saved provider selected, ready
// for discovery tests.
func discoveryState(t *testing.T, model llm.Provider, p store.Provider, models []store.Model) (*State, *store.Store) {
	t.Helper()
	state, _ := panelState(t, model)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(p); err != nil {
		t.Fatal(err)
	}
	if len(models) > 0 {
		if err := db.SaveModels(p.ID, models); err != nil {
			t.Fatal(err)
		}
	}
	state.reloadAI()
	state.ai.cfg.selected = p.ID
	return state, db
}

// modelRow finds the painted row index of a model in the selected provider.
func modelRow(t *testing.T, state *State, name string) int {
	t.Helper()
	provider, ok := state.aiSelectedProvider()
	if !ok {
		t.Fatal("no selected provider")
	}
	for row, model := range state.aiFilteredModels(provider.ID) {
		if model.Name == name {
			return row
		}
	}
	t.Fatalf("model %q has no row", name)
	return -1
}

// modelNames lists the selected provider's model rows after a reload.
func modelNames(t *testing.T, state *State, providerID string) []string {
	t.Helper()
	var names []string
	for _, model := range state.aiModelList(providerID) {
		names = append(names, model.Name)
	}
	return names
}

// withKey gives the in-memory provider a readable key so the auto-fetch
// guards reach the toggle instead of stopping at the missing credential.
func withKey(state *State, providerID string) {
	for i := range state.ai.providers {
		if state.ai.providers[i].ID == providerID {
			state.ai.providers[i].APIKey = "sk-test"
		}
	}
}

// TestAIModelDiscoveryOffGatesFetch: with the switch off neither the automatic
// fetch nor the refresh button starts a request; with it on both do.
func TestAIModelDiscoveryOffGatesFetch(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	state, db := discoveryState(t, model, p, nil)
	if err := db.SetProviderAutoModels("p", false); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "p"
	withKey(state, "p")
	state.aiAutoFetchModels()
	if state.ai.cfg.fetch != nil {
		t.Fatal("auto fetch started with discovery off")
	}
	state.aiFetchModels()
	if state.ai.cfg.fetch != nil {
		t.Fatal("manual refresh started with discovery off")
	}
	if model.callCount() != 0 {
		t.Fatalf("provider called %d times with discovery off", model.callCount())
	}

	// With the switch on the same provider fetches as before.
	if err := db.SetProviderAutoModels("p", true); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "p"
	withKey(state, "p")
	state.aiAutoFetchModels()
	if state.ai.cfg.fetch == nil {
		t.Fatal("auto fetch did not start with discovery on")
	}
	pumpUntil(t, state, "auto fetch", func() bool { return state.ai.cfg.fetch == nil })
	if got := modelNames(t, state, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("fetched models = %v", got)
	}
	if model.callCount() != 1 {
		t.Fatalf("provider called %d times, want 1", model.callCount())
	}
}

// TestAIModelDiscoveryOffCancelsFetchInFlight: saving the form with the switch
// off stops a fetch already running and discards its result.
func TestAIModelDiscoveryOffCancelsFetchInFlight(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}, finished: make(chan struct{})}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	state, _ := discoveryState(t, model, p, nil)
	state.aiFetchModels()
	if state.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	// Block until the fetch is inside Models, then save the form with the
	// discovery switch off.
	state.aiOpenProviderForm("p")
	state.ai.cfg.formAutoModels = aiFormAutoModelsOff
	state.aiSubmitProvider()
	if state.ai.cfg.fetch != nil {
		t.Fatal("saving discovery off left the fetch running")
	}
	<-model.finished
	// Let the cancelled result's wake-up run; it must not write a catalog.
	deadline := 0
	pumpUntil(t, state, "cancelled fetch settled", func() bool {
		deadline++
		state.Wake()
		return deadline > 50
	})
	if got := modelNames(t, state, "p"); len(got) != 0 {
		t.Fatalf("a cancelled fetch filled the catalog: %v", got)
	}
	if state.ai.cfg.fetched {
		t.Fatal("a cancelled fetch left a fetch summary")
	}
	providers, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	list, err := providers.Providers()
	if err != nil || len(list) != 1 || list[0].AutoModels {
		t.Fatalf("saved provider = %+v, %v; want discovery off", list, err)
	}
}

// TestAIModelExclusionSurvivesRefresh: a deleted discovered row stays gone on
// the next refresh, the summary count follows the list, and adding the name
// back by hand takes the exclusion back.
func TestAIModelExclusionSurvivesRefresh(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o", "gpt-4o-mini", "gpt-4.1"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	state, db := discoveryState(t, model, p, nil)

	state.aiFetchModels()
	pumpUntil(t, state, "first fetch", func() bool { return state.ai.cfg.fetch == nil })
	if got := modelNames(t, state, "p"); len(got) != 3 {
		t.Fatalf("first fetch = %v", got)
	}
	if !state.ai.cfg.fetched || state.ai.cfg.fetchCount != 3 {
		t.Fatalf("summary after fetch = fetched %v count %d", state.ai.cfg.fetched, state.ai.cfg.fetchCount)
	}

	state.aiDeleteModel(modelRow(t, state, "gpt-4o-mini"))
	if got := modelNames(t, state, "p"); len(got) != 2 {
		t.Fatalf("after delete = %v", got)
	}
	if state.ai.cfg.fetchCount != 2 {
		t.Fatalf("summary count after delete = %d, want 2", state.ai.cfg.fetchCount)
	}

	// The refresh returns the deleted row, but the merge skips the exclusion.
	state.aiFetchModels()
	pumpUntil(t, state, "second fetch", func() bool { return state.ai.cfg.fetch == nil })
	if got := modelNames(t, state, "p"); len(got) != 2 {
		t.Fatalf("refresh brought the excluded row back: %v", got)
	}
	if state.ai.cfg.fetchCount != 2 {
		t.Fatalf("summary count after refresh = %d, want 2", state.ai.cfg.fetchCount)
	}

	// Adding the name by hand takes the exclusion back and keeps the row.
	state.ai.cfg.modelInput = newModelInput()
	state.ai.cfg.modelInput.Insert("gpt-4o-mini")
	state.aiAddModel()
	excluded, err := db.ModelExclusions("p")
	if err != nil || excluded["gpt-4o-mini"] {
		t.Fatalf("adding by hand left the exclusion: %v, %v", excluded, err)
	}
	state.aiFetchModels()
	pumpUntil(t, state, "third fetch", func() bool { return state.ai.cfg.fetch == nil })
	found := false
	for _, m := range state.aiModelList("p") {
		if m.Name == "gpt-4o-mini" && m.Manual {
			found = true
		}
	}
	if !found {
		t.Fatalf("manual row lost after refresh: %+v", state.aiModelList("p"))
	}
}

// TestAIModelDeleteProtections: the in-use model, a model being probed and a
// CLI provider's built-in default row all keep their rows.
func TestAIModelDeleteProtections(t *testing.T) {
	model := &catalogModel{}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	models := []store.Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "gpt-4o-mini", Enabled: true, Discovered: true},
	}
	state, db := discoveryState(t, model, p, models)
	if err := db.SetProviderModel("p", "gpt-4o"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "p"

	state.aiDeleteModel(modelRow(t, state, "gpt-4o"))
	if got := modelNames(t, state, "p"); len(got) != 2 {
		t.Fatalf("deleting the model in use went through: %v", got)
	}

	state.ai.cfg.probeCancel = func() {}
	state.ai.cfg.probingProvider = "p"
	state.ai.cfg.probingModel = "gpt-4o-mini"
	state.aiDeleteModel(modelRow(t, state, "gpt-4o-mini"))
	if got := modelNames(t, state, "p"); len(got) != 2 {
		t.Fatalf("deleting a probing model went through: %v", got)
	}
	state.ai.cfg.probeCancel = nil
	state.ai.cfg.probingProvider, state.ai.cfg.probingModel = "", ""

	// A CLI provider's default row has no other way back, even when another
	// model holds the selection.
	codex := store.Provider{ID: "codex", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true}
	if err := db.SaveProvider(codex); err != nil {
		t.Fatal(err)
	}
	if err := db.SetProviderModel("codex", "gpt-5"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "codex"
	state.aiDeleteModel(modelRow(t, state, "default"))
	kept := false
	for _, m := range state.aiModelList("codex") {
		if m.Name == "default" {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("CLI default row was deleted: %+v", state.aiModelList("codex"))
	}
}

// TestAIModelClearKeepsListEmptyUntilManualRefresh: clearing a provider whose
// last refresh never succeeded must not auto-refetch on the next entry; only
// the refresh button brings the list back.
func TestAIModelClearKeepsListEmptyUntilManualRefresh(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o", "gpt-4o-mini"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	models := []store.Model{{ProviderID: "p", Name: "gpt-4o", Enabled: true, Manual: true}}
	state, _ := discoveryState(t, model, p, models)
	withKey(state, "p")

	state.aiClearModels("p")
	if got := modelNames(t, state, "p"); len(got) != 0 {
		t.Fatalf("clear left rows: %v", got)
	}
	state.aiRefreshExclusions()
	state.aiAutoFetchModels()
	if state.ai.cfg.fetch != nil {
		t.Fatal("cleared provider auto-fetched on the next entry")
	}
	if model.callCount() != 0 {
		t.Fatalf("provider called %d times after clear", model.callCount())
	}

	// The refresh button still repopulates the list.
	state.aiFetchModels()
	if state.ai.cfg.fetch == nil {
		t.Fatal("manual refresh after clear did not start")
	}
	pumpUntil(t, state, "refresh after clear", func() bool { return state.ai.cfg.fetch == nil })
	if got := modelNames(t, state, "p"); len(got) != 2 {
		t.Fatalf("manual refresh after clear = %v", got)
	}
}

// TestAIModelExclusionBeatsStaleRow: a discovered row an exclusion covers
// stays out of the catalog even when a stale copy of it is present (a sync
// record from another computer, or an older window's saved list).
func TestAIModelExclusionBeatsStaleRow(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o", "gpt-4o-mini"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	models := []store.Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "gpt-4o-mini", Enabled: true, Discovered: true},
	}
	state, db := discoveryState(t, model, p, models)

	// Exclude, then let a stale copy come back into the row list.
	if err := db.ExcludeModel("p", "gpt-4o-mini"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels("p", models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "p"

	state.aiFetchModels()
	pumpUntil(t, state, "fetch over stale row", func() bool { return state.ai.cfg.fetch == nil })
	if got := modelNames(t, state, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("excluded name came back through a stale row: %v", got)
	}
	if state.ai.cfg.fetchCount != 1 {
		t.Fatalf("summary count = %d, want 1", state.ai.cfg.fetchCount)
	}
}

// TestAIModelSummaryCountMatchesList: the fetch summary counts discovered rows
// only — a manual row the provider also returns and the CLI default option are
// not part of it — so the delete path recomputes the same number.
func TestAIModelSummaryCountMatchesList(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o", "gpt-4o-mini"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	models := []store.Model{{ProviderID: "p", Name: "gpt-4o-mini", Enabled: true, Manual: true}}
	state, _ := discoveryState(t, model, p, models)

	state.aiFetchModels()
	pumpUntil(t, state, "fetch with manual overlap", func() bool { return state.ai.cfg.fetch == nil })
	if state.ai.cfg.fetchCount != 1 {
		t.Fatalf("summary count = %d, want 1 (the manual row is not discovered)", state.ai.cfg.fetchCount)
	}
	state.aiDeleteModel(modelRow(t, state, "gpt-4o"))
	if state.ai.cfg.fetched || state.ai.cfg.fetchCount != 0 {
		t.Fatalf("after deleting the last discovered row: fetched %v count %d", state.ai.cfg.fetched, state.ai.cfg.fetchCount)
	}

	// The CLI default option is not counted as a model the fetch found.
	codex := store.Provider{ID: "codex", Name: "Codex", Kind: store.KindCodexCLI, Enabled: true}
	expected, _ := state.aiStore()
	if err := expected.SaveProvider(codex); err != nil {
		t.Fatal(err)
	}
	codexModel := &catalogModel{names: []string{"default", "gpt-5"}}
	base := state.options.AIProvider
	state.options.AIProvider = func(provider store.Provider) llm.Provider {
		if provider.ID == "codex" {
			return codexModel
		}
		return base(provider)
	}
	state.reloadAI()
	state.ai.cfg.selected = "codex"
	state.aiFetchModels()
	pumpUntil(t, state, "CLI fetch", func() bool { return state.ai.cfg.fetch == nil })
	if state.ai.cfg.fetchCount != 1 {
		t.Fatalf("CLI summary count = %d, want 1 (default is not counted)", state.ai.cfg.fetchCount)
	}
}

// TestAIModelDiscoveryOffSurvivesAIProviderImport: sync records never carry the
// discovery switch, so importing one cannot turn it back on; a provider new to
// this machine still starts with discovery on.
func TestAIModelDiscoveryOffSurvivesAIProviderImport(t *testing.T) {
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	state, db := discoveryState(t, nil, p, nil)
	if err := db.SetProviderAutoModels("p", false); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()

	list := state.savedAIProviderCollection(false)
	if list == nil || len(*list) != 1 {
		t.Fatalf("collection = %v", list)
	}
	raw, err := json.Marshal(*list)
	if err != nil {
		t.Fatal(err)
	}
	var records []savedAIProvider
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	state.importAIProviderCollections(&records, nil)

	providers, err := db.Providers()
	if err != nil || len(providers) != 1 {
		t.Fatalf("providers = %+v, %v", providers, err)
	}
	if providers[0].AutoModels {
		t.Fatal("import turned discovery back on")
	}

	// A provider this machine has never seen starts with discovery on.
	records = append(records, savedAIProvider{ID: "q", Name: "Q", Kind: store.KindOpenAI, BaseURL: "https://y", Enabled: true})
	state.importAIProviderCollections(&records, nil)
	providers, err = db.Providers()
	if err != nil || len(providers) != 2 {
		t.Fatalf("providers after import = %+v, %v", providers, err)
	}
	for _, provider := range providers {
		if provider.ID == "q" && !provider.AutoModels {
			t.Fatal("a new provider from an import record did not start with discovery on")
		}
	}
}
