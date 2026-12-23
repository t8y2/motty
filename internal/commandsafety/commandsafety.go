// Package commandsafety recognizes destructive POSIX shell syntax before a
// terminal sends the submitted input. It never invokes a shell.
package commandsafety

import "strings"

const (
	High uint8 = 1
	Warn uint8 = 2
)

type Finding struct {
	Level    uint8
	Rule     string
	Command  string
	Detail   string
	Required string
}
type Review struct {
	Findings []Finding
	Prefix   string
}

func (r Review) Submits() bool { return len(r.Findings) > 0 }

// Classify handles shell words, quotes, certain command prefixes, sequences,
// pipelines, comments and nested sh -c / bash -c bodies. Substitutions,
// functions, aliases, unknown encodings and other programs are outside this
// syntactic check. The prompt buffer and the raw event bytes are not changed.
func Classify(command string, mode uint8) Review {
	r := Review{Findings: make([]Finding, 0, 2)}
	if command == "" {
		return r
	}
	if mode != 2 {
		r.Prefix = command
		command = strings.TrimSpace(command)
	}
	if command == "" || len(command) > 16384 || strings.ContainsAny(command, "\x00\x1b\x03\x04") {
		return r
	}
	words, ok := shellWords(command)
	if !ok {
		return r
	}
	scanWords(words, &r, strings.TrimSpace(command), 0)
	return r
}

func scanWords(words []string, r *Review, raw string, depth int) {
	if depth > 4 {
		return
	}
	for len(words) > 0 {
		words = unwrap(words)
		if len(words) == 0 {
			break
		}
		end := 1
		for end < len(words) && !isSeparator(words[end]) {
			end++
		}
		args := append([]string(nil), words[1:end]...)
		rest := words[end:]
		if len(rest) > 0 && isSeparator(rest[0]) {
			rest = rest[1:]
		}
		name := words[0]
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
		switch name {
		case "rm":
			found := false
			for _, a := range args {
				if !strings.HasPrefix(a, "-") && a != "--" {
					found = true
					detail := "删除目标：" + a
					if a == "/" || a == "~" {
						detail = "可能删除根系统或整个用户目录：" + a
					}
					if strings.ContainsAny(a, "*?[") {
						detail = "可能通过通配符批量删除：" + a
					}
					add(r, "rm", raw, detail, strings.TrimRight(a, "/*") == "/" || a == "~")
				}
			}
			helpOnly := false
			for _, a := range args {
				if a == "--help" {
					helpOnly = true
				}
			}
			if !found && len(args) > 0 && !helpOnly {
				add(r, "rm", raw, "删除命令（目标由变量或扩展提供）", false)
			}
		case "dd":
			for _, a := range args {
				if strings.HasPrefix(a, "of=/dev/") {
					add(r, "dd", raw, "直接写入设备可能覆写磁盘数据："+a, true)
				}
			}
		case "mkfs", "fdisk", "sfdisk", "wipefs", "blkdiscard", "shred":
			add(r, "device", raw, "可能格式化、分区或擦除磁盘数据", true)
		case "truncate":
			if truncZero(args) {
				add(r, "truncate", raw, "可能截断或清空文件原有内容", false)
			}
		case "git":
			for _, a := range args {
				switch a {
				case "--hard":
					add(r, "git-reset", raw, "硬重置可能丢弃已提交与未提交的工作", false)
				case "-f", "--force":
					add(r, "git-clean", raw, "强制清理可能删除未跟踪的文件", false)
				}
				if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "f") {
					add(r, "git-clean", raw, "强制清理可能删除未跟踪的文件", false)
				}
			}
		case "sh", "bash", "dash", "zsh", "ksh":
			for i, a := range args {
				if a == "-c" && i+1 < len(args) {
					if sub, ok := shellWords(args[i+1]); ok {
						scanWords(sub, r, raw, depth+1)
					}
				}
			}
		case "su", "runuser":
			add(r, "nested-shell", raw, "切换到其他 Shell；其中的命令需单独检查", false)
		}
		words = rest
	}
}

func isSeparator(s string) bool {
	return s == ";" || s == "|" || s == "||" || s == "&" || s == "&&" || s == "\x00pipe"
}
func add(r *Review, rule, raw, detail string, fatal bool) {
	if len(r.Findings) > 64 {
		return
	}
	for j := range r.Findings {
		if r.Findings[j].Rule == rule && r.Findings[j].Command == raw {
			return
		}
	}
	f := Finding{Level: High, Rule: rule, Command: raw, Detail: detail}
	if fatal {
		f.Required = "确认危险命令"
	}
	r.Findings = append(r.Findings, f)
}
func truncZero(args []string) bool {
	for i, a := range args {
		if a == "-s" && i+1 < len(args) {
			if args[i+1] == "0" || strings.HasPrefix(args[i+1], "-") {
				return true
			}
		}
		if strings.HasPrefix(a, "-s0") || strings.HasPrefix(a, "--size=0") {
			return true
		}
	}
	return false
}
func unwrap(words []string) []string {
	for len(words) > 0 {
		if strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "-") {
			words = words[1:]
			continue
		}
		name, args, ok := words[0], words[1:], true
		switch name {
		case "sudo", "doas":
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				if args[0] == "--" {
					args = args[1:]
					break
				}
				if strings.HasPrefix(args[0], "--") {
					return nil
				}
				flag := strings.TrimLeft(args[0], "-")
				if flag == "" {
					args = args[1:]
					continue
				}
				if strings.ContainsRune("ugChpDRTU", rune(flag[0])) {
					if len(flag) > 1 {
						args = args[1:]
						continue
					}
					if len(args) < 2 {
						return nil
					}
					args = args[2:]
					continue
				}
				if len(flag) > 1 && !strings.HasPrefix(flag, "-") {
					return nil
				}
				args = args[1:]
			}
		case "env":
			for len(args) > 0 && (strings.HasPrefix(args[0], "-") || strings.Contains(args[0], "=")) {
				if args[0] == "--" {
					args = args[1:]
					break
				}
				if args[0] == "-u" || args[0] == "-C" {
					if len(args) < 2 {
						return nil
					}
					args = args[2:]
					continue
				}
				if strings.HasPrefix(args[0], "-") && len(args[0]) > 1 && !strings.Contains(args[0], "=") {
					args = args[1:]
					continue
				}
				if strings.Contains(args[0], "=") {
					args = args[1:]
					continue
				}
			}
		case "nohup":
			args = args[1:]
			if len(args) > 0 && args[0] == "--" {
				args = args[1:]
			}
		case "timeout":
			if len(args) < 1 {
				return nil
			}
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				if args[0] == "--" {
					args = args[1:]
					break
				}
				if len(args) < 2 {
					return nil
				}
				args = args[2:]
			}
			if len(args) < 1 {
				return nil
			}
			args = args[1:]
		case "nice":
			args = args[1:]
			if len(args) > 0 && args[0] == "-n" {
				if len(args) < 2 {
					return nil
				}
				args = args[2:]
			}
		default:
			return words
		}
		_ = ok
		words = args
	}
	return nil
}
func shellWords(s string) ([]string, bool) {
	var out []string
	var b strings.Builder
	word := false
	quote := byte(0)
	comment := false
	esc := false
	flush := func() {
		if word {
			out = append(out, b.String())
			b.Reset()
			word = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if comment {
			if c == '\n' {
				comment = false
				out = append(out, ";")
			}
			continue
		}
		if esc {
			b.WriteByte(c)
			esc = false
			word = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			if c == '\\' && quote != '\'' {
				esc = true
				continue
			}
			b.WriteByte(c)
			word = true
			continue
		}
		if c == '\\' {
			esc = true
			word = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			word = true
			continue
		}
		if c == '#' && !word {
			comment = true
			continue
		}
		if c == ';' || c == '\n' || c == '\r' {
			flush()
			out = append(out, ";")
			continue
		}
		if c == ' ' || c == '\t' {
			flush()
			continue
		}
		if c == '|' || c == '&' {
			flush()
			if i+1 < len(s) && s[i+1] == c {
				out = append(out, string([]byte{c, c}))
				i++
			} else {
				out = append(out, string(c))
			}
			continue
		}
		b.WriteByte(c)
		word = true
	}
	if quote != 0 || esc {
		return nil, false
	}
	flush()
	return out, true
}
