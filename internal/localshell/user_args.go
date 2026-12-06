package localshell

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// MaxUserArgsLength is the longest argument line the settings accept, in
// characters: the same bound as the line a shell types after it starts.
const MaxUserArgsLength = 1000

// ErrUserArgs reports an argument line that cannot be split into arguments.
var ErrUserArgs = errors.New("localshell: invalid launch arguments")

// ParseUserArgs splits the line a user typed as a shell's launch arguments, the
// way a command line is read: spaces and tabs separate arguments, and a pair of
// single or double quotes keeps what is inside as part of one argument. A
// backslash is an ordinary character, so a Windows path needs no doubling.
// The result is argv for the program itself, never text a shell interprets.
// An empty line has no arguments; an unclosed quote or a control character is
// an error rather than a guess.
func ParseUserArgs(line string) ([]string, error) {
	if utf8.RuneCountInString(line) > MaxUserArgsLength || strings.ContainsFunc(line, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) {
		return nil, ErrUserArgs
	}
	var (
		args    []string
		current strings.Builder
		quote   rune
		started bool // an empty pair of quotes is an argument too
	)
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, started = r, true
		case r == ' ' || r == '\t':
			if started {
				args = append(args, current.String())
				current.Reset()
				started = false
			}
		default:
			current.WriteRune(r)
			started = true
		}
	}
	if quote != 0 {
		return nil, ErrUserArgs
	}
	if started {
		args = append(args, current.String())
	}
	return args, nil
}

// powerShellSwitchValues are the PowerShell switches that take the next
// argument as their value.
var powerShellSwitchValues = map[string]bool{
	"executionpolicy": true, "ep": true, "workingdirectory": true, "wd": true,
	"version": true, "v": true, "configurationname": true, "config": true,
	"configurationfile": true, "inputformat": true, "if": true,
	"outputformat": true, "of": true, "windowstyle": true, "w": true,
	"settingsfile": true, "custompipename": true, "psconsolefile": true,
}

// powerShellRunnerSwitches are the switches that give PowerShell something to
// run instead of an interactive session. PowerShell takes any unambiguous start
// of a switch's name, so a prefix counts.
var powerShellRunnerSwitches = []string{"command", "commandwithargs", "file", "encodedcommand", "encodedarguments"}

// powerShellStaysInteractive reports whether PowerShell started with args
// would still open an interactive session: every argument is a switch (or its
// value) that only shapes the session. A command, a script file, standard input
// or a bare word makes it run that instead, and Motty's own prompt integration,
// which is itself a command, must then stay out of the way.
func powerShellStaysInteractive(args []string) bool {
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "" || arg[0] != '-' && arg[0] != '/' {
			return false // a bare word is a command
		}
		name := strings.ToLower(strings.TrimLeft(arg, "-/"))
		if name == "" {
			return false // "-" reads commands from standard input
		}
		if powerShellSwitchValues[name] {
			index++ // its value is not a command
			continue
		}
		for _, runner := range powerShellRunnerSwitches {
			if strings.HasPrefix(runner, name) {
				return false
			}
		}
	}
	return true
}
