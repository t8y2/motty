//go:build !windows && !js

package localshell

import (
	"strings"
	"testing"
	"time"
)

// A custom shell's environment reaches the program, overrides what the
// program inherited, and keeps spaces and further equals signs literal.
func TestShellStartsWithTheUsersEnvironment(t *testing.T) {
	t.Setenv("MOTTY_TEST_ENV", "inherited")
	shell, err := Start(Config{
		Shell: "/bin/sh",
		Args:  []string{"-c", `printf 'value=[%s] other=[%s]' "$MOTTY_TEST_ENV" "$MOTTY_TEST_OTHER"`},
		Env:   []string{"MOTTY_TEST_ENV=one two=three", "MOTTY_TEST_OTHER=ok"},
		Cols:  80, Rows: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	var output []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		output = shell.Drain(output)
		if strings.Contains(string(output), "other=[") {
			if got := strings.TrimSpace(string(output)); got != "value=[one two=three] other=[ok]" {
				t.Fatalf("output = %q", got)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no environment output: %q", output)
}
