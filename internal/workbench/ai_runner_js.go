//go:build js && wasm

package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"motty/internal/ai/agent"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func aiRemoteTools(config agent.Config) []string {
	if config.Tools == nil {
		return nil
	}
	names := make([]string, 0, len(config.Tools))
	for _, spec := range config.Tools {
		names = append(names, spec.Name)
	}
	return names
}

// aiRunAgent hands the assistant's agent loop to the relay over /ai/run. The
// relay builds the provider, streams model output and runs the tool loop; the
// browser answers each tool call with the local gate, so approvals and screen
// dialogs stay where the user and the sessions are.
func (state *State) aiRunAgent(ctx context.Context, config agent.Config, history []llm.Message, sent string, provider store.Provider, run *aiRun, emit func(agent.Event)) ([]llm.Message, error) {
	origin := js.Global().Get("location").Get("origin").String()
	if origin == "null" {
		origin = ""
	}
	token := js.Global().Get("mottyRelayToken").String()
	address := strings.Replace(origin, "http", "ws", 1) + "/ai/run?token=" + url.QueryEscape(token)
	ws := js.Global().Get("WebSocket").New(address)

	type outcome struct {
		messages []llm.Message
		err      error
	}
	results := make(chan outcome, 1)
	closed := make(chan struct{})
	doneOnce := sync.Once{}
	closedOnce := sync.Once{}
	signal := func(result outcome) {
		doneOnce.Do(func() { results <- result })
	}

	var sendMu sync.Mutex
	var callbackMu sync.Mutex
	open := true
	send := func(message agent.RemoteClientMessage) error {
		sendMu.Lock()
		defer sendMu.Unlock()
		if !open {
			return errors.New("the relay connection is closed")
		}
		data, err := json.Marshal(message)
		if err != nil {
			return err
		}
		ws.Call("send", string(data))
		return nil
	}

	var onOpen, onMessage, onClose, onError js.Func
	onOpen = js.FuncOf(func(js.Value, []js.Value) any {
		start := agent.RemoteStart{
			Limits: config.Limits, Projection: config.Projection, Checkpoint: config.Checkpoint,
			AutoPrune: config.AutoPrune, AutoCompact: config.AutoCompact,
			Provider: agent.RemoteProvider{
				ID: provider.ID, Kind: provider.Kind, BaseURL: provider.BaseURL,
				ModelsURL: provider.ModelsURL, APIKey: provider.APIKey,
				ProxyURL: provider.ProxyURL, ProxyPassword: provider.ProxyPassword,
				AuthStyle: provider.AuthStyle, APIFormat: provider.APIFormat,
			},
			Model: config.Model, System: config.System, Mode: config.Mode,
			History: agent.EncodeMessages(history), UserText: sent, UserImages: config.UserImages,
			UserInHistory: config.UserInHistory, NoTools: config.NoTools, MaxSteps: config.MaxSteps,
			StepTimeoutMS: config.StepTimeout.Milliseconds(), MaxTokens: config.MaxTokens,
			ReasoningEffort: config.ReasoningEffort, SessionID: config.SessionID, Title: config.Title,
			MaxToolResultBytes: config.MaxToolResultBytes, MaxHistoryBytes: config.MaxHistoryBytes,
			Temperature: config.Temperature, RedactToolResults: config.RedactToolResults,
			Tools: aiRemoteTools(config),
		}
		if err := send(agent.RemoteClientMessage{Type: "start", Start: &start}); err != nil {
			signal(outcome{err: err})
			return nil
		}
		run.steers.setNotify(func(text string) {
			_ = send(agent.RemoteClientMessage{Type: "steer", Text: text})
		})
		return nil
	})
	onMessage = js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || args[0].Get("data").Type() != js.TypeString {
			return nil
		}
		var message agent.RemoteServerMessage
		if json.Unmarshal([]byte(args[0].Get("data").String()), &message) != nil {
			return nil
		}
		switch message.Type {
		case "event":
			if message.Event != nil {
				emit(*message.Event)
			}
		case "request":
			if config.OnRequest != nil && message.Snapshot != nil && message.Usage != nil {
				config.OnRequest(*message.Snapshot, *message.Usage)
			}
		case "compact_usage":
			if config.OnCompactUsage != nil && message.Usage != nil {
				config.OnCompactUsage(*message.Usage)
			}
		case "compacting":
			if config.OnCompacting != nil {
				config.OnCompacting(message.Active)
			}
		case "before_compact", "checkpoint":
			go func(message agent.RemoteServerMessage) {
				callbackMu.Lock()
				if ctx.Err() != nil {
					callbackMu.Unlock()
					return
				}
				var err error
				switch message.Type {
				case "before_compact":
					if config.BeforeCompact != nil {
						err = config.BeforeCompact(message.Count)
					}
				case "checkpoint":
					if message.Checkpoint == nil {
						err = errors.New("the relay returned no checkpoint")
					} else if config.OnCheckpoint != nil {
						err = config.OnCheckpoint(*message.Checkpoint)
					}
				}
				callbackMu.Unlock()
				reply := agent.RemoteClientMessage{Type: "callback_result", ID: message.ID}
				if err != nil {
					reply.Error = err.Error()
				}
				_ = send(reply)
			}(message)
		case "tool":
			go func(id int64, name, raw string) {
				timeout := config.StepTimeout
				if timeout <= 0 {
					timeout = 90 * time.Second
				}
				toolCtx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				g := config.Gate
				if g.Outputs != nil && config.SessionID != "" && (name == tools.NameTerminalExec || name == tools.NameToolOutputRead) {
					g.SanitizeOutput = agent.Redact
					toolCtx = gate.WithOutputOwner(toolCtx, config.SessionID)
				}
				result := g.Run(toolCtx, name, []byte(raw))
				if ctx.Err() != nil {
					return
				}
				_ = send(agent.RemoteToolResult(id, result))
			}(message.ID, message.Name, message.Args)
		case "done":
			var err error
			if message.Canceled {
				err = context.Canceled
			} else if message.Error != "" {
				err = errors.New(message.Error)
			}
			signal(outcome{messages: agent.DecodeMessages(message.Messages), err: err})
			sendMu.Lock()
			open = false
			sendMu.Unlock()
			_ = ws.Call("close")
		}
		return nil
	})
	onClose = js.FuncOf(func(js.Value, []js.Value) any {
		if ctx.Err() != nil {
			signal(outcome{err: context.Canceled})
		} else {
			signal(outcome{err: errors.New("the relay connection closed")})
		}
		closedOnce.Do(func() { close(closed) })
		return nil
	})
	onError = js.FuncOf(func(js.Value, []js.Value) any {
		signal(outcome{err: errors.New("the relay connection failed")})
		return nil
	})
	ws.Set("onopen", onOpen)
	ws.Set("onmessage", onMessage)
	ws.Set("onclose", onClose)
	ws.Set("onerror", onError)

	go func() {
		select {
		case <-ctx.Done():
			sendMu.Lock()
			open = false
			sendMu.Unlock()
			_ = ws.Call("close")
		case <-closed:
		}
	}()

	result := <-results
	_ = ws.Call("close")
	<-closed
	onOpen.Release()
	onMessage.Release()
	onClose.Release()
	onError.Release()
	return result.messages, result.err
}
