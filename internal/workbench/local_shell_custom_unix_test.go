//go:build !windows && !js

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A terminal opened with a custom shell runs that program, with the shell's
// saved arguments, environment and command after start.
func TestCustomShellOpensATerminalWithItsSettings(t *testing.T) {
	skipWithoutUnixShell(t)
	root := realTempDir(t)
	program := filepath.Join(root, "custom-shell")
	if err := os.Symlink("/bin/sh", program); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	setupLocalShellMenu(state, nil, nil)
	state.openNewCustomShellDialog()
	fillCustomShellDialog(state, "My Shell", program, "-i", "MOTTY_CUSTOM_ENV=hello", "echo custom-$((40+2))-$MOTTY_CUSTOM_ENV", hostIconAuto)
	state.Click(hitLocalStartupSubmit)
	if state.modal != modalNone {
		t.Fatalf("saving custom shell failed: %q", state.dialogError)
	}
	choice, ok := state.launchShellChoice("My Shell")
	if !ok || choice.Path != program || choice.Name != "My Shell" {
		t.Fatalf("launch shell choice = %+v, %v", choice, ok)
	}
	session := state.openLocalTerminalWith(choice)
	if session == nil {
		t.Fatal("no session opened for the custom shell")
	}
	t.Cleanup(func() {
		if session.term != nil && session.term.shell != nil {
			session.term.shell.Close()
		}
	})
	if session.Title != "My Shell" {
		t.Fatalf("session title = %q, want the custom shell's name", session.Title)
	}
	conn, ok := session.conn.(*localConn)
	if !ok {
		t.Fatalf("session connection = %T, want *localConn", session.conn)
	}
	if !strings.EqualFold(conn.shell, program) {
		t.Fatalf("connection shell = %q, want %q", conn.shell, program)
	}
	localShellOutput(t, state, session, "custom-42-hello")
}
