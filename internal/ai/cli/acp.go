package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"sync"
	"time"

	"motty/internal/ai/llm"
)

// acpProtocol is the Agent Client Protocol version Motty speaks.
const acpProtocol = 1

// acpHandshakeTimeout bounds starting the agent and its session. An agent
// whose login expired can start a login there and wait.
var acpHandshakeTimeout = 30 * time.Second

// acpSessionID matches the session IDs agents print, so a malformed one is
// never passed back to a command line.
var acpSessionID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// acpAgent is how one CLI runs as an ACP agent: what starts it, the MCP
// servers its session is given, and what it needs checked and cleaned up.
type acpAgent struct {
	// args follow the resolved command's own arguments; env adds to its
	// environment.
	args []string
	env  []string
	// model selects an explicit model through session/set_model for agents
	// that cannot take it on the command line.
	model string
	// mcpServers is session/new's list: Motty's server, unless the agent
	// reads it from its own configuration.
	mcpServers []any
	// listsOnPrompt is true for agents that first list tools inside
	// session/prompt. Withhold their output until Motty sees tools/list.
	listsOnPrompt bool
	// failure is the agent's own notification of an MCP server it could not
	// connect to, if it sends one; its params name the server in serverName.
	failure string
	// checkSession inspects session/new's reply once its session ID is read.
	checkSession func(raw json.RawMessage) error
	// cleanup removes the agent's record of the session after the agent has
	// stopped; stopped is set when the run was cancelled, so it must not wait.
	cleanup func(session string, stopped bool)
	// loginPrompt reports whether what the agent printed outside the protocol
	// shows it waiting on a login.
	loginPrompt func(out []byte) bool
}

// acpRun is one prompt turn over ACP. Its updates are queued from the reader
// and emitted on the caller's goroutine.
type acpRun struct {
	mu      sync.Mutex
	session string
	events  []llm.Event
	wake    chan struct{}
	text    bool

	// server is Motty's MCP server; failed is closed if the agent reports it
	// could not connect to it.
	server   string
	failure  string
	failed   chan struct{}
	failOnce sync.Once
}

func (k *acpRun) push(event llm.Event) {
	k.mu.Lock()
	k.events = append(k.events, event)
	k.mu.Unlock()
	select {
	case k.wake <- struct{}{}:
	default:
	}
}

func (k *acpRun) drain(emit func(llm.Event)) {
	k.mu.Lock()
	events := k.events
	k.events = nil
	k.mu.Unlock()
	for _, event := range events {
		emit(event)
	}
}

// notify turns the session's streamed message and thought chunks into
// Motty's events. Tool calls are not reported: Motty sees each one through its
// own MCP server.
func (k *acpRun) notify(method string, params json.RawMessage) {
	if k.failure != "" && method == k.failure {
		// The agent's own report of a failed connection only ends the wait
		// early; success is learned from Motty's server.
		var server struct {
			Name string `json:"serverName"`
		}
		if json.Unmarshal(params, &server) == nil && server.Name == k.server {
			k.failOnce.Do(func() { close(k.failed) })
		}
		return
	}
	if method != "session/update" {
		return
	}
	var update struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind    string `json:"sessionUpdate"`
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &update) != nil {
		return
	}
	k.mu.Lock()
	session := k.session
	k.mu.Unlock()
	if session == "" || update.SessionID != session || update.Update.Content.Type != "text" || update.Update.Content.Text == "" {
		return
	}
	switch update.Update.Kind {
	case "agent_message_chunk":
		k.mu.Lock()
		k.text = true
		k.mu.Unlock()
		k.push(llm.Event{Kind: llm.EventText, Text: update.Update.Content.Text})
	case "agent_thought_chunk":
		k.push(llm.Event{Kind: llm.EventReasoning, Text: update.Update.Content.Text})
	}
}

// acpServe answers what the agent asks of Motty. The agent is set up to run
// only Motty's tools without asking, so a permission request is for anything
// else and is refused. Motty offers no file system or terminal to the agent,
// so other requests are refused by the caller.
func acpServe(method string, params json.RawMessage) (any, error) {
	if method != "session/request_permission" {
		return nil, errors.New("cli: unsupported_request")
	}
	var request struct {
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	_ = json.Unmarshal(params, &request)
	for _, option := range request.Options {
		if option.Kind == "reject_once" || option.Kind == "reject_always" {
			return map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": option.ID}}, nil
		}
	}
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}, nil
}

// acpPromptBlocks is the turn's prompt: the conversation text, then its
// pictures as image blocks.
func acpPromptBlocks(text string, images []llm.Image) ([]map[string]any, error) {
	blocks := []map[string]any{{"type": "text", "text": text}}
	for _, image := range images {
		if llm.DetectImage(image.Data) != image.MediaType {
			return nil, errors.New("cli: invalid_image")
		}
		blocks = append(blocks, map[string]any{"type": "image", "mimeType": image.MediaType, "data": base64.StdEncoding.EncodeToString(image.Data)})
	}
	return blocks, nil
}

// acpHTTPServer is Motty's MCP server as session/new names it.
func acpHTTPServer(server, url, token string) map[string]any {
	return map[string]any{
		"type":    "http",
		"name":    server,
		"url":     url,
		"headers": []map[string]string{{"name": "Authorization", "value": "Bearer " + token}},
	}
}

// runACP runs one turn of input with base, the resolved CLI, as the ACP agent
// agent describes, in dir, the run's private directory. listed is closed once
// the agent has listed Motty's tools; a session that never lists them would
// run the model with no tools at all, so the run stops instead.
func runACP(ctx context.Context, base command, dir string, agent acpAgent, input, server string, listed <-chan struct{}, images []llm.Image, emit func(llm.Event)) error {
	blocks, err := acpPromptBlocks(input, images)
	if err != nil {
		return err
	}
	c := base
	c.dir = dir
	c.input = ""
	c.args = append(append([]string{}, base.args...), agent.args...)
	c.env = append(append([]string{}, base.env...), agent.env...)
	run := &acpRun{wake: make(chan struct{}, 1), server: server, failure: agent.failure, failed: make(chan struct{})}
	rpc, err := startRPC(c, run.notify, acpServe, true)
	if err != nil {
		return err
	}
	defer rpc.close()
	handshake, stopHandshake := context.WithTimeout(ctx, acpHandshakeTimeout)
	defer stopHandshake()
	raw, err := rpc.request(handshake, "initialize", map[string]any{
		"protocolVersion":    acpProtocol,
		"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]any{"name": "motty", "title": "MoTTY", "version": "1"},
	})
	if err != nil {
		return acpHandshakeError(ctx, rpc, agent, err)
	}
	var initialized struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			MCP struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
			Prompt struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
		} `json:"agentCapabilities"`
	}
	if json.Unmarshal(raw, &initialized) != nil || initialized.ProtocolVersion != acpProtocol {
		return errors.New("cli: unsupported_version")
	}
	if len(agent.mcpServers) > 0 && !initialized.AgentCapabilities.MCP.HTTP {
		return errors.New("cli: unsupported_version")
	}
	if len(images) > 0 && !initialized.AgentCapabilities.Prompt.Image {
		return errors.New("cli: images_unsupported")
	}
	servers := agent.mcpServers
	if servers == nil {
		servers = []any{}
	}
	raw, err = rpc.request(handshake, "session/new", map[string]any{"cwd": c.dir, "mcpServers": servers})
	if err != nil {
		return acpHandshakeError(ctx, rpc, agent, err)
	}
	var session struct {
		SessionID string `json:"sessionId"`
	}
	decodeErr := json.Unmarshal(raw, &session)
	// An agent writes the session out until it exits, so it is stopped
	// before the session is cleaned up; close is idempotent. The cleanup is
	// set up before the reply is checked: a session whose id can be read is
	// cleaned up whatever else is wrong with the reply.
	if agent.cleanup != nil {
		defer func() {
			rpc.close()
			if acpSessionID.MatchString(session.SessionID) {
				agent.cleanup(session.SessionID, ctx.Err() != nil)
			}
		}()
	}
	if decodeErr != nil || !acpSessionID.MatchString(session.SessionID) {
		return errors.New("cli: invalid_output")
	}
	if agent.checkSession != nil {
		if err := agent.checkSession(raw); err != nil {
			return err
		}
	}
	if agent.model != "" && agent.model != "default" {
		if _, err := rpc.request(handshake, "session/set_model", map[string]string{
			"sessionId": session.SessionID, "modelId": agent.model,
		}); err != nil {
			return acpHandshakeError(ctx, rpc, agent, err)
		}
	}
	var done chan struct{}
	var result json.RawMessage
	var promptErr error
	startPrompt := func() {
		run.mu.Lock()
		run.session = session.SessionID
		run.mu.Unlock()
		done = make(chan struct{})
		go func() {
			defer close(done)
			result, promptErr = rpc.request(ctx, "session/prompt", map[string]any{"sessionId": session.SessionID, "prompt": blocks})
		}()
	}
	if agent.listsOnPrompt {
		startPrompt()
	}
	select {
	case <-listed:
	case <-done:
		if promptErr != nil {
			return acpError(ctx, rpc, promptErr)
		}
		// A fast turn may have finished with both channels ready.
		select {
		case <-listed:
		default:
			return errors.New("cli: mcp_start_failed")
		}
	case <-run.failed:
		return errors.New("cli: mcp_start_failed")
	case <-rpc.done:
		return acpError(ctx, rpc, errors.New("cli: execution_failed"))
	case <-handshake.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cli: mcp_start_failed")
	}
	stopHandshake()
	if done == nil {
		startPrompt()
	}
	for {
		select {
		case <-run.wake:
			run.drain(emit)
		case <-done:
			run.drain(emit)
			if promptErr != nil {
				return acpError(ctx, rpc, promptErr)
			}
			var stop struct {
				StopReason string `json:"stopReason"`
				Usage      struct {
					Input       int `json:"inputTokens"`
					Output      int `json:"outputTokens"`
					CachedRead  int `json:"cachedReadTokens"`
					CachedWrite int `json:"cachedWriteTokens"`
				} `json:"usage"`
			}
			if json.Unmarshal(result, &stop) != nil {
				return errors.New("cli: invalid_output")
			}
			switch stop.StopReason {
			case "end_turn", "max_tokens", "max_turn_requests":
			case "cancelled":
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("cli: provider_failed")
			case "refusal":
				return errors.New("cli: refused")
			default:
				return errors.New("cli: invalid_output")
			}
			run.mu.Lock()
			text := run.text
			run.mu.Unlock()
			if !text {
				return errors.New("cli: incomplete_output")
			}
			emit(llm.Event{Kind: llm.EventDone, Usage: llm.Usage{
				InputTokens: stop.Usage.Input, OutputTokens: stop.Usage.Output,
				CacheReadTokens: stop.Usage.CachedRead, CacheWriteTokens: stop.Usage.CachedWrite,
			}})
			return nil
		case <-ctx.Done():
			// The deferred close stops the agent: it closes stdin, which also
			// frees a prompt write the agent is not reading, so nothing more is
			// written.
			return ctx.Err()
		}
	}
}

// acpError reports a failed request. An agent that is signed out may exit
// with a message on stderr, so an ended process is checked for that.
func acpError(ctx context.Context, rpc *codexRPC, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && err.Error() == "cli: execution_failed" && rpc.exitedForLogin() {
		return errors.New("cli: login_required")
	}
	return err
}

// acpHandshakeError reports a failed start. A start that outlasts its bound
// is reported as a needed login only when the agent showed a login prompt.
func acpHandshakeError(ctx context.Context, rpc *codexRPC, agent acpAgent, err error) error {
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		rpc.mu.Lock()
		prompted := agent.loginPrompt != nil && agent.loginPrompt(rpc.stray)
		rpc.mu.Unlock()
		if prompted {
			return errors.New("cli: login_required")
		}
		return errors.New("cli: start_timeout")
	}
	return acpError(ctx, rpc, err)
}
