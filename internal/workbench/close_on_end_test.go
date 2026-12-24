package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// Typing a command that exits cleanly is the user's own exit, so the default
// still closes its tab (#2681).
func TestTypedCleanExitClosesItsTabByDefault(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	shell.end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("a clean exit right after the user's input left the tab open")
	}
}

// An idle login logout such as bash's TMOUT also ends the shell with status
// zero. It is the server ending the session, not the user leaving, so the tab
// keeps the ended screen and Enter reconnects from it (#3927).
func TestIdleLogoutKeepsTheTabToReconnectFrom(t *testing.T) {
	for _, typedBefore := range []bool{false, true} {
		name := "never typed"
		if typedBefore {
			name = "typed minutes earlier"
		}
		t.Run(name, func(t *testing.T) {
			state, world, _, shell := liveSession(t)
			now := time.Duration(0)
			state.options.Now = func() time.Duration { return now }
			id := state.sessions[0].ID
			now = time.Minute
			if typedBefore {
				key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
				now += 5 * time.Minute
			}
			shell.end(nil)
			state.Wake()
			if _, ok := state.sessionByIDPointer(id); !ok {
				t.Fatal("an idle clean logout closed the tab")
			}
			if screen := screenText(state, 0); !strings.Contains(screen, state.reconnectHint()) {
				t.Fatalf("the ended screen does not offer to reconnect:\n%s", screen)
			}
			before := len(world.conns)
			if result := key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter}); !result.Handled {
				t.Fatal("Enter on the ended tab was not handled")
			}
			if len(world.conns) != before+1 || len(state.sessions) != 1 {
				t.Fatalf("conns=%d sessions=%d, want Enter to reconnect the same tab", len(world.conns), len(state.sessions))
			}
		})
	}
}
