package workbench

import (
	"context"
	"testing"
)

func TestKVMWindowFollowsMovedSession(t *testing.T) {
	state, _, _, _ := liveSession(t)
	other := newTestState(t, Options{})
	group := NewGroup()
	group.mu.Lock()
	group.members = []*State{state, other}
	group.mu.Unlock()
	state.options.Group, other.options.Group = group, group
	defer func() { state.options.Group, other.options.Group = nil, nil }()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("missing session")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &kvmWindow{owner: state, group: group, conn: session.conn, ctx: ctx, cancel: cancel}
	state.kvmWindows = []*kvmWindow{w}
	// A tab dragged to the other workbench window moves its session entry.
	other.sessions = append(other.sessions, state.sessions...)
	state.sessions = nil
	if !w.connected() {
		t.Fatal("moved session lost its KVM window")
	}
	if w.owner != other || len(state.kvmWindows) != 0 || len(other.kvmWindows) != 1 || other.kvmWindows[0] != w {
		t.Fatalf("window not rebound: owner=%p old=%d new=%d", w.owner, len(state.kvmWindows), len(other.kvmWindows))
	}
	state.syncKVMWindows()
	if len(other.kvmWindows) != 1 {
		t.Fatal("old owner closed the moved window")
	}
	other.sessions = nil
	if w.connected() {
		t.Fatal("disconnected session still reports connected")
	}
}
