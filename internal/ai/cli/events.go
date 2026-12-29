package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"motty/internal/ai/llm"
	"strings"
	"unicode/utf8"
)

type parser struct {
	kind  string
	done  bool
	usage llm.Usage
	// streamed holds the text each block of the current message has streamed,
	// by stream index. A snapshot lists only the blocks finished so far, so its
	// positions do not match stream indexes; snapshot blocks are matched by text.
	streamed map[int]string
	text     bool
	// piStreamed marks that the current Pi message already streamed its text,
	// so the message_end snapshot is not appended a second time.
	piStreamed bool
	// session is the OpenCode session ID reported once on the first event that
	// carries it, so later events do not repeat EventSession.
	session string
	// server is the Motty MCP server name configured for this CLI run, used
	// to flag server mismatches in Cursor CLI blocked-tool diagnostics.
	server string
	// cursorStreamed tracks assistant text deltas streamed in the current
	// Cursor CLI turn so flushed snapshots before tool calls are not doubled.
	cursorStreamed string
	cursorDeltas   int
}

func newParser(kind string) *parser { return &parser{kind: kind} }

func newSessionParser(kind, server string) *parser { return &parser{kind: kind, server: server} }
func (p *parser) line(line []byte) ([]llm.Event, error) {
	if p.kind == "antigravity-cli" {
		return p.antigravityLine(line)
	}
	var header struct {
		Type      string `json:"type"`
		IsError   bool   `json:"is_error"`
		SessionID string `json:"sessionID"`
	}
	if json.Unmarshal(line, &header) != nil || header.Type == "" {
		return nil, errors.New("cli: invalid_output")
	}
	if header.Type == "error" || header.Type == "turn.failed" || header.IsError {
		return nil, providerError(line)
	}
	relevant := false
	switch p.kind {
	case "claude-code-cli", "codebuddy-cli", "qoder-cli":
		relevant = header.Type == "stream_event" || header.Type == "assistant" || header.Type == "result"
	case "codex-cli":
		relevant = header.Type == "item.completed" || header.Type == "turn.completed"
	case "opencode-cli":
		relevant = header.Type == "text" || header.Type == "reasoning" || header.Type == "step_finish"
	case "pi-cli":
		relevant = header.Type == "message_start" || header.Type == "message_update" ||
			header.Type == "message_end" || header.Type == "agent_settled"
	case "cursor-cli":
		relevant = header.Type == "assistant" || header.Type == "thinking" ||
			header.Type == "tool_call" || header.Type == "result"
	default:
		return nil, errors.New("cli: unsupported_provider")
	}
	if !relevant {
		return nil, nil
	}
	var v struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		// Cursor stamps each partial assistant message; the un-timestamped copy
		// at the end repeats the whole response and is skipped to avoid doubling
		// it. Text carries a Cursor thinking delta.
		TimestampMs    *int            `json:"timestamp_ms"`
		TimestampMsAlt *int            `json:"timestampMs"`
		ModelCallID    string          `json:"model_call_id"`
		ModelCallIDAlt string          `json:"modelCallId"`
		ToolCall       json.RawMessage `json:"tool_call"`
		ToolCallAlt    json.RawMessage `json:"toolCall"`
		Text           string          `json:"text"`
		Usage          struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			// Cursor reports the same counts under camelCase names.
			InputCamel  int `json:"inputTokens"`
			OutputCamel int `json:"outputTokens"`
			// Pi reports the same counts under its own names.
			PiInput  int `json:"input"`
			PiOutput int `json:"output"`
		} `json:"usage"`
		Event struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Block struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content_block"`
			Delta struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
			} `json:"delta"`
		} `json:"event"`
		Item struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"item"`
		Message struct {
			Role string `json:"role"`
			// Content is an array of blocks for assistant messages and a plain
			// string for user messages, so it is decoded where each kind needs it.
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Assistant struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
		} `json:"assistantMessageEvent"`
		Part struct {
			Text   string `json:"text"`
			Reason string `json:"reason"`
			Tokens struct {
				Input  int `json:"input"`
				Output int `json:"output"`
			} `json:"tokens"`
		} `json:"part"`
	}
	if decodeErr := json.Unmarshal(line, &v); decodeErr != nil || v.Type == "" {
		return nil, errors.New("cli: invalid_output")
	}
	if v.Type == "error" || v.Type == "turn.failed" || v.IsError {
		return nil, errors.New("cli: provider_failed")
	}
	if p.done {
		return nil, errors.New("cli: output_after_completion")
	}
	var out []llm.Event
	if p.kind == "opencode-cli" && header.SessionID != "" && p.session == "" {
		p.session = header.SessionID
		out = append(out, llm.Event{Kind: llm.EventSession, SessionID: header.SessionID})
	}
	add := func(kind llm.EventKind, s string) {
		if s != "" {
			out = append(out, llm.Event{Kind: kind, Text: s})
			if kind == llm.EventText {
				p.text = true
			}
		}
	}
	switch p.kind {
	case "claude-code-cli", "codebuddy-cli", "qoder-cli":
		switch v.Type {
		case "stream_event":
			if v.Event.Type == "message_start" {
				p.streamed = nil
			}
			streamText := func(text string) {
				if text != "" {
					if p.streamed == nil {
						p.streamed = make(map[int]string)
					}
					p.streamed[v.Event.Index] += text
					add(llm.EventText, text)
				}
			}
			if v.Event.Type == "content_block_start" && v.Event.Block.Type == "text" {
				streamText(v.Event.Block.Text)
			}
			switch v.Event.Delta.Type {
			case "text_delta":
				streamText(v.Event.Delta.Text)
			case "thinking_delta":
				add(llm.EventReasoning, v.Event.Delta.Thinking)
			}
		case "assistant":
			// Skip the snapshot blocks whose text already streamed; each match
			// is used once so identical blocks still count separately.
			for _, block := range messageBlocks(v.Message.Content) {
				if block.Type != "text" {
					continue
				}
				matched := false
				for index, text := range p.streamed {
					if text == block.Text {
						delete(p.streamed, index)
						matched = true
						break
					}
				}
				if !matched {
					add(llm.EventText, block.Text)
				}
			}
		case "result":
			if v.Subtype != "success" {
				return nil, providerError(line)
			}
			if !p.text {
				add(llm.EventText, v.Result)
			}
			p.done = true
			p.usage = llm.Usage{InputTokens: v.Usage.Input, OutputTokens: v.Usage.Output}
		}
	case "codex-cli":
		switch v.Type {
		case "item.completed":
			switch v.Item.Type {
			case "agent_message":
				add(llm.EventText, v.Item.Text)
			case "reasoning":
				add(llm.EventReasoning, v.Item.Text)
			}
		case "turn.completed":
			p.done = true
			p.usage = llm.Usage{InputTokens: v.Usage.Input, OutputTokens: v.Usage.Output}
		}
	case "opencode-cli":
		switch v.Type {
		case "text":
			add(llm.EventText, v.Part.Text)
		case "reasoning":
			add(llm.EventReasoning, v.Part.Text)
		case "step_finish":
			p.usage.InputTokens += v.Part.Tokens.Input
			p.usage.OutputTokens += v.Part.Tokens.Output
			if v.Part.Reason == "stop" {
				p.done = true
			}
		}
	case "pi-cli":
		switch v.Type {
		case "message_start":
			if v.Message.Role == "assistant" {
				p.piStreamed = false
			}
		case "message_update":
			switch v.Assistant.Type {
			case "text_delta":
				p.piStreamed = true
				add(llm.EventText, v.Assistant.Delta)
			case "thinking_delta":
				add(llm.EventReasoning, v.Assistant.Delta)
			case "error":
				return nil, providerError(line)
			}
			if v.Usage.PiInput > 0 || v.Usage.PiOutput > 0 {
				p.usage = llm.Usage{InputTokens: v.Usage.PiInput, OutputTokens: v.Usage.PiOutput}
			}
		case "message_end":
			if v.Message.Role == "assistant" && !p.piStreamed {
				for _, block := range messageBlocks(v.Message.Content) {
					if block.Type == "text" {
						add(llm.EventText, block.Text)
					}
				}
			}
			if v.Usage.PiInput > 0 || v.Usage.PiOutput > 0 {
				p.usage = llm.Usage{InputTokens: v.Usage.PiInput, OutputTokens: v.Usage.PiOutput}
			}
		case "agent_settled":
			p.done = true
		}
	case "cursor-cli":
		switch v.Type {
		case "assistant":
			var chunk strings.Builder
			for _, block := range messageBlocks(v.Message.Content) {
				if block.Type == "text" {
					chunk.WriteString(block.Text)
				}
			}
			piece := chunk.String()
			// Cursor emits timestamped deltas and also flushes the accumulated
			// text right before a tool call (with model_call_id and timestamp_ms),
			// interaction_query/retry (with timestamp_ms), and at turn end (without
			// timestamp_ms). Skip snapshots that duplicate already-streamed text.
			if v.TimestampMs == nil && v.TimestampMsAlt == nil {
				if !p.text && piece != "" {
					add(llm.EventText, piece)
				}
				p.cursorStreamed, p.cursorDeltas = "", 0
				break
			}
			if piece == "" {
				break
			}
			hasModelCallID := v.ModelCallID != "" || v.ModelCallIDAlt != ""
			if p.cursorStreamed != "" && piece == p.cursorStreamed && (hasModelCallID || p.cursorDeltas > 1) {
				p.cursorStreamed, p.cursorDeltas = "", 0
				break
			}
			add(llm.EventText, piece)
			if hasModelCallID {
				p.cursorStreamed, p.cursorDeltas = "", 0
			} else {
				p.cursorStreamed += piece
				p.cursorDeltas++
			}
		case "thinking":
			p.cursorStreamed, p.cursorDeltas = "", 0
			if v.Subtype == "delta" {
				add(llm.EventReasoning, v.Text)
			}
		case "tool_call":
			p.cursorStreamed, p.cursorDeltas = "", 0
			if v.Subtype == "completed" {
				rawCall := v.ToolCall
				if len(rawCall) == 0 {
					rawCall = v.ToolCallAlt
				}
				if blocked, ok := cursorBlockedMCPCall(rawCall, p.server); ok {
					out = append(out, blocked)
				}
			}
		case "result":
			p.cursorStreamed, p.cursorDeltas = "", 0
			if v.Subtype != "success" || v.IsError {
				return nil, providerError(line)
			}
			p.done = true
			p.usage = llm.Usage{InputTokens: v.Usage.InputCamel, OutputTokens: v.Usage.OutputCamel}
		}
	default:
		return nil, errors.New("cli: unsupported_provider")
	}
	return out, nil
}

type textBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// messageBlocks reads an assistant message's content array; a user message's
// string content yields none.
func messageBlocks(raw json.RawMessage) []textBlock {
	var blocks []textBlock
	_ = json.Unmarshal(raw, &blocks)
	return blocks
}

func providerError(raw []byte) error {
	return classifyProviderError(string(raw))
}

// classifyProviderError maps provider text to a fixed error so raw output,
// which can contain credentials, never reaches the user or logs.
func classifyProviderError(message string) error {
	text := strings.ToLower(message)
	for _, hint := range []string{"not logged in", "not authenticated", "authentication required", "authentication failed", "not signed in", "please sign in", "please log in", "please run /login", "use /login", "login required"} {
		if strings.Contains(text, hint) {
			return errors.New("cli: login_required")
		}
	}
	return errors.New("cli: provider_failed")
}

type cursorMCPToolCall struct {
	Args struct {
		Name                  string `json:"name"`
		ToolName              string `json:"toolName"`
		ToolNameSnake         string `json:"tool_name"`
		ProviderIdentifier    string `json:"providerIdentifier"`
		ProviderIdentifierSnk string `json:"provider_identifier"`
		ServerIdentifier      string `json:"serverIdentifier"`
		ServerIdentifierSnake string `json:"server_identifier"`
	} `json:"args"`
	Result json.RawMessage `json:"result"`
}

// cursorBlockedMCPCall extracts a sanitized diagnostic event when Cursor CLI
// refuses or fails to resolve an MCP tool call before it reaches Motty. Raw
// tool arguments are never decoded or emitted.
func cursorBlockedMCPCall(raw json.RawMessage, expectedServer string) (llm.Event, bool) {
	if len(raw) == 0 {
		return llm.Event{}, false
	}
	var wrapper struct {
		MCP      *cursorMCPToolCall `json:"mcpToolCall"`
		MCPSnake *cursorMCPToolCall `json:"mcp_tool_call"`
	}
	if json.Unmarshal(raw, &wrapper) != nil {
		return llm.Event{}, false
	}
	call := wrapper.MCP
	if call == nil {
		call = wrapper.MCPSnake
	}
	if call == nil || len(call.Result) == 0 {
		return llm.Event{}, false
	}
	kind, detail := cursorBlockedMCPResult(call.Result)
	if kind == "" {
		return llm.Event{}, false
	}
	toolName := firstNonEmpty(call.Args.ToolName, call.Args.ToolNameSnake, call.Args.Name)
	toolName = sanitizeIdentifier(toolName, 64)
	if toolName == "" {
		toolName = "mcp_tool"
	}
	provider := sanitizeIdentifier(firstNonEmpty(call.Args.ProviderIdentifier, call.Args.ProviderIdentifierSnk), 64)
	serverID := sanitizeIdentifier(firstNonEmpty(call.Args.ServerIdentifier, call.Args.ServerIdentifierSnake), 64)
	actualServer := firstNonEmpty(provider, serverID)

	var serverNote string
	switch {
	case actualServer == "":
		serverNote = "server=empty"
	case expectedServer != "" && strings.EqualFold(actualServer, expectedServer):
		serverNote = "server=matched"
	case expectedServer != "":
		serverNote = fmt.Sprintf("server_mismatch(got=%s, expected=%s)", actualServer, expectedServer)
	default:
		serverNote = "server=" + actualServer
	}
	if provider != "" && serverID != "" && !strings.EqualFold(provider, serverID) {
		serverNote += fmt.Sprintf(", server_id=%s", serverID)
	}
	summary := fmt.Sprintf("Blocked by Cursor CLI before reaching Motty (%s; %s, tool=%s)", kind, serverNote, toolName)
	if clean := sanitizeCLIDiagnostic(detail, 240); clean != "" {
		summary += ": " + clean
	}
	return llm.Event{
		Kind:     llm.EventToolBlocked,
		ToolCall: &llm.ToolCall{Name: toolName, Arguments: "{}"},
		Text:     summary,
	}, true
}

func cursorBlockedMCPResult(raw json.RawMessage) (kind, detail string) {
	var flat struct {
		Rejected *struct {
			Reason string `json:"reason"`
		} `json:"rejected"`
		PermissionDenied *struct {
			Error string `json:"error"`
		} `json:"permissionDenied"`
		PermissionDeniedSnake *struct {
			Error string `json:"error"`
		} `json:"permission_denied"`
		ServerNotFound *struct {
			Name string `json:"name"`
		} `json:"serverNotFound"`
		ServerNotFoundSnake *struct {
			Name string `json:"name"`
		} `json:"server_not_found"`
		ToolNotFound *struct {
			Name string `json:"name"`
		} `json:"toolNotFound"`
		ToolNotFoundSnake *struct {
			Name string `json:"name"`
		} `json:"tool_not_found"`
		Err *struct {
			Error string `json:"error"`
		} `json:"error"`
		Case  string          `json:"case"`
		Value json.RawMessage `json:"value"`
	}
	if json.Unmarshal(raw, &flat) != nil {
		return "", ""
	}
	switch {
	case flat.Rejected != nil:
		return "rejected", flat.Rejected.Reason
	case flat.PermissionDenied != nil:
		return "permission_denied", flat.PermissionDenied.Error
	case flat.PermissionDeniedSnake != nil:
		return "permission_denied", flat.PermissionDeniedSnake.Error
	case flat.ServerNotFound != nil:
		return "server_not_found", flat.ServerNotFound.Name
	case flat.ServerNotFoundSnake != nil:
		return "server_not_found", flat.ServerNotFoundSnake.Name
	case flat.ToolNotFound != nil:
		return "tool_not_found", flat.ToolNotFound.Name
	case flat.ToolNotFoundSnake != nil:
		return "tool_not_found", flat.ToolNotFoundSnake.Name
	case flat.Err != nil:
		if isCursorLocalMCPBlockError(flat.Err.Error) {
			return "error", flat.Err.Error
		}
		return "", ""
	case flat.Case != "":
		var payload struct {
			Reason string `json:"reason"`
			Error  string `json:"error"`
			Name   string `json:"name"`
		}
		_ = json.Unmarshal(flat.Value, &payload)
		switch flat.Case {
		case "rejected":
			return "rejected", payload.Reason
		case "permissionDenied", "permission_denied":
			return "permission_denied", payload.Error
		case "serverNotFound", "server_not_found":
			return "server_not_found", payload.Name
		case "toolNotFound", "tool_not_found":
			return "tool_not_found", payload.Name
		case "error":
			if isCursorLocalMCPBlockError(payload.Error) {
				return "error", payload.Error
			}
		}
	}
	return "", ""
}

func isCursorLocalMCPBlockError(msg string) bool {
	lower := strings.ToLower(msg)
	for _, hint := range []string{
		"user rejected mcp",
		"mcp tool execution blocked",
		"has no callable tools",
		"not the tool",
		"not found",
	} {
		if strings.Contains(lower, hint) {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sanitizeIdentifier(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < maxBytes; i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' || c == ':' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func sanitizeCLIDiagnostic(s string, maxBytes int) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		if r == ' ' || r == '	' {
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		b.WriteRune(r)
		space = false
	}
	out := strings.TrimSpace(b.String())
	lower := strings.ToLower(out)
	if idx := strings.Index(lower, "bearer "); idx >= 0 {
		out = strings.TrimSpace(out[:idx]) + " [redacted]"
	}
	if len(out) <= maxBytes {
		return out
	}
	cut := maxBytes
	for cut > 0 && !utf8.ValidString(out[:cut]) {
		cut--
	}
	return strings.TrimSpace(out[:cut]) + "..."
}
