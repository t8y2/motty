package commandsafety

import (
	"fmt"
	"regexp"
	"strings"
)

// BuiltinIDs returns stable IDs in settings display order.
func BuiltinIDs() []string {
	return []string{"rm", "dd", "device", "truncate", "git-reset", "git-clean"}
}

// Rule stores an override (Builtin set) or an independent custom rule.
// An empty Pattern on a builtin retains its original classifier.
type Rule struct {
	Builtin  string `json:"builtin,omitempty"`
	Name     string `json:"name,omitempty"`
	Pattern  string `json:"pattern,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

func (r Rule) Validate() error {
	if r.Builtin == "" && strings.TrimSpace(r.Name) == "" {
		return fmt.Errorf("rule name is required")
	}
	if len(r.Pattern) > 4096 {
		return fmt.Errorf("regular expression exceeds 4096 bytes")
	}
	if r.Pattern == "" && r.Builtin != "" {
		return nil
	}
	if strings.TrimSpace(r.Pattern) == "" {
		return fmt.Errorf("regular expression is required")
	}
	_, err := regexp.Compile(r.Pattern)
	return err
}

type compiledRule struct {
	Rule
	re *regexp.Regexp
}
type Rules struct {
	overrides map[string]compiledRule
	custom    []compiledRule
}

// CompileRules keeps the original builtins unless a valid override replaces
// them. Invalid custom rules loaded from storage never match.
func CompileRules(records []Rule) Rules {
	result := Rules{overrides: make(map[string]compiledRule)}
	for _, r := range records {
		if r.Validate() != nil {
			continue
		}
		c := compiledRule{Rule: r}
		if r.Pattern != "" {
			c.re, _ = regexp.Compile(r.Pattern)
		}
		if r.Builtin != "" {
			result.overrides[r.Builtin] = c
		} else {
			result.custom = append(result.custom, c)
		}
	}
	return result
}

func (rules Rules) Classify(command string) Review {
	review := Classify(command, 2)
	findings := review.Findings[:0]
	for _, f := range review.Findings {
		r := rules.overrides[f.Rule]
		if !r.Disabled && r.re == nil {
			findings = append(findings, f)
		}
	}
	review.Findings = findings
	if command == "" || len(command) > maxReviewInput || hasControlInput(command) {
		if len(command) != 0 && len(review.Findings) == 0 {
			return Review{Findings: []Finding{{Level: High, Rule: "unreviewable"}}}
		}
		return review
	}
	for _, f := range review.Findings {
		if f.Rule == "unreviewable" {
			return review
		}
	}
	matcher := canonicalRuleCommand(command)
	match := func(id string, r compiledRule, required bool) {
		if r.Disabled || r.re == nil || !r.re.MatchString(matcher) {
			return
		}
		detail := r.Detail
		if detail == "" {
			detail = r.Name
		}
		f := Finding{Level: High, Rule: id, Command: command, Detail: detail}
		if required {
			f.Required = "确认危险命令"
		}
		review.Findings = append(review.Findings, f)
	}
	for _, id := range BuiltinIDs() {
		match(id, rules.overrides[id], id == "rm" || id == "dd" || id == "device")
	}
	for _, r := range rules.custom {
		match("custom", r, false)
	}
	return review
}

func canonicalRuleCommand(command string) string {
	lines := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.Trim(lines[i], " \t")
	}
	return strings.Join(lines, " ")
}
