package workbench

import (
	"os"
	"testing"

	"motty/internal/sshconn"
	"motty/internal/term"
)

func TestTerminalStartupDirectoryResolution(t *testing.T) {
	state := newTestState(t, testOptions(t))
	// An explicit File transfer action uses the terminal's folder even when
	// automatic following is off.
	state.sftpFollowOff = true

	session := &Session{
		host: Host{Protocol: protocolSSH},
		term: &terminal{},
	}
	session.term.reportedDirectory = term.Cwd{Path: "/srv/live"}
	session.startDirectory = "/srv/remembered"
	if dir, ok := state.terminalStartupDirectory(session); !ok || dir != "/srv/live" {
		t.Fatalf("live report = %q (%v), want /srv/live", dir, ok)
	}

	session.term.reportedDirectory = term.Cwd{}
	if dir, ok := state.terminalStartupDirectory(session); !ok || dir != "/srv/remembered" {
		t.Fatalf("remembered prompt folder = %q (%v), want /srv/remembered", dir, ok)
	}

	session.term.reportedDirectory = term.Cwd{Path: "relative/not/absolute"}
	if dir, ok := state.terminalStartupDirectory(session); !ok || dir != "/srv/remembered" {
		t.Fatalf("invalid report = %q (%v), want /srv/remembered", dir, ok)
	}

	session.containerCommand = "docker exec -it app sh"
	if _, ok := state.terminalStartupDirectory(session); ok {
		t.Fatal("container terminal must not supply the host's startup folder")
	}
	session.containerCommand = ""

	windows := &Session{
		host: Host{Protocol: protocolSSH, System: sshconn.SystemWindows},
		term: &terminal{reportedDirectory: term.Cwd{Path: `C:\Users\me\proj`}},
	}
	if dir, ok := state.terminalStartupDirectory(windows); !ok || dir != "/C:/Users/me/proj" {
		t.Fatalf("Windows native path = %q (%v), want /C:/Users/me/proj", dir, ok)
	}
	windows.term.reportedDirectory = term.Cwd{Path: `\\wsl.localhost\Ubuntu\home\me`}
	if _, ok := state.terminalStartupDirectory(windows); ok {
		t.Fatal("UNC path has no SFTP name and must not be offered")
	}
}

func TestWindowsOSC99SuppliesTerminalStartupDirectory(t *testing.T) {
	state := newTestState(t, testOptions(t))
	screen := term.New(80, 24, 0)
	screen.Write([]byte("\x1b]9;9;C:\\Users\\me\\proj\x07"))
	cwd, ok := screen.WorkingDirectory()
	if !ok || cwd.Path != `C:\Users\me\proj` {
		t.Fatalf("OSC 9;9 report = %+v (%v), want C:\\Users\\me\\proj", cwd, ok)
	}
	session := &Session{
		ID:   42,
		host: Host{Protocol: protocolSSH, System: sshconn.SystemWindows},
		term: &terminal{screen: screen},
	}
	state.sessions = append(state.sessions, *session)
	live, ok := state.sessionByIDPointer(session.ID)
	if !ok {
		t.Fatal("test session not found")
	}
	state.recordTerminalDirectory(live.ID, cwd, false)
	if live.term.reportedDirectory.Path != "" || live.startDirectory != "" {
		t.Fatalf("Windows path leaked into remote following: reported=%q start=%q",
			live.term.reportedDirectory.Path, live.startDirectory)
	}
	if dir, ok := state.terminalStartupDirectory(live); !ok || dir != "/C:/Users/me/proj" {
		t.Fatalf("Windows OSC 9;9 startup dir = %q (%v), want /C:/Users/me/proj", dir, ok)
	}
}

func TestSFTPWorkspaceStartsAtTerminalCwdAheadOfStartupFolder(t *testing.T) {
	state, source, _, remote := openTestSFTP(t)
	state.sftpFollowOff = true
	remote.mu.Lock()
	remote.entries["/srv/startup"] = []os.FileInfo{
		workbenchFileInfo{name: "start.txt", mode: 0o644, size: 5},
	}
	remote.mu.Unlock()
	source.host.SFTPRemoteStart = "/srv/startup"
	source.term.reportedDirectory = term.Cwd{Path: "/home/test/docs"}

	state.closeSFTP(source)
	source.fileHistory = [2]sftpSavedHistory{}
	remote.mu.Lock()
	remote.reads = nil
	remote.mu.Unlock()

	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy && rt.folder().path == "/home/test/docs"
	})
	remote.mu.Lock()
	reads := append([]string(nil), remote.reads...)
	remote.mu.Unlock()
	if len(reads) == 0 || reads[0] != "/home/test/docs" {
		t.Fatalf("first listing = %v, want /home/test/docs first", reads)
	}
	if got := remote.readCount("/srv/startup"); got != 0 {
		t.Fatalf("startup folder listed %d times, want 0", got)
	}

	// Opening file transfer again on the same session moves its existing tab
	// to the terminal's current directory.
	w.navigateTab(w.testRemoteTab(), "/home/test")
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && !rt.view.busy && rt.folder().path == "/home/test"
	})
	source.term.reportedDirectory = term.Cwd{Path: "/home/test/docs"}
	state.openSFTPWindow(source)
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && !rt.view.busy && rt.folder().path == "/home/test/docs"
	})
}

func TestDockedSFTPStartsAtTerminalCwdAheadOfStartupFolder(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	state.sftpFollowOff = true
	remote.mu.Lock()
	remote.entries["/srv/startup"] = []os.FileInfo{
		workbenchFileInfo{name: "start.txt", mode: 0o644, size: 5},
	}
	remote.mu.Unlock()
	session.host.SFTPRemoteStart = "/srv/startup"
	session.term.reportedDirectory = term.Cwd{Path: "/home/test/docs"}

	state.closeSFTP(session)
	session.fileHistory = [2]sftpSavedHistory{}
	remote.mu.Lock()
	remote.reads = nil
	remote.mu.Unlock()

	state.openSFTP(session)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == "/home/test/docs"
	})
	remote.mu.Lock()
	reads := append([]string(nil), remote.reads...)
	remote.mu.Unlock()
	if len(reads) == 0 || reads[0] != "/home/test/docs" {
		t.Fatalf("first listing = %v, want /home/test/docs first", reads)
	}
	if got := remote.readCount("/srv/startup"); got != 0 {
		t.Fatalf("startup folder listed %d times, want 0", got)
	}
}

func TestTopBarFileTransferKeepsManuallyBrowsedFolder(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.sftpFollowOff = true
	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy
	})
	w.navigateTab(w.testRemoteTab(), "/home/test")
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && !rt.view.busy && rt.folder().path == "/home/test"
	})

	// Switching back to the terminal and clicking the top-bar File transfer
	// tab is a section switch, not a new explicit open: it must not discard
	// the folder the user browsed to by hand.
	source.term.reportedDirectory = term.Cwd{Path: "/home/test/docs"}
	state.setActiveSection(sectionTerminal)
	state.Click(hitPinnedSFTP)
	if state.activeSection != sectionSFTP {
		t.Fatalf("top-bar File transfer tab = %v, want sectionSFTP", state.activeSection)
	}
	if got := w.testRemoteTab().folder().path; got != "/home/test" {
		t.Fatalf("top-bar switch moved folder to %q, want /home/test", got)
	}
}

func TestDockedSFTPFallbackChainKeepsSavedAndLastDirectories(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	session.host.Transfer = transferSFTP
	session.host.SFTPRemoteStart = "/srv/startup"
	state.rememberSFTPLastRemote(session.host, session.Address, "/srv/last")
	remote.mu.Lock()
	for _, dir := range []string{"/srv/startup", "/srv/saved", "/srv/last"} {
		remote.entries[dir] = []os.FileInfo{
			workbenchFileInfo{name: "f.txt", mode: 0o644, size: 1},
		}
	}
	remote.mu.Unlock()

	markMissing := func(dir string) {
		t.Helper()
		remote.mu.Lock()
		if remote.missing == nil {
			remote.missing = map[string]bool{}
		}
		remote.missing[dir] = true
		remote.mu.Unlock()
	}
	reopenAt := func(want string) {
		t.Helper()
		state.closeSFTP(session)
		session.fileHistory = [2]sftpSavedHistory{{}, {path: "/srv/saved", endpoint: session.Address}}
		session.term.reportedDirectory = term.Cwd{Path: "/srv/cwd"}
		// A successful listing updates the remembered last folder, so restore
		// the distinct last-folder candidate before each reopen.
		state.rememberSFTPLastRemote(session.host, session.Address, "/srv/last")
		state.openSFTP(session)
		waitSFTP(t, state, session, func(view *sftpView) bool {
			return !view.busy && view.path == want
		})
	}

	// Terminal cwd -> startup folder -> saved path -> last remote folder ->
	// server's working directory, in that order.
	markMissing("/srv/cwd")
	reopenAt("/srv/startup")
	markMissing("/srv/startup")
	reopenAt("/srv/saved")
	markMissing("/srv/saved")
	reopenAt("/srv/last")
	markMissing("/srv/last")
	reopenAt("/home/test")
}

func TestTopBarFileTransferOpensSessionTabBesideLocalTab(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.revealPinnedSFTPTab()
	w := state.ensureSFTPWorkspaceOnEntry(false)
	if local := w.openLocalTab(0, t.TempDir(), false); local == nil {
		t.Fatal("failed to open local tab")
	}
	// The workspace has a local tab, but none for the active SSH session.
	source.term.reportedDirectory = term.Cwd{Path: "/home/test/docs"}
	state.setActiveSection(sectionTerminal)
	state.Click(hitPinnedSFTP)
	if state.activeSection != sectionSFTP {
		t.Fatalf("top-bar File transfer tab = %v, want sectionSFTP", state.activeSection)
	}
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy && rt.folder().path == "/home/test/docs"
	})
}

func TestTopBarFileTransferKeepsManuallyBrowsedFolderForQuickConnect(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.sftpFollowOff = true
	// Quick-connect hosts are unsaved (ID 0); their tabs still match by
	// sourceSessionID, so a top-bar switch must not reset manual browsing.
	source.host.ID = 0
	source.HostID = 0
	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy
	})
	w.navigateTab(w.testRemoteTab(), "/home/test")
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && !rt.view.busy && rt.folder().path == "/home/test"
	})

	source.term.reportedDirectory = term.Cwd{Path: "/home/test/docs"}
	state.setActiveSection(sectionTerminal)
	state.Click(hitPinnedSFTP)
	if state.activeSection != sectionSFTP {
		t.Fatalf("top-bar File transfer tab = %v, want sectionSFTP", state.activeSection)
	}
	if got := w.testRemoteTab().folder().path; got != "/home/test" {
		t.Fatalf("top-bar switch moved quick-connect folder to %q, want /home/test", got)
	}
}

// Focusing the top-bar File transfer tab must still release the active
// session's idle sidebar SFTP panel when the workspace already holds a tab for
// that session. The suspension sits on the entry action, not on the new-tab
// path alone.
func TestTopBarFileTransferSuspendsIdleSidebarPanel(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy
	})
	if source.files == nil || source.files.worker == nil {
		t.Fatal("sidebar SFTP panel had no worker to suspend")
	}

	// Returning to the terminal can schedule a sidebar prefetch, and a busy
	// panel (including one still prefetching) keeps its worker by design: let
	// it drain so the click exercises the idle suspension.
	state.setActiveSection(sectionTerminal)
	waitSFTP(t, state, source, func(view *sftpView) bool {
		return !view.panelBusy() && view.worker != nil
	})
	state.Click(hitPinnedSFTP)
	if state.activeSection != sectionSFTP {
		t.Fatalf("top-bar File transfer tab = %v, want sectionSFTP", state.activeSection)
	}
	if source.files.worker != nil {
		t.Fatal("top-bar File transfer focus kept the idle sidebar worker")
	}
}

// The command palette entry suspends the active session's idle sidebar panel
// even when the workspace tab already exists and the click only focuses it.
func TestCommandPaletteFileTransferSuspendsIdleSidebarPanel(t *testing.T) {
	state, source, _, _ := openTestSFTP(t)
	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	waitSFTPWorkspace(t, state, func() bool {
		rt := w.testRemoteTab()
		return rt != nil && rt.ready() && !rt.view.busy
	})
	waitSFTP(t, state, source, func(view *sftpView) bool {
		return !view.panelBusy() && view.worker != nil
	})
	if source.files == nil || source.files.worker == nil {
		t.Fatal("sidebar SFTP panel had no worker to suspend")
	}

	state.openSFTPFromCommandPalette()
	if source.files.worker != nil {
		t.Fatal("command palette File transfer kept the idle sidebar worker")
	}
}
