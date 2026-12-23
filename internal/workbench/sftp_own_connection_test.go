package workbench

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/remotetools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// separateConnectionRemote is what a file panel sees over its own connection:
// only that transport serves these files.
func separateConnectionRemote() *workbenchSFTPRemote {
	return &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {
				workbenchFileInfo{name: "alpha.txt", size: 5, mode: 0o644, when: time.Unix(1_700_000_000, 0)},
				workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_100, 0)},
			},
		},
		files: map[string][]byte{"/home/test/alpha.txt": []byte("alpha")},
	}
}

// refusedSessionChannel is how a server that binds a connection to its first
// service answers a second session: the channel open itself is refused.
func refusedSessionChannel() error {
	return fmt.Errorf("sftp: start subsystem: %w", &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "open failed"})
}

// noisySessionChannel is how a server that already has a shell answers another
// session on the same transport: the channel opens, then writes text before the
// protocol begins.
func noisySessionChannel() error {
	return fmt.Errorf("sftp: start subsystem: %w: Last login", sftpclient.ErrChannelNoise)
}

// refusedCommandChannel is the error real sshconn.Conn.Exec returns when the
// server refuses another session channel: ErrCommandRefused wrapping the
// OpenChannelError, as classifyCommandSessionError does.
func refusedCommandChannel() error {
	return fmt.Errorf("%w: %w", sshconn.ErrCommandRefused, &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "open failed"})
}

// refuseSessionTransport makes a terminal transport refuse every extra session
// the way refusedSessionChannel and noisySessionChannel describe: host files
// and container commands both travel on those channels. Command execution
// reports a refused channel the way Conn.Exec does, so the panel has to
// recognise that wrapped error rather than a raw OpenChannelError.
func refuseSessionTransport(fake *fakeConn, err error) {
	commandErr := err
	if sshconn.IsChannelRefused(err) {
		commandErr = refusedCommandChannel()
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.sftpErr = err
	fake.exec = func(context.Context, string, int) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{}, commandErr
	}
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return nil, commandErr
	}
}

// openPanelOnOwnConnection opens the files panel on a server that refuses
// another session channel on the terminal's transport, brings the panel's own
// connection up and returns it.
func openPanelOnOwnConnection(t *testing.T) (*State, *Session, *world, *fakeConn, *fakeConn) {
	t.Helper()
	state, world, fake, _ := liveSession(t)
	fake.mu.Lock()
	fake.sftpErr = refusedSessionChannel()
	fake.mu.Unlock()
	state.Click(hitSFTPOpen)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the panel's own connection", func() bool { return len(world.configs) == 2 })
	dedicated := world.conns[1]
	dedicated.mu.Lock()
	dedicated.sftp = separateConnectionRemote()
	dedicated.mu.Unlock()
	dedicated.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
	if !session.files.ownConnection() || len(world.configs) != 2 {
		t.Fatalf("the panel is not on its own connection: configs=%d", len(world.configs))
	}
	t.Cleanup(func() { state.closeSFTP(session) })
	return state, session, world, fake, dedicated
}

// Hiding the files panel and opening it again must not authenticate a second
// time: a host whose login asks for a one-time code (or a password the
// user did not save) would otherwise ask on every reopen. The panel keeps the
// connection it opened for itself, and the subsystem on it, while the
// session's connection lives; a server that refused the terminal's transport
// may serve only the one channel it gave that connection. Closing the panel
// for good still ends it.
func TestFilePanelKeepsItsOwnConnectionWhileHidden(t *testing.T) {
	state, session, world, fake, dedicated := openPanelOnOwnConnection(t)

	state.Click(hitSFTPClose)
	view := session.files
	if view == nil || view.worker == nil || !view.ownConnection() {
		t.Fatalf("hidden panel files=%v worker=%v own=%v, want the view kept open on its own connection",
			view != nil, view != nil && view.worker != nil, view != nil && view.ownConnection())
	}
	worker := view.worker
	dedicated.mu.Lock()
	canceled := dedicated.canceled
	dedicated.mu.Unlock()
	if canceled != 0 {
		t.Fatalf("the panel's own connection was canceled %d times when the panel was hidden", canceled)
	}

	state.Click(hitSFTPOpen)
	if len(world.configs) != 2 {
		t.Fatalf("reopening the panel dialed %d connections, want its own connection reused", len(world.configs))
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.worker != nil && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
	if session.files == nil || session.files.worker != worker {
		t.Fatal("reopening the panel replaced the worker, opening another channel on the kept connection")
	}
	dedicated.mu.Lock()
	canceled = dedicated.canceled
	dedicated.mu.Unlock()
	if canceled != 0 {
		t.Fatalf("the panel's own connection was canceled %d times by reopening", canceled)
	}
	fake.mu.Lock()
	opens := fake.sftpOpens
	fake.mu.Unlock()
	if opens != 1 {
		t.Fatalf("the terminal transport was asked for files %d times, want its one refused attempt", opens)
	}

	state.closeSFTP(session)
	dedicated.mu.Lock()
	canceled = dedicated.canceled
	dedicated.mu.Unlock()
	if canceled != 1 {
		t.Fatalf("the panel's own connection was canceled %d times after the panel closed, want 1", canceled)
	}
}

// A page switch hides the panel the same way: the panel's own connection
// stays for the session and the listing is there when the tab comes back.
func TestPageSwitchKeepsThePanelsOwnConnection(t *testing.T) {
	state, session, world, _, dedicated := openPanelOnOwnConnection(t)

	state.Click(hitWorkspaces)
	if session.files == nil || session.files.worker == nil || !session.files.ownConnection() {
		t.Fatal("the page switch did not keep the panel open on its own connection")
	}
	workspaceID := state.deck.ActiveWorkspace()
	paneID := state.deck.ActivePane(workspaceID)
	if !state.activatePane(workspaceID, paneID) {
		t.Fatal("the tab did not come back")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.worker != nil && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
	if len(world.configs) != 2 {
		t.Fatalf("the page switch and return dialed %d connections, want the panel's own connection reused", len(world.configs))
	}
	dedicated.mu.Lock()
	canceled := dedicated.canceled
	dedicated.mu.Unlock()
	if canceled != 0 {
		t.Fatalf("the panel's own connection was canceled %d times by the page switch", canceled)
	}
}

// The kept connection can end while the panel is hidden. Opening the panel
// again then tries the session's transport and dials a new connection of its
// own, as the first open did.
func TestHiddenPanelDialsAgainWhenItsKeptConnectionEnded(t *testing.T) {
	state, session, world, _, dedicated := openPanelOnOwnConnection(t)

	state.Click(hitSFTPClose)
	dedicated.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Click(hitSFTPOpen)
	waitUntil(t, state, "a new connection for the panel", func() bool { return len(world.configs) == 3 })
	renewed := world.conns[2]
	renewed.mu.Lock()
	renewed.sftp = separateConnectionRemote()
	renewed.mu.Unlock()
	renewed.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.dedicated != nil && view.dedicated.conn == renewed && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
}

// openContainerShellPanelOnOwnConnection opens a container shell's file panel
// on a server whose terminal transport refuses another session, brings the
// panel's own connection up and returns it.
func openContainerShellPanelOnOwnConnection(t *testing.T, channelErr error) (*State, *Session, *world, *fakeConn, *fakeConn) {
	t.Helper()
	state, world, fake, _ := liveSession(t)
	configureContainerFake(t, fake)
	refuseSessionTransport(fake, channelErr)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.initialContainer = &sftpContainerTarget{
		id:     "123456789abc",
		name:   "web",
		engine: sftpContainerEngine{program: "docker", runtime: remotetools.RuntimeDocker},
	}
	state.Click(hitSFTPOpen)
	waitUntil(t, state, "the panel's own connection", func() bool { return len(world.configs) == 2 })
	dedicated := world.conns[1]
	configureContainerFake(t, dedicated)
	dedicated.mu.Lock()
	dedicated.sftp = separateConnectionRemote()
	dedicated.mu.Unlock()
	dedicated.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && view.sftpFolder.path == "/" && sftpRowIndexOrNegative(view, "etc.conf") >= 0
	})
	if session.filesContainer == nil || session.filesContainer.id != "123456789abc" {
		t.Fatalf("the shell's file panel opened %v, want container 123456789abc", session.filesContainer)
	}
	if !session.files.ownConnection() || len(world.configs) != 2 {
		t.Fatalf("the container panel is not on its own connection: own=%v configs=%d error=%q",
			session.files.ownConnection(), len(world.configs), session.files.errorText)
	}
	t.Cleanup(func() { state.closeSFTP(session) })
	return state, session, world, fake, dedicated
}

func TestContainerShellFilePanelFallsBackWhenChannelRefused(t *testing.T) {
	state, session, world, fake, dedicated := openContainerShellPanelOnOwnConnection(t, refusedSessionChannel())

	if !state.switchSessionContainer(session, nil) {
		t.Fatal("switching back to host files failed")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.container && !view.busy && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
	if !session.files.ownConnection() || len(world.configs) != 2 {
		t.Fatalf("host files left the panel's own connection: own=%v configs=%d", session.files.ownConnection(), len(world.configs))
	}
	fake.mu.Lock()
	opens := fake.sftpOpens
	fake.mu.Unlock()
	if opens != 0 {
		t.Fatalf("the terminal transport was asked for host files %d times after the container fallback", opens)
	}

	state.closeSFTP(session)
	dedicated.mu.Lock()
	canceled := dedicated.canceled
	dedicated.mu.Unlock()
	if canceled != 1 {
		t.Fatalf("the panel's own connection was canceled %d times after the panel closed, want 1", canceled)
	}
}

func TestContainerShellFilePanelFallsBackWhenChannelNoisy(t *testing.T) {
	state, session, world, _, dedicated := openContainerShellPanelOnOwnConnection(t, noisySessionChannel())

	state.refreshSFTPDirectory(session.files, session.files.path)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && sftpRowIndexOrNegative(view, "etc.conf") >= 0
	})
	if !session.files.ownConnection() || len(world.configs) != 2 {
		t.Fatalf("refresh left the container panel off its own connection: own=%v configs=%d",
			session.files.ownConnection(), len(world.configs))
	}

	if !state.switchSessionContainer(session, nil) {
		t.Fatal("switching back to host files failed")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.container && !view.busy && sftpRowIndexOrNegative(view, "alpha.txt") >= 0
	})
	if !session.files.ownConnection() || len(world.configs) != 2 {
		t.Fatalf("host files left the panel's own connection: own=%v configs=%d", session.files.ownConnection(), len(world.configs))
	}

	state.closeSFTP(session)
	dedicated.mu.Lock()
	canceled := dedicated.canceled
	dedicated.mu.Unlock()
	if canceled != 1 {
		t.Fatalf("the panel's own connection was canceled %d times after the panel closed, want 1", canceled)
	}
}

// Hiding a container panel keeps its dedicated connection. If that connection
// ends while the panel is hidden, opening it again must stay in the container
// and dial a new connection of its own, not fall back to host files.
func TestHiddenContainerPanelReopensInTheContainerWhenItsConnectionEnded(t *testing.T) {
	state, session, world, _, dedicated := openContainerShellPanelOnOwnConnection(t, refusedSessionChannel())

	state.Click(hitSFTPClose)
	if session.files == nil || !session.files.container || session.filesContainer == nil {
		t.Fatal("hiding the container panel dropped the container view")
	}
	dedicated.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Click(hitSFTPOpen)
	waitUntil(t, state, "a new connection for the container panel", func() bool { return len(world.configs) == 3 })
	renewed := world.conns[2]
	configureContainerFake(t, renewed)
	renewed.mu.Lock()
	renewed.sftp = separateConnectionRemote()
	renewed.mu.Unlock()
	renewed.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && view.dedicated != nil && view.dedicated.conn == renewed &&
			view.sftpFolder.path == "/" && sftpRowIndexOrNegative(view, "etc.conf") >= 0
	})
	if session.filesContainer == nil || session.filesContainer.id != "123456789abc" {
		t.Fatalf("reopening the panel showed %v, want container 123456789abc", session.filesContainer)
	}
	if session.files == nil || !session.files.container || !session.files.ownConnection() {
		t.Fatal("reopening the panel left the container view or its own connection")
	}
	if len(world.configs) != 3 {
		t.Fatalf("reopening the container panel dialed %d connections, want a fresh dedicated connection", len(world.configs))
	}
}
