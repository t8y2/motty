package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ErrModelDiscovery reports that Codex did not return a usable catalog.
var ErrModelDiscovery = errors.New("cli: model_discovery_failed")

// codexModels reads the picker catalog over app-server's stdio JSON-RPC.
func codexModels(parent context.Context, c command) ([]llm.ModelInfo, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()

	dir, err := os.MkdirTemp("", "motty-codex-models-")
	if err != nil {
		return nil, errors.New("cli: runtime_directory_failed")
	}
	defer os.RemoveAll(dir)

	foreign, err := foreignMCP(ctx, store.KindCodexCLI, c, dir)
	if err != nil {
		return nil, err
	}
	overrides := append([]string{}, codexControls...)
	entries := make([]string, 0, len(foreign))
	for _, name := range foreign {
		entries = append(entries, strconv.Quote(name)+"={enabled=false}")
	}
	overrides = append(overrides, "mcp_servers={"+strings.Join(entries, ",")+"}")
	args := withOverrides(append(append([]string{}, c.args...), "app-server", "--listen", "stdio://"), overrides)
	cmd := exec.CommandContext(ctx, c.program, args...)
	cmd.Dir = dir
	cmd.Env = processEnv(c.env)
	cmd.WaitDelay = 2 * time.Second
	configureProcess(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, ErrModelDiscovery
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, ErrModelDiscovery
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return nil, ErrModelDiscovery
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()

	models, err := readCodexModels(stdin, io.LimitReader(stdout, maxOutput))
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if errors.Is(err, ErrModelsUnsupported) {
		return nil, err
	}
	if err != nil {
		return nil, ErrModelDiscovery
	}
	return models, nil
}

// readCodexModels initializes the protocol and reads successive catalog pages.
func readCodexModels(stdin io.Writer, stdout io.Reader) ([]llm.ModelInfo, error) {
	requests, replies := json.NewEncoder(stdin), json.NewDecoder(stdout)
	if err := requests.Encode(map[string]any{
		"id": 1, "method": "initialize",
		"params": map[string]any{"clientInfo": map[string]string{"name": "motty", "title": "Motty", "version": "1"}},
	}); err != nil {
		return nil, err
	}

	var models []llm.ModelInfo
	seen := map[string]bool{"default": true}
	cursors := make(map[string]bool)
	for id := 1; ; {
		var reply struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := replies.Decode(&reply); err != nil {
			return nil, err
		}
		if reply.ID == nil || *reply.ID != id {
			continue
		}
		if id > 1 && len(reply.Error) > 0 {
			var rpcError struct {
				Code int `json:"code"`
			}
			if json.Unmarshal(reply.Error, &rpcError) == nil && rpcError.Code == -32601 {
				return nil, ErrModelsUnsupported
			}
		}
		if len(reply.Result) == 0 || len(reply.Error) > 0 {
			return nil, errors.New("Codex model catalog request failed")
		}

		params := map[string]any{"includeHidden": false, "limit": 100}
		if id == 1 {
			if err := requests.Encode(map[string]string{"method": "initialized"}); err != nil {
				return nil, err
			}
		} else {
			var page struct {
				Data []struct {
					Model       string `json:"model"`
					DisplayName string `json:"displayName"`
					Hidden      bool   `json:"hidden"`
				} `json:"data"`
				NextCursor string `json:"nextCursor"`
			}
			if err := json.Unmarshal(reply.Result, &page); err != nil || page.Data == nil {
				return nil, errors.New("invalid Codex model catalog")
			}
			for _, item := range page.Data {
				model := strings.TrimSpace(item.Model)
				if item.Hidden || model == "" || seen[model] {
					continue
				}
				seen[model] = true
				models = append(models, llm.ModelInfo{ID: model, DisplayName: strings.TrimSpace(item.DisplayName)})
			}
			if page.NextCursor == "" {
				return models, nil
			}
			if cursors[page.NextCursor] {
				return nil, errors.New("repeated Codex model catalog cursor")
			}
			cursors[page.NextCursor] = true
			params["cursor"] = page.NextCursor
		}
		id++
		if err := requests.Encode(map[string]any{"id": id, "method": "model/list", "params": params}); err != nil {
			return nil, err
		}
	}
}
