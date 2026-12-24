package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"motty/internal/ai/llm"
)

// ompArgs start omp (oh-my-pi) as an ACP agent that offers the model only the
// MCP servers its session is given. --no-tools removes omp's built-in shell,
// file, edit, eval, web and task tools and loads no other MCP server, LSP,
// extension, custom tool or memory; --only-mcp keeps the user's configured
// servers in mcp.acpServers from being loaded as well. Skills, rules and
// context files such as AGENTS.md are not loaded either. Motty's tools then
// run without omp asking: the write approval mode asks only for writes, which
// no remaining tool does, and Motty's gate decides every call. Sessions are
// kept in sessions, inside the run's directory, so nothing reaches the user's
// omp history.
func ompArgs(model, sessions, server string) []string {
	args := []string{"--no-tools", "--no-extensions", "--no-skills", "--no-rules", "--no-context-files",
		"--no-lsp", "--no-title", "--offline", "--only-mcp", server,
		"--session-dir", sessions, "--approval-mode", "write"}
	if model != "" && model != "default" {
		args = append(args, "--model", model)
	}
	return append(args, "acp")
}

// runOmpACP runs one turn of input with base, the resolved omp, as an ACP
// agent in dir, the run's private directory, with Motty's MCP server as the
// session's only server.
func runOmpACP(ctx context.Context, base command, dir, model, input, server, url, token string, listed <-chan struct{}, images []llm.Image, emit func(llm.Event)) error {
	sessions := filepath.Join(dir, "omp-sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		return errors.New("cli: runtime_config_failed")
	}
	return runACP(ctx, base, dir, acpAgent{
		args:       ompArgs(model, sessions, server),
		mcpServers: []any{acpHTTPServer(server, url, token)},
	}, input, server, listed, images, emit)
}

// ompModels lists omp's chat models as JSON. Each model's selector names its
// provider too, which --model accepts exactly. omp lists no models when it has
// no provider credentials.
func ompModels(ctx context.Context, c command) ([]llm.ModelInfo, error) {
	raw, err := modelCapture(ctx, c, "models", "--json", "--no-extensions")
	if err != nil {
		return nil, err
	}
	return parseOmpModels(raw)
}

func parseOmpModels(raw []byte) ([]llm.ModelInfo, error) {
	start := strings.IndexByte(string(raw), '{')
	if start < 0 {
		return nil, errModelDiscovery
	}
	var catalog struct {
		Models []struct {
			Kind     string `json:"kind"`
			Selector string `json:"selector"`
			Name     string `json:"name"`
		} `json:"models"`
	}
	if json.Unmarshal(raw[start:], &catalog) != nil || catalog.Models == nil {
		return nil, errModelDiscovery
	}
	models := make([]llm.ModelInfo, 0, len(catalog.Models))
	seen := make(map[string]bool)
	for _, model := range catalog.Models {
		if model.Selector == "" || model.Kind != "" && model.Kind != "chat" || seen[model.Selector] {
			continue
		}
		seen[model.Selector] = true
		name := strings.TrimSpace(model.Name)
		if name == model.Selector {
			name = ""
		}
		models = append(models, llm.ModelInfo{ID: model.Selector, DisplayName: name})
	}
	if len(models) == 0 {
		return nil, errors.New("cli: login_required")
	}
	return models, nil
}

// validateOmpACP confirms the installed omp has the acp command runOmpACP
// starts.
func validateOmpACP(raw []byte) checkFailure {
	if !strings.Contains(string(raw), "Agent Client Protocol") {
		return checkFailure{reason: "missing_capability", detail: "acp"}
	}
	return checkFailure{}
}
