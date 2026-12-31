package gate

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

const (
	maxBlocklistBytes = 16 * 1024
	maxBlocklistRules = 64
)

var (
	ErrCommandBlocked          = errors.New("command blocked by the MCP command blocklist")
	ErrInvalidCommandBlocklist = errors.New("the MCP command blocklist is invalid; fix it in Motty settings before running commands")
	ErrRawTerminalInputBlocked = errors.New("raw terminal input is disabled while the MCP command blocklist is active")
)

// CommandBlocklist is an immutable set of operator-provided Go regular
// expressions. The zero value allows commands and raw input.
type CommandBlocklist struct {
	source  string
	rules   []*regexp.Regexp
	invalid bool
}

// ParseCommandBlocklist compiles one expression per nonblank line. On error
// the returned policy refuses commands and raw input until it can be repaired.
func ParseCommandBlocklist(source string) (CommandBlocklist, error) {
	policy := CommandBlocklist{source: source}
	if len(source) > maxBlocklistBytes {
		policy.invalid = true
		return policy, fmt.Errorf("rules exceed %d bytes", maxBlocklistBytes)
	}
	line := 0
	for pattern := range strings.SplitSeq(source, "\n") {
		line++
		pattern = strings.TrimSuffix(pattern, "\r")
		if strings.TrimSpace(pattern) == "" {
			continue
		}
		if len(policy.rules) == maxBlocklistRules {
			policy.invalid = true
			return policy, fmt.Errorf("at most %d rules are allowed", maxBlocklistRules)
		}
		rule, err := regexp.Compile(pattern)
		if err != nil {
			policy.invalid = true
			return policy, fmt.Errorf("line %d: %w", line, err)
		}
		policy.rules = append(policy.rules, rule)
	}
	return policy, nil
}

func (p CommandBlocklist) Source() string { return p.source }

func (p CommandBlocklist) Enabled() bool { return p.invalid || len(p.rules) != 0 }

// Check matches the submitted command. For the dedicated sudo tool, also
// match a sudo prefix because the tool applies it on the caller's behalf.
func (p CommandBlocklist) Check(tool, command string) error {
	if p.invalid {
		return ErrInvalidCommandBlocklist
	}
	if len(p.rules) == 0 {
		return nil
	}
	var sudo string
	if tool == tools.NameTerminalSudoExec {
		sudo = "sudo " + command
	}
	for _, rule := range p.rules {
		if rule.MatchString(command) || sudo != "" && rule.MatchString(sudo) {
			return ErrCommandBlocked
		}
	}
	return nil
}

func (g Gate) askCommand(ctx context.Context, tool, session, command, summary string, assessment risk.Assessment, otherSessions ...string) *Result {
	check := func() *Result {
		if g.CommandBlocklist != nil {
			if err := g.CommandBlocklist().Check(tool, command); err != nil {
				return &Result{Text: err.Error(), IsError: true, Denied: true}
			}
		}
		return nil
	}
	if denied := check(); denied != nil {
		return denied
	}
	if denied := g.ask(ctx, tool, tools.Exec, session, summary, assessment, otherSessions...); denied != nil {
		return denied
	}
	// A new rule may have been saved while the user was answering an approval.
	return check()
}
