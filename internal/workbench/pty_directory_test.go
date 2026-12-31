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

// Relative underlined file targets must keep resolving when a PTY-only session
// has only a token-bound reportedDirectory and no raw OSC 7 in screen state.
func TestUnderlinedFileTargetFallsBackToReportedDirectory(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	tr := session.term
	tr.resetFolderSync()
	tr.integrated = false

	shell.say(ptyDirectoryReport(tr.folderToken, "/srv/app") + "\x1b[4mmain.go\x1b[24m")
	state.Wake()
	if _, ok := tr.screen.WorkingDirectory(); ok {
		t.Fatal("expected screen WorkingDirectory to be empty without raw OSC 7")
	}
	got, ok := underlinedFileTarget(session, term.Position{Row: 0, Column: 0})
	if !ok || got != path.Join("/srv/app", "main.go") {
		t.Fatalf("underlinedFileTarget = %q, %v; want /srv/app/main.go, true", got, ok)
	}
}
