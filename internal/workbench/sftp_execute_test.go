package workbench

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/charset"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func seedIdlePrompt(t *testing.T, state *State, session *Session, shell *fakeShell) {
	t.Helper()
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "user@host:~$ " + folderSyncMarker(session, "B"))
	state.Wake()
	if !state.terminalExecuteReady(session) {
		t.Fatalf("expected session to reach idle prompt (promptReady=%v dirty=%v alt=%v)",
			session.term.promptReady, session.term.promptDirty, session.term.screen.Modes().AltScreen)
	}
}

func TestSFTPEntryExecutableAndCommand(t *testing.T) {
	linuxSession := &Session{HostID: 1, host: Host{ID: 1, Protocol: protocolSSH, Address: "10.0.0.1", Port: 22, User: "root"}}
	winSession := &Session{HostID: 2, host: Host{ID: 2, Protocol: protocolSSH, Address: "10.0.0.2", Port: 22, User: "admin", System: sshconn.SystemWindows}}

	tests := []struct {
		name    string
		session *Session
		entry   sftpclient.Entry
		want    bool
		cmd     string
	}{
		{
			name:    "executable binary",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "deploy", Mode: 0o755},
			want:    true,
			cmd:     "cd -- '/srv/app' && './deploy'",
		},
		{
			name:    "sh script without +x",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "run task.sh", Mode: 0o644},
			want:    true,
			cmd:     "cd -- '/srv/app' && sh -- './run task.sh'",
		},
		{
			name:    "sh script with +x runs directly",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "start.sh", Mode: 0o755},
			want:    true,
			cmd:     "cd -- '/srv/app' && './start.sh'",
		},
		{
			name:    "python script without +x",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "job.py", Mode: 0o644},
			want:    true,
			cmd:     "cd -- '/srv/app' && python3 -- './job.py'",
		},
		{
			name:    "plain text file",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "notes.txt", Mode: 0o644},
			want:    false,
		},
		{
			name:    "directory with +x",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "bin", Mode: os.ModeDir | 0o755},
			want:    false,
		},
		{
			name:    "broken symlink",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "broken.sh", Mode: os.ModeSymlink | 0o777, LinkTarget: "missing.sh", LinkBroken: true},
			want:    false,
		},
		{
			name:    "unresolved symlink is not assumed executable",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "unresolved.sh", Mode: os.ModeSymlink | 0o777},
			want:    false,
		},
		{
			name:    "symlink to non-executable regular file",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "notes-link", Mode: os.ModeSymlink | 0o777, LinkTarget: "notes.txt", LinkMode: 0o644},
			want:    false,
		},
		{
			name:    "symlink to non-executable script uses interpreter fallback",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "run.sh", Mode: os.ModeSymlink | 0o777, LinkTarget: "target.sh", LinkMode: 0o644},
			want:    true,
			cmd:     "cd -- '/srv/app' && sh -- './run.sh'",
		},
		{
			name:    "extensionless symlink to non-executable script uses target interpreter",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "run-job", Mode: os.ModeSymlink | 0o777, LinkTarget: "/opt/scripts/job.sh", LinkMode: 0o644},
			want:    true,
			cmd:     "cd -- '/srv/app' && sh -- './run-job'",
		},
		{
			name:    "symlink to executable binary runs directly",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "tool-link", Mode: os.ModeSymlink | 0o777, LinkTarget: "tool", LinkMode: 0o755},
			want:    true,
			cmd:     "cd -- '/srv/app' && './tool-link'",
		},
		{
			name:    "symlink to directory named .sh",
			session: linuxSession,
			entry:   sftpclient.Entry{Name: "dir.sh", Mode: os.ModeSymlink | 0o777, LinkTarget: "dir", LinkDir: true, LinkMode: os.ModeDir | 0o755},
			want:    false,
		},
		{
			name:    "windows ssh host excluded",
			session: winSession,
			entry:   sftpclient.Entry{Name: "run.sh", Mode: 0o755},
			want:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sftpEntryExecutable(tc.session, tc.entry); got != tc.want {
				t.Fatalf("sftpEntryExecutable = %v, want %v", got, tc.want)
			}
			if tc.want {
				if got := sftpExecuteCommand("/srv/app", tc.entry); got != tc.cmd {
					t.Fatalf("sftpExecuteCommand = %q, want %q", got, tc.cmd)
				}
			}
		})
	}
}

func TestDockedSFTPPaintedMenuExecutesAndFocusesTerminal(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	shell := fake.shell(t)
	seedIdlePrompt(t, state, session, shell)

	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "deploy.sh", size: 24, mode: 0o644, when: time.Unix(1_700_000_300, 0)},
		workbenchFileInfo{name: "tool", size: 64, mode: 0o755, when: time.Unix(1_700_000_400, 0)},
	)
	remote.mu.Unlock()

	state.listSFTP(session.files, "/home/test")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && len(view.rows) == 4
	})

	driver := modalEventDriverSize(t, state, 1280, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	// Open painted context menu on non-executable notes.txt -> Execute must not appear.
	session.files.sftpFolder.clearSelection()
	notesTarget := clickSFTPRow(t, state, session.files, "notes.txt")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: notesTarget})
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if _, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitSFTPMenuExecute); ok {
		t.Fatal("notes.txt should not paint Execute in context menu")
	}
	state.sftpMenu.open = false

	// Open painted context menu on deploy.sh (0644) -> Execute is enabled and dispatches via real headless click.
	session.files.sftpFolder.clearSelection()
	deployTarget := clickSFTPRow(t, state, session.files, "deploy.sh")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: deployTarget})
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	execHit, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitSFTPMenuExecute)
	if !ok || execHit.Disabled {
		t.Fatalf("expected enabled painted Execute menu row, got ok=%v disabled=%v", ok, execHit.Disabled)
	}

	shell.mu.Lock()
	before := len(shell.input)
	shell.mu.Unlock()

	if err := driver.Click(execHit.Bounds.X+execHit.Bounds.Width/2, execHit.Bounds.Y+execHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	shell.mu.Lock()
	written := string(shell.input[before:])
	shell.mu.Unlock()
	want := "cd -- '/home/test' && sh -- './deploy.sh'\r"
	if written != want {
		t.Fatalf("terminal input = %q, want %q", written, want)
	}
	session.term.pageIdentity(session.ID)
	wantFocus := state.paneIdentity(session, session.term.controlID)
	if gotFocus := driver.Snapshot().Focused; gotFocus != wantFocus {
		t.Fatalf("headless focus = %v, want terminal focus %v", gotFocus, wantFocus)
	}

	// Re-arm idle prompt and test +x binary execution through painted menu dispatch.
	seedIdlePrompt(t, state, session, shell)
	session.files.sftpFolder.clearSelection()
	toolTarget := clickSFTPRow(t, state, session.files, "tool")
	state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: toolTarget})
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	execHit, ok = hitByIDSnapshot(driver.Snapshot().Hits, hitSFTPMenuExecute)
	if !ok || execHit.Disabled {
		t.Fatalf("expected enabled painted Execute menu row for tool, got ok=%v disabled=%v", ok, execHit.Disabled)
	}
	shell.mu.Lock()
	before = len(shell.input)
	shell.mu.Unlock()
	if err := driver.Click(execHit.Bounds.X+execHit.Bounds.Width/2, execHit.Bounds.Y+execHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	shell.mu.Lock()
	written = string(shell.input[before:])
	shell.mu.Unlock()
	want = "cd -- '/home/test' && './tool'\r"
	if written != want {
		t.Fatalf("terminal input = %q, want %q", written, want)
	}
}

func TestDockedSFTPExecuteGuardsBusyDirtyAltScreenAndPasswordPrompt(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, state *State, session *Session, shell *fakeShell)
	}{
		{
			name: "running command (not at idle prompt)",
			setup: func(t *testing.T, state *State, session *Session, shell *fakeShell) {
				seedIdlePrompt(t, state, session, shell)
				shell.say(folderSyncMarker(session, "C") + "running...\r\n")
				state.Wake()
			},
		},
		{
			name: "dirty prompt",
			setup: func(t *testing.T, state *State, session *Session, shell *fakeShell) {
				seedIdlePrompt(t, state, session, shell)
				session.term.promptDirty = true
			},
		},
		{
			name: "alt screen application",
			setup: func(t *testing.T, state *State, session *Session, shell *fakeShell) {
				seedIdlePrompt(t, state, session, shell)
				shell.say("\x1b[?1049h")
				state.Wake()
			},
		},
		{
			name: "password prompt",
			setup: func(t *testing.T, state *State, session *Session, shell *fakeShell) {
				seedIdlePrompt(t, state, session, shell)
				shell.say("\r\x1b[2K[sudo] password for user: ")
				state.Wake()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, session, fake, remote := openTestSFTP(t)
			shell := fake.shell(t)
			remote.mu.Lock()
			remote.entries["/home/test"] = append(remote.entries["/home/test"],
				workbenchFileInfo{name: "deploy.sh", size: 24, mode: 0o755, when: time.Unix(1_700_000_300, 0)},
			)
			remote.mu.Unlock()
			state.listSFTP(session.files, "/home/test")
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && len(view.rows) == 3
			})

			tc.setup(t, state, session, shell)

			size := gfx.Size{Width: 1280, Height: 800}
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			target := clickSFTPRow(t, state, session.files, "deploy.sh")
			state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: target})
			canvas = gfx.Canvas{}
			state.Paint(&canvas, size)
			execHit, ok := hitByID(&canvas, hitSFTPMenuExecute)
			if !ok || !execHit.Disabled {
				t.Fatalf("expected disabled painted Execute menu row, got ok=%v disabled=%v", ok, execHit.Disabled)
			}

			shell.mu.Lock()
			before := len(shell.input)
			shell.mu.Unlock()

			state.executeRemoteSFTP(session, session.files)

			shell.mu.Lock()
			written := string(shell.input[before:])
			shell.mu.Unlock()
			if written != "" {
				t.Fatalf("expected no input sent to busy terminal, got %q", written)
			}
			if session.files.status.text != state.messages.SFTPExecuteTerminalBusy {
				t.Fatalf("status = %q, want %q", session.files.status.text, state.messages.SFTPExecuteTerminalBusy)
			}
		})
	}
}

func TestSFTPExecutePreservesRawNonUTF8FilenameBytes(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	shell := fake.shell(t)
	seedIdlePrompt(t, state, session, shell)

	gbkDir, err := charset.EncodeFilename("/srv/项目", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	gbkFile, err := charset.EncodeFilename("部署.sh", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	session.host.Encoding = "GBK"
	session.files.adoptSFTPFilenameEncoding("GBK")
	remote.mu.Lock()
	remote.entries[gbkDir] = []os.FileInfo{
		workbenchFileInfo{name: gbkFile, size: 16, mode: 0o644, when: time.Unix(1_700_000_300, 0)},
	}
	remote.mu.Unlock()

	state.listSFTP(session.files, gbkDir)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return !view.busy && view.path == gbkDir && len(view.rows) == 1
	})
	clickSFTPRow(t, state, session.files, gbkFile)

	shell.mu.Lock()
	before := len(shell.input)
	shell.mu.Unlock()

	state.executeRemoteSFTP(session, session.files)

	shell.mu.Lock()
	written := append([]byte(nil), shell.input[before:]...)
	shell.mu.Unlock()
	want := []byte("cd -- '" + gbkDir + "' && sh -- './" + gbkFile + "'\r")
	if !bytes.Equal(written, want) {
		t.Fatalf("raw terminal bytes = %x, want %x", written, want)
	}
	if strings.Contains(string(written), "项目") || strings.Contains(string(written), "部署") {
		t.Fatalf("expected raw GBK bytes rather than UTF-8 display text: %q", string(written))
	}
}

func TestSFTPWorkspacePaintedMenuExecuteAndFocus(t *testing.T) {
	state, source, w, _, rightTab, remote, _ := openSFTPWorkspaceFixture(t)
	shell := source.term.shell.(*fakeShell)
	seedIdlePrompt(t, state, source, shell)

	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "backup.sh", size: 32, mode: 0o755, when: time.Unix(1_700_000_500, 0)},
	)
	remote.mu.Unlock()

	state.listSFTP(rightTab.view, "/home/test")
	waitSFTPWorkspace(t, state, func() bool {
		return rightTab.ready() && !rightTab.view.busy && len(rightTab.folder().rows) == 3
	})

	driver := modalEventDriverSize(t, state, 1280, 800)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	// Select backup.sh on right pane and open the workspace right-click menu.
	w.setActiveSide(1)
	rightTab.folder().clearSelection()
	idx := rowIndexOnSide(t, w, 1, "backup.sh")
	rightTab.folder().selectRow(idx, 0)
	w.ui.menuOpen = true
	w.ui.menuAt = gfx.Point{X: 700, Y: 200}

	// When the matched terminal is busy, Execute must be disabled in the painted workspace menu.
	source.term.promptDirty = true
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	execHit, ok := hitByIDSnapshot(driver.Snapshot().Hits, hitSFTPMenuExecute)
	if !ok || !execHit.Disabled {
		t.Fatalf("expected disabled painted Execute in workspace menu when terminal busy, got ok=%v disabled=%v", ok, execHit.Disabled)
	}

	// Restore idle prompt, repaint menu, and dispatch click via real headless click.
	source.term.promptDirty = false
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	execHit, ok = hitByIDSnapshot(driver.Snapshot().Hits, hitSFTPMenuExecute)
	if !ok || execHit.Disabled {
		t.Fatalf("expected enabled painted Execute in workspace menu, got ok=%v disabled=%v", ok, execHit.Disabled)
	}

	shell.mu.Lock()
	before := len(shell.input)
	shell.mu.Unlock()

	if err := driver.Click(execHit.Bounds.X+execHit.Bounds.Width/2, execHit.Bounds.Y+execHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}

	if state.activeSection != sectionTerminal || state.activeSessionID != source.ID {
		t.Fatalf("expected switch to terminal session %d, got section=%v session=%d", source.ID, state.activeSection, state.activeSessionID)
	}
	source.term.pageIdentity(source.ID)
	wantFocus := state.paneIdentity(source, source.term.controlID)
	if gotFocus := driver.Snapshot().Focused; gotFocus != wantFocus {
		t.Fatalf("headless focus = %v, want terminal focus %v", gotFocus, wantFocus)
	}
	shell.mu.Lock()
	written := string(shell.input[before:])
	shell.mu.Unlock()
	want := "cd -- '/home/test' && './backup.sh'\r"
	if written != want {
		t.Fatalf("terminal input = %q, want %q", written, want)
	}
}

func TestSFTPWorkspaceSessionMatchingExcludesContainerAndDifferentRoutes(t *testing.T) {
	state, source, w, _, rightTab, _, _ := openSFTPWorkspaceFixture(t)
	sourceShell := source.term.shell.(*fakeShell)
	seedIdlePrompt(t, state, source, sourceShell)

	// Detach rightTab from sourceSessionID/shared connection so route matching is exercised.
	rightTab.sourceSessionID = 0
	rightTab.sourceConn = nil
	rightTab.boundConn = nil
	rightTab.session.conn = &fakeConn{}
	rightTab.session.Address = "root@10.0.0.50:22"
	rightTab.session.jumpPath = "bastion-a"
	rightTab.session.proxyRoute = "socks5://127.0.0.1:1080"

	// Mutate source so it has the SAME HostID and Address but a DIFFERENT jump route.
	source.Address = "root@10.0.0.50:22"
	source.jumpPath = "bastion-b"
	source.proxyRoute = "socks5://127.0.0.1:1080"

	// Add a container session with exact same route: must be excluded because containerCommand != "".
	containerConn := &fakeConn{}
	containerConn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	containerShell := &fakeShell{done: make(chan struct{})}
	containerTerm := newTerminal(80, 24)
	containerTerm.shell = containerShell
	containerTerm.folderToken = "ctok"
	containerTerm.folderIntegrationSeen = true
	containerTerm.promptReady = true
	state.sessions = append(state.sessions, Session{
		ID:               state.nextSessionID,
		HostID:           source.HostID,
		Address:          rightTab.session.Address,
		jumpPath:         rightTab.session.jumpPath,
		proxyRoute:       rightTab.session.proxyRoute,
		host:             source.host,
		conn:             containerConn,
		phase:            sshconn.PhaseConnected,
		containerCommand: "docker exec -it app sh",
		term:             containerTerm,
	})
	state.nextSessionID++

	// Neither the different-route session nor the container session may match.
	if idle, busy := state.matchTerminalSessionForSFTPTab(rightTab, false); idle != nil || busy {
		t.Fatalf("expected no match for different route / container session, got idle=%v busy=%v", idle, busy)
	}

	// Add a genuine host shell with the exact same dialed address, jump path, and proxy route.
	matchConn := &fakeConn{}
	matchConn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	matchShell := &fakeShell{done: make(chan struct{})}
	matchTerm := newTerminal(80, 24)
	matchTerm.shell = matchShell
	matchTerm.folderToken = "mtok"
	matchTerm.folderIntegrationSeen = true
	matchTerm.promptReady = true
	matchID := state.nextSessionID
	state.nextSessionID++
	state.sessions = append(state.sessions, Session{
		ID:         matchID,
		HostID:     source.HostID,
		Address:    rightTab.session.Address,
		jumpPath:   rightTab.session.jumpPath,
		proxyRoute: rightTab.session.proxyRoute,
		host:       source.host,
		conn:       matchConn,
		phase:      sshconn.PhaseConnected,
		term:       matchTerm,
	})

	idle, busy := state.matchTerminalSessionForSFTPTab(rightTab, false)
	if busy || idle == nil || idle.ID != matchID {
		t.Fatalf("expected exact route host shell %d, got idle=%v busy=%v", matchID, idle, busy)
	}
	_ = w
}

func TestSFTPWorkspaceNewTerminalRunsOnceAndNotOnReconnect(t *testing.T) {
	state, _, w, _, rightTab, remote, _ := openSFTPWorkspaceFixture(t)

	// Prepare a standalone remote host with no live terminal session matching it.
	standaloneRemote := &workbenchSFTPRemote{
		cwd: "/srv/scripts",
		entries: map[string][]os.FileInfo{
			"/srv/scripts": {
				workbenchFileInfo{name: "run.sh", size: 20, mode: 0o644, when: time.Unix(1_700_000_600, 0)},
			},
		},
	}
	sftpConn := &fakeConn{sftp: standaloneRemote}
	sftpConn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	host := Host{
		ID:           909,
		CatalogID:    "h-standalone",
		Label:        "standalone",
		Protocol:     protocolSSH,
		Address:      "10.0.0.99",
		Port:         22,
		User:         "root",
		LoginCommand: "",
	}
	state.hosts = append(state.hosts, host)

	var dialedConns []*fakeConn
	state.options.Dial = func(sshconn.Config) Connection {
		if len(dialedConns) == 0 {
			dialedConns = append(dialedConns, sftpConn)
			return sftpConn
		}
		c := &fakeConn{sftp: standaloneRemote}
		dialedConns = append(dialedConns, c)
		return c
	}

	tab := w.openRemoteTabFromHost(1, host, "", false)
	waitSFTPWorkspace(t, state, func() bool {
		return tab.ready() && !tab.view.busy && tab.folder().path == "/srv/scripts" && len(tab.folder().rows) == 1
	})
	_ = remote
	_ = rightTab

	w.setActiveSide(1)
	tab.folder().clearSelection()
	tab.folder().selectRow(0, 0)

	// Trigger Execute when no matching terminal session exists -> creates new terminal without mutating LoginCommand.
	w.fileAction(1, hitSFTPExecute)

	if len(dialedConns) != 2 {
		t.Fatalf("expected 1 new terminal dial (total 2 dials), got %d", len(dialedConns))
	}
	created, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || created.HostID != host.ID {
		t.Fatalf("expected active new session for host %d, got ok=%v session=%+v", host.ID, ok, created)
	}
	if created.host.LoginCommand != "" {
		t.Fatalf("Host.LoginCommand must not be mutated, got %q", created.host.LoginCommand)
	}

	// Bring the new terminal connection up and emit an idle shell prompt -> script runs ONCE.
	termConn := dialedConns[1]
	termConn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	termShell := termConn.shell(t)
	termShell.say(folderSyncMarker(created, "C") + folderSyncMarker(created, "A") + "user@host:~$ " + folderSyncMarker(created, "B"))
	state.Wake()

	termShell.mu.Lock()
	firstWritten := string(termShell.input)
	termShell.mu.Unlock()
	want := "cd -- '/srv/scripts' && sh -- './run.sh'\r"
	if !strings.Contains(firstWritten, want) {
		t.Fatalf("new terminal input = %q, want %q", firstWritten, want)
	}

	// Reconnect the terminal session and emit another idle prompt -> script must NOT run a second time.
	state.reconnect(created)
	if len(dialedConns) != 3 {
		t.Fatalf("expected reconnect dial (total 3 dials), got %d", len(dialedConns))
	}
	reconnConn := dialedConns[2]
	reconnConn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
	state.Wake()
	reconnShell := reconnConn.shell(t)
	seedIdlePrompt(t, state, created, reconnShell)

	reconnShell.mu.Lock()
	secondWritten := string(reconnShell.input)
	reconnShell.mu.Unlock()
	if strings.Contains(secondWritten, "run.sh") {
		t.Fatalf("script must not execute again on reconnect, got %q", secondWritten)
	}
}
