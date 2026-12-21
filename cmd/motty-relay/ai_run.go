package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"motty/internal/ai/agent"
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

// aiRunServer hosts the assistant's agent loop and model requests on the relay.
// The browser page sends the conversation and provider settings, receives
// streamed events, and answers each tool call by running the existing gate
// (approval dialogs included) where the sessions and the UI live.
type aiRunServer struct {
	Upgrader *websocket.Upgrader
}

func (s *aiRunServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := s.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	run := &aiRunConn{ws: conn, pending: map[int64]chan agent.RemoteClientMessage{}}
	run.serve()
}

type aiRunConn struct {
	ws *websocket.Conn

	// The fields below are reset on each connection; this type is one
	// connection, not a shared service.
	writeMu sync.Mutex

	cancelMu sync.Mutex
	cancel   context.CancelFunc
	started  bool

	steerMu sync.Mutex
	steers  []string

	pendingMu sync.Mutex
	pending   map[int64]chan agent.RemoteClientMessage
	nextID    int64

	wg sync.WaitGroup
}

func (run *aiRunConn) serve() {
	defer func() {
		run.cancelRun()
		run.wg.Wait()
		_ = run.ws.Close()
	}()
	for {
		_, data, err := run.ws.ReadMessage()
		if err != nil {
			return
		}
		var message agent.RemoteClientMessage
		if json.Unmarshal(data, &message) != nil {
			continue
		}
		switch message.Type {
		case "start":
			if run.started || message.Start == nil {
				continue
			}
			run.started = true
			ctx, cancel := context.WithCancel(context.Background())
			run.cancelMu.Lock()
			run.cancel = cancel
			run.cancelMu.Unlock()
			start := *message.Start
			run.wg.Add(1)
			go run.execute(ctx, &start)
		case "steer":
			run.steerMu.Lock()
			run.steers = append(run.steers, message.Text)
			run.steerMu.Unlock()
		case "tool_result", "callback_result":
			run.pendingMu.Lock()
			waiter := run.pending[message.ID]
			delete(run.pending, message.ID)
			run.pendingMu.Unlock()
			if waiter != nil {
				select {
				case waiter <- message:
				default:
				}
			}
		case "cancel":
			run.cancelRun()
		}
	}
}

func (run *aiRunConn) cancelRun() {
	run.cancelMu.Lock()
	cancel := run.cancel
	run.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (run *aiRunConn) write(message agent.RemoteServerMessage) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	run.writeMu.Lock()
	defer run.writeMu.Unlock()
	return run.ws.WriteMessage(websocket.TextMessage, data)
}

func (run *aiRunConn) takeSteers() []string {
	run.steerMu.Lock()
	defer run.steerMu.Unlock()
	out := run.steers
	run.steers = nil
	return out
}

// callPage waits for a browser operation. Cancelling the run also cancels the
// wait, including when the page is waiting for an approval.
func (run *aiRunConn) callPage(ctx context.Context, request agent.RemoteServerMessage) (agent.RemoteClientMessage, error) {
	run.pendingMu.Lock()
	run.nextID++
	id := run.nextID
	request.ID = id
	waiter := make(chan agent.RemoteClientMessage, 1)
	run.pending[id] = waiter
	run.pendingMu.Unlock()
	defer func() {
		run.pendingMu.Lock()
		delete(run.pending, id)
		run.pendingMu.Unlock()
	}()
	if err := run.write(request); err != nil {
		return agent.RemoteClientMessage{}, fmt.Errorf("the page could not be reached: %w", err)
	}
	select {
	case message := <-waiter:
		if message.Error != "" {
			return message, errors.New(message.Error)
		}
		return message, nil
	case <-ctx.Done():
		return agent.RemoteClientMessage{}, ctx.Err()
	}
}

func (run *aiRunConn) callTool(ctx context.Context, name string, raw []byte) gate.Result {
	message, err := run.callPage(ctx, agent.RemoteServerMessage{Type: "tool", Name: name, Args: string(raw)})
	if err != nil {
		return gate.Result{Text: err.Error(), IsError: true}
	}
	if message.Type != "tool_result" || message.Result == nil {
		return gate.Result{Text: "the page returned no tool result", IsError: true}
	}
	return *message.Result
}

func (run *aiRunConn) callback(ctx context.Context, message agent.RemoteServerMessage) error {
	reply, err := run.callPage(ctx, message)
	if err == nil && reply.Type != "callback_result" {
		return errors.New("the page returned no callback result")
	}
	return err
}

func (run *aiRunConn) execute(ctx context.Context, start *agent.RemoteStart) {
	defer run.wg.Done()
	defer run.cancelRun()
	provider, err := relayProvider(start.Provider)
	if err != nil {
		_ = run.write(agent.RemoteServerMessage{Type: "done", Error: err.Error()})
		return
	}
	config := agent.Config{
		Limits:             start.Limits,
		Projection:         start.Projection,
		Checkpoint:         start.Checkpoint,
		AutoPrune:          start.AutoPrune,
		AutoCompact:        start.AutoCompact,
		Provider:           provider,
		Model:              start.Model,
		System:             start.System,
		Mode:               start.Mode,
		UserInHistory:      start.UserInHistory,
		UserImages:         start.UserImages,
		NoTools:            start.NoTools,
		MaxSteps:           start.MaxSteps,
		StepTimeout:        time.Duration(start.StepTimeoutMS) * time.Millisecond,
		MaxTokens:          start.MaxTokens,
		ReasoningEffort:    start.ReasoningEffort,
		SessionID:          start.SessionID,
		Title:              start.Title,
		MaxToolResultBytes: start.MaxToolResultBytes,
		MaxHistoryBytes:    start.MaxHistoryBytes,
		Temperature:        start.Temperature,
		RedactToolResults:  start.RedactToolResults,
		Steer:              run.takeSteers,
		RunTool:            run.callTool,
		OnRequest: func(snapshot contextmgr.Snapshot, usage llm.Usage) {
			_ = run.write(agent.RemoteServerMessage{Type: "request", Snapshot: &snapshot, Usage: &usage})
		},
		OnCompactUsage: func(usage llm.Usage) {
			_ = run.write(agent.RemoteServerMessage{Type: "compact_usage", Usage: &usage})
		},
		OnCompacting: func(active bool) {
			_ = run.write(agent.RemoteServerMessage{Type: "compacting", Active: active})
		},
		BeforeCompact: func(count int) error {
			return run.callback(ctx, agent.RemoteServerMessage{Type: "before_compact", Count: count})
		},
		OnCheckpoint: func(checkpoint contextmgr.Checkpoint) error {
			return run.callback(ctx, agent.RemoteServerMessage{Type: "checkpoint", Checkpoint: &checkpoint})
		},
	}
	config.Tools = relayTools(start.Tools)
	history := agent.DecodeMessages(start.History)
	messages, runErr := agent.Run(ctx, config, history, start.UserText, func(event agent.Event) {
		_ = run.write(agent.RemoteServerMessage{Type: "event", Event: &event})
	})
	done := agent.RemoteServerMessage{Type: "done", Messages: agent.EncodeMessages(messages)}
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) || ctx.Err() != nil {
			done.Canceled = true
		} else {
			done.Error = runErr.Error()
		}
	}
	_ = run.write(done)
}

func relayTools(names []string) []tools.Spec {
	if names == nil {
		return nil
	}
	out := []tools.Spec{}
	catalog := append(tools.InApp(), tools.SelectedUpload())
	if spec, ok := tools.Lookup(tools.NameToolOutputRead); ok {
		catalog = append(catalog, spec)
	}
	for _, spec := range catalog {
		if slices.Contains(names, spec.Name) {
			out = append(out, spec)
		}
	}
	return out
}

// relayProvider builds the provider whose HTTP requests the relay performs
// directly. CLI providers run a local program on the user's machine, which the
// relay does not have.
func relayProvider(provider agent.RemoteProvider) (llm.Provider, error) {
	config := llm.Config{
		BaseURL: provider.BaseURL, ModelsURL: provider.ModelsURL,
		APIKey: provider.APIKey, AuthStyle: provider.AuthStyle,
		ProxyURL: provider.ProxyURL, ProxyPassword: provider.ProxyPassword,
	}
	switch provider.Kind {
	case store.KindAnthropic:
		return llm.NewAnthropic(config), nil
	case store.KindOpenAI:
		if provider.APIFormat == store.APIFormatResponses {
			return llm.NewOpenAIResponses(config), nil
		}
		return llm.NewOpenAI(config), nil
	default:
		return nil, fmt.Errorf("provider kind %q is not available on the relay", provider.Kind)
	}
}
