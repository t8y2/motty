package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/reasoning"
	"motty/internal/ai/store"
	"motty/internal/i18n"
)

func openModelReasoningDialog(t *testing.T, model store.Model) (*State, *headless.Session) {
	t.Helper()
	state, _ := panelState(t, quietModel{})
	state.language, state.messages = i18n.English, i18n.For(i18n.English)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveProvider(store.Provider{ID: "wb", Name: "wb", Kind: store.KindOpenAI, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	model.ProviderID, model.Enabled = "wb", true
	if err := db.SaveModels("wb", []store.Model{model}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetDefaultModel("wb", model.Name); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.openAIModelSettings()
	view := openWorkbenchHeadless(t, state)
	hit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitAISetModelReasoning.At(0))
	if !ok {
		t.Fatal("model reasoning chip was not painted")
	}
	clickPaintedHitRect(t, view, hit.Bounds)
	if state.ai.cfg.dialog != aiDialogModelReasoning {
		t.Fatalf("dialog = %v, want model reasoning", state.ai.cfg.dialog)
	}
	return state, view
}

func clickPaintedHitRect(t *testing.T, view *headless.Session, bounds gfx.Rect) {
	t.Helper()
	if err := view.Click(bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Frame(); err != nil {
		t.Fatal(err)
	}
}

func clickRadio(t *testing.T, view *headless.Session, label string) {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleRadio && hit.Label == label && hit.Bounds.Width > 0 && !hit.Offscreen {
			clickPaintedHitRect(t, view, hit.Bounds)
			return
		}
	}
	t.Fatalf("radio %q not found", label)
}

func clickButton(t *testing.T, view *headless.Session, label string) {
	t.Helper()
	for _, hit := range view.Snapshot().Hits {
		if hit.Role == gfx.RoleButton && hit.Label == label && hit.Bounds.Width > 0 && !hit.Offscreen {
			clickPaintedHitRect(t, view, hit.Bounds)
			return
		}
	}
	t.Fatalf("button %q not found", label)
}

func savedModel(t *testing.T, state *State, name string) store.Model {
	t.Helper()
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	models, err := db.Models()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		if model.Name == name {
			return model
		}
	}
	t.Fatalf("model %q not found", name)
	return store.Model{}
}

// TestModelReasoningDefaultLevelOverridesAutoDefault picks a non-medium default
// for an auto-detected model, saves it, and sees the request use that level.
func TestModelReasoningDefaultLevelOverridesAutoDefault(t *testing.T) {
	state, view := openModelReasoningDialog(t, store.Model{Name: "o3-mini"})
	cfg := &state.ai.cfg
	if cfg.reasoningMode != 0 || cfg.reasoningDefault != reasoning.LevelMedium {
		t.Fatalf("auto dialog mode=%v default=%q, want auto/medium", cfg.reasoningMode, cfg.reasoningDefault)
	}
	// The default-level control belongs to the dialog, above the footer.
	found := false
	for _, text := range view.Snapshot().Texts {
		if text.Value == state.messages.AISettings.ModelReasoningDefault {
			found = true
		}
	}
	if !found {
		t.Fatal("default-level label was not painted in auto mode")
	}
	clickRadio(t, view, "High")
	if state.ai.cfg.reasoningDefault != reasoning.LevelHigh {
		t.Fatalf("selected default = %q, want high", state.ai.cfg.reasoningDefault)
	}
	clickButton(t, view, state.messages.AISettings.ModelReasoningSave)

	model := savedModel(t, state, "o3-mini")
	if model.Reasoning != nil || model.ReasoningDefaultOverride != reasoning.LevelHigh {
		t.Fatalf("saved model reasoning=%+v override=%q, want auto with high default", model.Reasoning, model.ReasoningDefaultOverride)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelHigh {
		t.Fatalf("effective effort = %q, want high", got)
	}
}

// TestModelReasoningDefaultLevelInManualPreset saves the chosen default with a
// manual preset instead of the preset's built-in medium/high default.
func TestModelReasoningDefaultLevelInManualPreset(t *testing.T) {
	state, view := openModelReasoningDialog(t, store.Model{
		Name: "chat",
		Reasoning: &store.ReasoningConfig{
			Levels:  []string{reasoning.LevelLow, reasoning.LevelMedium, reasoning.LevelHigh},
			Default: reasoning.LevelMedium,
		},
	})
	if state.ai.cfg.reasoningMode != 1 || state.ai.cfg.reasoningDefault != reasoning.LevelMedium {
		t.Fatalf("manual dialog mode=%v default=%q, want enabled/medium", state.ai.cfg.reasoningMode, state.ai.cfg.reasoningDefault)
	}
	clickRadio(t, view, "High")
	clickButton(t, view, state.messages.AISettings.ModelReasoningSave)
	model := savedModel(t, state, "chat")
	if model.Reasoning == nil || model.Reasoning.Default != reasoning.LevelHigh {
		t.Fatalf("saved reasoning=%+v, want default high", model.Reasoning)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelHigh {
		t.Fatalf("effective effort = %q, want high", got)
	}
}

// TestModelReasoningPresetSwitchResetsDefault switches to a preset that lacks
// the selected default: the dialog falls back to that preset's own default.
func TestModelReasoningPresetSwitchResetsDefault(t *testing.T) {
	state, view := openModelReasoningDialog(t, store.Model{
		Name: "chat",
		Reasoning: &store.ReasoningConfig{
			Levels:  []string{reasoning.LevelLow, reasoning.LevelMedium, reasoning.LevelHigh},
			Default: reasoning.LevelLow,
		},
	})
	clickRadio(t, view, "Simple 2-Tier")
	if state.ai.cfg.reasoningPreset != 2 || state.ai.cfg.reasoningDefault != reasoning.LevelHigh {
		t.Fatalf("after preset switch preset=%v default=%q, want 2/high", state.ai.cfg.reasoningPreset, state.ai.cfg.reasoningDefault)
	}
	clickButton(t, view, state.messages.AISettings.ModelReasoningSave)
	model := savedModel(t, state, "chat")
	if model.Reasoning == nil || model.Reasoning.Default != reasoning.LevelHigh ||
		len(model.Reasoning.Levels) != 2 || model.Reasoning.Levels[0] != reasoning.LevelDefault {
		t.Fatalf("saved reasoning=%+v, want default/high with high default", model.Reasoning)
	}
}

// A GLM model whose API only has a thinking switch still shows the control:
// GLM-4.7-Flash defaults to thinking and its Off level turns thinking off.
func TestModelReasoningGLM4FlashThinkingSwitch(t *testing.T) {
	state, view := openModelReasoningDialog(t, store.Model{Name: "glm-4.7-flash"})
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelDefault {
		t.Fatalf("effective effort = %q, want %q", got, reasoning.LevelDefault)
	}
	clickRadio(t, view, state.messages.AIPanel.ReasoningNone)
	clickButton(t, view, state.messages.AISettings.ModelReasoningSave)

	model := savedModel(t, state, "glm-4.7-flash")
	if model.Reasoning != nil || model.ReasoningDefaultOverride != reasoning.LevelNone {
		t.Fatalf("saved model reasoning=%+v override=%q, want auto with off default", model.Reasoning, model.ReasoningDefaultOverride)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelNone {
		t.Fatalf("effective effort = %q, want %q", got, reasoning.LevelNone)
	}
}

// Qwen3 models think by default on Ollama, so their reasoning dialog must
// offer the Off level and save it as the model's default effort.
func TestModelReasoningQwen3ThinkingSwitch(t *testing.T) {
	state, view := openModelReasoningDialog(t, store.Model{Name: "qwen3:14b"})
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelDefault {
		t.Fatalf("effective effort = %q, want %q", got, reasoning.LevelDefault)
	}
	clickRadio(t, view, state.messages.AIPanel.ReasoningNone)
	clickButton(t, view, state.messages.AISettings.ModelReasoningSave)

	model := savedModel(t, state, "qwen3:14b")
	if model.Reasoning != nil || model.ReasoningDefaultOverride != reasoning.LevelNone {
		t.Fatalf("saved model reasoning=%+v override=%q, want auto with off default", model.Reasoning, model.ReasoningDefaultOverride)
	}
	if got := state.aiEffectiveReasoningEffort(); got != reasoning.LevelNone {
		t.Fatalf("effective effort = %q, want %q", got, reasoning.LevelNone)
	}
}

// A forced-off model on Ollama must request the explicit off level, because
// omitting thinking parameters leaves Ollama models thinking by default.
// Other endpoints keep omitting every thinking parameter.
func TestDisabledReasoningEffortOnOllama(t *testing.T) {
	ollama := store.Provider{ID: "p", Name: "Local Ollama", Kind: store.KindOpenAI, BaseURL: "http://localhost:11434/v1", Enabled: true}
	ollamaNamed := store.Provider{ID: "p", Name: "Ollama", Kind: store.KindOpenAI, BaseURL: "http://192.168.1.9:8080/v1", Enabled: true}
	remote := store.Provider{ID: "p", Name: "OpenAI", Kind: store.KindOpenAI, BaseURL: "https://api.openai.com/v1", Enabled: true}
	cases := []struct {
		name     string
		provider store.Provider
		model    store.Model
		want     string
	}{
		{"ollama endpoint disabled", ollama, store.Model{Name: "qwen3:14b", ReasoningDisabled: true}, reasoning.LevelNone},
		{"ollama by name disabled", ollamaNamed, store.Model{Name: "qwen3:14b", ReasoningDisabled: true}, reasoning.LevelNone},
		{"ollama endpoint auto", ollama, store.Model{Name: "qwen3:14b"}, reasoning.LevelDefault},
		{"ollama endpoint non-reasoning", ollama, store.Model{Name: "llama3.2"}, ""},
		{"other endpoint disabled", remote, store.Model{Name: "qwen3:14b", ReasoningDisabled: true}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			state, _ := panelState(t, quietModel{})
			db, err := state.aiStore()
			if err != nil {
				t.Fatal(err)
			}
			if err := db.SaveProvider(c.provider); err != nil {
				t.Fatal(err)
			}
			model := c.model
			model.ProviderID, model.Enabled = c.provider.ID, true
			if err := db.SaveModels(c.provider.ID, []store.Model{model}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetDefaultModel(c.provider.ID, model.Name); err != nil {
				t.Fatal(err)
			}
			state.reloadAI()
			if got := state.aiEffectiveReasoningEffort(); got != c.want {
				t.Fatalf("effective effort = %q, want %q", got, c.want)
			}
		})
	}
}
