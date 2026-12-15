//go:build windows || darwin || linux

package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
)

func TestHostStartFoldersEditor(t *testing.T) {
	state := newTestState(t, testOptions(t))
	target := hostByLabel(t, state, "Production")
	state.openEditHostID(target.ID)
	editor := &state.editor
	editor.transfer = transferSFTP
	var canvas gfx.Canvas
	paint := func() { state.Paint(&canvas, gfx.Size{Width: 1100, Height: 900}) }
	paint()
	b := &editor.form.body
	if !b.startHeader.Valid() || b.startBrowse.Valid() || b.startHeader.Rect().Y >= b.advancedHeader.Rect().Y {
		t.Fatal("unexpected collapsed section layout")
	}
	state.Click(hitStartFolders)
	paint()
	if !b.startBrowse.Valid() {
		t.Fatal("missing local folder picker")
	}
	local := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return local, nil }
	state.Click(hitStartBrowse)
	state.EditorFor(hitDialogRemoteStartFolder).Insert("/srv/project")
	host := editor.host(target.ID)
	var restored Host
	if !restored.applyTransport(host.transport()) {
		t.Fatal("invalid saved transport")
	}
	editor.load(restored)
	if editor.startFoldersOpen || editor.localStart.String() != local || editor.remoteStart.String() != "/srv/project" {
		t.Fatal("saved folders did not survive editing")
	}
	editor.transfer = transferAuto
	paint()
	if b.startHeader.Valid() {
		t.Fatal("startup section visible in automatic mode")
	}
}

func TestHostStartFoldersTransfer(t *testing.T) {
	for _, mode := range []string{"configured", "local fallback", "remote fallback", "~/Documents", "$HOME/Documents", "${HOME}/Documents", `%USERPROFILE%\Documents`, `$env:USERPROFILE\Documents`} {
		t.Run(mode, func(t *testing.T) {
			state, original, remote, windows, _ := dualSFTPFixture(t, 1)
			state.sftpDefaultSort = 6
			state.sftpDirectoryTree = true
			target := original.session.host
			target.ID += 1000
			target.Transfer = transferSFTP
			target.SFTPLocalStart, state.sftpDownloadDirectory = t.TempDir(), t.TempDir()
			target.SFTPRemoteStart = "docs"
			local, directory := target.SFTPLocalStart, "/home/test/docs"
			if strings.Contains(mode, "Documents") {
				t.Setenv("HOME", local)
				t.Setenv("USERPROFILE", local)
				local = filepath.Join(local, "Documents")
				if err := os.Mkdir(local, 0700); err != nil {
					t.Fatal(err)
				}
				directory = remote.cwd + "/Documents"
				target.SFTPLocalStart, target.SFTPRemoteStart = mode, mode
			}
			if mode == "local fallback" {
				target.SFTPLocalStart = filepath.Join(local, "missing")
				local = state.sftpDownloadDirectory
			}
			if mode == "remote fallback" {
				target.SFTPRemoteStart = "/missing"
				directory = remote.cwd
			}
			for name, contents := range map[string]string{"a": "1", "z": "1234"} {
				if err := os.WriteFile(filepath.Join(local, name), []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			remote.mu.Lock()
			remote.missing = map[string]bool{"/missing": true}
			remote.entries[directory] = []os.FileInfo{workbenchFileInfo{name: "a", size: 1}, workbenchFileInfo{name: "z", size: 4}}
			remote.mu.Unlock()
			conn := &fakeConn{sftp: remote}
			conn.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			state.options.Dial = func(sshconn.Config) Connection { return conn }
			id := state.nextSessionID
			state.openHostSFTPWindow(target)
			w := state.sftpWindows[id]
			dualWait(t, state, w, windows.windows[1].view, func() bool { return !w.view.busy && w.view.path == directory && w.view.lfolder.path == local })
			for side, want := range []string{local, directory} {
				rows := w.folder(side == 0).rows
				if w.directoryTree[side].selectedPath != want || len(rows) != 2 || rows[0].entry.Name != "z" {
					t.Fatalf("side %d: tree %q, rows %v", side, w.directoryTree[side].selectedPath, rows)
				}
			}
		})
	}
}

// A transfer window opened from a terminal borrows the terminal's connection;
// the host's startup folders still decide where both panes open, and an
// unreadable folder falls back to the panes' usual folders.
func TestHostStartFoldersApplyFromTerminalTransferWindow(t *testing.T) {
	for _, configured := range []bool{true, false} {
		name := "configured"
		if !configured {
			name = "fallback"
		}
		t.Run(name, func(t *testing.T) {
			state, source, _, remote := openTestSFTP(t)
			startLocal := t.TempDir()
			source.host.Transfer = transferSFTP
			wantLocal, wantRemote := startLocal, "/home/test/docs"
			if configured {
				source.host.SFTPLocalStart = startLocal
				source.host.SFTPRemoteStart = "/home/test/docs"
			} else {
				source.host.SFTPLocalStart = filepath.Join(startLocal, "missing")
				source.host.SFTPRemoteStart = "/missing"
				remote.mu.Lock()
				remote.missing = map[string]bool{"/missing": true}
				remote.cwd = "/srv"
				remote.mu.Unlock()
				wantLocal = state.localSideStart()
				wantRemote = "/home/test"
			}
			host := &sftpNativeHost{scale: 1}
			app.UseApplicationRunner(func(start func(app.Host) error) error { return start(host) })
			t.Cleanup(func() { host.Quit(); app.UseApplicationRunner(nil) })
			var w *sftpWindow
			if err := app.RunApplication(func(application *app.Application) error {
				useTestApplication(state, application)
				state.openSFTPWindow(source)
				w = state.sftpWindows[source.ID]
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if w == nil {
				t.Fatal("no transfer window")
			}
			if w.ownsConnection {
				t.Fatal("the window should borrow the terminal's connection")
			}
			dualWait(t, state, w, host.windows[0].view, func() bool {
				return !w.view.busy && w.view.lfolder.path == wantLocal && w.view.path == wantRemote && w.view.errorText == ""
			})
		})
	}
}

// The docked file panel opens at the host's startup folders too: its remote
// side lists the configured folder on first open and its local side uses the
// configured folder the first time it is shown.
func TestHostStartFoldersApplyToDockedFilePanel(t *testing.T) {
	for _, mode := range []string{"configured", "fallback", "separate connection"} {
		t.Run(mode, func(t *testing.T) {
			state, _, fake, _ := liveSession(t)
			remote := &workbenchSFTPRemote{
				cwd: "/home/test",
				entries: map[string][]os.FileInfo{
					"/home/test": {
						workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644},
						workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755},
					},
					"/home/test/docs": {
						workbenchFileInfo{name: "guide.md", size: 7, mode: 0o644},
					},
				},
				missing: map[string]bool{},
			}
			fake.mu.Lock()
			fake.sftp = remote
			fake.mu.Unlock()
			session, ok := state.sessionByIDPointer(state.activeSessionID)
			if !ok {
				t.Fatal("no active session")
			}
			t.Cleanup(func() { state.closeSFTP(session) })
			startLocal := t.TempDir()
			session.host.Transfer = transferSFTP
			wantLocal, wantRemote := startLocal, "/home/test/docs"
			if mode == "fallback" {
				session.host.SFTPLocalStart = filepath.Join(startLocal, "missing")
				session.host.SFTPRemoteStart = "/missing"
				remote.mu.Lock()
				remote.missing["/missing"] = true
				remote.mu.Unlock()
				wantLocal = state.localSideStart()
				wantRemote = "/home/test"
			} else {
				session.host.SFTPLocalStart = startLocal
				session.host.SFTPRemoteStart = "/home/test/docs"
			}
			if mode == "separate connection" {
				session.fileConnectionSeparate = true
				dedicated := &fakeConn{sftp: remote}
				state.options.Dial = func(sshconn.Config) Connection { return dedicated }
				state.Click(hitSFTPOpen)
				dedicated.set(func(s *sshconn.Status) { s.Phase = sshconn.PhaseConnected })
			} else {
				state.Click(hitSFTPOpen)
			}
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && view.path == wantRemote && view.errorText == ""
			})
			state.toggleSFTPPane(session.files)
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return view.local && view.lfolder.path == wantLocal && view.errorText == ""
			})
		})
	}
}

func TestLocalStartupPathRequiresAnAbsolutePath(t *testing.T) {
	if _, err := localStartupPath("relative/dir"); err == nil {
		t.Fatal("a relative local startup folder was accepted")
	}
	dir := t.TempDir()
	if got, err := localStartupPath(dir); err != nil || got != dir {
		t.Fatalf("absolute startup folder = %q, %v; want %q", got, err, dir)
	}
}
