// Package llm is a small streaming client for two LLM wire protocols:
// OpenAI-compatible Chat Completions and Anthropic Messages. It uses only the
// standard library, never logs, and scrubs provider credentials from errors.
package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Role is the author of a Message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ToolCall is a complete tool invocation requested by the model.
type ToolCall struct {
	ID   string
	Name string
	// Arguments is raw JSON text: a JSON object, or "{}" when empty.
	Arguments string
	// ExtraContent is opaque provider state returned with the call that the
	// next request must echo back unchanged. Gemini's OpenAI-compatible
	// endpoint puts the thought signature it requires there.
	ExtraContent json.RawMessage `json:"extra_content,omitempty"`
}

// Image is a picture sent with a user message or a tool result. MediaType is one of the four
// formats every vision endpoint accepts; DetectImage finds it from the bytes.
type Image struct {
	MediaType string
	Data      []byte
}

// Media types an Image can carry.
const (
	ImagePNG  = "image/png"
	ImageJPEG = "image/jpeg"
	ImageGIF  = "image/gif"
	ImageWebP = "image/webp"
)

// DetectImage names the format of data from its signature, never from a file
// name, or returns "" when it is none of the supported ones.
func DetectImage(data []byte) string {
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return ImagePNG
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return ImageJPEG
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return ImageGIF
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return ImageWebP
	}
	return ""
}

// Message is one conversation turn. RoleTool messages carry the result text
// of the call named by ToolCallID, and the pictures it returned. Images belong
// to user and tool messages; they stay out of the JSON form, which the CLI
// backends embed in their prompt.
type Message struct {
	Role       Role
	Text       string
	Images     []Image `json:"-"`
	ToolCalls  []ToolCall
	ToolCallID string
	// Thinking is the reasoning blocks of an assistant turn that Anthropic
	// requires back, unchanged, while the turn continues through tool calls.
	// It is kept for the run in progress only, so it stays out of the JSON form.
	Thinking []ThinkingBlock `json:"-"`
}

// ThinkingBlock is one thinking or redacted_thinking block of a Messages API
// response, with the signature that proves it came from the model.
type ThinkingBlock struct {
	Text      string
	Signature string
	// Redacted marks a redacted_thinking block, whose opaque payload is in Data.
	Redacted bool
	Data     string
}

// ReasoningOnlyTurn returns the assistant message that carries a reasoning-only
// turn back on the next request. Thinking-mode Chat Completions providers read
// their chain of thought back from earlier assistant turns; a reasoning model
// can end a turn after its thinking with no prose and no tool call, and asking
// again with that turn in place lets it continue instead of thinking the whole
// request over. ok is false when the blocks hold no reasoning those providers
// replay.
func ReasoningOnlyTurn(blocks []ThinkingBlock) (Message, bool) {
	if reasoningContent(blocks) == "" {
		return Message{}, false
	}
	return Message{Role: RoleAssistant, Thinking: blocks}, true
}

// ToolSpec declares a tool the model may call.
type ToolSpec struct {
	Name        string
	Description string
	// Schema is a JSON Schema object; empty means no parameters.
	Schema json.RawMessage
}

// Request is one model invocation.
type Request struct {
	Model           string
	System          string
	Messages        []Message
	Tools           []ToolSpec
	MaxTokens       int
	Temperature     *float64
	ReasoningEffort string
	// SessionID identifies the conversation the request continues. Providers
	// that route on it (OpenCode's x-opencode-session) receive it; empty means
	// a one-off request.
	SessionID string
	// Title names the conversation as the user sees it. CLI backends whose
	// provider-side sessions keep a title use it when creating a session.
	Title string
}

// EventKind classifies a streamed Event.
type EventKind uint8

const (
	EventText EventKind = iota
	EventReasoning
	EventToolCall
	EventDone
	EventError
	// EventThinking carries one finished ThinkingBlock to keep for replay; the
	// readable text already went out as EventReasoning deltas.
	EventThinking
	// EventSession reports the provider-side session a CLI run created or
	// resumed. SessionID carries it; it may arrive before the first output.
	EventSession
	// EventToolBlocked reports a tool call that an external CLI refused or
	// could not resolve before it reached Motty's MCP server. ToolCall names
	// the tool without raw arguments, and Text carries a sanitized diagnostic.
	EventToolBlocked
)

// Usage is the token accounting reported by the provider, when it reports any.
type Usage struct {
	// InputTokens counts every prompt token of the request, cached or not.
	InputTokens  int
	OutputTokens int
	// CacheReadTokens is the part of InputTokens the provider served from its
	// prompt cache, CacheWriteTokens the part it stored there (Anthropic
	// reports it, OpenAI-compatible providers do not). Zero means none or
	// not reported.
	CacheReadTokens  int
	CacheWriteTokens int
}

// Add returns the sum of u and o.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens + o.InputTokens,
		OutputTokens:     u.OutputTokens + o.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens + o.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens + o.CacheWriteTokens,
	}
}

// Event is one streamed item. Exactly one EventDone or EventError terminates
// a stream, unless the caller's context is cancelled first.
type Event struct {
	Kind       EventKind
	Text       string
	SessionID  string
	ToolCall   *ToolCall
	Thinking   *ThinkingBlock
	Usage      Usage
	StopReason string
	Err        error
}

// Authentication styles. An empty style keeps the protocol's historical
// behavior: x-api-key for Anthropic and Authorization: Bearer for
// OpenAI-compatible endpoints.
const (
	AuthStyleAPIKey = "api_key"
	AuthStyleBearer = "bearer"
)

// ProviderHeader is one extra request header: a bare-token name and the value
// it carries.
type ProviderHeader struct {
	Name  string
	Value string
}

// Config selects the endpoint and credentials of a Provider.
type Config struct {
	BaseURL   string
	ModelsURL string
	APIKey    string
	// ProxyURL is the provider's own outbound proxy: http, https, socks5 or
	// socks5h. Empty follows the environment's proxy settings. A password in
	// the URL is used as-is; ProxyPassword is the vault-backed equivalent.
	ProxyURL      string
	ProxyPassword string
	// AuthStyle applies to Anthropic only. AuthStyleBearer sends the key as
	// Authorization: Bearer instead of x-api-key. OpenAI-compatible requests
	// always use bearer authentication.
	AuthStyle string
	// Headers are the extra request headers the provider's configured endpoint
	// asked for, such as a gateway's tenant header. A pair takes effect when
	// its name is set; the user's headers are set after the built-in ones, so
	// they win over defaults this client would otherwise send.
	Headers []ProviderHeader
	// Client is used for all requests. Nil selects a client with no overall
	// timeout but with dial, TLS and response-header timeouts.
	Client *http.Client
	// MaxResponseBytes bounds the total bytes of one SSE stream (default 16 MiB).
	MaxResponseBytes int64
	// IdleTimeout fails a stream that delivers no data for this long (default
	// 2m). A provider can hold a connection open without producing anything,
	// and no other timeout covers that.
	IdleTimeout time.Duration
}

// Provider streams model output and lists models.
type Provider interface {
	Stream(ctx context.Context, req Request) (<-chan Event, error)
	Models(ctx context.Context) ([]ModelInfo, error)
}

// ModelInfo identifies a selectable model.
type ModelInfo struct {
	ID string
	// DisplayName is empty when the provider supplies no label. The UI falls back to ID.
	DisplayName string
}

// HTTPError is returned for a non-2xx response. Body is a bounded,
// secret-scrubbed snippet.
type HTTPError struct {
	StatusCode int
	Status     string
	Body       string
}

func (e *HTTPError) Error() string {
	if e.Body == "" {
		return "llm: HTTP " + e.Status
	}
	return "llm: HTTP " + e.Status + ": " + e.Body
}

const (
	defaultMaxResponse = 16 << 20
	defaultIdle        = 2 * time.Minute
	maxLineBytes       = 1 << 20
	maxErrBody         = 512
	maxModelsBody      = 4 << 20
)

type base struct {
	endpoint  string // normalized base, no trailing slash
	key       string
	authStyle string
	proxyPass string
	// headers are the user's extra request headers, name-trimmed; empty when
	// none is configured.
	headers []ProviderHeader
	client  *http.Client
	max     int64
	idle    time.Duration
}

func newBase(cfg Config, endpoint string) base {
	c := NewHTTPClient(cfg)
	m := cfg.MaxResponseBytes
	if m <= 0 {
		m = defaultMaxResponse
	}
	idle := cfg.IdleTimeout
	if idle <= 0 {
		idle = defaultIdle
	}
	_, proxyPass, _ := ParseProxyURL(cfg.ProxyURL)
	if cfg.ProxyPassword != "" {
		proxyPass = cfg.ProxyPassword
	}
	headers := make([]ProviderHeader, 0, len(cfg.Headers))
	for _, h := range cfg.Headers {
		if name := strings.TrimSpace(h.Name); name != "" {
			headers = append(headers, ProviderHeader{Name: name, Value: h.Value})
		}
	}
	return base{endpoint: endpoint, key: cfg.APIKey, authStyle: cfg.AuthStyle, proxyPass: proxyPass,
		headers: headers, client: c, max: m, idle: idle}
}

// extraHeader adds the provider's configured headers to a request. It runs
// last among a request's header functions, so the user's values win over
// anything the protocol's own headers set.
func (b *base) extraHeader(r *http.Request) {
	for _, h := range b.headers {
		r.Header.Set(h.Name, h.Value)
	}
}

func defaultClient(cfg Config) *http.Client {
	if c := platformClient(cfg); c != nil {
		return c
	}
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Client{Transport: &http.Transport{
		Proxy:                 proxyFor(cfg.ProxyURL, cfg.ProxyPassword),
		DialContext:           d.DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}}
}

// scrub removes API keys, proxy passwords and custom header values, including
// their JSON-escaped forms. Prefer longer matches when credentials overlap.
func (b *base) scrub(s string) string {
	secrets := make([]string, 0, 2+len(b.headers))
	secrets = append(secrets, b.key, b.proxyPass)
	for _, header := range b.headers {
		secrets = append(secrets, header.Value)
	}
	var variants []string
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		variants = append(variants, secret)
		if esc, err := json.Marshal(secret); err == nil && len(esc) > 2 {
			variants = append(variants, string(esc[1:len(esc)-1]))
		}
	}
	if len(variants) == 0 {
		return s
	}
	sort.SliceStable(variants, func(i, j int) bool { return len(variants[i]) > len(variants[j]) })
	replacements := make([]string, 0, 2*len(variants))
	for _, variant := range variants {
		replacements = append(replacements, variant, "***")
	}
	return strings.NewReplacer(replacements...).Replace(s)
}

type scrubbedError struct {
	msg string
	err error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.err }

func (b *base) scrubErr(err error) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	if scrubbed := b.scrub(message); scrubbed != message {
		return &scrubbedError{msg: scrubbed, err: errors.Unwrap(err)}
	}
	return err
}

// do performs a request and converts non-2xx statuses to *HTTPError.
func (b *base) do(ctx context.Context, method, url string, body []byte, hdr func(*http.Request)) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, b.scrubErr(err)
	}
	hdr(req)
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, b.scrubErr(err)
	}
	if resp.StatusCode/100 != 2 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, &HTTPError{StatusCode: resp.StatusCode, Status: b.scrub(resp.Status), Body: b.snippet(snippet)}
	}
	return resp, nil
}

func (b *base) snippet(raw []byte) string {
	s := b.scrub(strings.ToValidUTF8(string(raw), "?"))
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxErrBody {
		s = strings.ToValidUTF8(s[:maxErrBody], "") + "..."
	}
	return s
}

// normalizeBase parses and trims a user supplied base URL.
func normalizeBase(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("llm: invalid base URL %q", raw)
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func cutSuffixFold(s, suf string) (string, bool) {
	if len(s) >= len(suf) && strings.EqualFold(s[len(s)-len(suf):], suf) {
		return s[:len(s)-len(suf)], true
	}
	return s, false
}

// ErrInvalidToolArgs is returned when a model emits tool call arguments that
// cannot be parsed as a JSON object even after safe repairs.
var ErrInvalidToolArgs = errors.New("llm: tool arguments are not a valid JSON object")

// validateArgs returns arguments as a JSON object text, "{}" when empty.
// It applies a small set of unambiguous repairs (single-layer double-encoded
// JSON string, unescaped control whitespace inside strings, and trailing
// commas) before rejecting malformed input.
func validateArgs(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "{}", nil
	}
	if s[0] == '{' && json.Valid([]byte(s)) {
		return s, nil
	}
	if repaired, ok := repairArgsObject(s); ok {
		return repaired, nil
	}
	return "", fmt.Errorf("%w (%d bytes, %s)", ErrInvalidToolArgs, len(s), describeInvalidArgs(s))
}

func repairArgsObject(s string) (string, bool) {
	candidate := s
	if candidate[0] == '"' {
		var inner string
		if err := json.Unmarshal([]byte(candidate), &inner); err != nil {
			if err2 := json.Unmarshal([]byte(repairJSONControlsAndCommas(candidate)), &inner); err2 != nil {
				return "", false
			}
		}
		candidate = strings.TrimSpace(inner)
		if candidate == "" {
			return "{}", true
		}
		if candidate[0] == '{' && json.Valid([]byte(candidate)) {
			return candidate, true
		}
	}
	if candidate[0] != '{' {
		return "", false
	}
	repaired := repairJSONControlsAndCommas(candidate)
	if len(repaired) > 0 && repaired[0] == '{' && json.Valid([]byte(repaired)) {
		return repaired, true
	}
	return "", false
}

func repairJSONControlsAndCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inString {
			if escaped {
				b.WriteByte(ch)
				escaped = false
				continue
			}
			switch ch {
			case '\\':
				b.WriteByte(ch)
				escaped = true
			case '"':
				b.WriteByte(ch)
				inString = false
			case '\n':
				b.WriteString(`\n`)
			case '\r':
				b.WriteString(`\r`)
			case '\t':
				b.WriteString(`\t`)
			default:
				b.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '"':
			b.WriteByte(ch)
			inString = true
		case ',':
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
			b.WriteByte(ch)
		default:
			b.WriteByte(ch)
		}
	}
	return strings.TrimSpace(b.String())
}

func describeInvalidArgs(s string) string {
	if s[0] != '{' {
		return "does not start with '{'"
	}
	var raw json.RawMessage
	err := json.Unmarshal([]byte(s), &raw)
	if err == nil {
		return "not a JSON object"
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "unexpected end of JSON input") {
		return "unexpected end of JSON input"
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Sprintf("syntax error at byte %d", se.Offset)
	}
	return "invalid JSON syntax"
}

func validateSchema(raw json.RawMessage) (json.RawMessage, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return json.RawMessage(`{"type":"object","properties":{}}`), nil
	}
	if t[0] != '{' || !json.Valid(t) {
		return nil, errors.New("llm: tool schema is not a valid JSON object")
	}
	return t, nil
}

func validateRequest(req Request) error {
	if strings.TrimSpace(req.Model) == "" {
		return errors.New("llm: request has no model")
	}
	if len(req.Messages) == 0 {
		return errors.New("llm: request has no messages")
	}
	for _, t := range req.Tools {
		if t.Name == "" {
			return errors.New("llm: tool without a name")
		}
	}
	for _, m := range req.Messages {
		if len(m.Images) > 0 && m.Role != RoleUser && m.Role != RoleTool {
			return errors.New("llm: only user and tool messages carry images")
		}
		for _, image := range m.Images {
			if len(image.Data) == 0 || image.MediaType == "" || DetectImage(image.Data) != image.MediaType {
				return errors.New("llm: image is empty or not in its declared format")
			}
		}
	}
	return nil
}

// dataURL is an image as the data: URL the OpenAI APIs take.
func (i Image) dataURL() string {
	return "data:" + i.MediaType + ";base64," + base64.StdEncoding.EncodeToString(i.Data)
}

// sortedModels converts IDs into a sorted catalog without empty or duplicate IDs.
func sortedModels(ids []string) []ModelInfo {
	sort.Strings(ids)
	models := make([]ModelInfo, 0, len(ids))
	for i, s := range ids {
		if s == "" || (i > 0 && s == ids[i-1]) {
			continue
		}
		models = append(models, ModelInfo{ID: s})
	}
	return models
}

// errorMessage extracts a message from an "error" JSON value, which may be an
// object with a message or a plain string.
func errorMessage(raw json.RawMessage) string {
	var o struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	}
	if json.Unmarshal(raw, &o) == nil && (o.Message != "" || o.Type != "") {
		if o.Message == "" {
			return o.Type
		}
		return o.Message
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		return s
	}
	return strings.TrimSpace(string(raw))
}

// decodeBounded decodes one JSON document of at most maxModelsBody bytes.
func decodeBounded(r io.Reader, v any) error {
	lr := &io.LimitedReader{R: r, N: maxModelsBody + 1}
	data, err := io.ReadAll(lr)
	if err != nil {
		return err
	}
	if len(data) > maxModelsBody {
		return errors.New("llm: response body too large")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("llm: malformed response: %w", err)
	}
	return nil
}

// StopsAtLimit reports whether a provider's stop reason means it cut the answer
// off because the output budget ran out, so the caller can say so instead of
// presenting half an answer as the whole of it.
func StopsAtLimit(reason string) bool {
	switch reason {
	case "length", "max_tokens", "max_output_tokens":
		return true
	}
	return false
}
