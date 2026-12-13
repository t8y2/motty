//go:build darwin || windows || linux

package workbench

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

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

// A command tab never dials again, so once its command ends it must not offer
// Enter to connect, which would do nothing.
func TestAnEndedCommandTabDoesNotOfferEnterToReconnect(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	state.Wake()
	world.shared[0].shell(t).end(&exitStatus{1})
	state.Wake()
	tab, _ := state.sessionByIDPointer(state.activeSessionID)
	screen := tab.term.screen.Text()
	if strings.Contains(screen, state.reconnectHint()) || !strings.Contains(screen, state.endedHint(tab)) || state.endedHint(tab) == state.reconnectHint() {
		t.Fatalf("ended command tab says %q", screen)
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
	state.mux.attachPoll = time.Hour // the readings that watch the attach come later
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

// muxAnswerAll has every connection of the host answer the list with listing.
func muxAnswerAll(world *sharingWorld, listing string) {
	for _, fake := range append(append([]*fakeConn(nil), world.conns...), world.shared...) {
		fake.mu.Lock()
		fake.runCommand = func(context.Context, string, int) ([]byte, error) { return muxAnswer(listing), nil }
		fake.mu.Unlock()
	}
}

// muxShowsAttached reports whether the list on show has session name attached.
func muxShowsAttached(state *State, source *Session, name string) bool {
	for _, entry := range state.mux.view(muxKeyOf(source)).kinds[muxsession.Tmux].sessions {
		if entry.Name == name {
			return entry.Attached
		}
	}
	return false
}

// The list read before an attach was taken while the session had no client.
// The tab's first output is no sign the attach ran: a login's startup files
// print before it. The list is read again until it shows the tab's client,
// though the attach itself prints nothing more, and then no longer.
func TestAnAttachedMuxTabReadsTheListUntilItShowsTheClient(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = 10 * time.Millisecond
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	muxAnswerAll(world, muxTwoSessions)
	tab := world.shared[0]
	waitUntil(t, state, "the tab's shell", func() bool {
		tab.mu.Lock()
		defer tab.mu.Unlock()
		return len(tab.shells) == 1
	})
	tab.mu.Lock()
	shell := tab.shells[0]
	tab.mu.Unlock()
	shell.say("Last login: Thu Dec 10 09:00:00 2026\r\n") // the shell, not tmux
	muxSettle(t, state, source)
	if muxShowsAttached(state, source, "a") {
		t.Fatal("a shows attached before its tab attached")
	}
	muxAnswerAll(world, "a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n")
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
	muxSettle(t, state, source)
	settled := muxListedEverywhere(world)
	muxSettle(t, state, source)
	if calls := muxListedEverywhere(world); calls != settled {
		t.Fatalf("the list was read %d more times after it showed the client", calls-settled)
	}
}

// A tab's shell can print as the tab opens, before openMuxTab has the tab to
// watch: the output is pumped while the tab is made. The list must still be
// read until it shows the tab's client.
func TestAMuxTabThatPrintsAsItOpensStillReadsTheList(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = 10 * time.Millisecond
	world.greeting = "Last login: Thu Dec 10 09:00:00 2026\r\n"
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	tab, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || tab == source || tab.term == nil || !tab.term.live {
		t.Fatal("the tab's greeting was not pumped while the tab was made")
	}
	muxAnswerAll(world, "a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n")
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
}

// muxTabListings counts the lists the tab's own connection was asked for.
func muxTabListings(tab *fakeConn) int {
	tab.mu.Lock()
	defer tab.mu.Unlock()
	count := 0
	for _, command := range tab.commandCalls {
		if command == muxsession.Tmux.ListCommand() {
			count++
		}
	}
	return count
}

// A server bounds the sessions one connection carries. While the tab's shell
// is still opening, a reading of the list could take the last one and leave
// the shell refused: none is taken until the shell is open.
func TestAMuxTabReadsNoListWhileItsShellOpens(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	world.slowShells = true
	world.shellHold = make(chan struct{})
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	muxAnswerAll(world, "a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n")
	tab := world.shared[0]
	muxSettle(t, state, source)
	if calls := muxTabListings(tab); calls != 0 {
		t.Fatalf("the list was read %d times while the tab's shell was opening", calls)
	}
	close(world.shellHold)
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
}

// Once the tab's shell holds its session, a reading the server refuses for
// want of another says nothing about the sessions, and asking again would
// only be refused again: the watch ends, with no error on show, and the list
// is read when it is next on show.
func TestAMuxTabStopsReadingTheListWhenItsConnectionIsFull(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.attachPollMax = time.Millisecond
	world.slowShells = true
	world.shellHold = make(chan struct{})
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	tab := world.shared[0]
	tab.mu.Lock()
	tab.runCommand = func(context.Context, string, int) ([]byte, error) {
		return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "open failed"}
	}
	tab.mu.Unlock()
	close(world.shellHold)
	waitUntil(t, state, "a refused reading", func() bool { return muxTabListings(tab) > 0 })
	muxSettle(t, state, source)
	muxSettle(t, state, source)
	if calls := muxTabListings(tab); calls != 1 {
		t.Fatalf("the list was asked for %d times over a full connection, want 1", calls)
	}
	data := state.muxData(source)
	if data.err != "" || !data.stale || len(data.sessions) != 2 {
		t.Fatalf("after the refusal err=%q stale=%v sessions=%d", data.err, data.stale, len(data.sessions))
	}
}

// muxHeldTab makes the tab's own connection answer the list through
// answer, after a reading starts and once release lets it go; started is told
// of every reading the tab asks for.
func muxHeldTab(tab *fakeConn, answer func() string) (started, release chan struct{}) {
	started, release = make(chan struct{}, 64), make(chan struct{})
	tab.mu.Lock()
	tab.runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return muxAnswer(answer()), nil
	}
	tab.mu.Unlock()
	return started, release
}

// muxShells counts the shells a connection was asked for.
func muxShells(conn *fakeConn) int {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	return len(conn.shells)
}

// A reading that watches an attach holds a session of its own while it runs.
// A terminal the user opens on the host meanwhile could be refused the last
// one, so its shell waits until the reading is done.
func TestATerminalOpenedWhileAMuxAttachIsReadWaitsForTheReading(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.shellWait = time.Hour
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	started, release := muxHeldTab(world.shared[0], func() string { return "a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n" })
	waitUntil(t, state, "the watch reading", func() bool { return len(started) > 0 })
	if err := state.openCommandTab(source, "top", "top"); err != nil {
		t.Fatal(err)
	}
	if len(world.shared) != 2 {
		t.Fatalf("lent %d connections, want 2", len(world.shared))
	}
	opened := world.shared[1]
	for range 10 {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if shells := muxShells(opened); shells != 0 {
		t.Fatalf("the new terminal asked for %d shells while the watch was reading", shells)
	}
	close(release)
	waitUntil(t, state, "the new terminal's shell", func() bool { return muxShells(opened) == 1 })
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
}

// A held-back shell is not held for longer than a reading should take: one
// that hangs would keep the terminal from its shell for the command's whole
// time limit. Past the wait the reading is canceled, and the shell is asked
// for only once the canceled reading has returned, its session released; the
// canceled reading is not taken for a list.
func TestAShellHeldForAMuxReadingCancelsItAndWaitsForItsRelease(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.shellWait = 20 * time.Millisecond
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	tab := world.shared[0]
	started := make(chan struct{}, 64)
	var mu sync.Mutex
	canceled, returned := 0, 0
	tab.mu.Lock()
	tab.runCommand = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		started <- struct{}{}
		<-ctx.Done()
		mu.Lock()
		canceled++
		mu.Unlock()
		time.Sleep(20 * time.Millisecond) // the server takes a while to let go
		mu.Lock()
		returned++
		mu.Unlock()
		return nil, ctx.Err()
	}
	tab.mu.Unlock()
	waitUntil(t, state, "the watch reading", func() bool { return len(started) > 0 })
	if err := state.openCommandTab(source, "top", "top"); err != nil {
		t.Fatal(err)
	}
	opened := world.shared[1]
	waitUntil(t, state, "the new terminal's shell", func() bool { return muxShells(opened) == 1 })
	mu.Lock()
	defer mu.Unlock()
	if canceled == 0 || returned == 0 {
		t.Fatalf("the shell was asked for while the reading ran (canceled %d, returned %d)", canceled, returned)
	}
	if data := state.muxData(source); data.err != "" {
		t.Fatalf("the canceled reading was taken for a list: %q", data.err)
	}
}

// A watch reading refused for want of a session, that a later reading took
// the place of, says nothing about the list on show: that later reading may
// have used the last session and found the host from before the attach. The
// watch goes on.
func TestARefusedSupersededMuxWatchReadingDoesNotEndTheWatch(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.attachPollMax = time.Millisecond
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	tab := world.shared[0]
	started, release := make(chan struct{}, 64), make(chan struct{})
	var mu sync.Mutex
	readings := 0
	tab.mu.Lock()
	tab.runCommand = func(context.Context, string, int) ([]byte, error) {
		mu.Lock()
		readings++
		first := readings == 1
		mu.Unlock()
		if first {
			started <- struct{}{}
			<-release
			return nil, &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "open failed"}
		}
		return muxAnswer("a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n"), nil
	}
	tab.mu.Unlock()
	waitUntil(t, state, "the watch reading", func() bool { return len(started) > 0 })
	landed := false
	state.readMux(source, muxsession.Tmux, func(*State, muxReading) { landed = true })
	waitUntil(t, state, "the later reading", func() bool { return landed })
	close(release)
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
}

// The other way round: while a terminal on the host is asking for its shell,
// the watch reads nothing, and reads again once the shell is open.
func TestAMuxAttachWatchWaitsForAnotherTerminalsShell(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.attachPollMax = time.Millisecond
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	tab := world.shared[0]
	var mu sync.Mutex
	attached := false
	tab.mu.Lock()
	tab.runCommand = func(context.Context, string, int) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if attached {
			return muxAnswer("a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n"), nil
		}
		return muxAnswer(muxTwoSessions), nil
	}
	tab.mu.Unlock()
	waitUntil(t, state, "the watch reading", func() bool { return muxTabListings(tab) > 0 })
	world.slowShells = true
	world.shellHold = make(chan struct{})
	if err := state.openCommandTab(source, "top", "top"); err != nil {
		t.Fatal(err)
	}
	opening, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the new terminal's shell request", func() bool { return opening.term.opening != nil })
	muxSettle(t, state, source)
	before := muxTabListings(tab)
	muxSettle(t, state, source)
	if calls := muxTabListings(tab) - before; calls != 0 {
		t.Fatalf("the watch read the list %d times while another shell was opening", calls)
	}
	mu.Lock()
	attached = true
	mu.Unlock()
	close(world.shellHold)
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
}

// A watch reading that a later reading took the place of is not kept, so the
// list on show does not hold what it found. Even when it found the attach, the
// watch goes on until the list on show says so.
func TestASupersededMuxWatchReadingDoesNotEndTheWatch(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.attachPollMax = time.Millisecond
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	started, release := muxHeldTab(world.shared[0], func() string { return "a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n" })
	waitUntil(t, state, "the watch reading", func() bool { return len(started) > 0 })
	// A later reading, such as the check before another attach, takes the
	// watch reading's place and answers from before the attach.
	landed := false
	state.readMux(source, muxsession.Tmux, func(*State, muxReading) { landed = true })
	waitUntil(t, state, "the later reading", func() bool { return landed })
	if muxShowsAttached(state, source, "a") {
		t.Fatal("the later reading should show a without its client")
	}
	close(release)
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
}

// An attach can take long, behind a slow login or a busy host. The list is
// read until it shows the client, however many readings that takes.
func TestASlowMuxAttachIsStillSeen(t *testing.T) {
	listing := muxTwoSessions
	state, world, source := muxSharedHost(t, &listing)
	state.mux.attachPoll = time.Millisecond
	state.mux.attachPollMax = 2 * time.Millisecond
	state.openMuxSession(source, muxsession.Tmux, "a", false)
	waitUntil(t, state, "the tab", func() bool { return len(world.shared) == 1 })
	tab := world.shared[0]
	var mu sync.Mutex
	readings := 0
	tab.mu.Lock()
	tab.runCommand = func(context.Context, string, int) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		readings++
		if readings <= 30 { // twice what the watch once allowed
			return muxAnswer(muxTwoSessions), nil
		}
		return muxAnswer("a\t1\t1\t1765242000\tbash\nb\t1\t1\t1765242000\tbash\n"), nil
	}
	tab.mu.Unlock()
	waitUntil(t, state, "a attached", func() bool { return muxShowsAttached(state, source, "a") })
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
	select {
	case ran := <-runs:
		if ran.early {
			t.Fatal("the list started its time limit before the shell was accepted")
		}
		if left := ran.deadline.Sub(accepted); left < remoteTimeout-time.Second {
			t.Fatalf("the list had %v left once the shell was accepted, want about %v", left, remoteTimeout)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the list never ran")
	}
}
