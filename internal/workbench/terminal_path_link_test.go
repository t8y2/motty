package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func TestTerminalPathLinkResolvesLocalFilesAndRemotePaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("path detection links POSIX paths; Windows drive paths are not detected yet")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "compact-avatar.png")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	local := &Session{HostID: localHostID, term: newTerminal(80, 24)}
	if got, ok := terminalPathLink(local, file); !ok || got != file {
		t.Fatalf("local path = %q ok=%t, want %q", got, ok, file)
	}
	if got, ok := terminalPathLink(local, file+":12:3"); !ok || got != file {
		t.Fatalf("local path with line suffix = %q ok=%t, want %q", got, ok, file)
	}
	for _, missing := range []string{file + ".missing", "/usr/bin:/bin", file + "*", file + "?"} {
		if got, ok := terminalPathLink(local, missing); ok {
			t.Fatalf("local %q resolved to %q", missing, got)
		}
	}
	remote := &Session{host: Host{Protocol: protocolSSH}, conn: &fakeConn{}, term: newTerminal(80, 24)}
	if got, ok := terminalPathLink(remote, "/tmp/compact-avatar.png"); !ok || got != "/tmp/compact-avatar.png" {
		t.Fatalf("remote path = %q ok=%t", got, ok)
	}
	if got, ok := terminalPathLink(remote, "/model"); ok {
		t.Fatalf("single-segment remote path resolved to %q", got)
	}
	remote.term.reportedHome = "/home/me"
	if got, ok := terminalPathLink(remote, "~/notes/todo.md"); !ok || got != "/home/me/notes/todo.md" {
		t.Fatalf("remote home path = %q ok=%t", got, ok)
	}
}

// A plain absolute path under the pointer is a link like an OSC 8 link: it is
// underlined on hover and opened by the platform's shortcut click.
func TestTerminalPathLinkHoversAndOpensWithModifier(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("path detection links POSIX paths; Windows drive paths are not detected yet")
	}
	dir, err := os.MkdirTemp("/tmp", "motty-path-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	file := filepath.Join(dir, "compact-avatar.png")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	state, session, geometry := selectionState()
	session.HostID = localHostID
	session.term.screen.SetPathLink(func(raw string) (string, bool) { return terminalPathLink(session, raw) })
	opened := ""
	session.term.openLink = func(target string) { opened = target }
	session.term.write([]byte("ok " + file + "\r\n"))
	hit := terminalTestHit(state, session)
	x, y := cellPoint(geometry, 0, 3, state.cellWidth, state.cellHeight)
	if result := state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Target: hit, X: x, Y: y, Viewport: state.viewport}); !result.Repaint {
		t.Fatal("hover over a path did not repaint")
	}
	if link, ok := session.term.links.hoveredLink(session.term.screen); !ok || link.Target != file {
		t.Fatalf("hovered link = %+v ok=%t, want %q", link, ok, file)
	}
	click := func(modifiers gfx.Modifiers) {
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, Modifiers: modifiers, Target: hit, X: x, Y: y, Viewport: state.viewport})
		state.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, Modifiers: modifiers, Target: hit, X: x, Y: y, Captured: true, Viewport: state.viewport})
	}
	click(0)
	if opened != "" {
		t.Fatalf("plain click opened %q", opened)
	}
	click(keymap.Primary)
	if opened != file {
		t.Fatalf("modifier click opened %q, want %q", opened, file)
	}
}

// A file link in a local terminal opens with the system's default
// application; a folder opens in the file manager, and a file the system
// would run is only revealed there.
func TestLocalFileLinkOpensWithDefaultApplication(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "tool")
	if err := os.WriteFile(exe, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	state := &State{}
	opened := ""
	revealed := make(chan string, 1)
	folder := make(chan string, 1)
	state.options.OpenPath = func(path string) error {
		if path == exe {
			return errors.New("executable")
		}
		opened = path
		return nil
	}
	state.options.RevealPath = func(path string) error { revealed <- path; return nil }
	state.options.OpenFolder = func(path string) error { folder <- path; return nil }
	session := &Session{HostID: localHostID}
	if !state.showFile(session, file, sftpReveal{}) || opened != file {
		t.Fatalf("regular file opened %q, want %q", opened, file)
	}
	if !state.showFile(session, exe, sftpReveal{}) {
		t.Fatal("executable file was not handled")
	}
	if got := waitReveal(t, state, revealed); got != exe {
		t.Fatalf("executable revealed %q, want %q", got, exe)
	}
	if opened == exe {
		t.Fatalf("executable %q was opened instead of revealed", exe)
	}
	if !state.showFile(session, dir, sftpReveal{}) {
		t.Fatal("folder was not handled")
	}
	if got := waitReveal(t, state, folder); got != dir {
		t.Fatalf("folder opened %q, want %q", got, dir)
	}
}

// waitReveal pumps file manager outcomes until the one from launchFileManager
// arrives, leaving the state ready for the next request.
func waitReveal(t *testing.T, state *State, result <-chan string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpRevealResults()
		select {
		case got := <-result:
			waitRevealDone(t, state)
			return got
		default:
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("file manager did not run")
	return ""
}

func waitRevealDone(t *testing.T, state *State) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpRevealResults()
		if !state.revealBusy {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reveal outcome was not pumped")
}
