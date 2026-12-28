package workbench

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	"motty/internal/term"
	"motty/internal/zmodem"
)

// terminalRZFixture opens an SSH terminal at an integrated prompt in dir and
// answers the host's rz probe. The SFTP fixture is ready for a fallback.
func terminalRZFixture(t *testing.T, dir string, rzAvailable bool) (*State, *Session, *fakeShell, *workbenchSFTPRemote) {
	t.Helper()
	state, session, fake, remote := openTestSFTP(t)
	availability := sshconn.RZMissing
	if rzAvailable {
		availability = sshconn.RZAvailable
	}
	fake.mu.Lock()
	fake.rzAvailability = availability
	fake.mu.Unlock()
	state.probeShellRZ(session)
	waitUntil(t, state, "the rz probe", func() bool { return session.shellRZ == availability })
	tr := session.term
	tr.integrated = true
	tr.commandReporting = true
	tr.folderIntegrationSeen = true
	tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0
	shell := fake.shell(t)
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") +
		"\x1b]7;file://host" + dir + "\a" + "root@e2e:# " + folderSyncMarker(session, "B"))
	state.Wake()
	if !tr.promptIdle() {
		t.Fatalf("fixture did not reach promptIdle: ready=%v started=%v dirty=%v sub=%d", tr.promptReady, tr.promptStarted, tr.promptDirty, tr.submittedLines)
	}
	if tr.reportedDirectory.Path != dir {
		t.Fatalf("reported folder = %q, want %q", tr.reportedDirectory.Path, dir)
	}
	return state, session, shell, remote
}

// dropFilesOnTerminal sends a system file drop at the centre of the session's
// terminal pane.
func dropFilesOnTerminal(t *testing.T, state *State, session *Session, paths ...string) gfx.EventResult {
	t.Helper()
	return state.FileDrop(terminalFileDropEvent(t, state, session, paths...))
}

func terminalFileDropEvent(t *testing.T, state *State, session *Session, paths ...string) gfx.FileDropEvent {
	t.Helper()
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&gfx.Canvas{}, size)
	pane, ok := state.paneForSession(session.ID)
	if !ok {
		t.Fatalf("session %d has no pane", session.ID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
	return gfx.FileDropEvent{
		Phase: gfx.FileDropDrop,
		X:     bounds.X + bounds.Width/2,
		Y:     bounds.Y + bounds.Height/2,
		Paths: paths,
	}
}

func typedAfter(before, after string) string {
	if !strings.HasPrefix(after, before) {
		return after
	}
	return after[len(before):]
}

func remoteFileContent(remote *workbenchSFTPRemote, name string) []byte {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	return append([]byte(nil), remote.files[name]...)
}

func waitRZDropNotice(t *testing.T, state *State, session *Session, wantKind components.ToastType) fileNotice {
	t.Helper()
	waitUntil(t, state, "the drop notice", func() bool {
		if session.rzsz != nil || session.transfer.phase != transferNone || len(state.fileNotices.items) == 0 {
			return false
		}
		item := state.fileNotices.items[len(state.fileNotices.items)-1]
		return item.kind == wantKind
	})
	return state.fileNotices.items[len(state.fileNotices.items)-1]
}

// serveRZDrop makes the fake remote shell start lrzsz's receiving end when the
// dropped command is typed, then answer its ZMODEM bytes.
func serveRZDrop(shell *fakeShell, receiver *zmodem.Receiver) {
	var mu sync.Mutex
	started := false
	shell.onWrite = func(p []byte) {
		mu.Lock()
		defer mu.Unlock()
		if !started {
			if !strings.Contains(string(p), "rz -b -p") {
				return
			}
			started = true
			receiver.Feed([]byte(zrqinit))
			shell.say("rz waiting to receive.\r\n" + string(receiver.TakeOutput(nil)))
			return
		}
		receiver.Feed(p)
		if out := receiver.TakeOutput(nil); len(out) > 0 {
			shell.say(string(out))
		}
	}
}

// rzDropTarget holds the files a remote rz received and skips the named ones
// the way lrzsz does for an existing file.
type rzDropTarget struct {
	skip  map[string]bool
	files map[string]*memWriter
}

func (target *rzDropTarget) Open(info zmodem.FileInfo) (io.WriteCloser, error) {
	if target.skip[info.Name] {
		return nil, nil
	}
	if target.files == nil {
		target.files = map[string]*memWriter{}
	}
	writer := &memWriter{}
	target.files[info.Name] = writer
	return writer, nil
}

// After su the shell is root but SFTP still speaks for the login account, so a
// file dropped at the prompt is sent with rz as the shell's own user into the
// directory the hover names.
func TestDroppedFilesUseShellUserThroughRZ(t *testing.T) {
	dir := "/root/drop"
	state, session, shell, _ := terminalRZFixture(t, dir, true)
	payload := []byte("delivered through the shell's rz")
	local := filepath.Join(t.TempDir(), "root-note.txt")
	if err := os.WriteFile(local, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	before := shell.typed()

	target := &rzDropTarget{}
	receiver := zmodem.NewReceiver(target)
	serveRZDrop(shell, receiver)

	if result := dropFilesOnTerminal(t, state, session, local); !result.Handled {
		t.Fatal("the drop was not handled")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastSuccess)
	wantNotice := fmt.Sprintf(state.messages.Tools.DropTerminalDoneFmt, 1, dir)
	if notice.detail != wantNotice {
		t.Fatalf("notice = %q, want %q", notice.detail, wantNotice)
	}
	if line, _, _ := strings.Cut(typedAfter(before, shell.typed()), "\n"); line != "rz -b -p" {
		t.Fatalf("drop must leave the shell in its own directory, typed %q", line)
	}
	if got := target.files["root-note.txt"]; got == nil || !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("the remote rz received %v", target.files)
	}
	if session.term.transferHoldsInput {
		t.Fatal("the terminal stayed silent after the drop transfer")
	}
}

// An ordinary child bash can stop reporting directories without switching
// accounts. Its prompt permits rz, but its parent's last path is no target.
func TestTerminalDropInUnreportedChild(t *testing.T) {
	const stale = "/home/test"
	state, session, shell, remote := terminalRZFixture(t, stale, true)
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	shell.say(folderSyncMarker(session, "C") + "\r\ntest@host:/srv/app$ ")
	state.Wake()
	now += aiPromptQuiet + time.Second
	if !state.terminalDropShellReady(session, false) {
		t.Fatal("child prompt did not settle")
	}
	local := filepath.Join(t.TempDir(), "child.txt")
	if err := os.WriteFile(local, []byte("child"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := &rzDropTarget{}
	serveRZDrop(shell, zmodem.NewReceiver(target))
	before := shell.typed()
	event := terminalFileDropEvent(t, state, session, local)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	_, texts := paintedTexts(state)
	m := state.messages.Tools
	if !contains(texts, fmt.Sprintf(m.DropTerminalUploadFmt, m.DropShellFolder)) {
		t.Fatal("hover did not identify the shell's current folder")
	}
	event.Phase = gfx.FileDropDrop
	if !state.FileDrop(event).Handled {
		t.Fatal("child drop declined")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastSuccess)
	if line, _, _ := strings.Cut(typedAfter(before, shell.typed()), "\n"); line != "rz -b -p" || notice.detail != fmt.Sprintf(m.DropTerminalDoneFmt, 1, m.DropShellFolder) {
		t.Fatalf("child input %q, notice %q", line, notice.detail)
	}
	if target.files["child.txt"] == nil || target.files["child.txt"].String() != "child" || len(remoteFileContent(remote, stale+"/child.txt")) != 0 {
		t.Fatal("the child shell did not receive the file exclusively")
	}
}

func checkTerminalFolderDrop(t *testing.T, state *State, session *Session, shell *fakeShell, remote *workbenchSFTPRemote, dir string) {
	t.Helper()
	local := filepath.Join(t.TempDir(), "drop.txt")
	if err := os.WriteFile(local, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := shell.typed()
	event := terminalFileDropEvent(t, state, session, local)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	_, texts := paintedTexts(state)
	m := state.messages.Tools
	want := fmt.Sprintf(m.DropTerminalUploadFmt, dir)
	for _, text := range texts {
		if text == want || strings.Contains(text, m.DropChooseSFTPFolder) || text == fmt.Sprintf(m.DropTerminalUploadFmt, m.DropShellFolder) {
			t.Logf("hover: %s", text)
		}
	}
	if !contains(texts, want) || contains(texts, m.DropChooseSFTPFolder) {
		t.Errorf("expected hover %q", want)
	}
	event.Phase = gfx.FileDropDrop
	handled := state.FileDrop(event).Handled
	if job := session.rzsz; job != nil {
		state.abortRZSZ(job, context.Canceled)
		t.Fatal("drop typed rz into an unfinished line")
	}
	if !handled || shell.typed() != before || len(session.files.transfers) == 0 {
		t.Fatalf("expected a file transfer without shell input, extra input %q", typedAfter(before, shell.typed()))
	}
	waitUntil(t, state, "dropped file in "+dir, func() bool {
		return string(remoteFileContent(remote, dir+"/drop.txt")) == "payload"
	})
}

func TestTerminalDropKeepsFolderWhileEditing(t *testing.T) {
	for _, test := range []struct {
		name string
		keys []string
		rz   bool
	}{
		{"pending text", []string{"x"}, true},
		{"erase", []string{"x", "\x7f"}, false},
		{"cursor", []string{"\x1b[D"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			const dir = "/home/test/docs"
			state, session, shell, remote := terminalRZFixture(t, dir, test.rz)
			now := time.Second
			state.options.Now = func() time.Duration { return now }
			for _, keys := range test.keys {
				session.term.send([]byte(keys))
			}
			// A slow echo can leave an empty-looking prompt on the screen.
			now += aiPromptQuiet + time.Second
			checkTerminalFolderDrop(t, state, session, shell, remote, dir)
		})
	}
}

func TestTerminalDropFollowsADBPromptAfterCommand(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	session.host.Protocol = protocolADB
	tr, shell := session.term, fake.shell(t)
	tr.resetFolderSync()
	report := func(id, dir string) {
		shell.say(adbDirectoryReportPrefix + tr.folderToken + ";" + id + ";file://localhost" + dir + "\a")
		state.Wake()
	}
	report("1", "/home/test")
	tr.send([]byte("cd docs\r"))
	report("1", "/home/test")
	state.terminalDirectory(session.ID, tr.reportedDirectory)
	event := terminalFileDropEvent(t, state, session)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	_, texts := paintedTexts(state)
	if state.terminalDrop.sftp || !contains(texts, state.messages.SFTPPickFolderTitle) || contains(texts, state.messages.Tools.DropChooseSFTPFolder) {
		t.Error("a redraw or panel replay authorized an upload or showed SSH login guidance on ADB")
	}
	const dir = "/home/test/docs"
	report("2", dir)
	checkTerminalFolderDrop(t, state, session, shell, remote, dir)
	seq := tr.followSeq
	tr.send([]byte("pwd\r"))
	report("3", dir)
	state.FileDrop(event)
	if !state.terminalDrop.sftp || state.terminalDrop.directory != dir || tr.followSeq == seq {
		t.Error("same-directory command did not restore the ADB destination and following")
	}
}

func TestTerminalDropRejectsUnconfirmedSFTPDirectory(t *testing.T) {
	for _, scenario := range []string{"submitted", "child", "new prompt without cwd", "panel only", "switched user", "login command"} {
		t.Run(scenario, func(t *testing.T) {
			state, session, shell, _ := terminalRZFixture(t, "/home/test", false)
			switch scenario {
			case "submitted":
				session.term.send([]byte("cd docs\r"))
				state.terminalDirectory(session.ID, session.term.reportedDirectory)
			case "child":
				shell.say(folderSyncMarker(session, "C") + "\r\ntest@host:/srv/app$ ")
			case "new prompt without cwd":
				shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "test@host:$ " + folderSyncMarker(session, "B"))
			case "panel only":
				session.term.reportedDirectory = term.Cwd{}
			case "switched user":
				session.term.injection.childDirectory = true
			case "login command":
				session.host.LoginCommand = "su -"
				session.term.injection.sharedToken = true
			}
			state.Wake()
			local := filepath.Join(t.TempDir(), "keep.txt")
			if err := os.WriteFile(local, []byte("private"), 0o600); err != nil {
				t.Fatal(err)
			}
			before := shell.typed()
			if !dropFilesOnTerminal(t, state, session, local).Handled || len(state.fileNotices.items) == 0 ||
				state.fileNotices.items[len(state.fileNotices.items)-1].detail != state.messages.Tools.DropChooseSFTPFolder {
				t.Error("missing explicit guidance to choose a file panel destination")
			}
			if len(session.files.transfers) != 0 || shell.typed() != before {
				t.Error("an unconfirmed SFTP destination must not start a transfer")
			}
		})
	}
}

func TestTerminalDropUnmarkedDirectoryOnlyFollowsPanel(t *testing.T) {
	state, session, shell, remote := terminalRZFixture(t, "/home/test", false)
	tr := session.term
	tr.resetFolderSync()
	state.sftpFollowOff = false
	shell.say("\x1b]7;file://nested/home/test/docs\a")
	state.Wake()
	if dir, ok := state.followedTerminalDirectory(session); !ok || dir != "/home/test/docs" {
		t.Fatal("a bare directory report should still drive panel following")
	}
	event := terminalFileDropEvent(t, state, session)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	if state.terminalDrop.sftp || state.terminalDrop.directory != "" {
		t.Fatal("a nested shell's directory authorized a login-account upload")
	}
	// The same path becomes a valid destination on the login shell's prompt.
	shell.say(folderSyncMarker(session, "A") + "\x1b]7;file://nested/home/test/docs\a" + "test@host:$ " + folderSyncMarker(session, "B"))
	state.Wake()
	checkTerminalFolderDrop(t, state, session, shell, remote, "/home/test/docs")
}

func TestTerminalDropResumesSFTPOnReturnFromManualChild(t *testing.T) {
	state, session, shell, _ := terminalRZFixture(t, "/home/test", false)
	session.term.injection.sharedToken = true
	session.term.injection.childDirectory = true
	shell.say(folderSyncMarker(session, "A") + "\x1b]7;file://host/home/test\a" + "test@host:~$ " + folderSyncMarker(session, "B"))
	state.Wake()
	event := terminalFileDropEvent(t, state, session)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	if !state.terminalDrop.sftp || state.terminalDrop.directory != "/home/test" {
		t.Fatal("the login shell's own prompt did not restore SFTP")
	}
}

func TestTerminalDropRequiresFreshReportEvenForSameDirectory(t *testing.T) {
	state, session, shell, _ := terminalRZFixture(t, "/home/test", false)
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "test@host:~$ " + folderSyncMarker(session, "B"))
	state.Wake()
	event := terminalFileDropEvent(t, state, session)
	event.Phase = gfx.FileDropOver
	state.terminalDirectory(session.ID, session.term.reportedDirectory)
	state.FileDrop(event)
	if state.terminalDrop.sftp {
		t.Fatal("a panel replay renewed the old report")
	}
	shell.say("\x1b]7;file://host/home/test\a")
	state.Wake()
	state.FileDrop(event)
	if !state.terminalDrop.sftp || state.terminalDrop.directory != "/home/test" {
		t.Fatal("a fresh report of the same path did not restore SFTP")
	}
	state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropLeave})
	if state.terminalDrop.session != 0 || len(session.files.transfers) != 0 {
		t.Fatal("leaving the terminal did not clear the hover")
	}
}

func TestTerminalDropCancelDoesNotRetryOverSFTP(t *testing.T) {
	state, session, _, _ := terminalRZFixture(t, "/home/test", true)
	local := filepath.Join(t.TempDir(), "cancel.txt")
	if err := os.WriteFile(local, []byte("cancel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !dropFilesOnTerminal(t, state, session, local).Handled || session.rzsz == nil {
		t.Fatal("drop did not arm rz")
	}
	state.abortRZSZ(session.rzsz, context.Canceled)
	if session.rzsz != nil || session.term.transferHoldsInput || len(session.files.transfers) != 0 {
		t.Fatal("cancel left a transfer active")
	}
}

// A command that returns to its prompt without rz starting fails at once with
// a reason, rather than waiting out the start timeout or falling back to SFTP
// under the login account.
func TestDropRZThatNeverStartsReportsWhy(t *testing.T) {
	dir := "/root/locked"
	state, session, shell, remote := terminalRZFixture(t, dir, true)
	local := filepath.Join(t.TempDir(), "blocked.txt")
	if err := os.WriteFile(local, []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell.onWrite = func(p []byte) {
		if !strings.Contains(string(p), "rz -b -p") {
			return
		}
		shell.say("bash: rz: command not found\r\n" +
			"\x1b]133;D;127;motty=" + session.term.folderToken + "\x07" +
			folderSyncMarker(session, "A") + "root@e2e:# " + folderSyncMarker(session, "B"))
	}

	if result := dropFilesOnTerminal(t, state, session, local); !result.Handled {
		t.Fatal("the drop was not handled")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastError)
	if !strings.Contains(notice.detail, state.messages.Tools.DropRZNotStarted) {
		t.Fatalf("notice = %q, want the rz start reason", notice.detail)
	}
	if session.term.transferHoldsInput || session.rzsz != nil {
		t.Fatal("the failed drop kept the shell")
	}
	if got := remoteFileContent(remote, "/home/test/blocked.txt"); len(got) != 0 {
		t.Fatalf("the failed rz fell back to SFTP and wrote %q", got)
	}
}

// rz -p leaves an existing file alone; when some of the drop was not sent, the
// notice names how many and why instead of claiming the whole batch uploaded.
func TestDropRZReportsSkippedExistingFiles(t *testing.T) {
	dir := "/root/drop"
	state, session, shell, _ := terminalRZFixture(t, dir, true)
	local := t.TempDir()
	fresh := filepath.Join(local, "new.txt")
	existing := filepath.Join(local, "existing.txt")
	for name, content := range map[string]string{fresh: "new", existing: "old"} {
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	target := &rzDropTarget{skip: map[string]bool{"existing.txt": true}}
	receiver := zmodem.NewReceiver(target)
	serveRZDrop(shell, receiver)

	if result := dropFilesOnTerminal(t, state, session, fresh, existing); !result.Handled {
		t.Fatal("the drop was not handled")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastError)
	want := fmt.Sprintf(state.messages.Tools.DropTerminalFailedFmt, 1, 2, dir, state.messages.Tools.DropRZNothingSent)
	if notice.detail != want {
		t.Fatalf("notice = %q, want %q", notice.detail, want)
	}
	if got := target.files["new.txt"]; got == nil || got.String() != "new" {
		t.Fatalf("the new file was not received: %v", target.files)
	}
	if target.files["existing.txt"] != nil {
		t.Fatal("the existing file was overwritten")
	}
}

// Every case the shell cannot carry rz falls back to the existing SFTP path.
func TestTerminalDropFallsBackToSFTP(t *testing.T) {
	const content = "sent over sftp"
	tests := []struct {
		name        string
		rzAvailable bool
		prepare     func(t *testing.T, state *State, session *Session, shell *fakeShell) string
		remotePath  string
	}{
		{
			name:        "setting off",
			rzAvailable: true,
			prepare: func(t *testing.T, state *State, _ *Session, _ *fakeShell) string {
				state.sftpDropRZOff = true
				file := filepath.Join(t.TempDir(), "off.txt")
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				return file
			},
			remotePath: "/home/test/off.txt",
		},
		{
			name:        "host lacks rz",
			rzAvailable: false,
			prepare: func(t *testing.T, _ *State, _ *Session, _ *fakeShell) string {
				file := filepath.Join(t.TempDir(), "missing.txt")
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				return file
			},
			remotePath: "/home/test/missing.txt",
		},
		{
			name:        "shell is not at a prompt",
			rzAvailable: true,
			prepare: func(t *testing.T, state *State, _ *Session, shell *fakeShell) string {
				shell.say("\x1b[?1049h")
				state.Wake()
				file := filepath.Join(t.TempDir(), "altscreen.txt")
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				return file
			},
			remotePath: "/home/test/altscreen.txt",
		},
		{
			name:        "dropped folder",
			rzAvailable: true,
			prepare: func(t *testing.T, _ *State, _ *Session, _ *fakeShell) string {
				dir := filepath.Join(t.TempDir(), "folder")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "inner.txt"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				return dir
			},
			remotePath: "/home/test/folder/inner.txt",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state, session, shell, remote := terminalRZFixture(t, "/home/test", test.rzAvailable)
			local := test.prepare(t, state, session, shell)
			before := shell.typed()
			if result := dropFilesOnTerminal(t, state, session, local); !result.Handled {
				t.Fatal("the drop was not handled")
			}
			waitUntil(t, state, "the SFTP upload", func() bool {
				return bytes.Equal(remoteFileContent(remote, test.remotePath), []byte(content))
			})
			if extra := typedAfter(before, shell.typed()); strings.Contains(extra, "rz -b -p") {
				t.Fatalf("typed rz instead of falling back to SFTP: %q", extra)
			}
		})
	}
}

// A gateway such as JumpServer cannot answer the login-account rz probe, but
// once the asset shell is at its prompt a drop can still type rz into that pty.
func terminalGatewayRZFixture(t *testing.T, prompt string) (*State, *Session, *fakeShell, *workbenchSFTPRemote) {
	t.Helper()
	state, session, fake, remote := openTestSFTP(t)
	shell := settleGatewayDropPrompt(t, state, session, fake, prompt)
	return state, session, shell, remote
}

func settleGatewayDropPrompt(t *testing.T, state *State, session *Session, fake *fakeConn, prompt string) *fakeShell {
	t.Helper()
	fake.mu.Lock()
	fake.rzAvailability = sshconn.RZUnknown
	fake.mu.Unlock()
	session.serverVersion = "SSH-2.0-JumpServer"
	state.probeShellRZ(session)
	waitUntil(t, state, "the rz probe", func() bool { return session.shellRZ == sshconn.RZUnknown })
	tr := session.term
	tr.integrated = false
	tr.commandReporting = false
	tr.folderIntegrationSeen = false
	tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	shell := fake.shell(t)
	shell.say("\r\n" + prompt)
	state.Wake()
	now += aiPromptQuiet + time.Second
	if !state.terminalDropShellReady(session, false) && prompt != "Opt> " && prompt != "[Host]> " {
		t.Fatalf("gateway fixture did not settle at %q", prompt)
	}
	return shell
}

func TestGatewayDropAfterMenuShortcutUsesRZ(t *testing.T) {
	state, session, fake, remote := openTestSFTP(t)
	fake.mu.Lock()
	fake.rzAvailability = sshconn.RZUnknown
	fake.mu.Unlock()
	session.serverVersion = "SSH-2.0-JumpServer"
	state.probeShellRZ(session)
	waitUntil(t, state, "the rz probe", func() bool { return session.shellRZ == sshconn.RZUnknown })
	tr := session.term
	tr.integrated = false
	tr.commandReporting = false
	tr.folderIntegrationSeen = false
	tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0
	now := time.Second
	state.options.Now = func() time.Duration { return now }
	shell := fake.shell(t)
	shell.say("\r\n[Host]> ")
	state.Wake()
	now += aiPromptQuiet + time.Second
	// The menu opens the asset shell from a shortcut key, without an Enter
	// to submit a line, so promptDirty remains set over the new prompt.
	if !state.typed(session, []byte("2")) || !tr.promptDirty {
		t.Fatalf("menu shortcut did not leave a dirty line: dirty=%v", tr.promptDirty)
	}
	shell.say("\r\n[rocky@r2-test data]$ ")
	state.Wake()
	now += aiPromptQuiet + time.Second
	if !tr.promptDirty {
		t.Fatal("the asset prompt cleared the menu shortcut's dirty line")
	}
	local := filepath.Join(t.TempDir(), "shortcut.txt")
	if err := os.WriteFile(local, []byte("after-menu"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := &rzDropTarget{}
	serveRZDrop(shell, zmodem.NewReceiver(target))
	before := shell.typed()
	if !dropFilesOnTerminal(t, state, session, local).Handled {
		t.Fatal("gateway drop after a menu shortcut was ignored")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastSuccess)
	if line, _, _ := strings.Cut(typedAfter(before, shell.typed()), "\n"); line != "rz -b -p" || notice.detail != fmt.Sprintf(state.messages.Tools.DropTerminalDoneFmt, 1, state.messages.Tools.DropShellFolder) {
		t.Fatalf("gateway input %q, notice %q", line, notice.detail)
	}
	if target.files["shortcut.txt"] == nil || target.files["shortcut.txt"].String() != "after-menu" {
		t.Fatal("the asset shell did not receive the dropped file")
	}
	if got := remoteFileContent(remote, "/home/test/shortcut.txt"); len(got) != 0 {
		t.Fatalf("the gateway drop wrote the login SFTP home: %q", got)
	}
}

func TestGatewayDropWaitsForPromptAfterPendingInput(t *testing.T) {
	state, session, _, _ := terminalGatewayRZFixture(t, "[rocky@r2-test data]$ ")
	if !state.typed(session, []byte("x")) {
		t.Fatal("the test key was not sent")
	}
	if state.terminalDropShellReady(session, false) {
		t.Fatal("a key not yet reflected on screen was taken as an idle prompt")
	}
}

func TestGatewayDropUsesRZAtAssetShellPrompt(t *testing.T) {
	state, session, shell, remote := terminalGatewayRZFixture(t, "[rocky@r2-test data]$ ")
	local := filepath.Join(t.TempDir(), "asset.txt")
	if err := os.WriteFile(local, []byte("on-asset"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := &rzDropTarget{}
	serveRZDrop(shell, zmodem.NewReceiver(target))
	before := shell.typed()
	event := terminalFileDropEvent(t, state, session, local)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	_, texts := paintedTexts(state)
	m := state.messages.Tools
	if !state.terminalDrop.rz || !contains(texts, fmt.Sprintf(m.DropTerminalUploadFmt, m.DropShellFolder)) {
		t.Fatal("a gateway asset prompt did not offer rz for the shell's current folder")
	}
	event.Phase = gfx.FileDropDrop
	if !state.FileDrop(event).Handled {
		t.Fatal("gateway asset drop declined")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastSuccess)
	if line, _, _ := strings.Cut(typedAfter(before, shell.typed()), "\n"); line != "rz -b -p" || notice.detail != fmt.Sprintf(m.DropTerminalDoneFmt, 1, m.DropShellFolder) {
		t.Fatalf("gateway input %q, notice %q", line, notice.detail)
	}
	if target.files["asset.txt"] == nil || target.files["asset.txt"].String() != "on-asset" {
		t.Fatal("the asset shell did not receive the dropped file")
	}
	if got := remoteFileContent(remote, "/home/test/asset.txt"); len(got) != 0 {
		t.Fatalf("the gateway drop wrote the login SFTP home: %q", got)
	}
}

func TestGatewayDropAfterSudoUsesRZ(t *testing.T) {
	state, session, shell, remote := terminalGatewayRZFixture(t, "[root@r2-test data]# ")
	local := filepath.Join(t.TempDir(), "root.txt")
	if err := os.WriteFile(local, []byte("root-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := &rzDropTarget{}
	serveRZDrop(shell, zmodem.NewReceiver(target))
	before := shell.typed()
	if !dropFilesOnTerminal(t, state, session, local).Handled {
		t.Fatal("root gateway drop declined")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastSuccess)
	if line, _, _ := strings.Cut(typedAfter(before, shell.typed()), "\n"); line != "rz -b -p" {
		t.Fatalf("root gateway typed %q", line)
	}
	if notice.detail != fmt.Sprintf(state.messages.Tools.DropTerminalDoneFmt, 1, state.messages.Tools.DropShellFolder) {
		t.Fatalf("notice = %q", notice.detail)
	}
	if target.files["root.txt"] == nil || len(remoteFileContent(remote, "/home/test/root.txt")) != 0 {
		t.Fatal("sudo gateway drop did not stay on the asset shell")
	}
}

func TestGatewayDropAtMenuDoesNotTypeRZOrUseSFTP(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	shell := settleGatewayDropPrompt(t, state, session, fake, "[Host]> ")
	local := filepath.Join(t.TempDir(), "menu.txt")
	if err := os.WriteFile(local, []byte("menu"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := shell.typed()
	event := terminalFileDropEvent(t, state, session, local)
	event.Phase = gfx.FileDropOver
	state.FileDrop(event)
	if state.terminalDrop.rz || state.terminalDrop.sftp {
		t.Fatalf("gateway menu accepted an upload: %+v", state.terminalDrop)
	}
	_, texts := paintedTexts(state)
	if contains(texts, state.messages.Tools.DropChooseSFTPFolder) {
		t.Fatal("gateway menu still pointed at login-account SFTP")
	}
	if !contains(texts, state.messages.Tools.DropNeedShellPrompt) {
		t.Fatal("gateway menu did not ask for the asset shell")
	}
	if !state.FileDrop(terminalFileDropEvent(t, state, session, local)).Handled {
		t.Fatal("gateway menu drop was ignored")
	}
	if extra := typedAfter(before, shell.typed()); extra != "" {
		t.Fatalf("gateway menu received %q", extra)
	}
	if session.files != nil {
		t.Fatal("gateway menu drop opened SFTP")
	}
	if len(state.fileNotices.items) == 0 || state.fileNotices.items[len(state.fileNotices.items)-1].detail != state.messages.Tools.DropNeedShellPrompt {
		t.Fatal("gateway menu drop did not explain that the asset shell is required")
	}
}

func TestGatewayDropReportsWhyAReadyShellCannotUpload(t *testing.T) {
	for _, rzOff := range []bool{false, true} {
		t.Run(fmt.Sprintf("rz disabled=%v", rzOff), func(t *testing.T) {
			state, _, fake, _ := liveSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			shell := settleGatewayDropPrompt(t, state, session, fake, "[rocky@r2-test data]$ ")
			state.sftpDropRZOff = rzOff
			target := t.TempDir()
			want := state.messages.Tools.DropRZSelection
			if rzOff {
				target = filepath.Join(target, "off.txt")
				if err := os.WriteFile(target, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				want = state.messages.Tools.DropEnableRZ
			}
			before := shell.typed()
			if !dropFilesOnTerminal(t, state, session, target).Handled {
				t.Fatal("the drop was ignored")
			}
			if len(state.fileNotices.items) == 0 {
				t.Fatal("the drop did not explain why it could not upload")
			}
			if got := state.fileNotices.items[len(state.fileNotices.items)-1].detail; got != want {
				t.Fatalf("notice = %q, want %q", got, want)
			}
			if extra := typedAfter(before, shell.typed()); extra != "" || session.files != nil {
				t.Fatalf("the drop started an upload: typed=%q files open=%t", extra, session.files != nil)
			}
		})
	}
}

func TestGatewayDropWithoutRZDoesNotFallBackToSFTP(t *testing.T) {
	state, session, shell, remote := terminalGatewayRZFixture(t, "[rocky@r2-test data]$ ")
	local := filepath.Join(t.TempDir(), "missing-rz.txt")
	if err := os.WriteFile(local, []byte("no-rz"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell.onWrite = func(p []byte) {
		if !strings.Contains(string(p), "rz -b -p") {
			return
		}
		shell.say("bash: rz: command not found\r\n[rocky@r2-test data]$ ")
	}
	if result := dropFilesOnTerminal(t, state, session, local); !result.Handled {
		t.Fatal("the drop was not handled")
	}
	started := time.Now()
	state.options.Now = func() time.Duration { return 3*time.Second + time.Since(started) }
	notice := waitRZDropNotice(t, state, session, components.ToastError)
	if !strings.Contains(notice.detail, state.messages.Tools.DropRZNotStarted) {
		t.Fatalf("notice = %q, want the rz start reason", notice.detail)
	}
	if got := remoteFileContent(remote, "/home/test/missing-rz.txt"); len(got) != 0 {
		t.Fatalf("the failed gateway rz fell back to SFTP and wrote %q", got)
	}
}

// On an interactive-only SSH host the background rz probe is withheld and SFTP
// is unavailable, so a dropped file at the shell prompt should still use rz
// over the interactive session (#3958).
func TestDroppedFilesOnInteractiveOnlyHostUseRZWithoutProbe(t *testing.T) {
	state, session, shell, _ := terminalRZFixture(t, "/root/drop", false)
	session.host.InteractiveOnly = true
	session.interactiveOnly = true
	session.shellRZ = sshconn.RZUnknown

	payload := []byte("delivered on interactive-only host through rz")
	local := filepath.Join(t.TempDir(), "bastion-note.txt")
	if err := os.WriteFile(local, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	before := shell.typed()

	target := &rzDropTarget{}
	receiver := zmodem.NewReceiver(target)
	serveRZDrop(shell, receiver)

	if result := dropFilesOnTerminal(t, state, session, local); !result.Handled {
		t.Fatal("the drop was not handled")
	}
	notice := waitRZDropNotice(t, state, session, components.ToastSuccess)
	wantNotice := fmt.Sprintf(state.messages.Tools.DropTerminalDoneFmt, 1, state.messages.Tools.DropShellFolder)
	if notice.detail != wantNotice {
		t.Fatalf("notice = %q, want %q", notice.detail, wantNotice)
	}
	if extra := typedAfter(before, shell.typed()); !strings.Contains(extra, "rz -b -p") {
		t.Fatalf("expected rz command in shell, got %q", extra)
	}
	if got := target.files["bastion-note.txt"]; got == nil || got.String() != string(payload) {
		t.Fatalf("received file = %v, want %q", got, payload)
	}
}

func TestDroppedFilesOnDeviceConsoleDoNotUseUnprobedRZ(t *testing.T) {
	state, session, shell, _ := terminalRZFixture(t, "/root/drop", false)
	session.host.InteractiveOnly = true
	session.interactiveOnly = true
	session.host.DeviceConsole = true
	session.deviceConsole = true
	session.shellRZ = sshconn.RZUnknown

	local := filepath.Join(t.TempDir(), "switch.cfg")
	if err := os.WriteFile(local, []byte("cfg"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := shell.typed()
	dropFilesOnTerminal(t, state, session, local)
	if extra := typedAfter(before, shell.typed()); strings.Contains(extra, "rz -b -p") {
		t.Fatalf("typed rz on a device console: %q", extra)
	}
}
