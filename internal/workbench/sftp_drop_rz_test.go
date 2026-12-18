package workbench

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
	"motty/internal/zmodem"
)

// terminalRZFixture opens an SSH terminal at an integrated prompt in dir and
// answers the host's rz probe. The SFTP fixture is ready for a fallback.
func terminalRZFixture(t *testing.T, dir string, rzAvailable bool) (*State, *Session, *fakeShell, *workbenchSFTPRemote) {
	t.Helper()
	state, session, fake, remote := openTestSFTP(t)
	fake.mu.Lock()
	fake.rzAvailable = rzAvailable
	fake.mu.Unlock()
	state.probeShellRZ(session)
	waitUntil(t, state, "the rz probe", func() bool {
		return session.shellRZProbed && session.shellRZAvailable == rzAvailable
	})
	tr := session.term
	tr.integrated = true
	tr.commandReporting = true
	tr.folderIntegrationSeen = true
	tr.promptStarted, tr.promptReady, tr.promptDirty, tr.submittedLines = false, false, false, 0
	shell := fake.shell(t)
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "root@e2e:# " + folderSyncMarker(session, "B"))
	state.Wake()
	if !tr.promptIdle() {
		t.Fatalf("fixture did not reach promptIdle: ready=%v started=%v dirty=%v sub=%d", tr.promptReady, tr.promptStarted, tr.promptDirty, tr.submittedLines)
	}
	tr.reportedDirectory = term.Cwd{Path: dir}
	return state, session, shell, remote
}

// dropFilesOnTerminal sends a system file drop at the centre of the session's
// terminal pane.
func dropFilesOnTerminal(t *testing.T, state *State, session *Session, paths ...string) gfx.EventResult {
	t.Helper()
	size := gfx.Size{Width: 1400, Height: 900}
	state.Paint(&gfx.Canvas{}, size)
	pane, ok := state.paneForSession(session.ID)
	if !ok {
		t.Fatalf("session %d has no pane", session.ID)
	}
	bounds := pixelBounds(state.workspacePixelBounds(size), pane.Bounds)
	return state.FileDrop(gfx.FileDropEvent{
		Phase: gfx.FileDropDrop,
		X:     bounds.X + bounds.Width/2,
		Y:     bounds.Y + bounds.Height/2,
		Paths: paths,
	})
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
	command, err := rzszShellCommand(true, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if extra := typedAfter(before, shell.typed()); !strings.Contains(extra, command+"\n") {
		t.Fatalf("typed %q, want the rz command %q", extra, command)
	}
	if got := target.files["root-note.txt"]; got == nil || !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("the remote rz received %v", target.files)
	}
	if session.term.transferHoldsInput {
		t.Fatal("the terminal stayed silent after the drop transfer")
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
