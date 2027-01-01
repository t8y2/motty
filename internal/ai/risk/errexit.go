package risk

import "strings"

// EnablesFatalPOSIXOption reports whether src invokes the POSIX builtin "set"
// at top-level command position (outside quotes, comments, heredocs, and
// subshells) to enable errexit (-e / -o errexit) or nounset (-u / -o nounset).
// Both can terminate an interactive shell when triggered (bash exits on -e;
// dash and BusyBox ash exit on both -e and -u).
func EnablesFatalPOSIXOption(src string) bool {
	p := &parser{src: src}
	p.run()
	// Still inspect commands already parsed before a later syntax or lexer error
	// (for example a `case` inside `$(...)` tripping scanClose) so a direct
	// top-level `set -e` / `set -u` is never dropped back into a brace group.
	for _, pl := range p.pipes {
		for _, c := range pl {
			if c.noexec || c.subshell || c.nameIdx >= len(c.words) {
				continue
			}
			args := unwrapSetCommand(c.words[c.nameIdx:])
			if args != nil && setArgsEnableFatal(args) {
				return true
			}
		}
	}
	return false
}

// unwrapSetCommand strips builtin/command/time prefixes and returns the
// arguments passed to "set", or nil if the command does not invoke "set".
func unwrapSetCommand(words []word) []word {
	for len(words) > 0 {
		w := words[0]
		if !w.quoted {
			switch w.text {
			case "builtin":
				words = words[1:]
				if len(words) > 0 && !words[0].quoted && words[0].text == "--" {
					words = words[1:]
				}
				continue
			case "command":
				words = words[1:]
				for len(words) > 0 && !words[0].quoted && strings.HasPrefix(words[0].text, "-") && len(words[0].text) > 1 {
					flag := words[0].text
					if flag == "--" {
						words = words[1:]
						break
					}
					if strings.ContainsAny(flag[1:], "vV") {
						return nil
					}
					words = words[1:]
				}
				continue
			case "time":
				words = words[1:]
				for len(words) > 0 && !words[0].quoted && (words[0].text == "-p" || words[0].text == "--") {
					flag := words[0].text
					words = words[1:]
					if flag == "--" {
						break
					}
				}
				continue
			}
		}
		if w.text == "set" {
			return words[1:]
		}
		return nil
	}
	return nil
}

func isSetFlag(s string) bool {
	return strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+")
}

func setArgsEnableFatal(args []word) bool {
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "--" || w == "-" || !isSetFlag(w) {
			return false
		}
		if strings.HasPrefix(w, "+") {
			for j := 1; j < len(w); j++ {
				if w[j] == 'o' && j+1 == len(w) && i+1 < len(args) && !isSetFlag(args[i+1].text) {
					i++
				}
			}
			continue
		}
		for j := 1; j < len(w); j++ {
			switch w[j] {
			case 'e', 'u':
				return true
			case 'o':
				// Only a trailing -o consumes the next word as an option name;
				// attached characters such as "-oe" or "-ou" are short flags
				// in bash and dash.
				if j+1 == len(w) && i+1 < len(args) && !isSetFlag(args[i+1].text) {
					i++
					if args[i].text == "errexit" || args[i].text == "nounset" {
						return true
					}
				}
			}
		}
	}
	return false
}
