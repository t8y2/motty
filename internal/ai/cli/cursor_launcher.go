package cli

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// cursorVersionDir matches the version directories the Windows installer
// creates: the legacy YYYY.M.D-commit form and the newer
// YYYY.M.D-HH-MM-SS-commit form that adds a build timestamp.
var cursorVersionDir = regexp.MustCompile(`^(\d{4})\.(\d{1,2})\.(\d{1,2})(?:-(\d{2})-(\d{2})-(\d{2}))?-[a-f0-9]+$`)

// resolveCursorLauncher maps the Windows launcher Cursor ships to the Node
// runtime it would start. cursor-agent.cmd starts Windows PowerShell 5.1, whose
// $args forwarding drops embedded quotes from the arguments it hands to
// node.exe; running the selected version's own node.exe/index.js directly
// avoids cmd.exe and PowerShell without changing which build starts. The saved
// path stays the launcher, so an upgrade is still found on the next run.
func resolveCursorLauncher(launcher string) (command, error) {
	dir := filepath.Dir(launcher)
	if node, entry := cursorRuntime(dir); node != "" {
		return command{program: node, args: []string{entry}}, nil
	}
	// A launcher in the install root has no runtime beside it: its PowerShell
	// wrapper starts the newest versions/<version>/ pair, so mirror that.
	entries, err := os.ReadDir(filepath.Join(dir, "versions"))
	if err != nil {
		return command{}, errors.New("cli: unsupported_launcher")
	}
	type version struct {
		name string
		key  string
	}
	versions := make([]version, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		match := cursorVersionDir.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		key, ok := cursorVersionKey(match)
		if !ok {
			continue
		}
		versions = append(versions, version{name: entry.Name(), key: key})
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i].key < versions[j].key })
	for i := len(versions) - 1; i >= 0; i-- {
		if node, entry := cursorRuntime(filepath.Join(dir, "versions", versions[i].name)); node != "" {
			return command{program: node, args: []string{entry}}, nil
		}
	}
	return command{}, errors.New("cli: unsupported_launcher")
}

// cursorRuntime returns the node.exe and index.js in one install directory when
// both exist. An empty program means that directory holds no runnable runtime.
func cursorRuntime(dir string) (string, string) {
	node := filepath.Join(dir, "node.exe")
	entry := filepath.Join(dir, "index.js")
	for _, path := range []string{node, entry} {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			return "", ""
		}
	}
	return node, entry
}

// cursorVersionKey builds a sortable key from a parsed version directory. A
// build without a time sorts before a timestamped build of the same day.
func cursorVersionKey(match []string) (string, bool) {
	fields := make([]int, 0, 6)
	for _, raw := range match[1:] {
		value := 0
		if raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil {
				return "", false
			}
			value = parsed
		}
		fields = append(fields, value)
	}
	// Fixed-width fields keep lexical order identical to chronological order.
	builder := strings.Builder{}
	widths := []int{4, 2, 2, 2, 2, 2}
	for i, value := range fields {
		text := strconv.Itoa(value)
		if len(text) < widths[i] {
			builder.WriteString(strings.Repeat("0", widths[i]-len(text)))
		}
		builder.WriteString(text)
	}
	return builder.String(), true
}
