package workbench

import (
	"errors"
	"testing"
	"time"

	"motty/internal/sessionlog"
	"motty/internal/sshconn"
)

// The default keeps an ended tab: its screen is what the next Enter connects
// from, so nothing has changed for a state that never chose.
func TestAnEndedSessionKeepsItsTabByDefault(t *testing.T) {
	state, _, _, shell := liveSession(t)
	id := state.sessions[0].ID
	shell.end(nil)
	state.Wake()
	if _, ok := state.sessionByIDPointer(id); !ok {
		t.Fatal("the default choice closed the tab of an ended session")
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
