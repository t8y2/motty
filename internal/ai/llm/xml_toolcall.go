package llm

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// Standard XML tool-call protocols emitted by non-DSML serving lanes (MiniMax,
// Anthropic/Claude, Qwen/Hermes, Qwen3-Coder, GLM-4, vLLM/Ollama/SGLang). Like
// DeepSeek's DSML, a provider or relay can leak these blocks into the content
// or reasoning stream instead of structured tool_calls, stopping an agent run
// mid-task and showing raw XML in the conversation.

var xmlToolTagNames = []string{
	"tool_call",
	"tool_calls",
	"function_call",
	"function_calls",
	"minimax:tool_call",
	"antml:function_calls",
	"antml:invoke",
	"invoke",
	"function",
}

func isXMLToolTagName(name string) bool {
	for _, candidate := range xmlToolTagNames {
		if name == candidate {
			return true
		}
	}
	return false
}

func isXMLToolTagPrefix(prefix string) bool {
	for _, candidate := range xmlToolTagNames {
		if strings.HasPrefix(candidate, prefix) {
			return true
		}
	}
	return false
}

func isXMLTagNameByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == ':' || b == '-'
}

// xmlToolTag reports the length of a complete XML tool-call tag at the start of
// s, or 0 when s does not start with one. partial says s may still grow into a
// recognized tag, so the caller must hold it for the next delta.
func xmlToolTag[S ~string | ~[]byte](s S) (n int, closer bool, tagName string, partial bool) {
	if len(s) == 0 || s[0] != '<' {
		return 0, false, "", false
	}
	i := 1
	skipSpace := func() {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
	}
	skipSpace()
	if i >= len(s) {
		return 0, false, "", true
	}
	if s[i] == '/' {
		closer = true
		i++
		skipSpace()
		if i >= len(s) {
			return 0, true, "", true
		}
	}
	nameStart := i
	for i < len(s) && isXMLTagNameByte(s[i]) {
		i++
	}
	name := string(s[nameStart:i])
	if name == "" {
		return 0, false, "", false
	}
	if i >= len(s) {
		if isXMLToolTagPrefix(name) {
			return 0, closer, "", true
		}
		return 0, false, "", false
	}
	if !isXMLToolTagName(name) {
		return 0, false, "", false
	}
	if closer {
		skipSpace()
		if i >= len(s) {
			return 0, true, "", true
		}
		if s[i] == '>' {
			return i + 1, true, name, false
		}
		return 0, false, "", false
	}
	switch name {
	case "function":
		if s[i] != '=' {
			return 0, false, "", false
		}
		valStart := i + 1
		limit := len(s)
		if limit > dsmlHoldLimit {
			limit = dsmlHoldLimit
		}
		for j := valStart; j < limit; j++ {
			if s[j] == '>' {
				if strings.TrimSpace(string(s[valStart:j])) == "" {
					return 0, false, "", false
				}
				return j + 1, false, name, false
			}
			if s[j] == '<' || s[j] == '\n' || s[j] == '\r' {
				return 0, false, "", false
			}
		}
		if len(s) > dsmlHoldLimit {
			return 0, false, "", false
		}
		return 0, false, "", true
	case "invoke", "antml:invoke":
		if s[i] != ' ' && s[i] != '\t' {
			return 0, false, "", false
		}
		attrStart := i
		limit := len(s)
		if limit > dsmlHoldLimit {
			limit = dsmlHoldLimit
		}
		for j := attrStart; j < limit; j++ {
			if s[j] == '>' {
				if dsmlAttribute(string(s[attrStart:j]), "name") == "" {
					return 0, false, "", false
				}
				return j + 1, false, name, false
			}
			if s[j] == '<' {
				return 0, false, "", false
			}
		}
		if len(s) > dsmlHoldLimit {
			return 0, false, "", false
		}
		return 0, false, "", true
	default:
		skipSpace()
		if i >= len(s) {
			return 0, false, "", true
		}
		if s[i] == '>' {
			return i + 1, false, name, false
		}
		return 0, false, "", false
	}
}

var (
	xmlInvokeRe        = regexp.MustCompile(`(?s)<[ \t]*(?:antml:)?invoke\b([^>]*)>(.*?)<[ \t]*/[ \t]*(?:antml:)?invoke[ \t]*>`)
	xmlParamOpenRe     = regexp.MustCompile(`(?s)<[ \t]*(?:antml:)?parameter\b([^>]*)>`)
	xmlParamCloseRe    = regexp.MustCompile(`(?s)<[ \t]*/[ \t]*(?:antml:)?(?:parameter|param)[ \t]*>`)
	xmlFuncRe          = regexp.MustCompile(`(?s)<[ \t]*function=([^>\s]+)[ \t]*>(.*?)<[ \t]*/[ \t]*function[ \t]*>`)
	xmlFuncParamOpenRe = regexp.MustCompile(`(?s)<[ \t]*parameter=([^>\s]+)[ \t]*>`)
	xmlFuncParamClose  = regexp.MustCompile(`(?s)<[ \t]*/[ \t]*parameter[ \t]*>`)
	xmlArgPairRe       = regexp.MustCompile(`(?s)<[ \t]*arg_key[ \t]*>(.*?)<[ \t]*/[ \t]*arg_key[ \t]*>\s*<[ \t]*arg_value[ \t]*>(.*?)<[ \t]*/[ \t]*arg_value[ \t]*>`)
	xmlJSONNameRe      = regexp.MustCompile(`(?s)\{\s*"name"\s*:`)
)

// looksLikeXMLToolMarkup distinguishes a damaged or truncated XML tool-call
// block from ordinary prose that happened to mention a tag such as "<tool_call>".
func looksLikeXMLToolMarkup(xmlTag, raw string) bool {
	switch xmlTag {
	case "minimax:tool_call", "antml:function_calls", "antml:invoke", "function":
		return true
	case "invoke":
		return strings.Contains(raw, "<parameter") || strings.Contains(raw, "</invoke>")
	}
	inner := stripOuterXMLWrapper(raw)
	return strings.Contains(inner, "<invoke") ||
		strings.Contains(inner, "<antml:invoke") ||
		strings.Contains(inner, "<function=") ||
		strings.Contains(inner, "<parameter") ||
		strings.Contains(inner, "<arg_key>") ||
		xmlJSONNameRe.MatchString(inner)
}

// stripOuterXMLWrapper removes an outer wrapper tag pair (such as <tool_call>
// ... </tool_call> or <minimax:tool_call> ... </minimax:tool_call>) when
// present. Unclosed wrappers still have their opening tag removed so complete
// invokes inside a truncated block can be recovered.
func stripOuterXMLWrapper(raw string) string {
	n, closer, tagName, partial := xmlToolTag(raw)
	if n == 0 || partial || closer {
		return raw
	}
	switch tagName {
	case "invoke", "antml:invoke", "function":
		return raw
	}
	body := raw[n:]
	// Strip a trailing matching closer if present.
	if cut := strings.LastIndexByte(body, '<'); cut >= 0 {
		cn, ccloser, cname, cpartial := xmlToolTag(body[cut:])
		if cn > 0 && !cpartial && ccloser && cname == tagName && strings.TrimSpace(body[cut+cn:]) == "" {
			body = body[:cut]
		}
	}
	return body
}

// recoverXMLCalls parses all complete tool calls out of an XML tool-call block.
func recoverXMLCalls(raw string) []ToolCall {
	inner := stripOuterXMLWrapper(raw)
	if calls := recoverXMLInvokeCalls(inner); len(calls) > 0 {
		return calls
	}
	if calls := recoverXMLFunctionCalls(inner); len(calls) > 0 {
		return calls
	}
	if calls := recoverXMLArgKeyCalls(inner); len(calls) > 0 {
		return calls
	}
	if calls := recoverXMLJSONCalls(inner); len(calls) > 0 {
		return calls
	}
	return nil
}

// recoverXMLInvokeCalls recovers <invoke name="..."><parameter name="...">...</parameter></invoke>
// and its antml: namespaced variant.
func recoverXMLInvokeCalls(markup string) []ToolCall {
	var calls []ToolCall
	for _, m := range xmlInvokeRe.FindAllStringSubmatchIndex(markup, -1) {
		name := dsmlAttribute(markup[m[2]:m[3]], "name")
		if name == "" {
			continue
		}
		args, ok := xmlInvokeArguments(markup[m[4]:m[5]])
		if !ok {
			continue
		}
		calls = append(calls, ToolCall{Name: name, Arguments: args})
	}
	return calls
}

func xmlInvokeArguments(body string) (string, bool) {
	if !xmlParamOpenRe.MatchString(body) {
		raw := strings.TrimSpace(body)
		if raw == "" {
			return "{}", true
		}
		args, err := validateArgs(raw)
		return args, err == nil
	}
	var b strings.Builder
	b.WriteByte('{')
	comma := false
	for pos := 0; pos < len(body); {
		m := xmlParamOpenRe.FindStringSubmatchIndex(body[pos:])
		if m == nil {
			break
		}
		attrs := body[pos+m[2] : pos+m[3]]
		rest := pos + m[1]
		next := xmlParamOpenRe.FindStringIndex(body[rest:])
		close := xmlParamCloseRe.FindStringIndex(body[rest:])
		var value string
		switch {
		case close != nil && (next == nil || close[0] < next[0]):
			value = body[rest : rest+close[0]]
			pos = rest + close[1]
		case next != nil:
			value = strings.TrimRight(body[rest:rest+next[0]], " \t\r\n")
			pos = rest + next[0]
		default:
			value = strings.TrimRight(body[rest:], " \t\r\n")
			pos = len(body)
		}
		if name := dsmlAttribute(attrs, "name"); name != "" {
			if comma {
				b.WriteByte(',')
			}
			comma = true
			key, _ := json.Marshal(name)
			b.Write(key)
			b.WriteByte(':')
			b.WriteString(dsmlValue(value, dsmlAttribute(attrs, "string") == "true"))
		}
	}
	b.WriteByte('}')
	args, err := validateArgs(b.String())
	return args, err == nil
}

// recoverXMLFunctionCalls recovers Qwen3-Coder style blocks:
// <function=terminal_exec><parameter=command>uptime</parameter></function>.
func recoverXMLFunctionCalls(markup string) []ToolCall {
	var calls []ToolCall
	for _, m := range xmlFuncRe.FindAllStringSubmatchIndex(markup, -1) {
		name := strings.Trim(strings.TrimSpace(markup[m[2]:m[3]]), `"'`)
		if name == "" {
			continue
		}
		args, ok := xmlFuncArguments(markup[m[4]:m[5]])
		if !ok {
			continue
		}
		calls = append(calls, ToolCall{Name: name, Arguments: args})
	}
	return calls
}

func xmlFuncArguments(body string) (string, bool) {
	if !xmlFuncParamOpenRe.MatchString(body) {
		raw := strings.TrimSpace(body)
		if raw == "" {
			return "{}", true
		}
		args, err := validateArgs(raw)
		return args, err == nil
	}
	var b strings.Builder
	b.WriteByte('{')
	comma := false
	for pos := 0; pos < len(body); {
		m := xmlFuncParamOpenRe.FindStringSubmatchIndex(body[pos:])
		if m == nil {
			break
		}
		name := strings.Trim(strings.TrimSpace(body[pos+m[2]:pos+m[3]]), `"'`)
		rest := pos + m[1]
		next := xmlFuncParamOpenRe.FindStringIndex(body[rest:])
		close := xmlFuncParamClose.FindStringIndex(body[rest:])
		var value string
		switch {
		case close != nil && (next == nil || close[0] < next[0]):
			value = trimEdgeNewlines(body[rest : rest+close[0]])
			pos = rest + close[1]
		case next != nil:
			value = strings.TrimRight(trimLeadingNewline(body[rest:rest+next[0]]), " \t\r\n")
			pos = rest + next[0]
		default:
			value = strings.TrimRight(trimLeadingNewline(body[rest:]), " \t\r\n")
			pos = len(body)
		}
		if name != "" {
			if comma {
				b.WriteByte(',')
			}
			comma = true
			key, _ := json.Marshal(name)
			b.Write(key)
			b.WriteByte(':')
			b.WriteString(dsmlValue(value, false))
		}
	}
	b.WriteByte('}')
	args, err := validateArgs(b.String())
	return args, err == nil
}

func trimLeadingNewline(s string) string {
	s = strings.TrimPrefix(s, "\r\n")
	s = strings.TrimPrefix(s, "\n")
	return s
}

func trimEdgeNewlines(s string) string {
	s = trimLeadingNewline(s)
	if strings.HasSuffix(s, "\r\n") {
		s = s[:len(s)-2]
	} else if strings.HasSuffix(s, "\n") {
		s = s[:len(s)-1]
	}
	return s
}

// recoverXMLArgKeyCalls recovers GLM-4 style blocks:
// <tool_call>terminal_exec<arg_key>command</arg_key><arg_value>uptime</arg_value></tool_call>.
func recoverXMLArgKeyCalls(inner string) []ToolCall {
	first := strings.Index(inner, "<arg_key>")
	if first < 0 {
		return nil
	}
	name := strings.TrimSpace(inner[:first])
	if name == "" || strings.ContainsAny(name, "<>\r\n\t ") {
		return nil
	}
	matches := xmlArgPairRe.FindAllStringSubmatch(inner[first:], -1)
	if len(matches) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteByte('{')
	comma := false
	for _, m := range matches {
		k := strings.TrimSpace(m[1])
		if k == "" {
			continue
		}
		if comma {
			b.WriteByte(',')
		}
		comma = true
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		b.WriteString(dsmlValue(m[2], false))
	}
	b.WriteByte('}')
	args, err := validateArgs(b.String())
	if err != nil {
		return nil
	}
	return []ToolCall{{Name: name, Arguments: args}}
}

// recoverXMLJSONCalls recovers JSON-in-XML blocks such as Qwen2.5/Qwen3/Hermes:
// <tool_call>{"name":"terminal_exec","arguments":{"command":"uptime"}}</tool_call>.
func recoverXMLJSONCalls(inner string) []ToolCall {
	s := strings.TrimSpace(inner)
	if s == "" {
		return nil
	}
	// Strip an optional markdown code fence if the model wrapped the JSON.
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = strings.TrimSpace(s[nl+1:])
			s = strings.TrimSuffix(s, "```")
			s = strings.TrimSpace(s)
		}
	}
	if s == "" || (s[0] != '{' && s[0] != '[') {
		return nil
	}
	type jsonCall struct {
		Name       string          `json:"name"`
		Arguments  json.RawMessage `json:"arguments"`
		Parameters json.RawMessage `json:"parameters"`
	}
	convert := func(c jsonCall) (ToolCall, bool) {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			return ToolCall{}, false
		}
		rawArgs := c.Arguments
		if len(bytes.TrimSpace(rawArgs)) == 0 {
			rawArgs = c.Parameters
		}
		args, ok := normalizeXMLJSONArgs(rawArgs)
		if !ok {
			return ToolCall{}, false
		}
		return ToolCall{Name: name, Arguments: args}, true
	}

	var calls []ToolCall
	dec := json.NewDecoder(strings.NewReader(s))
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if err == io.EOF {
				break
			}
			return calls
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		switch trimmed[0] {
		case '[':
			var list []jsonCall
			if json.Unmarshal(trimmed, &list) == nil {
				for _, item := range list {
					if tc, ok := convert(item); ok {
						calls = append(calls, tc)
					}
				}
			}
		case '{':
			var item jsonCall
			if json.Unmarshal(trimmed, &item) == nil {
				if tc, ok := convert(item); ok {
					calls = append(calls, tc)
				}
			}
		}
	}
	return calls
}

func normalizeXMLJSONArgs(raw json.RawMessage) (string, bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return "{}", true
	}
	if t[0] == '"' {
		var s string
		if err := json.Unmarshal(t, &s); err != nil {
			return "", false
		}
		t = bytes.TrimSpace([]byte(s))
	}
	args, err := validateArgs(string(t))
	if err != nil {
		return "", false
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(args)); err != nil {
		return "", false
	}
	return compact.String(), true
}

// mdCodeState tracks Markdown fenced code blocks (``` / ~~~) and inline code
// spans (`...`) one byte at a time so arbitrary delta chunking produces the
// exact same state as whole-input scanning.
type mdCodeState struct {
	atLineStart bool
	lineIndent  int
	blankLine   bool

	fenceChar  byte // 0, '`', or '~'
	fenceLen   int
	fenceRun   int
	fenceClose bool

	tildeOpenRun int

	inlineTicks     int
	openTickRun     int
	openAtLineStart bool
	pendingFenceLen int
	closeTickRun    int
}

func (s *mdCodeState) isFastPlain() bool {
	return !s.atLineStart && s.fenceChar == 0 && s.inlineTicks == 0 && s.openTickRun == 0 && s.tildeOpenRun == 0
}

func hasControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<', '`', '\n', '\r':
			return true
		}
	}
	return false
}

// inCodeBefore reports whether the next byte b (such as '<') falls inside a
// fenced code block or inline code span.
func (s *mdCodeState) inCodeBefore(b byte) bool {
	if s.fenceChar != 0 || s.tildeOpenRun >= 3 {
		return true
	}
	if s.openTickRun > 0 {
		return b != '`'
	}
	if s.inlineTicks > 0 {
		if s.closeTickRun == s.inlineTicks && b != '`' {
			return false
		}
		return true
	}
	return false
}

func (s *mdCodeState) advance(text string) {
	for i := 0; i < len(text); i++ {
		s.step(text[i])
	}
}

func (s *mdCodeState) step(b byte) {
	if s.fenceChar != 0 {
		if b == '\n' {
			if s.fenceClose {
				s.fenceChar = 0
				s.fenceLen = 0
			}
			s.atLineStart = true
			s.lineIndent = 0
			s.blankLine = true
			s.fenceRun = 0
			s.fenceClose = false
			return
		}
		if b == '\r' {
			return
		}
		if s.fenceClose {
			if b != ' ' && b != '\t' {
				s.fenceClose = false
			}
			return
		}
		if s.atLineStart {
			if b == ' ' && s.fenceRun == 0 && s.lineIndent < 3 {
				s.lineIndent++
				return
			}
			if b == s.fenceChar {
				s.fenceRun++
				if s.fenceRun >= s.fenceLen {
					s.fenceClose = true
				}
				return
			}
			s.atLineStart = false
			s.fenceRun = 0
		}
		return
	}

	if b == '\r' {
		return
	}
	if b == '\n' {
		if s.tildeOpenRun >= 3 {
			s.fenceChar = '~'
			s.fenceLen = s.tildeOpenRun
			s.tildeOpenRun = 0
			s.atLineStart = true
			s.lineIndent = 0
			s.blankLine = true
			s.fenceRun = 0
			s.fenceClose = false
			return
		}
		s.tildeOpenRun = 0
		if s.openTickRun > 0 {
			if s.openAtLineStart && s.openTickRun >= 3 {
				s.fenceChar = '`'
				s.fenceLen = s.openTickRun
				s.openTickRun = 0
				s.openAtLineStart = false
				s.atLineStart = true
				s.lineIndent = 0
				s.blankLine = true
				s.fenceRun = 0
				s.fenceClose = false
				return
			}
			s.inlineTicks = s.openTickRun
			s.openTickRun = 0
			s.openAtLineStart = false
		}
		if s.pendingFenceLen >= 3 {
			s.fenceChar = '`'
			s.fenceLen = s.pendingFenceLen
			s.pendingFenceLen = 0
			s.inlineTicks = 0
			s.closeTickRun = 0
			s.atLineStart = true
			s.lineIndent = 0
			s.blankLine = true
			s.fenceRun = 0
			s.fenceClose = false
			return
		}
		if s.inlineTicks > 0 {
			if s.closeTickRun == s.inlineTicks {
				s.inlineTicks = 0
				s.closeTickRun = 0
			} else {
				s.closeTickRun = 0
				if s.blankLine {
					s.inlineTicks = 0
				}
			}
		}
		s.atLineStart = true
		s.lineIndent = 0
		s.blankLine = true
		return
	}

	if b != ' ' && b != '\t' {
		s.blankLine = false
	}
	if s.tildeOpenRun > 0 {
		if s.tildeOpenRun < 3 {
			if b == '~' {
				s.tildeOpenRun++
				return
			}
			s.tildeOpenRun = 0
			s.atLineStart = false
		} else {
			if b == '~' && s.atLineStart {
				s.tildeOpenRun++
			} else {
				s.atLineStart = false
			}
			return
		}
	}
	if s.openTickRun > 0 {
		if b == '`' {
			s.openTickRun++
			return
		}
		s.inlineTicks = s.openTickRun
		if s.openAtLineStart && s.openTickRun >= 3 {
			s.pendingFenceLen = s.openTickRun
		}
		s.openTickRun = 0
		s.openAtLineStart = false
		s.atLineStart = false
		return
	}
	if s.inlineTicks > 0 {
		if b == '`' {
			s.pendingFenceLen = 0
			s.closeTickRun++
			return
		}
		if s.closeTickRun > 0 {
			if s.closeTickRun == s.inlineTicks {
				s.inlineTicks = 0
				s.closeTickRun = 0
				s.pendingFenceLen = 0
				s.atLineStart = false
				return
			}
			s.closeTickRun = 0
		}
		s.atLineStart = false
		return
	}
	if s.atLineStart {
		if b == ' ' && s.lineIndent < 3 {
			s.lineIndent++
			return
		}
		if b == '`' {
			s.openTickRun = 1
			s.openAtLineStart = true
			return
		}
		if b == '~' {
			s.tildeOpenRun = 1
			return
		}
		s.atLineStart = false
		return
	}
	if b == '`' {
		s.openTickRun = 1
		s.openAtLineStart = false
	}
}
