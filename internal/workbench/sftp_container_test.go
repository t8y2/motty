package workbench

import (
	"context"
	"fmt"
	"io"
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
	if !view.readOnly {
		t.Fatal("a container should start in view-only mode")
	}
	index := rowIndexOnSide(t, w, 1, "etc.conf")
	view.sftpFolder.selectRow(index, 0)
	w.setActiveSide(1)
	state.openSFTPDialog(view, sftpDialogCreateFile)
	if state.modal != modalContainerReadOnly || view.dialog != sftpDialogNone {
		t.Fatal("view-only container did not ask before opening a mutating dialog")
	}
	state.Click(hitContainerWriteCancel)
	if state.modal != modalNone || view.dialog != sftpDialogNone {
		t.Fatal("cancel did not close the view-only prompt")
	}
	state.Click(sftpWindowContainerMode[1])
	if view.readOnly {
		t.Fatal("container mode button did not switch to edit mode")
	}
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
	state.Click(sftpWindowContainerMode[1])
	if view.readOnly {
		t.Fatal("container mode button did not switch to edit mode")
	}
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
	if !view.readOnly {
		t.Fatal("docked container view should start in view-only mode")
	}
	index := sftpRowIndex(t, view, "etc.conf")
	view.sftpFolder.selectRow(index, 0)
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyF2})
	if view.rename != nil || state.modal != modalContainerReadOnly {
		t.Fatalf("view-only container rename: rename=%v modal=%v", view.rename, state.modal)
	}
	state.Click(hitContainerWriteCancel)
	if state.modal != modalNone || view.rename != nil {
		t.Fatal("cancel did not close the rename prompt")
	}
	state.Click(hitSFTPContainerMode)
	if view.readOnly {
		t.Fatal("docked container mode button did not switch to edit mode")
	}
	result = state.Key(gfx.KeyEvent{Key: gfx.KeyF2})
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
	view.readOnly = false // the transfer window should inherit the panel's edit mode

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
	if tab.view.readOnly {
		t.Fatal("workspace did not inherit the docked container's edit mode")
	}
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

func TestSFTPContainerReadOnlyPromptChoices(t *testing.T) {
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
	if !view.readOnly {
		t.Fatal("container did not start view-only")
	}
	index := rowIndexOnSide(t, w, 1, "etc.conf")
	view.sftpFolder.selectRow(index, 0)
	w.setActiveSide(1)

	// Allow once: the operation runs while the mode stays view-only.
	state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: w.rowID(1, index)})
	if state.modal != modalContainerReadOnly || view.rename != nil {
		t.Fatalf("F2 in view-only mode: modal=%v rename=%v", state.modal, view.rename)
	}
	state.Click(hitContainerWriteAllow)
	if state.modal != modalNone || view.rename == nil || !view.readOnly {
		t.Fatalf("allow once: modal=%v rename=%v readOnly=%v", state.modal, view.rename, view.readOnly)
	}
	view.rename = nil
	view.readOnlyRenameAllowed = false

	// Switch to edit: mode changes and the pending dialog opens.
	state.openSFTPDialog(view, sftpDialogCreateFile)
	if state.modal != modalContainerReadOnly {
		t.Fatal("view-only dialog did not prompt")
	}
	state.Click(hitContainerWriteEdit)
	if state.modal != modalNone || view.readOnly || view.dialog != sftpDialogCreateFile {
		t.Fatalf("switch edit: modal=%v readOnly=%v dialog=%v", state.modal, view.readOnly, view.dialog)
	}
	state.closeSFTPDialog(view)

	// Cancel: nothing changes and no rename starts.
	state.Click(sftpWindowContainerMode[1])
	if !view.readOnly {
		t.Fatal("mode did not return to view-only")
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyF2, Target: w.rowID(1, index)})
	if state.modal != modalContainerReadOnly {
		t.Fatal("view-only F2 did not prompt")
	}
	state.Click(hitContainerWriteCancel)
	if state.modal != modalNone || view.rename != nil || !view.readOnly {
		t.Fatalf("cancel: modal=%v rename=%v readOnly=%v", state.modal, view.rename, view.readOnly)
	}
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
	if state.modal != modalContainerReadOnly {
		t.Fatalf("container-to-container transfer did not prompt: modal=%v", state.modal)
	}
	state.Click(hitContainerWriteAllow)
	if state.modal != modalNone {
		t.Fatalf("prompt did not close: %v", state.modal)
	}
	if len(peerTab.view.remoteCopies) == 0 && len(peerTab.view.transfers) == 0 {
		t.Fatalf("container-to-container transfer was not queued: modal=%v anyModal=%v srcReady=%v dstReady=%v srcBusy=%v dstBusy=%v srcWorker=%v dstWorker=%v srcOpen=%v dstReadOnly=%v grant=%v",
			state.modal, w.anyModalOpen(), remoteTab.ready(), peerTab.ready(), remoteTab.view.busy, peerTab.view.busy,
			remoteTab.view.worker != nil, peerTab.view.worker != nil, remoteTab.view.openFiles != nil, peerTab.view.readOnly, peerTab.view.readOnlyGrant)
	}
}

func TestSFTPContainerReadOnlyDocument(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	doc := &fileDocument{
		owner:    state,
		ready:    true,
		readOnly: true,
		original: "old",
	}
	doc.editor.Insert("new")
	if doc.canEditCode() {
		t.Fatal("view-only document allowed code edits")
	}
	doc.requestSave(false)
	if doc.confirm != "" {
		t.Fatalf("view-only document requested save: %q", doc.confirm)
	}
	doc.setReadOnly(false)
	if !doc.canEditCode() {
		t.Fatal("document stayed read-only after switching to edit mode")
	}
	doc.setReadOnly(true)
	if doc.canEditCode() {
		t.Fatal("document stayed editable after switching to view-only mode")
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
