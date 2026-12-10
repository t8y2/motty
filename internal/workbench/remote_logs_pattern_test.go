//go:build darwin || linux

package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// logPatternFixture is the local directory the real command runs against. The
// command targets a POSIX shell on the server, so the test drives the same
// command through the local sh; Windows has no sh to model that with and the
// command string itself is platform-independent.
type logPatternFixture struct {
	dir  string
	logs string
}

func newLogPatternFixture(t *testing.T, files map[string]time.Time) logPatternFixture {
	t.Helper()
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mtime := range files {
		path := filepath.Join(logs, name)
		if err := os.WriteFile(path, []byte("body-"+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if !mtime.IsZero() {
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
		}
	}
	// tail -F never exits; a stand-in that prints the last argument and returns
	// lets the resolved-file path run to completion in the test.
	if err := os.WriteFile(filepath.Join(bin, "tail"), []byte("#!/bin/sh\nfor last; do :; done\ncat \"$last\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return logPatternFixture{dir: dir, logs: logs}
}

// run executes remoteLogCommand against the pattern under the local shell.
func (f logPatternFixture) run(t *testing.T, pattern string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", "-c", remoteLogCommand(filepath.Join(f.logs, pattern)))
	cmd.Dir = f.dir
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(f.dir, "bin")+":"+os.Getenv("PATH"))
	out, err := cmd.Output()
	return string(out), err
}

func TestRemoteLogCommandFollowsNewestMatchingFile(t *testing.T) {
	// The newest file by modification time wins even when its name sorts
	// below a sibling, so the choice is truly the latest write and not the
	// alphabetical last.
	f := newLogPatternFixture(t, map[string]time.Time{
		"laravel-2026-12-07.log": time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC),
		"laravel-2026-12-08.log": time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		"laravel-2026-12-10.log": time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC),
		"laravel-2026-12-09.log": time.Date(2026, 12, 9, 23, 0, 0, 0, time.UTC),
		"app.log":                time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC),
	})
	out, err := f.run(t, "laravel-*.log")
	if err != nil {
		t.Fatalf("command failed: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "body-laravel-2026-12-10.log") {
		t.Fatalf("newest matching file not followed; out=%q", out)
	}
	if strings.Contains(out, "body-laravel-2026-12-09.log") {
		t.Fatalf("followed more than the newest file; out=%q", out)
	}
}

func TestRemoteLogCommandKeepsLiteralAndSpacedPaths(t *testing.T) {
	f := newLogPatternFixture(t, map[string]time.Time{
		"app.log":          {},
		"my app-12-09.log": {},
		"report[1].log":    {},
		"report1.log":      {},
	})
	// A path without wildcards stays an exact file, as before the pattern
	// support: it must not be turned into a glob.
	out, err := f.run(t, "app.log")
	if err != nil {
		t.Fatalf("literal command failed: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "body-app.log") {
		t.Fatalf("literal path not followed; out=%q", out)
	}
	// A literal name that a glob would otherwise reinterpret (here [1] would
	// also match report1.log) is read as the file that exists by that exact
	// name, because an exact match is tried before expanding the pattern.
	out, err = f.run(t, "report[1].log")
	if err != nil {
		t.Fatalf("literal bracket command failed: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "body-report[1].log") || strings.Contains(out, "body-report1.log") {
		t.Fatalf("bracket name was globbed instead of read literally; out=%q", out)
	}
	// A matched name with spaces is one word, not split into two paths.
	out, err = f.run(t, "my app-*.log")
	if err != nil {
		t.Fatalf("spaced command failed: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "body-my app-12-09.log") {
		t.Fatalf("spaced file not followed; out=%q", out)
	}
}

func TestRemoteLogCommandReportsNoMatchAndMissing(t *testing.T) {
	f := newLogPatternFixture(t, map[string]time.Time{"app.log": {}})
	for _, tc := range []struct {
		pattern string
		want    string
	}{
		{"nomatch-*.log", "No log file matches the pattern."},
		{"missing.log", "Log path is missing or is not a regular file."},
	} {
		out, err := f.run(t, tc.pattern)
		if err == nil {
			t.Fatalf("%s: expected a failed exit, out=%q", tc.pattern, out)
		}
		if !strings.Contains(out, tc.want) {
			t.Fatalf("%s: out=%q, want %q", tc.pattern, out, tc.want)
		}
	}
}

func TestRemoteLogCommandDoesNotExecuteThePattern(t *testing.T) {
	f := newLogPatternFixture(t, map[string]time.Time{"app.log": {}})
	marker := filepath.Join(f.dir, "pwned")
	// The pattern is data, not code: the command substitution must run as
	// literal filename characters and never create the marker.
	out, _ := f.run(t, "$(touch "+marker+")-*.log")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("pattern was executed; out=%q", out)
	}
}
