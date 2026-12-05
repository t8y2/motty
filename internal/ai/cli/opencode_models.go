package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"motty/internal/ai/llm"
)

var ErrOpenCodeModelDiscovery = errors.New("cli: opencode_model_discovery_failed")

// openCodeCatalogModels keeps the upstream display labels and parser, and
// discovers models in both OpenCode profiles without loading project config.
func openCodeCatalogModels(parent context.Context, c command) ([]llm.ModelInfo, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	if c.flavor == openCodeV2 {
		c.args = append(append([]string{}, c.args...), "--standalone")
		c.env = append(c.env, openCodeV2Env(map[string]any{"permission": []any{map[string]string{"action": "*", "resource": "*", "effect": "deny"}}})...)
	} else {
		c.args = append(append([]string{}, c.args...), "--pure")
		c.env = append(c.env, openCodeEnv(map[string]any{"permission": "deny"})...)
	}
	help, err := modelHelp(ctx, c, "--help")
	if err != nil {
		return nil, err
	}
	if !helpHasCommand(help, "models") {
		return nil, ErrModelsUnsupported
	}
	if _, err := modelHelp(ctx, c, "models", "--help"); err != nil {
		return nil, err
	}
	raw, err := modelCapture(ctx, c, "models")
	if err != nil {
		return nil, ErrOpenCodeModelDiscovery
	}
	return readOpenCodeModels(raw)
}

func readOpenCodeModels(raw []byte) ([]llm.ModelInfo, error) {
	models := make([]llm.ModelInfo, 0)
	seen := map[string]bool{"default": true}
	for _, line := range strings.Split(string(raw), "\n") {
		model := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if model == "" || seen[model] {
			continue
		}
		providerID, modelID, ok := strings.Cut(model, "/")
		if !ok || providerID == "" || modelID == "" || strings.ContainsAny(model, " \t") {
			continue
		}
		seen[model] = true
		models = append(models, llm.ModelInfo{ID: model, DisplayName: model})
	}
	if len(models) == 0 {
		return nil, ErrOpenCodeModelDiscovery
	}
	return models, nil
}
