package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestSafetyPlainShellDraft(t *testing.T) {
	for _, draft := range []string{"  rm -rf /", "rm " + strings.Repeat("x", 18000)} {
		t.Run(draft[:8], func(t *testing.T) {
			state, _, _, shell := safetyLiveSession(t)
			s := &state.sessions[0]
			now := state.now()
			state.options.Now = func() time.Duration { return now }
			shell.say("\r\nuser@host:~$ ")
			state.Wake()
			now += time.Second
			for _, ch := range draft {
				state.terminalText(s.ID, app.TextEvent{Kind: app.TextInsert, Text: string(ch)})
			}
			shell.say(draft)
			state.Wake()
			if s.term.inputGuard.active {
				t.Fatal("fixture unexpectedly uses shell integration")
			}
			if shell.typed() != draft {
				t.Fatal("fixture did not type complete draft")
			}
			key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
			if state.modal != modalCommandSafety || shell.typed() != draft {
				t.Fatal("Enter reached ordinary SSH shell without approval")
			}
		})
	}
}
