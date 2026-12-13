package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

// Each retry connects successfully, then drops immediately (#2994).
func TestReconnectBacksOffWhenEveryConnectionDropsAtOnce(t *testing.T) {
	state, world, connection, clock := reconnectingSession(t, reconnectThree)
	session := &state.sessions[0]

	for attempt, delay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		disconnectEstablished(connection, state)
		if session.reconnectAttempt != attempt+1 || session.reconnectDue != *clock+delay {
			t.Fatalf("drop %d: attempt=%d due=%v, want attempt=%d due=%v",
				attempt+1, session.reconnectAttempt, session.reconnectDue, attempt+1, *clock+delay)
		}
		*clock += delay
		state.Wake()
		connection = world.conns[len(world.conns)-1]
		connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
		state.Wake()
		// The server ends this connection immediately: the clock does not move.
	}
	disconnectEstablished(connection, state)
	if session.reconnectPending || !session.reconnectExhausted || session.reconnectAttempt != 3 {
		t.Fatalf("pending=%v exhausted=%v attempt=%d, want the three-attempt budget spent",
			session.reconnectPending, session.reconnectExhausted, session.reconnectAttempt)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, scheduled := canvas.NextFrame(); scheduled {
		t.Fatal("an exhausted budget scheduled another frame")
	}
}

// A connection that held for a while is a real success: when it later drops,
// the retry budget starts fresh even if earlier attempts were brief.
func TestReconnectBudgetResetsAfterAConnectionHolds(t *testing.T) {
	state, world, connection, clock := reconnectingSession(t, reconnectThree)
	session := &state.sessions[0]

	disconnectEstablished(connection, state)
	if session.reconnectAttempt != 1 {
		t.Fatalf("attempt=%d, want 1", session.reconnectAttempt)
	}
	*clock += time.Second
	state.Wake()
	connection = world.conns[len(world.conns)-1]
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()

	*clock += 9 * time.Second
	// A status refresh on the same connection must not restart the clock.
	connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	*clock += time.Second
	disconnectEstablished(connection, state)
	if session.reconnectAttempt != 1 || session.reconnectDue != *clock+time.Second {
		t.Fatalf("after a stable connection: attempt=%d due=%v, want a fresh budget", session.reconnectAttempt, session.reconnectDue)
	}
}
