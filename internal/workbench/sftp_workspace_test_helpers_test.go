package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func openSFTPWorkspaceFixture(t *testing.T) (*State, *Session, *sftpWindow, *sftpPaneTab, *sftpPaneTab, *workbenchSFTPRemote, string) {
	t.Helper()
	state, source, _, remote := openTestSFTP(t)
	state.openSFTPWindow(source)
	w := state.sftpWorkspace
	if w == nil {
		t.Fatal("sftpWorkspace not created")
	}
	localTab := w.visibleTabOn(0)
	remoteTab := w.visibleTabOn(1)
	if localTab == nil || !localTab.isLocal() {
		t.Fatalf("left tab = %+v, want local tab", localTab)
	}
	if remoteTab == nil || remoteTab.isLocal() {
		t.Fatalf("right tab = %+v, want remote tab", remoteTab)
	}
	waitSFTPWorkspace(t, state, func() bool {
		return !remoteTab.view.busy && len(remoteTab.view.rows) == 2
	})

	localDir := t.TempDir()
	localFile := filepath.Join(localDir, "local.yml")
	if err := os.WriteFile(localFile, []byte("name: local\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.navigateTab(localTab, localDir)
	waitSFTPWorkspace(t, state, func() bool {
		return localTab.pendingLocal == "" && localTab.folder().path == localDir && len(localTab.folder().rows) == 1
	})
	return state, source, w, localTab, remoteTab, remote, localDir
}

func waitSFTPWorkspace(t *testing.T, state *State, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if ready() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("sftp workspace condition did not settle before timeout")
}

func rowIndexOnSide(t *testing.T, w *sftpWindow, side int, name string) int {
	t.Helper()
	folder := w.sideFolder(side)
	if folder == nil {
		t.Fatalf("no folder on side %d", side)
	}
	for index, row := range folder.rows {
		if row.entry.Name == name {
			return index
		}
	}
	t.Fatalf("row %q is missing on side %d", name, side)
	return -1
}

func workspaceTransferCompleted(view *sftpView, operation sftpclient.Operation, destination string) bool {
	if view == nil {
		return false
	}
	for _, transfer := range view.transfers {
		if transfer.Operation == operation && transfer.Destination == destination && transfer.State == sftpclient.TransferCompleted {
			return true
		}
	}
	return false
}

// Test-only convenience bridges for existing dual-pane regression tests where
// side 0 is the local tab and side 1 is the remote tab.
func (w *sftpWindow) folder(local bool) *sftpFolder    { return w.sideFolder(sideIndex(local)) }
func (w *sftpWindow) navigate(local bool, path string) { w.navigateSide(sideIndex(local), path) }
func (w *sftpWindow) refresh(local bool)               { w.refreshSide(sideIndex(local)) }
func (w *sftpWindow) canTransfer(local bool) bool      { return w.canTransferFrom(sideIndex(local)) }
func (w *sftpWindow) selectionChanged(local bool)      { w.markSideSelectionChanged(sideIndex(local)) }
func (w *sftpWindow) queueSelection(local bool)        { w.queueSelectionFromSide(sideIndex(local)) }
func (w *sftpWindow) directoryFavorite(local bool) bool {
	return w.directoryFavoriteOnSide(sideIndex(local))
}
func (w *sftpWindow) editFolderFavorite(local bool)  { w.editFolderFavoriteOnSide(sideIndex(local)) }
func (w *sftpWindow) openDirectoryPlaces(local bool) { w.openDirectoryPlacesOnSide(sideIndex(local)) }
func (w *sftpWindow) sortFolder(local bool)          { w.sortFolderOnSide(sideIndex(local)) }
func (w *sftpWindow) sortFolderToTop(local bool)     { w.sortFolderToTopOnSide(sideIndex(local)) }
func (w *sftpWindow) navigationBusy() bool {
	return w.browse.pending != nil || w.sideNavigationBusy(0) || w.sideNavigationBusy(1)
}
func (w *sftpWindow) connected() bool {
	tab := w.visibleTabOn(1)
	return tab != nil && tab.connected()
}
func (w *sftpWindow) queueEntries(fromLocal bool, entries []sftpclient.Entry, srcDir, dstDir string) {
	src := w.visibleTabOn(sideIndex(fromLocal))
	dst := w.visibleTabOn(sideIndex(!fromLocal))
	w.transferBetweenTabs(src, dst, entries, srcDir, dstDir)
}
func (w *sftpWindow) paint(canvas *gfx.Canvas, size gfx.Size) {
	if w.owner != nil {
		prev := w.owner.activeSection
		w.owner.activeSection = sectionSFTP
		w.owner.Paint(canvas, size)
		w.owner.activeSection = prev
	}
}
func (w *sftpWindow) testLocalTab() *sftpPaneTab  { return w.visibleTabOn(0) }
func (w *sftpWindow) testRemoteTab() *sftpPaneTab { return w.visibleTabOn(1) }
func (w *sftpWindow) testLocalView() *sftpView {
	if t := w.visibleTabOn(0); t != nil {
		return t.view
	}
	return nil
}
func (w *sftpWindow) testRemoteView() *sftpView {
	if t := w.visibleTabOn(1); t != nil {
		return t.view
	}
	return nil
}
func (w *sftpWindow) placeBrowser() sftpPlaceBrowser {
	if tab := w.testRemoteTab(); tab != nil {
		return w.placeBrowserForTab(tab)
	}
	return w.placeBrowserForTab(w.activeSideTab())
}
func (w *sftpWindow) openPairedBookmark(bookmark sftpBookmark) {
	w.openPairedBookmarkForTab(w.testRemoteTab(), bookmark)
}
func (w *sftpWindow) selection(local bool) sftpWindowSelection {
	return w.sideSelection(sideIndex(local))
}
func (w *sftpWindow) wake() { w.wakeEmbedded() }
func (w *sftpWindow) startBrowser() {
	if tab := w.testRemoteTab(); tab != nil {
		tab.startBrowser()
	}
}
func (w *sftpWindow) reconnectBrowser(source *Session) {
	if tab := w.testRemoteTab(); tab != nil {
		tab.reconnectBrowser(source)
	}
}
func (w *sftpWindow) enableDirectoryTree(side int, loc string) {
	w.enableDirectoryTreeForTab(w.visibleTabOn(side), loc)
}
func (w *sftpWindow) flattenDirectoryTree(side int) []sftpTreeVisibleRow {
	return w.flattenDirectoryTreeForTab(w.visibleTabOn(side))
}
func (w *sftpWindow) acceptDirectoryTreeResult(r sftpclient.Result) bool {
	return w.acceptDirectoryTreeResultForView(w.testRemoteView(), r)
}
func (w *sftpWindow) loadExpandedDirectoryTree(local bool) {
	w.loadExpandedDirectoryTreeForTab(w.visibleTabOn(sideIndex(local)))
}
func (w *sftpWindow) clearDirectoryTreeRequests() {
	for _, tab := range w.allTabs() {
		tab.clearDirectoryTreeRequests()
	}
}
func (w *sftpWindow) observeDirectoryTreeListing(local bool, dir string, entries []sftpclient.Entry) {
	w.observeDirectoryTreeListingForView(w.sideView(sideIndex(local)), dir, entries)
}
func (w *sftpWindow) invalidateDirectoryTree(local bool) {
	w.invalidateDirectoryTreeForView(w.sideView(sideIndex(local)))
}
func (w *sftpWindow) syncDirectoryTreeToPath(local bool, loc string) {
	w.syncDirectoryTreeToPathForTab(w.visibleTabOn(sideIndex(local)), loc)
}
func (w *sftpWindow) initDirectoryTreeState(side int) {
	w.initDirectoryTreeStateForTab(w.visibleTabOn(side))
}
func (w *sftpWindow) setDirectoryTreeChildren(_ *sftpDirectoryTree, local bool, node *sftpTreeNode, entries []sftpclient.Entry, truncated bool) {
	w.setDirectoryTreeChildrenForTab(w.visibleTabOn(sideIndex(local)), node, entries, truncated)
}
func (w *sftpWindow) applyLocalDirectoryTreeResult(_ *sftpDirectoryTree, node *sftpTreeNode, generation, requestID uint64, directory string, children []sftpclient.Entry, truncated bool, err error) {
	w.applyLocalDirectoryTreeResultForTab(w.testLocalTab(), node, generation, requestID, directory, children, truncated, err)
}
func (w *sftpWindow) dropTarget(x, y float32, fromLocal bool) (bool, string, int, bool) {
	target, row, valid := w.dropTargetSide(sideIndex(!fromLocal), x, y)
	return !fromLocal, target, row, valid
}
func newTestSFTPWindowStub(owner *State, session Session, view *sftpView) *sftpWindow {
	if view == nil {
		view = &sftpView{}
	}
	w := &sftpWindow{owner: owner}
	w.ui.split.Ratio = .5
	localTab := w.newLocalPaneTab(0, "")
	remoteTab := &sftpPaneTab{
		id:              w.nextPaneTabID(),
		owner:           w,
		kind:            sftpPaneRemote,
		hostID:          session.HostID,
		sourceSessionID: session.ID,
		session:         session,
		view:            view,
	}
	remoteTab.session.files = view
	view.detached = w
	view.paneTab = remoteTab
	w.panes[0] = sftpWorkspacePane{mode: sftpPaneTabs, tabs: []*sftpPaneTab{localTab}, activeTabID: localTab.id}
	w.panes[1] = sftpWorkspacePane{mode: sftpPaneTabs, tabs: []*sftpPaneTab{remoteTab}, activeTabID: remoteTab.id}
	return w
}
