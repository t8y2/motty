package workbench

import (
	"context"
	"fmt"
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

type cliBatchProbeClient struct{ *lister }

// RunSession produces a reply without launching a real CLI or spending quota.
func (*cliBatchProbeClient) RunSession(_ context.Context, _ llm.Request, _ func(context.Context, llm.ToolCall) gate.Result, emit func(llm.Event)) error {
	emit(llm.Event{Kind: llm.EventText, Text: "OK"})
	return nil
}

// TestCLIProbeAll checks the native batch probe for Codex and another CLI.
func TestCLIProbeAll(t *testing.T) {
	for _, kind := range []string{store.KindCodexCLI, store.KindQoderCLI} {
		t.Run(kind, func(t *testing.T) {
			client := &cliBatchProbeClient{newLister()}
			world := newSettingsWorldWith(t, client.lister, func(options *Options) {
				options.AIProvider = func(store.Provider) llm.Provider { return client }
			})
			state := world.state
			db := world.db(t)
			provider := store.Provider{ID: "cli", Name: "CLI", Kind: kind, Enabled: true}
			if err := db.SaveProvider(provider); err != nil {
				t.Fatal(err)
			}
			models := []store.Model{
				{ProviderID: provider.ID, Name: "default", Enabled: true},
				{ProviderID: provider.ID, Name: "cli-model", Enabled: true, Discovered: true},
			}
			if err := db.SaveModels(provider.ID, models); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			state.ai.cfg.selected = provider.ID
			canvas, _ := world.paint()
			if hit, ok := hitByID(canvas, hitAISetModelProbeAll); !ok || hit.Hint != state.messages.AISettings.ModelsProbeTip {
				t.Fatalf("batch probe button = %+v, want the quota tooltip", hit)
			}
			state.Click(hitAISetModelProbeAll)
			if state.ai.cfg.dialog != aiDialogProbe || state.aiProbeConcurrency() != 1 {
				t.Fatal("expected the probe dialog with single-worker default")
			}
			state.Click(hitAISetProbeStart)
			pumpSettings(t, state, "CLI batch probe results", func() bool { return state.ai.cfg.probeCancel == nil })
			for _, model := range models {
				if result, ok := state.aiGetProbeResult(provider.ID, model.Name); !ok || result.Status != probe.StatusSuccess {
					t.Fatalf("batch probe for %q got %+v", model.Name, result)
				}
			}
		})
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

// TestAIModelProbeRetry checks that a batch retry cannot revive a single-model error.
func TestAIModelProbeRetry(t *testing.T) {
	state := newSettingsWorld(t, newLister("model-1")).state
	cfg := &state.ai.cfg
	cfg.selected, cfg.probingModel = "provider", "model-1"
	state.aiSetProbeResult("provider", "model-1", probe.Result{Status: probe.StatusFailed, Error: context.DeadlineExceeded.Error(), TimedOut: true})
	cfg.probingModel = ""
	state.aiSetProbeResult("provider", "model-2", probe.Result{Status: probe.StatusSuccess})
	state.aiSetProbeResult("other", "model-1", probe.Result{Status: probe.StatusSuccess})
	if got, failed := state.aiModelsStatus(); !failed || got != "model-1: "+state.messages.AISettings.ProbeTimedOut {
		t.Fatalf("unexpected timeout message: %q", got)
	}
	state.aiSetProbeResult("provider", "model-1", probe.Result{Status: probe.StatusSuccess})
	if cfg.probeErrModel != "" {
		t.Fatal("successful retry retained the probe error")
	}
	cfg.probingModel = "model-1"
	state.aiSetProbeResult("provider", "model-1", probe.Result{Status: probe.StatusFailed, Error: "single failure"})
	cfg.probingModel = ""
	state.aiSetProbeResult("provider", "model-1", probe.Result{Status: probe.StatusRunning})
	state.aiSetProbeResult("provider", "model-1", probe.Result{Status: probe.StatusFailed, Error: "batch failure"})
	if got, failed := state.aiModelsStatus(); failed || got != "" {
		t.Fatalf("batch retry restored the banner: %q", got)
	}
}

func TestAIModelProbeConcurrencyAndTimeoutOptions(t *testing.T) {
	world := newSettingsWorld(t, newLister("model-1"))
	state := world.state

	// Default values
	if got := state.aiProbeConcurrency(); got != 4 {
		t.Fatalf("expected default concurrency 4, got %d", got)
	}
	if got := state.aiProbeTimeout(); got != 30*time.Second {
		t.Fatalf("expected default timeout 30s, got %v", got)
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

	clickSettingsChoice(t, state, fmt.Sprintf("%s (2)", state.messages.AISettings.ModelFilterEnabled))
	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 2 || filtered[0].Name != "chat-m1" || filtered[1].Name != "chat-m3" {
		t.Fatalf("unexpected enabled models: %v", filtered)
	}

	// Filter: All
	clickSettingsChoice(t, state, fmt.Sprintf("%s (4)", state.messages.AISettings.ModelFilterAll))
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
	if err := db.SaveModels(provider.ID, models); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel(provider.ID, "model-c"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()

	state.aiSetProbeResult(provider.ID, "model-c", probe.Result{Status: probe.StatusSuccess, Latency: 500 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-a", probe.Result{Status: probe.StatusSuccess, Latency: 100 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-b", probe.Result{Status: probe.StatusSuccess, Latency: 300 * time.Millisecond})
	state.aiSetProbeResult(provider.ID, "model-fail", probe.Result{Status: probe.StatusFailed})

	// The selected model-c stays in latency order, behind model-a and model-b.
	state.ai.cfg.modelSort = aiModelSortLatencyAsc
	filtered := state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 || filtered[0].Name != "model-a" || filtered[1].Name != "model-b" || filtered[2].Name != "model-c" || filtered[3].Name != "model-fail" {
		t.Fatalf("unexpected latency asc order: %v", filtered)
	}

	// Latency descending: model-c (500ms) -> model-b (300ms) -> model-a (100ms) -> model-fail
	state.ai.cfg.modelSort = aiModelSortLatencyDesc
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 || filtered[0].Name != "model-c" || filtered[1].Name != "model-b" || filtered[2].Name != "model-a" || filtered[3].Name != "model-fail" {
		t.Fatalf("unexpected latency desc order: %v", filtered)
	}

	// Name ascending: model-a -> model-b -> model-c -> model-fail
	state.ai.cfg.modelSort = aiModelSortNameAsc
	filtered = state.aiFilteredModels(provider.ID)
	if len(filtered) != 4 || filtered[0].Name != "model-a" || filtered[1].Name != "model-b" || filtered[2].Name != "model-c" || filtered[3].Name != "model-fail" {
		t.Fatalf("unexpected name asc order: %v", filtered)
	}
}

// TestCLIModelDefaultPinnedFirst keeps the CLI default above the sorted models.
func TestCLIModelDefaultPinnedFirst(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	db := world.db(t)
	provider := store.Provider{ID: "codex", Name: "Codex CLI", Kind: store.KindCodexCLI, Enabled: true}
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	models := []store.Model{
		{ProviderID: provider.ID, Name: "default", Enabled: true},
		{ProviderID: provider.ID, Name: "alpha", Enabled: true, Discovered: true},
		{ProviderID: provider.ID, Name: "zeta", Enabled: true, Discovered: true},
	}
	if err := db.SaveModels(provider.ID, models); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel(provider.ID, "zeta"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.aiSetProbeResult(provider.ID, "alpha", probe.Result{Status: probe.StatusSuccess, Latency: time.Millisecond})
	state.aiSetProbeResult(provider.ID, "zeta", probe.Result{Status: probe.StatusSuccess, Latency: 2 * time.Millisecond})
	for _, order := range []aiModelSort{aiModelSortDefault, aiModelSortNameAsc, aiModelSortLatencyAsc, aiModelSortLatencyDesc} {
		state.ai.cfg.modelSort = order
		filtered := state.aiFilteredModels(provider.ID)
		if len(filtered) != 3 || filtered[0].Name != "default" {
			t.Fatalf("sort %v: got %v, want CLI default first", order, filtered)
		}
	}
}

func TestAIModelSearchFiltersCollapsesAndClears(t *testing.T) {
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

	// Expand the list first; typing a search query should collapse it.
	state.Click(hitAISetModelsExpand)
	if !state.ai.cfg.modelsExpanded {
		t.Fatal("expected an expanded list before search")
	}

	world.typeInto(t, hitAISetModelSearch, "CLAUDE 4")
	_, texts := world.paint()
	if state.ai.cfg.modelsExpanded {
		t.Fatal("search did not collapse the list")
	}
	if total, enabled := state.aiModelCounts(p1.ID); total != 2 || enabled != 1 {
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
	clickSettingsChoice(t, state, fmt.Sprintf("%s (1)", state.messages.AISettings.ModelFilterEnabled))
	filtered = state.aiFilteredModels(p1.ID)
	if len(filtered) != 1 || filtered[0].Name != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected only enabled claude 4 model, got %v", filtered)
	}

	// Row action must act on the filtered model, not the unfiltered index 0.
	state.Click(hitAISetModelUse.At(0))
	if model := state.aiProviderModel(p1); model != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected the provider's selected model to switch to anthropic/claude-sonnet-4, got %q", model)
	}

	// Non-matching query displays the dedicated empty search message.
	clickSettingsChoice(t, state, wantAllTab)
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

type blockingProbeClient struct {
	*lister
	started chan struct{}
	release chan struct{}
}

func (c *blockingProbeClient) Stream(ctx context.Context, _ llm.Request) (<-chan llm.Event, error) {
	select {
	case c.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.release:
		ch := make(chan llm.Event)
		close(ch)
		return ch, nil
	}
}

// TestAIProbeAllCancelWithoutManualSelection checks that clicking Cancel Probe
// cancels an active batch probe (and does not re-open the confirmation dialog)
// when entering AI settings without clicking a provider row first, and that
// single-model probe failures are shown for the default selected provider.
func TestAIProbeAllCancelWithoutManualSelection(t *testing.T) {
	client := &blockingProbeClient{
		lister:  newLister("gpt-4o", "gpt-4o-mini"),
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	defer close(client.release)

	world := newSettingsWorldWith(t, client.lister, func(options *Options) {
		options.AIProvider = func(store.Provider) llm.Provider { return client }
	})
	state := world.state
	db := world.db(t)
	provider := store.Provider{ID: "p-http", Name: "HTTP Provider", Kind: store.KindOpenAI, Enabled: true}
	if err := db.SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels(provider.ID, []store.Model{
		{ProviderID: provider.ID, Name: "gpt-4o", Enabled: true},
		{ProviderID: provider.ID, Name: "gpt-4o-mini", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	// Simulate initial entry to AI settings: no provider row has been clicked.
	state.ai.cfg.selected = ""

	state.Click(hitAISetModelProbeAll)
	if state.ai.cfg.dialog != aiDialogProbe {
		t.Fatalf("first click opened dialog %v, want aiDialogProbe", state.ai.cfg.dialog)
	}
	state.Click(hitAISetProbeStart)
	<-client.started

	if state.ai.cfg.probeCancel == nil || state.ai.cfg.probingProvider != provider.ID {
		t.Fatalf("expected active batch probe for %q, got cancel=%v provider=%q",
			provider.ID, state.ai.cfg.probeCancel != nil, state.ai.cfg.probingProvider)
	}
	canvas, _ := world.paint()
	if hit, ok := hitByID(canvas, hitAISetModelProbeAll); !ok || hit.Label != state.messages.AISettings.ModelsProbeCancel {
		t.Fatalf("probe button during active batch probe = %+v, want label %q", hit, state.messages.AISettings.ModelsProbeCancel)
	}

	// Clicking the Cancel button must cancel the probe rather than re-opening the dialog.
	state.Click(hitAISetModelProbeAll)
	if state.ai.cfg.dialog == aiDialogProbe {
		t.Fatal("clicking Cancel Probe re-opened the probe confirmation dialog")
	}
	if state.ai.cfg.probeCancel != nil || state.ai.cfg.probingProvider != "" {
		t.Fatalf("clicking Cancel Probe did not cancel probe: cancel=%v provider=%q",
			state.ai.cfg.probeCancel != nil, state.ai.cfg.probingProvider)
	}

	// Adjacent scenario: single-model probe failure banner when cfg.selected == "".
	state.ai.cfg.probingModel = "gpt-4o"
	state.aiSetProbeResult(provider.ID, "gpt-4o", probe.Result{
		Status: probe.StatusFailed,
		Error:  "upstream timeout",
	})
	state.ai.cfg.probingModel = ""
	if got, failed := state.aiModelsStatus(); !failed || got != "gpt-4o: upstream timeout" {
		t.Fatalf("aiModelsStatus() with implicit selection = (%q, %v), want (%q, true)", got, failed, "gpt-4o: upstream timeout")
	}
}

// TestAIAddAndDeleteProviderResetsModelFilterAndSearch checks that adding a new
// provider or deleting the currently inspected provider resets both modelFilter
// and modelSearch so stale criteria never hide the newly shown provider's models.
func TestAIAddAndDeleteProviderResetsModelFilterAndSearch(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	db := world.db(t)

	p1 := store.Provider{ID: "p1", Name: "Alpha", Kind: store.KindOpenAI, Enabled: true}
	if err := db.SaveProvider(p1); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModels(p1.ID, []store.Model{
		{ProviderID: p1.ID, Name: "gpt-4o", Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.ai.cfg.selected = p1.ID

	// Apply both a non-All filter and a search query on p1.
	state.ai.cfg.modelFilter = aiModelFilterInUse
	world.typeInto(t, hitAISetModelSearch, "gpt-4o")
	world.paint()

	// Add a new provider through the UI dialog.
	added := world.addOpenAI(t, "Beta", "https://api.example.com/v1", "key-456")

	if state.ai.cfg.modelFilter != aiModelFilterAll {
		t.Fatalf("modelFilter after adding provider = %v, want aiModelFilterAll", state.ai.cfg.modelFilter)
	}
	if got := state.ai.cfg.modelSearch.String(); got != "" {
		t.Fatalf("modelSearch after adding provider = %q, want empty", got)
	}
	if state.ai.cfg.modelSearchLast != "" {
		t.Fatalf("modelSearchLast after adding provider = %q, want empty", state.ai.cfg.modelSearchLast)
	}

	// Re-apply a filter and delete the currently inspected provider.
	state.ai.cfg.modelFilter = aiModelFilterInUse
	state.aiDeleteProvider(added.ID)

	if state.ai.cfg.modelFilter != aiModelFilterAll {
		t.Fatalf("modelFilter after deleting inspected provider = %v, want aiModelFilterAll", state.ai.cfg.modelFilter)
	}
}

// TestAIPanelCLIDefaultModelLabel checks that the AI chat panel model chip and
// bottom model picker menu render the localized CLI default label for all CLI
// provider kinds (not just Codex CLI), while keeping literal "default" for HTTP.
func TestAIPanelCLIDefaultModelLabel(t *testing.T) {
	cliKinds := []string{
		store.KindCodexCLI,
		store.KindClaudeCLI,
		store.KindOpenCodeCLI,
		store.KindPiCLI,
		store.KindQoderCLI,
		store.KindCursorCLI,
	}
	for _, kind := range cliKinds {
		t.Run(kind, func(t *testing.T) {
			world := newSettingsWorld(t, newLister())
			state := world.state
			db := world.db(t)

			p := store.Provider{ID: "p-" + kind, Name: "CLI " + kind, Kind: kind, Enabled: true}
			if err := db.SaveProvider(p); err != nil {
				t.Fatal(err)
			}
			if err := db.SaveModels(p.ID, []store.Model{
				{ProviderID: p.ID, Name: "default", Enabled: true},
			}); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			state.ai.modelProvider = p.ID
			state.ai.modelName = "default"

			wantLabel := state.messages.AISettings.CLIDefaultModel
			wantText := p.Name + " · " + wantLabel
			if got, ok := state.aiModelText(); !ok || got != wantText {
				t.Fatalf("aiModelText() = (%q, %v), want (%q, true)", got, ok, wantText)
			}
			if got := state.aiCurrentModelLabel(); got != wantLabel {
				t.Fatalf("aiCurrentModelLabel() = %q, want %q", got, wantLabel)
			}

			providers := state.aiMenuProviders()
			if len(providers) != 1 || len(providers[0].models) != 1 {
				t.Fatalf("aiMenuProviders() = %+v, want 1 provider with 1 model", providers)
			}
			if got := providers[0].models[0].label; got != wantLabel {
				t.Fatalf("aiMenuProviders() default model label = %q, want %q", got, wantLabel)
			}
		})
	}

	// Negative counterexample: HTTP provider with a model named "default" keeps literal "default".
	t.Run("http-default-literal", func(t *testing.T) {
		world := newSettingsWorld(t, newLister())
		state := world.state
		db := world.db(t)

		p := store.Provider{ID: "p-http", Name: "OpenAI", Kind: store.KindOpenAI, Enabled: true}
		if err := db.SaveProvider(p); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveModels(p.ID, []store.Model{
			{ProviderID: p.ID, Name: "default", Enabled: true},
		}); err != nil {
			t.Fatal(err)
		}
		state.reloadAI()
		state.ai.modelProvider = p.ID
		state.ai.modelName = "default"

		wantText := p.Name + " · default"
		if got, ok := state.aiModelText(); !ok || got != wantText {
			t.Fatalf("HTTP aiModelText() = (%q, %v), want (%q, true)", got, ok, wantText)
		}
		if got := state.aiCurrentModelLabel(); got != "default" {
			t.Fatalf("HTTP aiCurrentModelLabel() = %q, want %q", got, "default")
		}
		providers := state.aiMenuProviders()
		if len(providers) != 1 || len(providers[0].models) != 1 || providers[0].models[0].label != "default" {
			t.Fatalf("HTTP aiMenuProviders() = %+v, want literal %q", providers, "default")
		}
	})
}
