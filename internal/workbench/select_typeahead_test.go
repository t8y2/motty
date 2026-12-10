package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The visible row starts with the connection number, but typing a connection
// name on the closed selector must still reach it.
func TestAITargetTypeaheadMatchesAConnectionNameAfterTheIDPrefix(t *testing.T) {
	state := targetTestWorld(t, quietModel{"ok"})
	state.renameSession(&state.sessions[0], "alpha")
	state.renameSession(&state.sessions[1], "beta")
	state.ai.open = true
	result, handled := state.selectTypeaheadKey(gfx.KeyEvent{Target: hitAITarget, Text: "a"})
	if !handled || !result.Handled {
		t.Fatal("typing a connection name on the closed selector did not choose it")
	}
	if got, want := state.aiTarget().ID, sessionHandle(state.sessions[0].ID); got != want {
		t.Fatalf("typeahead chose %q, want %q", got, want)
	}
}
