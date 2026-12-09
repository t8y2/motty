package workbench

import (
	"os"
	"sync"
	"testing"
	"time"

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
	w.drag = sftpWindowDrag{active: true, fromLocal: true, sourceDir: "/home/test",
		entries: []sftpclient.Entry{entry}}
	w.drag.target = sftpDragTarget{kind: sftpDragPeer, peer: w, local: false, dir: "/home/test"}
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
