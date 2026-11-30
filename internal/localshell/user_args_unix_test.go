//go:build !windows

package localshell

import (
	"strings"
	"testing"
	"time"
)

// The user's arguments reach the program, after the ones Motty starts it with.
func TestUserArgsFollowTheProgramsOwnArguments(t *testing.T) {
	shell, err := Start(Config{Shell: "/bin/sh", UserArgs: []string{"-c", `printf 'args=%s,%s' "$0" "$1"`, "zero", "one"}, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	var output []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		output = shell.Drain(output)
		if strings.Contains(string(output), "args=zero,one") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("output = %q, want the user's arguments after the default -l", output)
}
