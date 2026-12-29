package workbench

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"motty/internal/localshell"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	"motty/internal/term"
)

type folderSyncErrorRemote struct{ *workbenchSFTPRemote }

func (r folderSyncErrorRemote) ReadDir(directory string) ([]os.FileInfo, error) {
	if directory == "/home/test/docs" {
		return nil, os.ErrNotExist
	}
	return r.workbenchSFTPRemote.ReadDir(directory)
}

func folderSyncInput(shell *fakeShell) string {
	shell.mu.Lock()
	defer shell.mu.Unlock()
	return string(shell.input)
}

func folderSyncMarker(session *Session, kind string) string {
	if kind == "C" {
		return string(sshconn.IntegrationCommandStartMarker(session.term.folderToken))
	}
	return "\x1b]133;" + kind + ";motty=" + session.term.folderToken + "\x07"
}

type kindFakeShell struct {
	*fakeShell
	kind shellkind.Kind
}

func (s kindFakeShell) Kind() shellkind.Kind { return s.kind }

func openFakeLocalTerminalSFTP(t *testing.T, startDir string, kind shellkind.Kind) (*State, *Session, *sftpView, *fakeShell) {
	t.Helper()
	t.Setenv("HOME", startDir)
	t.Setenv("USERPROFILE", startDir)
	// Use the connected test shell, then give its session local file semantics.
	// Starting a real shell would let its prompt reports leak into this fixture.
	state, _, _, shell := liveSession(t)
	closeShells(t, state)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no session opened")
	}
	session.HostID = localHostID
	session.host = localHost(state.messages.LocalTerminalTitle)
	session.conn = newLocalConn("", networkProxyDirect)
	session.localDirectory = startDir
	if kind != shellkind.Unknown {
		session.term.shell = kindFakeShell{fakeShell: shell, kind: kind}
	}
	state.Click(hitSFTPOpen)
	view := session.files
	if view == nil || !view.localOnly {
		t.Fatalf("expected localOnly files view, got %+v", view)
	}
	if err := state.listLocal(view, startDir); err != nil {
		t.Fatal(err)
	}
	return state, session, view, shell
}

func seedLocalIdlePrompt(t *testing.T, state *State, session *Session, shell *fakeShell) {
	t.Helper()
	shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "user@local:~$ " + folderSyncMarker(session, "B"))
	state.Wake()
	if !state.terminalDirectoryReady(session) {
		t.Fatalf("expected local session to reach idle prompt (ready=%v dirty=%v alt=%v phase=%v kind=%v)",
			session.term.promptReady, session.term.promptDirty, session.term.screen.Modes().AltScreen, session.phase, session.term.shellKind())
	}
}

func TestSFTPLocateLocalTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native POSIX shell paths")
	}
	root := localFixture(t)
	target := filepath.Join(root, "team's files")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("background menu works with both follow settings off", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpFollowOff, state.sftpTerminalFollow = true, false
		seedLocalIdlePrompt(t, state, session, shell)
		if err := state.navigateLocalDirectory(view, target); err != nil {
			t.Fatal(err)
		}
		if !sftpMenuRowIDs(state.sftpMenuRows(session, view))[hitSFTPMenuLocateTerminal] {
			t.Fatal("missing locate action on local terminal background")
		}
		state.sftpMenu = sftpMenu{open: true, session: session.ID}
		state.chooseSFTPMenu(hitSFTPMenuLocateTerminal)
		if got := folderSyncInput(shell); got != "builtin cd -- "+shellQuote(target)+"\r" {
			t.Fatalf("local locate input = %q", got)
		}
	})

	t.Run("toolbar rechecks the displayed directory", func(t *testing.T) {
		dir := filepath.Join(root, "gone")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		seedLocalIdlePrompt(t, state, session, shell)
		if err := state.listLocal(view, dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		state.Click(hitSFTPLocateTerminal)
		if got := folderSyncInput(shell); got != "" || view.errorText == "" {
			t.Fatalf("missing directory: input %q, error %q", got, view.errorText)
		}
	})

	t.Run("typing during a fresh read cancels locate", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		seedLocalIdlePrompt(t, state, session, shell)
		dir := localManyFiles(t, localListingInlineEntries+1)
		if err := state.listLocal(view, dir); err != nil {
			t.Fatal(err)
		}
		waitLocalRows(t, state, view, localListingInlineEntries+1)
		state.Click(hitSFTPLocateTerminal)
		session.term.send([]byte("echo"))
		waitUntil(t, state, "local locate revalidation", func() bool {
			return view.lfolder.navigation.id == 0
		})
		if got := folderSyncInput(shell); got != "echo" || view.status.text != state.messages.Tools.FilesLocateTerminalSkipped {
			t.Fatalf("input %q, status %q", got, view.status.text)
		}
	})
}

func TestLocalTerminalFollowDirectoryExplicitNavigation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX local paths only")
	}
	root := localFixture(t)
	photos := filepath.Join(root, "photos")
	tricky := filepath.Join(root, "-o'reilly docs")
	if err := os.Mkdir(tricky, 0o755); err != nil {
		t.Fatal(err)
	}

	state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
	seedLocalIdlePrompt(t, state, session, shell)

	// Off by default: explicit navigation does not type into the terminal.
	if err := state.navigateLocalDirectory(view, photos); err != nil {
		t.Fatal(err)
	}
	if got := folderSyncInput(shell); got != "" {
		t.Fatalf("terminal input with follow off = %q, want empty", got)
	}

	// Turn follow on and navigate up, into a tricky path, via history, and via path bar.
	state.sftpTerminalFollow = true
	seedLocalIdlePrompt(t, state, session, shell)
	if err := state.navigateLocalDirectory(view, root); err != nil {
		t.Fatal(err)
	}
	wantRoot := "builtin cd -- " + shellQuote(root) + "\r"
	if got := folderSyncInput(shell); got != wantRoot {
		t.Fatalf("input after navigating to root = %q, want %q", got, wantRoot)
	}
	if !session.term.syncCommandPending {
		t.Fatal("expected syncCommandPending after local terminal sync")
	}

	seedLocalIdlePrompt(t, state, session, shell)
	before := folderSyncInput(shell)
	if err := state.navigateLocalDirectory(view, tricky); err != nil {
		t.Fatal(err)
	}
	wantTricky := "builtin cd -- " + shellQuote(tricky) + "\r"
	if got := strings.TrimPrefix(folderSyncInput(shell), before); got != wantTricky {
		t.Fatalf("input after navigating to tricky folder = %q, want %q", got, wantTricky)
	}

	// History Back triggers terminal sync too.
	seedLocalIdlePrompt(t, state, session, shell)
	before = folderSyncInput(shell)
	if !state.navigateSFTPHistory(view, true, -1) {
		t.Fatal("history back did not navigate")
	}
	if got := strings.TrimPrefix(folderSyncInput(shell), before); got != wantRoot {
		t.Fatalf("input after history back = %q, want %q", got, wantRoot)
	}

	// Path bar navigation triggers terminal sync too.
	seedLocalIdlePrompt(t, state, session, shell)
	before = folderSyncInput(shell)
	state.navigateSFTPPath(view, photos)
	wantPhotos := "builtin cd -- " + shellQuote(photos) + "\r"
	if got := strings.TrimPrefix(folderSyncInput(shell), before); got != wantPhotos {
		t.Fatalf("input after path bar navigation = %q, want %q", got, wantPhotos)
	}
}

func TestLocalTerminalFollowSafetyGuards(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX local paths only")
	}
	root := localFixture(t)
	photos := filepath.Join(root, "photos")

	t.Run("busy running command", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)
		shell.say(folderSyncMarker(session, "C") + "sleep 10\r\n")
		state.Wake()
		if err := state.navigateLocalDirectory(view, photos); err != nil {
			t.Fatal(err)
		}
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("busy shell received input: %q", got)
		}
		if view.status.text != state.messages.Tools.FilesTerminalFollowSkipped {
			t.Fatalf("status = %q, want %q", view.status.text, state.messages.Tools.FilesTerminalFollowSkipped)
		}
	})

	t.Run("dirty prompt line", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)
		session.term.send([]byte("rm -rf "))
		before := folderSyncInput(shell)
		if err := state.navigateLocalDirectory(view, photos); err != nil {
			t.Fatal(err)
		}
		if got := folderSyncInput(shell); got != before {
			t.Fatalf("dirty prompt received extra input: %q", got[len(before):])
		}
		if view.status.text != state.messages.Tools.FilesTerminalFollowSkipped {
			t.Fatalf("status = %q, want %q", view.status.text, state.messages.Tools.FilesTerminalFollowSkipped)
		}
	})

	t.Run("queued paste owns the empty prompt", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)
		if !state.startPasteQueue(session, []string{"echo first", "echo second"}, pasteOptions{gap: time.Minute}) {
			t.Fatal("could not start paste")
		}
		shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "user@local:~$ " + folderSyncMarker(session, "B"))
		state.Wake()
		if !session.term.promptReady {
			t.Fatal("expected idle prompt between paste lines")
		}
		before := folderSyncInput(shell)
		if err := state.navigateLocalDirectory(view, photos); err != nil {
			t.Fatal(err)
		}
		if got := folderSyncInput(shell); got != before {
			t.Fatalf("navigation interrupted the paste: %q", got)
		}
		if q := session.term.pasteQueue; !q.active || q.next != 1 {
			t.Fatal("navigation discarded the remaining paste line")
		}
	})

	t.Run("alt screen application", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)
		shell.say("\x1b[?1049h")
		state.Wake()
		if err := state.navigateLocalDirectory(view, photos); err != nil {
			t.Fatal(err)
		}
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("alt-screen app received input: %q", got)
		}
		if view.status.text != state.messages.Tools.FilesTerminalFollowSkipped {
			t.Fatalf("status = %q, want %q", view.status.text, state.messages.Tools.FilesTerminalFollowSkipped)
		}
	})

	t.Run("prompt without command reporting reports unsupported", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		shell.say(folderSyncMarker(session, "A") + "user@local:~$ " + folderSyncMarker(session, "B"))
		state.Wake()
		if err := state.navigateLocalDirectory(view, photos); err != nil {
			t.Fatal(err)
		}
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("shell without command reporting received input: %q", got)
		}
		if view.status.text != state.messages.Tools.FilesTerminalFollowUnsupported {
			t.Fatalf("status = %q, want %q", view.status.text, state.messages.Tools.FilesTerminalFollowUnsupported)
		}
	})

	t.Run("non-POSIX shell kind is skipped", func(t *testing.T) {
		for _, kind := range []shellkind.Kind{shellkind.PowerShell, shellkind.Cmd, shellkind.Fish, shellkind.Nushell} {
			state, session, view, shell := openFakeLocalTerminalSFTP(t, root, kind)
			state.sftpTerminalFollow = true
			shell.say(folderSyncMarker(session, "C") + folderSyncMarker(session, "A") + "prompt> " + folderSyncMarker(session, "B"))
			state.Wake()
			if err := state.navigateLocalDirectory(view, photos); err != nil {
				t.Fatal(err)
			}
			if got := folderSyncInput(shell); got != "" {
				t.Fatalf("kind %v received input: %q", kind, got)
			}
			if view.status.text != state.messages.Tools.FilesTerminalFollowSkipped {
				t.Fatalf("kind %v status = %q, want %q", kind, view.status.text, state.messages.Tools.FilesTerminalFollowSkipped)
			}
		}
	})

	t.Run("container shell is excluded", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)
		session.containerCommand = "docker exec -it app /bin/sh"
		if err := state.navigateLocalDirectory(view, photos); err != nil {
			t.Fatal(err)
		}
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("container shell received local cd: %q", got)
		}
	})

	t.Run("failed navigation does not cd or leave stale target", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)
		missing := filepath.Join(root, "does-not-exist")
		if err := state.navigateLocalDirectory(view, missing); err == nil {
			t.Fatal("expected error for missing directory")
		}
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("missing directory sent input: %q", got)
		}
		if view.terminalPath != "" || view.terminalSyncSkipped {
			t.Fatalf("failed navigation left terminal sync state: path=%q skipped=%v", view.terminalPath, view.terminalSyncSkipped)
		}
	})
}

func TestLocalTerminalFollowDoesNotLoopOrCrossPanes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX local paths only")
	}
	root := localFixture(t)
	photos := filepath.Join(root, "photos")

	state, session, view, shell := openFakeLocalTerminalSFTP(t, root, shellkind.POSIX)
	state.sftpTerminalFollow = true
	seedLocalIdlePrompt(t, state, session, shell)

	// Passive listLocal, refreshLocalDirectory, and followLocalTerminalDirectory must not send cd.
	if err := state.listLocal(view, photos); err != nil {
		t.Fatal(err)
	}
	if err := state.refreshLocalDirectory(view); err != nil {
		t.Fatal(err)
	}
	session.term.followPath = root
	state.followTerminalDirectory(session)
	if !sameLocalFolder(view.lfolder.path, root) {
		t.Fatalf("follow did not move panel to %q, got %q", root, view.lfolder.path)
	}
	if got := folderSyncInput(shell); got != "" {
		t.Fatalf("passive local listing sent input: %q", got)
	}

	// Locate files from terminal must not send a reverse cd back to the terminal.
	state.sftpFollowOff = true
	state.recordTerminalDirectory(session.ID, term.Cwd{Path: photos}, false)
	state.locateSFTPFromTerminal(view)
	if !sameLocalFolder(view.lfolder.path, photos) {
		t.Fatalf("locateSFTPFromTerminal did not move panel to %q, got %q", photos, view.lfolder.path)
	}
	if got := folderSyncInput(shell); got != "" {
		t.Fatalf("locateSFTPFromTerminal sent reverse cd: %q", got)
	}

	// Reveal originating from terminal text (shellStays=true) must not send cd.
	state.revealSFTPEntry(view, &view.lfolder, sftpReveal{dir: root, name: "report.txt", shellStays: true})
	if !sameLocalFolder(view.lfolder.path, root) {
		t.Fatalf("reveal did not move panel to %q, got %q", root, view.lfolder.path)
	}
	if got := folderSyncInput(shell); got != "" {
		t.Fatalf("terminal-originated reveal sent cd: %q", got)
	}

	// SSH session toggled to its local pane must never send cd to the remote SSH shell.
	sshState, sshSession, fake, _ := openTestSFTP(t)
	sshShell := fake.shell(t)
	sshState.sftpTerminalFollow = true
	seedIdlePrompt(t, sshState, sshSession, sshShell)
	sshView := openLocalPane(t, sshState, sshSession, root)
	if err := sshState.navigateLocalDirectory(sshView, photos); err != nil {
		t.Fatal(err)
	}
	if got := folderSyncInput(sshShell); got != "" {
		t.Fatalf("SSH session local pane navigation typed into remote shell: %q", got)
	}
}

func TestLocalTerminalFollowLargeAsyncFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX local paths only")
	}
	smallDir := localFixture(t)
	dir513 := localManyFiles(t, localListingInlineEntries+1)

	t.Run("commits cd when prompt stays idle during scan", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, smallDir, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)

		if err := state.navigateLocalDirectory(view, dir513); err != nil {
			t.Fatal(err)
		}
		// Must not send cd before the async listing commits.
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("async large folder sent cd before listing landed: %q", got)
		}
		waitLocalRows(t, state, view, localListingInlineEntries+1)
		want := "builtin cd -- " + shellQuote(dir513) + "\r"
		if got := folderSyncInput(shell); got != want {
			t.Fatalf("input after async listing = %q, want %q", got, want)
		}
	})

	t.Run("skips cd if prompt changes while async scan is in flight", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, smallDir, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)

		if err := state.navigateLocalDirectory(view, dir513); err != nil {
			t.Fatal(err)
		}
		session.term.send([]byte("ls"))
		before := folderSyncInput(shell)
		waitLocalRows(t, state, view, localListingInlineEntries+1)
		if got := folderSyncInput(shell); got != before {
			t.Fatalf("prompt change during async scan still sent cd: %q", got[len(before):])
		}
		if view.status.text != state.messages.Tools.FilesTerminalFollowSkipped {
			t.Fatalf("status = %q, want %q", view.status.text, state.messages.Tools.FilesTerminalFollowSkipped)
		}
	})

	t.Run("cancel clears pending terminal sync", func(t *testing.T) {
		state, session, view, shell := openFakeLocalTerminalSFTP(t, smallDir, shellkind.POSIX)
		state.sftpTerminalFollow = true
		seedLocalIdlePrompt(t, state, session, shell)

		if err := state.navigateLocalDirectory(view, dir513); err != nil {
			t.Fatal(err)
		}
		state.cancelSFTPLocalNavigation(view)
		if view.terminalPath != "" || view.terminalSyncSkipped {
			t.Fatalf("cancel left terminal sync state: path=%q skipped=%v", view.terminalPath, view.terminalSyncSkipped)
		}
		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			state.Wake()
			time.Sleep(2 * time.Millisecond)
		}
		if got := folderSyncInput(shell); got != "" {
			t.Fatalf("canceled async listing still sent cd: %q", got)
		}
	})
}

func TestLocalTerminalDirectoryArgumentWSL(t *testing.T) {
	wslSession := &Session{
		HostID: localHostID,
		conn:   newLocalConn(localshell.WSLShell("Ubuntu"), networkProxyDirect),
	}
	cases := []struct {
		input string
		want  string
		ok    bool
	}{
		{`\\wsl.localhost\Ubuntu\home\me\proj`, "/home/me/proj", true},
		{`\\wsl$\Ubuntu\var\log`, "/var/log", true},
		{`C:\Users\me\proj`, `C:\Users\me\proj`, true},
		{`\\wsl.localhost\Debian\etc`, "", false},
		{`\\wsl.localhost\Ubuntu\bad` + "\npath", "", false},
	}
	for _, tc := range cases {
		got, ok := localTerminalDirectoryArgument(wslSession, tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("localTerminalDirectoryArgument(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLocalBashShellFollowsFilePanelNavigation(t *testing.T) {
	skipWithoutUnixShell(t)
	bashPath := "/bin/bash"
	if _, err := os.Stat(bashPath); err != nil {
		t.Skip("/bin/bash not available")
	}
	root := localFixture(t)
	target := filepath.Join(root, "photos")
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("SHELL", bashPath)

	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	state.sftpTerminalFollow = true
	state.Click(hitHostsLocalTerminal)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no local session opened")
	}
	t.Cleanup(func() {
		if session.term != nil && session.term.shell != nil {
			session.term.shell.Close()
		}
	})

	waitUntil(t, state, "integrated local bash idle prompt", func() bool {
		return state.terminalDirectoryReady(session)
	})
	state.Click(hitSFTPOpen)
	view := session.files
	if view == nil || !view.localOnly {
		t.Fatalf("expected localOnly view, got %+v", view)
	}
	if err := state.navigateLocalDirectory(view, target); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, state, "local bash cwd follows file panel", func() bool {
		reported := session.term.reportedDirectory.Path
		if reported == "" {
			return false
		}
		if sameLocalFolder(reported, target) || sameLocalFolder(reported, realTarget) {
			return true
		}
		resolved, err := filepath.EvalSymlinks(reported)
		return err == nil && sameLocalFolder(resolved, realTarget)
	})
}
