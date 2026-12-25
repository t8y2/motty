package cli

import (
	"context"
	"encoding/json"
	"errors"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"os"
	"strconv"
	"strings"
	"time"
)

// codexNotification is one server notification forwarded to the active run.
type codexNotification struct {
	method string
	params json.RawMessage
}

func codexInput(files []string, text string) []map[string]any {
	input := make([]map[string]any, 0, len(files)+1)
	for _, file := range files {
		input = append(input, map[string]any{"type": "localImage", "path": file})
	}
	if text != "" || len(input) == 0 {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	return input
}

// runCodexAppServer serves a Codex CLI request over app-server's JSON-RPC
// protocol on stdio instead of spawning one `codex exec` per question.
func runCodexAppServer(ctx context.Context, p *provider, req llm.Request, call func(context.Context, llm.ToolCall) gate.Result, emit func(llm.Event)) error {
	c, err := resolve(p.kind, p.path)
	if err != nil {
		return err
	}
	if err = probe(ctx, p.kind, &c); err != nil {
		return err
	}
	return serveSession(ctx, p.kind, p.path, c, req, call, emit)
}

// Codex publishes MCP tools under a per-server namespace (for example
// mcp__motty_ab12) and routes a call without a namespace only to the default
// functions namespace. Models and relays that omit the namespace field get
// "unsupported call: terminal_exec" for every Motty tool. Codex's
// non_prefixed_mcp_tool_names option can place a server named functions in
// that default namespace, so both bare and namespaced calls resolve.
const (
	codexDefaultNamespaceServer = "functions"
	codexNonPrefixedFeature     = "non_prefixed_mcp_tool_names"
)

// codexDefaultNamespace reports whether this Codex build can publish Motty's
// tools in the default functions namespace. A user-defined server of the same
// name keeps the isolated per-session server name, because config layers
// merge that server's fields with the override.
func codexDefaultNamespace(c command, foreign []string) bool {
	if _, ok := c.features[codexNonPrefixedFeature]; !ok {
		return false
	}
	for _, name := range foreign {
		if name == codexDefaultNamespaceServer {
			return false
		}
	}
	return true
}

func codexMCPOverrides(foreign []string, url, server string, names []string, defaultNamespace bool) []string {
	entries := make([]string, 0, len(foreign)+1)
	for _, name := range foreign {
		if defaultNamespace && name == server {
			continue
		}
		entries = append(entries, strconv.Quote(name)+"={enabled=false}")
	}
	if url != "" {
		entries = append(entries, strconv.Quote(server)+"={url="+strconv.Quote(url)+`,bearer_token_env_var="MOTTY_CLI_TOKEN",required=true,default_tools_approval_mode="approve",enabled_tools=`+jsonString(names)+",tool_timeout_sec=900}")
	}
	overrides := append([]string{}, codexControls...)
	if defaultNamespace {
		overrides = append(overrides, `features.`+codexNonPrefixedFeature+`={enabled=true,server_names=["functions"]}`)
	}
	return append(overrides, "mcp_servers={"+strings.Join(entries, ",")+"}")
}

// codexClient holds the app-server thread and its turn notifications.
type codexClient struct {
	*cliSession
	threadID                     string
	events                       chan codexNotification
	listening                    bool
	totalIn, totalOut, totalRead int
}

// open starts the Codex app server and completes its handshake.
func (s *codexClient) open(parent context.Context, c command, req llm.Request, endpoint, token string) error {
	foreign, err := foreignMCP(parent, store.KindCodexCLI, c, s.dir)
	if err != nil {
		return err
	}
	defaultNamespace := endpoint != "" && codexDefaultNamespace(c, foreign)
	if defaultNamespace {
		s.serverName = codexDefaultNamespaceServer
	}
	s.events = make(chan codexNotification, 4096)
	names := make([]string, 0, len(req.Tools))
	for _, spec := range req.Tools {
		names = append(names, spec.Name)
	}
	args := append(append([]string{}, c.args...), "app-server", "--listen", "stdio://")
	c.args = withOverrides(args, codexMCPOverrides(foreign, endpoint, s.serverName, names, defaultNamespace))
	if endpoint != "" {
		c.env = append(append([]string{}, c.env...), "MOTTY_CLI_TOKEN="+token)
	}
	rpc, err := startRPC(c, s.onNotification, nil, false)
	if err != nil {
		return err
	}
	s.rpc = rpc

	initCtx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if _, err := rpc.request(initCtx, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "motty", "title": "Motty", "version": "1"},
		"capabilities": nil,
	}); err != nil {
		if initCtx.Err() != nil {
			return initCtx.Err()
		}
		return err
	}
	if err := rpc.write(map[string]any{"method": "initialized"}); err != nil {
		return err
	}
	return nil
}

func (s *codexClient) onNotification(method string, params json.RawMessage) {
	switch method {
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/completed",
		"thread/tokenUsage/updated", "turn/completed", "error":
	default:
		return
	}
	s.mu.Lock()
	listening := s.listening && !s.closed
	s.mu.Unlock()
	if !listening {
		return
	}
	select {
	case s.events <- codexNotification{method: method, params: params}:
	case <-s.closedCh:
	}
}

func (s *codexClient) startThread(ctx context.Context, req llm.Request) error {
	params := map[string]any{
		"cwd":            s.dir,
		"ephemeral":      true,
		"approvalPolicy": "never",
		"sandbox":        "read-only",
	}
	if model := sessionModel(req.Model); model != "" {
		params["model"] = model
	}
	raw, err := s.rpc.request(ctx, "thread/start", params)
	if err != nil {
		return err
	}
	var reply struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Thread.ID == "" {
		return errors.New("cli: provider_failed")
	}
	s.threadID = reply.Thread.ID
	return nil
}

// writeRunImages saves this turn's pictures in a fresh directory under the
// session directory, which is removed when the session closes.
func (s *codexClient) writeRunImages(images []llm.Image) ([]string, error) {
	if len(images) == 0 {
		return nil, nil
	}
	dir, err := os.MkdirTemp(s.dir, "images-")
	if err != nil {
		return nil, errors.New("cli: runtime_config_failed")
	}
	return writeImages(dir, images)
}

func (s *codexClient) runTurn(ctx context.Context, req llm.Request, emit func(llm.Event), reuse bool) error {
	// Drop notifications left from an earlier turn.
	for {
		select {
		case <-s.events:
			continue
		default:
		}
		break
	}
	var (
		input []map[string]any
		err   error
	)
	if reuse {
		next := req.Messages[len(req.Messages)-1]
		files, imageErr := s.writeRunImages(next.Images)
		if imageErr != nil {
			return imageErr
		}
		input = codexInput(files, next.Text)
	} else {
		prompt, promptErr := sessionInput(req)
		if promptErr != nil {
			return promptErr
		}
		files, imageErr := s.writeRunImages(conversationImages(req.Messages))
		if imageErr != nil {
			return imageErr
		}
		input = codexInput(files, prompt)
		if err = s.startThread(ctx, req); err != nil {
			return err
		}
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("cli: provider_failed")
	}
	s.listening = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.listening = false
		s.mu.Unlock()
	}()
	raw, err := s.rpc.request(ctx, "turn/start", map[string]any{
		"threadId": s.threadID,
		"input":    input,
	})
	if err != nil {
		return err
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(raw, &started) != nil || started.Turn.ID == "" {
		return errors.New("cli: provider_failed")
	}
	turnID := started.Turn.ID

	s.mu.Lock()
	baseIn, baseOut, baseRead := s.totalIn, s.totalOut, s.totalRead
	s.mu.Unlock()
	usage := llm.Usage{}
	streamed := map[string]string{}
	lastError := ""
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.rpc.done:
			return errors.New("cli: execution_failed")
		case n := <-s.events:
			switch n.method {
			case "item/agentMessage/delta":
				var p struct {
					ThreadID string `json:"threadId"`
					TurnID   string `json:"turnId"`
					ItemID   string `json:"itemId"`
					Delta    string `json:"delta"`
				}
				if json.Unmarshal(n.params, &p) != nil || p.ThreadID != s.threadID || p.TurnID != turnID || p.Delta == "" {
					continue
				}
				streamed[p.ItemID] += p.Delta
				emit(llm.Event{Kind: llm.EventText, Text: p.Delta})
			case "item/reasoning/summaryTextDelta":
				var p struct {
					ThreadID string `json:"threadId"`
					TurnID   string `json:"turnId"`
					ItemID   string `json:"itemId"`
					Delta    string `json:"delta"`
				}
				if json.Unmarshal(n.params, &p) != nil || p.ThreadID != s.threadID || p.TurnID != turnID || p.Delta == "" {
					continue
				}
				streamed[p.ItemID] += p.Delta
				emit(llm.Event{Kind: llm.EventReasoning, Text: p.Delta})
			case "item/completed":
				var p struct {
					ThreadID string `json:"threadId"`
					TurnID   string `json:"turnId"`
					Item     struct {
						Type    string   `json:"type"`
						ID      string   `json:"id"`
						Text    string   `json:"text"`
						Summary []string `json:"summary"`
					} `json:"item"`
				}
				if json.Unmarshal(n.params, &p) != nil || p.ThreadID != s.threadID || p.TurnID != turnID {
					continue
				}
				var full string
				var kind llm.EventKind
				switch p.Item.Type {
				case "agent_message":
					full, kind = p.Item.Text, llm.EventText
				case "reasoning":
					full, kind = strings.Join(p.Item.Summary, "\n"), llm.EventReasoning
				default:
					continue
				}
				if full == "" {
					continue
				}
				if seen := streamed[p.Item.ID]; seen != "" {
					// The completed item repeats what streamed; send only bytes
					// the stream did not carry, if any.
					if rest, ok := strings.CutPrefix(full, seen); ok && rest != "" {
						emit(llm.Event{Kind: kind, Text: rest})
					}
					continue
				}
				emit(llm.Event{Kind: kind, Text: full})
			case "thread/tokenUsage/updated":
				var p struct {
					ThreadID   string `json:"threadId"`
					TurnID     string `json:"turnId"`
					TokenUsage struct {
						Total struct {
							InputTokens       int `json:"inputTokens"`
							OutputTokens      int `json:"outputTokens"`
							CachedInputTokens int `json:"cachedInputTokens"`
						} `json:"total"`
					} `json:"tokenUsage"`
				}
				if json.Unmarshal(n.params, &p) != nil || p.ThreadID != s.threadID || p.TurnID != "" && p.TurnID != turnID {
					continue
				}
				s.mu.Lock()
				s.totalIn, s.totalOut, s.totalRead = p.TokenUsage.Total.InputTokens, p.TokenUsage.Total.OutputTokens, p.TokenUsage.Total.CachedInputTokens
				in, out, read := s.totalIn-baseIn, s.totalOut-baseOut, s.totalRead-baseRead
				s.mu.Unlock()
				usage = llm.Usage{InputTokens: max(0, in), OutputTokens: max(0, out), CacheReadTokens: max(0, read)}
			case "error":
				var p struct {
					ThreadID string `json:"threadId"`
					TurnID   string `json:"turnId"`
					Error    struct {
						Message string `json:"message"`
					} `json:"error"`
					WillRetry bool `json:"willRetry"`
				}
				if json.Unmarshal(n.params, &p) == nil && p.ThreadID == s.threadID && p.TurnID == turnID && !p.WillRetry {
					lastError = p.Error.Message
				}
			case "turn/completed":
				var p struct {
					ThreadID string `json:"threadId"`
					Turn     struct {
						ID     string `json:"id"`
						Status string `json:"status"`
						Error  *struct {
							Message string `json:"message"`
						} `json:"error"`
					} `json:"turn"`
				}
				if json.Unmarshal(n.params, &p) != nil || p.ThreadID != s.threadID || p.Turn.ID != turnID {
					continue
				}
				switch p.Turn.Status {
				case "completed":
					emit(llm.Event{Kind: llm.EventDone, Usage: usage})
					return nil
				case "interrupted":
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return errors.New("cli: provider_failed")
				default:
					message := lastError
					if p.Turn.Error != nil && p.Turn.Error.Message != "" {
						message = p.Turn.Error.Message
					}
					return classifyProviderError(message)
				}
			}
		}
	}
}
