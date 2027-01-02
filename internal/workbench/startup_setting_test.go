package workbench

import (
	"runtime"
	"testing"
)

func TestStartupReuseRestoredShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows shell paths are case-insensitive")
	}
	for _, tc := range []struct {
		name, restored, startup string
		reuse                   bool
	}{
		{"distinct case", "/opt/tools/cli", "/opt/tools/CLI", false},
		{"same path", "/opt/tools/CLI", "/opt/tools/CLI", true},
		{"default", "", "", true},
		{"named and default", "/opt/tools/cli", "", false},
		{"WSL", "wsl:Debian", "WSL:debian", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := testOptions(t)
			previous := newTestState(t, options)
			previous.localCustomShells = []localCustomShell{
				{Name: "Legacy", Path: "/opt/tools/cli"},
				{Name: "Current", Path: "/opt/tools/CLI"},
			}
			ids := previous.restoreSessions([]savedSession{{Local: true, LocalShell: tc.restored}}, 1)
			previous.restoreWorkspaceDeck(nil, ids)
			previous.activeSection = sectionTerminal
			previous.startupEnabled, previous.startupReuse = true, true
			previous.startupLocal, previous.startupShell = tc.startup == "", tc.startup
			previous.save()

			state := newTestState(t, options)
			if len(state.sessions) != 1 || !state.sessions[0].restored || state.sessions[0].host.localShell != tc.restored ||
				!state.startupEnabled || !state.startupReuse || state.startupLocal != (tc.startup == "") || state.startupShell != tc.startup {
				t.Fatal("restart did not restore the saved tab and startup settings")
			}
			original := state.sessions[0].ID
			state.PrepareInitialLocalSessions()
			state.resolvePreparedLocalSessions()
			state.openStartupSessions()
			want := 2
			if tc.reuse {
				want = 1
			}
			if len(state.sessions) != want || state.sessions[0].ID != original || state.sessions[0].host.localShell != tc.restored {
				t.Fatalf("got %d tabs, want %d with original %q intact", len(state.sessions), want, tc.restored)
			}
			active := state.sessions[want-1]
			if state.activeSessionID != active.ID || (!tc.reuse && active.host.localShell != tc.startup) {
				t.Fatalf("active tab %d, last tab %d shell %q, startup %q", state.activeSessionID, active.ID, active.host.localShell, tc.startup)
			}
		})
	}
}
