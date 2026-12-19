package localshell

import (
	"errors"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"
)

// MaxEnvLength is the longest environment block the settings accept, in
// characters.
const MaxEnvLength = 4000

// ErrEnv reports an environment block that is not a list of unique NAME=value
// pairs.
var ErrEnv = errors.New("localshell: invalid environment")

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ParseEnv reads the environment variables a user entered for a local shell:
// one NAME=value per line, with surrounding blank lines ignored. The value is
// kept literally, including spaces and further equals signs; an empty value is
// allowed. A line without an equals sign, an invalid or repeated name, a
// control character or a block over MaxEnvLength is an error rather than a
// guess. Names are compared without case on Windows, where the environment is
// case-insensitive.
func ParseEnv(block string) ([]string, error) {
	if utf8.RuneCountInString(block) > MaxEnvLength {
		return nil, ErrEnv
	}
	var entries []string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(strings.ReplaceAll(block, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found || !envNamePattern.MatchString(name) || strings.ContainsAny(value, "\r") ||
			strings.IndexFunc(value, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }) >= 0 {
			return nil, ErrEnv
		}
		key := name
		if runtime.GOOS == "windows" {
			key = strings.ToLower(name)
		}
		if seen[key] {
			return nil, ErrEnv
		}
		seen[key] = true
		entries = append(entries, line)
	}
	return entries, nil
}
