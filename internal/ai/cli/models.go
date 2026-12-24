package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

const maxDiscoveredModels = 2000

// Provider-specific wire formats stay behind this registry. Discovery, bounds,
// validation, cancellation and the picker do not depend on a CLI's model names
// or authentication provider. New CLI integrations add one metadata adapter.
var modelDiscoveryAdapters = map[string]func(context.Context, command) ([]llm.ModelInfo, error){
	store.KindACP:            acpCatalogModels,
	store.KindCodexCLI:       codexCatalogModels,
	store.KindClaudeCLI:      claudeModels,
	store.KindCodeBuddyCLI:   codebuddyModels,
	store.KindOpenCodeCLI:    openCodeCatalogModels,
	store.KindPiCLI:          modelIDs(piModels),
	store.KindQoderCLI:       modelIDs(qoderModels),
	store.KindCursorCLI:      modelIDs(cursorModels),
	store.KindAntigravityCLI: antigravityModels,
	store.KindKiroCLI:        kiroModels,
	store.KindOmpCLI:         ompModels,
}

// discoverModels reads the installed CLI's own catalog and user routing. Model
// listing is not inference verification. `default` deliberately remains first
// so discovering a catalog never changes the CLI's configured default.
func discoverModels(parent context.Context, kind string, c command) (result []llm.ModelInfo, err error) {
	// Keep upstream Codex's usable default on every discovery failure. The
	// error still reports failure; never publish a partially read catalog.
	defer func() {
		if err != nil && kind == store.KindCodexCLI {
			result = []llm.ModelInfo{{ID: "default"}}
		}
	}()
	discover, supported := modelDiscoveryAdapters[kind]
	if !supported {
		return nil, errors.New("cli: unsupported_provider")
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "motty-cli-models-")
	if err != nil {
		return nil, errors.New("cli: runtime_directory_failed")
	}
	defer os.RemoveAll(dir)
	c.dir = dir
	names, err := discover(ctx, c)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(err, ErrModelsUnsupported) {
		return []llm.ModelInfo{{ID: "default"}}, err // fallback, not an authoritative catalog
	}
	if err != nil {
		return nil, err
	}
	return normalizeModelCatalog(names)
}

// normalizeModelCatalog keeps the CLI default first and bounds unique valid models.
func normalizeModelCatalog(names []llm.ModelInfo) ([]llm.ModelInfo, error) {
	result := []llm.ModelInfo{{ID: "default"}}
	seen := map[string]bool{"default": true}
	for _, info := range names {
		name := info.ID
		if !validModelID(name) || seen[name] {
			continue
		}
		seen[name] = true
		result = append(result, info)
		if len(result) > maxDiscoveredModels {
			return nil, errors.New("cli: output_limit")
		}
	}
	return result, nil
}

func validModelID(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 200 &&
		!strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func modelCapture(ctx context.Context, c command, args ...string) ([]byte, error) {
	c.args = append(append([]string{}, c.args...), args...)
	return capture(ctx, c, maxOutput)
}

func modelHelp(ctx context.Context, c command, args ...string) ([]byte, error) {
	return modelCapture(ctx, c, args...)
}

// codexCatalogModels keeps the upstream catalog parser and display labels.
func codexCatalogModels(ctx context.Context, c command) ([]llm.ModelInfo, error) {
	help, err := modelHelp(ctx, c, "--help")
	if err != nil {
		return nil, err
	}
	if !helpHasCommand(help, "app-server") {
		return nil, ErrModelsUnsupported
	}
	return codexModels(ctx, c)
}

// modelIDs adapts text-only catalogs to the shared model metadata contract.
func modelIDs(discover func(context.Context, command) ([]string, error)) func(context.Context, command) ([]llm.ModelInfo, error) {
	return func(ctx context.Context, c command) ([]llm.ModelInfo, error) {
		names, err := discover(ctx, c)
		models := make([]llm.ModelInfo, 0, len(names))
		for _, name := range names {
			models = append(models, llm.ModelInfo{ID: name})
		}
		return models, err
	}
}

// Metadata mode uses the same plugin/hook/MCP isolation as an ordinary scoped
// session, but installs no Motty MCP endpoint and sends no user message.
func modelSessionSettings(ctx context.Context, kind string, c command) (command, error) {
	var plugins []string
	var err error
	if kind == store.KindClaudeCLI || kind == store.KindCodeBuddyCLI {
		plugins, err = foreignMCP(ctx, kind, c, c.dir)
	} else {
		plugins, err = foreignQoderPlugins(ctx, c, c.dir)
	}
	if err != nil {
		return c, err
	}
	disabled := make(map[string]bool)
	for _, id := range plugins {
		disabled[id] = false
	}
	settings, err := writePrivate(c.dir, "settings.json", map[string]any{"disableAllHooks": true, "enabledPlugins": disabled})
	if err != nil {
		return c, err
	}
	mcp, err := writePrivate(c.dir, "mcp.json", map[string]any{"mcpServers": map[string]any{}})
	if err != nil {
		return c, err
	}
	c.args = append(append([]string{}, c.args...), "--setting-sources", "user", "--settings", settings, "--strict-mcp-config", "--mcp-config", mcp, "--tools", "")
	return c, nil
}

func claudeModels(ctx context.Context, c command) ([]llm.ModelInfo, error) {
	help, err := modelHelp(ctx, c, "--help")
	if err != nil {
		return nil, err
	}
	if !helpFlags(help)["--input-format"] {
		return nil, ErrModelsUnsupported
	}
	c, err = modelSessionSettings(ctx, store.KindClaudeCLI, c)
	if err != nil {
		return nil, err
	}
	c.args = append(c.args, "--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--no-session-persistence", "--disable-slash-commands", "--permission-mode", "dontAsk")
	c.env = append(c.env, "ENABLE_TOOL_SEARCH=false", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "DISABLE_TELEMETRY=1")
	var models []llm.ModelInfo
	first := map[string]any{"type": "control_request", "request_id": "motty-models", "request": map[string]string{"subtype": "initialize"}}
	err = queryModelProtocol(ctx, c, first, func(raw []byte, _ func(any) error) (bool, error) {
		var response struct {
			Type     string `json:"type"`
			Response struct {
				ID       string `json:"request_id"`
				Subtype  string `json:"subtype"`
				Response struct {
					Models []struct {
						Value       string `json:"value"`
						Description string `json:"description"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &response) != nil {
			return false, errModelDiscovery
		}
		if response.Type != "control_response" || response.Response.ID != "motty-models" {
			return false, nil
		}
		if response.Response.Subtype != "success" {
			return false, errModelDiscovery
		}
		if response.Response.Response.Models == nil {
			return false, ErrModelsUnsupported
		}
		for _, model := range response.Response.Response.Models {
			label, _, _ := strings.Cut(model.Description, "·")
			models = append(models, llm.ModelInfo{ID: model.Value, DisplayName: strings.TrimSpace(label)})
		}
		return true, nil
	})
	return models, err
}

// codebuddyModels reads the model catalog CodeBuddy reports through the same
// stream-json control handshake as Claude Code. Its entries name models with
// id instead of value, and the display name is the name field.
func codebuddyModels(ctx context.Context, c command) ([]llm.ModelInfo, error) {
	help, err := modelHelp(ctx, c, "--help")
	if err != nil {
		return nil, err
	}
	if !helpFlags(help)["--input-format"] {
		return nil, ErrModelsUnsupported
	}
	c, err = modelSessionSettings(ctx, store.KindCodeBuddyCLI, c)
	if err != nil {
		return nil, err
	}
	c.args = append(c.args, "--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--no-session-persistence", "--permission-mode", "dontAsk")
	var models []llm.ModelInfo
	first := map[string]any{"type": "control_request", "request_id": "motty-models", "request": map[string]string{"subtype": "initialize"}}
	err = queryModelProtocol(ctx, c, first, func(raw []byte, _ func(any) error) (bool, error) {
		var response struct {
			Type     string `json:"type"`
			Response struct {
				ID       string `json:"request_id"`
				Subtype  string `json:"subtype"`
				Response struct {
					Models []struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &response) != nil {
			return false, errModelDiscovery
		}
		if response.Type != "control_response" || response.Response.ID != "motty-models" {
			return false, nil
		}
		if response.Response.Subtype != "success" {
			return false, errModelDiscovery
		}
		if response.Response.Response.Models == nil {
			return false, ErrModelsUnsupported
		}
		for _, model := range response.Response.Response.Models {
			if model.ID == "" {
				continue
			}
			models = append(models, llm.ModelInfo{ID: model.ID, DisplayName: strings.TrimSpace(model.Name)})
		}
		return true, nil
	})
	return models, err
}

func helpHasCommand(raw []byte, command string) bool {
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && (fields[0] == command || len(fields) > 1 && fields[1] == command) {
			return true
		}
	}
	return false
}

func piModels(ctx context.Context, c command) ([]string, error) {
	agent, err := piAgentDir(c.dir)
	if err != nil {
		return nil, err
	}
	c.env = append(c.env, "PI_CODING_AGENT_DIR="+agent, "PI_SKIP_VERSION_CHECK=1", "PI_TELEMETRY=0", "PI_OFFLINE=1")
	c.args = append(append([]string{}, c.args...), "--mode", "rpc", "--no-extensions", "--no-builtin-tools", "--no-skills", "--no-prompt-templates", "--no-context-files", "--no-approve", "--no-session")
	var names []string
	err = queryModelProtocol(ctx, c, map[string]string{"id": "motty-models", "type": "get_available_models"}, func(raw []byte, _ func(any) error) (bool, error) {
		var response struct {
			Type    string `json:"type"`
			ID      string `json:"id"`
			Success bool   `json:"success"`
			Error   string `json:"error"`
			Data    struct {
				Models []struct {
					Provider string `json:"provider"`
					ID       string `json:"id"`
				} `json:"models"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &response) != nil {
			return false, errModelDiscovery
		}
		if response.Type != "response" || response.ID != "motty-models" {
			return false, nil
		}
		if !response.Success {
			if strings.HasPrefix(strings.ToLower(response.Error), "unknown command:") {
				return false, ErrModelsUnsupported
			}
			return false, errModelDiscovery
		}
		if response.Data.Models == nil {
			return false, ErrModelsUnsupported
		}
		for _, model := range response.Data.Models {
			if validModelID(model.Provider) && validModelID(model.ID) {
				names = append(names, model.Provider+"/"+model.ID)
			}
		}
		return true, nil
	})
	return names, err
}

func cursorModels(ctx context.Context, c command) ([]string, error) {
	help, err := modelHelp(ctx, c, "--help")
	if err != nil {
		return nil, err
	}
	if !helpFlags(help)["--list-models"] {
		return nil, ErrModelsUnsupported
	}
	raw, err := modelCapture(ctx, c, "--list-models")
	if err != nil {
		return nil, err
	}
	return parseCursorModels(raw)
}

// parseCursorModels reads `cursor-agent --list-models` text: a header, one
// "<id> - <display name>" per line, then a trailing Tip. "auto" is the user's
// default choice, which Motty spells "default".
func parseCursorModels(raw []byte) ([]string, error) {
	var names []string
	seen := map[string]bool{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.EqualFold(line, "available models") || strings.HasPrefix(strings.ToLower(line), "tip:") {
			continue
		}
		id, _, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		id = strings.TrimSpace(id)
		if strings.EqualFold(id, "auto") {
			id = "default"
		}
		if !validModelID(id) || seen[id] {
			continue
		}
		seen[id] = true
		names = append(names, id)
	}
	if len(names) == 0 {
		return nil, errModelDiscovery
	}
	return names, nil
}

func qoderModels(ctx context.Context, c command) ([]string, error) {
	help, err := modelHelp(ctx, c, "--help")
	if err != nil {
		return nil, err
	}
	flags := helpFlags(help)
	if !flags["--list-models"] {
		return nil, ErrModelsUnsupported
	}
	a := adapters[store.KindQoderCLI]
	if missing := missingFlag(flags, a.required); missing != "" {
		return nil, compatibilityFailure(a.program, c, "--help", "missing_capability", missing)
	}
	c, err = modelSessionSettings(ctx, store.KindQoderCLI, c)
	if err != nil {
		return nil, err
	}
	c.env = append(c.env, "NO_BROWSER=1", "NO_COLOR=1")
	raw, err := modelCapture(ctx, c, "--list-models")
	if err != nil {
		return nil, err
	}
	return parseQoderModels(raw)
}

func parseQoderModels(raw []byte) ([]string, error) {
	var models []struct {
		ID string `json:"id"`
	}
	var names []string
	if json.Unmarshal(raw, &models) == nil && models != nil {
		for _, model := range models {
			names = append(names, model.ID)
		}
		return names, nil
	}
	// Qoder's --list-models prints a MODEL header, then a built-in selector
	// or "Display label (provider/model-key)" for custom providers. Labels
	// are not selectors: keep the trailing key when it is present.
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "MODEL" {
		return nil, errModelDiscovery
	}
	for _, line := range lines[1:] {
		name := strings.TrimSpace(line)
		if name == "" {
			continue
		}
		if i := strings.LastIndex(name, " ("); i >= 0 && strings.HasSuffix(name, ")") {
			name = name[i+2 : len(name)-1]
			// Qoder abbreviates custom keys after 40 characters. Never persist
			// a display abbreviation as a callable model ID.
			if strings.HasSuffix(name, "…") {
				return nil, errModelDiscovery
			}
		}
		if !validModelID(name) {
			return nil, errModelDiscovery
		}
		names = append(names, name)
	}
	return names, nil
}
