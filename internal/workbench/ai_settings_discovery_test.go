package workbench

import (
	"context"
	"encoding/json"
	"path/filepath"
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

// secondWindow opens a second settings window on the same AI database: its
// own store connection and its own cache of providers and models, the way a
// second application window has them. Changes it writes are invisible to the
// first window until it reads them back. Its own state file keeps the AI
// provider records of the two windows apart, so what the test measures is the
// database both windows share; AISettingsChanged is dropped so the second
// window's saves do not drive application side effects.
func secondWindow(t *testing.T, state *State) *State {
	t.Helper()
	options := state.options
	options.AISettingsChanged = nil
	options.StatePath = filepath.Join(t.TempDir(), "state.json")
	other := newTestState(t, options)
	t.Cleanup(other.Close)
	if _, err := other.aiStore(); err != nil {
		t.Fatal(err)
	}
	other.reloadAI()
	return other
}

// storedModels lists one provider's stored rows, the truth both windows share.
func storedModels(t *testing.T, state *State, providerID string) []string {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	list, err := db.Models()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, model := range list {
		if model.ProviderID == providerID {
			names = append(names, model.Name)
		}
	}
	return names
}

// TestAIModelFetchDroppedWhenAnotherWindowTurnsDiscoveryOff: window A starts a
// fetch; a second window sharing the same database turns discovery off while
// the request runs. The delayed result must not write a catalog, and A reads
// the stored choice back instead of reporting a fetch.
func TestAIModelFetchDroppedWhenAnotherWindowTurnsDiscoveryOff(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}, block: make(chan struct{}), finished: make(chan struct{})}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	a, db := discoveryState(t, model, p, nil)
	other := secondWindow(t, a)

	a.aiFetchModels()
	if a.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	// Window B turns discovery off through its own provider form.
	other.ai.cfg.selected = "p"
	other.aiOpenProviderForm("p")
	other.ai.cfg.formAutoModels = aiFormAutoModelsOff
	other.aiSubmitProvider()
	providers, err := db.Providers()
	if err != nil || len(providers) != 1 || providers[0].AutoModels {
		t.Fatalf("window B saved discovery off = %+v, %v", providers, err)
	}

	close(model.block)
	<-model.finished
	pumpUntil(t, a, "delayed fetch settled", func() bool { return a.ai.cfg.fetch == nil })
	if got := storedModels(t, a, "p"); len(got) != 0 {
		t.Fatalf("a delayed fetch wrote into a provider with discovery off: %v", got)
	}
	if got := modelNames(t, a, "p"); len(got) != 0 {
		t.Fatalf("window A shows rows that were never stored: %v", got)
	}
	if a.ai.cfg.fetched {
		t.Fatal("a dropped fetch left a fetch summary")
	}
	// Window A has read the choice back, so its own controls agree with it.
	selected, ok := a.aiSelectedProvider()
	if !ok || selected.AutoModels {
		t.Fatalf("window A still shows discovery on: %+v", selected)
	}
	a.aiFetchModels()
	if a.ai.cfg.fetch != nil {
		t.Fatal("window A started another fetch after reading discovery off back")
	}
}

// TestAIModelFetchDroppedWhenAnotherWindowClearsCatalog: window A starts a
// fetch; a second window sharing the same database clears the catalog while
// the request runs. The delayed result must not refill the cleared list, and
// the list stays empty until someone refreshes again.
func TestAIModelFetchDroppedWhenAnotherWindowClearsCatalog(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o", "gpt-4o-mini"}, block: make(chan struct{}), finished: make(chan struct{})}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	models := []store.Model{{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true}}
	a, db := discoveryState(t, model, p, models)
	other := secondWindow(t, a)

	a.aiFetchModels()
	if a.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	other.ai.cfg.selected = "p"
	other.aiClearModels("p")
	if got := storedModels(t, a, "p"); len(got) != 0 {
		t.Fatalf("window B clear left rows: %v", got)
	}

	close(model.block)
	<-model.finished
	pumpUntil(t, a, "delayed fetch settled", func() bool { return a.ai.cfg.fetch == nil })
	if got := storedModels(t, a, "p"); len(got) != 0 {
		t.Fatalf("a delayed fetch refilled the cleared catalog: %v", got)
	}
	if got := modelNames(t, a, "p"); len(got) != 0 {
		t.Fatalf("window A shows rows the clear removed: %v", got)
	}
	if a.ai.cfg.fetched {
		t.Fatal("a dropped fetch left a fetch summary")
	}

	// An explicit refresh afterwards is a new discovery and does fill the list.
	refreshed := &catalogModel{names: []string{"gpt-4o", "gpt-4o-mini"}}
	a.options.AIProvider = func(store.Provider) llm.Provider { return refreshed }
	a.aiFetchModels()
	if a.ai.cfg.fetch == nil {
		t.Fatal("manual refresh after the clear did not start")
	}
	pumpUntil(t, a, "refresh after clear", func() bool { return a.ai.cfg.fetch == nil })
	if got := storedModels(t, a, "p"); len(got) != 2 {
		t.Fatalf("manual refresh after clear = %v, want the two fetched rows", got)
	}
	if !a.ai.cfg.fetched || a.ai.cfg.fetchCount != 2 {
		t.Fatalf("summary after the refresh = fetched %v count %d, want 2", a.ai.cfg.fetched, a.ai.cfg.fetchCount)
	}
	if unwrapped, err := db.Models(); err != nil || len(unwrapped) != 2 {
		t.Fatalf("stored rows after refresh = %+v, %v", unwrapped, err)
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

// TestAIModelFetchKeepsRowAnotherWindowDeleted: window A starts a fetch; while
// the request runs, a second window sharing the database deletes a manual row.
// The merge reads the rows stored at write time, so the fetch still lands and
// the deleted row stays gone.
func TestAIModelFetchKeepsRowAnotherWindowDeleted(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}, block: make(chan struct{}), finished: make(chan struct{})}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	seed := []store.Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "gpt-4o-mini", Enabled: true, Manual: true},
	}
	a, db := discoveryState(t, model, p, seed)
	if err := db.SetDefaultModel("p", "gpt-4o"); err != nil {
		t.Fatal(err)
	}
	a.reloadAI()
	a.ai.cfg.selected = "p"
	b := secondWindow(t, a)

	a.aiFetchModels()
	if a.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	// Window B deletes the manual row through its own UI.
	b.ai.cfg.selected = "p"
	b.aiDeleteModel(modelRow(t, b, "gpt-4o-mini"))
	if got := storedModels(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("window B delete left rows: %v", got)
	}

	close(model.block)
	<-model.finished
	pumpUntil(t, a, "delayed fetch settled", func() bool { return a.ai.cfg.fetch == nil })
	if got := storedModels(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("the deleted manual row came back: %v", got)
	}
	if got := modelNames(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("window A shows the deleted manual row: %v", got)
	}
	if !a.ai.cfg.fetched || a.ai.cfg.fetchCount != 1 {
		t.Fatalf("the fetch did not land: fetched %v count %d", a.ai.cfg.fetched, a.ai.cfg.fetchCount)
	}
}

// TestAIModelFetchKeepsRowAnotherWindowAdded: window A starts a fetch; while
// the request runs, a second window sharing the database adds a manual row.
// The merge reads the rows stored at write time, so the fetch lands with the
// added row still in place.
func TestAIModelFetchKeepsRowAnotherWindowAdded(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}, block: make(chan struct{}), finished: make(chan struct{})}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	a, db := discoveryState(t, model, p, nil)
	if err := db.SetDefaultModel("p", "gpt-4o"); err != nil {
		t.Fatal(err)
	}
	a.reloadAI()
	a.ai.cfg.selected = "p"
	b := secondWindow(t, a)

	a.aiFetchModels()
	if a.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	// Window B adds a chat-model name by hand through its own UI.
	b.ai.cfg.selected = "p"
	b.ai.cfg.modelInput = newModelInput()
	b.ai.cfg.modelInput.Insert("gpt-4o-mini")
	b.aiAddModel()
	if got := storedModels(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o-mini" {
		t.Fatalf("window B add left rows: %v", got)
	}

	close(model.block)
	<-model.finished
	pumpUntil(t, a, "delayed fetch settled", func() bool { return a.ai.cfg.fetch == nil })
	got := storedModels(t, a, "p")
	if len(got) != 2 || got[0] != "gpt-4o" || got[1] != "gpt-4o-mini" {
		t.Fatalf("the fetched row and the added row did not both survive: %v", got)
	}
	if !a.ai.cfg.fetched || a.ai.cfg.fetchCount != 1 {
		t.Fatalf("the fetch did not land: fetched %v count %d", a.ai.cfg.fetched, a.ai.cfg.fetchCount)
	}
}

// TestAIModelFetchMergesSameWindowEditsDuringFetch: the user presses Refresh,
// then flips a model switch, adds a row and picks another model before the
// response arrives. The merge runs inside the write transaction against the
// rows stored at that moment, so the fetched models land and every edit made
// meanwhile survives — none of them may fence the whole result off.
func TestAIModelFetchMergesSameWindowEditsDuringFetch(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4.1", "gpt-4o", "gpt-4o-mini"}, block: make(chan struct{}), finished: make(chan struct{})}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	seed := []store.Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "gpt-4o-mini", Enabled: true, Discovered: true},
	}
	state, db := discoveryState(t, model, p, seed)
	if err := db.SetDefaultModel("p", "gpt-4o"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = "p"
	withKey(state, "p")

	state.aiFetchModels()
	if state.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	// Same window, while the request runs: pick another model, switch the
	// model that is no longer in use off, and add a manual row.
	state.aiUseModel(modelRow(t, state, "gpt-4o-mini"))
	state.aiToggleModel(modelRow(t, state, "gpt-4o"))
	state.ai.cfg.modelInput = newModelInput()
	state.ai.cfg.modelInput.Insert("hand-model")
	state.aiAddModel()

	close(model.block)
	<-model.finished
	pumpUntil(t, state, "delayed fetch settled", func() bool { return state.ai.cfg.fetch == nil })

	rows := map[string]store.Model{}
	stored, err := db.Models()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range stored {
		if row.ProviderID == "p" {
			rows[row.Name] = row
		}
	}
	if len(rows) != 4 {
		t.Fatalf("rows after the merge = %v, want the fetched models and the manual row", rows)
	}
	if row, ok := rows["gpt-4.1"]; !ok || !row.Discovered {
		t.Fatalf("the fetched model did not land: %+v, %v", rows, ok)
	}
	if row, ok := rows["gpt-4o"]; !ok || row.Enabled {
		t.Fatalf("the switch flipped during the fetch was lost: %+v", row)
	}
	if row, ok := rows["gpt-4o-mini"]; !ok || !row.Enabled {
		t.Fatalf("the model picked during the fetch lost its row: %+v", row)
	}
	if row, ok := rows["hand-model"]; !ok || !row.Manual || !row.Enabled {
		t.Fatalf("the row added during the fetch was lost: %+v", row)
	}
	if _, selections, err := db.ModelSelections(); err != nil || selections["p"] != "gpt-4o-mini" {
		t.Fatalf("the model picked during the fetch was lost: %v, %v", selections, err)
	}
	if !state.ai.cfg.fetched || state.ai.cfg.fetchCount != 3 {
		t.Fatalf("the fetch did not land with a summary: fetched %v count %d", state.ai.cfg.fetched, state.ai.cfg.fetchCount)
	}
}

// TestAIModelFetchDoesNotResurrectRowAnotherWindowDeleted is the merge-side
// regression: A caches a manual row, B deletes it in the database without
// refreshing A's cache, and A then runs its own fetch to completion. Merging
// the cached list would resurrect the row; merging the stored rows keeps it
// gone.
func TestAIModelFetchDoesNotResurrectRowAnotherWindowDeleted(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	seed := []store.Model{
		{ProviderID: "p", Name: "gpt-4o", Enabled: true, Discovered: true},
		{ProviderID: "p", Name: "gpt-4o-mini", Enabled: true, Manual: true},
	}
	a, db := discoveryState(t, model, p, seed)
	// The discovered row holds the selection so the manual row is deletable.
	if err := db.SetDefaultModel("p", "gpt-4o"); err != nil {
		t.Fatal(err)
	}
	a.reloadAI()
	a.ai.cfg.selected = "p"
	b := secondWindow(t, a)

	// A has the manual row cached before B removes it from the shared
	// database; A never reloads, so its cache still holds the row.
	if got := modelNames(t, a, "p"); len(got) != 2 {
		t.Fatalf("window A did not start with both rows cached: %v", got)
	}
	b.ai.cfg.selected = "p"
	b.aiDeleteModel(modelRow(t, b, "gpt-4o-mini"))
	if got := storedModels(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("window B delete left rows: %v", got)
	}

	a.aiFetchModels()
	pumpUntil(t, a, "fetch after the delete", func() bool { return a.ai.cfg.fetch == nil })
	if got := storedModels(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("the deleted manual row was resurrected: %v", got)
	}
	if got := modelNames(t, a, "p"); len(got) != 1 || got[0] != "gpt-4o" {
		t.Fatalf("window A resurrected the deleted manual row: %v", got)
	}
}

// TestAIModelFirstFetchEnablesAndSelectsSameRow: the first refresh of a
// provider that holds no rows switches on the row it selects as the default,
// even when the provider lists its models in another order than the sorted
// list the panel shows.
func TestAIModelFirstFetchEnablesAndSelectsSameRow(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o", "claude-3"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	state, db := discoveryState(t, model, p, nil)
	withKey(state, "p")

	state.aiFetchModels()
	if state.ai.cfg.fetch == nil {
		t.Fatal("fetch did not start")
	}
	pumpUntil(t, state, "first refresh", func() bool { return state.ai.cfg.fetch == nil })

	rows, err := db.Models()
	if err != nil {
		t.Fatal(err)
	}
	var enabled []string
	for _, row := range rows {
		if row.ProviderID == "p" && row.Enabled {
			enabled = append(enabled, row.Name)
		}
	}
	if len(enabled) != 1 || enabled[0] != "claude-3" {
		t.Fatalf("enabled rows after the first refresh = %v, want only the sorted first row [claude-3]", enabled)
	}
	providerID, name, ok, err := db.DefaultModel()
	if err != nil || !ok || providerID != "p" || name != enabled[0] {
		t.Fatalf("default model after the first refresh = %q/%q ok=%v err=%v, want p/%s", providerID, name, ok, err, enabled[0])
	}
}

// TestAIModelRefreshAfterAnotherWindowTurnsDiscoveryOffStaysOffline: window A
// still caches discovery on, window B turns it off in the shared database.
// Pressing Refresh in A reads the stored switch together with the revision
// before dispatching, so no request reaches the provider and A's controls
// follow the stored choice.
func TestAIModelRefreshAfterAnotherWindowTurnsDiscoveryOffStaysOffline(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	a, db := discoveryState(t, model, p, nil)
	withKey(a, "p")
	other := secondWindow(t, a)

	other.ai.cfg.selected = "p"
	other.aiOpenProviderForm("p")
	other.ai.cfg.formAutoModels = aiFormAutoModelsOff
	other.aiSubmitProvider()
	providers, err := db.Providers()
	if err != nil || len(providers) != 1 || providers[0].AutoModels {
		t.Fatalf("window B saved discovery off = %+v, %v", providers, err)
	}
	// Window A has not read the choice back: its cache still says on.
	if cached, ok := a.aiSelectedProvider(); !ok || !cached.AutoModels {
		t.Fatalf("window A should still cache discovery on: %+v", cached)
	}

	a.aiFetchModels()
	if a.ai.cfg.fetch != nil {
		t.Fatal("refresh started after another window turned discovery off")
	}
	if got := model.callCount(); got != 0 {
		t.Fatalf("provider called %d times after discovery was turned off", got)
	}
	if a.ai.cfg.fetched || a.ai.cfg.fetchErr != "" {
		t.Fatalf("a refused refresh left a summary: fetched %v err %q", a.ai.cfg.fetched, a.ai.cfg.fetchErr)
	}
	if cached, ok := a.aiSelectedProvider(); !ok || cached.AutoModels {
		t.Fatalf("window A still shows discovery on: %+v", cached)
	}
	if got := storedModels(t, a, "p"); len(got) != 0 {
		t.Fatalf("the refused refresh wrote rows: %v", got)
	}
}

// TestAIModelAutoFetchAfterAnotherWindowTurnsDiscoveryOffStaysOffline: window
// A reaches its automatic discovery (settings open, provider switch) with
// discovery still cached on after window B turned it off. The stored switch
// stops the request before it leaves; the automatic try is not used up, so
// turning discovery back on still lets it run.
func TestAIModelAutoFetchAfterAnotherWindowTurnsDiscoveryOffStaysOffline(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	a, db := discoveryState(t, model, p, nil)
	withKey(a, "p")
	other := secondWindow(t, a)

	other.ai.cfg.selected = "p"
	other.aiOpenProviderForm("p")
	other.ai.cfg.formAutoModels = aiFormAutoModelsOff
	other.aiSubmitProvider()

	a.aiAutoFetchModels()
	if a.ai.cfg.fetch != nil {
		t.Fatal("auto discovery started after another window turned discovery off")
	}
	if got := model.callCount(); got != 0 {
		t.Fatalf("provider called %d times after discovery was turned off", got)
	}
	if cached, ok := a.aiSelectedProvider(); !ok || cached.AutoModels {
		t.Fatalf("window A still shows discovery on: %+v", cached)
	}

	// Discovery back on, read back into A: the automatic try still runs.
	if err := db.SetProviderAutoModels("p", true); err != nil {
		t.Fatal(err)
	}
	a.reloadAI()
	a.ai.cfg.selected = "p"
	withKey(a, "p")
	a.aiAutoFetchModels()
	if a.ai.cfg.fetch == nil {
		t.Fatal("auto discovery did not start with discovery back on")
	}
	pumpUntil(t, a, "auto discovery", func() bool { return a.ai.cfg.fetch == nil })
	if got := model.callCount(); got != 1 {
		t.Fatalf("provider called %d times, want 1", got)
	}
}

// TestAIModelFormSaveKeepsAnotherWindowsDiscoveryOff: window B turns
// discovery off; window A, whose cache still shows it on, opens the provider
// form and saves it without touching the switch. The stale switch must not be
// written back, while a deliberate move of the switch is still saved.
func TestAIModelFormSaveKeepsAnotherWindowsDiscoveryOff(t *testing.T) {
	model := &catalogModel{names: []string{"gpt-4o"}}
	p := store.Provider{ID: "p", Name: "P", Kind: store.KindOpenAI, BaseURL: "https://x", Enabled: true}
	a, db := discoveryState(t, model, p, nil)
	other := secondWindow(t, a)

	other.ai.cfg.selected = "p"
	other.aiOpenProviderForm("p")
	other.ai.cfg.formAutoModels = aiFormAutoModelsOff
	other.aiSubmitProvider()

	a.ai.cfg.selected = "p"
	a.aiOpenProviderForm("p")
	if a.ai.cfg.formAutoModels != aiFormAutoModelsOn {
		t.Fatalf("window A form switch = %q, want the stale on", a.ai.cfg.formAutoModels)
	}
	a.aiSubmitProvider()
	providers, err := db.Providers()
	if err != nil || len(providers) != 1 || providers[0].AutoModels {
		t.Fatalf("a stale form save turned discovery back on: %+v, %v", providers, err)
	}

	// A deliberate move of the switch is still saved.
	a.ai.cfg.selected = "p"
	a.aiOpenProviderForm("p")
	if a.ai.cfg.formAutoModels != aiFormAutoModelsOff {
		t.Fatalf("window A form switch = %q, want the reloaded off", a.ai.cfg.formAutoModels)
	}
	a.ai.cfg.formAutoModels = aiFormAutoModelsOn
	a.aiSubmitProvider()
	providers, err = db.Providers()
	if err != nil || len(providers) != 1 || !providers[0].AutoModels {
		t.Fatalf("moving the switch on was not saved: %+v, %v", providers, err)
	}
}
