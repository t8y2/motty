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
	"motty/internal/ai/llm"
	"motty/internal/ai/store"
)

func aiRemoteProvider(provider store.Provider) agent.RemoteProvider {
	return agent.RemoteProvider{
		ID: provider.ID, Kind: provider.Kind, BaseURL: provider.BaseURL,
		ModelsURL: provider.ModelsURL, APIKey: provider.APIKey,
		ProxyURL: provider.ProxyURL, ProxyPassword: provider.ProxyPassword,
		AuthStyle: provider.AuthStyle, APIFormat: provider.APIFormat,
	}
}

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
			Provider:   aiRemoteProvider(provider),
			RetryModel: run.decideRoute != nil,
			Model:      config.Model, System: config.System, Mode: config.Mode,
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
		case "retry":
			// The UI may wait for manual confirmation. Keep the socket responsive.
			go func() {
				reply := agent.RemoteClientMessage{Type: "retry_result", ID: message.ID}
				if run.decideRoute != nil && message.Failure != nil {
					v := run.decideRoute(ctx, *message.Failure, message.Partial)
					if v.provider != nil {
						reply.Retry = &agent.RemoteRetry{Provider: aiRemoteProvider(v.keyed), Model: v.model, ReasoningEffort: v.effort}
					}
				}
				if err := send(reply); err != nil {
					signal(outcome{err: err})
				}
			}()
		case "tool":
			go func(id int64, name, raw string) {
				timeout := config.StepTimeout
				if timeout <= 0 {
					timeout = 90 * time.Second
				}
				toolCtx, cancel := context.WithTimeout(ctx, timeout)
				defer cancel()
				result := config.Gate.Run(toolCtx, name, []byte(raw))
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
