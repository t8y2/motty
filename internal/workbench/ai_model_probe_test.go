package workbench

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/probe"
	"motty/internal/ai/store"
)

func TestAIModelFilterExcludesNonChatModels(t *testing.T) {
	world := newSettingsWorld(t, newLister(
		"deepseek-chat",
		"deepseek-reasoner",
		"text-embedding-3-small",
		"bge-rerank-v2",
	))
	state := world.state
	provider := world.addOpenAI(t, "Custom", "https://api.example.com/v1", "key-123")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}

	models := []store.Model{
		{ProviderID: provider.ID, Name: "deepseek-chat", Enabled: true},
		{ProviderID: provider.ID, Name: "deepseek-reasoner", Enabled: true},
		{ProviderID: provider.ID, Name: "text-embedding-3-small", Enabled: false},
		{ProviderID: provider.ID, Name: "bge-rerank-v2", Enabled: false},
	}
	if err := db.SaveModels(provider.ID, models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()

	// Only chat and reasoning models should be returned; embedding and rerank are excluded
	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 2 {
		t.Fatalf("expected 2 chat models, got %d: %v", len(filtered), filtered)
	}
	if filtered[0].Name != "deepseek-chat" || filtered[1].Name != "deepseek-reasoner" {
		t.Fatalf("unexpected filtered models: %v", filtered)
	}

	total, enabled := state.aiModelsOf(provider.ID)
	if total != 2 || enabled != 2 {
		t.Fatalf("expected total=2, enabled=2; got total=%d, enabled=%d", total, enabled)
	}

	// Mark one as successful probe
	state.aiSetProbeResult(provider.ID, "deepseek-chat", probe.Result{
		Status:  probe.StatusSuccess,
		Latency: 120 * time.Millisecond,
	})
	res, ok := state.aiGetProbeResult(provider.ID, "deepseek-chat")
	if !ok || res.Status != probe.StatusSuccess || res.Latency != 120*time.Millisecond {
		t.Fatalf("probe result not stored properly: %+v", res)
	}
}

func TestAIModelProbeAllAndCancel(t *testing.T) {
	world := newSettingsWorld(t, newLister("model-1", "model-2"))
	state := world.state
	provider := world.addOpenAI(t, "Custom", "https://api.example.com/v1", "key-123")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: provider.ID, Name: "model-1", Enabled: true},
		{ProviderID: provider.ID, Name: "model-2", Enabled: true},
	}
	_ = db.SaveModels(provider.ID, models)
	state.reloadAI()

	// Click probe all opens the probe configuration dialog
	state.Click(hitAISetModelProbeAll)
	if state.ai.cfg.dialog != aiDialogProbe {
		t.Fatalf("expected dialog to be aiDialogProbe, got %v", state.ai.cfg.dialog)
	}

	// Change parameters in dialog
	clickSettingsChoice(t, state, "2")
	clickSettingsChoice(t, state, "10s")
	if got := state.aiProbeConcurrency(); got != 2 {
		t.Fatalf("expected concurrency 2, got %d", got)
	}
	if got := state.aiProbeTimeout(); got != 10*time.Second {
		t.Fatalf("expected timeout 10s, got %v", got)
	}

	// Click start probe
	state.Click(hitAISetProbeStart)
	if state.ai.cfg.dialog != aiDialogNone {
		t.Fatalf("expected dialog to close, got %v", state.ai.cfg.dialog)
	}
	if state.ai.cfg.probeCancel == nil {
		t.Fatal("expected probeCancel to be set during probe all")
	}

	// While probing, clicking probe all button cancels probing
	state.Click(hitAISetModelProbeAll)
	if state.ai.cfg.probeCancel != nil {
		t.Fatal("expected probeCancel to be cleared after cancel")
	}
}

type codexBatchProbeClient struct{ *lister }

// RunSession produces a reply without launching a real CLI or spending quota.
func (*codexBatchProbeClient) RunSession(_ context.Context, _ llm.Request, _ func(context.Context, llm.ToolCall) gate.Result, emit func(llm.Event)) error {
	emit(llm.Event{Kind: llm.EventText, Text: "OK"})
	return nil
}

// TestCodexProbeAll runs the model settings action through the native session path.
func TestCodexProbeAll(t *testing.T) {
	client := &codexBatchProbeClient{newLister()}
	world := newSettingsWorldWith(t, client.lister, func(options *Options) {
		options.AIProvider = func(store.Provider) llm.Provider { return client }
	})
	state := world.state
	db := world.db(t)
	provider := store.Provider{ID: "codex", Name: "Codex CLI", Kind: store.KindCodexCLI, Enabled: true}
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: provider.ID, Name: "default", Enabled: true},
		{ProviderID: provider.ID, Name: "codex-model", Enabled: true, Discovered: true},
	}
	if err := db.SaveModels(provider.ID, models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = provider.ID
	canvas, _ := world.paint()
	if !slices.ContainsFunc(canvas.Hits(), func(hit gfx.Hit) bool { return hit.ID == hitAISetModelProbeAll }) {
		t.Fatal("expected a Probe all button for Codex")
	}
	state.Click(hitAISetModelProbeAll)
	if state.ai.cfg.dialog != aiDialogProbe || state.aiProbeConcurrency() != 1 {
		t.Fatal("expected the Codex probe dialog with single-worker default")
	}
	state.Click(hitAISetProbeStart)
	pumpSettings(t, state, "Codex batch probe results", func() bool { return state.ai.cfg.probeCancel == nil })
	_, available, failed, _ := state.aiModelCounts(provider.ID)
	if available != len(models) || failed != 0 {
		t.Fatalf("Codex batch probe got %d available, %d failed", available, failed)
	}
}

func TestAIModelPagination(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Custom", "https://api.example.com/v1", "key-123")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	// Add 9 models (page size is 8)
	var models []store.Model
	for i := 1; i <= 9; i++ {
		models = append(models, store.Model{
			ProviderID: provider.ID,
			Name:       fmt.Sprintf("chat-model-%d", i),
			Enabled:    true,
		})
	}
	if err := db.SaveModels(provider.ID, models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()

	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 9 {
		t.Fatalf("expected 9 models, got %d", len(filtered))
	}

	if state.ai.cfg.page != 0 {
		t.Fatalf("expected page 0, got %d", state.ai.cfg.page)
	}

	// Clicking Next should advance to page 1
	state.Click(hitAISetModelNext)
	if state.ai.cfg.page != 1 {
		t.Fatalf("expected page 1, got %d", state.ai.cfg.page)
	}

	// Clicking Next on the last page should clamp to page 1
	state.Click(hitAISetModelNext)
	if state.ai.cfg.page != 1 {
		t.Fatalf("expected page 1, got %d", state.ai.cfg.page)
	}

	// Clicking Prev should go back to page 0
	state.Click(hitAISetModelPrev)
	if state.ai.cfg.page != 0 {
		t.Fatalf("expected page 0, got %d", state.ai.cfg.page)
	}
}

func TestAIProbeDialogChoicesMoveWithArrowKeys(t *testing.T) {
	world := newSettingsWorld(t, newLister("model-1"))
	state := world.state
	state.Click(hitAISetModelProbeAll)
	current := settingsChoiceHit(t, state, "4")
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: current.ID, Key: gfx.KeyRight})
	if !result.Handled || !result.FocusVisible || result.Focus.IsZero() || result.Activate != result.Focus {
		t.Fatalf("Right in the concurrency choice = %+v", result)
	}
	var canvas gfx.Canvas
	canvas.BeginEventPass(result.Activate, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	canvas.EndEventPass()
	if got := state.aiProbeConcurrency(); got != 8 {
		t.Fatalf("concurrency after Right = %d, want 8", got)
	}
}

func TestAIModelProbeConcurrencyAndTimeoutOptions(t *testing.T) {
	world := newSettingsWorld(t, newLister("model-1"))
	state := world.state

	// Default values
	if got := state.aiProbeConcurrency(); got != 4 {
		t.Fatalf("expected default concurrency 4, got %d", got)
	}
	if got := state.aiProbeTimeout(); got != 15*time.Second {
		t.Fatalf("expected default timeout 15s, got %v", got)
	}

	// The choices are in the probe dialog.
	state.Click(hitAISetModelProbeAll)
	if state.ai.cfg.dialog != aiDialogProbe {
		t.Fatalf("expected the probe dialog, got %v", state.ai.cfg.dialog)
	}

	// Change concurrency
	clickSettingsChoice(t, state, "1")
	if got := state.aiProbeConcurrency(); got != 1 {
		t.Fatalf("expected concurrency 1, got %d", got)
	}
	clickSettingsChoice(t, state, "8")
	if got := state.aiProbeConcurrency(); got != 8 {
		t.Fatalf("expected concurrency 8, got %d", got)
	}

	// Change timeout
	clickSettingsChoice(t, state, "5s")
	if got := state.aiProbeTimeout(); got != 5*time.Second {
		t.Fatalf("expected timeout 5s, got %v", got)
	}
	clickSettingsChoice(t, state, "30s")
	if got := state.aiProbeTimeout(); got != 30*time.Second {
		t.Fatalf("expected timeout 30s, got %v", got)
	}
}

func TestAIModelFilterAndCounts(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Custom", "https://api.example.com/v1", "key-123")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: provider.ID, Name: "chat-m1", Enabled: true},
		{ProviderID: provider.ID, Name: "chat-m2", Enabled: false},
		{ProviderID: provider.ID, Name: "chat-m3", Enabled: true},
		{ProviderID: provider.ID, Name: "chat-m4", Enabled: false},
	}
	if err := db.SaveModels(provider.ID, models); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()

	state.aiSetProbeResult(provider.ID, "chat-m1", probe.Result{Status: probe.StatusSuccess, Latency: 200 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "chat-m2", probe.Result{Status: probe.StatusFailed, Error: "timeout"})
	state.aiSetProbeResult(provider.ID, "chat-m3", probe.Result{Status: probe.StatusSuccess, Latency: 100 * time.Millisecond})
	// chat-m4 has no probe result

	total, avail, fail, en := state.aiModelCounts(provider.ID)
	if total != 4 || avail != 2 || fail != 1 || en != 2 {
		t.Fatalf("unexpected counts: total=%d, avail=%d, fail=%d, en=%d", total, avail, fail, en)
	}

	// Filter: Available
	state.Click(hitAISetFilterAvailable)
	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 2 || filtered[0].Name != "chat-m1" || filtered[1].Name != "chat-m3" {
		t.Fatalf("unexpected available models: %v", filtered)
	}

	// Filter: Failed
	state.Click(hitAISetFilterFailed)
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 1 || filtered[0].Name != "chat-m2" {
		t.Fatalf("unexpected failed models: %v", filtered)
	}

	// Filter: Enabled
	state.Click(hitAISetFilterEnabled)
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 2 || filtered[0].Name != "chat-m1" || filtered[1].Name != "chat-m3" {
		t.Fatalf("unexpected enabled models: %v", filtered)
	}

	// Filter: All
	state.Click(hitAISetFilterAll)
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 {
		t.Fatalf("unexpected all models count: %d", len(filtered))
	}
}

func TestAIModelSortLatencyAndName(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Custom", "https://api.example.com/v1", "key-123")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: provider.ID, Name: "model-c", Enabled: true},
		{ProviderID: provider.ID, Name: "model-a", Enabled: true},
		{ProviderID: provider.ID, Name: "model-b", Enabled: true},
		{ProviderID: provider.ID, Name: "model-fail", Enabled: true},
	}
	_ = db.SaveModels(provider.ID, models)
	state.reloadAI()

	state.aiSetProbeResult(provider.ID, "model-c", probe.Result{Status: probe.StatusSuccess, Latency: 500 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-a", probe.Result{Status: probe.StatusSuccess, Latency: 100 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-b", probe.Result{Status: probe.StatusSuccess, Latency: 300 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-fail", probe.Result{Status: probe.StatusFailed})

	// Latency ascending: model-a (100ms) -> model-b (300ms) -> model-c (500ms) -> model-fail
	state.Click(hitAISetSortLatencyAsc)
	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 || filtered[0].Name != "model-a" || filtered[1].Name != "model-b" || filtered[2].Name != "model-c" || filtered[3].Name != "model-fail" {
		t.Fatalf("unexpected latency asc order: %v", filtered)
	}

	// Latency descending: model-c (500ms) -> model-b (300ms) -> model-a (100ms) -> model-fail
	state.Click(hitAISetSortLatencyDesc)
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 || filtered[0].Name != "model-c" || filtered[1].Name != "model-b" || filtered[2].Name != "model-a" || filtered[3].Name != "model-fail" {
		t.Fatalf("unexpected latency desc order: %v", filtered)
	}

	// Name ascending: model-a -> model-b -> model-c -> model-fail
	state.Click(hitAISetSortNameAsc)
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 || filtered[0].Name != "model-a" || filtered[1].Name != "model-b" || filtered[2].Name != "model-c" || filtered[3].Name != "model-fail" {
		t.Fatalf("unexpected name asc order: %v", filtered)
	}
}

func TestAIModelDefaultPinnedToTop(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Custom", "https://api.example.com/v1", "key-123")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: provider.ID, Name: "model-fast", Enabled: true},
		{ProviderID: provider.ID, Name: "model-slow", Enabled: true},
	}
	_ = db.SaveModels(provider.ID, models)
	// Set model-slow as default
	if err := db.SetDefaultModel(provider.ID, "model-slow"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()

	state.aiSetProbeResult(provider.ID, "model-fast", probe.Result{Status: probe.StatusSuccess, Latency: 50 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-slow", probe.Result{Status: probe.StatusSuccess, Latency: 800 * time.Millisecond})

	// Even though model-fast has lower latency, model-slow must be pinned to top (index 0)
	state.Click(hitAISetSortLatencyAsc)
	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 2 {
		t.Fatalf("expected 2 models, got %d", len(filtered))
	}
	if filtered[0].Name != "model-slow" {
		t.Fatalf("expected default model-slow to be pinned at index 0, got %s", filtered[0].Name)
	}
	if filtered[1].Name != "model-fast" {
		t.Fatalf("expected model-fast at index 1, got %s", filtered[1].Name)
	}
}

func TestAIModelSearchFiltersResetsPageAndClears(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	p1 := world.addOpenAI(t, "Alpha", "https://api.example.com/v1", "key-123")
	p2 := world.addOpenAI(t, "Zulu", "https://backup.example.com/v1", "key-456")

	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: p1.ID, Name: "anthropic/claude-opus-4", Enabled: false},
		{ProviderID: p1.ID, Name: "anthropic/claude-sonnet-4", Enabled: true},
		{ProviderID: p1.ID, Name: "google/gemini-2.5-pro", Enabled: true},
		{ProviderID: p1.ID, Name: "openai/gpt-4o", Enabled: true},
		{ProviderID: p1.ID, Name: "openai/gpt-4.1", Enabled: true},
		{ProviderID: p1.ID, Name: "openai/o3", Enabled: true},
		{ProviderID: p1.ID, Name: "meta/llama-3.3-70b", Enabled: true},
		{ProviderID: p1.ID, Name: "mistral/mistral-large", Enabled: true},
		{ProviderID: p1.ID, Name: "qwen/qwen-2.5-72b", Enabled: true},
		{ProviderID: p1.ID, Name: "deepseek/deepseek-chat", Enabled: true},
	}
	if err := db.SaveModels(p1.ID, models); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels(p2.ID, []store.Model{
		{ProviderID: p2.ID, Name: "gpt-4o-mini", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.Click(hitAISetProviderRow.At(0))
	world.paint()

	// Move to page 2 first; typing a search query should reset page back to 0.
	state.Click(hitAISetModelNext)
	if state.ai.cfg.page != 1 {
		t.Fatalf("expected page 1 before search, got %d", state.ai.cfg.page)
	}

	world.typeInto(t, hitAISetModelSearch, "CLAUDE 4")
	_, texts := world.paint()
	if state.ai.cfg.page != 0 {
		t.Fatalf("expected search to reset page to 0, got %d", state.ai.cfg.page)
	}
	if total, _, _, enabled := state.aiModelCounts(p1.ID); total != 2 || enabled != 1 {
		t.Fatalf("expected synced filter counts total=2 enabled=1, got total=%d enabled=%d", total, enabled)
	}
	wantAllTab := fmt.Sprintf("%s (2)", state.messages.AISettings.ModelFilterAll)
	foundAllTab := false
	for _, txt := range texts {
		if txt == wantAllTab {
			foundAllTab = true
			break
		}
	}
	if !foundAllTab {
		t.Fatalf("expected filter tab %q to sync with search in %v", wantAllTab, texts)
	}
	filtered := state.aiFilteredModels(p1.ID)
	if len(filtered) != 2 || filtered[0].Name != "anthropic/claude-opus-4" || filtered[1].Name != "anthropic/claude-sonnet-4" {
		t.Fatalf("unexpected search results: %v", filtered)
	}

	// Combine search with the Enabled filter.
	state.Click(hitAISetFilterEnabled)
	filtered = state.aiFilteredModels(p1.ID)
	if len(filtered) != 1 || filtered[0].Name != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected only enabled claude 4 model, got %v", filtered)
	}

	// Row action must act on the filtered model, not the unfiltered index 0.
	state.Click(hitAISetModelUse.At(0))
	if state.ai.settings.defaultModel != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected default model to switch to anthropic/claude-sonnet-4, got %q", state.ai.settings.defaultModel)
	}

	// Non-matching query displays the dedicated empty search message.
	state.Click(hitAISetFilterAll)
	state.ai.cfg.modelSearch = newModelSearch()
	world.typeInto(t, hitAISetModelSearch, "nonexistent-model")
	canvas, texts := world.paint()
	wantEmpty := state.messages.AISettings.ModelsSearchEmpty
	foundEmpty := false
	for _, txt := range texts {
		if txt == wantEmpty {
			foundEmpty = true
			break
		}
	}
	if !foundEmpty {
		t.Fatalf("expected search empty text %q in %v", wantEmpty, texts)
	}

	// Clicking the clear button empties the search query.
	clearHit, ok := hitByLabelAny(canvas, state.messages.SearchClear)
	if !ok {
		t.Fatalf("expected search clear button %q to be painted", state.messages.SearchClear)
	}
	clickInEventPass(t, state, gfx.Size{Width: 1400, Height: 3200}, clearHit.ID)
	world.paint()
	if got := state.ai.cfg.modelSearch.String(); got != "" {
		t.Fatalf("expected search to clear via clear button, got %q", got)
	}
	if len(state.aiFilteredModels(p1.ID)) != len(models) {
		t.Fatalf("expected all %d models after clearing search, got %d", len(models), len(state.aiFilteredModels(p1.ID)))
	}

	// Escape on the search box clears a non-empty query.
	world.typeInto(t, hitAISetModelSearch, "qwen")
	world.paint()
	if res := state.Key(gfx.KeyEvent{Target: hitAISetModelSearch, Key: gfx.KeyEscape}); !res.Handled {
		t.Fatal("expected Escape on non-empty model search to be handled")
	}
	if got := state.ai.cfg.modelSearch.String(); got != "" {
		t.Fatalf("expected Escape to clear search, got %q", got)
	}

	// Switching providers clears any active model search query.
	world.typeInto(t, hitAISetModelSearch, "deepseek")
	state.Click(hitAISetProviderRow.At(1))
	if got := state.ai.cfg.modelSearch.String(); got != "" {
		t.Fatalf("expected provider switch to clear model search, got %q", got)
	}
}
