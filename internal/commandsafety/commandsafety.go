// Package commandsafety recognizes destructive POSIX shell syntax before a
// terminal sends the submitted input. It never invokes a shell.
package commandsafety

import (
	"motty/internal/ai/risk"
	"strings"
)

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

const maxReviewInput = 8192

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
	if len(command) > maxReviewInput || hasControlInput(command) {
		return Review{Findings: []Finding{{Level: High, Rule: "unreviewable"}}}
	}
	if command == "" {
		return r
	}
	raw := strings.TrimSpace(command)
	complete := risk.WalkCommands(command, func(name string, args []string) {
		if strings.HasPrefix(name, "mkfs.") {
			name = "mkfs"
		}
		switch name {
		case "rm":
			options := true
			for _, a := range args {
				if options && a == "--" {
					options = false
					continue
				}
				if !options || !strings.HasPrefix(a, "-") || a == "-" {
					detail := "删除目标：" + a
					if a == "/" || a == "~" {
						detail = "可能删除根系统或整个用户目录：" + a
					}
					if strings.ContainsAny(a, "*?[") {
						detail = "可能通过通配符批量删除：" + a
					}
					add(&r, "rm", raw, detail, strings.HasPrefix(a, "/") && strings.Trim(a, "/*") == "" || strings.TrimRight(a, "/") == "~")
				}
			}
		case "dd":
			for _, a := range args {
				if strings.HasPrefix(a, "of=/dev/") && a != "of=/dev/null" {
					add(&r, "dd", raw, "直接写入设备可能覆写磁盘数据："+a, true)
				}
			}
		case "mkfs", "mke2fs", "mkdosfs", "mkntfs", "mkswap", "fdisk", "sfdisk", "wipefs", "blkdiscard", "shred":
			add(&r, "device", raw, "可能格式化、分区或擦除磁盘数据", true)
		case "truncate":
			if truncZero(args) {
				add(&r, "truncate", raw, "可能截断或清空文件原有内容", false)
			}
		case "git":
			sub, flags := gitSubcommand(args)
			for _, a := range flags {
				if a == "--" {
					break
				}
				if sub == "reset" && a == "--hard" {
					add(&r, "git-reset", raw, "硬重置可能丢弃已提交与未提交的工作", false)
				}
				if sub == "clean" && (a == "--force" || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.Contains(a, "f")) {
					add(&r, "git-clean", raw, "强制清理可能删除未跟踪的文件", false)
				}
			}
		}
	})
	if !complete {
		add(&r, "unreviewable", raw, "无法完整分析此命令，请核对完整内容", false)
	}
	return r
}

func gitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			return a, args[i+1:]
		}
		switch a {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env":
			i++
		}
	}
	return "", nil
}

func hasControlInput(command string) bool {
	return strings.ContainsFunc(command, func(r rune) bool {
		return r < ' ' && r != '\t' && r != '\r' && r != '\n' || r == '\x7f'
	})
}

func add(r *Review, rule, raw, detail string, fatal bool) {
	if len(r.Findings) > 64 {
		return
	}
	for j := range r.Findings {
		if r.Findings[j].Rule == rule && r.Findings[j].Command == raw {
			if fatal && r.Findings[j].Required == "" {
				r.Findings[j].Required = "确认危险命令"
			}
			return
		}
	}
	f := Finding{Level: High, Rule: rule, Command: raw}
	if fatal {
		f.Required = "确认危险命令"
	}
	r.Findings = append(r.Findings, f)
}
func truncZero(args []string) bool {
	for i, a := range args {
		if (a == "-s" || a == "--size") && i+1 < len(args) {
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
