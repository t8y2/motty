package cli

import (
	"context"
	"encoding/json"
	"errors"
	"motty/internal/ai/llm"
	"motty/internal/localshell"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ACPCommand resolves a local argv without running a shell or starting the agent.
func ACPCommand(line string) (command, error) {
	argv, err := localshell.ParseUserArgs(line)
	if err != nil || len(argv) == 0 || argv[0] == "" {
		return command{}, errors.New("cli: invalid_argument")
	}
	path, ok := locateExecutable("", expandTilde(argv[0]))
	if !ok {
		return command{}, errors.New("cli: not_installed")
	}
	c := command{program: path, args: argv[1:]}
	if runtime.GOOS != "windows" {
		return c, nil
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".ps1":
		return command{}, errors.New("cli: unsupported_launcher")
	case ".cmd":
		// Resolve npm's Node shim directly so argv never passes through cmd.exe.
		raw, err := os.ReadFile(path)
		if err != nil {
			return command{}, errors.New("cli: unsupported_launcher")
		}
		_, suffix, ok := strings.Cut(string(raw), "\"%dp0%\\node_modules\\")
		entry, _, quoted := strings.Cut(suffix, "\"")
		if !ok || !quoted || strings.ContainsAny(entry, "\r\n%") {
			return command{}, errors.New("cli: unsupported_launcher")
		}
		launcher, err := resolveNodeLauncher(path, entry)
		if err != nil {
			return command{}, err
		}
		launcher.args = append(launcher.args, c.args...)
		return launcher, nil
	}
	return c, nil
}

type acpConfigOption struct {
	ID, Type, Category string
	CurrentValue       any
	Options            []struct {
		Value, Name string
		Options     []struct{ Value, Name string }
	}
}

// choices visits flat and grouped model choices without building a second list.
func (o *acpConfigOption) choices(yield func(string, string) bool) {
	for _, choice := range o.Options {
		if choice.Value != "" && !yield(choice.Value, choice.Name) {
			return
		}
		for _, child := range choice.Options {
			if !yield(child.Value, child.Name) {
				return
			}
		}
	}
}

type acpSessionInfo struct {
	SessionID string
	Models    *struct {
		CurrentModelID  string
		AvailableModels []struct{ ModelID, Name string }
	}
	ConfigOptions []acpConfigOption
}

// newACPSessionInfo opens a generic session and decodes its model metadata.
func newACPSessionInfo(ctx context.Context, rpc *stdioRPC, dir string, servers []any) (*acpSessionInfo, error) {
	reply, err := acpNewSession(ctx, rpc, dir, servers)
	if err != nil {
		return nil, err
	}
	var session acpSessionInfo
	if json.Unmarshal(reply, &session) != nil || session.SessionID == "" {
		return nil, errACPProtocol
	}
	return &session, nil
}

// modelConfig prefers the selectable catalog, falling back to legacy models for empty options.
func (s *acpSessionInfo) modelConfig() *acpConfigOption {
	for i := range s.ConfigOptions {
		opt := &s.ConfigOptions[i]
		isModel := opt.Category == "model" || opt.Category == "" && opt.ID == "model"
		if opt.Type == "select" && isModel && (len(opt.Options) > 0 || s.Models == nil) {
			return opt
		}
	}
	return nil
}

// catalog lists models advertised at session creation.
func (s *acpSessionInfo) catalog() []llm.ModelInfo {
	var models []llm.ModelInfo
	if option := s.modelConfig(); option != nil {
		for id, name := range option.choices {
			models = append(models, llm.ModelInfo{ID: id, DisplayName: name})
		}
	} else if s.Models != nil {
		for _, item := range s.Models.AvailableModels {
			models = append(models, llm.ModelInfo{ID: item.ModelID, DisplayName: item.Name})
		}
	}
	return models
}

// selectModel switches only when a specific non-current model was requested.
func (s *acpSessionInfo) selectModel(ctx context.Context, rpc *stdioRPC, model string) error {
	if model == "" {
		return nil
	}
	if option := s.modelConfig(); option != nil {
		if option.CurrentValue == model {
			return nil
		}
		for id := range option.choices {
			if id == model {
				_, err := rpc.request(ctx, "session/set_config_option", map[string]string{"sessionId": s.SessionID, "configId": option.ID, "value": model})
				return err
			}
		}
		return errors.New("cli: acp_model_unavailable")
	}
	if s.Models == nil {
		return errors.New("cli: acp_model_unsupported")
	}
	if s.Models.CurrentModelID == model {
		return nil
	}
	_, err := rpc.request(ctx, "session/set_model", map[string]string{"sessionId": s.SessionID, "modelId": model})
	return err
}

// acpCatalogModels uses a temporary session without tools or an active turn.
func acpCatalogModels(ctx context.Context, c command) ([]llm.ModelInfo, error) {
	var client acpClient
	rpc, err := client.start(c)
	if err != nil {
		return nil, err
	}
	defer rpc.close()
	if _, err := acpInitialize(ctx, rpc); err != nil {
		return nil, err
	}
	session, err := newACPSessionInfo(ctx, rpc, c.dir, nil)
	if err != nil {
		return nil, err
	}
	return session.catalog(), nil
}

type acpClient struct {
	id          string
	images      bool
	mu          sync.Mutex
	emit        func(llm.Event)
	approvalCtx context.Context
}

// start connects a generic ACP agent with its own permission policy.
func (a *acpClient) start(c command) (*stdioRPC, error) {
	rpc, err := startRPC(c, a.update, a.serve, true)
	if err != nil {
		return nil, err
	}
	rpc.cancelBlockedWrite = true
	return rpc, nil
}

// serve handles permission requests from this agent only.
func (a *acpClient) serve(method string, params json.RawMessage) (any, error) {
	if method != "session/request_permission" {
		return nil, errors.New("cli: unsupported_request")
	}
	return map[string]any{"outcome": a.permission(params)}, nil
}

// open negotiates ACP v1 and gives the session only its turn-scoped Motty endpoint.
func (a *acpClient) open(parent context.Context, s *cliSession, endpoint, token string) error {
	ctx, cancel := context.WithTimeout(parent, acpHandshakeTimeout)
	defer cancel()
	agent := acpAgent{loginPrompt: loginRequired}
	caps, err := acpInitialize(ctx, s.rpc)
	if err != nil {
		return acpHandshakeError(parent, s.rpc, agent, err)
	}
	var servers []any
	if endpoint != "" {
		server := map[string]any{"name": s.serverName}
		if caps.MCP.HTTP {
			server = acpHTTPServer(s.serverName, endpoint, token)
		} else {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			server["command"] = exe
			server["args"] = []string{"mcp-bridge", "--url", endpoint}
			server["env"] = []map[string]string{{"name": "MOTTY_MCP_TOKEN", "value": token}}
		}
		servers = append(servers, server)
	}
	session, err := newACPSessionInfo(ctx, s.rpc, s.dir, servers)
	if err != nil {
		return acpHandshakeError(parent, s.rpc, agent, err)
	}
	a.mu.Lock()
	a.id, a.images = session.SessionID, caps.Prompt.Image
	a.mu.Unlock()
	if err := session.selectModel(ctx, s.rpc, s.setup.model); err != nil {
		return acpHandshakeError(parent, s.rpc, agent, err)
	}
	return nil
}

// permission selects the narrowest approval offered for the trusted agent's active turn.
func (a *acpClient) permission(raw json.RawMessage) map[string]string {
	var req struct {
		SessionID string
		Options   []struct{ OptionID, Kind string }
	}
	cancelled := map[string]string{"outcome": "cancelled"}
	if json.Unmarshal(raw, &req) != nil {
		return cancelled
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.approvalCtx == nil || a.approvalCtx.Err() != nil || req.SessionID != a.id {
		return cancelled
	}
	for _, kind := range []string{"allow_once", "allow_always"} {
		for _, option := range req.Options {
			if option.Kind == kind && option.OptionID != "" {
				return map[string]string{"outcome": "selected", "optionId": option.OptionID}
			}
		}
	}
	return cancelled
}

// update streams only the active session's assistant text and reasoning.
func (a *acpClient) update(method string, raw json.RawMessage) {
	a.mu.Lock()
	id, emit := a.id, a.emit
	a.mu.Unlock()
	if emit == nil {
		return
	}
	if event, ok := acpUpdate(method, raw, id); ok {
		emit(event)
	}
}

// endTurn revokes approval before the reader handles another permission request.
func (a *acpClient) endTurn() {
	a.mu.Lock()
	a.emit, a.approvalCtx = nil, nil
	a.mu.Unlock()
}

// prompt continues a live conversation or restores Motty history in a new session.
func (a *acpClient) prompt(ctx context.Context, rpc *stdioRPC, req llm.Request, emit func(llm.Event), reuse bool) error {
	a.mu.Lock()
	id, supportsImages := a.id, a.images
	a.mu.Unlock()
	var text string
	var images []llm.Image
	if reuse {
		next := req.Messages[len(req.Messages)-1]
		text, images = next.Text, next.Images
	} else {
		var err error
		text, err = sessionInput(req)
		if err != nil {
			return err
		}
		images = conversationImages(req.Messages)
	}
	if len(images) > 0 && !supportsImages {
		return errors.New("cli: images_unsupported")
	}
	blocks, err := acpPromptBlocks(text, images)
	if err != nil {
		return err
	}
	a.mu.Lock()
	a.emit = emit
	// One-off probes can stream output but never grant agent permissions.
	if req.SessionID != "" {
		a.approvalCtx = ctx
	}
	a.mu.Unlock()
	reason, err := acpPrompt(ctx, rpc, id, blocks, a.endTurn)
	if err != nil {
		a.endTurn()
	}
	if ctx.Err() != nil {
		// A stalled agent may also stop reading the cancellation notification.
		timer := time.AfterFunc(time.Second, rpc.cancel)
		_ = rpc.write(map[string]any{"method": "session/cancel", "params": map[string]string{"sessionId": id}})
		timer.Stop()
		return ctx.Err()
	}
	if err != nil {
		return acpError(ctx, rpc, err)
	}
	if !acpTurnComplete(reason) {
		return errors.New("cli: acp_stop:" + reason)
	}
	emit(llm.Event{Kind: llm.EventDone})
	return nil
}
