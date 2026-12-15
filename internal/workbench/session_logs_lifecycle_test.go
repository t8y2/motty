package workbench

import (
	"bytes"
	"os"
	"testing"
	"time"

	"motty/internal/sessionlog"
	"motty/internal/sshconn"
)

// sessionLogTestOptions is newWorld with a fixed wall clock and a controllable
// monotonic one, so rows and reconnect delays are deterministic.
func sessionLogTestOptions(t *testing.T, now *time.Duration) (*world, Options) {
	t.Helper()
	world, options := newWorld(t)
	options.WallNow = func() time.Time { return time.Date(2026, 10, 30, 8, 30, 0, 0, time.UTC) }
	options.Now = func() time.Duration { return *now }
	return world, options
}

// settleSessionLogs waits until every write submitted so far has run. The queue
// is FIFO, so an acknowledgment for a later operation proves the earlier ones
// finished. Deleting a missing id is not an error and changes nothing.
func settleSessionLogs(t *testing.T, state *State) {
	t.Helper()
	queue := state.sessionLogs.queue
	if queue == nil {
		t.Fatal("the session log queue is not open")
	}
	ack := queue.Submit(sessionlog.Operation{Kind: sessionlog.OpDelete, ID: "00000000000000000000000000000000"})
	select {
	case <-ack:
	case <-time.After(10 * time.Second):
		t.Fatal("the session log queue did not settle")
	}
}

func sessionLogRows(t *testing.T, state *State) []sessionlog.Record {
	t.Helper()
	settleSessionLogs(t, state)
	page, err := state.sessionLogs.store.List(sessionlog.Query{})
	if err != nil {
		t.Fatalf("list session logs: %v", err)
	}
	return page.Records
}

func sessionLogEvents(t *testing.T, state *State, id string) []sessionlog.Event {
	t.Helper()
	settleSessionLogs(t, state)
	events, err := state.sessionLogs.store.Events(id)
	if err != nil {
		t.Fatalf("events of %s: %v", id, err)
	}
	return events
}

func containsEvent(events []sessionlog.Event, kind sessionlog.EventKind) bool {
	for _, event := range events {
		if event.Kind == kind {
			return true
		}
	}
	return false
}

// connectForLog dials the first saved host and brings its fake transport up.
func connectForLog(t *testing.T, state *State, world *world) *fakeConn {
	t.Helper()
	connection := connect(t, state, world)
	connection.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.Method = "publickey"
	})
	state.Wake()
	return connection
}

// assertSessionLogFileOmits checks the database file on disk: nothing the
// connection reported may be stored in it.
func assertSessionLogFileOmits(t *testing.T, state *State, secrets ...string) {
	t.Helper()
	data, err := os.ReadFile(state.sessionLogPath())
	if err != nil {
		t.Fatalf("read the journal: %v", err)
	}
	for _, secret := range secrets {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("the journal contains %q", secret)
		}
	}
}
