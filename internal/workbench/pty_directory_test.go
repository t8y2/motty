package workbench

import (
	"path"
	"testing"

	"motty/internal/term"
)

func ptyDirectoryReport(token, dir string) string {
	return "\x1b]777;motty-cwd;" + token + ";pty;file://host" + dir + "\a"
}

// A PTY-only fallback session has no OSC 133 prompt markers, so it relies on
// its token-bound motty-cwd;pty report to record startDirectory for reconnects,
// restarts, and pane splits without trusting plain OSC 7 or weakening file-drop
// confirmation.
func TestPtyDirectoryIntegrationUpdatesStartDirectorySecurely(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	tr := session.term
	tr.resetFolderSync()
	tr.integrated = false
	state.terminalDirectoryDirty = false

	// Plain OSC 7 (e.g. from a nested SSH or program) drives following only and
	// must not replace the session's reconnect directory.
	shell.say("\x1b]7;file://nested/etc\a")
	state.Wake()
	if session.startDirectory != "" {
		t.Fatalf("plain OSC 7 changed startDirectory to %q", session.startDirectory)
	}

	// Wrong token and malformed/relative paths must be rejected.
	shell.say(ptyDirectoryReport("wrong-token", "/evil"))
	shell.say("\x1b]777;motty-cwd;" + tr.folderToken + ";pty;relative/dir\a")
	shell.say(ptyDirectoryReport(tr.folderToken, "/bad%0apath"))
	state.Wake()
	if session.startDirectory != "" {
		t.Fatalf("untrusted pty report changed startDirectory to %q", session.startDirectory)
	}

	// A valid token-bound PTY report records startDirectory, marks state dirty,
	// updates reportedDirectory/followPath, and keeps directoryConfirmed false.
	shell.say(ptyDirectoryReport(tr.folderToken, "/srv/app/./nested"))
	state.Wake()
	if session.startDirectory != "/srv/app/nested" {
		t.Fatalf("startDirectory = %q, want /srv/app/nested", session.startDirectory)
	}
	if saved, _, err := loadState(state.options.StatePath); err != nil {
		t.Fatal(err)
	} else if len(saved.Sessions) != 1 || saved.Sessions[0].RemoteDirectory != "/srv/app/nested" {
		t.Fatalf("saved sessions = %+v, want RemoteDirectory /srv/app/nested", saved.Sessions)
	}
	if tr.reportedDirectory != (term.Cwd{Host: "host", Path: "/srv/app/./nested"}) {
		t.Fatalf("reportedDirectory = %+v", tr.reportedDirectory)
	}
	if tr.followPath != "/srv/app/./nested" {
		t.Fatalf("followPath = %q, want /srv/app/./nested", tr.followPath)
	}
	if tr.directoryConfirmed {
		t.Fatal("pty-only report must not confirm a file-drop destination")
	}
	if tr.folderIntegrationSeen || tr.promptStarted {
		t.Fatal("pty-only report must not claim OSC 133 prompt ownership")
	}
	if got := session.splitDirectory(); got != "/srv/app/nested" {
		t.Fatalf("splitDirectory = %q, want /srv/app/nested", got)
	}

	// A fresh PTY-only report must stay ignored while a manual su child owns
	// the terminal, or once full OSC 133 integration is active.
	tr.injection.childDirectory = true
	shell.say(ptyDirectoryReport(tr.folderToken, "/root"))
	state.Wake()
	if session.startDirectory != "/srv/app/nested" {
		t.Fatalf("pty report during childDirectory changed startDirectory to %q", session.startDirectory)
	}
	tr.injection.childDirectory = false
	tr.folderIntegrationSeen = true
	shell.say(ptyDirectoryReport(tr.folderToken, "/opt/other"))
	state.Wake()
	if session.startDirectory != "/srv/app/nested" {
		t.Fatalf("pty report after OSC 133 integration changed startDirectory to %q", session.startDirectory)
	}

	// Rotating the token on reconnect invalidates the previous token.
	oldToken := tr.folderToken
	tr.resetFolderSync()
	shell.say(ptyDirectoryReport(oldToken, "/stale"))
	state.Wake()
	if session.startDirectory != "/srv/app/nested" {
		t.Fatalf("stale token changed startDirectory to %q", session.startDirectory)
	}
}

// An OSC 7 from a login script or program remains on the screen after
// the PTY hook reports a newer directory. Files must follow the newer report.
func TestPtyDirectoryIntegrationReplaysLatestDirectory(t *testing.T) {
	const previous = "/home/test"
	const current = "/home/test/docs"
	for _, action := range []string{"open", "resume following"} {
		t.Run(action, func(t *testing.T) {
			state, _, fake, shell := liveSession(t)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			t.Cleanup(func() { state.closeSFTP(session) })
			fake.mu.Lock()
			fake.sftp = testSFTPRemote()
			fake.mu.Unlock()

			if action == "resume following" {
				state.Click(hitSFTPOpen)
				waitSFTP(t, state, session, func(view *sftpView) bool {
					return !view.busy && view.path == previous
				})
				if !state.toggleSFTPFollow(session) || !state.sftpFollowOff {
					t.Fatal("could not turn off following")
				}
			}

			tr := session.term
			tr.resetFolderSync()
			tr.integrated = false
			shell.say("\x1b]7;file://host" + previous + "\a" + ptyDirectoryReport(tr.folderToken, current))
			state.Wake()
			if cwd, ok := tr.screen.WorkingDirectory(); !ok || cwd.Path != previous {
				t.Fatalf("raw directory = %q, want stale %q", cwd.Path, previous)
			}
			if tr.reportedDirectory.Path != current {
				t.Fatalf("accepted directory = %q, want %q", tr.reportedDirectory.Path, current)
			}

			if action == "open" {
				state.Click(hitSFTPOpen)
			} else if !state.toggleSFTPFollow(session) || state.sftpFollowOff {
				t.Fatal("could not turn following back on")
			}
			if tr.reportedDirectory.Path != current {
				t.Fatalf("replaying directory changed accepted directory to %q, want %q", tr.reportedDirectory.Path, current)
			}
			waitSFTP(t, state, session, func(view *sftpView) bool {
				return !view.busy && view.path == current
			})
			if tr.directoryConfirmed || session.startDirectory != current {
				t.Fatalf("replay changed directory confirmation or reconnect target: confirmed=%v target=%q", tr.directoryConfirmed, session.startDirectory)
			}
		})
	}
}

// Relative underlined file targets use the latest directory when the PTY hook
// has sent a token-bound report after the last raw OSC 7.
func TestUnderlinedFileTargetUsesLatestPtyDirectory(t *testing.T) {
	const current = "/srv/app"
	for _, test := range []struct{ name, legacy string }{
		{name: "token-bound report only"},
		{name: "older OSC 7 report", legacy: "/old/directory"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			session := &state.sessions[0]
			tr := session.term
			tr.resetFolderSync()
			tr.integrated = false

			if test.legacy != "" {
				shell.say("\x1b]7;file://host" + test.legacy + "\a")
			}
			shell.say(ptyDirectoryReport(tr.folderToken, current) + "\x1b[4mmain.go\x1b[24m")
			state.Wake()
			if cwd, ok := tr.screen.WorkingDirectory(); cwd.Path != test.legacy || ok != (test.legacy != "") {
				t.Fatalf("raw directory = %q, %v, want %q", cwd.Path, ok, test.legacy)
			}
			if got, ok := underlinedFileTarget(session, term.Position{Row: 0, Column: 0}); !ok || got != path.Join(current, "main.go") {
				t.Fatalf("underlinedFileTarget = %q, %v; want %q, true", got, ok, path.Join(current, "main.go"))
			}
		})
	}
}
