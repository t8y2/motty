package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/remotetools"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

func configureContainerFake(t *testing.T, fake *fakeConn) {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker ps -a --format"):
			return []byte("123456789abc|web|nginx:latest|running|Up 5 minutes|||{}\n" +
				"abcdef123456|stopped|nginx:latest|exited|Exited (0) 2 hours ago|||{}\n"), nil
		}
		return nil, fmt.Errorf("unexpected command runner call: %s", command)
	}
	fake.exec = func(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
		switch {
		case strings.Contains(command, "ls -lA --"):
			if strings.Contains(command, "/srv") {
				return sshconn.ExecResult{Stdout: []byte("total 4\n-rw-r--r-- 1 root root 5 Dec 17 10:00 index.html\n")}, nil
			}
			return sshconn.ExecResult{Stdout: []byte("total 8\ndrwxr-xr-x 2 root root 4096 Dec 17 10:00 srv\n-rw-r--r-- 1 root root 2 Dec 17 10:00 etc.conf\n")}, nil
		case strings.Contains(command, "pwd"):
			return sshconn.ExecResult{Stdout: []byte("/\n")}, nil
		}
		return sshconn.ExecResult{}, fmt.Errorf("unexpected exec call: %s", command)
	}
}

func TestSFTPContainerMenuSwitchesPaneLocation(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	configureContainerFake(t, fake)
	hostView := remoteTab.hostView
	if hostView == nil || hostView.sftpFolder.path != "/home/test" {
		t.Fatalf("host view = %#v", hostView)
	}

	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if len(w.containerMenu.containers) != 2 {
		t.Fatalf("containers = %+v", w.containerMenu.containers)
	}
	if w.containerMenu.containers[0].Name != "web" || !w.containerMenu.containers[0].Running() {
		t.Fatalf("first container = %+v", w.containerMenu.containers[0])
	}
	if w.containerMenu.containers[1].Name != "stopped" || w.containerMenu.containers[1].Running() {
		t.Fatalf("second container = %+v", w.containerMenu.containers[1])
	}

	// A stopped container row is refused.
	if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(1)) {
		t.Fatal("stopped row click was not handled by the container menu")
	}
	if remoteTab.container != nil {
		t.Fatal("a stopped container was selected")
	}

	// Choosing the running container switches the tab in place to the container's
	// filesystem.
	if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(0)) {
		t.Fatal("running row click was not handled by the container menu")
	}
	if remoteTab.container == nil || remoteTab.container.name != "web" {
		t.Fatalf("tab container = %#v", remoteTab.container)
	}
	if remoteTab.view == hostView || !remoteTab.view.container {
		t.Fatal("container was not shown in place of the host view")
	}
	if remoteTab.hostView != hostView || hostView.sftpFolder.path != "/home/test" {
		t.Fatal("host view was not kept while the container is shown")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return !remoteTab.view.busy && len(remoteTab.view.rows) == 2 && remoteTab.view.sftpFolder.path == "/"
	})
	if !strings.Contains(remoteTab.title(), "web") {
		t.Fatalf("container tab title = %q", remoteTab.title())
	}
	for _, row := range remoteTab.view.rows {
		if !row.entry.HasOwner || row.entry.Owner != "root" || row.entry.Group != "root" {
			t.Fatalf("container entry %q ownership = %q:%q (has=%v)", row.entry.Name, row.entry.Owner, row.entry.Group, row.entry.HasOwner)
		}
	}
	if got := remoteTab.view.rows[0].entry.Name; got != "srv" && got != "etc.conf" {
		t.Fatalf("container rows = %+v", remoteTab.view.rows)
	}
	// Container paths are not host paths: neither side may run a host-side
	// direct copy for a container view, even though both share the connection.
	if _, _, ok := state.directCopier(remoteTab.view); ok {
		t.Fatal("container view offered direct copy")
	}
	if _, _, _, ok := state.directTarget(remoteTab.view); ok {
		t.Fatal("container view offered a direct target")
	}
	if sameRemoteCopyServer(state, copySourceFromView(remoteTab.view), hostView) {
		t.Fatal("container source treated as a host source for direct copy")
	}
	if sameRemoteCopyServer(state, copySourceFromView(hostView), remoteTab.view) {
		t.Fatal("container destination treated as a host destination for direct copy")
	}

	// An open state that would be lost refuses to switch locations.
	remoteTab.view.bookmarksOpen = true
	if w.switchTabContainer(remoteTab, 1, nil) {
		t.Fatal("switched away from a view with an open bookmark editor")
	}
	if remoteTab.container == nil {
		t.Fatal("refused switch left the container location")
	}
	remoteTab.view.bookmarksOpen = false

	// Choosing the host row returns the same tab to the host filesystem.
	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if !w.clickContainerMenuPopup(hitSFTPContainerHost) {
		t.Fatal("host row click was not handled by the container menu")
	}
	if remoteTab.container != nil || remoteTab.view != hostView {
		t.Fatalf("tab did not return to the host: container=%#v view=%p host=%p", remoteTab.container, remoteTab.view, hostView)
	}
	waitSFTPWorkspace(t, state, func() bool {
		return !remoteTab.view.busy && len(remoteTab.view.rows) == 2 && remoteTab.view.sftpFolder.path == "/home/test"
	})

	// Windows hosts have no POSIX container file command.
	remoteTab.session.host.System = sshconn.SystemWindows
	source.host.System = sshconn.SystemWindows
	if w.containerFilesSupported(remoteTab) {
		t.Fatal("Windows host offered container files")
	}
}

func TestSFTPContainerDirectoryTreeRestoresAfterLocationSwitch(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	configureContainerFake(t, fake)
	w.toggleDirectoryTree(1)

	openMenuAndPick := func(row int) {
		t.Helper()
		state.Click(sftpPaneContainer[1])
		waitSFTPWorkspace(t, state, func() bool {
			return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
		})
		if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(row)) {
			t.Fatal("container row click was not handled")
		}
	}
	checkContainerTree := func() {
		t.Helper()
		waitSFTPWorkspace(t, state, func() bool {
			tree := &remoteTab.directoryTree
			return tree.enabled && len(tree.roots) > 0 && tree.roots[0].loaded
		})
		tree := &remoteTab.directoryTree
		if !tree.enabled || len(tree.roots) == 0 {
			t.Fatalf("container directory tree root missing: enabled=%v roots=%d", tree.enabled, len(tree.roots))
		}
		root := tree.roots[0]
		if root.path != "/" || !root.loaded {
			t.Fatalf("container tree root = %+v, want loaded /", root)
		}
		found := false
		for _, child := range root.children {
			if child.name == "srv" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("container tree root children = %+v, want srv", root.children)
		}
	}

	openMenuAndPick(0)
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container != nil && !remoteTab.view.busy && remoteTab.view.sftpFolder.path == "/"
	})
	checkContainerTree()

	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if !w.clickContainerMenuPopup(hitSFTPContainerHost) {
		t.Fatal("host row click was not handled")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container == nil && !remoteTab.view.busy && remoteTab.view.sftpFolder.path == "/home/test"
	})

	// Re-entering the cached container view lists "/" again with the same path;
	// the reset tree must still be rebuilt from that listing.
	openMenuAndPick(0)
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container != nil && !remoteTab.view.busy && remoteTab.view.sftpFolder.path == "/"
	})
	checkContainerTree()
}

func TestSFTPContainerMenuFilterAndDetails(t *testing.T) {
	state, _, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
	w.containerMenu.containers = []remotetools.Container{
		{ID: "111111111111", Name: "web-frontend", Image: "nginx:latest", State: "running", Status: "Up 1 hour", Ports: "0.0.0.0:80->80/tcp", Networks: "bridge", ComposeProject: "shop", ComposeService: "frontend"},
		{ID: "222222222222", Name: "db", Image: "postgres:16", State: "exited", Status: "Exited (0) 1 hour ago"},
		{ID: "333333333333", Name: "worker", Image: "nginx:alpine", State: "running", Status: "Up 2 hours"},
	}
	checkFiltered := func(query string, want ...int) {
		t.Helper()
		got := containerMenuFiltered(&w.containerMenu, query)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("filter %q = %v, want %v", query, got, want)
		}
	}
	checkFiltered("", 0, 1, 2)
	checkFiltered("  WEB  ", 0)
	checkFiltered("NGINX", 0, 2)
	checkFiltered("postgres", 1)
	checkFiltered("missing")

	hint := state.containerMenuDetailHint(w.containerMenu.containers[0])
	for _, want := range []string{"web-frontend", "nginx:latest", "0.0.0.0:80->80/tcp", "bridge", "shop / frontend"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("details hint missing %q:\n%s", want, hint)
		}
	}
	viewport := gfx.Rect{X: 0, Y: 0, Width: 1000, Height: 800}
	if !containerDetailShowsRight(viewport, gfx.Rect{X: 100, Y: 80, Width: 250, Height: 400}, 220) {
		t.Fatal("detail card should open on the right when space is available")
	}
	if containerDetailShowsRight(viewport, gfx.Rect{X: 740, Y: 80, Width: 250, Height: 400}, 220) {
		t.Fatal("detail card should flip left near the screen edge")
	}
}

func TestSFTPContainerF2StartsRename(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	configureContainerFake(t, fake)
	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(0)) {
		t.Fatal("container row click was not handled")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container != nil && !remoteTab.view.busy && len(remoteTab.view.rows) > 0
	})
	view := remoteTab.view
	index := rowIndexOnSide(t, w, 1, "etc.conf")
	view.sftpFolder.selectRow(index, 0)
	w.setActiveSide(1)
	state.openSFTPDialog(view, sftpDialogCreateFile)
	if state.modal != modalNone || view.dialog != sftpDialogCreateFile {
		t.Fatalf("container dialog: modal=%v dialog=%v", state.modal, view.dialog)
	}
	state.closeSFTPDialog(view)
	for _, target := range []gfx.ID{sftpWindowList[1], w.rowID(1, index), sftpPaneContainer[1]} {
		view.rename = nil
		result := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: target})
		if !result.Handled || view.rename == nil {
			t.Fatalf("F2 on %v did not start rename: result=%+v rename=%v", target, result, view.rename)
		}
		if got := view.rename.editor.String(); got != "etc.conf" {
			t.Fatalf("rename initial name = %q", got)
		}
	}
}

func TestSFTPContainerFirstEntryF2WithoutActiveSide(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	configureContainerFake(t, fake)
	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(0)) {
		t.Fatal("container row click was not handled")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container != nil && !remoteTab.view.busy && len(remoteTab.view.rows) > 0
	})
	view := remoteTab.view
	index := rowIndexOnSide(t, w, 1, "etc.conf")
	view.sftpFolder.selectRow(index, 0)
	// 保持初始的 activeSide（不是远端侧），并让焦点停在工具栏或页面根上，
	// 模拟第一次从容器菜单进入后焦点没有落在远端列表的场景。
	w.setActiveSide(0)
	for _, target := range []gfx.ID{sftpPaneContainer[1], {}} {
		view.rename = nil
		result := state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: target})
		if !result.Handled || view.rename == nil {
			t.Fatalf("F2 on %v did not start rename: result=%+v rename=%v", target, result, view.rename)
		}
		if got := view.rename.editor.String(); got != "etc.conf" {
			t.Fatalf("rename initial name = %q", got)
		}
	}
}

func TestSFTPDockedPanelContainerSwitchAndF2(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	configureContainerFake(t, fake)
	host := session.files
	waitMenu := func() {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			state.Wake()
			if state.panelContainerMenu.loaded && !state.panelContainerMenu.loading {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("docked container menu did not load")
	}

	state.Click(hitSFTPContainerMenu)
	waitMenu()
	if !state.panelContainerMenu.open || len(state.panelContainerMenu.containers) != 2 {
		t.Fatalf("docked container menu = %+v", state.panelContainerMenu)
	}
	state.Click(sftpWindowContainerRows.At(1))
	if session.files != host || session.filesContainer != nil {
		t.Fatal("a stopped container switched the docked panel")
	}
	state.Click(sftpWindowContainerRows.At(0))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && len(view.rows) == 2 && view.sftpFolder.path == "/"
	})
	view := session.files
	if view == host || session.filesHost != host || session.filesContainer == nil || session.filesContainer.name != "web" {
		t.Fatalf("docked container did not replace host view: view=%p host=%p location=%+v", view, session.filesHost, session.filesContainer)
	}
	if host.sftpFolder.path != "/home/test" {
		t.Fatalf("host view path = %q", host.sftpFolder.path)
	}
	for _, row := range view.rows {
		if !row.entry.HasOwner || row.entry.Owner != "root" || row.entry.Group != "root" {
			t.Fatalf("container entry %q ownership = %q:%q", row.entry.Name, row.entry.Owner, row.entry.Group)
		}
	}
	index := sftpRowIndex(t, view, "etc.conf")
	view.sftpFolder.selectRow(index, 0)
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyF2})
	if !result.Handled || view.rename == nil || view.rename.editor.String() != "etc.conf" {
		t.Fatalf("docked panel F2 in container did not start rename: result=%+v rename=%v", result, view.rename)
	}
	view.rename = nil

	state.Click(hitSFTPContainerMenu)
	waitMenu()
	state.Click(hitSFTPContainerHost)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view == host && !view.container && !view.busy && len(view.rows) == 2 && view.sftpFolder.path == "/home/test"
	})

	// 切换到容器再来回切换，缓存的容器视图仍保留并重新列出。
	state.Click(hitSFTPContainerMenu)
	waitMenu()
	state.Click(sftpWindowContainerRows.At(0))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && view.sftpFolder.path == "/"
	})

	state.closeSFTP(session)
	if session.files != nil || session.filesHost != nil || session.filesContainer != nil || session.filesContainers != nil {
		t.Fatal("closing the docked panel kept session file views")
	}
	if state.panelContainerMenu.open {
		t.Fatal("closing the docked panel kept the container menu open")
	}
}

func TestSFTPDockedContainerOpensWorkspaceAtCurrentDirectory(t *testing.T) {
	state, session, fake, _ := openTestSFTP(t)
	configureContainerFake(t, fake)
	waitMenu := func() {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			state.Wake()
			if state.panelContainerMenu.loaded && !state.panelContainerMenu.loading {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("docked container menu did not load")
	}
	state.Click(hitSFTPContainerMenu)
	waitMenu()
	state.Click(sftpWindowContainerRows.At(0))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && len(view.rows) == 2 && view.sftpFolder.path == "/"
	})
	view := session.files
	state.navigateSFTPDirectory(view, "/srv")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && len(view.rows) == 1 && view.sftpFolder.path == "/srv"
	})
	state.Click(hitSFTPDetachPanel)
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("file transfer did not open the workspace")
	}
	var tab *sftpPaneTab
	for _, candidate := range w.allTabs() {
		if candidate != nil && !candidate.isLocal() {
			tab = candidate
			break
		}
	}
	if tab == nil {
		t.Fatal("workspace has no remote tab")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return tab.container != nil && tab.container.id == "123456789abc" && tab.view != nil && tab.view.container && !tab.view.busy && tab.view.sftpFolder.path == "/srv" && len(tab.view.rows) == 1
	})
	if got := tab.view.rows[0].entry.Name; got != "index.html" {
		t.Fatalf("workspace container row = %q, want index.html", got)
	}

	// Returning the docked panel to the container root and opening the manager
	// again reuses the existing workspace tab at the new directory.
	state.navigateSFTPDirectory(view, "/")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.container && !view.busy && view.sftpFolder.path == "/" && len(view.rows) == 2
	})
	state.openSFTPWindow(session)
	waitSFTPWorkspace(t, state, func() bool {
		return tab.container != nil && tab.view != nil && tab.view.container && !tab.view.busy && tab.view.sftpFolder.path == "/" && len(tab.view.rows) == 2
	})
}

func TestSFTPContainerToContainerTransfer(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	configureContainerFake(t, fake)
	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(0)) {
		t.Fatal("container row click was not handled")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container != nil && !remoteTab.view.busy && len(remoteTab.view.rows) == 2
	})
	peerTab := w.openRemoteTabFromSession(0, source, false)
	if peerTab == nil {
		t.Fatal("failed to open second remote tab")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return peerTab.ready() && !peerTab.view.busy && len(peerTab.view.rows) > 0
	})
	if !w.switchTabContainer(peerTab, 0, &sftpContainerTarget{id: "abcdef123456", name: "db", engine: sftpContainerEngine{program: "docker"}}) {
		t.Fatal("failed to switch second tab to container")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return peerTab.container != nil && peerTab.view != nil && peerTab.view.container && !peerTab.view.busy && len(peerTab.view.rows) == 2
	})
	entries := []sftpclient.Entry{{Name: "etc.conf", Size: 2}}
	w.transferBetweenTabs(remoteTab, peerTab, entries, "/", "/")
	if len(peerTab.view.remoteCopies) == 0 && len(peerTab.view.transfers) == 0 {
		t.Fatalf("container-to-container transfer was not queued: modal=%v anyModal=%v srcReady=%v dstReady=%v srcBusy=%v dstBusy=%v srcWorker=%v dstWorker=%v srcOpen=%v",
			state.modal, w.anyModalOpen(), remoteTab.ready(), peerTab.ready(), remoteTab.view.busy, peerTab.view.busy,
			remoteTab.view.worker != nil, peerTab.view.worker != nil, remoteTab.view.openFiles != nil)
	}
}

// The transfer center marks a transfer that works on a container's files, so a
// row is never taken for work on the host's own filesystem.
func TestTransferRowsMarkContainerOperations(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	containerView := &sftpView{container: true, transferServer: "web", transferAddress: "ops@host:22"}
	containerView.transfers = []sftpclient.TransferSnapshot{{
		ID: 1, Operation: sftpclient.OperationUpload, State: sftpclient.TransferRunning,
		Source: "/tmp/index.html", Destination: "/srv/index.html",
	}}
	state.syncTransfers(containerView)
	if len(state.transfers.entries) != 1 {
		t.Fatalf("container transfer entries = %d", len(state.transfers.entries))
	}
	if entry := state.transfers.entries[0]; !entry.container || entry.containerName != "web" {
		t.Fatalf("container transfer row = container:%v name:%q", entry.container, entry.containerName)
	}

	// A copy read from a container into the host's files is a container
	// operation too, though its own view is the host's.
	hostView := &sftpView{transferServer: "host", transferAddress: "ops@host:22"}
	hostView.remoteCopies = map[uint64]remoteCopyOrigin{7: {server: "web", address: "ops@host:22", source: containerView}}
	hostView.transfers = []sftpclient.TransferSnapshot{{
		ID: 7, Operation: sftpclient.OperationRemoteCopy, State: sftpclient.TransferRunning,
		Source: "/srv/index.html", Destination: "/home/ops/index.html",
	}}
	state.syncTransfers(hostView)
	if len(state.transfers.entries) != 2 {
		t.Fatalf("transfer entries = %d", len(state.transfers.entries))
	}
	if entry := state.transfers.entries[1]; !entry.container || entry.containerName != "web" {
		t.Fatalf("container copy row = container:%v name:%q", entry.container, entry.containerName)
	}

	hostOnly := &sftpView{transferServer: "host", transferAddress: "ops@host:22"}
	hostOnly.transfers = []sftpclient.TransferSnapshot{{
		ID: 9, Operation: sftpclient.OperationUpload, State: sftpclient.TransferRunning,
		Source: "/tmp/a.conf", Destination: "/home/ops/a.conf",
	}}
	state.syncTransfers(hostOnly)
	if entry := state.transfers.entries[len(state.transfers.entries)-1]; entry.container {
		t.Fatal("a host transfer was marked as a container operation")
	}
}

// One view may not hold more container channels than the host's session limit
// allows, one channel stays free for short commands, and a stream waits for a
// channel instead of failing early.
func TestSFTPContainerRunnerBoundsChannels(t *testing.T) {
	runner := newSFTPContainerRunner(nil, sftpContainerEngine{program: "docker"}, "123456789abc", nil)
	held := make([]func(), 0, maxContainerStreams)
	for range maxContainerStreams {
		release, err := runner.acquireStream(context.Background())
		if err != nil {
			t.Fatalf("stream within the limit: %v", err)
		}
		held = append(held, release)
	}
	command, err := runner.acquireChannel(context.Background())
	if err != nil {
		t.Fatalf("command beside the open streams: %v", err)
	}
	command()
	limited, cancelLimited := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelLimited()
	if _, err := runner.acquireStream(limited); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stream past the limit = %v, want the context deadline", err)
	}
	held[0]()
	after, cancelAfter := context.WithTimeout(context.Background(), time.Second)
	defer cancelAfter()
	released, err := runner.acquireStream(after)
	if err != nil {
		t.Fatalf("stream after release: %v", err)
	}
	released()
	for _, release := range held[1:] {
		release()
	}
}

// A view opens at most the backend's own budget of files, and keeps room for the
// stream a resumed copy reads from and the one it checks a prefix through, plus
// two commands beside the streams.
func TestContainerStreamsLeaveRoomForASecondStream(t *testing.T) {
	if maxContainerStreams != sftpclient.ContainerStreams+2 {
		t.Fatalf("streams = %d, backend budget = %d", maxContainerStreams, sftpclient.ContainerStreams)
	}
	if maxContainerChannels != maxContainerStreams+2 {
		t.Fatalf("channels = %d, streams = %d", maxContainerChannels, maxContainerStreams)
	}
	if budget := newContainerChannelBudget(); cap(budget.writes) != maxContainerWrites {
		t.Fatalf("write places = %d, writes = %d", cap(budget.writes), maxContainerWrites)
	}
}

// Two container views on one host connection take their channels from one
// budget, so together they cannot ask OpenSSH for more sessions than it serves.
func TestContainerViewsShareOneChannelBudget(t *testing.T) {
	budget := newContainerChannelBudget()
	first := newSFTPContainerRunner(nil, sftpContainerEngine{program: "docker"}, "111111111111", budget)
	second := newSFTPContainerRunner(nil, sftpContainerEngine{program: "docker"}, "222222222222", budget)
	held := make([]func(), 0, maxContainerStreams)
	for range maxContainerStreams {
		release, err := first.acquireStream(context.Background())
		if err != nil {
			t.Fatalf("first view stream %d: %v", len(held), err)
		}
		held = append(held, release)
	}
	limited, cancelLimited := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelLimited()
	if _, err := second.acquireStream(limited); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second view stream past the shared limit = %v, want the context deadline", err)
	}
	for _, release := range held {
		release()
	}
	after, cancelAfter := context.WithTimeout(context.Background(), time.Second)
	defer cancelAfter()
	released, err := second.acquireStream(after)
	if err != nil {
		t.Fatalf("second view stream after release: %v", err)
	}
	released()
}

// The places for files written through a container are shared too: a second view
// cannot keep more writes open than the transport allows while the first holds
// them.
func TestContainerViewsShareOpenPlaces(t *testing.T) {
	budget := newContainerChannelBudget()
	first := newSFTPContainerRunner(nil, sftpContainerEngine{program: "docker"}, "111111111111", budget)
	second := newSFTPContainerRunner(nil, sftpContainerEngine{program: "docker"}, "222222222222", budget)
	held := make([]func(), 0, maxContainerWrites)
	for range maxContainerWrites {
		release, err := first.AcquireWrite(context.Background())
		if err != nil {
			t.Fatalf("write place %d: %v", len(held), err)
		}
		held = append(held, release)
	}
	limited, cancelLimited := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelLimited()
	if _, err := second.AcquireWrite(limited); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("write place past the shared limit = %v, want the context deadline", err)
	}
	for _, release := range held {
		release()
	}
	after, cancelAfter := context.WithTimeout(context.Background(), time.Second)
	defer cancelAfter()
	released, err := second.AcquireWrite(after)
	if err != nil {
		t.Fatalf("write place after release: %v", err)
	}
	released()
}

// transportConn is a test Connection that reports the transport behind it, as a
// split or copied tab's Connection does.
type transportConn struct {
	*fakeConn
	transport any
}

func (conn *transportConn) ContainerTransport() any { return conn.transport }

// testTransport stands in for a shared SSH transport whose lifetime the test
// controls.
type testTransport struct{ ended bool }

func (transport *testTransport) Ended() bool { return transport.ended }

// A budget belongs to the transport behind a tab, not to the tab's own
// Connection: a split tab borrows another tab's client, and its container views
// must share that transport's channels.
func TestContainerBudgetFollowsTheTransportNotTheTab(t *testing.T) {
	state := &State{}
	shared := &testTransport{}
	first := &transportConn{fakeConn: &fakeConn{}, transport: shared}
	second := &transportConn{fakeConn: &fakeConn{}, transport: shared}
	if state.containerBudget(first) != state.containerBudget(second) {
		t.Fatal("two tabs on one transport were given different container budgets")
	}
	other := &transportConn{fakeConn: &fakeConn{}, transport: &testTransport{}}
	if state.containerBudget(first) == state.containerBudget(other) {
		t.Fatal("tabs on separate transports were given one container budget")
	}
	// A transport that ended gives up its budget: the map follows the live
	// transports instead of every one a tab opened.
	shared.ended = true
	if state.containerBudget(first) == state.containerBudget(second) {
		t.Fatal("an ended transport kept its container budget")
	}
}

// A drop of several files into a container queues every file at once.
func TestSFTPContainerDropKeepsEveryFile(t *testing.T) {
	state, source, w, _, remoteTab, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	configureContainerFake(t, fake)
	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if !w.clickContainerMenuPopup(sftpWindowContainerRows.At(0)) {
		t.Fatal("container row click was not handled")
	}
	waitSFTPWorkspace(t, state, func() bool {
		return remoteTab.container != nil && !remoteTab.view.busy && len(remoteTab.view.rows) == 2
	})
	view := remoteTab.view
	dir := t.TempDir()
	paths := make([]string, 0, 2)
	for _, name := range []string{"first.conf", "second.conf"} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, file)
	}
	state.applyFileDropToPanel(view, gfx.FileDropEvent{Phase: gfx.FileDropDrop, Paths: paths})
	if len(view.uploadBatches) != len(paths) {
		t.Fatalf("queued uploads = %d, want %d", len(view.uploadBatches), len(paths))
	}
}

func TestSFTPContainerRunnerStreamsThroughPipeCommand(t *testing.T) {
	fake := &fakeConn{}
	var piped string
	fake.pipeCommand = func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) error {
		piped = command
		switch {
		case strings.Contains(command, "cat --"):
			_, err := stdout.Write([]byte("hello"))
			return err
		case strings.Contains(command, "cat >"):
			data, err := io.ReadAll(stdin)
			if err != nil {
				return err
			}
			if string(data) != "payload" {
				return fmt.Errorf("stdin = %q", data)
			}
			return nil
		}
		return fmt.Errorf("unexpected pipe command: %s", command)
	}
	runner := &sftpContainerRunner{
		conn:   fake,
		engine: sftpContainerEngine{program: "docker"},
		id:     "123456789abc",
	}
	reader, err := runner.OpenRead(context.Background(), "exec cat -- '/data/file'")
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	contents, err := io.ReadAll(reader)
	if err != nil || string(contents) != "hello" {
		t.Fatalf("read = %q, %v", contents, err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("Close read: %v", err)
	}
	if !strings.Contains(piped, "docker exec 123456789abc /bin/sh -c") {
		t.Fatalf("read command = %q", piped)
	}

	writer, err := runner.OpenWrite(context.Background(), "exec cat > '/data/new'")
	if err != nil {
		t.Fatalf("OpenWrite: %v", err)
	}
	if _, err := writer.Write([]byte("payload")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close write: %v", err)
	}
	if !strings.Contains(piped, "docker exec -i 123456789abc /bin/sh -c") {
		t.Fatalf("write command = %q", piped)
	}
}

func TestSFTPContainerRunnerRunReportsStderr(t *testing.T) {
	fake := &fakeConn{}
	fake.exec = func(ctx context.Context, command string, limit int) (sshconn.ExecResult, error) {
		return sshconn.ExecResult{ExitCode: 1, Stderr: []byte("ls: cannot access '/x': No such file or directory")}, nil
	}
	runner := &sftpContainerRunner{conn: fake, engine: sftpContainerEngine{program: "docker"}, id: "123456789abc"}
	_, err := runner.Run(context.Background(), "ls -lA -- '/x'")
	if err == nil || !strings.Contains(err.Error(), "No such file or directory") {
		t.Fatalf("Run error = %v", err)
	}
	if len(fake.commandCalls) != 1 || !strings.Contains(fake.commandCalls[0], "docker exec 123456789abc") {
		t.Fatalf("commands = %q", fake.commandCalls)
	}
}

func TestTerminalInContainerMatchesTheRecordedContainer(t *testing.T) {
	cases := []struct {
		name     string
		session  Session
		id       string
		query    string
		expected bool
	}{
		{"same container", Session{containerCommand: "docker exec -it web2 /bin/sh", containerName: "web2"}, "123456789abc", "web2", true},
		{"prefix name is another container", Session{containerCommand: "docker exec -it web2 /bin/sh", containerName: "web2"}, "123456789abc", "web", false},
		{"shell path is not the container name", Session{containerCommand: "docker exec -it web2 /bin/sh", containerName: "web2"}, "123456789abc", "sh", false},
		{"full id argument", Session{containerCommand: "docker exec -it 123456789abcdef /bin/sh"}, "123456789abcdef", "", true},
		{"short id argument", Session{containerCommand: "docker exec -it 123456789abc /bin/sh"}, "123456789abcdef000", "", true},
		{"id substring is not a match", Session{containerCommand: "docker exec -it 123456789abcdef /bin/sh"}, "123456789abc", "", false},
		{"another id", Session{containerCommand: "docker exec -it 123456789abc /bin/sh"}, "abcdef1234567890", "", false},
		{"host files command", Session{containerCommand: "docker exec -it web /bin/sh", containerName: "web", commandSeesHostFiles: true}, "123456789abc", "web", false},
	}
	for _, tc := range cases {
		session := tc.session
		if got := terminalInContainer(&session, tc.id, tc.query); got != tc.expected {
			t.Errorf("%s: terminalInContainer(id=%q, name=%q) = %v, want %v", tc.name, tc.id, tc.query, got, tc.expected)
		}
	}
}

func TestSFTPContainerMenuUsesSelectedDockerContext(t *testing.T) {
	state, source, w, _, _, _, _ := openSFTPWorkspaceFixture(t)
	fake, ok := source.conn.(*fakeConn)
	if !ok {
		t.Fatalf("session connection = %T", source.conn)
	}
	state.remote.dockerContext = "prod"
	fake.mu.Lock()
	fake.runCommand = func(ctx context.Context, command string, limit int) ([]byte, error) {
		switch {
		case strings.Contains(command, "motty-container-runtime"):
			return []byte("docker\n"), nil
		case strings.Contains(command, "docker --context prod ps -a --format"):
			return []byte("123456789abc|web|nginx:latest|running|Up 5 minutes|||{}\n"), nil
		}
		return nil, fmt.Errorf("unexpected command runner call: %s", command)
	}
	fake.mu.Unlock()
	state.Click(sftpPaneContainer[1])
	waitSFTPWorkspace(t, state, func() bool {
		return w.containerMenu.open && w.containerMenu.loaded && !w.containerMenu.loading
	})
	if w.containerMenu.failed {
		t.Fatalf("container menu failed: %s", w.containerMenu.errorText)
	}
	if w.containerMenu.engine.dockerContext != "prod" {
		t.Fatalf("engine dockerContext = %q, want prod", w.containerMenu.engine.dockerContext)
	}
	if len(w.containerMenu.containers) != 1 || w.containerMenu.containers[0].Name != "web" {
		t.Fatalf("containers = %+v", w.containerMenu.containers)
	}
}
