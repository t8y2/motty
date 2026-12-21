package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// pressHostsPanelSearchEnter delivers Enter in the session manager's search
// box the way the runtime does: an event pass targeting the field, then the
// handlers that pass deferred.
func pressHostsPanelSearchEnter(t testing.TB, state *State) {
	t.Helper()
	var canvas gfx.Canvas
	canvas.BeginEventPass(hitHostsPanelSearch, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	canvas.EndEventPass()
	canvas.RunAfterPaint()
}

// openHostsPanelForTest opens a session so the terminal page, which hosts the
// session manager, is on show, with the panel open.
func openHostsPanelForTest(t testing.TB, state *State) {
	t.Helper()
	state.openHostSession(state.hosts[0])
	state.hostsPanel.open = true
	state.hostsPanel.stale = true
}

func TestHostsPanelSearchEnterQuickConnectsTypedTargets(t *testing.T) {
	cases := []struct {
		query        string
		wantProtocol hostProtocol
		wantPort     uint16
		wantUser     string
	}{
		{"ssh alice@192.168.3.222", protocolSSH, defaultPort, "alice"},
		{"telnet 192.168.3.222", protocolTelnet, defaultTelnetPort, ""},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			openHostsPanelForTest(t, state)
			state.hostsPanel.search.SetText(tc.query)
			pressHostsPanelSearchEnter(t, state)

			if len(state.sessions) != 2 {
				t.Fatalf("sessions after Enter on %q = %d, want the opened host plus the typed target", tc.query, len(state.sessions))
			}
			typed := state.sessions[1].host
			if typed.Protocol != tc.wantProtocol || typed.Port != tc.wantPort || typed.User != tc.wantUser || typed.Address != "192.168.3.222" {
				t.Fatalf("typed target %q opened %+v, want protocol=%v port=%d user=%q at 192.168.3.222",
					tc.query, typed, tc.wantProtocol, tc.wantPort, tc.wantUser)
			}
		})
	}
}

func TestHostsPanelSearchEnterOpensExactSavedHostNotSearchWords(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	openHostsPanelForTest(t, state)

	state.hostsPanel.search.SetText("Staging")
	pressHostsPanelSearchEnter(t, state)
	if len(state.sessions) != 2 {
		t.Fatalf("sessions after Enter on a saved host name = %d, want 2", len(state.sessions))
	}
	if got := state.sessions[1].host; got.Label != "Staging" || got.Address != "staging.example.com" {
		t.Fatalf("Enter on a saved host name opened %+v, want the saved Staging host", got)
	}

	// "Prod" only filters the list: Enter keeps the keyboard on the rows and
	// must not open an ad-hoc connection to a host named Prod.
	state.hostsPanel.search.SetText("Prod")
	pressHostsPanelSearchEnter(t, state)
	if len(state.sessions) != 2 {
		t.Fatalf("a plain search word opened a session: sessions=%d", len(state.sessions))
	}
}
