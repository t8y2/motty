package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"motty/internal/ai/llm"
)

var ErrOpenCodeModelDiscovery = errors.New("cli: opencode_model_discovery_failed")

func openCodeModels(parent context.Context, c command) ([]llm.ModelInfo, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	c.args = append(c.args, "--standalone", "models")
	c.env = append(c.env, "OPENCODE_CONFIG_CONTENT={}", "OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1", "OPENCODE_DISABLE_AUTOUPDATE=1")
	raw, err := capture(ctx, c, 4<<20)
	if err != nil {
		return nil, ErrOpenCodeModelDiscovery
	}
	models, err := readOpenCodeModels(raw)
	if err != nil {
		return nil, ErrOpenCodeModelDiscovery
	}
	return models, nil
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
