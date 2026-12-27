package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"motty/internal/ai/tools"
)

type mcpProbeResult struct {
	ToolCount           int
	HostCount           int
	HostsListed         bool
	HostsCheckAvailable bool
}

func probeMCPClient(ctx context.Context, endpoint, token string) (mcpProbeResult, error) {
	client := &http.Client{Timeout: 8 * time.Second}
	initialize, sessionID, err := mcpProbeCall(ctx, client, endpoint, token, "", 1, "initialize", `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"motty-settings-check","version":"1"}}`)
	if err != nil {
		return mcpProbeResult{}, err
	}
	if responseHasError(initialize) {
		return mcpProbeResult{}, errors.New("MCP initialize returned a protocol error")
	}
	listed, _, err := mcpProbeCall(ctx, client, endpoint, token, sessionID, 2, "tools/list", `{}`)
	if err != nil {
		return mcpProbeResult{}, err
	}
	if responseHasError(listed) {
		return mcpProbeResult{}, errors.New("MCP tools/list returned a protocol error")
	}
	var list struct {
		Result struct {
			Tools []mcpToolName `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listed, &list); err != nil {
		return mcpProbeResult{}, errors.New("MCP tools/list response was not valid JSON")
	}
	result := mcpProbeResult{ToolCount: len(list.Result.Tools)}
	if !containsTool(list.Result.Tools, tools.NameListHosts) {
		return result, nil
	}
	result.HostsListed = true
	result.HostsCheckAvailable = true
	hosts, _, err := mcpProbeCall(ctx, client, endpoint, token, sessionID, 3, "tools/call", `{"name":"list_hosts","arguments":{}}`)
	if err != nil {
		return mcpProbeResult{}, err
	}
	if responseHasError(hosts) {
		return mcpProbeResult{}, errors.New("MCP list_hosts returned a protocol error")
	}
	result.HostCount = probeHostCount(hosts)
	return result, nil
}

func containsTool(list []mcpToolName, name string) bool {
	for _, item := range list {
		if item.Name == name {
			return true
		}
	}
	return false
}

type mcpToolName struct {
	Name string `json:"name"`
}

func probeHostCount(raw []byte) int {
	var response struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			StructuredContent json.RawMessage            `json:"structuredContent"`
			Structured        map[string]json.RawMessage `json:"_structured"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &response) != nil {
		return 0
	}
	if hosts, ok := response.Result.Structured["hosts"]; ok {
		var list []json.RawMessage
		if json.Unmarshal(hosts, &list) == nil {
			return len(list)
		}
	}
	if len(response.Result.StructuredContent) > 0 {
		var list []json.RawMessage
		if json.Unmarshal(response.Result.StructuredContent, &list) == nil {
			return len(list)
		}
	}
	if len(response.Result.Content) == 0 {
		return 0
	}
	text := strings.TrimSpace(response.Result.Content[0].Text)
	if text == "" || strings.HasPrefix(text, "no hosts") {
		return 0
	}
	return len(strings.Split(text, "\n"))
}

func responseHasError(raw []byte) bool {
	var response struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	return json.Unmarshal(raw, &response) != nil ||
		len(response.Error) != 0 && string(response.Error) != "null" || response.Result.IsError
}

func mcpProbeCall(ctx context.Context, client *http.Client, endpoint, token, sessionID string, id int, method, params string) ([]byte, string, error) {
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`, id, method, params)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, "", errors.New("invalid MCP endpoint")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Authorization", "Bearer "+token)
	if sessionID != "" {
		request.Header.Set("Mcp-Session-Id", sessionID)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, "", errors.New("could not reach MCP endpoint")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return nil, "", errors.New("MCP endpoint returned an unreadable response")
	}
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return nil, "", errors.New("token was rejected (401); check the full named token, Bearer header and profile")
	case http.StatusForbidden:
		return nil, "", errors.New("remote master token is restricted (403); enable remote master-token access or use a named client")
	case http.StatusServiceUnavailable:
		return nil, "", errors.New("token is valid but Motty is temporarily unavailable (locked or no open window)")
	case http.StatusOK:
	default:
		return nil, "", fmt.Errorf("MCP endpoint returned HTTP %d", response.StatusCode)
	}
	return data, response.Header.Get("Mcp-Session-Id"), nil
}

func (state *State) testHTTPClientConnection() {
	cfg := &state.ai.cfg
	if cfg.httpClientProbeRunning || cfg.httpClientToken == "" {
		return
	}
	endpoint := state.aiMCPRemoteURL()
	if endpoint == "" {
		endpoint = state.aiMCPURL()
	}
	if endpoint == "" {
		cfg.httpClientProbeStatus = state.messages.AISettings.MCPNotRunning
		return
	}
	cfg.httpClientProbeRunning = true
	cfg.httpClientProbeStatus = state.messages.AISettings.MCPNamedClientProbeRunning
	cfg.httpClientProbeSeq++
	seq, token := cfg.httpClientProbeSeq, cfg.httpClientToken
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	go func() {
		defer cancel()
		result, err := probeMCPClient(ctx, endpoint, token)
		state.aiPost(func(current *State) {
			currentCfg := &current.ai.cfg
			if currentCfg.httpClientProbeSeq != seq || currentCfg.dialog != aiDialogHTTPClientToken {
				return
			}
			currentCfg.httpClientProbeRunning = false
			if err != nil {
				currentCfg.httpClientProbeStatus = fmt.Sprintf(current.messages.AISettings.MCPNamedClientProbeFailedFmt, current.aiScrub(err.Error(), token))
				return
			}
			if result.ToolCount == 0 {
				currentCfg.httpClientProbeStatus = current.messages.AISettings.MCPNamedClientProbeNoTools
				return
			}
			if !result.HostsCheckAvailable {
				currentCfg.httpClientProbeStatus = fmt.Sprintf(current.messages.AISettings.MCPNamedClientProbeToolsOnlyFmt, result.ToolCount)
				return
			}
			if result.HostCount == 0 {
				currentCfg.httpClientProbeStatus = fmt.Sprintf(current.messages.AISettings.MCPNamedClientProbeDeniedFmt, result.ToolCount)
				return
			}
			currentCfg.httpClientProbeStatus = fmt.Sprintf(current.messages.AISettings.MCPNamedClientProbeReadyFmt, result.ToolCount, result.HostCount)
		})
	}()
}
