package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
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

// muxListing is the sessions the fake tmux lists. The list is read by commands
// that run on their own goroutines while a test changes it.
type muxListing struct {
	mu   sync.Mutex
	text string
}

func newMuxListing(text string) *muxListing { return &muxListing{text: text} }

func (l *muxListing) get() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text
}

func (l *muxListing) set(text string) {
	l.mu.Lock()
	l.text = text
	l.mu.Unlock()
}

// muxSharedHost connects a host that can lend its connection, as the real one
// does, with the panel open and its tmux answering listing.
func muxSharedHost(t *testing.T, listing *muxListing) (*State, *sharingWorld, *Session) {
	t.Helper()
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.mux.open = true
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(listing.get()), nil }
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
		listing := newMuxListing(muxTwoSessions)
		state, world, source := muxSharedHost(t, listing)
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
		listing := newMuxListing(muxTwoSessions)
		state, world, source := muxSharedHost(t, listing)
		tab := muxTabEnded(t, state, world, source, "a", false)
		listing.set("b\t1\t1\t1765242000\tbash\n") // a was ended elsewhere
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
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	tab := muxTabEnded(t, state, world, source, "开发", true)
	listing.set("__\t1\t0\t1765242000\tbash\n")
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
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	answers := blockMuxList(world.conns[0])
	shares := len(world.shared)
	state.reconnect(tab)
	state.renameMuxTabs(muxSharedKeyOf(source), muxsession.Tmux, "a", "build")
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

// A host that restarted has no tmux server, and tmux says so instead of
// listing: the session is gone, and the tab says so instead of attaching.
func TestAMuxTabSaysItsSessionIsGoneWhenTmuxHasNoServer(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	world.conns[0].mu.Lock()
	world.conns[0].runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("\nmotty:status 1\nmotty:stderr no server running on /tmp/tmux-1000/default\n"), nil
	}
	world.conns[0].mu.Unlock()
	dials, shares := len(world.conns), len(world.shared)
	state.reconnect(tab)
	muxChecked(t, state, tab.ID)
	muxGoneTab(t, state, tab.ID, len(world.conns)-dials, len(world.shared)-shares)
}

// muxSourceClosed ends a mux tab on session a, closes the tab it was opened
// from, and has the host list sessions: the tab can borrow nothing, so it dials
// on its own and must look for its session on the connection it gets.
func muxSourceClosed(t *testing.T, sessions string) (*State, *sharingWorld, *Session, *fakeConn) {
	t.Helper()
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	tabID := muxTabEnded(t, state, world, source, "a", false).ID
	state.closeSession(source.ID)
	tab, _ := state.sessionByIDPointer(tabID)
	dials := len(world.conns)
	state.reconnect(tab)
	if len(world.conns) != dials+1 {
		t.Fatalf("a tab with no source dialed %d times, want once", len(world.conns)-dials)
	}
	own := world.conns[dials]
	own.mu.Lock()
	own.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(sessions), nil }
	own.mu.Unlock()
	own.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	muxChecked(t, state, tab.ID)
	tab, _ = state.sessionByIDPointer(tab.ID)
	return state, world, tab, own
}

func TestAMuxTabWithNoSourceLooksForItsSessionOnItsOwnConnection(t *testing.T) {
	t.Run("gone", func(t *testing.T) {
		state, _, tab, own := muxSourceClosed(t, "b\t1\t1\t1765242000\tbash\n")
		own.mu.Lock()
		shells, canceled := len(own.shells), own.canceled
		own.mu.Unlock()
		if shells != 0 || canceled == 0 {
			t.Fatalf("shells=%d canceled=%d: a tab whose session is gone attached, or kept its connection", shells, canceled)
		}
		if !strings.Contains(tab.term.screen.Text(), fmt.Sprintf(state.messages.Mux.ReattachGoneFmt, "a")) {
			t.Fatalf("the tab says %q", tab.term.screen.Text())
		}
		if tab.reconnectPending || !state.canReconnect(tab) {
			t.Fatalf("pending=%v canReconnect=%v: want no retry of its own, and Enter still to work", tab.reconnectPending, state.canReconnect(tab))
		}
	})
	t.Run("there", func(t *testing.T) {
		_, _, _, own := muxSourceClosed(t, muxTwoSessions)
		if configs := muxShellConfigs(t, own); configs[0].Command != muxsession.Tmux.AttachCommand("a") {
			t.Fatalf("the tab ran %q", configs[0].Command)
		}
	})
}

// A source whose connection died without saying so yet answers no list: the
// look gives up after a short while and the tab attaches, as it would have
// without it, instead of waiting out the panel's long timeout.
func TestAMuxTabAttachesWhenTheSessionCheckGetsNoAnswer(t *testing.T) {
	previous := muxCheckTimeout
	muxCheckTimeout = 50 * time.Millisecond
	t.Cleanup(func() { muxCheckTimeout = previous })
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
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
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	tab := muxTabEnded(t, state, world, source, "", true)
	if strings.Contains(tab.term.screen.Text(), state.reconnectHint()) || state.canReconnect(tab) {
		t.Fatal("an ended tab on an unnamed session offers to connect again")
	}
}

// A rename in the panel follows into the tabs attached to the session, so a
// tab that attaches again finds it under its new name.
func TestAMuxTabAttachesAgainUnderTheNameThePanelGaveIt(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	tab := muxTabEnded(t, state, world, source, "a", false)
	state.ActivatePane(source.ID)
	state.openMuxRenameForm(source, muxsession.Session{Name: "a"})
	state.form.set(0, "build")
	state.submitForm()
	listing.set("build\t1\t0\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n")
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
	for range 5 { // within muxSourceWaitLimit
		*now += 5 * time.Second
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
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	if err := state.openContainerTab(source.ID, sftpContainerTarget{name: "web"}, "docker exec -it web sh"); err != nil {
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

// muxBothDropped drops a mux tab and its source tab together, with automatic
// reconnect on, and moves the clock until the source tab has dialed again.
func muxBothDropped(t *testing.T) (*State, *sharingWorld, uint32, *time.Duration) {
	t.Helper()
	state, world, _, original, now, _ := muxReconnectingHost(t)
	tabID := state.activeSessionID
	for _, conn := range []*fakeConn{world.shared[0], original} {
		conn.set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseClosed
			status.Err = errors.Join(sshconn.ErrDisconnected, errors.New("network lost"))
		})
	}
	state.Wake()
	for range 10 {
		if len(world.conns) == 2 {
			break
		}
		*now += 5 * time.Second
		state.Wake()
	}
	if len(world.conns) != 2 || len(world.shared) != 1 {
		t.Fatalf("dials=%d borrows=%d, want the source tab alone to dial again", len(world.conns), len(world.shared))
	}
	return state, world, tabID, now
}

// A source tab that does not come back (left at a password prompt, or failing
// to connect) keeps its mux tab waiting only so long: past the limit the tab
// dials on its own instead of looking again every second for ever.
func TestAMuxTabStopsWaitingForASourceTabThatDoesNotComeBack(t *testing.T) {
	state, world, tabID, now := muxBothDropped(t)
	for range 10 {
		*now += 5 * time.Second
		state.Wake()
	}
	if len(world.conns) != 3 {
		t.Fatalf("dials=%d after the wait limit, want the mux tab to dial on its own", len(world.conns))
	}
	if tab, _ := state.sessionByIDPointer(tabID); tab.muxWaiting || !tab.muxCheckOnOpen {
		t.Fatalf("waiting=%v checkOnOpen=%v: want the wait over, and the session looked for on the tab's own connection", tab.muxWaiting, tab.muxCheckOnOpen)
	}
}

// Automatic reconnect turned off while a mux tab waits for its source tab ends
// the wait: nothing is to come back on its own.
func TestAMuxTabStopsWaitingWhenReconnectIsTurnedOff(t *testing.T) {
	state, _, tabID, now := muxBothDropped(t)
	if tab, _ := state.sessionByIDPointer(tabID); !tab.reconnectPending {
		t.Fatal("the mux tab is not waiting for its source")
	}
	state.connectionReconnect = reconnectOff
	*now += 5 * time.Second
	state.Wake()
	if tab, _ := state.sessionByIDPointer(tabID); tab.reconnectPending {
		t.Fatal("the mux tab keeps waiting after automatic reconnect was turned off")
	}
}

// Enter on a mux tab whose source tab is coming back waits for it and attaches
// on it, rather than log in to the host a second time.
func TestEnterOnAMuxTabWaitsForItsSourceTabComingBack(t *testing.T) {
	state, world, tabID, now := muxBothDropped(t)
	tab, _ := state.sessionByIDPointer(tabID)
	state.cancelReconnect(tab) // its own tries are spent
	state.reconnect(tab)
	if tab, _ = state.sessionByIDPointer(tabID); len(world.conns) != 2 || len(world.shared) != 1 || !tab.reconnectPending {
		t.Fatalf("dials=%d borrows=%d pending=%v: want Enter to wait for the source tab", len(world.conns), len(world.shared), tab.reconnectPending)
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	world.conns[1].mu.Lock()
	world.conns[1].runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	world.conns[1].mu.Unlock()
	state.Wake()
	world.conns[1].shell(t)
	*now += 5 * time.Second
	state.Wake()
	muxChecked(t, state, tabID)
	if len(world.conns) != 2 || len(world.shared) != 2 {
		t.Fatalf("dials=%d borrows=%d, want the tab to attach on its source tab", len(world.conns), len(world.shared))
	}
	if configs := muxShellConfigs(t, world.shared[1]); configs[0].Command != muxsession.Tmux.AttachCommand("a") {
		t.Fatalf("the mux tab ran %q", configs[0].Command)
	}
}

// A server that refuses another shell on the borrowed connection leaves a mux
// tab to connect separately, as it does any other tab that can dial again.
func TestAMuxTabConnectsSeparatelyWhenTheBorrowedConnectionRefusesAShell(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	shares := len(world.shared)
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == shares+1 })
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	dials := len(world.conns)
	state.shellOpened(tab, nil, errors.New("administratively prohibited"))
	if tab, _ = state.sessionByIDPointer(tab.ID); len(world.conns) != dials+1 || tab.term.ended {
		t.Fatalf("dials=%d ended=%v: want the tab to connect separately", len(world.conns)-dials, tab.term.ended)
	}
}

// A mux tab ended from its menu can attach again: it says Enter reconnects.
func TestADisconnectedMuxTabOffersEnterToReconnect(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	shares := len(world.shared)
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == shares+1 })
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	state.disconnect(tab)
	if !strings.Contains(tab.term.screen.Text(), state.reconnectHint()) {
		t.Fatalf("a disconnected mux tab says %q", tab.term.screen.Text())
	}
}

// A rename made in one window reaches the mux tabs of every window, so a tab
// moved to another window does not take its session to be gone.
func TestAMuxRenameReachesTabsInOtherWindows(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, _, source := muxSharedHost(t, listing)
	group := NewGroup()
	other := &State{options: Options{Group: group}}
	// Each window numbers its hosts itself: the same host has another number
	// there, and the source's number may belong to another host.
	elsewhere := source.host
	elsewhere.CatalogID, elsewhere.Address = "other-host", "198.51.100.7"
	other.sessions = []Session{
		{ID: 900, HostID: source.HostID + 40, host: source.host, jumpPath: source.jumpPath, muxName: "a", muxKind: muxsession.Tmux},
		{ID: 901, HostID: source.HostID, host: elsewhere, muxName: "a", muxKind: muxsession.Tmux},
	}
	state.options.Group = group
	group.mu.Lock()
	group.members = append(group.members, state, other)
	group.mu.Unlock()
	state.renameMuxTabs(muxSharedKeyOf(source), muxsession.Tmux, "a", "build")
	if tab := other.sessions[0]; tab.muxName != "build" || tab.containerCommand != muxsession.Tmux.AttachCommand("build") {
		t.Fatalf("the other window's tab is on %q running %q", tab.muxName, tab.containerCommand)
	}
	if tab := other.sessions[1]; tab.muxName != "a" {
		t.Fatalf("a tab on another host with the same window number was renamed to %q", tab.muxName)
	}
}

// A tab that looks for its session on a connection of its own runs that
// command before its shell: the dial must not hold commands until a primary
// shell is accepted, or the look and the shell wait for each other.
func TestAMuxTabLookingOnItsOwnConnectionDialsWithoutAPrimaryShell(t *testing.T) {
	_, world, _, _ := muxSourceClosed(t, muxTwoSessions)
	if config := world.configs[len(world.configs)-1]; config.PrimaryShell {
		t.Fatal("the tab's own dial holds its commands for a primary shell that waits for them")
	}
	if !world.configs[0].PrimaryShell {
		t.Fatal("a terminal's own dial no longer gives its shell the login message")
	}
}

// A session the panel creates is created even when the borrowed connection
// refuses the shell and the tab connects separately: there is nothing yet to
// attach to.
func TestAMuxTabCreatingItsSessionStillCreatesOnAConnectionOfItsOwn(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	dials := len(world.conns)
	world.lentShellErr = errors.New("administratively prohibited")
	state.openMuxSession(source, muxsession.Tmux, "dev", true)
	waitUntil(t, state, "the separate dial", func() bool { return len(world.conns) == dials+1 })
	if len(world.conns) != dials+1 {
		t.Fatalf("dials=%d, want the tab to connect separately", len(world.conns)-dials)
	}
	own := world.conns[dials]
	own.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	if configs := muxShellConfigs(t, own); configs[0].Command != muxsession.Tmux.NewCommand("dev") {
		t.Fatalf("the tab ran %q, want it to create the session", configs[0].Command)
	}
}

// A tab moved to another window while it looks for its session, before its
// shell opens, looks again there and opens it: the look the window it left was
// making finds no tab to answer.
func TestAMuxTabMovedWhileItLooksForItsSessionStillOpensItsShell(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	target := newTestState(t, options)
	state.mux.open = true
	original := world.connectFirst(t, state)
	source, _ := state.sessionByIDPointer(state.activeSessionID)
	source.term.live = true
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	original.mu.Unlock()
	state.refreshMux(source)
	waitUntil(t, state, "the first list", func() bool { return state.muxData(source).loaded && !state.muxData(source).loading })
	tabID := muxTabEnded(t, state, world, source, "a", false).ID
	state.closeSession(source.ID)
	tab, _ := state.sessionByIDPointer(tabID)
	state.reconnect(tab)
	own := world.conns[len(world.conns)-1]
	answers := blockMuxList(own)
	own.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	if tab, _ = state.sessionByIDPointer(tabID); !tab.muxChecking {
		t.Fatal("the tab is not looking for its session")
	}
	payload, ok := state.detachWorkspace(state.deck.ActiveWorkspace())
	if !ok || !target.attachPayload(payload, tabDrop{kind: dropReorder}) {
		t.Fatal("the tab did not move")
	}
	movedID := target.activeSessionID
	// Every look answers from here on: the one the first window made, the one
	// made here, and the panel's.
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case answers <- muxTwoSessions:
			case <-stop:
				return
			}
		}
	}()
	muxChecked(t, target, movedID)
	if configs := muxShellConfigs(t, own); configs[0].Command != muxsession.Tmux.AttachCommand("a") {
		t.Fatalf("the moved tab ran %q", configs[0].Command)
	}
}

// A host that was never saved is named by its address and route, and a tab the
// panel opens is reached through its source tab's route without carrying it:
// once that source tab is gone, a rename still finds the tab.
func TestAMuxRenameFindsATabOnAnUnsavedHostReachedThroughAJump(t *testing.T) {
	listing := newMuxListing(muxTwoSessions)
	state, world, source := muxSharedHost(t, listing)
	source.host.CatalogID, source.HostID, source.jumpPath = "", 0, "jump.example → "+source.host.Address
	host := muxSharedKeyOf(source)
	tabID := muxTabEnded(t, state, world, source, "a", false).ID
	state.closeSession(source.ID)
	state.renameMuxTabs(host, muxsession.Tmux, "a", "build")
	if tab, _ := state.sessionByIDPointer(tabID); tab.muxName != "build" {
		t.Fatalf("the tab is still on %q after its session was renamed", tab.muxName)
	}
}

// A multiplexer session outlives the app on its host: a tab the panel opened on
// one comes back after a restart (an upgrade that reconnects every tab), still
// named for its session, and attaches to it again on the connection of the tab
// it was opened from once that one is back, as it does after a dropped
// connection. A container's shell does not outlive its exec and is not kept.
func TestAMuxTabComesBackAfterARestart(t *testing.T) {
	world, options := newSharingWorld(t)
	first := newTestState(t, options)
	first.restoreConnect = restoreConnectAll
	first.mux.open = true
	original := world.connectFirst(t, first)
	source, _ := first.sessionByIDPointer(first.activeSessionID)
	source.term.live = true
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	original.mu.Unlock()
	first.refreshMux(source)
	waitUntil(t, first, "the first list", func() bool { return first.muxData(source).loaded && !first.muxData(source).loading })
	first.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, first, "the tab", func() bool { return len(world.shared) == 1 })
	first.Wake()
	world.shared[0].shell(t)
	if err := first.openCommandTab(source, "app", "docker exec -it app sh"); err != nil {
		t.Fatal(err)
	}
	first.save()
	dials, shares := len(world.conns), len(world.shared)

	state := newTestState(t, options)
	state.Wake()
	if len(state.sessions) != 2 {
		t.Fatalf("%d tabs restored, want the shell tab and the mux tab", len(state.sessions))
	}
	restoredSource, tab := &state.sessions[0], &state.sessions[1]
	if restoredSource.muxName != "" || tab.muxName != "a" || tab.muxKind != muxsession.Tmux || tab.muxSource != restoredSource.ID ||
		tab.containerCommand != muxsession.Tmux.AttachCommand("a") || !tab.commandSeesHostFiles {
		t.Fatalf("restored mux tab: name %q kind %v source %d (want %d) command %q", tab.muxName, tab.muxKind, tab.muxSource, restoredSource.ID, tab.containerCommand)
	}
	if len(world.conns) != dials+1 || len(world.shared) != shares {
		t.Fatalf("restore dialed %d and borrowed %d, want the source tab's one dial", len(world.conns)-dials, len(world.shared)-shares)
	}
	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	back.shell(t)
	waitUntil(t, state, "the mux tab to attach", func() bool { return len(world.shared) == shares+1 })
	if len(world.conns) != dials+1 {
		t.Fatalf("the mux tab dialed on its own: %d dials", len(world.conns)-dials)
	}
	if configs := muxShellConfigs(t, world.shared[shares]); configs[0].Command != muxsession.Tmux.AttachCommand("a") {
		t.Fatalf("the restored mux tab ran %q", configs[0].Command)
	}
}

// Multiplexer tabs waiting to borrow their source tab's connection dial nothing
// of their own: however many there are, they do not use up the restore's
// connections, and every one of them attaches again.
func TestEveryRestoredMuxTabComesBackPastTheRestoreCap(t *testing.T) {
	world, options := newSharingWorld(t)
	first := newTestState(t, options)
	first.restoreConnect = restoreConnectAll
	first.mux.open = true
	original := world.connectFirst(t, first)
	source, _ := first.sessionByIDPointer(first.activeSessionID)
	source.term.live = true
	count := maxAutoRestoreConnections + 2
	var listing strings.Builder
	for index := range count {
		fmt.Fprintf(&listing, "m%d\t1\t0\t1765242000\tbash\n", index)
	}
	answer := func(context.Context, string, int) ([]byte, error) { return muxAnswer(listing.String()), nil }
	original.mu.Lock()
	original.runCommand = answer
	original.mu.Unlock()
	first.refreshMux(source)
	waitUntil(t, first, "the first list", func() bool { return first.muxData(source).loaded && !first.muxData(source).loading })
	for index := range count {
		source, _ = first.sessionByIDPointer(source.ID)
		first.openMuxSession(source, muxsession.Tmux, fmt.Sprintf("m%d", index), false)
		waitUntil(t, first, "the tab", func() bool { return len(world.shared) == index+1 })
		first.Wake()
		world.shared[index].shell(t)
	}
	first.save()
	dials, shares := len(world.conns), len(world.shared)

	state := newTestState(t, options)
	state.Wake()
	if len(world.conns) != dials+1 {
		t.Fatalf("restore dialed %d, want the source tab's one dial", len(world.conns)-dials)
	}
	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = answer
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	back.shell(t)
	waitUntil(t, state, "every mux tab to attach", func() bool { return len(world.shared) == shares+count })
	if len(world.conns) != dials+1 {
		t.Fatalf("mux tabs dialed on their own: %d dials", len(world.conns)-dials)
	}
}

// muxSavedTabs saves a connected shell tab and a tab the panel opened on its
// tmux session a, with the restore policy given, and returns what a reopened
// app reads and the dials and borrows made so far.
func muxSavedTabs(t *testing.T, policy restoreConnectPolicy) (*sharingWorld, Options, int, int) {
	t.Helper()
	world, options := newSharingWorld(t)
	first := newTestState(t, options)
	first.restoreConnect = policy
	first.mux.open = true
	original := world.connectFirst(t, first)
	source, _ := first.sessionByIDPointer(first.activeSessionID)
	source.term.live = true
	original.mu.Lock()
	original.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	original.mu.Unlock()
	first.refreshMux(source)
	waitUntil(t, first, "the first list", func() bool { return first.muxData(source).loaded && !first.muxData(source).loading })
	first.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, first, "the tab", func() bool { return len(world.shared) == 1 })
	first.Wake()
	world.shared[0].shell(t)
	first.save()
	return world, options, len(world.conns), len(world.shared)
}

// A session gone while the app was closed (the host restarted) is looked for
// before the restored tab attaches: the tab's page says it is gone, and
// nothing is borrowed or dialed for it.
func TestARestoredMuxTabWhoseSessionIsGoneSaysSo(t *testing.T) {
	world, options, dials, shares := muxSavedTabs(t, restoreConnectAll)
	state := newTestState(t, options)
	state.Wake()
	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = func(context.Context, string, int) ([]byte, error) {
		return muxAnswer("b\t1\t1\t1765242000\tbash\n"), nil
	}
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	back.shell(t)
	gone := fmt.Sprintf(state.messages.Mux.ReattachGoneFmt, "a")
	waitUntil(t, state, "the tab to say its session is gone", func() bool { return state.sessions[1].restoreNote == gone })
	if tab := &state.sessions[1]; !tab.restored || tab.reconnectPending || len(world.conns) != dials+1 || len(world.shared) != shares {
		t.Fatalf("gone tab: restored %v pending %v, dialed %d borrowed %d; want it left on its page", tab.restored, tab.reconnectPending, len(world.conns)-dials-1, len(world.shared)-shares)
	}
}

// With only the tab in front restored, a multiplexer tab in front brings back
// the tab it was opened from, in another tab, and attaches on its connection:
// the one login the host needs.
func TestARestoredMuxTabInFrontBringsItsSourceBack(t *testing.T) {
	world, options, dials, shares := muxSavedTabs(t, restoreConnectActive)
	state := newTestState(t, options)
	state.Wake()
	tab := &state.sessions[1]
	if state.activeSessionID != tab.ID {
		t.Fatalf("the mux tab is not in front")
	}
	if len(world.conns) != dials+1 {
		t.Fatalf("restore dialed %d, want the source tab's one dial", len(world.conns)-dials)
	}
	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	back.shell(t)
	waitUntil(t, state, "the mux tab to attach", func() bool { return len(world.shared) == shares+1 })
	if len(world.conns) != dials+1 {
		t.Fatalf("the mux tab dialed on its own: %d dials", len(world.conns)-dials)
	}
}

// A multiplexer tab whose source tab is not restored with it stays on its
// page: it never logs in to the host on its own, which the restore's limit on
// connections would not count.
func TestARestoredMuxTabWithoutItsSourceStaysOnItsPage(t *testing.T) {
	world, options, dials, shares := muxSavedTabs(t, restoreConnectAll)
	state := newTestState(t, options)
	state.sessions[1].muxSource = 0 // its source tab was not saved
	state.sessions[0].restored = false
	state.Wake()
	tab := &state.sessions[1]
	if !tab.restored || tab.reconnectPending || len(world.conns) != dials || len(world.shared) != shares {
		t.Fatalf("mux tab: restored %v pending %v, dialed %d borrowed %d; want it left on its page", tab.restored, tab.reconnectPending, len(world.conns)-dials, len(world.shared)-shares)
	}
}

// A restore attaches a multiplexer tab only on its source tab's connection: a
// server that refuses it one more shell there (OpenSSH's MaxSessions) ends the
// tab, and Enter connects it, rather than a login nobody asked for at startup.
func TestARestoredMuxTabRefusedAShellDoesNotLogInByItself(t *testing.T) {
	world, options, dials, shares := muxSavedTabs(t, restoreConnectAll)
	world.lentShellErr = errors.New("administratively prohibited")
	state := newTestState(t, options)
	state.Wake()
	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	state.Wake()
	back.shell(t)
	waitUntil(t, state, "the refused tab to end", func() bool {
		tab := &state.sessions[1]
		return len(world.shared) == shares+1 && tab.term != nil && tab.term.ended
	})
	if tab := &state.sessions[1]; len(world.conns) != dials+1 || !state.canReconnect(tab) {
		t.Fatalf("dials=%d reconnectable=%v: want the tab ended, offering Enter", len(world.conns)-dials-1, state.canReconnect(tab))
	}
}

// Connect pressed on a restored multiplexer tab still waiting for its source
// tab is the user's: once the wait is over it dials on its own if it has to,
// instead of going back to its page.
func TestConnectOnARestoredMuxTabStillWaitingDials(t *testing.T) {
	world, options, dials, _ := muxSavedTabs(t, restoreConnectAll)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.Wake()
	tab := &state.sessions[1]
	if !tab.muxRestoring || !tab.reconnectPending {
		t.Fatalf("restoring %v pending %v: want the mux tab waiting for its source", tab.muxRestoring, tab.reconnectPending)
	}
	state.reconnect(tab)
	if tab = &state.sessions[1]; tab.muxRestoring {
		t.Fatal("Connect left the tab to the restore")
	}
	// The source never comes up: its dial fails.
	world.conns[dials].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = errors.New("unreachable")
	})
	state.Wake()
	now += muxSourceWaitLimit + time.Second
	state.Wake()
	waitUntil(t, state, "the mux tab to dial", func() bool { return len(world.conns) > dials+1 })
}

// A saved multiplexer tab this build cannot attach to (a program it does not
// know, or a name it would refuse) is dropped, not restored as a login shell.
func TestASavedMuxTabThisBuildCannotAttachToIsDropped(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	entry := savedSession{Address: host.Address, User: host.User, Port: host.Port, SavedHost: true, CatalogID: host.CatalogID}
	unknown, invalid, kept := entry, entry, entry
	unknown.MuxName, unknown.MuxProgram = "a", "screen"
	invalid.MuxName, invalid.MuxProgram = "-a", "tmux"
	kept.MuxName, kept.MuxProgram = "a", "tmux"
	state.restoreSessions([]savedSession{unknown, invalid, kept}, 0)
	if len(state.sessions) != 1 || state.sessions[0].muxName != "a" {
		t.Fatalf("restored %d tabs, want only the tmux tab", len(state.sessions))
	}
}

// A source tab's connection that will not lend sends a restored multiplexer
// tab back to its page, where Connect dials it: the restore neither logs in
// for it nor leaves it connecting for ever.
func TestARestoredMuxTabRefusedTheBorrowGoesBackToItsPage(t *testing.T) {
	world, options, dials, shares := muxSavedTabs(t, restoreConnectAll)
	state := newTestState(t, options)
	state.Wake()
	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	world.refuse = true
	state.Wake()
	back.shell(t)
	waitUntil(t, state, "the tab to go back to its page", func() bool {
		tab := &state.sessions[1]
		return tab.restored && tab.restoreNote != "" && !tab.muxChecking && !tab.reconnectPending
	})
	if tab := &state.sessions[1]; len(world.conns) != dials+1 || len(world.shared) != shares || tab.conn != nil || !state.canReconnect(tab) {
		t.Fatalf("dials=%d borrows=%d conn=%v reconnectable=%v", len(world.conns)-dials-1, len(world.shared)-shares, tab.conn != nil, state.canReconnect(tab))
	}
}

func TestRestoredWSLMuxTabKeepsItsDistribution(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := state.hosts[0]
	host.Protocol, host.Address, host.User = protocolWSL, "", "root"
	host.normalizeEndpoint()
	state.hosts[0] = host

	source := savedSession{SavedHost: true, CatalogID: host.CatalogID, User: host.User, savedTransport: host.transport()}
	tab := source
	tab.Address, tab.User = "Ubuntu", "alice"
	tab.MuxName, tab.MuxProgram, tab.MuxSource = "a", muxsession.Tmux.Program(), 1
	state.restoreSessions([]savedSession{source, tab}, 2)

	if len(state.sessions) != 2 {
		t.Fatalf("restored %d tabs, want the WSL host and its multiplexer tab", len(state.sessions))
	}
	if source := &state.sessions[0]; source.host.Address != "" || source.host.User != "root" {
		t.Fatalf("the ordinary WSL tab no longer follows the host: %+v", source.host)
	}
	if tab := &state.sessions[1]; !tab.host.isWSL() || tab.host.Address != "Ubuntu" || tab.host.User != "alice" || tab.HostID != host.ID {
		t.Fatalf("restored mux target = %q on %q, host ID %d; want alice on Ubuntu, host ID %d", tab.host.User, tab.host.Address, tab.HostID, host.ID)
	}
}

func TestTurningReconnectOffStillRestoresWaitingMuxTabs(t *testing.T) {
	world, options, dials, shares := muxSavedTabs(t, restoreConnectAll)
	now := 10 * time.Second
	options.Now = func() time.Duration { return now }
	state := newTestState(t, options)
	state.setReconnectPolicy(reconnectForever)
	state.Wake()

	tab := &state.sessions[1]
	if !tab.muxRestoring || !tab.reconnectPending {
		t.Fatal("the mux tab is not waiting for the source to connect")
	}
	state.setReconnectPolicy(reconnectOff)
	if !tab.reconnectPending {
		t.Fatal("turning off reconnect canceled the startup restore")
	}

	back := world.conns[dials]
	back.mu.Lock()
	back.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(muxTwoSessions), nil }
	back.mu.Unlock()
	back.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
	})
	now += reconnectMuxSourceWait
	state.Wake()
	waitUntil(t, state, "the mux tab to attach", func() bool { return len(world.shared) == shares+1 })
	if len(world.conns) != dials+1 {
		t.Fatalf("the mux tab dialed on its own: %d new dials", len(world.conns)-dials)
	}
}

func TestInitialLocalMuxRestoreIsAutomatic(t *testing.T) {
	options := testOptions(t)
	previous := newTestState(t, options)
	ids := previous.restoreSessions([]savedSession{{Local: true, MuxName: "a", MuxProgram: muxsession.Tmux.Program()}}, 1)
	previous.restoreWorkspaceDeck(nil, ids)
	previous.activeSection = sectionTerminal
	previous.save()

	state := newTestState(t, options)
	state.PrepareInitialLocalSessions()
	tab := &state.sessions[0]
	if tab.restored || tab.conn == nil || !tab.muxCheckOnOpen {
		t.Fatal("initial startup did not prepare the multiplexer tab to reattach")
	}
	if tab.recordRecent || !tab.autoRestore {
		t.Fatal("initial startup treated the restored multiplexer tab as a user connection")
	}
}
