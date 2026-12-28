//go:build js && wasm

package workbench

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"motty/internal/ai/mcp"
	"motty/internal/wsconn"
)

func webMCPOrigin() string { return js.Global().Get("location").Get("origin").String() }

// StartWebApprovals restores the approval path without opening the AI panel.
func (s *State) StartWebApprovals() {
	settings, err := preferenceAIValues(s)
	if err == nil {
		s.updateWebApprovals(settings.mcpEnabled)
	}
}

func (s *State) updateWebApprovals(enabled bool) {
	if !enabled {
		if s.ai.stopWebApprovals != nil {
			s.ai.stopWebApprovals()
			s.ai.stopWebApprovals = nil
		}
		return
	}
	if s.ai.stopWebApprovals != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.ai.stopWebApprovals = cancel
	// Never send approval decisions to a relay supplied in a page URL.
	address := "ws" + strings.TrimPrefix(webMCPOrigin(), "http") + "/mcp/approvals"
	if token := js.Global().Get("mottyRelayToken").String(); token != "" {
		address += "?token=" + url.QueryEscape(token)
	}
	go func() {
		delay := time.Second
		for ctx.Err() == nil {
			conn, err := wsconn.Dial(address, 10*time.Second)
			if err == nil {
				delay = time.Second
				s.serveWebApprovals(ctx, conn)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
				delay = min(delay*2, time.Minute)
			}
		}
	}()
}

func (s *State) serveWebApprovals(parent context.Context, conn *wsconn.Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	decoder := json.NewDecoder(conn)
	var pending sync.Map
	for {
		var prompt mcp.Approval
		if decoder.Decode(&prompt) != nil {
			return
		}
		if prompt.Request == nil {
			if stop, found := pending.LoadAndDelete(prompt.ID); found {
				stop.(context.CancelFunc)()
			}
			continue
		}
		requestCtx, stop := context.WithCancel(ctx)
		pending.Store(prompt.ID, stop)
		go func() {
			defer stop()
			defer pending.Delete(prompt.ID)
			var answer mcp.Answer
			answer.ID = prompt.ID
			if !s.appAccessBlocked() {
				ok, text, err := s.aiApprover(requestCtx, *prompt.Request)
				if err == nil && !s.appAccessBlocked() {
					answer.Approved, answer.Text = ok, text
				}
			}
			if requestCtx.Err() == nil {
				_ = json.NewEncoder(conn).Encode(answer)
			}
		}()
	}
}
