package workbench

import (
	"path/filepath"
	"testing"
)

// realTempDir is a fresh folder spelled the way a shell started in it reports
// it: macOS's temporary folders are aliases of /private ones.
func realTempDir(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

// closeShells ends the local shells a test started.
func closeShells(t *testing.T, state *State) {
	t.Cleanup(func() {
		for index := range state.sessions {
			if session := &state.sessions[index]; session.term != nil {

				session.term.abandonShell()
				if session.term.shell != nil {
					session.term.shell.Close()
				}
			}
		}
	})
}

// savedLocalTabs leaves local tabs saved in the given folders, with the restore
// policy and folder choice given, and returns the options a reopened app reads.
func savedLocalTabs(t *testing.T, policy restoreConnectPolicy, start localStartPolicy, directories ...string) Options {
	t.Helper()
	options := testOptions(t)
	first := newTestState(t, options)
	first.restoreConnect, first.localStart = policy, start
	entries := make([]savedSession, len(directories))
	for index, directory := range directories {
		entries[index] = savedSession{Local: true, LocalDirectory: directory}
	}
	first.restoreSessions(entries, 1)
	first.save()
	return options
}

func localDirOf(t *testing.T, session *Session) string {
	t.Helper()
	conn, ok := session.conn.(*localConn)
	if !ok {
		t.Fatalf("session %d has no local shell (restored %v)", session.ID, session.restored)
	}
	return conn.dir
}
