//go:build darwin || windows || linux

package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/muxsession"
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

// muxAnswer is how the list command answers when the program listed its
// sessions and exited cleanly.
func muxAnswer(sessions string) []byte {
	return []byte(sessions + "\nmotty:status 0\n")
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
		return muxAnswer("main\t1\t0\t1765242000\tbash\n"), nil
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
		return muxAnswer("main\t1\t0\t1765242000\tbash\n"), nil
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
		return muxAnswer("main\t1\t0\t1765242000\tbash\nbuild\t2\t0\t1765242100\tmake\n"), nil
	}
	again.mu.Unlock()
	again.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	state.Wake()
	waitUntil(t, state, "the list after reconnecting", func() bool {
		return len(state.muxData(&state.sessions[0]).sessions) == 2
	})
}

// muxSharedHost connects a host that can lend its connection, as the real one
// does, with the panel open and its tmux answering listing.
func muxSharedHost(t *testing.T, listing *string) (*State, *sharingWorld, *Session) {
	t.Helper()
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.mux.open = true
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(*listing), nil }
	original.mu.Unlock()
	state.refreshMux(source)
	waitUntil(t, state, "the first list", func() bool { return state.muxData(source).loaded && !state.muxData(source).loading })
	return state, world, source
}

const muxTwoSessions = "a\t1\t0\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n"

// A session ended from another terminal is still on the list this one read
// before. Opening it must not leave a tab whose attach failed at once and that
// can never be used again: the host is asked first, and only says it is gone.
func TestOpeningAMuxSessionThatIsGoneOpensNoTab(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	listing = "b\t1\t1\t1765242000\tbash\n" // a was ended elsewhere
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the check", func() bool { return !state.muxData(source).loading })
	if len(world.shared) != 0 || len(state.sessions) != 1 {
		t.Fatalf("a tab was opened for a session that is gone: shares=%d tabs=%d", len(world.shared), len(state.sessions))
	}
	if want := fmt.Sprintf(state.messages.Mux.GoneFmt, "a"); state.status != want {
		t.Fatalf("status = %q, want %q", state.status, want)
	}
	if sessions := state.muxData(source).sessions; len(sessions) != 1 || sessions[0].Name != "b" {
		t.Fatalf("the list was not brought up to date: %+v", sessions)
	}
}

// A session the host still has opens in a new tab, as before.
func TestOpeningAMuxSessionThatIsThereOpensItsTab(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	state.Wake()
	if configs := world.shared[0].configs; len(configs) != 1 || !strings.Contains(configs[0].Command, "attach-session") {
		t.Fatalf("the tab did not attach: %+v", configs)
	}
}

// Showing another terminal of the host reads its list again: the one kept for
// the host may have been read before a session ended.
func TestSwitchingTerminalsRereadsTheMuxList(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	if err := state.openContainerTab(source.ID, "other", "bash"); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	other, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the list for the new tab", func() bool { return !state.muxData(other).loading })
	_ = world
	listing = "b\t1\t1\t1765242000\tbash\n"
	state.ActivatePane(source.ID)
	waitUntil(t, state, "the list after switching back", func() bool {
		sessions := state.muxData(source).sessions
		return len(sessions) == 1 && sessions[0].Name == "b"
	})
}

// muxTabEnded opens a tab on session name from the panel, as an attach or a
// create, ends its shell with a dropped connection, and returns the tab.
func muxTabEnded(t *testing.T, state *State, world *sharingWorld, source *Session, name string, create bool) *Session {
	t.Helper()
	shares := len(world.shared)
	state.openMuxSession(source, muxsession.Tmux, name, create)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == shares+1 })
	state.Wake()
	world.shared[shares].shell(t).end(errors.New("connection lost"))
	state.Wake()
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	if tab.ID == source.ID {
		t.Fatal("the mux tab is not in front")
	}
	return tab
}

// A multiplexer session outlives the connection its tab was opened on: when
// that connection drops (a laptop's lock screen, a network change), the tab says
// Enter connects again, as a shell tab does. Enter attaches to the same session
// on the tab it was opened from, as the tab did when it opened, so the host is
// not logged in to again; it attaches even to a session the tab created, so a
// session that is gone is not replaced by an empty one of the same name.
func TestAnEndedMuxTabReconnectsAndAttachesAgain(t *testing.T) {
	for _, create := range []bool{false, true} {
		listing := muxTwoSessions
		state, world, source := muxSharedHost(t, &listing)
		tab := muxTabEnded(t, state, world, source, "a", create)
		if screen := tab.term.screen.Text(); !strings.Contains(screen, state.reconnectHint()) {
			t.Fatalf("create=%v: ended mux tab says %q, want Enter to connect again", create, screen)
		}
		if !state.canReconnect(tab) {
			t.Fatalf("create=%v: an ended mux tab cannot be connected again", create)
		}
		dials, shares := len(world.conns), len(world.shared)
		state.reconnect(tab)
		muxChecked(t, state, tab.ID)
		if len(world.conns) != dials || len(world.shared) != shares+1 {
			t.Fatalf("create=%v: reconnecting dialed %d and borrowed %d, want to borrow the source once",
				create, len(world.conns)-dials, len(world.shared)-shares)
		}
		configs := muxShellConfigs(t, world.shared[shares])
		if attach := muxsession.Tmux.AttachCommand("a"); len(configs) != 1 || configs[0].Command != attach {
			t.Fatalf("create=%v: the reconnected tab ran %+v, want the attach %q", create, configs, attach)
		}
	}
}

// muxChecked waits until a tab attaching again has heard from the host whether
// its session is still there.
func muxChecked(t *testing.T, state *State, id uint32) {
	t.Helper()
	waitUntil(t, state, "the session check", func() bool {
		tab, ok := state.sessionByIDPointer(id)
		return ok && !tab.muxChecking
	})
	state.Wake()
}

// A session ended while its tab was away (from another terminal, or by the host
// restarting) is looked for before the tab attaches again: the tab says it is
// gone instead of an attach that fails, nothing is dialed or borrowed for it,
// and no automatic retry follows. Enter still looks again.
func TestAMuxTabWhoseSessionIsGoneSaysSoInsteadOfAttaching(t *testing.T) {
	t.Run("enter", func(t *testing.T) {
		listing := muxTwoSessions
		state, world, source := muxSharedHost(t, &listing)
		tab := muxTabEnded(t, state, world, source, "a", false)
		listing = "b\t1\t1\t1765242000\tbash\n" // a was ended elsewhere
		dials, shares := len(world.conns), len(world.shared)
		state.reconnect(tab)
		muxChecked(t, state, tab.ID)
		muxGoneTab(t, state, tab.ID, len(world.conns)-dials, len(world.shared)-shares)
	})
	t.Run("automatic", func(t *testing.T) {
		state, world, _, original, now, _ := muxReconnectingHost(t)
		tab, _ := state.sessionByIDPointer(state.activeSessionID)
		original.mu.Lock()
		original.runCommand = func(context.Context, string, int) ([]byte, error) {
			return muxAnswer("b\t1\t1\t1765242000\tbash\n"), nil
		}
		original.mu.Unlock()
		disconnectEstablished(world.shared[0], state)
		dials, shares := len(world.conns), len(world.shared)
		*now += time.Minute
		state.Wake()
		muxChecked(t, state, tab.ID)
		muxGoneTab(t, state, tab.ID, len(world.conns)-dials, len(world.shared)-shares)
	})
}

// The tmux list names every character outside ASCII "_" when the host's
// command runs with no UTF-8 locale: a session whose name has such characters
// missing from it is not taken to be gone, and the tab attaches.
func TestAMuxTabWithANonASCIINameIsNotTakenToBeGone(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	tab := muxTabEnded(t, state, world, source, "开发", true)
	listing = "__\t1\t0\t1765242000\tbash\n"
	shares := len(world.shared)
	state.reconnect(tab)
	muxChecked(t, state, tab.ID)
	if len(world.shared) != shares+1 {
		t.Fatal("a session listed under a mangled name was taken to be gone")
	}
}

// blockMuxList makes conn's list command wait for the returned channel, which
// hands it the answer.
func blockMuxList(conn *fakeConn) chan string {
	answers := make(chan string)
	conn.mu.Lock()
	conn.runCommand = func(context.Context, string, int) ([]byte, error) {
		answer, ok := <-answers
		if !ok {
			return nil, errors.New("connection lost")
		}
		return muxAnswer(answer), nil
	}
	conn.mu.Unlock()
	return answers
}

// A rename that lands while the host is asked for the session does not leave
// the tab ended: it is looked for under its new name and attached.
func TestAMuxTabRenamedWhileItIsCheckedAttachesUnderItsNewName(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	answers := blockMuxList(world.conns[0])
	shares := len(world.shared)
	state.reconnect(tab)
	state.renameMuxTabs(muxKeyOf(source), muxsession.Tmux, "a", "build")
	renamed := "build\t1\t0\t1765242000\tbash\n"
	answers <- renamed
	go func() { answers <- renamed }() // the look under the new name
	waitUntil(t, state, "the attach", func() bool { return len(world.shared) == shares+1 })
	if configs := muxShellConfigs(t, world.shared[shares]); configs[0].Command != muxsession.Tmux.AttachCommand("build") {
		t.Fatalf("the renamed tab ran %q", configs[0].Command)
	}
}

// An automatic retry whose source tab drops while the host is asked for the
// session waits for that tab to come back instead of logging in on its own.
func TestAMuxTabWhoseSourceDropsWhileItIsCheckedWaitsForIt(t *testing.T) {
	state, world, _, original, now, _ := muxReconnectingHost(t)
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	tabID := tab.ID
	answers := blockMuxList(original)
	disconnectEstablished(world.shared[0], state)
	*now += time.Minute
	state.Wake()
	if tab, _ = state.sessionByIDPointer(tabID); !tab.muxChecking {
		t.Fatal("the automatic retry did not look for the session")
	}
	disconnectEstablished(original, state)
	close(answers)
	muxChecked(t, state, tabID)
	if tab, _ = state.sessionByIDPointer(tabID); !tab.reconnectPending || len(world.conns) != 1 {
		t.Fatalf("pending=%v dials=%d: want the tab to wait for its source", tab.reconnectPending, len(world.conns))
	}
}

// Automatic reconnect turned off while the host is asked for the session stops
// the retry that was under way: the tab waits for Enter.
func TestAMuxTabDoesNotDialWhenReconnectIsTurnedOffWhileItIsChecked(t *testing.T) {
	state, world, _, original, now, _ := muxReconnectingHost(t)
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	answers := blockMuxList(original)
	disconnectEstablished(world.shared[0], state)
	*now += time.Minute
	state.Wake()
	shares := len(world.shared)
	state.connectionReconnect = reconnectOff
	answers <- muxTwoSessions
	muxChecked(t, state, tab.ID)
	if len(world.shared) != shares || len(world.conns) != 1 {
		t.Fatal("the tab dialed after automatic reconnect was turned off")
	}
	if tab, _ = state.sessionByIDPointer(tab.ID); !state.canReconnect(tab) {
		t.Fatal("the tab no longer offers Enter")
	}
}

// A list that holds no session at all may come from a server the session is not
// on (no server answers where the list looked): it says nothing, and the tab
// attaches.
func TestAnEmptyMuxListDoesNotSayASessionIsGone(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	listing = ""
	shares := len(world.shared)
	state.reconnect(tab)
	muxChecked(t, state, tab.ID)
	if len(world.shared) != shares+1 {
		t.Fatal("an empty list was taken to say the session is gone")
	}
}

// A source whose connection died without saying so yet answers no list: the
// look gives up after a short while and the tab attaches, as it would have
// without it, instead of waiting out the panel's long timeout.
func TestAMuxTabAttachesWhenTheSessionCheckGetsNoAnswer(t *testing.T) {
	previous := muxCheckTimeout
	muxCheckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { muxCheckTimeout = previous })
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	world.conns[0].mu.Lock()
	world.conns[0].runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	world.conns[0].mu.Unlock()
	shares := len(world.shared)
	state.reconnect(tab)
	waitUntil(t, state, "the attach", func() bool { return len(world.shared) == shares+1 })
}

func muxGoneTab(t *testing.T, state *State, id uint32, dialed, borrowed int) {
	t.Helper()
	tab, _ := state.sessionByIDPointer(id)
	screen := tab.term.screen.Text()
	if dialed != 0 || borrowed != 0 {
		t.Fatalf("a tab whose session is gone dialed %d and borrowed %d", dialed, borrowed)
	}
	if !strings.Contains(screen, fmt.Sprintf(state.messages.Mux.ReattachGoneFmt, "a")) || !strings.HasSuffix(strings.TrimRight(screen, "\n "), state.endedHint(tab)) {
		t.Fatalf("a tab whose session is gone says %q", screen)
	}
	if tab.reconnectPending {
		t.Fatal("a tab whose session is gone retries on its own")
	}
	// A list can be wrong (a rename under way, another server socket): Enter
	// still looks again.
	if !state.canReconnect(tab) {
		t.Fatal("a tab whose session is gone no longer answers Enter")
	}
}

// A session the program named itself cannot be found again: attaching would
// fail and creating would leave the old one behind on the host, so its tab is
// not dialed again.
func TestAnEndedUnnamedMuxTabDoesNotOfferEnterToReconnect(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	tab := muxTabEnded(t, state, world, source, "", true)
	if strings.Contains(tab.term.screen.Text(), state.reconnectHint()) || state.canReconnect(tab) {
		t.Fatal("an ended tab on an unnamed session offers to connect again")
	}
}

// A rename in the panel follows into the tabs attached to the session, so a
// tab that attaches again finds it under its new name.
func TestAMuxTabAttachesAgainUnderTheNameThePanelGaveIt(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	state.ActivatePane(source.ID)
	state.openMuxRenameForm(source, muxsession.Session{Name: "a"})
	state.form.set(0, "build")
	state.submitForm()
	listing = "build\t1\t0\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n"
	waitUntil(t, state, "the rename", func() bool {
		tab, _ = state.sessionByIDPointer(tab.ID)
		return tab.muxName == "build"
	})
	shares := len(world.shared)
	state.reconnect(tab)
	muxChecked(t, state, tab.ID)
	if len(world.shared) != shares+1 {
		t.Fatal("the renamed tab did not attach again")
	}
	if configs := muxShellConfigs(t, world.shared[shares]); configs[0].Command != muxsession.Tmux.AttachCommand("build") {
		t.Fatalf("the renamed tab ran %q", configs[0].Command)
	}
}

// muxReconnectingHost is muxSharedHost with automatic reconnect on and a clock
// the test moves.
func muxReconnectingHost(t *testing.T) (*State, *sharingWorld, *Session, *fakeConn, *time.Duration, *[]time.Duration) {
	t.Helper()
	world, options := newSharingWorld(t)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	// Timers are recorded, never fired: the test moves the clock and wakes.
	var timers []time.Duration
	options.PostAfter = func(delay time.Duration, _ func()) func() {
		timers = append(timers, delay)
		return func() {}
	}
	state := newTestState(t, options)
	state.connectionReconnect = reconnectThree
	state.mux.open = true
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	original.mu.Unlock()
	state.refreshMux(source)
	waitUntil(t, state, "the first list", func() bool { return state.muxData(source).loaded && !state.muxData(source).loading })
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	state.Wake()
	world.shared[0].shell(t)
	return state, world, source, original, &now, &timers
}

// With automatic reconnect on, a dropped connection takes the source tab and
// its mux tabs down together. The source tab dials again, with the one login
// the host needs; the mux tab waits for it, spending none of its tries, and
// attaches again on it once it is back.
func TestAMuxTabWhoseConnectionDropsComesBackWithItsSourceTab(t *testing.T) {
	state, world, source, original, now, timers := muxReconnectingHost(t)
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	tabID, sourceID := tab.ID, source.ID
	// One transport: both drop in the same moment.
	for _, conn := range []*fakeConn{world.shared[0], original} {
		conn.set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseClosed
			status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network lost"))
		})
	}
	state.Wake()
	source, _ = state.sessionByIDPointer(sourceID)
	tab, _ = state.sessionByIDPointer(tabID)
	if !source.reconnectPending || !tab.reconnectPending {
		t.Fatalf("source pending=%v, mux tab pending=%v: want both to come back", source.reconnectPending, tab.reconnectPending)
	}
	*timers = nil
	for range 5 {
		*now += time.Minute
		state.Wake()
	}
	if len(world.conns) != 2 || len(world.shared) != 1 {
		t.Fatalf("dials=%d borrows=%d while the source came back, want the source's one dial", len(world.conns), len(world.shared))
	}
	if tab, _ = state.sessionByIDPointer(tabID); !tab.reconnectPending || tab.reconnectAttempt != 1 {
		t.Fatalf("waiting mux tab: pending=%v attempt=%d, want it to wait without spending tries", tab.reconnectPending, tab.reconnectAttempt)
	}
	if !slices.Contains(*timers, reconnectMuxSourceWait) {
		t.Fatalf("timers %v: a waiting mux tab set none of its own, and a hidden window would never look again", *timers)
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	world.conns[1].shell(t)
	*now += time.Minute
	state.Wake()
	muxChecked(t, state, tabID)
	if len(world.conns) != 2 || len(world.shared) != 2 {
		t.Fatalf("after the source came back: dials=%d borrows=%d, want the mux tab to borrow it", len(world.conns), len(world.shared))
	}
	if configs := muxShellConfigs(t, world.shared[1]); configs[0].Command != muxsession.Tmux.AttachCommand("a") {
		t.Fatalf("the mux tab ran %q", configs[0].Command)
	}
}

// Leaving a session on purpose (a detach, or Disconnect on the tab) ends the
// tab's channel without a dropped connection: the tab stays ended until Enter,
// as a shell tab that exits does, instead of attaching again at once.
func TestADetachedMuxTabDoesNotAttachAgainOnItsOwn(t *testing.T) {
	state, world, _, _, now, _ := muxReconnectingHost(t)
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	world.shared[0].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	for range 3 {
		*now += time.Minute
		state.Wake()
	}
	if tab, _ = state.sessionByIDPointer(tab.ID); tab.reconnectPending || len(world.shared) != 1 || len(world.conns) != 1 {
		t.Fatalf("a detached mux tab came back on its own: pending=%v borrows=%d dials=%d", tab.reconnectPending, len(world.shared), len(world.conns))
	}
}

// A container's shell ends with its exec, and the host has nothing to attach
// it to again: its tab never dials again, so it does not offer Enter, which
// would do nothing.
func TestAnEndedContainerTabDoesNotOfferEnterToReconnect(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	if err := state.openContainerTab(source.ID, "web", "docker exec -it web sh"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	state.Wake()
	world.shared[0].shell(t).end(&exitStatus{1})
	state.Wake()
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	screen := tab.term.screen.Text()
	if strings.Contains(screen, state.reconnectHint()) || !strings.Contains(screen, state.endedHint(tab)) || state.endedHint(tab) == state.reconnectHint() {
		t.Fatalf("ended container tab says %q", screen)
	}
	if state.canReconnect(tab) {
		t.Fatal("an ended container tab offers to connect again")
	}
}

// A listing that failed says nothing about the sessions it does not hold: the
// session is opened, and the attach says for itself whether it is there.
func TestAFailedMuxListDoesNotSayASessionIsGone(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	original := world.conns[0]
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("\nmotty:status 1\nmotty:stderr error connecting to /tmp/tmux-1000/default (Permission denied)\n"), nil
	}
	original.mu.Unlock()
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	data := state.muxData(source)
	if len(data.sessions) != 2 || !strings.Contains(data.err, "Permission denied") {
		t.Fatalf("a failed list replaced the one on show: sessions=%+v err=%q", data.sessions, data.err)
	}
}

// tmux says it has no server when it has no sessions, with an error status:
// that empty list is one the host vouches for.
func TestATmuxWithNoServerSaysASessionIsGone(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	original := world.conns[0]
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("\nmotty:status 1\nmotty:stderr no server running on /tmp/tmux-1000/default\n"), nil
	}
	original.mu.Unlock()
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the check", func() bool { return !state.muxData(source).loading })
	if len(world.shared) != 0 {
		t.Fatalf("a tab was opened on a host with no tmux server: shares=%d", len(world.shared))
	}
	if data := state.muxData(source); len(data.sessions) != 0 || data.err != "" {
		t.Fatalf("an empty list does not show as empty: sessions=%+v err=%q", data.sessions, data.err)
	}
}

// Switching terminals while a list is on its way must not let that older list
// stand as the current one: a fresh read follows it, and the list on show
// stays on show meanwhile.
func TestAMuxListGoneStaleWhileOnItsWayIsReadAgain(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	original := world.conns[0]
	release := make(chan struct{})
	var calls int
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) {
		original.mu.Lock()
		calls++
		first := calls == 1
		original.mu.Unlock()
		if first {
			<-release // read before the session below ended
			return muxAnswer(muxTwoSessions), nil
		}
		return muxAnswer("b\t1\t1\t1765242000\tbash\n"), nil
	}
	original.mu.Unlock()
	state.refreshMux(source)
	if !state.muxData(source).loading {
		t.Fatal("no reading on its way")
	}
	state.muxTerminalSwitched()
	if data := state.muxData(source); !data.loaded || len(data.sessions) != 2 {
		t.Fatalf("the list on show was dropped while it is read again: %+v", data)
	}
	close(release)
	waitUntil(t, state, "the fresh list", func() bool {
		data := state.muxData(source)
		return !data.loading && len(data.sessions) == 1 && data.sessions[0].Name == "b"
	})
	if data := state.muxData(source); data.stale {
		t.Fatalf("the list is still stale after the fresh read: %+v", data)
	}
}

// muxListedEverywhere counts the session listings every connection of the
// world was asked to run, the shared ones included.
func muxListedEverywhere(world *sharingWorld) int {
	count := 0
	for _, fake := range append(append([]*fakeConn(nil), world.conns...), world.shared...) {
		count += muxListCalls(fake)
	}
	return count
}

// muxSettle lets every reading a step asked for start and land.
func muxSettle(t *testing.T, state *State, source *Session) {
	t.Helper()
	for range 20 {
		state.Wake()
		time.Sleep(10 * time.Millisecond)
	}
	waitUntil(t, state, "the list", func() bool { return !state.muxData(source).loading })
}

// Opening a session that is there asks the host for its list once: the check
// before the attach is the list the panel shows after it.
func TestOpeningAMuxSessionListsItOnce(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	before := muxListedEverywhere(world)
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	muxSettle(t, state, source)
	if calls := muxListedEverywhere(world) - before; calls != 1 {
		t.Fatalf("opening a session listed %d times, want 1", calls)
	}
}

// A new session is on no list yet: the list is read once its tab is open.
func TestCreatingAMuxSessionListsItOnce(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	before := muxListedEverywhere(world)
	for _, fake := range world.conns {
		fake.mu.Lock()
		fake.runCommand = func(context.Context, string, int) ([]byte, error) {
			return muxAnswer(listing + "c\t1\t1\t1765242000\tbash\n"), nil
		}
		fake.mu.Unlock()
	}
	state.openMuxSession(source, muxsession.Tmux, "c", true)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	muxSettle(t, state, source)
	if calls := muxListedEverywhere(world) - before; calls != 1 {
		t.Fatalf("creating a session listed %d times, want 1", calls)
	}
}

// A host slow to log the user in holds the list until its shell is accepted.
// The list's time limit starts after that wait, so a slow login does not use it
// up and fail a list the host answers at once.
func TestAMuxListsTimeLimitStartsOnceTheHostAcceptsTheShell(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	login := make(chan struct{})
	var accepted time.Time
	type run struct {
		early    bool
		deadline time.Time
	}
	runs := make(chan run, 8)
	original := world.conns[0]
	original.mu.Lock()
	original.commandReady = func(ctx context.Context) error {
		// As sshconn.Conn does, an accepted shell answers first.
		select {
		case <-login:
			return nil
		default:
		}
		select {
		case <-login:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	original.runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		early := true
		select {
		case <-login:
			early = false
		default:
		}
		deadline, _ := ctx.Deadline()
		select {
		case runs <- run{early, deadline}:
		default:
		}
		return muxAnswer(listing), nil
	}
	original.mu.Unlock()
	state.muxData(source).stale = true
	state.syncMux()
	time.Sleep(100 * time.Millisecond)
	accepted = time.Now()
	close(login)
	var ran run
	waitUntil(t, state, "the list", func() bool {
		select {
		case ran = <-runs:
			return true
		default:
			return false
		}
	})
	if ran.early {
		t.Fatal("the list started its time limit before the shell was accepted")
	}
	if left := ran.deadline.Sub(accepted); left < remoteTimeout-time.Second {
		t.Fatalf("the list had %v left once the shell was accepted, want about %v", left, remoteTimeout)
	}
}

// A terminal whose host has not accepted its shell yet waits for it without
// holding the host's list: another terminal on the host may read it
// meanwhile, and refreshing again adds no second wait.
func TestAMuxListWaitingForTheLoginHoldsNotTheHostsList(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	login := make(chan struct{})
	waits := 0
	original := world.conns[0]
	original.mu.Lock()
	original.commandReady = func(ctx context.Context) error {
		// As sshconn.Conn does, an accepted shell answers first.
		select {
		case <-login:
			return nil
		default:
		}
		if ctx.Err() == nil {
			original.mu.Lock()
			waits++
			original.mu.Unlock()
		}
		select {
		case <-login:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	original.mu.Unlock()
	state.muxData(source).stale = true
	state.syncMux()
	state.refreshMux(source)
	waitUntil(t, state, "the wait to start", func() bool {
		original.mu.Lock()
		defer original.mu.Unlock()
		return waits == 1
	})
	if state.muxData(source).loading {
		t.Fatal("a list waiting for the host's login holds the host's list")
	}
	if _, ok := state.mux.loggingIn[source.ID]; !ok {
		t.Fatal("the list is not waiting for the login")
	}
	if !state.muxAwaitingLogin(source) {
		t.Fatal("the panel does not show the list waiting for the login as loading")
	}
	close(login)
	waitUntil(t, state, "the list once the shell is accepted", func() bool {
		_, waiting := state.mux.loggingIn[source.ID]
		return !waiting && state.muxData(source).loaded && !state.muxData(source).loading
	})
	original.mu.Lock()
	n := waits
	original.mu.Unlock()
	if n != 1 {
		t.Fatalf("the login was waited on %d times, want once", n)
	}
}

// Opening a listed session checks the list without waiting for the host's
// login: the check keeps the list's own time limit, and the click is answered
// within it.
func TestOpeningAMuxSessionDoesNotWaitForTheLogin(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	original := world.conns[0]
	original.mu.Lock()
	original.commandReady = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	original.mu.Unlock()
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the check", func() bool { return !state.muxData(source).loading })
	if len(state.sessions) != 2 {
		t.Fatalf("tabs = %d after the check, want the attached one opened", len(state.sessions))
	}
}

// A host that never accepts the shell does not leave the list loading for
// ever: once the wait is over, the list is read, and fails with its own error,
// without a second wait.
func TestAMuxListWhoseLoginNeverComesIsReadAfterTheWait(t *testing.T) {
	previous := muxLoginWait
	muxLoginWait = 50 * time.Millisecond
	t.Cleanup(func() { muxLoginWait = previous })
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	waits := 0
	original := world.conns[0]
	original.mu.Lock()
	original.commandReady = func(ctx context.Context) error {
		if ctx.Err() == nil {
			original.mu.Lock()
			waits++
			original.mu.Unlock()
		}
		<-ctx.Done()
		return ctx.Err()
	}
	original.runCommand = func(context.Context, string, int) ([]byte, error) {
		return nil, errors.New("shell never accepted")
	}
	original.mu.Unlock()
	state.muxData(source).stale = true
	state.syncMux()
	waitUntil(t, state, "the list's error", func() bool { return state.muxData(source).err != "" })
	// Asked again, the list reads at once: the wait is over for this
	// connection.
	state.muxData(source).err = ""
	state.refreshMux(source)
	if !state.muxData(source).loading {
		t.Fatal("a list whose login wait is over waited again")
	}
	waitUntil(t, state, "the list's error again", func() bool { return state.muxData(source).err != "" })
	time.Sleep(3 * muxLoginWait)
	original.mu.Lock()
	n := waits
	original.mu.Unlock()
	if n != 1 {
		t.Fatalf("the login was waited on %d times, want once", n)
	}
}

// A wait that ends after the panel was closed lists nothing, even when the
// terminal was dialed again in place and its new shell is accepted.
func TestAMuxLoginWaitEndingAfterThePanelClosedListsNothing(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	login := make(chan struct{})
	original := world.conns[0]
	original.mu.Lock()
	original.commandReady = func(ctx context.Context) error {
		select {
		case <-login:
			return nil
		default:
		}
		select {
		case <-login:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	original.mu.Unlock()
	state.muxData(source).stale = true
	state.syncMux()
	if _, ok := state.mux.loggingIn[source.ID]; !ok {
		t.Fatal("the list is not waiting for the login")
	}
	ran := make(chan struct{}, 4)
	redialed := &fakeConn{runCommand: func(context.Context, string, int) ([]byte, error) {
		ran <- struct{}{}
		return muxAnswer(listing), nil
	}}
	original.mu.Lock()
	redialed.status = original.status
	original.mu.Unlock()
	source.conn = redialed
	state.mux.open = false
	close(login)
	for range 50 {
		time.Sleep(2 * time.Millisecond)
		state.Wake()
	}
	select {
	case <-ran:
		t.Fatal("a list ran with the panel closed")
	default:
	}
	if !state.muxData(source).stale {
		t.Fatal("the list was not marked stale for when the panel opens")
	}
}

// A terminal dialed again in place while its list waits for the old
// connection's login waits for the new connection's: the old wait ending reads
// nothing, so the list does not run before the new shell is accepted.
func TestAMuxListWaitsForTheLoginOfARedialedConnection(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	gated := func(conn *fakeConn, login chan struct{}) {
		conn.mu.Lock()
		conn.commandReady = func(ctx context.Context) error {
			select {
			case <-login:
				return nil
			default:
			}
			select {
			case <-login:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		conn.mu.Unlock()
	}
	oldLogin, newLogin := make(chan struct{}), make(chan struct{})
	gated(world.conns[0], oldLogin)
	state.muxData(source).stale = true
	state.syncMux()
	if _, ok := state.mux.loggingIn[source.ID]; !ok {
		t.Fatal("the list is not waiting for the first login")
	}
	early := make(chan bool, 8)
	redialed := &fakeConn{runCommand: func(context.Context, string, int) ([]byte, error) {
		select {
		case <-newLogin:
			early <- false
		default:
			early <- true
		}
		return muxAnswer(listing), nil
	}}
	gated(redialed, newLogin)
	world.conns[0].mu.Lock()
	redialed.status = world.conns[0].status
	world.conns[0].mu.Unlock()
	source.conn = redialed
	state.refreshMux(source)
	if waiting := state.mux.loggingIn[source.ID]; waiting != muxCommandGate(redialed) {
		t.Fatal("the redialed connection's login is not waited for")
	}
	close(oldLogin)
	for range 25 {
		time.Sleep(2 * time.Millisecond)
		state.Wake()
	}
	select {
	case <-early:
		t.Fatal("the list ran when the old connection's login ended")
	default:
	}
	close(newLogin)
	waitUntil(t, state, "the list on the redialed connection", func() bool {
		select {
		case wasEarly := <-early:
			if wasEarly {
				t.Fatal("the list ran before the redialed connection's shell was accepted")
			}
			return true
		default:
			return false
		}
	})
}

// A closed terminal's login waits, and those of connections it has since
// replaced, are forgotten: the connections they name are not held on to.
func TestMuxLoginWaitsDoNotHoldClosedConnections(t *testing.T) {
	listing := muxTwoSessions
	state, _, source := muxSharedHost(t, &listing)
	original, _ := muxRunner(source).(muxCommandGate)
	conn := source.conn
	state.mux.waitedLogin = map[uint32]muxCommandGate{source.ID: original, 9999: original}
	state.mux.loggingIn = map[uint32]muxCommandGate{9998: original}
	state.pruneMuxLogins()
	if len(state.mux.loggingIn) != 0 || len(state.mux.waitedLogin) != 1 {
		t.Fatalf("waits of gone terminals kept: loggingIn=%d waitedLogin=%d", len(state.mux.loggingIn), len(state.mux.waitedLogin))
	}
	source.conn = &fakeConn{}
	state.pruneMuxLogins()
	if len(state.mux.waitedLogin) != 0 {
		t.Fatal("the wait on a replaced connection was kept")
	}
	source.conn = conn
	state.mux.waitedLogin[source.ID] = original
	state.closeSession(source.ID)
	if len(state.mux.waitedLogin) != 0 {
		t.Fatal("a closed terminal's wait was kept")
	}
}

// A tmux session opened from the panel runs on the host, so a picture pasted
// in it is uploaded and its path typed, as in the host's own shell; a program
// there that reads the clipboard itself would find none over SSH. A
// container's tab still declines: its shell cannot see the host's files.
func TestAPictureCanBePastedInAMuxTabButNotAContainerTab(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	state.Wake()
	mux, _ := state.sessionByIDPointer(state.activeSessionID)
	if mux.ID == source.ID || mux.containerCommand == "" {
		t.Fatalf("the mux tab is not a command tab: %+v", mux.containerCommand)
	}
	mux.phase = sshconn.PhaseConnected
	if !state.canPasteImage(mux) {
		t.Fatal("a mux tab declined a pasted picture")
	}
	if err := state.openContainerTab(source.ID, "web", "docker exec -it web sh"); err != nil {
		t.Fatal(err)
	}
	state.Wake()
	container, _ := state.sessionByIDPointer(state.activeSessionID)
	if container.ID == mux.ID || container.ID == source.ID {
		t.Fatal("the container tab did not open")
	}
	container.phase = sshconn.PhaseConnected
	if state.canPasteImage(container) {
		t.Fatal("a container tab took a picture its shell cannot reach")
	}
}

// muxShellConfigs waits for the shell a tab opens on conn and returns the
// shells conn was asked for.
func muxShellConfigs(t *testing.T, conn *fakeConn) []sshconn.ShellConfig {
	t.Helper()
	conn.shell(t)
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return append([]sshconn.ShellConfig(nil), conn.configs...)
}
