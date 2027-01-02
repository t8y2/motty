package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

type openAI struct {
	base
	baseErr        error
	modelsEndpoint string
	modelsErr      error
}

// NewOpenAI returns a Provider speaking OpenAI-compatible Chat Completions.
// An empty BaseURL selects https://api.openai.com/v1.
func NewOpenAI(cfg Config) Provider {
	u, err := openAIBase(cfg.BaseURL)
	p := &openAI{base: newBase(cfg, u), baseErr: err}
	if strings.TrimSpace(cfg.ModelsURL) != "" {
		p.modelsEndpoint, p.modelsErr = openAIModelsBase(cfg.ModelsURL)
	}
	return p
}

// openAIModelsBase normalizes a models URL: trailing slashes and a pasted
// /models suffix are dropped, and a bare host gets /v1.
func openAIModelsBase(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	u, err := normalizeBase(raw)
	if err != nil {
		return "", err
	}
	if path, ok := cutSuffixFold(u.Path, "/models"); ok {
		u.Path = path
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	return u.String(), nil
}

// openAIBase normalizes a base URL: trailing slashes and a pasted
// /chat/completions or /responses suffix are dropped, and a bare host gets /v1.
// Which of the two routes is used follows the provider, not the pasted address.
func openAIBase(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "https://api.openai.com/v1", nil
	}
	u, err := normalizeBase(raw)
	if err != nil {
		return "", err
	}
	if path, ok := cutSuffixFold(u.Path, "/chat/completions"); ok {
		u.Path = path
	} else {
		u.Path, _ = cutSuffixFold(u.Path, "/responses")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	return u.String(), nil
}

func (p *openAI) auth(r *http.Request) {
	r.Header.Set("Accept", "text/event-stream")
	if p.key != "" {
		r.Header.Set("Authorization", "Bearer "+p.key)
	}
}

type oaToolFunc struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Arguments   *string         `json:"arguments,omitempty"`
}

type oaToolCall struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Function oaToolFunc `json:"function"`
	// ExtraContent is provider state that must go back with the call, such as
	// Gemini's thought signature.
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

// oaPart is one piece of a user message that carries pictures.
type oaPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

type oaImageURL struct {
	URL string `json:"url"`
}

// oaContent is a message's content: null, a string, or, when the message has
// pictures, a list of parts. Plain text stays a string because not every
// OpenAI-compatible server reads the list form.
type oaContent struct {
	text  *string
	parts []oaPart
}

func (c oaContent) MarshalJSON() ([]byte, error) {
	switch {
	case c.parts != nil:
		return json.Marshal(c.parts)
	case c.text != nil:
		return json.Marshal(*c.text)
	}
	return []byte("null"), nil
}

type oaMessage struct {
	Role       string       `json:"role"`
	Content    oaContent    `json:"content"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	// ReasoningContent returns an assistant turn's chain of thought to the
	// provider that wrote it. Thinking-mode providers (DeepSeek, Moonshot)
	// read the next step of a tool turn from it, and DeepSeek refuses a
	// request that carries tools without it.
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type oaTool struct {
	Type     string     `json:"type"`
	Function oaToolFunc `json:"function"`
}

// oaThinking is Zhipu's thinking switch. GLM-4.5 through GLM-5.1 have no
// reasoning_effort; enabled lets the model think (forced from 4.7 on, decided
// by the model before that) and disabled turns thinking off.
type oaThinking struct {
	Type string `json:"type"`
}

type oaRequest struct {
	Model         string      `json:"model"`
	Messages      []oaMessage `json:"messages"`
	Stream        bool        `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
	Tools []oaTool `json:"tools,omitempty"`
	// The output cap has two names. OpenAI's reasoning models reject
	// max_tokens and require max_completion_tokens; the other
	// OpenAI-compatible endpoints document max_tokens, and some only know that
	// one. Exactly one is sent, chosen by the model in buildBody.
	MaxTokens           int         `json:"max_tokens,omitempty"`
	MaxCompletionTokens int         `json:"max_completion_tokens,omitempty"`
	Temperature         *float64    `json:"temperature,omitempty"`
	ReasoningEffort     string      `json:"reasoning_effort,omitempty"`
	Thinking            *oaThinking `json:"thinking,omitempty"`
}

// requiresMaxCompletionTokens reports whether a model rejects max_tokens.
// OpenAI's o-series and gpt-5 and later generations only accept
// max_completion_tokens; older models and OpenAI-compatible endpoints keep the
// legacy name. A model identifier may carry a gateway's routing prefix, so only
// the last path segment is read.
func requiresMaxCompletionTokens(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if slash := strings.LastIndexByte(name, '/'); slash >= 0 {
		name = name[slash+1:]
	}
	// o1, o1-mini, o1-preview, o3-pro, o4-mini, o5: "o" and one generation
	// digit, then the end or a suffix. This keeps names such as o200k_base out.
	if len(name) >= 2 && name[0] == 'o' && name[1] >= '1' && name[1] <= '9' {
		rest := name[2:]
		if rest == "" || rest[0] == '-' || rest[0] == '.' || rest[0] == ':' {
			return true
		}
	}
	// gpt-5 and later major generations, including gpt-5.1, gpt-5-mini and
	// gpt-5.1-codex. gpt-4o and gpt-4.1 still take max_tokens.
	if rest, ok := strings.CutPrefix(name, "gpt-"); ok {
		digits := 0
		for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
			digits++
		}
		if major, err := strconv.Atoi(rest[:digits]); err == nil && major >= 5 {
			return true
		}
	}
	return false
}

// glmThinking is the thinking switch for a GLM model with no reasoning_effort:
// GLM-4.5 through GLM-5.1. The level none turns thinking off; every other
// level, including the app's default for these models, keeps it on. GLM-5.2
// and later keep reasoning_effort, and older GLM models do not think, so both
// get nil. A model whose reasoning settings are disabled sends no level and
// gets no switch either.
func glmThinking(model, effort string) *oaThinking {
	if effort == "" {
		return nil
	}
	major, minor, ok := glmGeneration(model)
	if !ok || !(major == 4 && minor >= 5 || major == 5 && minor <= 1) {
		return nil
	}
	if effort == "none" {
		return &oaThinking{Type: "disabled"}
	}
	return &oaThinking{Type: "enabled"}
}

// glmGeneration reads the generation of a GLM model name, after any gateway
// path or vendor prefix (custom-channel/glm-4.7-flash, zai.glm-5.3).
func glmGeneration(model string) (major, minor int, ok bool) {
	name := strings.ToLower(strings.TrimSpace(model))
	for {
		index := strings.Index(name, "glm-")
		if index < 0 {
			return 0, 0, false
		}
		if index == 0 || name[index-1] == '/' || name[index-1] == '.' || name[index-1] == ':' {
			rest := name[index+4:]
			digits := 0
			for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
				digits++
			}
			if digits > 0 {
				major, _ = strconv.Atoi(rest[:digits])
				rest = rest[digits:]
				if len(rest) > 1 && rest[0] == '.' {
					end := 1
					for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
						end++
					}
					if end > 1 {
						minor, _ = strconv.Atoi(rest[1:end])
					}
				}
				return major, minor, true
			}
		}
		name = name[index+4:]
	}
}

// toolImagesNote introduces the pictures tool calls returned, which follow the
// round's results: Chat Completions cannot put them in a tool message, and some
// Anthropic-compatible gateways drop them from a tool_result.
const toolImagesNote = "The pictures returned by the tool calls above, in the order of the calls."

func (p *openAI) buildBody(req Request) ([]byte, error) {
	if err := validateRequest(req); err != nil {
		return nil, err
	}
	out := oaRequest{
		Model:           req.Model,
		Stream:          true,
		Temperature:     req.Temperature,
		ReasoningEffort: req.ReasoningEffort,
	}
	if req.MaxTokens > 0 {
		if requiresMaxCompletionTokens(req.Model) {
			out.MaxCompletionTokens = req.MaxTokens
		} else {
			out.MaxTokens = req.MaxTokens
		}
	}
	if out.Thinking = glmThinking(req.Model, req.ReasoningEffort); out.Thinking != nil || out.ReasoningEffort == "default" {
		out.ReasoningEffort = ""
	}
	out.StreamOptions = &struct {
		IncludeUsage bool `json:"include_usage"`
	}{true}
	str := func(s string) *string { return &s }
	if req.System != "" {
		out.Messages = append(out.Messages, oaMessage{Role: "system", Content: oaContent{text: str(req.System)}})
	}
	// A tool message takes only text, so the pictures a round of tool calls
	// returned follow its tool messages as one user message.
	var pictures []Image
	flush := func() {
		if len(pictures) == 0 {
			return
		}
		parts := []oaPart{{Type: "text", Text: toolImagesNote}}
		for _, image := range pictures {
			parts = append(parts, oaPart{Type: "image_url", ImageURL: &oaImageURL{URL: image.dataURL()}})
		}
		out.Messages = append(out.Messages, oaMessage{Role: string(RoleUser), Content: oaContent{parts: parts}})
		pictures = nil
	}
	for _, m := range req.Messages {
		if m.Role != RoleTool {
			flush()
		}
		om := oaMessage{Role: string(m.Role)}
		switch m.Role {
		case RoleSystem, RoleUser:
			om.Content = oaContent{text: str(m.Text)}
			if len(m.Images) > 0 {
				om.Content = oaContent{parts: []oaPart{{Type: "text", Text: m.Text}}}
				for _, image := range m.Images {
					om.Content.parts = append(om.Content.parts, oaPart{Type: "image_url", ImageURL: &oaImageURL{URL: image.dataURL()}})
				}
			}
		case RoleAssistant:
			if m.Text != "" || len(m.ToolCalls) == 0 {
				om.Content = oaContent{text: str(m.Text)}
			}
			om.ReasoningContent = reasoningContent(m.Thinking)
			for _, tc := range m.ToolCalls {
				args, err := validateArgs(tc.Arguments)
				if err != nil {
					return nil, fmt.Errorf("tool call %q: %w", tc.Name, err)
				}
				om.ToolCalls = append(om.ToolCalls, oaToolCall{ID: tc.ID, Type: "function",
					Function: oaToolFunc{Name: tc.Name, Arguments: &args}, ExtraContent: tc.ExtraContent})
			}
		case RoleTool:
			if m.ToolCallID == "" {
				return nil, errors.New("llm: tool message without ToolCallID")
			}
			om.Content, om.ToolCallID = oaContent{text: str(m.Text)}, m.ToolCallID
			pictures = append(pictures, m.Images...)
		default:
			return nil, fmt.Errorf("llm: unknown role %q", m.Role)
		}
		out.Messages = append(out.Messages, om)
	}
	flush()
	for _, t := range req.Tools {
		schema, err := validateSchema(t.Schema)
		if err != nil {
			return nil, fmt.Errorf("tool %q: %w", t.Name, err)
		}
		out.Tools = append(out.Tools, oaTool{Type: "function",
			Function: oaToolFunc{Name: t.Name, Description: t.Description, Parameters: schema}})
	}
	return json.Marshal(out)
}

// reasoningContent is the chain of thought a Chat Completions stream
// reported, joined for the next request. Blocks that came from another API,
// where the text is only a summary, carry a signature or are redacted and are
// not the provider's own words.
func reasoningContent(blocks []ThinkingBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Redacted || b.Signature != "" || b.Text == "" {
			continue
		}
		parts = append(parts, b.Text)
	}
	return strings.Join(parts, "")
}

func (p *openAI) Stream(ctx context.Context, req Request) (<-chan Event, error) {
	if p.baseErr != nil {
		return nil, p.baseErr
	}
	body, err := p.buildBody(req)
	if err != nil {
		return nil, err
	}
	resp, err := p.do(ctx, http.MethodPost, p.endpoint+"/chat/completions", body, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/json")
		p.auth(r)
		sessionHeader(r, req.SessionID)
		p.extraHeader(r)
	})
	if err != nil {
		return nil, err
	}
	return p.pump(ctx, resp.Body, &oaHandler{
		dsml:      newDSMLFilter(true, len(req.Tools) > 0),
		reasoning: newDSMLFilter(true, len(req.Tools) > 0),
	}), nil
}

// Models lists the model IDs reported by the OpenAI-compatible endpoint.
func (p *openAI) Models(ctx context.Context) ([]ModelInfo, error) {
	if p.modelsErr != nil {
		return nil, p.modelsErr
	}
	endpoint := p.endpoint
	if p.modelsEndpoint != "" {
		endpoint = p.modelsEndpoint
	} else if p.baseErr != nil {
		return nil, p.baseErr
	}
	resp, err := p.do(ctx, http.MethodGet, endpoint+"/models", nil, func(r *http.Request) {
		r.Header.Set("Accept", "application/json")
		if p.key != "" {
			r.Header.Set("Authorization", "Bearer "+p.key)
		}
		p.extraHeader(r)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := decodeBounded(resp.Body, &list); err != nil {
		return nil, p.scrubErr(err)
	}
	ids := make([]string, 0, len(list.Data))
	for _, d := range list.Data {
		ids = append(ids, d.ID)
	}
	return sortedModels(ids), nil
}

type oaToolDelta struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	ExtraContent json.RawMessage `json:"extra_content"`
}

type oaDelta struct {
	Content          string        `json:"content"`
	ReasoningContent string        `json:"reasoning_content"`
	Reasoning        string        `json:"reasoning"`
	ToolCalls        []oaToolDelta `json:"tool_calls"`
}

type oaChoice struct {
	Delta        oaDelta `json:"delta"`
	FinishReason *string `json:"finish_reason"`
}

type oaUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	// The cached share of PromptTokens is reported under different names:
	// OpenAI and most compatible providers nest it, DeepSeek and Moonshot do not.
	PromptTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
	CachedTokens         int `json:"cached_tokens"`
}

// cacheRead is the number of prompt tokens served from the provider's cache.
func (u *oaUsage) cacheRead() int {
	for _, n := range [...]int{u.PromptTokensDetails.CachedTokens, u.PromptCacheHitTokens, u.CachedTokens} {
		if n > 0 {
			return min(n, u.PromptTokens)
		}
	}
	return 0
}

type oaChunk struct {
	Choices []oaChoice      `json:"choices"`
	Usage   *oaUsage        `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

type oaPartial struct {
	id, name string
	args     strings.Builder
	// extra is the provider state that came with the call. The provider sends
	// it whole, usually with the id and name, so the latest value replaces an
	// earlier one.
	extra json.RawMessage
}

type oaHandler struct {
	calls    map[int]*oaPartial
	last     int
	finished bool
	stop     string
	usage    Usage
	// dsml recovers tool calls a provider wrote as text, and recovered says
	// one was, so the stop reason can name the turn a tool turn.
	dsml      dsmlFilter
	recovered bool
	// reasoning keeps tool-call markup out of the thinking channel. Its calls
	// are held until the turn ends: only a turn that would otherwise be empty
	// acts on them, so a call the model merely planned while it also answered
	// (or called natively) never runs twice.
	reasoning      dsmlFilter
	reasoningCalls []ToolCall
	// thought is the thinking channel as the provider wrote it, kept to be
	// sent back with the turn.
	thought strings.Builder
	// toolSent says a tool call already left this turn, and texted says the
	// content channel published prose.
	toolSent bool
	texted   bool
	// chunk is reused between events. Strings and tool calls still allocate
	// inside it; this only saves rebuilding the outer struct and the choices
	// slice for every token.
	chunk oaChunk
}

func (h *oaHandler) slot(d oaToolDelta) *oaPartial {
	if h.calls == nil {
		h.calls = map[int]*oaPartial{}
	}
	var idx int
	switch {
	case d.Index != nil:
		idx = *d.Index
	case d.ID != "" && len(h.calls) > 0:
		idx = h.last + 1
		for i, c := range h.calls {
			if c.id == d.ID {
				idx = i
				break
			}
			if i >= idx {
				idx = i + 1
			}
		}
	case len(h.calls) > 0:
		idx = h.last
	}
	h.last = idx
	c := h.calls[idx]
	if c == nil {
		c = &oaPartial{}
		h.calls[idx] = c
	}
	return c
}

func (h *oaHandler) flushTools(em *emitter) error {
	idxs := make([]int, 0, len(h.calls))
	for i := range h.calls {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	for _, i := range idxs {
		c := h.calls[i]
		args, err := validateArgs(c.args.String())
		if err != nil {
			if StopsAtLimit(h.stop) && errors.Is(err, ErrInvalidToolArgs) {
				continue
			}
			return fmt.Errorf("tool call %q: %w", c.name, err)
		}
		if c.name == "" {
			return errors.New("llm: tool call without a name")
		}
		id := c.id
		if id == "" {
			id = "call_" + strconv.Itoa(i)
		}
		tc := &ToolCall{ID: id, Name: c.name, Arguments: args, ExtraContent: c.extra}
		h.toolSent = true
		if err := em.send(Event{Kind: EventToolCall, ToolCall: tc}); err != nil {
			return err
		}
	}
	h.calls = nil
	return nil
}

func (h *oaHandler) finish(em *emitter) error {
	if err := h.flushReasoning(em); err != nil {
		return err
	}
	if err := h.flushTools(em); err != nil {
		return err
	}
	if err := h.flushText(em); err != nil {
		return err
	}
	if err := h.emitReasoningCalls(em); err != nil {
		return err
	}
	if h.recovered && (h.stop == "" || h.stop == "stop") {
		h.stop = "tool_calls"
	}
	if h.thought.Len() > 0 {
		block := ThinkingBlock{Text: h.thought.String()}
		h.thought.Reset()
		if err := em.send(Event{Kind: EventThinking, Thinking: &block}); err != nil {
			return err
		}
	}
	return em.send(Event{Kind: EventDone, Usage: h.usage, StopReason: h.stop})
}

// text publishes one content delta after the DSML filter has taken the
// markup out of it.
func (h *oaHandler) text(delta string, em *emitter) error {
	text, calls, err := h.dsml.push(delta)
	if err != nil {
		return err
	}
	return h.emitText(text, calls, em)
}

// reasoningText publishes one thinking delta after the DSML filter has taken
// the markup out of it. A thinking block that breaks the parser is dropped
// rather than ending a turn that can still answer: the model may quote the
// markup while reasoning about it.
func (h *oaHandler) reasoningText(delta string, em *emitter) error {
	text, calls, err := h.reasoning.push(delta)
	if err != nil {
		h.reasoning.reset()
		return nil
	}
	h.reasoningCalls = append(h.reasoningCalls, calls...)
	if text != "" {
		h.thought.WriteString(text)
		return em.send(Event{Kind: EventReasoning, Text: text})
	}
	return nil
}

// flushText publishes what the content filter still holds when the model has
// finished. Leftover markup does not fail a turn that already answered: the
// markup is protocol noise, and the error would hide the answer and keep it out
// of the history. A turn the provider cut off at its output limit is a
// truncation, which StopReason reports; the filter's error would hide that too.
func (h *oaHandler) flushText(em *emitter) error {
	text, calls, err := h.dsml.flush()
	if err != nil && (h.texted || StopsAtLimit(h.stop)) {
		err = nil
	}
	if err != nil {
		return err
	}
	return h.emitText(text, calls, em)
}

// flushReasoning publishes the tail of the thinking channel and holds any call
// it recovered until the turn ends.
func (h *oaHandler) flushReasoning(em *emitter) error {
	text, calls, err := h.reasoning.flush()
	if err != nil {
		// Thinking that yields no call is not a broken answer.
		h.reasoning.reset()
		text, calls = "", nil
	}
	h.reasoningCalls = append(h.reasoningCalls, calls...)
	if text != "" {
		h.thought.WriteString(text)
		return em.send(Event{Kind: EventReasoning, Text: text})
	}
	return nil
}

// emitReasoningCalls acts on a call the provider wrote into the thinking
// channel. It runs only when nothing else answered the turn: a call the model
// also made natively would otherwise run twice, and markup the model merely
// quoted would run a command it never asked for.
func (h *oaHandler) emitReasoningCalls(em *emitter) error {
	defer func() { h.reasoningCalls = nil }()
	if h.toolSent || h.texted {
		return nil
	}
	for i := range h.reasoningCalls {
		h.toolSent, h.recovered = true, true
		if err := em.send(Event{Kind: EventToolCall, ToolCall: &h.reasoningCalls[i]}); err != nil {
			return err
		}
	}
	return nil
}

func (h *oaHandler) emitText(text string, calls []ToolCall, em *emitter) error {
	if text != "" {
		if strings.TrimSpace(text) != "" {
			h.texted = true
		}
		if err := em.send(Event{Kind: EventText, Text: text}); err != nil {
			return err
		}
	}
	for i := range calls {
		h.recovered, h.toolSent = true, true
		if err := em.send(Event{Kind: EventToolCall, ToolCall: &calls[i]}); err != nil {
			return err
		}
	}
	return nil
}

func (h *oaHandler) event(ev sseEvent, em *emitter) (bool, error) {
	if bytes.Equal(bytes.TrimSpace(ev.Data), []byte("[DONE]")) {
		return true, h.finish(em)
	}
	// Clear the reused chunk while keeping the choices backing array. The JSON
	// decoder overwrites fields that are present and leaves absent ones as
	// they were, so every element up to capacity must be zeroed first.
	if cap := cap(h.chunk.Choices); cap > 0 {
		choices := h.chunk.Choices[:cap]
		for index := range choices {
			choices[index] = oaChoice{}
		}
		h.chunk.Choices = choices[:0]
	} else {
		h.chunk.Choices = nil
	}
	h.chunk.Usage, h.chunk.Error = nil, nil
	if err := json.Unmarshal(ev.Data, &h.chunk); err != nil {
		return false, fmt.Errorf("llm: malformed stream chunk: %w", err)
	}
	c := &h.chunk
	if len(c.Error) > 0 && string(c.Error) != "null" {
		return false, errors.New("llm: provider error: " + errorMessage(c.Error))
	}
	if c.Usage != nil {
		h.usage = Usage{InputTokens: c.Usage.PromptTokens, OutputTokens: c.Usage.CompletionTokens, CacheReadTokens: c.Usage.cacheRead()}
	}
	if len(c.Choices) == 0 {
		return false, nil
	}
	ch := c.Choices[0]
	r := ch.Delta.ReasoningContent
	if r == "" {
		r = ch.Delta.Reasoning
	}
	if r != "" {
		if err := h.reasoningText(r, em); err != nil {
			return false, err
		}
	}
	if ch.Delta.Content != "" {
		if err := h.text(ch.Delta.Content, em); err != nil {
			return false, err
		}
	}
	for _, d := range ch.Delta.ToolCalls {
		s := h.slot(d)
		if d.ID != "" && s.id == "" {
			s.id = d.ID
		}
		if d.Function.Name != "" && s.name == "" {
			s.name = d.Function.Name
		}
		s.args.WriteString(d.Function.Arguments)
		if len(d.ExtraContent) > 0 {
			s.extra = d.ExtraContent
		}
	}
	if ch.FinishReason != nil && *ch.FinishReason != "" {
		h.finished, h.stop = true, *ch.FinishReason
		return false, h.flushTools(em)
	}
	return false, nil
}

// eof tolerates servers that omit [DONE] after a finish_reason.
func (h *oaHandler) eof(em *emitter) error {
	if !h.finished {
		return errors.New("llm: stream ended before completion")
	}
	return h.finish(em)
}
