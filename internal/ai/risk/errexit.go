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
	if p.err != "" {
		return false
	}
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

func setArgsEnableFatal(args []word) bool {
	for i := 0; i < len(args); i++ {
		w := args[i].text
		if w == "--" || w == "-" || (!strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "+")) {
			return false
		}
		if strings.HasPrefix(w, "+") {
			for j := 1; j < len(w); j++ {
				if w[j] == 'o' {
					if j+1 == len(w) {
						i++
					}
					break
				}
			}
			continue
		}
		for j := 1; j < len(w); j++ {
			switch w[j] {
			case 'e', 'u':
				return true
			case 'o':
				opt := w[j+1:]
				if opt == "" && i+1 < len(args) {
					i++
					opt = args[i].text
				}
				if opt == "errexit" || opt == "nounset" {
					return true
				}
				j = len(w)
			}
		}
	}
	return false
}
