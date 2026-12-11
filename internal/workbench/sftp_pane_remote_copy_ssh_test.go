package workbench

import (
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// TestSFTPRemotePaneDragOverLoopbackSSH copies between two borrowed servers over
// real SSH. Run two tools/e2esshd instances and point the test at their ports:
//
//	go -C tools/e2esshd build -o e2esshd .
//	./e2esshd 2232 & ./e2esshd 2233 &
//	MOTTY_TEST_SFTP_PANE_SSH_PORTS=2232,2233 go test ./internal/workbench \
//	  -run '^TestSFTPRemotePane(DragOver|LinkDropKeepsFolderOver)LoopbackSSH$' -count=1 -v
func TestSFTPRemotePaneDragOverLoopbackSSH(t *testing.T) {
	state, first, second := paneSSHFixture(t)

	state.sftpOpenMode = sftpOpenTab
	state.openSFTPWindow(first)
	w := state.sftpWindows[first.ID]
	if w == nil {
		t.Fatal("the first server has no file tab")
	}
	waitPaneSettled(t, w, func() bool {
		return w.view != nil && w.view.worker != nil && !w.view.busy && len(w.view.rows) > 0
	})
	rightWD := paneWorkingDirectory(t, w.view)
	w.navigate(false, rightWD)
	waitPaneSettled(t, w, func() bool {
		return !w.view.busy && w.folder(false).path == rightWD
	})

	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool {
		return w.left.view != nil && !w.left.view.busy && len(w.left.view.rows) > 0
	})
	source := w.left.view
	// e2esshd reports its fixture as the working directory; an absolute "/" is
	// the real file system on Windows.
	leftWD := paneWorkingDirectory(t, source)
	w.navigate(true, leftWD)
	waitPaneSettled(t, w, func() bool {
		return w.left.view != nil && !w.left.view.busy &&
			sftpRowIndexOrNegative(w.left.view, "alpha.txt") >= 0
	})
	source = w.left.view
	target := w.paneView(false)
	if target == nil || target.worker == nil {
		t.Fatal("the right pane is not showing a server")
	}

	// Both servers serve the same fixture, so copy a name only the source has.
	const name = "pane-copy.txt"
	want := []byte("copied between panes\n")
	createPaneFile(t, source, path.Join(leftWD, name), want)
	state.listSFTP(source, leftWD)
	waitPaneSettled(t, w, func() bool {
		return w.left.view != nil && !w.left.view.busy &&
			sftpRowIndexOrNegative(w.left.view, name) >= 0
	})
	source = w.left.view
	sourceDir := source.sftpFolder.path
	targetDir := target.sftpFolder.path
	entry := source.rows[sftpRowIndex(t, source, name)].entry

	w.drag = sftpWindowDrag{active: true, fromLocal: true, sourceDir: sourceDir,
		entries: []sftpclient.Entry{entry}}
	w.drag.target = sftpDragTarget{kind: sftpDragPeer, peer: w, local: false, dir: targetDir}
	w.dropFileDrag()
	w.drag = sftpWindowDrag{}
	if len(source.outgoingCopies) == 0 {
		t.Fatalf("the drop did not queue a copy: target=%q source=%q", target.sftpFolder.path, source.sftpFolder.path)
	}

	destination := path.Join(targetDir, name)
	waitPaneSettled(t, w, func() bool {
		for _, transfer := range target.transfers {
			if transfer.Operation == sftpclient.OperationRemoteCopy &&
				transfer.State == sftpclient.TransferCompleted {
				return true
			}
		}
		return false
	})
	if got := string(readPaneFile(t, target, destination)); got != string(want) {
		t.Fatalf("destination file = %q, want %q", got, want)
	}
	if len(source.outgoingCopies) != 0 || len(w.retiring) != 0 {
		t.Fatal("the server-to-server copy did not settle through the normal release")
	}
}

// TestSFTPRemotePaneLinkDropKeepsFolderOverLoopbackSSH drops the borrowed
// terminal's real SSH transport. The pane must stay on screen while the link is
// down, and the automatic retry must reopen it in the folder it showed.
func TestSFTPRemotePaneLinkDropKeepsFolderOverLoopbackSSH(t *testing.T) {
	state, first, second := paneSSHFixture(t)

	state.sftpOpenMode = sftpOpenTab
	state.openSFTPWindow(first)
	w := state.sftpWindows[first.ID]
	if w == nil {
		t.Fatal("the first server has no file tab")
	}
	waitPaneSettled(t, w, func() bool {
		return w.view != nil && w.view.worker != nil && !w.view.busy && len(w.view.rows) > 0
	})

	w.activateWorkspaceTab(true, paneWorkspace(t, state, second))
	waitPaneSettled(t, w, func() bool {
		return w.left.view != nil && !w.left.view.busy && len(w.left.view.rows) > 0
	})
	leftWD := paneWorkingDirectory(t, w.left.view)
	docs := path.Join(leftWD, "docs")
	w.navigate(true, docs)
	waitPaneSettled(t, w, func() bool {
		return w.left.view != nil && !w.left.view.busy && w.left.view.path == docs &&
			sftpRowIndexOrNegative(w.left.view, "guide.txt") >= 0
	})
	borrowed, rightView := w.left.view, w.view

	clock := time.Second
	state.options.Now = func() time.Duration { return clock }
	state.connectionReconnect = reconnectThree
	second.conn.(realConn).Conn.Close()
	state.Wake()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && second.phase == sshconn.PhaseConnected {
		state.Wake()
		time.Sleep(5 * time.Millisecond)
	}
	if second.phase == sshconn.PhaseConnected {
		t.Fatal("the closed transport did not report a dropped link")
	}
	if w.closed || w.left.view != borrowed {
		t.Fatalf("a dropped link closed or replaced the pane: closed=%t", w.closed)
	}
	if w.right.view != nil || w.paneView(false) != rightView {
		t.Fatal("the dropped link touched the right pane")
	}

	clock += time.Second
	state.Wake()
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if second.phase == sshconn.PhaseHostKeyPrompt {
			state.Click(hitHostKeyTrust)
		}
		state.Wake()
		if w.left.view == borrowed && w.left.view.worker != nil && !w.left.view.busy && w.left.view.path == docs {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if w.left.view != borrowed {
		t.Fatal("the reconnect replaced the pane's view")
	}
	if w.left.view.path != docs || sftpRowIndexOrNegative(w.left.view, "guide.txt") < 0 {
		t.Fatalf("the reconnected pane lost its folder: path=%q rows=%v", w.left.view.path, paneRowNames(w.left.view))
	}
	if w.right.view != nil || w.paneView(false) != rightView {
		t.Fatal("the reconnect touched the right pane")
	}
}

func paneSSHPorts(t *testing.T) [2]uint16 {
	t.Helper()
	raw := os.Getenv("MOTTY_TEST_SFTP_PANE_SSH_PORTS")
	if raw == "" {
		t.Skip("set MOTTY_TEST_SFTP_PANE_SSH_PORTS=portA,portB with two tools/e2esshd servers")
	}
	parts := strings.Split(raw, ",")
	if len(parts) != 2 {
		t.Fatalf("MOTTY_TEST_SFTP_PANE_SSH_PORTS = %q, want two comma-separated ports", raw)
	}
	var ports [2]uint16
	for index, text := range parts {
		port, err := strconv.ParseUint(strings.TrimSpace(text), 10, 16)
		if err != nil || port == 0 {
			t.Fatalf("invalid loopback port %q", text)
		}
		ports[index] = uint16(port)
	}
	return ports
}

func paneSSHFixture(t *testing.T) (*State, *Session, *Session) {
	t.Helper()
	ports := paneSSHPorts(t)
	_, options := newWorld(t)
	options.Invalidate = func() {}
	options.Dial = func(config sshconn.Config) Connection { return realConn{sshconn.Dial(config)} }
	state := newTestState(t, options)
	host := state.hosts[0]
	host.Address, host.User, host.Auth = "127.0.0.1", "ops", authPassword
	state.hosts = []Host{host}
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "secret"); err != nil {
		t.Fatal(err)
	}
	return state, paneSSHConnect(t, state, host, ports[0]), paneSSHConnect(t, state, host, ports[1])
}

func paneSSHConnect(t *testing.T, state *State, host Host, port uint16) *Session {
	t.Helper()
	host.Port = port
	session := state.newHostSession(host)
	if session == nil {
		t.Fatalf("no SSH session for port %d", port)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if session.phase == sshconn.PhaseHostKeyPrompt {
			state.Click(hitHostKeyTrust)
		}
		state.Wake()
		if session.phase == sshconn.PhaseConnected && session.hasServer() && session.conn != nil {
			return session
		}
		time.Sleep(5 * time.Millisecond)
	}
	var statusErr error
	if session.conn != nil {
		statusErr = session.conn.Status().Err
	}
	t.Fatalf("loopback %d did not connect: phase=%v term=%t conn=%t status=%q error=%v",
		port, session.phase, session.term != nil, session.conn != nil, state.status, statusErr)
	return nil
}

func readPaneFile(t *testing.T, view *sftpView, remotePath string) []byte {
	t.Helper()
	files := openPaneFiles(t, view)
	defer files.Close()
	file, err := files.Open(remotePath)
	if err != nil {
		t.Fatalf("read %s: %v", remotePath, err)
	}
	defer file.Close()
	body, err := io.ReadAll(file)
	if err != nil {
		t.Fatalf("read %s: %v", remotePath, err)
	}
	return body
}

func createPaneFile(t *testing.T, view *sftpView, remotePath string, body []byte) {
	t.Helper()
	files := openPaneFiles(t, view)
	defer files.Close()
	writer, ok := files.(interface {
		OpenTransferFile(string, int) (sftpclient.TransferFile, error)
	})
	if !ok {
		t.Fatal("the pane's files cannot create a file")
	}
	file, err := writer.OpenTransferFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		t.Fatalf("create %s: %v", remotePath, err)
	}
	if _, err := file.Write(body); err != nil {
		file.Close()
		t.Fatalf("write %s: %v", remotePath, err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close %s: %v", remotePath, err)
	}
}

func paneWorkingDirectory(t *testing.T, view *sftpView) string {
	t.Helper()
	files := openPaneFiles(t, view)
	defer files.Close()
	directory, err := files.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	return directory
}

func openPaneFiles(t *testing.T, view *sftpView) sftpclient.Remote {
	t.Helper()
	files, err := view.openFiles()
	if err != nil {
		t.Fatalf("open the pane's files: %v", err)
	}
	return files
}
