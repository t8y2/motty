package workbench

import (
	"testing"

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
