//go:build !windows

package localshell

import (
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/buildinfo"
)

func TestShellLocaleFillsOnlyAnEnvironmentThatNamesNoLocale(t *testing.T) {
	for _, test := range []struct {
		name string
		env  []string
		want []string
	}{
		{"nothing set", []string{"HOME=/tmp"}, []string{"HOME=/tmp", "LANG=C.UTF-8"}},
		{"empty settings", []string{"LANG=", "LC_CTYPE=", "HOME=/tmp"}, []string{"HOME=/tmp", "LANG=C.UTF-8"}},
		{"a locale", []string{"LANG=en_US.UTF-8"}, []string{"LANG=en_US.UTF-8"}},
		{"a character type", []string{"LC_CTYPE=zh_CN.UTF-8", "HOME=/tmp"}, []string{"LC_CTYPE=zh_CN.UTF-8", "HOME=/tmp"}},
		{"an explicit C locale", []string{"LC_ALL=C"}, []string{"LC_ALL=C"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := withUTF8Locale(slices.Clone(test.env)); !slices.Equal(got, test.want) {
				t.Fatalf("withUTF8Locale(%q) = %q, want %q", test.env, got, test.want)
			}
		})
	}
}

// The shell must describe this terminal, not the one this program happened to
// be started from, and it must keep one copy of each variable it sets.
func TestTerminalEnvironmentDescribesThisTerminal(t *testing.T) {
	inherited := []string{
		"TERM=screen-256color",
		"COLORTERM=",
		"TERM_PROGRAM=iTerm.app",
		"TERM_PROGRAM_VERSION=3.5.0",
		"FORCE_HYPERLINK=0",
		"HOME=/home/me",
	}
	got := terminalEnvironment(inherited, []string{"HTTP_PROXY=http://proxy"})
	want := []string{
		"HOME=/home/me",
		"TERM=xterm-256color",
		"COLORTERM=truecolor",
		"TERM_PROGRAM=" + buildinfo.TerminalProgram,
		"TERM_PROGRAM_VERSION=" + buildinfo.Version,
		"FORCE_HYPERLINK=1",
		"HTTP_PROXY=http://proxy",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("terminalEnvironment(%q) = %q, want %q", inherited, got, want)
	}
}

func TestShellEnvironmentOverridesInheritedValue(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://inherited:8080")
	shell, err := Start(Config{Shell: "/bin/sh", Args: []string{"-c", `printf 'proxy=%s' "$HTTP_PROXY"`}, Env: []string{"HTTP_PROXY="}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	var output []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		output = shell.Drain(output)
		if strings.Contains(string(output), "proxy=") {
			if strings.TrimSpace(string(output)) != "proxy=" {
				t.Fatalf("output = %q", output)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no proxy output: %q", output)
}

// A shell started here must see this terminal's identity, not the one of the
// terminal this program happened to be started from.
func TestShellReportsThisTerminal(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	t.Setenv("TERM_PROGRAM_VERSION", "3.5.0")
	shell, err := Start(Config{Shell: "/bin/sh", Args: []string{"-c", `printf 'program=%s version=%s' "$TERM_PROGRAM" "$TERM_PROGRAM_VERSION"`}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	want := "program=" + buildinfo.TerminalProgram + " version=" + buildinfo.Version
	var output []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		output = shell.Drain(output)
		if strings.Contains(string(output), "program=") {
			if got := strings.TrimSpace(string(output)); got != want {
				t.Fatalf("output = %q, want %q", got, want)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no environment output: %q", output)
}
