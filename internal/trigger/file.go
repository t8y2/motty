package trigger

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// FileRule is iTerm2's .it2triggers exchange format. Motty-specific options
// use additional keys so iTerm2 can still read the supported actions.
type FileRule struct {
	Regex     string   `json:"regex"`
	Action    string   `json:"action"`
	Parameter string   `json:"parameter"`
	Partial   bool     `json:"partial"`
	Disabled  bool     `json:"disabled"`
	Name      string   `json:"name,omitempty"`
	MatchType int      `json:"matchType,omitempty"`
	Job       string   `json:"job,omitempty"`
	Once      bool     `json:"motty_once,omitempty"`
	DelayMS   int      `json:"motty_delay_ms,omitempty"`
	Scope     []string `json:"motty_scope,omitempty"`
	Text      *string  `json:"motty_text,omitempty"`
	Enter     bool     `json:"motty_enter,omitempty"`
}

type Imported struct {
	Rule *Rule
	Text string
}

// An exchange file cannot authorize running commands, typing into a shell
// or injecting terminal output, even if it came from another Motty profile.
func (a Action) RequiresImportReview() bool {
	return a == RunCommand || a == SendText || a == InjectData
}

// ParseFile accepts either an array or one trigger dictionary, as iTerm2 does.
// Unsupported actions, event/job filters, and non-RE2 patterns are counted and
// skipped, rather than silently broadening what an imported trigger matches.
func ParseFile(data []byte) (rules []Imported, skipped int, err error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if !json.Valid(data) {
		return nil, 0, errors.New("triggers contain invalid JSON")
	}
	var entries []json.RawMessage
	if len(data) > 0 && data[0] == '{' {
		entries = []json.RawMessage{data}
	} else if err := json.Unmarshal(data, &entries); err != nil {
		return nil, 0, err
	}
	if entries == nil {
		return nil, 0, errors.New("triggers must be a JSON object or array")
	}
	for _, raw := range entries {
		var entry FileRule
		if err := json.Unmarshal(raw, &entry); err != nil || ActionFromITerm(entry.Action) == "" || entry.MatchType != 0 || entry.Job != "" {
			skipped++
			continue
		}
		text, enter := entry.Parameter, false
		action := ActionFromITerm(entry.Action)
		if entry.Text != nil {
			text, enter = *entry.Text, entry.Enter
		}
		if ValidateParameter(action, text) != nil {
			skipped++
			continue
		}
		name := entry.Name
		if strings.TrimSpace(name) == "" {
			name = entry.Regex
		}
		enabled := !entry.Disabled && !action.RequiresImportReview()
		rule := &Rule{Name: name, Pattern: entry.Regex, Action: action, Enabled: enabled, Instant: entry.Partial, Once: entry.Once, DelayMS: entry.DelayMS, Scope: entry.Scope, Enter: enter && action == SendText}
		if err := rule.Compile(); err != nil {
			skipped++
			continue
		}
		rules = append(rules, Imported{Rule: rule, Text: text})
	}
	return rules, skipped, nil
}

// ExportRule preserves what Send Text sends, including the optional appended
// Return, in a parameter iTerm2 understands without Motty-specific flags.
func ExportRule(rule *Rule, text string) FileRule {
	parameter := text
	var original *string
	if rule.Kind().NeedsParameter() {
		original = &text
	}
	if rule.Kind() == SendText {
		parameter = exchangeParameter(text, rule.Enter)
	}
	if rule.Kind() == HighlightText || rule.Kind() == HighlightLine {
		if colors, err := ParseColors(rule.Kind(), text); err == nil {
			parameter = colors.ITermParameter()
		}
	}
	return FileRule{Regex: rule.Pattern, Action: rule.Kind().ITermClass(), Parameter: parameter, Partial: rule.Instant,
		Disabled: !rule.Enabled, Name: rule.Name, Once: rule.Once, DelayMS: rule.DelayMS, Scope: rule.Scope, Text: original, Enter: rule.Enter && rule.Kind() == SendText}
}

// Encode literal line breaks as Return for iTerm2 while retaining capture and
// control escapes. Motty's extra fields preserve the original editor text.
func exchangeParameter(text string, enter bool) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '\r', '\n':
			if c == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			out.WriteString(`\r`)
		case '\\':
			if i+1 == len(text) {
				out.WriteString(`\\`)
				continue
			}
			i++
			switch text[i] {
			case '\r':
				out.WriteString(`\\\r`)
			case '\n':
				out.WriteString(`\\\n`)
			default:
				out.WriteByte('\\')
				out.WriteByte(text[i])
			}
		default:
			out.WriteByte(c)
		}
	}
	if enter {
		out.WriteString(`\r`)
	}
	return out.String()
}
