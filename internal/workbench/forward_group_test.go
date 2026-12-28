package workbench

import (
	"fmt"
	"net"
	"testing"

	"motty/internal/sshconn"
)

func connectToHost(t *testing.T, state *State, world *world) *fakeConn {
	t.Helper()
	state.activeSection = sectionHosts
	return connect(t, state, world)
}

func markForwardAutoStart(t *testing.T, state *State) {
	t.Helper()
	state.selectedForwardID = state.forwards[0].ID
	state.Click(hitForwardRowEditList.At(int(state.selectedForwardID)))
	state.Click(hitForwardDialogAutoStart)
	state.Click(hitForwardDialogSubmit)
	if !state.forwards[0].AutoStart {
		t.Fatalf("forward was not marked auto-start: %+v", state.forwards[0])
	}
}

// An auto-start forward belongs to the window that started it. Opening a tab to
// its host in another window of the process must not bind the same local port
// again or replace the mirrored running state with a bind error.
func TestSecondWindowDoesNotStartAutoStartForwardAlreadyRunningElsewhere(t *testing.T) {
	world, options := newWorld(t)
	options.Group = NewGroup()
	author := newTestState(t, options)
	port := freePort(t)
	addForwardRule(t, author, "Auto", port, "db.internal", 5432)
	markForwardAutoStart(t, author)

	first := newTestState(t, options)
	before := len(world.conns)
	first.Wake()
	if len(world.conns) != before+1 {
		t.Fatalf("first window dialed %d connections, want one background tunnel", len(world.conns)-before)
	}
	world.conns[before].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	first.Wake()
	if first.forwards[0].runner == nil || first.forwards[0].status != forwardRunning {
		t.Fatalf("first window forward = %+v", first.forwards[0])
	}

	second := newTestState(t, options)
	second.Wake()
	if got := second.forwards[0]; got.runner != nil || got.pending || got.starting ||
		got.mirrorOwner != first || got.status != forwardRunning {
		t.Fatalf("second window forward before connecting = %+v", got)
	}
	if !second.forwardActive(&second.forwards[0]) {
		t.Fatal("second window does not see the running forward")
	}
	if firstURL, secondURL := first.forwardListenerURL(&first.forwards[0]), second.forwardListenerURL(&second.forwards[0]); firstURL == "" || secondURL != firstURL {
		t.Fatalf("listener URLs first=%q second=%q", firstURL, secondURL)
	}

	fake := connectToHost(t, second, world)
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	second.Wake()
	if got := second.forwards[0]; got.runner != nil || got.lastError != "" || got.status != forwardRunning {
		t.Fatalf("second window started a duplicate forward: %+v", got)
	}
	if got := first.forwards[0]; got.runner == nil || got.status != forwardRunning {
		t.Fatalf("first window forward stopped or failed: %+v", got)
	}

	// Stopping from the second window stops the listener the first one owns.
	second.toggleForwardByID(second.forwards[0].ID)
	if got := first.forwards[0]; got.runner != nil || got.status != forwardStopped {
		t.Fatalf("owner forward after stop from second window = %+v", got)
	}
	if got := second.forwards[0]; got.mirrorOwner != nil || second.forwardActive(&got) {
		t.Fatalf("second window forward after stop = %+v", got)
	}
}

// The same coordination covers remote forwards: the second window's connected
// tab must not ask the server to bind the remote port again.
func TestSecondWindowDoesNotRebindAutoStartRemoteForward(t *testing.T) {
	world, options := newWorld(t)
	options.Group = NewGroup()
	author := newTestState(t, options)
	port := freePort(t)
	addRemoteForwardRule(t, author, "Remote", port, "127.0.0.1", 8080)
	markForwardAutoStart(t, author)

	remoteListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remoteListener.Close() })

	first := newTestState(t, options)
	before := len(world.conns)
	first.Wake()
	if len(world.conns) != before+1 {
		t.Fatalf("first window dialed %d connections, want one background tunnel", len(world.conns)-before)
	}
	tunnel := world.conns[before]
	tunnel.listen = func(string, string) (net.Listener, error) { return remoteListener, nil }
	tunnel.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	first.Wake()
	waitForward(t, first, func() bool { return first.forwards[0].runner != nil })

	second := newTestState(t, options)
	second.Wake()
	fake := connectToHost(t, second, world)
	listens := 0
	fake.listen = func(network, address string) (net.Listener, error) {
		listens++
		return nil, fmt.Errorf("bind %s: address already in use", address)
	}
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	second.Wake()
	if listens != 0 {
		t.Fatalf("second window asked the server to bind the remote port %d times", listens)
	}
	if got := second.forwards[0]; got.lastError != "" || got.status != forwardRunning || got.mirrorOwner != first {
		t.Fatalf("second window remote forward = %+v", got)
	}
	if got := first.forwards[0]; got.runner == nil || got.status != forwardRunning {
		t.Fatalf("first window remote forward = %+v", got)
	}
}
