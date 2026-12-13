package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	"motty/internal/term"
)

func openTestADBFiles(t *testing.T) (*State, *Session) {
	t.Helper()
	state, session, _, _ := openTestSFTP(t)
	session.host.Protocol = protocolADB
	session.host.CatalogID = "adb-device-1"
	return state, session
}

func TestADBDirectoryFavoritesEnabledForSavedConnectedHost(t *testing.T) {
	state, session := openTestADBFiles(t)
	places := sftpPlaceBrowser{owner: state, session: session, view: session.files}
	if !places.connected() {
		t.Fatal("connected ADB session reported places.connected() == false")
	}

	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	star, ok := hitByID(&canvas, hitSFTPBookmarkToggle)
	if !ok {
		t.Fatal("missing directory favorite star hit")
	}
	if star.Disabled {
		t.Fatal("directory favorite star is disabled on a connected saved ADB host")
	}

	session.files.bookmarksOpen = true
	canvas.Reset()
	state.Paint(&canvas, size)
	addLabel := state.messages.SFTPWindow.FavoriteAdd
	addFound, addDisabled := false, true
	for _, h := range canvas.Hits() {
		if h.Label == addLabel {
			addFound, addDisabled = true, h.Disabled
			break
		}
	}
	session.files.bookmarksOpen = false
	if !addFound || addDisabled {
		t.Fatalf("Favorites dropdown %q: found=%v disabled=%v, want enabled", addLabel, addFound, addDisabled)
	}

	// The star opens the favorite editor; saving keeps the device directory,
	// and Remove in the editor forgets it again.
	state.Click(hitSFTPBookmarkToggle)
	if !session.files.bookmark.open {
		t.Fatal("the star did not open the favorite editor")
	}
	state.Click(hitSFTPBookmarkSave)
	if marks := places.favorites(false); len(marks) != 1 || marks[0].bookmark.path != session.files.path {
		t.Fatalf("favorites after star click = %+v, want [%q]", marks, session.files.path)
	}
	state.Click(hitSFTPBookmarkToggle)
	state.Click(hitSFTPBookmarkRemove)
	if marks := places.favorites(false); len(marks) != 0 {
		t.Fatalf("favorites after removing the favorite = %+v, want empty", marks)
	}

	// Negative counterexamples: disconnected ADB, local, and serial stay disconnected.
	session.phase = sshconn.PhaseClosed
	if places.connected() {
		t.Fatal("disconnected ADB session should not report places.connected()")
	}
	session.phase = sshconn.PhaseConnected
	session.host.Protocol = protocolSerial
	if places.connected() {
		t.Fatal("serial session should not report places.connected()")
	}
	session.host.Protocol = protocolSSH
	session.HostID = localHostID
	if places.connected() {
		t.Fatal("local session should not report remote places.connected()")
	}
}

func TestADBTerminalMenuFilesEnabledWhenConnected(t *testing.T) {
	state, session := openTestADBFiles(t)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	state.terminalMenu = terminalMenu{
		open:    true,
		session: session.ID,
		at:      gfx.Point{X: 300, Y: 300},
	}
	canvas.Reset()
	state.Paint(&canvas, size)
	filesItem, ok := menuHit(&canvas, state, hitTerminalMenuFiles)
	if !ok {
		t.Fatal("terminal context menu missing Files item")
	}
	if filesItem.Disabled {
		t.Fatal("terminal context menu Files item is disabled on a connected ADB session")
	}

	// Negative counterexample: disconnected ADB (conn == nil) disables the item.
	savedConn := session.conn
	session.conn = nil
	canvas.Reset()
	state.Paint(&canvas, size)
	filesItem, ok = menuHit(&canvas, state, hitTerminalMenuFiles)
	if !ok || !filesItem.Disabled {
		t.Fatalf("disconnected ADB Files menu item: ok=%v disabled=%v, want disabled", ok, filesItem.Disabled)
	}
	session.conn = savedConn
}

func TestADBEmptyFilesPanelOffersOpenWhenConnected(t *testing.T) {
	state, session := openTestADBFiles(t)
	state.closeSFTP(session)

	canvas := paintEmptyPanelForTest(state, session)
	if _, ok := hitByID(canvas, hitSFTPOpen); !ok || !state.chrome.sftpEmpty.canConnect {
		t.Fatalf("empty Files panel on connected ADB: canConnect=%v openButton=%v, want both true",
			state.chrome.sftpEmpty.canConnect, ok)
	}

	// Negative counterexample: disconnected ADB cannot connect.
	session.phase = sshconn.PhaseClosed
	canvas = paintEmptyPanelForTest(state, session)
	if _, ok := hitByID(canvas, hitSFTPOpen); ok || state.chrome.sftpEmpty.canConnect {
		t.Fatalf("disconnected ADB empty Files panel: canConnect=%v openButton=%v, want both false",
			state.chrome.sftpEmpty.canConnect, ok)
	}
}

func TestADBTerminalAcceptsDroppedFileUpload(t *testing.T) {
	state, session := openTestADBFiles(t)
	session.term.reportedDirectory = term.Cwd{Path: "/sdcard/Download"}
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	geom := state.terminalWindowLayout(session.ID)
	drop, ok := state.terminalUploadAt(geom.left+20, geom.top+20)
	if !ok {
		t.Fatal("terminalUploadAt rejected a connected ADB terminal")
	}
	if drop.directory != "/sdcard/Download" {
		t.Fatalf("drop.directory = %q, want /sdcard/Download", drop.directory)
	}

	// Falls back to session.files.path when no shell directory was reported.
	session.term.reportedDirectory = term.Cwd{}
	session.files.path = "/data/local/tmp"
	drop, ok = state.terminalUploadAt(geom.left+20, geom.top+20)
	if !ok || drop.directory != "/data/local/tmp" {
		t.Fatalf("fallback drop = (%+v, %v), want /data/local/tmp", drop, ok)
	}

	// Negative counterexample: disconnected ADB or local terminal must not accept remote drop.
	session.phase = sshconn.PhaseClosed
	if _, ok := state.terminalUploadAt(geom.left+20, geom.top+20); ok {
		t.Fatal("disconnected ADB terminal should not accept drop upload")
	}
	session.phase = sshconn.PhaseConnected
	session.HostID = localHostID
	if _, ok := state.terminalUploadAt(geom.left+20, geom.top+20); ok {
		t.Fatal("local terminal should not accept remote drop upload")
	}
}
