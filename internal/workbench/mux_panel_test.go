//go:build darwin || windows || linux

package workbench

import (
	"context"
	"errors"
	"fmt"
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
