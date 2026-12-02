//go:build darwin || windows || linux

package workbench

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestSFTPPanelShowsOnlyDirectoryTree(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755}}
	remote.entries["/home"] = []os.FileInfo{workbenchFileInfo{name: "test", mode: os.ModeDir | 0o755}}
	remote.mu.Unlock()
	view := session.files
	state.toggleSFTPDirectoryTree(view)
	deadline := time.Now().Add(20 * time.Second)
	loaded := false
	for time.Now().Before(deadline) {
		state.Wake()
		if view.directoryTree[1].nodes[directoryTreePathKey(false, "/home/test/docs")] != nil {
			loaded = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !loaded {
		t.Fatal("the panel directory tree did not load the current folder's children")
	}
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	panel := &state.chrome.sftpPanel
	if !panel.tree.Valid() || panel.tree.Rect().Width <= 0 {
		t.Fatal("the enabled panel directory tree is not painted")
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.ID == contextID(hitSFTPListBackground) {
			t.Fatal("tree mode still paints a file list")
		}
	}
	if want := panel.bounds.Width - 2*sftpPad; panel.tree.Rect().Width < want {
		t.Fatalf("tree width = %v, want the full panel content width %v", panel.tree.Rect().Width, want)
	}
}

func TestSFTPPanelDirectoryTreeListsFilesAsLeaves(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755}}
	remote.entries["/home"] = []os.FileInfo{workbenchFileInfo{name: "test", mode: os.ModeDir | 0o755}}
	remote.mu.Unlock()
	view := session.files
	state.toggleSFTPDirectoryTree(view)
	deadline := time.Now().Add(20 * time.Second)
	var fileNode, folderNode *sftpTreeNode
	for time.Now().Before(deadline) {
		state.Wake()
		tree := &view.directoryTree[1]
		fileNode = tree.nodes[directoryTreePathKey(false, "/home/test/notes.txt")]
		folderNode = tree.nodes[directoryTreePathKey(false, "/home/test/docs")]
		if fileNode != nil && folderNode != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if folderNode == nil {
		t.Fatal("the panel directory tree did not load its folder nodes")
	}
	if folderNode.isFile {
		t.Fatal("a folder node is marked as a file")
	}
	if fileNode == nil {
		t.Fatal("the panel directory tree did not list the file notes.txt")
	}
	if !fileNode.isFile {
		t.Fatal("a file node is not marked as a leaf")
	}
	if fileNode.expanded || len(fileNode.children) != 0 {
		t.Fatalf("a file node must stay a leaf: expanded=%t children=%d", fileNode.expanded, len(fileNode.children))
	}
}

func TestSFTPPanelDirectoryTreeFileRightClickOpensEntryMenu(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := localFixture(t)
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, filepath.Join(root, "report.txt"))] != nil
	})
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	tree := &view.directoryTree[0]
	index := -1
	for i, row := range tree.visible {
		if sameDirectoryTreePath(true, row.node.path, filepath.Join(root, "report.txt")) {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("the report.txt file is not a visible tree row")
	}
	fileRow, ok := hitByIDSnapshot(driver.Snapshot().Hits, tree.tree.RowID(index))
	if !ok {
		t.Fatal("the report.txt tree row is not painted")
	}
	if err := driver.ClickButton(fileRow.Bounds.X+fileRow.Bounds.Width/2, fileRow.Bounds.Y+fileRow.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if !state.sftpMenu.open || !view.menuEntrySet || view.menuEntry.entry.Name != "report.txt" {
		t.Fatalf("tree file right-click did not select the file: menu=%t set=%t entry=%q",
			state.sftpMenu.open, view.menuEntrySet, view.menuEntry.entry.Name)
	}
	rows := state.sftpMenuRows(session, view)
	ids := sftpMenuRowIDs(rows)
	if !ids[hitSFTPMenuRename] || !ids[hitSFTPMenuDelete] || !ids[hitSFTPMenuSend] {
		t.Fatalf("file tree menu lacks entry actions: %+v", ids)
	}
}

func TestSFTPPanelDirectoryTreeFollowsHiddenFiles(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := t.TempDir()
	for _, name := range []string{"visible", ".config"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Windows reads hidden from the file attribute, not the dot prefix; mark
	// the entry so every platform agrees it is hidden.
	markLocalHidden(t, filepath.Join(root, ".config"))
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, filepath.Join(root, "visible"))] != nil
	})
	hidden := directoryTreePathKey(true, filepath.Join(root, ".config"))
	if view.directoryTree[0].nodes[hidden] != nil {
		t.Fatal("the directory tree shows a hidden folder while hidden files are off")
	}
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	// The hidden-files toggle is a header bar tool: click it directly.
	historyDriverClick(t, driver, hitSFTPHiddenToggle)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if !view.lfolder.showHidden {
		t.Fatal("the panel hidden-files control did not show hidden directories")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[hidden] != nil
	})
}

func TestSFTPPanelDirectoryTreeAcceptsSystemDrop(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755}}
	remote.entries["/home"] = []os.FileInfo{workbenchFileInfo{name: "test", mode: os.ModeDir | 0o755}}
	remote.mu.Unlock()
	view := session.files
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[1].nodes[directoryTreePathKey(false, "/home/test/docs")] != nil
	})
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	tree := &view.directoryTree[1]
	index := -1
	for i, row := range tree.visible {
		if sameDirectoryTreePath(false, row.node.path, "/home/test/docs") {
			index = i
			break
		}
	}
	target, ok := hitByID(&canvas, tree.tree.RowID(index))
	if !ok {
		t.Fatal("the destination directory is not painted in the panel tree")
	}
	external := filepath.Join(t.TempDir(), "tree-drop.txt")
	if err := os.WriteFile(external, []byte("tree drop"), 0o600); err != nil {
		t.Fatal(err)
	}
	point := sftpHitCenter(target)
	over := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: point.X, Y: point.Y, Target: target.ID, Paths: []string{external}})
	if !over.Handled {
		t.Fatal("the panel tree refused a system file hover")
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if !canvasHasText(&canvas, state.messages.Tools.DropUploadHint) {
		t.Fatal("the tree drop destination has no hover hint")
	}
	result := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: point.X, Y: point.Y, Target: target.ID, Paths: []string{external}})
	if !result.Handled {
		t.Fatal("the panel tree refused a system file drop")
	}
	waitTransfersDone(t, state, session, 1)
	remote.mu.Lock()
	got := string(remote.files["/home/test/docs/tree-drop.txt"])
	remote.mu.Unlock()
	if got != "tree drop" {
		t.Fatalf("the tree destination holds %q", got)
	}
}

func TestSFTPPanelDirectoryTreeEmptyAreaShowsDropHint(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755}}
	remote.entries["/home"] = []os.FileInfo{workbenchFileInfo{name: "test", mode: os.ModeDir | 0o755}}
	remote.mu.Unlock()
	view := session.files
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[1].nodes[directoryTreePathKey(false, "/home/test/docs")] != nil
	})
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	bounds := state.chrome.sftpPanel.tree.Rect()
	point := gfx.Point{X: bounds.X + bounds.Width/2, Y: bounds.Y + bounds.Height - 8}
	result := state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: point.X, Y: point.Y, Paths: []string{"dropped.txt"}})
	if !result.Handled {
		t.Fatal("the panel tree refused a system file hover over its empty area")
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if !canvasHasText(&canvas, state.messages.Tools.DropUploadHint) {
		t.Fatal("the tree's empty area has no current-directory drop hint")
	}
}

func TestSFTPPanelRemoteDirectoryTreeFollowsHiddenFiles(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755}}
	remote.entries["/home"] = []os.FileInfo{workbenchFileInfo{name: "test", mode: os.ModeDir | 0o755}}
	remote.entries["/home/test"] = append(remote.entries["/home/test"], workbenchFileInfo{name: ".config", mode: os.ModeDir | 0o755})
	remote.mu.Unlock()
	view := session.files
	view.sftpFolder.showHidden = false
	state.toggleSFTPDirectoryTree(view)
	hidden := directoryTreePathKey(false, "/home/test/.config")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[1].nodes[directoryTreePathKey(false, "/home/test/docs")] != nil
	})
	if view.directoryTree[1].nodes[hidden] != nil {
		t.Fatal("the remote tree shows a hidden folder while hidden files are off")
	}
	state.clickSFTPFilter(view, hitSFTPHiddenToggle)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[1].nodes[hidden] != nil
	})
	state.clickSFTPFilter(view, hitSFTPHiddenToggle)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[1].nodes[hidden] == nil
	})
}

func TestSFTPPanelDirectoryTreeDisclosureExpandsAndCollapses(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := t.TempDir()
	for _, directory := range []string{"alpha", "alpha/nested", "beta"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, filepath.Join(root, "beta"))] != nil
	})
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	tree := &view.directoryTree[0]
	index := -1
	for i, row := range tree.visible {
		if sameDirectoryTreePath(true, row.node.path, filepath.Join(root, "alpha")) {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("the alpha branch is not visible")
	}
	historyDriverClick(t, driver, tree.tree.DisclosureID(index))
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, filepath.Join(root, "alpha", "nested"))] != nil
	})
	branch := tree.nodes[directoryTreePathKey(true, filepath.Join(root, "alpha"))]
	if branch == nil || !branch.expanded {
		t.Fatal("the disclosure did not expand the branch")
	}
	historyDriverClick(t, driver, tree.tree.DisclosureID(index))
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if branch.expanded {
		t.Fatal("the disclosure did not collapse the branch")
	}
}

func TestSFTPPanelDirectoryTreeRightClickReusesFolderMenu(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := t.TempDir()
	for _, name := range []string{"alpha", "beta"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, filepath.Join(root, "beta"))] != nil
	})
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	tree := &view.directoryTree[0]
	index := -1
	for i, row := range tree.visible {
		if sameDirectoryTreePath(true, row.node.path, filepath.Join(root, "alpha")) {
			index = i
			break
		}
	}
	row, ok := hitByIDSnapshot(driver.Snapshot().Hits, tree.tree.RowID(index))
	if !ok {
		t.Fatal("the alpha directory is not painted in the panel tree")
	}
	if err := driver.ClickButton(row.Bounds.X+row.Bounds.Width/2, row.Bounds.Y+row.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	// The tree node is the menu's subject; the folder it names stays the row's
	// parent, as the list's folder is always the parent of its selected rows.
	if !state.sftpMenu.open || selectedSFTPCount(view) != 1 || view.lfolder.path != root {
		t.Fatalf("right-clicking the tree node did not open its folder menu: open=%t count=%d path=%q",
			state.sftpMenu.open, selectedSFTPCount(view), view.lfolder.path)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role != gfx.RoleMenuItem || hit.Label != state.messages.SFTPNewDirectory || hit.Disabled {
			continue
		}
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if view.dialog != sftpDialogCreateDirectory || view.lfolder.path != root {
			t.Fatalf("new-folder action = %v in %q", view.dialog, view.lfolder.path)
		}
		return
	}
	t.Fatal("the reused folder menu has no enabled New Folder action")
}

func TestSFTPPanelDirectoryTreeRowNavigates(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	remote.mu.Lock()
	remote.entries["/"] = []os.FileInfo{workbenchFileInfo{name: "home", mode: os.ModeDir | 0o755}}
	remote.entries["/home"] = []os.FileInfo{workbenchFileInfo{name: "test", mode: os.ModeDir | 0o755}}
	remote.mu.Unlock()
	view := session.files
	state.toggleSFTPDirectoryTree(view)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[1].nodes[directoryTreePathKey(false, "/home/test/docs")] != nil
	})
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	tree := &view.directoryTree[1]
	index := -1
	for i, row := range tree.visible {
		if sameDirectoryTreePath(false, row.node.path, "/home/test/docs") {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("the docs directory is not visible in the panel tree")
	}
	// A single click only selects, like the file list; a double click enters.
	historyDriverDoubleClick(t, driver, tree.tree.RowID(index))
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && view.path == "/home/test/docs" })
}

func TestSFTPPanelDirectoryTreeToggleUsesSharedSetting(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := localFixture(t)
	child := filepath.Join(root, "tree-child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, root)
	driver := sftpPathFocusDriver(t, state)
	hasFilterItem := func() bool {
		for _, hit := range driver.Snapshot().Hits {
			if hit.Role == gfx.RoleMenuItem && hit.Label == state.messages.Tools.FilesFilterLabel {
				return true
			}
		}
		return false
	}
	historyDriverClick(t, driver, contextID(hitSFTPHeaderMore))
	if !hasFilterItem() {
		t.Fatal("list mode has no filter item in the More menu")
	}
	treeItem := gfx.Hit{}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && hit.Label == state.messages.SFTPWindow.ShowDirectoryTree {
			treeItem = hit
			break
		}
	}
	if treeItem.ID.IsZero() {
		t.Fatal("the panel More menu has no directory-tree toggle")
	}
	if err := driver.Click(treeItem.Bounds.X+treeItem.Bounds.Width/2, treeItem.Bounds.Y+treeItem.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.sftpDirectoryTree || !view.directoryTree[0].enabled {
		t.Fatal("the panel toggle did not update the shared directory-tree setting")
	}
	deadline := time.Now().Add(20 * time.Second)
	loaded := false
	for time.Now().Before(deadline) {
		state.Wake()
		if view.directoryTree[0].nodes[directoryTreePathKey(true, child)] != nil {
			loaded = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !loaded {
		t.Fatal("the panel directory tree did not load the current folder's children")
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	historyDriverClick(t, driver, contextID(hitSFTPHeaderMore))
	// The filter now narrows the tree's own loaded rows, so the menu keeps
	// offering it in tree mode too.
	if !hasFilterItem() {
		t.Fatal("tree mode does not expose the filter in the More menu")
	}
	treeItem = gfx.Hit{}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleMenuItem && hit.Label == state.messages.SFTPWindow.ShowDirectoryTree {
			treeItem = hit
			break
		}
	}
	if treeItem.ID.IsZero() {
		t.Fatal("the panel More menu has no directory-tree item while tree mode is on")
	}
	if err := driver.Click(treeItem.Bounds.X+treeItem.Bounds.Width/2, treeItem.Bounds.Y+treeItem.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	if state.sftpDirectoryTree || view.directoryTree[0].enabled {
		t.Fatal("the panel toggle did not disable the shared directory tree")
	}
	if _, ok := findSnapshotHit(driver.Snapshot(), contextID(hitSFTPListBackground)); !ok {
		t.Fatal("disabling tree mode did not restore the file list")
	}
	historyDriverClick(t, driver, contextID(hitSFTPHeaderMore))
	if !hasFilterItem() {
		t.Fatal("list mode did not restore the filter item in the More menu")
	}
}

func TestSFTPPanelBackgroundMenuOpensNewFolder(t *testing.T) {
	for _, local := range []bool{false, true} {
		t.Run(fmt.Sprintf("local-%t", local), func(t *testing.T) {
			state, session, _, _ := openTestSFTP(t)
			view := session.files
			width := 1400
			if local {
				openLocalPane(t, state, session, t.TempDir())
				width = 800 // Exercise the narrow drawer with an empty directory.
			} else {
				view.active().selectRow(0, 0)
			}
			preview, err := headless.Open(app.Config{
				Title: "File panel background", Width: width, Height: 900, Tree: Tree(),
				Paint: state.Paint, OnPointer: state.Pointer, OnResize: state.Resize,
			}, nil, headless.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer preview.Close()
			if err := preview.Rest(); err != nil {
				t.Fatal(err)
			}
			list, ok := hitByIDSnapshot(preview.Snapshot().Hits, hitSFTPListBackground)
			if !ok {
				t.Fatal("missing file-list background")
			}
			if err := preview.RightClick(list.Bounds.X+24, list.Bounds.Y+list.Bounds.Height-12); err != nil {
				t.Fatal(err)
			}
			if err := preview.Rest(); err != nil {
				t.Fatal(err)
			}
			if !state.sftpMenu.open || selectedSFTPCount(view) != 0 {
				t.Fatal("right-click did not open the menu for the current directory")
			}
			for _, hit := range preview.Snapshot().Hits {
				if hit.Role != gfx.RoleMenuItem || hit.Label != state.messages.SFTPNewDirectory || hit.Disabled {
					continue
				}
				if err := preview.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
					t.Fatal(err)
				}
				if view.dialog != sftpDialogCreateDirectory || view.local != local {
					t.Fatalf("New Folder opened dialog %v with local=%t", view.dialog, view.local)
				}
				return
			}
			t.Fatal("missing enabled New Folder menu item")
		})
	}
}

// The docked panel shows one side at a time, so its title row carries the entry
// that opens the manager with both sides, on the directories the panel is
// already on. A computer's own files have no server to browse, so that entry is
// not offered there.
func TestSFTPPanelTitleOffersTheFileManager(t *testing.T) {
	t.Run("server", func(t *testing.T) {
		state, session, _, _ := openTestSFTP(t)
		files, worker := session.files, session.files.worker
		state.sftpOpenMode = sftpOpenTab
		preview, err := headless.Open(app.Config{
			Title: "File panel manager entry", Width: 1400, Height: 900, Tree: Tree(),
			Paint: state.Paint, OnPointer: state.Pointer, OnResize: state.Resize,
		}, nil, headless.Options{Scale: 1})
		if err != nil {
			t.Fatal(err)
		}
		defer preview.Close()
		if err := preview.Rest(); err != nil {
			t.Fatal(err)
		}
		snapshot := preview.Snapshot()
		if dir := os.Getenv("MOTTY_SFTP_SCREENSHOT_DIR"); dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := preview.Screenshot(filepath.Join(dir, "panel-file-manager-entry.png")); err != nil && !errors.Is(err, headless.ErrNoRenderer) {
				t.Fatal(err)
			}
		}
		entry, ok := findSnapshotHit(snapshot, contextID(hitSFTPDetachPanel))
		closeButton, _ := findSnapshotHit(snapshot, contextID(hitSFTPClose))
		if !ok || entry.Disabled {
			t.Fatal("the panel title has no enabled file-manager entry")
		}
		if entry.Label != state.messages.SFTPWindow.Open {
			t.Fatalf("the entry is named %q, want %q", entry.Label, state.messages.SFTPWindow.Open)
		}
		if entry.Bounds.Y != closeButton.Bounds.Y || entry.Bounds.X+entry.Bounds.Width > closeButton.Bounds.X {
			t.Fatalf("file-manager entry is not on the title row, left of Close: entry=%+v close=%+v", entry.Bounds, closeButton.Bounds)
		}
		if err := preview.Click(entry.Bounds.X+entry.Bounds.Width/2, entry.Bounds.Y+entry.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		w := state.activeSFTPWindow()
		if len(state.sftpTabs) != 1 || w == nil || state.activeSection != sectionSFTP {
			t.Fatalf("the entry did not open the manager as a tab: tabs=%d, section=%v", len(state.sftpTabs), state.activeSection)
		}
		if state.sftpWindows[session.ID] != w || w.session.ID != session.ID {
			t.Fatalf("the manager is not the panel's session: %v", w)
		}
		waitSFTPTab(t, state, w, func() bool { return !w.view.busy && len(w.view.rows) == 2 })
		if w.view.path != files.path {
			t.Fatalf("the manager opened at %q, not where the panel was (%q)", w.view.path, files.path)
		}
		if session.files != files || files.worker != worker {
			t.Fatal("opening the manager took the panel's view or its connection")
		}
	})
	t.Run("local", func(t *testing.T) {
		dir := localFixture(t)
		t.Setenv("HOME", dir)
		t.Setenv("USERPROFILE", dir)
		state, _ := openLocal(t)
		state.Wake()
		state.Click(hitSFTPOpen)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		if _, ok := hitByID(&canvas, contextID(hitSFTPDetachPanel)); ok {
			t.Fatal("this computer's files offer a manager they have no server to fill")
		}
	})
}

func TestSFTPPanelDockingThroughNativeInputAtDisplayScales(t *testing.T) {
	for _, scale := range []float64{1, 1.25, 1.5, 1.75, 2} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			state, session, remote, oldPanel, paths := dropFixture(t)
			files, worker := session.files, session.files.worker
			state.ai.open = true
			preview, err := headless.Open(app.Config{
				Title: "File panel", Width: 1600, Height: 900, Tree: Tree(), Paint: state.Paint,
				OnPointer: state.Pointer, OnKey: state.Key, OnResize: state.Resize, OnFileDrop: state.FileDrop,
			}, nil, headless.Options{Scale: scale})
			if err != nil {
				t.Fatal(err)
			}
			defer preview.Close()
			state.flipPanelSide(sidePanelFiles)
			if err := preview.Resize(1600, 900); err != nil {
				t.Fatal(err)
			}
			panel, terminal, assistant := state.contextRect, state.workspacePixelBounds(gfx.Size{Width: 1600, Height: 900}), state.ai.panel.rect
			if state.panelOnLeft(sidePanelFiles) || panel.X <= 0 || terminal.X != 0 ||
				terminal.X+terminal.Width > panel.X || panel.X+panel.Width > assistant.X || assistant.Width == 0 {
				t.Fatalf("right panel overlaps terminal/AI: terminal=%+v files=%+v AI=%+v", terminal, panel, assistant)
			}
			if session.files != files || files.worker != worker || files.path != "/home/test" {
				t.Fatal("moving changed files or the connection")
			}

			divider, ok := findSnapshotHit(preview.Snapshot(), hitContextDivider)
			if !ok {
				t.Fatal("missing right-side divider")
			}
			y := divider.Bounds.Y + divider.Bounds.Height/2
			x := panel.X + panel.Width - 400 - .5
			if err := preview.Press(divider.Bounds.X+divider.Bounds.Width/2, y); err != nil {
				t.Fatal(err)
			}
			if err := preview.Move(x, y); err != nil {
				t.Fatal(err)
			}
			if err := preview.Release(x, y); err != nil {
				t.Fatal(err)
			}
			context, _ := state.deck.Context(state.deck.ActiveWorkspace())
			if math.Abs(float64(context.Width-400)) > 1 {
				t.Fatalf("right divider reversed or resized against AI: %+v", context)
			}
			// Where the panel was is the terminal now: it may take an upload of its
			// own, but the panel's drop target must not show there.
			state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropOver, X: oldPanel.X + 10, Y: oldPanel.Y + 70, Paths: paths[:1]})
			if files.dropping {
				t.Fatal("the old left-panel location still shows the panel's drop target")
			}
			state.FileDrop(gfx.FileDropEvent{Phase: gfx.FileDropLeave})
			row := -1
			for i, candidate := range files.rows {
				if candidate.entry.Name == "docs" {
					row = i
				}
			}
			hit, ok := findSnapshotHit(preview.Snapshot(), sftpListRowID(t, files.active(), row))
			if row < 0 || !ok {
				t.Fatal("missing destination folder")
			}
			if accepted, err := preview.Drop(gfx.FileDropEvent{Phase: gfx.FileDropDrop, X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2, Paths: paths[:1]}); err != nil || !accepted {
				t.Fatal("right-side folder did not accept upload", err)
			}
			waitTransfersDone(t, state, session, 1)
			remote.mu.Lock()
			actual := string(remote.files["/home/test/docs/dropped.txt"])
			remote.mu.Unlock()
			if actual != "dropped" {
				t.Fatal("moving changed the drop target")
			}
			state.Click(hitTransfersClose)
			state.ai.open = false
			if err := preview.Resize(800, 640); err != nil {
				t.Fatal(err)
			}
			if state.contextRect.X+state.contextRect.Width/2 <= 400 || state.workspacePixelBounds(gfx.Size{Width: 800, Height: 640}) != state.baseWorkspacePixelBounds(gfx.Size{Width: 800, Height: 640}) {
				t.Fatal("right drawer reserved terminal width or appeared on the left")
			}
			state.flipPanelSide(sidePanelFiles)
			if err := preview.Resize(800, 640); err != nil {
				t.Fatal(err)
			}
			context, _ = state.deck.Context(state.deck.ActiveWorkspace())
			if state.contextRect.X+state.contextRect.Width/2 >= 400 || !state.panelOnLeft(sidePanelFiles) || session.files != files || files.worker != worker {
				t.Fatalf("moving the narrow drawer reset its contents or stayed on the right: panel=%+v context=%+v sameView=%v sameWorker=%v", state.contextRect, context, session.files == files, files.worker == worker)
			}
		})
	}
}

// waitExpandLocalTreePath walks the local panel tree down to target, loading
// each ancestor on the way, and returns the target's node.
func waitExpandLocalTreePath(t *testing.T, state *State, view *sftpView, target string) *sftpTreeNode {
	t.Helper()
	waitSFTP(t, state, sessionOf(t, state), func(view *sftpView) bool {
		return len(view.directoryTree[0].nodes) > 0
	})
	parts := []string{}
	for part := target; part != "/" && part != "."; part = filepath.Dir(part) {
		parts = append([]string{filepath.Base(part)}, parts...)
	}
	current := "/"
	for _, part := range parts {
		current = filepath.Join(current, part)
		var node *sftpTreeNode
		waitSFTP(t, state, sessionOf(t, state), func(view *sftpView) bool {
			node = view.directoryTree[0].nodes[directoryTreePathKey(true, current)]
			return node != nil
		})
		if current == target {
			return node
		}
		node.expanded = true
		view.loadDirectoryTreeNode(0, node)
	}
	t.Fatalf("the tree never reached %q", target)
	return nil
}

func sessionOf(t *testing.T, state *State) *Session {
	t.Helper()
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.files == nil {
		t.Fatal("no active SFTP session")
	}
	return session
}

func TestSFTPPanelDirectoryTreeRightClickLeavesThePanelFolderAlone(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := filepath.Join("/tmp", fmt.Sprintf("motty-tree-right-click-%d", os.Getpid()))
	nested := filepath.Join(root, "nested", "deep")
	t.Cleanup(func() { os.RemoveAll(root) })
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "leaf.txt"), []byte("leaf"), 0o644); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	// The tree roots at "/": load every ancestor of the nested row down to it.
	tree := &view.directoryTree[0]
	leafPath := filepath.Join(nested, "leaf.txt")
	node := waitExpandLocalTreePath(t, state, view, nested)
	node.expanded = true
	view.loadDirectoryTreeNode(0, node)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, leafPath)] != nil
	})
	if view.lfolder.path != root {
		t.Fatalf("the panel is not on the fixture root: lfolder=%q", view.lfolder.path)
	}
	folder := view.active()
	folderPathBefore := folder.path
	crumbsBefore := make([]string, len(view.crumbs))
	for index := range view.crumbs {
		crumbsBefore[index] = view.crumbs[index].path
	}

	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	index := -1
	for i, row := range tree.visible {
		if sameDirectoryTreePath(true, row.node.path, filepath.Join(nested, "leaf.txt")) {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatal("the nested leaf is not a visible tree row")
	}
	fileRow, ok := hitByIDSnapshot(driver.Snapshot().Hits, tree.tree.RowID(index))
	if !ok {
		t.Fatal("the nested leaf row is not painted")
	}
	if err := driver.ClickButton(fileRow.Bounds.X+fileRow.Bounds.Width/2, fileRow.Bounds.Y+fileRow.Bounds.Height/2, gfx.PointerButtonSecondary); err != nil {
		t.Fatal(err)
	}
	if !state.sftpMenu.open || !view.menuEntrySet || view.menuEntry.entry.Name != "leaf.txt" {
		t.Fatalf("right-click did not open the nested row's menu: open=%t set=%t entry=%q",
			state.sftpMenu.open, view.menuEntrySet, view.menuEntry.entry.Name)
	}
	if view.lfolder.path != folderPathBefore {
		t.Fatalf("right-clicking a nested tree row moved the panel: folder=%q want %q",
			view.lfolder.path, folderPathBefore)
	}
	if len(view.crumbs) != len(crumbsBefore) {
		t.Fatalf("the breadcrumbs changed size: %d want %d", len(view.crumbs), len(crumbsBefore))
	}
	for index := range crumbsBefore {
		if view.crumbs[index].path != crumbsBefore[index] {
			t.Fatalf("breadcrumb %d moved to %q, want %q", index, view.crumbs[index].path, crumbsBefore[index])
		}
	}
	// The menu's actions act in the row's own parent, not the panel's folder.
	properties, ok := captureSFTPProperties(view, folder, true)
	if !ok {
		t.Fatal("the nested row has no properties")
	}
	if properties.folder != nested || properties.entry.Name != "leaf.txt" {
		t.Fatalf("properties act in %q for %q, want %q/leaf.txt", properties.folder, properties.entry.Name, nested)
	}
	// A refresh still reloads the folder the panel shows, not the nested one.
	if err := state.listLocal(view, view.lfolder.path); err != nil {
		t.Logf("listLocal error: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		folder := view.active()
		names := []string{}
		for _, row := range folder.rows {
			names = append(names, row.entry.Name)
		}
		if len(names) > 0 {
			t.Logf("after refresh: local=%t active.path=%q rows=%v", view.local, folder.path, names)
			if folder.path == root {
				for _, name := range names {
					if name == "leaf.txt" {
						t.Fatal("the refresh listed the nested row's leaf in the panel folder")
					}
				}
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the refresh did not settle: local=%t active.path=%q lfolder=%q view.path=%q", view.local, view.active().path, view.lfolder.path, view.path)
}

func TestSFTPPanelDirectoryTreeKeyboardActsOnTheFocusedRow(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := filepath.Join("/tmp", fmt.Sprintf("motty-tree-key-%d", os.Getpid()))
	nested := filepath.Join(root, "nested")
	t.Cleanup(func() { os.RemoveAll(root) })
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "leaf.txt"), []byte("leaf"), 0o644); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	tree := &view.directoryTree[0]
	node := waitExpandLocalTreePath(t, state, view, nested)
	node.expanded = true
	view.loadDirectoryTreeNode(0, node)
	leafPath := filepath.Join(nested, "leaf.txt")
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, leafPath)] != nil
	})
	driver := sftpPathFocusDriver(t, state)
	if err := driver.Pump(); err != nil {
		t.Fatal(err)
	}
	rowOf := func(path string) int {
		for i, row := range tree.visible {
			if sameDirectoryTreePath(true, row.node.path, path) {
				return i
			}
		}
		return -1
	}
	// F2 renames the focused leaf, acting in the row's own parent.
	leafIndex := rowOf(leafPath)
	if leafIndex < 0 {
		t.Fatal("the nested leaf is not a visible tree row")
	}
	leafTarget := tree.tree.RowID(leafIndex)
	if result, handled := state.sftpKey(gfx.KeyEvent{Target: leafTarget, Key: gfx.KeyF2}); !handled || !result.Handled {
		t.Fatal("F2 on a focused tree row was not handled")
	}
	if view.rename == nil || view.rename.directory != nested || view.rename.original != "leaf.txt" {
		t.Fatalf("F2 opened a rename of %q in %q, want leaf.txt in %q", view.rename.original, view.rename.directory, nested)
	}
	view.rename = nil
	state.clearSFTPMenuEntry()

	// Enter on the nested folder enters it, as the row's double click does.
	nestedIndex := rowOf(nested)
	if nestedIndex < 0 {
		t.Fatal("the nested folder is not a visible tree row")
	}
	if result, handled := state.sftpKey(gfx.KeyEvent{Target: tree.tree.RowID(nestedIndex), Key: gfx.KeyEnter}); !handled || !result.Handled {
		t.Fatal("Enter on a focused tree row was not handled")
	}
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.lfolder.path == nested
	})
}

func TestSFTPPanelDirectoryTreeFiltersLoadedRows(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	root := filepath.Join("/tmp", fmt.Sprintf("motty-tree-filter-%d", os.Getpid()))
	nested := filepath.Join(root, "nested")
	other := filepath.Join(root, "other")
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, dir := range []string{nested, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(nested, "leaf.txt"), []byte("leaf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "sample.txt"), []byte("sample"), 0o644); err != nil {
		t.Fatal(err)
	}
	view := openLocalPane(t, state, session, root)
	state.toggleSFTPDirectoryTree(view)
	node := waitExpandLocalTreePath(t, state, view, nested)
	node.expanded = true
	view.loadDirectoryTreeNode(0, node)
	waitSFTP(t, state, session, func(view *sftpView) bool {
		return view.directoryTree[0].nodes[directoryTreePathKey(true, filepath.Join(nested, "leaf.txt"))] != nil
	})

	// The filter narrows the loaded rows to the matches and their ancestors:
	// leaf.txt and nested stay, the sibling folder and its file go, and the
	// unexpanded parts of the tree hide unless their own name matches.
	folder := view.active()
	folder.filterOpen = true
	folder.setFilter("leaf")
	visible := map[string]bool{}
	for _, row := range view.flattenDirectoryTree(0) {
		visible[row.node.path] = true
	}
	if !visible[filepath.Join(nested, "leaf.txt")] || !visible[nested] {
		t.Fatalf("the filter dropped the match or its parent: %v", visible)
	}
	if visible[other] || visible[filepath.Join(other, "sample.txt")] {
		t.Fatalf("the filter kept an unmatched branch: %v", visible)
	}

	// Clearing the filter shows the whole loaded tree again.
	folder.clearFilter()
	visible = map[string]bool{}
	for _, row := range view.flattenDirectoryTree(0) {
		visible[row.node.path] = true
	}
	if !visible[other] || !visible[filepath.Join(nested, "leaf.txt")] {
		t.Fatalf("clearing the filter did not restore the tree: %v", visible)
	}
}
