//go:build darwin || windows || linux

package workbench

import (
	"context"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

// A target typed into the search has no saved host, and the panel must still
// be offered for it (#2186); the hosts it cannot list sessions on stay out.
func TestMuxHostOffersTypedSSHTargets(t *testing.T) {
	typed := Host{Address: "10.0.0.5", User: "root", Port: 22}
	cases := []struct {
		name string
		host Host
		want bool
	}{
		{"typed target", typed, true},
		{"interactive only", Host{Address: "10.0.0.5", User: "root", Port: 22, InteractiveOnly: true}, false},
		{"device console", Host{Address: "10.0.0.5", User: "root", Port: 22, DeviceConsole: true}, false},
		{"windows server", Host{Address: "10.0.0.5", User: "root", Port: 22, System: sshconn.SystemWindows}, false},
		{"mosh", Host{Address: "10.0.0.5", User: "root", Port: 22, Terminal: terminalMosh}, false},
	}
	for _, tc := range cases {
		for _, hostID := range []uint32{0, 7} {
			session := &Session{HostID: hostID, host: tc.host}
			if got := muxHost(session); got != tc.want {
				t.Errorf("%s (host id %d): muxHost = %v, want %v", tc.name, hostID, got, tc.want)
			}
		}
	}
}

// Every typed target has host ID 0, so the lists the panel keeps must still
// tell those servers apart, while two tabs of one target share theirs.
func TestMuxListsKeepTypedTargetsApart(t *testing.T) {
	tab := func(hostID uint32, user, address string) *Session {
		return &Session{HostID: hostID, host: Host{Address: address, User: user, Port: 22}}
	}
	if muxKeyOf(tab(0, "root", "10.0.0.5")) != muxKeyOf(tab(0, "root", "10.0.0.5")) {
		t.Fatal("two tabs of one typed target must share their list")
	}
	for _, other := range []*Session{tab(0, "root", "10.0.0.6"), tab(0, "deploy", "10.0.0.5"), tab(3, "root", "10.0.0.5")} {
		if muxKeyOf(tab(0, "root", "10.0.0.5")) == muxKeyOf(other) {
			t.Fatalf("typed target shares its list with %+v", other.host)
		}
	}
}

// muxListCalls counts the session listings a connection was asked to run.
func muxListCalls(fake *fakeConn) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	count := 0
	for _, command := range fake.commandCalls {
		if strings.Contains(command, "tmux") {
			count++
		}
	}
	return count
}

// A terminal opened while the panel is open is the one on show before it has
// connected, when there is nothing to list yet. The panel must read its
// sessions once it connects, not wait for the panel to be reopened.
func TestMuxPanelListsANewConnectionOnceItConnects(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.mux.open = true
	fake := connect(t, state, world)
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("main\t1\t0\t1765242000\tbash\n"), nil
	}
	fake.mu.Unlock()
	if calls := muxListCalls(fake); calls != 0 {
		t.Fatalf("listed %d times before the connection was up", calls)
	}
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	waitUntil(t, state, "the session list", func() bool { return state.muxData(&state.sessions[0]).loaded })
	if calls := muxListCalls(fake); calls != 1 {
		t.Fatalf("listed %d times after connecting, want 1", calls)
	}
	if sessions := state.muxData(&state.sessions[0]).sessions; len(sessions) != 1 || sessions[0].Name != "main" {
		t.Fatalf("sessions = %+v", sessions)
	}
}

// A tab dialed again in place reaches a server whose sessions may have changed
// meanwhile: the list read before the drop is read again.
func TestMuxPanelRereadsAfterAReconnect(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.mux.open = true
	fake := connect(t, state, world)
	fake.mu.Lock()
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("main\t1\t0\t1765242000\tbash\n"), nil
	}
	fake.mu.Unlock()
	fake.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	waitUntil(t, state, "the first list", func() bool { return state.muxData(&state.sessions[0]).loaded })
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()
	key(state, 0, gfx.KeyEvent{Key: gfx.KeyEnter})
	if len(world.conns) != 2 {
		t.Fatalf("Enter did not dial again")
	}
	again := world.conns[1]
	again.mu.Lock()
	again.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("main\t1\t0\t1765242000\tbash\nbuild\t2\t0\t1765242100\tmake\n"), nil
	}
	again.mu.Unlock()
	again.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	waitUntil(t, state, "the list after reconnecting", func() bool {
		return len(state.muxData(&state.sessions[0]).sessions) == 2
	})
}
