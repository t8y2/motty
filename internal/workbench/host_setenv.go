package workbench

import (
	"regexp"
	"strings"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type invalidHostSetEnvError string

func (err invalidHostSetEnvError) Error() string { return string(err) }

// parseHostSetEnv preserves each value literally, including whitespace and
// further equals signs. A malformed line invalidates the whole field.
func parseHostSetEnv(raw string) (map[string]string, bool) {
	var vars map[string]string
	for line := range strings.SplitSeq(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		name, value, found := strings.Cut(line, "=")
		if !found || !envName.MatchString(name) || strings.ContainsAny(value, "\r\x00") {
			return nil, false
		}
		if _, duplicate := vars[name]; duplicate {
			return nil, false
		}
		if vars == nil {
			vars = make(map[string]string)
		}
		vars[name] = value
	}
	return vars, true
}
