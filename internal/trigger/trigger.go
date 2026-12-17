// Package trigger matches terminal output and schedules actions for
// that terminal. The caller supplies decoded, rendered logical lines, so ANSI
// controls, network packet boundaries and visual soft wraps are not patterns.
package trigger

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	MaxRules   = 32
	MaxPattern = 4096
	MaxText    = 4096
	MaxLine    = 16 * 1024
	MaxDelay   = 60 * time.Second
	MaxPending = 64
)

// Rule is an output trigger. Its text is supplied separately by the caller.
type Rule struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Pattern string   `json:"pattern"`
	Action  Action   `json:"action,omitempty"`
	Order   int      `json:"order,omitempty"`
	Enabled bool     `json:"enabled,omitempty"`
	Instant bool     `json:"instant,omitempty"`
	Enter   bool     `json:"enter,omitempty"`
	Once    bool     `json:"once,omitempty"`
	DelayMS int      `json:"delay_ms,omitempty"`
	Scope   []string `json:"scope,omitempty"`
	re      *regexp.Regexp
}

func (r *Rule) Compile() error {
	r.re = nil
	if !r.Kind().Valid() {
		return errors.New("trigger: unsupported action")
	}
	if r.DelayMS < 0 || r.DelayMS > int(MaxDelay/time.Millisecond) {
		return errors.New("trigger: delay must be between 0 and 60000 milliseconds")
	}
	if strings.TrimSpace(r.Pattern) == "" || len(r.Pattern) > MaxPattern {
		return errors.New("trigger: enter a regular expression up to 4096 bytes")
	}
	re, err := regexp.Compile(r.Pattern)
	if err == nil {
		r.re = re
	}
	return err
}

// SameConfig compares execution settings without depending on compiled regexp
// pointers or list positions. Shared-settings reloads can retain a live shell's once-only state
// and delayed matches when a rule did not change.
func (r *Rule) SameConfig(other *Rule) bool {
	return other != nil && r.ID == other.ID && r.Name == other.Name && r.Pattern == other.Pattern &&
		r.Enabled == other.Enabled && r.Instant == other.Instant && r.Enter == other.Enter &&
		r.Once == other.Once && r.Kind() == other.Kind() && r.DelayMS == other.DelayMS && slices.Equal(r.Scope, other.Scope)
}

func (r *Rule) AppliesTo(label, group string) bool {
	if len(r.Scope) == 0 {
		return true
	}
	for _, scope := range r.Scope {
		if scope != "" && (strings.EqualFold(scope, label) || strings.EqualFold(scope, group)) {
			return true
		}
	}
	return false
}

// Match retains captures until the optional send delay expires.
type Match struct {
	Rule     *Rule
	Logical  uint64
	Line     string
	Captures []int
	Due      time.Duration
}

type seen struct {
	rule  *Rule
	line  uint64
	fired bool
}

// Watcher belongs to one live shell. Its zero value is ready to use. Replacing
// it on reconnect prevents matches and delayed sends leaking between shells.
type Watcher struct {
	seen    map[string]seen
	pending []Match
}

// Observe checks a logical line once per rule. Instant rules also examine
// unfinished lines, such as prompts without a newline. An instant rule fires
// once per logical line. Completed-line rules fire for each regex match.
func (w *Watcher) Observe(line string, id uint64, complete bool, now time.Duration, rules []*Rule, usable func(*Rule) bool) {
	if id == 0 || len(line) > MaxLine {
		return
	}
	if w.seen == nil {
		w.seen = make(map[string]seen)
	}
	// Rules can be removed while this shell stays open. Keep state bounded.
	for key := range w.seen {
		found := false
		for _, rule := range rules {
			if rule.ID == key {
				found = true
				break
			}
		}
		if !found {
			delete(w.seen, key)
		}
	}
	for _, rule := range rules {
		if !rule.Enabled || rule.re == nil || !usable(rule) {
			continue
		}
		if !complete && !rule.Instant && rule.Kind() != StopProcessing {
			continue
		}
		previous := w.seen[rule.ID]
		// Stop is an evaluation gate. It applies on every evaluation, including
		// repeated partial output, and never waits behind a sending delay.
		if rule.Kind() == StopProcessing {
			if rule.re.MatchString(line) {
				break
			}
			continue
		}
		if previous.rule == rule && (previous.line == id || rule.Once && previous.fired) {
			continue
		}
		limit := MaxPending - len(w.pending)
		if limit == 0 {
			continue
		}
		if rule.Instant || rule.Once {
			limit = 1
		}
		matches := rule.re.FindAllStringSubmatchIndex(line, limit)
		for _, captures := range matches {
			w.pending = append(w.pending, Match{Rule: rule, Logical: id, Line: line, Captures: captures, Due: now + time.Duration(rule.DelayMS)*time.Millisecond})
		}
		if len(matches) > 0 {
			w.seen[rule.ID] = seen{rule: rule, line: id, fired: true}
		}
	}
}

// Drain releases ready matches in output/rule order. The receiver must check
// that each rule is still enabled and belongs to the current configuration.
func (w *Watcher) Drain(now time.Duration, send func(Match)) {
	pending := w.pending
	w.pending = nil
	for _, match := range pending {
		if match.Due <= now {
			send(match)
		} else {
			w.pending = append(w.pending, match)
		}
	}
}

func (w *Watcher) Wait(now time.Duration) (time.Duration, bool) {
	if len(w.pending) == 0 {
		return 0, false
	}
	due := w.pending[0].Due
	for _, match := range w.pending[1:] {
		due = min(due, match.Due)
	}
	return max(0, due-now), true
}

// ClearPending discards delayed sends, for example when the shell disconnects
// or the application locks. Matches are never replayed after unlocking.
func (w *Watcher) ClearPending() { clear(w.pending); w.pending = nil }

// Expand implements iTerm2's Send Text escapes. \0 through \9 insert regex
// captures. \n sends LF, \r sends CR, \t sends Tab, \e sends Escape and \\
// sends a literal backslash. Actual line breaks also send Return. Captured
// text is literal and is never interpreted again as escapes.
func (m Match) Expand(text string) ([]byte, error) {
	if len(text) > MaxText {
		return nil, errors.New("trigger: text too long")
	}
	var out []byte
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch c {
		case '\r', '\n':
			if m.Rule.Kind() != SendText {
				out = append(out, c)
				continue
			}
			if c == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			out = append(out, '\r')
		case '\\':
			if i+1 == len(text) {
				out = append(out, c)
				break
			}
			i++
			escape := text[i]
			switch {
			case escape >= '0' && escape <= '9':
				n := int(escape-'0') * 2
				if n+1 < len(m.Captures) && m.Captures[n] >= 0 {
					out = append(out, m.Line[m.Captures[n]:m.Captures[n+1]]...)
				}
			case escape == 'n':
				out = append(out, '\n')
			case escape == 'r':
				out = append(out, '\r')
			case escape == 'a':
				out = append(out, 7)
			case escape == 'b':
				out = append(out, 8)
			case escape == 't':
				out = append(out, '\t')
			case escape == 'e':
				out = append(out, 0x1b)
			case escape == '\\':
				out = append(out, '\\')
			case escape == 'x' && i+2 < len(text):
				if high, low := hexDigit(text[i+1]), hexDigit(text[i+2]); high >= 0 && low >= 0 {
					out = append(out, byte(high*16+low))
					i += 2
				} else {
					out = append(out, '\\', escape)
				}
			default:
				out = append(out, '\\', escape)
			}
		default:
			out = append(out, c)
		}
		if len(out) > MaxLine {
			return nil, errors.New("trigger: expanded text too long")
		}
	}
	if m.Rule.Enter && m.Rule.Kind() == SendText {
		out = append(out, '\r')
	}
	return out, nil
}

func hexDigit(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	}
	return -1
}
