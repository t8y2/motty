package workbench

import (
	"os"
	"strings"
	"testing"
	"time"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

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
			entry:   sftpclient.Entry{Name: "broken.sh", Mode: os.ModeSymlink | 0o777, LinkBroken: true},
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

func TestDockedSFTPMenuShowsAndExecutesRemoteScriptInTerminal(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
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

	// Non-executable notes.txt should NOT show Execute.
	session.files.sftpFolder.clearSelection()
	clickSFTPRow(t, state, session.files, "notes.txt")
	if sftpMenuRowIDs(state.sftpMenuRows(session, session.files))[hitSFTPMenuExecute] {
		t.Fatal("notes.txt should not show Execute in right-click menu")
	}

	// Select deploy.sh (0644) -> should show Execute and run via sh in terminal.
	session.files.sftpFolder.clearSelection()
	clickSFTPRow(t, state, session.files, "deploy.sh")
	if !sftpMenuRowIDs(state.sftpMenuRows(session, session.files))[hitSFTPMenuExecute] {
		t.Fatal("deploy.sh should show Execute in right-click menu")
	}
	shell := fake.shell(t)
	shell.mu.Lock()
	before := len(shell.input)
	shell.mu.Unlock()

	state.chooseSFTPMenu(hitSFTPMenuExecute)

	shell.mu.Lock()
	written := string(shell.input[before:])
	shell.mu.Unlock()
	want := "cd -- '/home/test' && sh -- './deploy.sh'\r"
	if written != want {
		t.Fatalf("terminal input = %q, want %q", written, want)
	}

	// Select executable binary tool (0755) -> should run directly via ./tool.
	session.files.sftpFolder.clearSelection()
	clickSFTPRow(t, state, session.files, "tool")
	shell.mu.Lock()
	before = len(shell.input)
	shell.mu.Unlock()

	state.chooseSFTPMenu(hitSFTPMenuExecute)

	shell.mu.Lock()
	written = string(shell.input[before:])
	shell.mu.Unlock()
	want = "cd -- '/home/test' && './tool'\r"
	if written != want {
		t.Fatalf("terminal input = %q, want %q", written, want)
	}
}

func TestSFTPWorkspaceExecuteSwitchesToTerminalAndRunsScript(t *testing.T) {
	state, source, w, _, rightTab, remote, _ := openSFTPWorkspaceFixture(t)
	remote.mu.Lock()
	remote.entries["/home/test"] = append(remote.entries["/home/test"],
		workbenchFileInfo{name: "backup.sh", size: 32, mode: 0o755, when: time.Unix(1_700_000_500, 0)},
	)
	remote.mu.Unlock()

	state.listSFTP(rightTab.view, "/home/test")
	waitSFTPWorkspace(t, state, func() bool {
		return rightTab.ready() && !rightTab.view.busy && len(rightTab.folder().rows) == 3
	})

	w.setActiveSide(1)
	rightTab.folder().clearSelection()
	idx := rowIndexOnSide(t, w, 1, "backup.sh")
	rightTab.folder().selectRow(idx, 0)

	// Verify Execute is present in the workspace right-click menu.
	execID := sftpWindowMenuActions.At(sftpWindowActionIndex(hitSFTPExecute))
	if !sftpMenuRowIDs(w.windowMenuRows())[execID] {
		t.Fatal("backup.sh should show Execute in SFTP workspace right-click menu")
	}

	shell := source.term.shell.(*fakeShell)
	shell.mu.Lock()
	before := len(shell.input)
	shell.mu.Unlock()

	w.fileAction(1, hitSFTPExecute)

	if state.activeSection != sectionTerminal || state.activeSessionID != source.ID {
		t.Fatalf("expected switch to terminal session %d, got section=%v session=%d", source.ID, state.activeSection, state.activeSessionID)
	}
	shell.mu.Lock()
	written := string(shell.input[before:])
	shell.mu.Unlock()
	if !strings.Contains(written, "cd -- '/home/test' && './backup.sh'\r") {
		t.Fatalf("terminal input = %q, want command for backup.sh", written)
	}
}
