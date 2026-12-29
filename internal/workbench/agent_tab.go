package workbench

import (
	"path"
	"strings"

	"github.com/vivaui/viva/gfx"
	"motty/internal/workbench/icons"
)

// codingAgent is the coding agent in a local terminal's foreground, or none
// while the shell itself is waiting.
type codingAgent uint8

const (
	agentNone codingAgent = iota
	agentClaude
	agentCodex
	agentGemini
	agentDeepseek
	agentKimi
	agentQwen
	agentZhipu
	agentMinimax
	agentPi
	agentOpenCode
	agentGrok
	agentAntigravity
)

// agentCommands are terminal coding agents, keyed by the executable's basename.
// The logo is the provider mark already used in settings where one exists.
var agentCommands = map[string]codingAgent{
	"claude":      agentClaude,
	"claude-code": agentClaude,
	"codex":       agentCodex,
	"gemini":      agentGemini,
	"deepseek":    agentDeepseek,
	"dsh":         agentDeepseek,
	"kimi":        agentKimi,
	"kimi-code":   agentKimi,
	"qwen":        agentQwen,
	"qwen-code":   agentQwen,
	"zcode":       agentZhipu,
	"mcode":       agentMinimax,
	"pi":          agentPi,
	"opencode":    agentOpenCode,
	"opencode2":   agentOpenCode,
	"grok":        agentGrok,
	"grok-build":  agentGrok,
	"agy":         agentAntigravity,
	"antigravity": agentAntigravity,
}

func agentIcon(agent codingAgent) (gfx.Icon, bool) {
	switch agent {
	case agentClaude:
		return icons.AiClaude, true
	case agentCodex:
		return icons.AiOpenai, true
	case agentGemini:
		return icons.AiGemini, true
	case agentDeepseek:
		return icons.AiDeepseek, true
	case agentKimi:
		return icons.AiKimi, true
	case agentQwen:
		return icons.AiQwen, true
	case agentZhipu:
		return icons.AiZai, true
	case agentMinimax:
		return icons.AiMinimax, true
	case agentPi:
		return icons.AiPi, true
	case agentOpenCode:
		return icons.AiOpencode, true
	case agentGrok:
		return icons.AiGrok, true
	case agentAntigravity:
		return icons.AiAntigravity, true
	default:
		return gfx.Icon{}, false
	}
}

// agentName is what a tab calls the coding agent in front of it. These are the
// products' own names, not translated: the mark beside the name is the
// product's.
func agentName(agent codingAgent) string {
	switch agent {
	case agentClaude:
		return "Claude Code"
	case agentCodex:
		return "Codex"
	case agentGemini:
		return "Gemini"
	case agentDeepseek:
		return "DeepSeek"
	case agentKimi:
		return "Kimi"
	case agentQwen:
		return "Qwen"
	case agentZhipu:
		return "ZCode"
	case agentMinimax:
		return "MiniMax"
	case agentPi:
		return "Pi"
	case agentOpenCode:
		return "OpenCode"
	case agentGrok:
		return "Grok"
	case agentAntigravity:
		return "Antigravity"
	default:
		return ""
	}
}

// launchers are programs that run another program named in their arguments:
// language runtimes, shells and wrappers. A foreground argv that starts with one
// is read further; any other program is judged by its own name alone, so
// "vim pi" or "man claude" is not an agent.
var launchers = map[string]bool{
	"node": true, "nodejs": true, "bun": true, "deno": true, "npx": true, "npx-cli": true, "bunx": true,
	"env": true, "sudo": true, "doas": true, "nohup": true, "caffeinate": true,
	"sh": true, "bash": true, "zsh": true, "dash": true, "fish": true,
	"cmd": true, "powershell": true, "pwsh": true,
}

func isLauncher(arg string) bool {
	base := agentBase(arg)
	return launchers[base] || strings.HasPrefix(base, "python")
}

// agentFromArgs reports the coding agent a foreground argv runs. The program
// itself is checked first. When that is a launcher, the arguments after its
// flags and NAME=value settings are checked in turn, up to the first one that is
// neither an agent nor another launcher. A shell, a bare node runtime, or
// anything unrecognized is agentNone.
func agentFromArgs(args []string) codingAgent {
	for i, arg := range args {
		if i > 0 && isOption(arg) {
			continue
		}
		if agent := agentFromProgram(arg); agent != agentNone {
			return agent
		}
		if i > 0 {
			if agent := agentFromPackagePath(arg); agent != agentNone {
				return agent
			}
		}
		if !isLauncher(arg) {
			return agentNone
		}
	}
	return agentNone
}

// isOption reports whether arg is a flag (-x, --x, /c) or a NAME=value setting,
// as `env` takes: something a launcher reads before the program it runs.
func isOption(arg string) bool {
	if strings.HasPrefix(arg, "-") || len(arg) == 2 && arg[0] == '/' {
		return true
	}
	name, _, found := strings.Cut(arg, "=")
	return found && name != "" && !strings.ContainsAny(name, `/\ `)
}

func agentFromProgram(arg string) codingAgent {
	return agentCommands[agentBase(arg)]
}

// agentBase is the lower-case name of a program path, without the extension
// Windows or a node script adds. Both path separators are understood on every
// platform.
func agentBase(arg string) string {
	arg = strings.Trim(strings.TrimSpace(arg), `"'`)
	arg = strings.ReplaceAll(arg, `\`, "/")
	base := strings.ToLower(path.Base(arg))
	if _, ok := agentCommands[base]; ok {
		return base
	}
	for _, ext := range [...]string{".exe", ".cmd", ".bat", ".ps1", ".js", ".mjs", ".cjs"} {
		if trimmed := strings.TrimSuffix(base, ext); trimmed != base {
			return trimmed
		}
	}
	return base
}

// agentFromPackagePath recognizes a node entrypoint whose own filename (cli.js,
// index.js) says nothing, by the npm package it lives in. Windows npm shims run
// exactly such a file.
func agentFromPackagePath(arg string) codingAgent {
	if strings.HasPrefix(strings.TrimSpace(arg), "-") {
		return agentNone
	}
	value := strings.ToLower(strings.ReplaceAll(arg, `\`, "/"))
	entry := func(pkg string, names ...string) bool {
		if !strings.Contains(value, "/"+pkg+"/") {
			return false
		}
		for _, name := range names {
			if strings.HasSuffix(value, "/"+name) {
				return true
			}
		}
		return false
	}
	switch {
	case entry("@earendil-works/pi-coding-agent", "cli.js", "cli.mjs"):
		return agentPi
	case entry("@qwen-code/qwen-code", "index.js", "index.mjs"):
		return agentQwen
	case entry("@anthropic-ai/claude-code", "cli.js", "cli.mjs"):
		return agentClaude
	case entry("@google/gemini-cli", "index.js", "index.mjs"):
		return agentGemini
	default:
		return agentNone
	}
}

func (state *State) paintTabBadge(canvas *gfx.Canvas, session *Session, bounds gfx.Rect, fill gfx.Color) {
	if session.isLocal() {
		if icon, ok := agentIcon(session.foreground.agent); ok {
			canvas.DrawIcon(icon, insetRect(bounds, 0.08), state.pal.text)
			return
		}
	}
	host := session.host
	if session.dialedProtocol == protocolWSL || session.dialedProtocol == protocolLocal {
		host.Protocol = session.dialedProtocol
		if conn, ok := session.conn.(*localConn); ok {
			host.localShell = conn.shell
		}
	}
	state.paintHostCatalogIcon(canvas, host, bounds, fill)
}
