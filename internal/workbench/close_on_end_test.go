package workbench

import (
	"errors"
	"testing"
	"time"

	"motty/internal/sessionlog"
	"motty/internal/sshconn"
)

// A saved choice reads back as itself; a state that saved nothing gets the
// clean-exit default.
func TestCloseOnEndPolicyReadsItsSavedChoices(t *testing.T) {
	for _, policy := range settingsCloseOnEndChoices {
		if got := closeOnEndPolicyFromString(policy.String()); got != policy {
			t.Fatalf("%v saved as %q read back as %v", policy, policy.String(), got)
		}
	}
	if got := closeOnEndPolicyFromString(""); got != closeOnEndClean {
		t.Fatalf("an unset choice read as %v, want the clean-exit default", got)
	}
}

func TestRestoreConnectionDefaultsClosesCleanExits(t *testing.T) {
	options := freshOptions(t)
	state := newTestState(t, options)
	state.closeOnEnd = closeOnEndAlways
	state.save()
	state.restoreSettingsDefaults(settingsConnection)
	if state.closeOnEnd != closeOnEndClean || newTestState(t, options).closeOnEnd != closeOnEndClean {
		t.Fatal("restoring Connection defaults did not restore clean-exit handling across restart")
	}
}

// The default closes a session that exits on its own: a clean "exit" takes its
// pane with it, so the tab goes when it is the last pane.
func TestAnEndedSessionClosesItsTabByDefault(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	shell.end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the default left the tab of a clean exit open")
	}
}

// A clean-looking end is not enough when the shell reports a failure: the
// default keeps an unclean exit's screen to be read and reconnected from.
func TestAnUncleanExitKeepsItsTabByDefault(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	shell.end(errors.New("connection lost"))
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("the default closed the tab of an unclean exit")
	}
}

func TestACleanExitClosesTheTabWhenChosen(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.closeOnEnd = closeOnEndClean
	id := state.sessions[0].ID
	shell.end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the clean choice left the tab of a clean exit open")
	}
}

func TestAnUncleanExitKeepsTheTabUnlessAlways(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.closeOnEnd = closeOnEndClean
	id := state.sessions[0].ID
	shell.end(errors.New("connection lost"))
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("the clean choice closed the tab of an unclean exit")
	}
	state.closeOnEnd = closeOnEndAlways
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the always choice left the tab of an ended session open")
	}
}

// A Disconnect keeps the tab on purpose, whatever the close choice says: the
// screen and the light stay for the user who asked to end the connection.
func TestADisconnectedSessionKeepsItsTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.closeOnEnd = closeOnEndAlways
	id := state.sessions[0].ID
	state.disconnect(&state.sessions[0])
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("a disconnect closed the tab")
	}
}

// The docked file panel lives inside the tab, so the tab's choice takes both:
// with the panel open, an ended session still closes its tab.
func TestAPanelGoesWithTheTabOfAnEndedSession(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	state.closeOnEnd = closeOnEndAlways
	id := session.ID
	fake.shell(t).end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the file panel kept the tab of an ended session open")
	}
}

// A file window or file tab of its own is a separate surface: the terminal tab
// is what keeps its connection alive, so it stays until that surface is gone.
func TestAFileTabKeepsTheTabOfAnEndedSession(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	// The docked panel is not the subject here; the file tab of its own is.
	state.closeSFTP(session)
	id := session.ID
	state.sftpOpenMode = sftpOpenTab
	state.openSFTPWindow(session)
	window := state.sftpWindows[id]
	if window == nil {
		t.Fatal("no file tab")
	}
	state.closeOnEnd = closeOnEndAlways
	fake.shell(t).end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("the ended tab went while its file tab still used the connection")
	}
	// Closing the file tab releases the kept connection, and the tab that kept it
	// follows in the same pass.
	state.removeSFTPTab(window)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the ended tab stayed after its file tab closed")
	}
}

// A drop that the retry policy is about to reconnect is not an ended session.
func TestAReconnectingSessionKeepsItsTab(t *testing.T) {
	state, world, fake, shell := liveSession(t)
	state.closeOnEnd = closeOnEndAlways
	state.connectionReconnect = reconnectThree
	id := state.sessions[0].ID
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network is unreachable"))
	})
	shell.end(errors.New("network is unreachable"))
	state.Wake()
	if !state.sessions[0].reconnectPending || len(world.conns) != 1 {
		t.Fatalf("pending=%t connections=%d, want a retry waiting", state.sessions[0].reconnectPending, len(world.conns))
	}
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("the tab of a session about to reconnect was closed")
	}
}

// Closing the tab ends the journal row, and it must not say the user closed a
// session that ended on its own.
func TestAClosedEndedTabRecordsWhyTheSessionEnded(t *testing.T) {
	now := time.Duration(0)
	world, options := sessionLogTestOptions(t, &now)
	state := newTestState(t, options)
	state.closeOnEnd = closeOnEndClean
	connection := connectForLog(t, state, world)
	shell := connection.shell(t)
	id := state.sessions[0].ID
	shell.end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); ok {
		t.Fatal("the clean choice left the tab open")
	}
	rows := sessionLogRows(t, state)
	if len(rows) != 1 || rows[0].Status != sessionlog.StatusEnded || rows[0].Reason != sessionlog.ReasonNone {
		t.Fatalf("rows = %+v", rows)
	}
}
