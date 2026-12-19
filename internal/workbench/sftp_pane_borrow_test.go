package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// paneBorrowFixture opens a file tab on the first server and a second connected
// workspace whose server the left pane can borrow.
func paneBorrowFixture(t *testing.T) (*State, *sftpWindow, *workbenchSFTPRemote, *Session, *fakeConn, *workbenchSFTPRemote) {
	t.Helper()
	state, world, _, _ := liveSession(t)
	state.sftpOpenMode = sftpOpenTab
	firstID := state.sessions[0].ID
	firstRemote := &workbenchSFTPRemote{
		cwd: "/home/test",
		entries: map[string][]os.FileInfo{
			"/home/test": {workbenchFileInfo{name: "notes.txt", size: 11, mode: 0o644, when: time.Unix(1_700_000_000, 0)}},
		},
		files: map[string][]byte{"/home/test/notes.txt": []byte("hello world")},
	}
	world.conns[0].mu.Lock()
	world.conns[0].sftp = firstRemote
	world.conns[0].mu.Unlock()
	first := mustSession(t, state, firstID)
	state.openSFTPWindow(first)
	w := state.sftpWindows[firstID]
	if w == nil {
		t.Fatal("the first server has no file tab")
	}
	waitSFTPTab(t, state, w, func() bool { return !w.view.busy && len(w.view.rows) == 1 })

	second, secondRemote := secondServer(t, state, world)
	secondRemote.mu.Lock()
	secondRemote.entries["/home/test"] = []os.FileInfo{
		workbenchFileInfo{name: "docs", mode: os.ModeDir | 0o755, when: time.Unix(1_700_000_100, 0)},
		workbenchFileInfo{name: "payload.txt", size: 5, mode: 0o644, when: time.Unix(1_700_000_200, 0)},
	}
	secondRemote.entries["/home/test/docs"] = []os.FileInfo{
		workbenchFileInfo{name: "guide.md", size: 7, mode: 0o644, when: time.Unix(1_700_000_300, 0)},
	}
	secondRemote.files["/home/test/docs/guide.md"] = []byte("guide\n")
	secondRemote.files["/home/test/payload.txt"] = []byte("hello")
	secondRemote.mu.Unlock()
	fake := second.conn.(*fakeConn)
	return state, w, firstRemote, second, fake, secondRemote
}

func paneWorkspace(t *testing.T, state *State, session *Session) layoutcore.WorkspaceID {
	t.Helper()
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		t.Fatal("the borrowed session has no workspace")
	}
	return workspace
}

// waitPaneSettled pumps the file tab itself, so a test does not depend on the
// active section or on a paint.
func waitPaneSettled(t *testing.T, w *sftpWindow, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		w.pump()
		if done() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("file tab did not settle: left=%+v right=%+v retiring=%d leftPath=%q leftRows=%v rightTransfers=%v",
		w.left.view != nil, w.right.view != nil, len(w.retiring), panePathText(w.left.view), paneRowNames(w.left.view), w.view.transfers)
}

func panePathText(view *sftpView) string {
	if view == nil {
		return ""
	}
	return view.sftpFolder.path
}

func paneRowNames(view *sftpView) []string {
	if view == nil {
		return nil
	}
	names := make([]string, 0, len(view.rows))
	for _, row := range view.rows {
		names = append(names, row.entry.Name)
	}
	return names
}

func TestBorrowingAServerLeavesTheOtherPaneAlone(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	rightView := w.view
	rightPath := rightView.sftpFolder.path
	rightRow := rightView.sftpFolder.selected
	rightOffset := w.ui.offset[1]
	if rightPath == "" || w.right.view != nil || !w.right.own {
		t.Fatalf("right pane did not open on the window's own server: path=%q view=%v own=%t", rightPath, w.right.view != nil, w.right.own)
	}

	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	if w.left.view.sessionID != second.ID || w.left.session.ID != second.ID {
		t.Fatalf("left pane borrowed session %d, want %d", w.left.view.sessionID, second.ID)
	}
	if w.left.view.sftpFolder.path != "/home/test" {
		t.Fatalf("left pane folder = %q", w.left.view.sftpFolder.path)
	}
	if w.right.view != nil || !w.right.own || w.paneView(false) != rightView {
		t.Fatal("borrowing into the left pane replaced the right pane's view")
	}
	if w.folder(false).path != rightPath || rightView.sftpFolder.selected != rightRow || w.ui.offset[1] != rightOffset {
		t.Fatalf("right pane state changed: path %q -> %q, selection %d -> %d, offset %.1f -> %.1f",
			rightPath, w.folder(false).path, rightRow, rightView.sftpFolder.selected, rightOffset, w.ui.offset[1])
	}
}

func TestBorrowedPaneSurvivesItsTerminalAndReconnect(t *testing.T) {
	t.Run("closed terminal falls back to this computer", func(t *testing.T) {
		state, w, _, second, _, _ := paneBorrowFixture(t)
		workspace := paneWorkspace(t, state, second)
		w.activateWorkspaceTab(true, workspace)
		waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

		state.closeSession(second.ID)
		waitPaneSettled(t, w, func() bool { return w.left.view == nil })

		if w.closed {
			t.Fatal("closing the borrowed terminal closed the file tab")
		}
		if w.paneRemote(true) || w.left.localWorkspace != 0 {
			t.Fatalf("left pane did not fall back to this computer: remote=%t workspace=%d",
				w.paneRemote(true), w.left.localWorkspace)
		}
		if w.right.view != nil || !w.right.own {
			t.Fatal("the fallback touched the right pane")
		}
	})

	t.Run("link drops and comes back", func(t *testing.T) {
		state, w, _, second, fake, secondRemote := paneBorrowFixture(t)
		workspace := paneWorkspace(t, state, second)
		w.activateWorkspaceTab(true, workspace)
		waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

		w.navigate(true, "/home/test/docs")
		waitPaneSettled(t, w, func() bool {
			return w.left.view != nil && !w.left.view.busy && w.left.view.path == "/home/test/docs"
		})
		borrowed, rightView := w.left.view, w.view

		clock := time.Second
		state.options.Now = func() time.Duration { return clock }
		state.connectionReconnect = reconnectThree
		fake.set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseClosed
			status.Err = sshconn.ErrDisconnected
		})
		state.Wake()

		if w.closed || w.left.view != borrowed {
			t.Fatalf("a dropped link closed or replaced the pane: closed=%t", w.closed)
		}
		if !w.paneRemote(true) || w.right.view != nil || !w.right.own || w.paneView(false) != rightView {
			t.Fatal("the dropped link touched the right pane")
		}

		fresh := &fakeConn{sftp: secondRemote}
		fresh.set(func(status *sshconn.Status) {
			status.Phase = sshconn.PhaseConnected
			status.ServerVersion = "SSH-2.0-Test"
			status.Method = "password"
		})
		state.options.Dial = func(sshconn.Config) Connection { return fresh }
		clock += time.Second
		state.Wake()

		waitPaneSettled(t, w, func() bool {
			return w.left.view == borrowed && w.left.view.worker != nil && !w.left.view.busy &&
				w.left.view.path == "/home/test/docs"
		})
		if w.left.sourceConn != fresh {
			t.Fatal("the pane did not follow the reconnected transport")
		}
		if w.right.view != nil || w.paneView(false) != rightView {
			t.Fatal("the reconnect touched the right pane")
		}
	})
}

// gatedSFTPRemote holds a server-to-server read until the test releases it, so
// the copy is still in flight when the source pane switches away.
type gatedSFTPRemote struct {
	*workbenchSFTPRemote
	gate chan struct{}
	once sync.Once
}

func (remote *gatedSFTPRemote) OpenTransferFile(remotePath string, flags int) (sftpclient.TransferFile, error) {
	if flags == os.O_RDONLY {
		remote.once.Do(func() { <-remote.gate })
	}
	return remote.workbenchSFTPRemote.OpenTransferFile(remotePath, flags)
}

// gatedRemoveRemote holds a deletion on the wire until the worker is closed or
// the test releases it, so a reconnect meets a deletion still in flight.
type gatedRemoveRemote struct {
	*workbenchSFTPRemote
	gate chan struct{}
	once sync.Once
}

func (remote *gatedRemoveRemote) Remove(remotePath string) error {
	<-remote.gate
	return remote.workbenchSFTPRemote.Remove(remotePath)
}

func (remote *gatedRemoveRemote) Close() error {
	remote.once.Do(func() { close(remote.gate) })
	return remote.workbenchSFTPRemote.Close()
}

func noticeShown(w *sftpWindow, detail string) bool {
	for _, notice := range w.notices.items {
		if notice.detail == detail {
			return true
		}
	}
	return false
}

func TestASecondLocalPaneIsRefused(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	if !w.paneTabDisabled(false) {
		t.Fatal("the right pane's local chip should be disabled while the left pane is local")
	}

	w.showPaneLocal(false)
	if !w.paneRemote(false) || !w.right.own {
		t.Fatal("the right pane left its server for a second local pane")
	}
	if !noticeShown(w, w.owner.messages.SFTPWindow.DualLocalNotAllowed) {
		t.Fatal("the refused local switch gave no notice")
	}

	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	w.showPaneLocal(false)
	waitPaneSettled(t, w, func() bool { return !w.paneRemote(false) && !w.navigationBusy() })
	if w.paneTabDisabled(true) != true {
		t.Fatal("the left pane's local chip should be disabled while the right pane is local")
	}
	borrowed := w.left.view
	w.showPaneLocal(true)
	if w.left.view != borrowed {
		t.Fatal("the left pane left its server for a second local pane")
	}
}

func TestSwitchRefusedByBusyPaneKeepsThePaneAndExplains(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	borrowed := w.left.view
	borrowed.busy = true

	w.activateWorkspaceTab(true, 0)
	if w.left.view != borrowed {
		t.Fatal("a busy pane was switched away from")
	}
	if !noticeShown(w, w.owner.messages.SFTPWindow.PaneBusy) {
		t.Fatal("the refused switch gave no notice")
	}
}

func TestCrossWindowDropOntoABorrowedPane(t *testing.T) {
	state, w, firstRemote, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	state.openSFTPWindow(second)
	peer := state.sftpWindows[second.ID]
	if peer == nil || peer == w {
		t.Fatal("the second server has no second window")
	}
	waitPaneSettled(t, peer, func() bool { return !peer.view.busy && peer.pendingLocal == "" })
	firstWorkspace := paneWorkspace(t, state, mustSession(t, state, w.session.ID))
	peer.activateWorkspaceTab(false, firstWorkspace)
	waitPaneSettled(t, peer, func() bool { return peer.right.view != nil && !peer.right.view.busy })
	if peer.right.view.sessionID != w.session.ID {
		t.Fatalf("peer right pane borrowed session %d, want %d", peer.right.view.sessionID, w.session.ID)
	}

	peer.queueEntriesFrom(w, true, false,
		[]sftpclient.Entry{{Name: "payload.txt", Size: 5, Mode: 0o644}}, "/home/test", "/home/test")
	waitPaneSettled(t, peer, func() bool {
		firstRemote.mu.Lock()
		body := string(firstRemote.files["/home/test/payload.txt"])
		firstRemote.mu.Unlock()
		return body == "hello"
	})
}

func TestCopyingAServersFolderOntoItselfQueuesNothing(t *testing.T) {
	state, w, firstRemote, _, _, _ := paneBorrowFixture(t)
	first := mustSession(t, state, w.session.ID)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, first))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	if w.left.view.sessionID != w.session.ID {
		t.Fatalf("the borrowed pane shows session %d, want %d", w.left.view.sessionID, w.session.ID)
	}
	// A source read that never returns would keep a copy in flight, so a copy
	// queued by mistake cannot pass by finishing before the check.
	gated := &gatedSFTPRemote{workbenchSFTPRemote: firstRemote, gate: make(chan struct{})}
	defer close(gated.gate)
	conn := w.session.conn.(*fakeConn)
	conn.mu.Lock()
	conn.sftp = gated
	conn.mu.Unlock()
	w.queueEntries(true, []sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}}, "/home/test/", "/home/test")
	for range 3 {
		w.pump()
	}
	if queued := w.queueCount(); queued != 0 {
		t.Fatalf("copying a server's folder onto itself queued %d transfers", queued)
	}
	if !noticeShown(w, w.owner.messages.SFTPWindow.SameFolderNotCopied) {
		t.Fatal("the dropped copy gave no notice")
	}
}

func TestPastingAServersFolderOntoItselfQueuesNothing(t *testing.T) {
	state, w, firstRemote, _, _, _ := paneBorrowFixture(t)
	first := mustSession(t, state, w.session.ID)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, first))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	// The paste targets the borrowed pane's folder, so put the pane on the
	// folder the clipboard's rows came from.
	w.navigate(true, "/home/test")
	waitPaneSettled(t, w, func() bool {
		return w.left.view.sftpFolder.path == "/home/test" && !w.left.view.busy
	})
	gated := &gatedSFTPRemote{workbenchSFTPRemote: firstRemote, gate: make(chan struct{})}
	defer close(gated.gate)
	conn := w.session.conn.(*fakeConn)
	conn.mu.Lock()
	conn.sftp = gated
	conn.mu.Unlock()
	// The system clipboard holds a file of its own: a refused paste must not
	// fall through to uploading it into this folder.
	local := filepath.Join(t.TempDir(), "from-explorer.txt")
	if err := os.WriteFile(local, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	clipFiles := []string{local}
	state.options.ClipboardFiles = func() ([]string, error) { return clipFiles, nil }
	state.setSFTPRemoteClipboard(sftpClipboard{
		view: w.left.view, sourceDir: "/home/test", open: w.left.view.openFiles,
		entries: []sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}},
		osFiles: clipFiles,
	})
	w.pasteClipboard()
	if transfers := w.view.worker.Transfers(nil); len(transfers) != 0 {
		t.Fatalf("the refused paste queued %d files from the system clipboard", len(transfers))
	}
	for range 3 {
		w.pump()
	}
	if queued := w.queueCount(); queued != 0 {
		t.Fatalf("pasting a server's folder onto itself queued %d transfers", queued)
	}
	if !noticeShown(w, w.owner.messages.SFTPWindow.SameFolderNotCopied) {
		t.Fatal("the dropped paste gave no notice")
	}
}

func TestCopyingBetweenFoldersOfOneServerQueuesACopy(t *testing.T) {
	state, w, firstRemote, _, _, _ := paneBorrowFixture(t)
	first := mustSession(t, state, w.session.ID)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, first))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	gated := &gatedSFTPRemote{workbenchSFTPRemote: firstRemote, gate: make(chan struct{})}
	defer close(gated.gate)
	conn := w.session.conn.(*fakeConn)
	conn.mu.Lock()
	conn.sftp = gated
	conn.mu.Unlock()
	firstRemote.mu.Lock()
	firstRemote.entries["/home/test/docs"] = nil
	firstRemote.mu.Unlock()
	w.queueEntries(true, []sftpclient.Entry{{Name: "notes.txt", Size: 11, Mode: 0o644}}, "/home/test", "/home/test/docs")
	for range 3 {
		w.pump()
	}
	if queued := w.queueCount(); queued != 1 {
		t.Fatalf("copying between two folders of one server queued %d transfers, want 1", queued)
	}
	if noticeShown(w, w.owner.messages.SFTPWindow.SameFolderNotCopied) {
		t.Fatal("a copy between different folders was refused")
	}
}

func TestSwitchingAwayFromABorrowedPaneDropsItsViewState(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	view := w.left.view

	cancelled := false
	view.cancelExtract = func() { cancelled = true }
	view.extracting = true
	view.compression = &sftpCompression{}
	editDir := t.TempDir()
	state.edits.list = append(state.edits.list, externalEdit{origin: w, view: view, id: 99, dir: editDir,
		local: filepath.Join(editDir, "notes.txt")})
	state.edits.opening.active = true
	state.edits.opening.view = view
	state.edits.opening.worker = view.worker

	w.activateWorkspaceTab(true, 0)
	waitPaneSettled(t, w, func() bool { return w.left.view == nil })

	if !cancelled || view.extracting || view.compression != nil {
		t.Fatalf("compression state survived the switch: cancelled=%t extracting=%t compression=%v",
			cancelled, view.extracting, view.compression)
	}
	if _, err := os.Stat(editDir); !os.IsNotExist(err) {
		t.Fatalf("external edit folder survived the switch: %v", err)
	}
	for _, edit := range state.edits.list {
		if edit.view == view {
			t.Fatal("external edit survived the switch")
		}
	}
	if state.edits.opening.active && state.edits.opening.view == view {
		t.Fatal("an external edit read survived the switch")
	}
}

func TestClosingAWindowDropsBorrowedPaneState(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	view := w.left.view
	cancelled := false
	view.cancelExtract = func() { cancelled = true }
	view.extracting = true
	view.compression = &sftpCompression{}

	w.onClosed()
	if !cancelled || view.extracting || view.compression != nil {
		t.Fatalf("compression state survived the close: cancelled=%t extracting=%t compression=%v",
			cancelled, view.extracting, view.compression)
	}
}

func TestOwnWorkspaceDoesNotFallBackToTheActiveWorkspace(t *testing.T) {
	state, w, _, _, _, _ := paneBorrowFixture(t)
	if got := state.sftpOwnWorkspace(nil); got != 0 {
		t.Fatalf("a window without a source owns workspace %d", got)
	}
	active := state.deck.ActiveWorkspace()
	w.ownWorkspace = 0
	w.right.remoteTab = 0
	if active != 0 && w.paneTabActive(false, active) {
		t.Fatalf("a standalone window highlighted workspace %d", active)
	}
}

func mustSession(t *testing.T, state *State, id uint32) *Session {
	t.Helper()
	session, ok := state.sessionByIDPointer(id)
	if !ok {
		t.Fatalf("session %d is gone", id)
	}
	return session
}

// remoteText is the file a server holds under name, as text.
func remoteText(remote *workbenchSFTPRemote, name string) string {
	remote.mu.Lock()
	defer remote.mu.Unlock()
	return string(remote.files[name])
}

func canvasHasText(canvas *gfx.Canvas, value string) bool {
	for _, text := range canvas.Texts() {
		if text.Value == value {
			return true
		}
	}
	return false
}

// holdSFTPRemovals keeps every removal on remote waiting until the returned
// function is called.
func holdSFTPRemovals(t *testing.T, remote *workbenchSFTPRemote) func() {
	t.Helper()
	gate := make(chan struct{})
	released := false
	release := func() {
		if !released {
			released = true
			close(gate)
		}
	}
	t.Cleanup(release)
	remote.mu.Lock()
	remote.removeGate = gate
	remote.mu.Unlock()
	return release
}

// waitSFTPRemovalHeld waits until remote holds a removal at the gate.
func waitSFTPRemovalHeld(t *testing.T, ready func(func() bool), remote *workbenchSFTPRemote) {
	t.Helper()
	ready(func() bool {
		remote.mu.Lock()
		defer remote.mu.Unlock()
		return remote.removeHeld > 0
	})
}

// secondServer opens another host's terminal and file panel in state, with its
// own in-memory file server, and returns the session and that server.
func secondServer(t *testing.T, state *State, world *world) (*Session, *workbenchSFTPRemote) {
	t.Helper()
	state.activeSection = sectionHosts
	for _, host := range state.hosts {
		if host.ID != state.selectedHostID {
			state.selectedHostID = host.ID
			break
		}
	}
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseConnected
		s.ServerVersion = "SSH-2.0-Test"
		s.Method = "password"
	})
	state.Wake()
	fake.shell(t).say("\x1b[0m")
	state.Wake()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("the second host has no session")
	}
	remote := &workbenchSFTPRemote{
		cwd:     "/home/test",
		entries: map[string][]os.FileInfo{"/home/test": nil},
		files:   map[string][]byte{},
	}
	fake.mu.Lock()
	fake.sftp = remote
	fake.mu.Unlock()
	state.openSFTP(session)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy })
	return session, remote
}

func waitSFTPTab(t *testing.T, state *State, w *sftpWindow, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if ready() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("file tab did not settle: busy=%t local=%q remote=%q error=%q",
		w.view.busy, w.view.lfolder.path, w.view.path, w.view.errorText)
}

func TestSwitchingTheSourcePaneDoesNotCancelARemoteCopy(t *testing.T) {
	state, w, firstRemote, second, fake, secondRemote := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	sourceView := w.left.view

	gated := &gatedSFTPRemote{workbenchSFTPRemote: secondRemote, gate: make(chan struct{})}
	fake.mu.Lock()
	fake.sftp = gated
	fake.mu.Unlock()

	entry := sourceView.rows[sftpRowIndex(t, sourceView, "payload.txt")].entry
	w.drag = sftpWindowDrag{active: true, fromLeft: true, sourceDir: "/home/test",
		entries: []sftpclient.Entry{entry}}
	w.drag.target = sftpDragTarget{kind: sftpDragPeer, peer: w, left: false, dir: "/home/test"}
	w.dropFileDrag()
	w.drag = sftpWindowDrag{}
	if len(sourceView.outgoingCopies) == 0 {
		t.Fatal("the drop did not queue a server-to-server copy")
	}

	w.activateWorkspaceTab(true, 0)
	if w.left.view != nil {
		t.Fatal("the source pane did not switch to this computer")
	}
	if len(w.retiring) != 1 || w.retiring[0] != sourceView {
		t.Fatalf("the source view was released instead of retired: retiring=%d", len(w.retiring))
	}
	if len(sourceView.outgoingCopies) == 0 {
		t.Fatal("switching the pane cancelled the copy")
	}

	close(gated.gate)
	waitPaneSettled(t, w, func() bool {
		firstRemote.mu.Lock()
		body := string(firstRemote.files["/home/test/payload.txt"])
		firstRemote.mu.Unlock()
		return len(w.retiring) == 0 && body == "hello"
	})

	firstRemote.mu.Lock()
	body := string(firstRemote.files["/home/test/payload.txt"])
	partial := firstRemote.files["/home/test/.motty.payload.txt.part"]
	firstRemote.mu.Unlock()
	if body != "hello" || partial != nil {
		t.Fatalf("destination file = %q, partial = %q", body, partial)
	}
	if sourceView.worker != nil || sourceView.openFiles != nil || sourceView.detached != nil {
		t.Fatal("the retired view kept its worker after the copy settled")
	}
}

// A copy into the borrowed pane runs on that pane's worker. When the link drops
// and reconnects mid-copy, the pane must keep the connection the copy holds and
// keep pumping its worker: only that pump settles the copy, and only then can
// the pane follow the new connection.
func TestReconnectWaitsForACopyIntoTheBorrowedPane(t *testing.T) {
	state, w, firstRemote, second, fake, secondRemote := paneBorrowFixture(t)
	workspace := paneWorkspace(t, state, second)
	w.activateWorkspaceTab(true, workspace)
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	dest := w.left.view

	own := w.session.conn.(*fakeConn)
	gated := &gatedSFTPRemote{workbenchSFTPRemote: firstRemote, gate: make(chan struct{})}
	own.mu.Lock()
	own.sftp = gated
	own.mu.Unlock()

	entry := w.view.rows[sftpRowIndex(t, w.view, "notes.txt")].entry
	w.drag = sftpWindowDrag{active: true, fromLeft: false, sourceDir: "/home/test",
		entries: []sftpclient.Entry{entry}}
	w.drag.target = sftpDragTarget{kind: sftpDragPeer, peer: w, left: true, dir: "/home/test"}
	w.dropFileDrag()
	w.drag = sftpWindowDrag{}
	if !dest.copiesInFlight() {
		t.Fatal("the drop did not queue a copy into the borrowed pane")
	}

	clock := time.Second
	state.options.Now = func() time.Duration { return clock }
	state.connectionReconnect = reconnectThree
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()

	fresh := &fakeConn{sftp: secondRemote}
	fresh.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.Method = "password"
	})
	state.options.Dial = func(sshconn.Config) Connection { return fresh }
	clock += time.Second
	state.Wake()

	w.pump() // a paint would pump the same way
	if w.left.sourceConn != fake {
		t.Fatal("the pane reconnected under a running copy")
	}
	if w.left.view != dest || w.left.view.worker == nil {
		t.Fatal("the pane dropped the worker its copy was writing through")
	}
	if !dest.copiesInFlight() {
		t.Fatal("the copy settled before the test released it")
	}
	worker := dest.worker

	close(gated.gate)
	waitPaneSettled(t, w, func() bool { return !dest.copiesInFlight() })
	secondRemote.mu.Lock()
	body := string(secondRemote.files["/home/test/notes.txt"])
	secondRemote.mu.Unlock()
	if body != "hello world" {
		t.Fatalf("copied file = %q, want %q", body, "hello world")
	}

	waitPaneSettled(t, w, func() bool {
		return w.left.sourceConn == fresh && w.left.view != nil && w.left.view.worker != nil && !w.left.view.busy
	})
	if w.left.view.worker == worker {
		t.Fatal("the pane kept the worker of the connection the copy held")
	}
}

// A reconnect of the terminal a pane borrows must settle a deletion the old
// worker was running: its result would never be read, so without settling the
// pane would show a deletion in progress forever.
func TestReconnectSettlesADeleteInTheBorrowedPane(t *testing.T) {
	state, w, _, second, fake, secondRemote := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	view := w.left.view

	gated := &gatedRemoveRemote{workbenchSFTPRemote: secondRemote, gate: make(chan struct{})}
	fake.mu.Lock()
	fake.sftp = gated
	fake.mu.Unlock()
	// A backstop only: the worker's Close releases the gate. A stuck worker must
	// fail this test, not hang it.
	time.AfterFunc(5*time.Second, func() { gated.once.Do(func() { close(gated.gate) }) })

	view.dialogEntries = []sftpclient.Entry{view.rows[sftpRowIndex(t, view, "payload.txt")].entry}
	state.startSFTPDelete(view, false)
	if !view.deletingRemote() {
		t.Fatal("the deletion did not start on the borrowed pane")
	}

	clock := time.Second
	state.options.Now = func() time.Duration { return clock }
	state.connectionReconnect = reconnectThree
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()

	fresh := &fakeConn{sftp: secondRemote}
	fresh.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.Method = "password"
	})
	state.options.Dial = func(sshconn.Config) Connection { return fresh }
	clock += time.Second
	state.Wake()

	worker := view.worker
	waitPaneSettled(t, w, func() bool {
		return w.left.sourceConn == fresh && w.left.view == view && view.worker != nil && view.worker != worker
	})
	if view.deletingRemote() {
		t.Fatal("the reconnect left the old worker's deletion marked in progress")
	}
}

// The paths below are the ones a borrowed pane's own view has to answer for:
// entering a rename, the history buttons, an upload's Skip all, the conflict
// prompt's Enter, Save link as and the status line. Reading the window's own
// view instead would act on the other server or on nothing at all.

func TestBorrowedPaneRenameKeysApplyToItsOwnSelection(t *testing.T) {
	state, w, _, second, _, secondRemote := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	view := w.left.view
	index := sftpRowIndex(t, view, "payload.txt")
	view.sftpFolder.selectRow(index, 0)
	if result := w.key(gfx.KeyEvent{Target: w.rowID(0, index), Key: gfx.KeyF2}); !result.Handled || view.rename == nil {
		t.Fatalf("F2 in the borrowed pane did not start a rename: %+v rename=%v", result, view.rename)
	}
	view.rename.field.SetText("moved.txt")
	if result := w.key(gfx.KeyEvent{Target: hitSFTPInlineRename, Key: gfx.KeyEnter}); !result.Handled {
		t.Fatal("Enter did not submit the borrowed pane's rename")
	}
	waitPaneSettled(t, w, func() bool { return remoteText(secondRemote, "/home/test/moved.txt") == "hello" })
	if w.view.rename != nil {
		t.Fatal("the window's own view took the borrowed pane's rename")
	}
}

func TestBorrowedPaneHistoryButtonsNavigateItsOwnHistory(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	view := w.left.view
	w.navigate(true, "/home/test/docs")
	waitPaneSettled(t, w, func() bool { return view.sftpFolder.path == "/home/test/docs" && !view.busy })

	own := w.view.sftpFolder.history
	if len(view.sftpFolder.history.entries) < 2 || view.sftpFolder.history.cursor == 0 {
		t.Fatalf("the borrowed pane recorded no history: entries=%d cursor=%d path=%q",
			len(view.sftpFolder.history.entries), view.sftpFolder.history.cursor, view.sftpFolder.path)
	}
	if result := w.pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonBack, Target: sftpWindowHistoryBack[0]}); !result.Handled {
		t.Fatal("the back button was not handled")
	}
	waitPaneSettled(t, w, func() bool { return view.sftpFolder.path == "/home/test" && !view.busy })

	w.navigate(true, "/home/test/docs")
	waitPaneSettled(t, w, func() bool { return view.sftpFolder.path == "/home/test/docs" && !view.busy })
	if result := w.key(gfx.KeyEvent{Target: w.rowID(0, 0), Key: gfx.KeyLeft, Modifiers: gfx.ModifierAlt}); !result.Handled {
		t.Fatal("Alt+Left in the borrowed pane was not handled")
	}
	waitPaneSettled(t, w, func() bool { return view.sftpFolder.path == "/home/test" && !view.busy })

	w.navigate(true, "/home/test/docs")
	waitPaneSettled(t, w, func() bool { return view.sftpFolder.path == "/home/test/docs" && !view.busy })
	w.click(sftpWindowHistoryBack[0])
	waitPaneSettled(t, w, func() bool { return view.sftpFolder.path == "/home/test" && !view.busy })

	if w.view.sftpFolder.history.cursor != own.cursor || len(w.view.sftpFolder.history.entries) != len(own.entries) {
		t.Fatal("the borrowed pane's history moved the window's own view")
	}
}

// A conflicting upload into a borrowed pane is captured from that pane's
// transfers, not from the window's own view: Skip all has to reach the server
// whose file the prompt is about.
func TestBorrowedPaneUploadSkipAllReachesItsOwnTransfers(t *testing.T) {
	state, w, _, second, _, secondRemote := paneBorrowFixture(t)
	w.activateWorkspaceTab(false, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.right.view != nil && !w.right.view.busy })
	view := w.right.view
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "payload.txt"), []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}

	w.queueEntries(true, []sftpclient.Entry{{Name: "payload.txt"}}, local, view.sftpFolder.path)
	waitPaneSettled(t, w, func() bool { return w.queueCount() == 1 && w.ui.queueConflicts == 1 })
	w.click(hitSFTPQueueSkipAll)
	waitPaneSettled(t, w, func() bool { w.queueCount(); return w.ui.queueConflicts == 0 })
	if got := remoteText(secondRemote, "/home/test/payload.txt"); got != "hello" {
		t.Fatalf("skip all overwrote the borrowed pane's file: %q", got)
	}
}

func TestBorrowedPaneConflictPromptTakesEnter(t *testing.T) {
	state, w, _, second, _, secondRemote := paneBorrowFixture(t)
	w.activateWorkspaceTab(false, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.right.view != nil && !w.right.view.busy })
	view := w.right.view
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "payload.txt"), []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}

	w.queueEntries(true, []sftpclient.Entry{{Name: "payload.txt"}}, local, view.sftpFolder.path)
	waitPaneSettled(t, w, func() bool { return state.transferConflictShowing(view) })
	if result := w.key(gfx.KeyEvent{Target: hitTransferConflictReplace, Key: gfx.KeyEnter}); !result.Handled {
		t.Fatal("Enter did not answer the borrowed pane's conflict prompt")
	}
	waitPaneSettled(t, w, func() bool { return remoteText(secondRemote, "/home/test/payload.txt") == "newer" })
}

func TestBorrowedPaneSaveLinkAsReadsItsOwnSelection(t *testing.T) {
	state, w, _, second, _, secondRemote := paneBorrowFixture(t)
	secondRemote.mu.Lock()
	secondRemote.entries["/home/test"] = append(secondRemote.entries["/home/test"],
		workbenchFileInfo{name: "alias", mode: os.ModeSymlink | 0o777, when: time.Unix(1_700_000_250, 0)})
	if secondRemote.links == nil {
		secondRemote.links = map[string]string{}
	}
	secondRemote.links["/home/test/alias"] = "/home/test/payload.txt"
	secondRemote.mu.Unlock()
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	view := w.left.view
	index := sftpRowIndex(t, view, "alias")
	view.sftpFolder.selectRow(index, 0)
	w.fileAction(true, hitSFTPSaveLinkAs)
	waitPaneSettled(t, w, func() bool { return view.dialog == sftpDialogSymlink && !view.busy })
	if view.linkSourcePath != "/home/test/alias" {
		t.Fatalf("the link dialog reads %q", view.linkSourcePath)
	}
	if w.view.dialog != sftpDialogNone {
		t.Fatal("the window's own view opened the link dialog")
	}
}

// A remote deletion running in a borrowed pane owns the status line: its
// progress and its cancel belong to that pane, not to the window's own view.
func TestBorrowedPaneDeleteReportsProgressInTheStatusLine(t *testing.T) {
	state, w, view, release := borrowedPaneUnderDelete(t, "payload.txt")

	if w.statusView() != view {
		t.Fatal("the status line reports the window's own view during the borrowed pane's deletion")
	}
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	if !canvasHasText(&canvas, state.messages.SFTPCancelTransfer) {
		t.Fatal("the status line gives no cancel for the borrowed pane's deletion")
	}
	if !canvasHasText(&canvas, fmt.Sprintf(state.messages.SFTPDeletingFmt, "payload.txt")) {
		t.Fatal("the status line does not show the borrowed pane's deletion progress")
	}

	release()
	waitSFTPTab(t, state, w, func() bool { return !view.deletingRemote() && sftpRowIndexOrNegative(view, "payload.txt") < 0 })
}

// A stale error on the window's own view must not hide the deletion running in
// the borrowed pane: the cancel is the reason the status line shows it.
func TestStatusLineKeepsTheBorrowedPanesDeleteCancel(t *testing.T) {
	state, w, view, release := borrowedPaneUnderDelete(t, "payload.txt")
	defer func() {
		release()
		waitSFTPTab(t, state, w, func() bool { return !view.deletingRemote() })
	}()

	w.view.errorText = "stale error"
	if w.statusView() != view {
		t.Fatal("a stale error hid the deleting pane from the status line")
	}
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	if !canvasHasText(&canvas, state.messages.SFTPCancelTransfer) {
		t.Fatal("a stale error hid the borrowed pane's delete cancel")
	}
	if !canvasHasText(&canvas, fmt.Sprintf(state.messages.SFTPDeletingFmt, "payload.txt")) {
		t.Fatal("a stale error hid the borrowed pane's deletion progress")
	}
}

// With nothing to act on, the status line keeps the window's own view status
// even while the borrowed pane is the active one: an upload queued into the
// window's own server still has to show.
func TestStatusLineFallsBackToTheWindowViewsStatus(t *testing.T) {
	state, w, _, second, _, _ := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })

	w.setActivePane(true)
	w.left.view.status = ""
	w.view.status = fmt.Sprintf(state.messages.SFTPQueuedFmt, "1 → /home/test")
	if w.statusView() != w.view {
		t.Fatal("the status line took the active pane over the window's own queued status")
	}
	var canvas gfx.Canvas
	w.paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	if !canvasHasText(&canvas, w.view.status) {
		t.Fatal("the status line dropped the window's own view status")
	}
}

// borrowedPaneUnderDelete borrows the second server into the left pane and
// starts deleting the named file there, held at the server so a test can look
// at the status line while the deletion runs.
func borrowedPaneUnderDelete(t *testing.T, name string) (*State, *sftpWindow, *sftpView, func()) {
	t.Helper()
	state, w, _, second, _, secondRemote := paneBorrowFixture(t)
	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.left.view != nil && !w.left.view.busy })
	view := w.left.view
	view.sftpFolder.selectRow(sftpRowIndex(t, view, name), 0)
	release := holdSFTPRemovals(t, secondRemote)
	state.openSFTPDialog(view, sftpDialogDelete)
	if view.dialog != sftpDialogDelete || len(view.dialogEntries) != 1 {
		t.Fatalf("delete dialog = %v entries %d", view.dialog, len(view.dialogEntries))
	}
	state.startSFTPDelete(view, false)
	waitSFTPRemovalHeld(t, func(ready func() bool) { waitSFTPTab(t, state, w, ready) }, secondRemote)
	return state, w, view, release
}

// borrowRightPane borrows the second server into the right pane, which keeps
// its own view and worker while the left pane stays on this computer.
func borrowRightPane(t *testing.T) (*State, *sftpWindow, *Session, *workbenchSFTPRemote) {
	t.Helper()
	state, w, _, second, _, secondRemote := paneBorrowFixture(t)
	w.activateWorkspaceTab(false, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool { return w.right.view != nil && !w.right.view.busy })
	return state, w, second, secondRemote
}

// Ctrl+C and Ctrl+V in a borrowed pane belong to that pane: the copy reads its
// selection and the paste writes through its own worker into its folder.
func TestBorrowedPaneCopyPasteUsesItsOwnView(t *testing.T) {
	state, w, _, secondRemote := borrowRightPane(t)
	view := w.right.view
	index := sftpRowIndex(t, view, "payload.txt")
	view.sftpFolder.selectRow(index, 0)
	if result := w.shortcut(gfx.KeyEvent{Target: w.rowID(1, index), Text: "c", Modifiers: keymap.Primary}); !result.Handled {
		t.Fatal("Ctrl+C was not handled on the borrowed pane")
	}
	clip := state.sftpRemoteClipboard()
	if clip.view != view || clip.sourceDir != "/home/test" {
		t.Fatalf("the copy did not read the borrowed pane: view=%p source=%q", clip.view, clip.sourceDir)
	}

	w.navigate(false, "/home/test/docs")
	waitPaneSettled(t, w, func() bool {
		return w.right.view == view && !view.busy && view.sftpFolder.path == "/home/test/docs"
	})
	if result := w.shortcut(gfx.KeyEvent{Target: sftpWindowList[1], Text: "v", Modifiers: keymap.Primary}); !result.Handled {
		t.Fatal("Ctrl+V was not handled on the borrowed pane")
	}
	waitPaneSettled(t, w, func() bool {
		return remoteText(secondRemote, "/home/test/docs/payload.txt") == "hello"
	})
}

// Escape closes the More menu the borrowed pane opened, and cancels the path
// navigation that pane started.
func TestBorrowedPaneEscapeClosesItsMenus(t *testing.T) {
	_, w, _, _ := borrowRightPane(t)

	w.click(sftpWindowMore[1])
	if !w.folder(false).headerMenuOpen {
		t.Fatal("the borrowed pane's More menu did not open")
	}
	if result := w.key(gfx.KeyEvent{Key: gfx.KeyEscape}); !result.Handled {
		t.Fatal("Escape was not handled")
	}
	if w.headerMenuOpen() {
		t.Fatal("Escape left the borrowed pane's More menu open")
	}

	view := w.right.view
	view.pathRequest, view.busy = "/home/test/docs", true
	view.operation = sftpclient.OperationList
	if result := w.key(gfx.KeyEvent{Target: sftpWindowPath[1], Key: gfx.KeyEscape}); !result.Handled {
		t.Fatal("Escape was not handled in the borrowed pane's path field")
	}
	if view.pathRequest != "" || view.busy {
		t.Fatalf("Escape left the borrowed pane navigating: request=%q busy=%t", view.pathRequest, view.busy)
	}
}

// The star, the places menu and the favorite editor of a borrowed pane follow
// the server that pane shows, not the window's own server.
func TestBorrowedPaneFavoriteFollowsItsServer(t *testing.T) {
	state, w, second, _ := borrowRightPane(t)
	view := w.right.view

	w.editFolderFavorite(false)
	if !view.bookmark.open {
		t.Fatal("the star did not open the borrowed pane's favorite editor")
	}
	if w.view.bookmark.open {
		t.Fatal("the star opened the window's own favorite editor")
	}
	if got := view.bookmark.fields[2].String(); got != "/home/test" {
		t.Fatalf("the editor's server folder = %q, want the borrowed folder", got)
	}
	w.click(hitSFTPBookmarkSave)
	if len(state.sftpBookmarks) != 1 {
		t.Fatalf("saved %d favorites, want one", len(state.sftpBookmarks))
	}
	if got := state.sftpBookmarks[0].host; got != second.host.CatalogID {
		t.Fatalf("the favorite was saved for host %q, want the borrowed server's %q", got, second.host.CatalogID)
	}
	if !w.directoryFavorite(false) {
		t.Fatal("the star does not read the borrowed pane's saved favorite")
	}
}

// Replace all on one upload conflict also answers the rest of that upload
// batch, even the files still queued behind the one that asked.
func TestBorrowedPaneUploadReplaceAllCoversItsBatch(t *testing.T) {
	state, w, _, secondRemote := borrowRightPane(t)
	secondRemote.mu.Lock()
	secondRemote.entries["/home/test"] = append(secondRemote.entries["/home/test"],
		workbenchFileInfo{name: "second.txt", size: 4, mode: 0o644, when: time.Unix(1_700_000_400, 0)})
	secondRemote.files["/home/test/second.txt"] = []byte("old\n")
	secondRemote.mu.Unlock()

	view := w.right.view
	// One upload at a time keeps the second file of the batch queued when the
	// first asks, so only the batch itself can answer it.
	view.worker.SetParallel(1)
	local := t.TempDir()
	for _, name := range []string{"payload.txt", "second.txt"} {
		if err := os.WriteFile(filepath.Join(local, name), []byte("newer\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.queueEntries(true, []sftpclient.Entry{{Name: "payload.txt"}, {Name: "second.txt"}}, local, view.sftpFolder.path)
	waitPaneSettled(t, w, func() bool { return state.transferConflictShowing(view) })

	w.click(hitTransferConflictReplaceAll)
	waitPaneSettled(t, w, func() bool {
		return !state.transferConflictShowing(view) &&
			remoteText(secondRemote, "/home/test/payload.txt") == "newer\n" &&
			remoteText(secondRemote, "/home/test/second.txt") == "newer\n"
	})
}
