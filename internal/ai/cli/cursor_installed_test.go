package cli

import (
	"motty/internal/ai/store"
	"os"
	"slices"
	"testing"
)

// Opt-in check for an installed cursor-agent. It proves the executable passes
// Motty's capability probe and that the login command is wired. The scoped
// session itself (private runtime, project MCP config and permission allowlist)
// can only be verified on a real machine with a logged-in Cursor subscription;
// set MOTTY_TEST_CURSOR and run a session to check that end to end.
func TestInstalledCursorProbeAndLogin(t *testing.T) {
	exe := os.Getenv("MOTTY_TEST_CURSOR")
	if exe == "" {
		t.Skip("set MOTTY_TEST_CURSOR to a cursor-agent executable")
	}
	c := command{program: exe}
	if err := probe(t.Context(), store.KindCursorCLI, &c); err != nil {
		t.Fatalf("probe: %v", err)
	}
	t.Logf("cursor-agent version %q", c.version)
	state, err := CheckAuth(t.Context(), store.KindCursorCLI, exe)
	if err != nil {
		t.Fatalf("auth check: %v", err)
	}
	t.Logf("cursor-agent auth state = %s", state)
	cmd, err := LoginCommand(store.KindCursorCLI, exe, false)
	if err != nil || cmd.Program != exe || !slices.Equal(cmd.Args, []string{"login"}) {
		t.Fatalf("login = %+v, %v", cmd, err)
	}
}
