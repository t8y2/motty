package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"motty/internal/muxsession"
	"motty/internal/sshconn"
)

// Tabs the multiplexer panel opens come back when their connection drops: they
// attach again to the same session, on the tab they were opened from.

// muxAnswer is how the list command answers when the program listed its
// sessions and exited cleanly.
func muxAnswer(sessions string) []byte {
	return []byte(sessions + "\nmotty:status 0\n")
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

// muxShellConfigs waits for the shell a tab opens on conn and returns the
// shells conn was asked for.
func muxShellConfigs(t *testing.T, conn *fakeConn) []sshconn.ShellConfig {
	t.Helper()
	conn.shell(t)
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return append([]sshconn.ShellConfig(nil), conn.configs...)
}
