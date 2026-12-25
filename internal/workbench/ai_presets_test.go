package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/store"
)

func aiPresetIndex(t *testing.T, label string) int {
	t.Helper()
	for index, preset := range aiPresets {
		if preset.label == label {
			return index
		}
	}
	t.Fatalf("no preset labelled %q", label)
	return aiPresetCustom
}

// TestProviderPresetGroups checks that opening groups never picks a provider.
func TestProviderPresetGroups(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	state.aiOpenProviderForm("")
	driver := wheelDriver(t, state, gfx.Size{Width: 960, Height: 620})
	cfg := &state.ai.cfg
	if rows := aiPresetRows(cfg.presetExpanded); len(rows) != 4 || rows[0] != aiPresetCustom || rows[1] != aiPresetIndex(t, "ACP Agent") {
		t.Fatalf("unexpected initial rows: %v", rows)
	}
	clickPaintedHit(t, driver, hitAISetPresetRow.At(aiPresetCLIHeader))
	clickPaintedHit(t, driver, hitAISetPresetRow.At(aiPresetAPIHeader))
	if !cfg.presetOpen || cfg.preset != -1 || cfg.presetExpanded != [2]bool{true, true} {
		t.Fatal("opening both groups should leave the picker open and the form empty")
	}
	claude := aiPresetIndex(t, "Claude")
	clickPaintedHit(t, driver, hitAISetPresetRow.At(claude))
	if cfg.presetOpen || cfg.preset != claude {
		t.Fatal("selecting Claude should fill the form and close the picker")
	}
	clickPaintedHit(t, driver, hitAISetFormPreset)
	if cfg.presetExpanded != [2]bool{true, false} {
		t.Fatal("only the selected provider's group should reopen")
	}
	clickPaintedHit(t, driver, hitAISetPresetRow.At(aiPresetAPIHeader))
	if !cfg.presetOpen || cfg.preset != claude || cfg.presetExpanded[0] {
		t.Fatal("collapsing API should preserve the selection")
	}
}

// TestACPProviderForm keeps the command and quoted arguments across edits.
func TestACPProviderForm(t *testing.T) {
	state, _ := panelState(t, quietModel{})
	state.aiOpenProviderForm("")
	cfg := &state.ai.cfg
	if !cfg.presetOpen || cfg.preset >= 0 {
		t.Fatal("new provider picker should open without a selection")
	}
	state.aiChoosePreset(aiPresetIndex(t, "ACP Agent"))
	if cfg.name.String() != "" || cfg.cliPath.String() != "" {
		t.Fatal("new ACP provider should have an empty name and command")
	}
	cfg.name.Insert("My Agent")
	state.aiSubmitProvider()
	if cfg.formErr == "" || cfg.formFocus != aiFormFocusCLIPath {
		t.Fatal("empty command accepted")
	}
	line := `"` + os.Args[0] + `" acp "two words"`
	cfg.cliPath.Insert(line)
	state.aiSubmitProvider()
	if cfg.dialog != aiDialogACPTrust || cfg.fetch != nil {
		t.Fatal("expected trust prompt before discovery")
	}
	if title, _, _ := state.aiConfirmTexts(); !strings.Contains(title, "My Agent") {
		t.Fatalf("trust prompt missing provider name: %q", title)
	}
	state.aiDialogClick(hitAISetConfirmCancel)
	if cfg.dialog != aiDialogProvider || cfg.cliPath.String() != line || len(state.ai.providers) != 0 {
		t.Fatal("cancel should preserve the form without saving")
	}
	state.aiSubmitProvider()
	state.aiDialogClick(hitAISetConfirmAction)
	p, ok := state.aiSelectedProvider()
	if !ok || p.Kind != store.KindACP || p.CLIPath != line || state.aiProviderModel(p) != "default" {
		t.Fatalf("ACP provider not saved: %v", cfg.formErr)
	}
	state.aiOpenProviderForm(p.ID)
	if cfg.name.String() != "My Agent" || cfg.cliPath.String() != line {
		t.Fatal("name or command changed on edit")
	}
	cfg.cliPath.Insert(" --changed")
	state.aiSubmitProvider()
	if cfg.dialog != aiDialogACPTrust {
		t.Fatal("command change did not require new consent")
	}
	state.aiDialogClick(hitAISetConfirmCancel)
	if saved, _ := state.aiProviderByID(p.ID); saved.CLIPath != line {
		t.Fatal("cancel replaced trusted command")
	}
}

// TestACPWithoutLocalCommand checks that a synced agent cannot become the default.
func TestACPWithoutLocalCommand(t *testing.T) {
	state := &State{}
	state.ai.providers = []store.Provider{
		{ID: "acp", Kind: store.KindACP, Enabled: true},
		{ID: "api", Kind: store.KindOpenAI, Enabled: true},
	}
	state.ai.models = []store.Model{{ProviderID: "acp", Name: "custom", Enabled: true}, {ProviderID: "api", Name: "chat", Enabled: true}}
	state.ai.settings.defaultProvider = "acp"
	state.ai.providerModels = map[string]string{"acp": "custom", "api": "chat"}
	state.aiAutoFetchModels()
	if state.ai.cfg.fetch != nil {
		state.cancelAIFetch()
		t.Fatal("ACP without a local command started model discovery")
	}
	if state.aiModelAvailable("acp", "custom") || state.aiModelAvailable("acp", "default") {
		t.Fatal("ACP without a local command is available")
	}
	if id, model := state.aiDefaultModel(); id != "api" || model != "chat" {
		t.Fatalf("default = %q, %q", id, model)
	}
	if _, ready := state.aiKeyedProvider(state.ai.providers[0], nil); ready {
		t.Fatal("synced ACP is ready for a model probe without a local command")
	}
	state.ai.providers[0].CLIPath = "agent acp"
	if id, model := state.aiDefaultModel(); id != "acp" || model != "custom" {
		t.Fatalf("configured default = %q, %q", id, model)
	}
}

// TestACPSyncedProviderEdit allows renaming an agent before local setup.
func TestACPSyncedProviderEdit(t *testing.T) {
	state, _ := panelState(t, nil)
	db, err := state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	p := store.Provider{ID: "acp", Name: "Agent", Kind: store.KindACP, Enabled: true}
	if err := db.SaveProvider(p); err != nil {
		t.Fatal(err)
	}
	state.aiWrote()
	if !strings.Contains(state.aiProviderMeta(p), state.messages.AISettings.ACPCommandMissing) {
		t.Fatal("missing local command not indicated")
	}
	state.aiOpenProviderForm(p.ID)
	state.ai.cfg.name.Insert(" renamed")
	state.aiSubmitProvider()
	if saved, ok := state.aiProviderByID(p.ID); !ok || saved.Name == p.Name || !saved.MissingLocalCommand() {
		t.Fatalf("rename failed: %s", state.ai.cfg.formErr)
	}
}

// TestACPFormAllowsMissingExecutable checks that an unavailable agent can still be edited.
func TestACPFormAllowsMissingExecutable(t *testing.T) {
	state, _ := panelState(t, nil)
	state.aiOpenProviderForm("")
	state.aiChoosePreset(aiPresetIndex(t, "ACP Agent"))
	cfg := &state.ai.cfg
	command := `"` + filepath.Join(t.TempDir(), "missing agent.exe") + `" acp`
	cfg.name.Insert("Agent")
	cfg.cliPath.Insert(command)
	state.aiSubmitProvider()
	state.aiDialogClick(hitAISetConfirmAction)
	provider, ok := state.aiSelectedProvider()
	if !ok || provider.CLIPath != command {
		t.Fatalf("missing executable prevented save: %s", cfg.formErr)
	}
	state.aiOpenProviderForm(provider.ID)
	cfg.name.Insert(" renamed")
	state.aiSubmitProvider()
	if cfg.formErr != "" || cfg.dialog != aiDialogNone {
		t.Fatalf("editing failed: %s", cfg.formErr)
	}
	if detail := aiProviderDetail(provider); detail != "missing agent.exe" {
		t.Fatalf("detail = %q", detail)
	}
}

// Choosing an OpenCode preset fills both addresses it needs: completions and
// model listing live under different paths there. A format or header style
// left over from an earlier choice is cleared so the new address speaks its
// own API.
func TestOpenCodePresetsFillForm(t *testing.T) {
	for _, tc := range []struct {
		label, base, models string
	}{
		{"OpenCode", "https://opencode.ai/inference/openai/v1", "https://opencode.ai/inference/v1"},
		{"OpenCode Go", "https://opencode.ai/inference/go/openai/v1", "https://opencode.ai/inference/go/v1"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			index := aiPresetIndex(t, tc.label)
			state := &State{}
			cfg := &state.ai.cfg
			cfg.authStyle, cfg.apiFormat = store.AuthStyleBearer, store.APIFormatResponses
			cfg.baseURL.Insert("https://example.com/v1")
			cfg.modelsURL.Insert("https://example.com/v1/models")
			state.aiChoosePresetFrom(aiPresetCustom, index)
			if cfg.kind != store.KindOpenAI {
				t.Fatalf("kind = %q, want %q", cfg.kind, store.KindOpenAI)
			}
			if got := cfg.baseURL.String(); got != tc.base {
				t.Fatalf("base URL = %q, want %q", got, tc.base)
			}
			if got := cfg.modelsURL.String(); got != tc.models {
				t.Fatalf("models URL = %q, want %q", got, tc.models)
			}
			if cfg.authStyle != "" || cfg.apiFormat != "" {
				t.Fatalf("auth style %q, format %q left over; want both cleared", cfg.authStyle, cfg.apiFormat)
			}
			// Switching presets replaces the name the previous preset filled.
			other := aiPresetIndex(t, "OpenCode")
			if index == other {
				other = aiPresetIndex(t, "OpenCode Go")
			}
			state.aiChoosePresetFrom(index, other)
			if got := cfg.name.String(); got != aiPresets[other].label {
				t.Fatalf("name = %q, want %q", got, aiPresets[other].label)
			}
		})
	}
}

// OpenCode's two endpoints share a host and differ only by path; a saved
// provider must be recognized as the preset it points at, and an address that
// belongs to neither stays custom.
func TestPresetOfSharedHost(t *testing.T) {
	opencode := aiPresetIndex(t, "OpenCode")
	opencodeGo := aiPresetIndex(t, "OpenCode Go")
	opencodeCLI := aiPresetIndex(t, "OpenCode CLI")
	for _, tc := range []struct {
		provider store.Provider
		want     int
	}{
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://opencode.ai/inference/openai/v1"}, opencode},
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://opencode.ai/inference/openai/v1/chat/completions"}, opencode},
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://opencode.ai/inference/go/openai/v1"}, opencodeGo},
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://opencode.ai/inference/go/openai/v1/"}, opencodeGo},
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://opencode.ai/inference/go/v1"}, aiPresetCustom},
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://opencode.ai"}, aiPresetCustom},
		{store.Provider{Kind: store.KindOpenAI, BaseURL: "https://api.openai.com/v1"}, aiPresetIndex(t, "OpenAI")},
		{store.Provider{Kind: store.KindOpenCodeCLI}, opencodeCLI},
		{store.Provider{Kind: store.KindCodeBuddyCLI}, aiPresetIndex(t, "CodeBuddy CLI")},
		{store.Provider{Kind: store.KindAntigravityCLI}, aiPresetIndex(t, "Antigravity CLI")},
		{store.Provider{Kind: store.KindKiroCLI}, aiPresetIndex(t, "Kiro CLI")},
		{store.Provider{Kind: store.KindOmpCLI}, aiPresetIndex(t, "OMP CLI")},
	} {
		if got := aiPresetOf(tc.provider); got != tc.want {
			t.Errorf("aiPresetOf(%+v) = %d, want %d", tc.provider, got, tc.want)
		}
	}
}
