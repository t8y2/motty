package workbench

import (
	"os"
	"sync/atomic"
	"testing"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	"motty/internal/term"
)

func openTwoSameHostSSHSessions(t *testing.T) (*State, *Session, *Session, *workbenchSFTPRemote, *workbenchSFTPRemote) {
	t.Helper()
	state, world, fake1, _ := liveSession(t)
	t.Cleanup(state.Close)

	host := state.hosts[0]
	remote1 := &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {workbenchFileInfo{name: "home.txt", mode: 0o644}},
			"/dir1":      {workbenchFileInfo{name: "tab1.txt", mode: 0o644}},
			"/dir1-next": {workbenchFileInfo{name: "tab1-next.txt", mode: 0o644}},
			"/dir2":      {workbenchFileInfo{name: "tab2.txt", mode: 0o644}},
			"/dir2-next": {workbenchFileInfo{name: "tab2-next.txt", mode: 0o644}},
		},
	}
	remote2 := &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {workbenchFileInfo{name: "home.txt", mode: 0o644}},
			"/dir1":      {workbenchFileInfo{name: "tab1.txt", mode: 0o644}},
			"/dir1-next": {workbenchFileInfo{name: "tab1-next.txt", mode: 0o644}},
			"/dir2":      {workbenchFileInfo{name: "tab2.txt", mode: 0o644}},
			"/dir2-next": {workbenchFileInfo{name: "tab2-next.txt", mode: 0o644}},
		},
	}

	fake1.mu.Lock()
	fake1.sftp = remote1
	fake1.mu.Unlock()
	s1ID := state.activeSessionID

	s2 := state.newHostSession(host)
	s2ID := s2.ID
	fake2 := world.conns[1]
	fake2.mu.Lock()
	fake2.sftp = remote2
	fake2.mu.Unlock()
	fake2.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseConnected
		s.ServerVersion = "SSH-2.0-Test"
		s.Method = "password"
	})
	state.Wake()
	fake2.shell(t).say("\x1b[0m")
	state.Wake()

	s1, ok := state.sessionByIDPointer(s1ID)
	if !ok {
		t.Fatal("first session missing")
	}
	s2, ok = state.sessionByIDPointer(s2ID)
	if !ok {
		t.Fatal("second session missing")
	}
	if s1.HostID == 0 || s1.HostID != s2.HostID {
		t.Fatalf("expected same saved host id, got %d and %d", s1.HostID, s2.HostID)
	}
	if s1.ID == s2.ID {
		t.Fatalf("expected distinct session ids, both %d", s1.ID)
	}
	return state, s1, s2, remote1, remote2
}

func TestConnectedFileSessionForHostPrefersActiveTab(t *testing.T) {
	state, s1, s2, _, _ := openTwoSameHostSSHSessions(t)
	host := s1.host

	state.activeSessionID = s2.ID
	if got := state.connectedFileSessionForHost(host); got == nil || got.ID != s2.ID {
		t.Fatalf("connectedFileSessionForHost with s2 active = %v, want s2 (%d)", got, s2.ID)
	}

	state.activeSessionID = s1.ID
	if got := state.connectedFileSessionForHost(host); got == nil || got.ID != s1.ID {
		t.Fatalf("connectedFileSessionForHost with s1 active = %v, want s1 (%d)", got, s1.ID)
	}

	// Opening the host from the workspace picker / host card while s2 is active
	// must bind to s2 and open s2's reported directory instead of s1's.
	state.activeSessionID = s2.ID
	state.recordTerminalDirectory(s1.ID, term.Cwd{Path: "/dir1"}, false)
	state.recordTerminalDirectory(s2.ID, term.Cwd{Path: "/dir2"}, false)
	state.openHostSFTPWindow(host)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		tab := w.visibleTabOn(1)
		return tab != nil && !tab.view.busy && tab.view.path == "/dir2"
	})
	tab := w.visibleTabOn(1)
	if tab.sourceSessionID != s2.ID {
		t.Fatalf("openHostSFTPWindow bound tab to session %d, want active session %d", tab.sourceSessionID, s2.ID)
	}
}

func TestOpenSFTPWindowSeparatesSameHostTabs(t *testing.T) {
	state, s1, s2, _, _ := openTwoSameHostSSHSessions(t)
	state.recordTerminalDirectory(s1.ID, term.Cwd{Path: "/dir1"}, false)
	state.recordTerminalDirectory(s2.ID, term.Cwd{Path: "/dir2"}, false)

	// Tab 1 opens File Transfer in /dir1.
	state.activeSessionID = s1.ID
	state.openSFTPWindow(s1)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		tab := w.visibleTabOn(1)
		return tab != nil && !tab.view.busy && tab.view.path == "/dir1"
	})
	tab1 := w.visibleTabOn(1)
	if tab1.sourceSessionID != s1.ID {
		t.Fatalf("tab1 sourceSessionID = %d, want %d", tab1.sourceSessionID, s1.ID)
	}

	// Switching to Tab 2 and opening File Transfer must open a dedicated tab
	// bound to Tab 2 in /dir2 while keeping Tab 1 untouched in /dir1.
	state.setActiveSection(sectionTerminal)
	state.activeSessionID = s2.ID
	state.openSFTPWindow(s2)
	if len(w.panes[1].tabs) != 2 {
		t.Fatalf("right pane tab count = %d, want 2 distinct tabs for s1 and s2", len(w.panes[1].tabs))
	}
	tab2 := w.visibleTabOn(1)
	if tab2 == tab1 || tab2.sourceSessionID != s2.ID {
		t.Fatalf("expected tab2 bound to s2 (%d), got tab2==tab1=%v sourceSessionID=%d", s2.ID, tab2 == tab1, tab2.sourceSessionID)
	}
	waitSFTPWorkspace(t, state, func() bool {
		return !tab2.view.busy && tab2.view.path == "/dir2" && !tab1.view.busy && tab1.view.path == "/dir1"
	})

	// Exact lookup must return each session's own tab even though tab1 precedes tab2.
	if got, _ := w.findOpenTabForSession(s1); got != tab1 {
		t.Fatalf("findOpenTabForSession(s1) = %v, want tab1", got)
	}
	if got, _ := w.findOpenTabForSession(s2); got != tab2 {
		t.Fatalf("findOpenTabForSession(s2) = %v, want tab2", got)
	}

	// Reopening File Transfer from Tab 2 focuses tab2 without duplicating it.
	state.setActiveSection(sectionTerminal)
	state.openSFTPWindow(s2)
	if len(w.panes[1].tabs) != 2 || w.visibleTabOn(1) != tab2 {
		t.Fatalf("reopening s2 produced count=%d active=%v, want count=2 active=tab2", len(w.panes[1].tabs), w.visibleTabOn(1))
	}
}

func TestOpenSFTPWindowFollowOffDoesNotReuseOtherSameHostTab(t *testing.T) {
	state, s1, s2, _, _ := openTwoSameHostSSHSessions(t)
	state.recordTerminalDirectory(s1.ID, term.Cwd{Path: "/dir1"}, false)
	state.activeSessionID = s1.ID
	state.openSFTPWindow(s1)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		tab := w.visibleTabOn(1)
		return tab != nil && !tab.view.busy && tab.view.path == "/dir1"
	})
	tab1 := w.visibleTabOn(1)

	state.sftpFollowOff = true
	state.setActiveSection(sectionTerminal)
	state.activeSessionID = s2.ID
	state.openSFTPWindow(s2)
	if len(w.panes[1].tabs) != 2 {
		t.Fatalf("with follow off, right pane tab count = %d, want 2", len(w.panes[1].tabs))
	}
	tab2 := w.visibleTabOn(1)
	if tab2 == tab1 || tab2.sourceSessionID != s2.ID {
		t.Fatalf("with follow off, expected separate tab for s2 (%d), got sourceSessionID=%d", s2.ID, tab2.sourceSessionID)
	}
	if tab1.view.path != "/dir1" {
		t.Fatalf("tab1 path = %q, want /dir1", tab1.view.path)
	}
}

func TestFollowTerminalDirectoryDoesNotHijackOtherSameHostTab(t *testing.T) {
	state, s1, s2, _, _ := openTwoSameHostSSHSessions(t)
	state.recordTerminalDirectory(s1.ID, term.Cwd{Path: "/dir1"}, false)
	state.activeSessionID = s1.ID
	state.openSFTPWindow(s1)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		tab := w.visibleTabOn(1)
		return tab != nil && !tab.view.busy && tab.view.path == "/dir1"
	})
	tab1 := w.visibleTabOn(1)

	// s2 reports /dir2 before opening its own workspace tab: it must not hijack tab1,
	// and its pending followPath must remain intact.
	state.recordTerminalDirectory(s2.ID, term.Cwd{Path: "/dir2"}, false)
	state.followTerminalDirectory(s2)
	state.Wake()
	if tab1.view.path != "/dir1" || tab1.view.navigation.path == "/dir2" {
		t.Fatalf("s2 hijacked tab1: path=%q nav=%q", tab1.view.path, tab1.view.navigation.path)
	}
	if s2.term.followPath != "/dir2" {
		t.Fatalf("s2.term.followPath = %q, want /dir2 preserved", s2.term.followPath)
	}

	// Once s2 opens its own tab, directory updates stay isolated per tab.
	state.openSFTPWindow(s2)
	tab2 := w.visibleTabOn(1)
	waitSFTPWorkspace(t, state, func() bool {
		return !tab2.view.busy && tab2.view.path == "/dir2"
	})
	state.recordTerminalDirectory(s1.ID, term.Cwd{Path: "/dir1-next"}, false)
	state.followTerminalDirectory(s1)
	waitSFTPWorkspace(t, state, func() bool {
		return !tab1.view.busy && tab1.view.path == "/dir1-next"
	})
	if tab2.view.path != "/dir2" {
		t.Fatalf("s1 moved tab2 to %q, want /dir2", tab2.view.path)
	}

	state.recordTerminalDirectory(s2.ID, term.Cwd{Path: "/dir2-next"}, false)
	state.followTerminalDirectory(s2)
	waitSFTPWorkspace(t, state, func() bool {
		return !tab2.view.busy && tab2.view.path == "/dir2-next"
	})
	if tab1.view.path != "/dir1-next" {
		t.Fatalf("s2 moved tab1 to %q, want /dir1-next", tab1.view.path)
	}
}

func TestFollowTerminalDirectoryDoesNotHijackStandaloneHostTab(t *testing.T) {
	state, s1, _, _, _ := openTwoSameHostSSHSessions(t)
	w := state.ensureSFTPWorkspaceOnEntry(false)
	tab := w.newRemotePaneTab(1, Session{
		ID:      state.nextSessionID,
		HostID:  s1.HostID,
		Title:   s1.Title,
		Address: s1.Address,
		host:    s1.host,
		conn:    s1.conn,
		phase:   sshconn.PhaseConnected,
	}, true, 0, "/dir1")
	state.nextSessionID++
	tab.restoredPath = true
	w.panes[1].tabs = append(w.panes[1].tabs, tab)
	w.panes[1].activeTabID = tab.id
	w.panes[1].mode = sftpPaneTabs
	tab.startBrowser()
	waitSFTPWorkspace(t, state, func() bool {
		return !tab.view.busy && tab.view.path == "/dir1"
	})

	state.recordTerminalDirectory(s1.ID, term.Cwd{Path: "/dir2"}, false)
	state.followTerminalDirectory(s1)
	state.Wake()
	if tab.view.path != "/dir1" || tab.view.navigation.path == "/dir2" {
		t.Fatalf("terminal session hijacked standalone host tab: path=%q nav=%q", tab.view.path, tab.view.navigation.path)
	}
}

func TestDockedOpenSFTPUsesActiveTabReportedDirectory(t *testing.T) {
	state, s1, s2, _, remote2 := openTwoSameHostSSHSessions(t)
	// s1 previously browsed /dir1, populating the host-wide last remote directory.
	state.openSFTP(s1)
	waitSFTP(t, state, s1, func(view *sftpView) bool { return !view.busy })
	state.listSFTP(s1.files, "/dir1")
	waitSFTP(t, state, s1, func(view *sftpView) bool { return !view.busy && view.path == "/dir1" })
	if got := state.lastSFTPRemoteDir(s1.host, s1.Address); got != "/dir1" {
		t.Fatalf("lastSFTPRemoteDir = %q, want /dir1", got)
	}

	// s2 has its own reported directory (/dir2) and no saved history yet.
	// Opening its docked panel must list /dir2 directly rather than /dir1.
	state.activeSessionID = s2.ID
	state.recordTerminalDirectory(s2.ID, term.Cwd{Path: "/dir2"}, false)
	state.openSFTP(s2)
	waitSFTP(t, state, s2, func(view *sftpView) bool { return !view.busy && view.path == "/dir2" })
	if reads := remote2.readCount("/dir1"); reads != 0 {
		t.Fatalf("docked openSFTP(s2) listed s1's /dir1 %d times before /dir2", reads)
	}

	// With follow disabled, a fresh tab with no saved history still falls back to lastSFTPRemoteDir.
	state.closeSFTP(s2)
	s2.fileHistory = [2]sftpSavedHistory{}
	state.rememberSFTPLastRemote(s1.host, s1.Address, "/dir1")
	state.sftpFollowOff = true
	state.openSFTP(s2)
	waitSFTP(t, state, s2, func(view *sftpView) bool { return !view.busy && view.path == "/dir1" })
}

type reportedHomeEndpoint struct {
	id      string
	changed atomic.Bool
}

func (e *reportedHomeEndpoint) NeedsReverify(initial bool) bool { return initial && e.changed.Load() }
func (e *reportedHomeEndpoint) EndpointIdentity() string        { return e.id }

// A bastion can switch assets without changing the path in the prompt.
// Refresh must list the new asset even when the first prompt reported HOME.
func TestDockedOpenSFTPReverifiesReportedHome(t *testing.T) {
	state, _, conn, _ := liveSession(t)
	t.Cleanup(state.Close)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	const home = "/home/test"
	setAsset := func(id string) *reportedHomeEndpoint {
		ep := &reportedHomeEndpoint{id: id}
		remote := &workbenchSFTPRemote{
			cwd:     home,
			entries: map[string][]os.FileInfo{home: {workbenchFileInfo{name: id, mode: 0o644}}},
		}
		conn.mu.Lock()
		conn.sftp = sftpclient.WithEndpoint(remote, ep)
		conn.mu.Unlock()
		return ep
	}
	first := setAsset("first")
	state.recordTerminalDirectory(session.ID, term.Cwd{Path: home}, false)
	state.openSFTP(session)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == home })
	view := session.files
	if got := view.worker.LastEndpointIdentity(); got != "first" {
		t.Fatalf("initial endpoint = %q", got)
	}
	setAsset("second")
	first.changed.Store(true)
	state.refreshSFTPDirectory(view, home)
	if !view.reverifyPending {
		t.Fatal("refresh skipped endpoint verification at the reported home")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && !view.reverifyPending })
	if got := view.worker.LastEndpointIdentity(); got != "second" || len(view.rows) != 1 || view.rows[0].entry.Name != "second" {
		t.Fatalf("refreshed endpoint = %q, rows = %+v", got, view.rows)
	}
}
