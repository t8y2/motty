//go:build !windows

package localshell

import (
	"strings"

	"motty/internal/buildinfo"
)

// terminalTerm is the terminal type local shells are told they run in.
const terminalTerm = "xterm-256color"

// shellLocale is the locale a local shell starts in when the environment it
// inherits names none. It changes the character type only: messages, collation
// and number and date formatting stay those of the C locale, which is what the
// shell would otherwise get.
const shellLocale = "C.UTF-8"

// withUTF8Locale returns the environment a local shell starts in. A program
// opened from Finder or a desktop launcher is given no locale at all, so the C
// locale reaches the shell, and the tools it runs cannot tell a non-ASCII name
// from control characters: macOS ls prints "?" for every Chinese character of a
// file name. A shell whose environment names a locale is left alone: the user
// chose it, and a non-UTF-8 session can still be switched to UTF-8 explicitly.
func withUTF8Locale(environment []string) []string {
	named := false
	result := make([]string, 0, len(environment)+1)
	for _, entry := range environment {
		name, value, _ := strings.Cut(entry, "=")
		if name == "LC_ALL" || name == "LC_CTYPE" || name == "LANG" {
			if value == "" {
				continue // an empty setting selects the C locale: treat it as absent
			}
			named = true
		}
		result = append(result, entry)
	}
	if named {
		return result
	}
	return append(result, "LANG="+shellLocale)
}

// terminalEnvironment is the environment a local shell starts in. TERM,
// COLORTERM and TERM_PROGRAM describe the terminal the shell runs on, so the
// values inherited from whatever started this program are dropped: a shell
// opened from another terminal would otherwise report that terminal's identity,
// and a duplicate TERM_PROGRAM would keep the inherited one. ARGV0 is dropped
// too: the AppImage type 2 runtime exports it with the bundle's launch path,
// and zsh uses an exported ARGV0 as argv[0] for every external command it runs,
// breaking multicall binaries such as bunx. extra is applied last, so the
// caller can override any of it.
func terminalEnvironment(inherited, extra []string) []string {
	environment := make([]string, 0, len(inherited)+len(extra)+5)
	for _, entry := range inherited {
		if name, _, _ := strings.Cut(entry, "="); terminalVariable(name) || name == "ARGV0" {
			continue
		}
		environment = append(environment, entry)
	}
	environment = append(environment,
		"TERM="+terminalTerm,
		"COLORTERM=truecolor",
		"TERM_PROGRAM="+buildinfo.TerminalProgram,
		"TERM_PROGRAM_VERSION="+buildinfo.Version,
		"FORCE_HYPERLINK=1",
	)
	return append(environment, extra...)
}

// terminalVariable reports whether name describes the terminal itself rather
// than the program's surroundings.
func terminalVariable(name string) bool {
	switch name {
	case "TERM", "COLORTERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "FORCE_HYPERLINK":
		return true
	}
	return false
}
