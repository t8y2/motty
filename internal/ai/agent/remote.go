package agent

import (
	"motty/internal/ai/contextmgr"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/modelcatalog"
	"motty/internal/ai/tools"
)

// RemoteProvider describes the model provider the relay constructs for a
// browser-initiated run. Credentials travel only over the authenticated
// WebSocket of the page that already holds them.
type RemoteProvider struct {
	ID            string `json:"id,omitempty"`
	Kind          string `json:"kind"`
	BaseURL       string `json:"baseUrl,omitempty"`
	ModelsURL     string `json:"modelsUrl,omitempty"`
	APIKey        string `json:"apiKey,omitempty"`
	ProxyURL      string `json:"proxyUrl,omitempty"`
	ProxyPassword string `json:"proxyPassword,omitempty"`
	AuthStyle     string `json:"authStyle,omitempty"`
	APIFormat     string `json:"apiFormat,omitempty"`
}

// RemoteMessage is llm.Message in wire form. llm.Message's Images and Thinking
// fields are omitted from its own JSON form (history persistence keeps only
// text), so the run transport carries them explicitly.
type RemoteMessage struct {
	Role       llm.Role            `json:"role"`
	Text       string              `json:"text,omitempty"`
	Images     []llm.Image         `json:"images,omitempty"`
	ToolCalls  []llm.ToolCall      `json:"toolCalls,omitempty"`
	ToolCallID string              `json:"toolCallId,omitempty"`
	ToolFailed bool                `json:"toolFailed,omitempty"`
	Thinking   []llm.ThinkingBlock `json:"thinking,omitempty"`
}

// EncodeMessages converts history to its wire form.
func EncodeMessages(messages []llm.Message) []RemoteMessage {
	if len(messages) == 0 {
		return nil
	}
	out := make([]RemoteMessage, len(messages))
	for index, message := range messages {
		out[index] = RemoteMessage{
			Role: message.Role, Text: message.Text, Images: message.Images,
			ToolCalls: message.ToolCalls, ToolCallID: message.ToolCallID,
			Thinking: message.Thinking, ToolFailed: message.ToolFailed,
		}
	}
	return out
}

// DecodeMessages converts wire history back to llm.Message values.
func DecodeMessages(messages []RemoteMessage) []llm.Message {
	if len(messages) == 0 {
		return nil
	}
	out := make([]llm.Message, len(messages))
	for index, message := range messages {
		out[index] = llm.Message{
			Role: message.Role, Text: message.Text, Images: message.Images,
			ToolCalls: message.ToolCalls, ToolCallID: message.ToolCallID,
			Thinking: message.Thinking, ToolFailed: message.ToolFailed,
		}
	}
	return out
}

// RemoteStart is the first message of a relay-hosted run. It carries
// everything agent.Run needs except the provider object and the tool executor,
// both of which the relay supplies itself.
type RemoteStart struct {
	Limits             modelcatalog.Limits   `json:"limits"`
	Projection         contextmgr.Projection `json:"projection"`
	Checkpoint         contextmgr.Checkpoint `json:"checkpoint"`
	AutoPrune          bool                  `json:"autoPrune,omitempty"`
	AutoCompact        bool                  `json:"autoCompact,omitempty"`
	Tools              []tools.Spec          `json:"tools"`
	Provider           RemoteProvider        `json:"provider"`
	Model              string                `json:"model"`
	System             string                `json:"system"`
	Mode               Mode                  `json:"mode"`
	History            []RemoteMessage       `json:"history,omitempty"`
	UserText           string                `json:"userText"`
	UserImages         []llm.Image           `json:"userImages,omitempty"`
	UserInHistory      bool                  `json:"userInHistory,omitempty"`
	NoTools            bool                  `json:"noTools,omitempty"`
	MaxSteps           int                   `json:"maxSteps,omitempty"`
	StepTimeoutMS      int64                 `json:"stepTimeoutMs,omitempty"`
	MaxTokens          int                   `json:"maxTokens,omitempty"`
	ReasoningEffort    string                `json:"reasoningEffort,omitempty"`
	SessionID          string                `json:"sessionId,omitempty"`
	Title              string                `json:"title,omitempty"`
	MaxToolResultBytes int                   `json:"maxToolResultBytes,omitempty"`
	MaxHistoryBytes    int                   `json:"maxHistoryBytes,omitempty"`
	Temperature        *float64              `json:"temperature,omitempty"`
	RedactToolResults  bool                  `json:"redactToolResults,omitempty"`
}

// RemoteClientMessage is a message from the browser page to the relay on the
// /ai/run socket.
type RemoteClientMessage struct {
	Type   string       `json:"type"` // start | steer | tool_result | callback_result | cancel
	ID     int64        `json:"id,omitempty"`
	Start  *RemoteStart `json:"start,omitempty"`
	Text   string       `json:"text,omitempty"`
	Result *gate.Result `json:"result,omitempty"`
	Error  string       `json:"error,omitempty"`
}

// RemoteServerMessage is a message from the relay to the browser page on the
// /ai/run socket.
type RemoteServerMessage struct {
	Type       string                 `json:"type"` // event | tool | request | compact_usage | compacting | before_compact | checkpoint | done
	Snapshot   *contextmgr.Snapshot   `json:"snapshot,omitempty"`
	Usage      *llm.Usage             `json:"usage,omitempty"`
	Active     bool                   `json:"active,omitempty"`
	Count      int                    `json:"count,omitempty"`
	Checkpoint *contextmgr.Checkpoint `json:"checkpoint,omitempty"`
	Event      *Event                 `json:"event,omitempty"`
	ID         int64                  `json:"id,omitempty"`
	Name       string                 `json:"name,omitempty"`
	Args       string                 `json:"args,omitempty"`
	Messages   []RemoteMessage        `json:"messages,omitempty"`
	Error      string                 `json:"error,omitempty"`
	Canceled   bool                   `json:"canceled,omitempty"`
}

// RemoteToolResult builds the tool_result a browser page sends back to the
// relay-hosted run.
func RemoteToolResult(id int64, result gate.Result) RemoteClientMessage {
	return RemoteClientMessage{Type: "tool_result", ID: id, Result: &result}
}

// RemoteCancel is the message a browser page sends to stop a run.
func RemoteCancel() RemoteClientMessage { return RemoteClientMessage{Type: "cancel"} }
