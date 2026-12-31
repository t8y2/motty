package workbench

import (
	"errors"
	"fmt"
	"motty/internal/charset"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vivaui/viva/components"
	"motty/internal/sftpclient"
)

type sftpBrowseSync struct {
	enabled                        bool
	tabIDs                         [2]uint64
	roots                          [2]string
	climbed                        [2]string
	pending                        *sftpBrowseRequest
	creating                       *sftpBrowseRequest
	descriptionRoots               [2]string
	descriptionFormat, description string
}

type sftpBrowseRequest struct {
	tabs               [2]*sftpPaneTab
	paths              [2]string
	climbed            [2]string
	side               int
	second             bool
	rebase             bool
	updateClimbed      bool
	enable             bool
	confirm, attempted bool
}

func (w *sftpWindow) canEnableBrowseSync() bool {
	l, r := w.visibleTabOn(0), w.visibleTabOn(1)
	if l == nil || r == nil || !l.ready() || !r.ready() || w.browse.pending != nil {
		return false
	}
	if l.container != nil || r.container != nil {
		return false
	}
	if w.sideBusy(0) || w.sideBusy(1) {
		return false
	}
	lf, rf := l.folder(), r.folder()
	return lf != nil && rf != nil && lf.path != "" && rf.path != ""
}

func (w *sftpWindow) toggleBrowseSync() {
	if w.browse.enabled {
		w.stopBrowseCounterpart()
		w.browse.enabled = false
		w.browse.climbed = [2]string{}
		w.browse.pending = nil
		return
	}
	if !w.canEnableBrowseSync() {
		return
	}
	l, r := w.visibleTabOn(0), w.visibleTabOn(1)
	lPath, rPath := cleanPanePath(l.isLocal(), l.folder().path), cleanPanePath(r.isLocal(), r.folder().path)
	sameTabs := w.browse.tabIDs == [2]uint64{l.id, r.id}
	if !sameTabs || w.browse.roots[0] == "" || w.browse.roots[1] == "" {
		w.browse.tabIDs = [2]uint64{l.id, r.id}
		w.browse.roots = [2]string{lPath, rPath}
	} else if counterpart, ok := browseCounterpartTabs(l, r, 0, w.browse.roots, lPath); !ok || cleanPanePath(r.isLocal(), counterpart) != rPath {
		w.browse.roots = [2]string{lPath, rPath}
	}
	w.browse.climbed = [2]string{}
	w.browse.enabled = true
}

func cleanPanePath(local bool, p string) string {
	if local {
		return filepath.Clean(p)
	}
	return path.Clean(p)
}

func isAbsPanePath(local bool, p string) bool {
	if local {
		return filepath.IsAbs(p)
	}
	return path.IsAbs(p)
}

func parentPanePath(local bool, p string) string {
	if local {
		return filepath.Dir(p)
	}
	return path.Dir(p)
}

func samePanePath(local bool, a, b string) bool {
	if local && runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// ancestorSteps reports how many parent steps climb from start to target.
// It returns (0, false) when target equals start or is not a strict ancestor.
func ancestorSteps(local bool, start, target string) (int, bool) {
	if start == "" || target == "" {
		return 0, false
	}
	cur, want := cleanPanePath(local, start), cleanPanePath(local, target)
	if !isAbsPanePath(local, cur) || !isAbsPanePath(local, want) || samePanePath(local, cur, want) {
		return 0, false
	}
	for steps := 1; ; steps++ {
		parent := parentPanePath(local, cur)
		if parent == "" || parent == cur {
			return 0, false
		}
		if samePanePath(local, parent, want) {
			return steps, true
		}
		cur = parent
	}
}

// climbPanePath walks up steps parent directories from start.
// It returns ("", false) when start reaches its root before steps.
func climbPanePath(local bool, start string, steps int) (string, bool) {
	if start == "" || steps <= 0 {
		return "", false
	}
	cur := cleanPanePath(local, start)
	if !isAbsPanePath(local, cur) {
		return "", false
	}
	for range steps {
		parent := parentPanePath(local, cur)
		if parent == "" || parent == cur {
			return "", false
		}
		cur = parent
	}
	return cur, true
}

func browseCounterpart(local bool, roots [2]string, destination, encoding string) (string, bool) {
	var relative string
	if local {
		var err error
		relative, err = filepath.Rel(roots[0], destination)
		if err != nil || relative != "." && !filepath.IsLocal(relative) {
			return "", false
		}
		relative, err = charset.EncodeFilename(filepath.ToSlash(relative), encoding)
		if err != nil {
			return "", false
		}
		return path.Join(roots[1], relative), true
	}
	root := path.Clean(roots[1])
	destination = path.Clean(destination)
	switch {
	case destination == root:
		relative = "."
	case root == "/" && path.IsAbs(destination):
		relative = strings.TrimPrefix(destination, "/")
	case strings.HasPrefix(destination, root+"/"):
		relative = strings.TrimPrefix(destination, root+"/")
	default:
		return "", false
	}
	relative = charset.DecodeFilename(relative, encoding)
	converted := filepath.FromSlash(relative)
	if runtime.GOOS == "windows" && relative != "." {
		for _, component := range strings.Split(relative, "/") {
			if strings.ContainsAny(component, `\:*?"<>|`) || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
				return "", false
			}
		}
	}
	if relative != "." && (!filepath.IsLocal(converted) || filepath.ToSlash(converted) != relative) {
		return "", false
	}
	return filepath.Join(roots[0], converted), true
}

func browseCounterpartTabs(src, dst *sftpPaneTab, srcSide int, roots [2]string, destination string) (string, bool) {
	if src == nil || dst == nil {
		return "", false
	}
	srcRoot, dstRoot := roots[srcSide], roots[1-srcSide]
	if src.isLocal() && !dst.isLocal() {
		return browseCounterpart(true, [2]string{srcRoot, dstRoot}, destination, dst.view.filenameEncoding)
	}
	if !src.isLocal() && dst.isLocal() {
		return browseCounterpart(false, [2]string{dstRoot, srcRoot}, destination, src.view.filenameEncoding)
	}
	if src.isLocal() && dst.isLocal() {
		rel, err := filepath.Rel(srcRoot, destination)
		if err != nil || (rel != "." && !filepath.IsLocal(rel)) {
			return "", false
		}
		return filepath.Join(dstRoot, rel), true
	}
	// Remote <-> Remote
	root := path.Clean(srcRoot)
	dest := path.Clean(destination)
	var rel string
	switch {
	case dest == root:
		rel = "."
	case root == "/" && path.IsAbs(dest):
		rel = strings.TrimPrefix(dest, "/")
	case strings.HasPrefix(dest, root+"/"):
		rel = strings.TrimPrefix(dest, root+"/")
	default:
		return "", false
	}
	return path.Join(dstRoot, rel), true
}

// browseDestinationTabs maps a synchronized navigation destination to the
// counterpart tab while preserving the original paired roots.
//
// Mapping precedence:
//  1. At or below roots: map relative to roots and clear any climbed ancestor.
//  2. Strict ancestor of roots: climb the counterpart by the same number of
//     levels and record the climbed pair without overwriting roots.
//  3. Below a previously climbed ancestor: map relative to the deepest paired
//     ancestor along the spine from roots up to climbed. Reject mappings
//     into a narrower pair on the destination side.
func browseDestinationTabs(src, dst *sftpPaneTab, srcSide int, roots, climbed [2]string, destination string) (counterpart string, nextClimbed [2]string, ok bool) {
	if counterpart, ok = browseCounterpartTabs(src, dst, srcSide, roots, destination); ok {
		return counterpart, [2]string{}, true
	}
	if src == nil || dst == nil {
		return "", [2]string{}, false
	}
	if steps, isAncestor := ancestorSteps(src.isLocal(), roots[srcSide], destination); isAncestor {
		if counterpart, ok = climbPanePath(dst.isLocal(), roots[1-srcSide], steps); ok {
			nextClimbed[srcSide] = cleanPanePath(src.isLocal(), destination)
			nextClimbed[1-srcSide] = counterpart
			return counterpart, nextClimbed, true
		}
		return "", [2]string{}, false
	}
	if climbed[0] == "" || climbed[1] == "" {
		return "", [2]string{}, false
	}
	climbedSteps, ok := ancestorSteps(src.isLocal(), roots[srcSide], climbed[srcSide])
	if !ok {
		return "", [2]string{}, false
	}
	if _, inside := browseCounterpartTabs(src, dst, srcSide, climbed, destination); !inside {
		return "", [2]string{}, false
	}
	narrowerDestination := roots[1-srcSide]
	for steps := 1; steps <= climbedSteps; steps++ {
		ancSrc, okSrc := climbPanePath(src.isLocal(), roots[srcSide], steps)
		ancDst, okDst := climbPanePath(dst.isLocal(), roots[1-srcSide], steps)
		if !okSrc || !okDst {
			break
		}
		var pair [2]string
		pair[srcSide], pair[1-srcSide] = ancSrc, ancDst
		if counterpart, ok = browseCounterpartTabs(src, dst, srcSide, pair, destination); ok {
			// A sibling must stay outside the next narrower pairing on the
			// other pane, or navigation there would resolve against that pair.
			_, underNarrowerPair := ancestorSteps(dst.isLocal(), counterpart, narrowerDestination)
			if underNarrowerPair || samePanePath(dst.isLocal(), counterpart, narrowerDestination) {
				return "", [2]string{}, false
			}
			return counterpart, climbed, true
		}
		narrowerDestination = ancDst
	}
	return "", [2]string{}, false
}

func (w *sftpWindow) stopBrowseCounterpart() {
	request := w.browse.pending
	if request == nil || !request.second || request.confirm || request == w.browse.creating {
		return
	}
	tab := request.tabs[request.side]
	if tab == nil || tab.view == nil {
		return
	}
	if tab.isLocal() {
		w.owner.cancelSFTPLocalNavigation(tab.view)
		return
	}
	directory := request.paths[request.side]
	preparing := tab.view.preparingPath == directory
	w.owner.cancelSFTPNavigation(tab.view)
	if !preparing {
		tab.view.abandonedPath, tab.view.busy = directory, true
	}
}

func (w *sftpWindow) startBrowseNavigationForTab(tab *sftpPaneTab, destination string, kind sftpNavigationKind, index int) {
	if tab == nil || tab.closed {
		return
	}
	side, ok := w.sideOfTab(tab)
	if !ok {
		return
	}
	if destination != "" {
		destination = cleanPanePath(tab.isLocal(), destination)
	}
	if w.browse.enabled {
		other := w.visibleTabOn(1 - side)
		if other == nil || !other.ready() || w.browse.tabIDs[side] != tab.id || w.browse.tabIDs[1-side] != other.id {
			w.browse.enabled = false
			w.browse.climbed = [2]string{}
		} else {
			counterpart, nextClimbed, mapped := browseDestinationTabs(tab, other, side, w.browse.roots, w.browse.climbed, destination)
			if !mapped {
				w.browse.enabled = false
				w.browse.climbed = [2]string{}
				w.notices.show(w.owner.messages.SFTPWindow.BrowseSync, w.owner.messages.SFTPWindow.BrowseOutside, components.ToastInfo)
			} else {
				req := &sftpBrowseRequest{side: side, updateClimbed: true, climbed: nextClimbed}
				req.tabs[side], req.tabs[1-side] = tab, other
				req.paths[side], req.paths[1-side] = destination, counterpart
				w.browse.pending = req
			}
		}
	}
	w.readBrowseDirectoryForTab(tab, destination, kind, index)
}

func (w *sftpWindow) readBrowseDirectoryForTab(tab *sftpPaneTab, destination string, kind sftpNavigationKind, index int) {
	if tab == nil || tab.closed || tab.view == nil {
		return
	}
	if tab.isLocal() {
		tab.pendingLocal = destination
		if err := w.owner.listLocalNavigation(tab.view, destination, kind, index, false, false); err != nil {
			tab.pendingLocal = ""
			if !w.browseListingFailedForView(tab.view, destination, err) {
				tab.view.errorText = ""
				w.owner.showSFTPPathErrorAt(tab.view, destination, err)
			}
		}
		return
	}
	fresh := w.browse.pending != nil || tab.view.pathRequest == destination
	tab.view.pathRequest = destination
	nav := w.owner.beginSFTPNavigation(tab.view, false, destination, kind, index)
	if fresh {
		w.owner.queueSFTPListing(tab.view, destination, nav)
	} else {
		w.owner.openSFTPDirectoryNavigation(tab.view, destination, nav)
	}
	if !tab.view.busy {
		tab.view.pathRequest = ""
		if fresh || tab.view.path != destination {
			err := errors.New(w.owner.messages.SFTPUnavailable)
			if !w.browseListingFailedForView(tab.view, destination, err) {
				w.owner.showSFTPPathErrorAt(tab.view, destination, err)
			}
		}
	}
}

func (w *sftpWindow) browseListingCommittedForView(view *sftpView, directory string) {
	request := w.browse.pending
	if w.closed || request == nil || view == nil || view.paneTab == nil {
		return
	}
	tab := request.tabs[request.side]
	if tab != view.paneTab || request.paths[request.side] != directory {
		return
	}
	if !request.second {
		request.side, request.second = 1-request.side, true
		w.readBrowseDirectoryForTab(request.tabs[request.side], request.paths[request.side], sftpNavigationManual, 0)
		return
	}
	w.browse.pending = nil
	if request.rebase && request.tabs[0] != nil && request.tabs[1] != nil {
		w.browse.tabIDs = [2]uint64{request.tabs[0].id, request.tabs[1].id}
		w.browse.roots, w.browse.enabled = request.paths, request.enable
		w.browse.climbed = [2]string{}
	} else if request.updateClimbed {
		w.browse.climbed = request.climbed
	}
}

func (w *sftpWindow) browseListingFailedForView(view *sftpView, directory string, err error) bool {
	request := w.browse.pending
	if request == nil || view == nil || view.paneTab == nil {
		return false
	}
	tab := request.tabs[request.side]
	if tab != view.paneTab || request.paths[request.side] != directory {
		return false
	}
	if request.second && !request.attempted && (w.browse.enabled || request.rebase && request.enable) && sftpclient.IsPathNotFound(err) {
		request.confirm = true
		view.pathRequest, view.errorText = "", ""
		if !tab.isLocal() {
			view.navigation = sftpNavigation{}
		}
		view.setItemCountStatus(sftpItems, len(tab.folder().rows))
		view.dialog = sftpDialogBrowseCreateDirectory
		return true
	}
	w.browse.pending, w.browse.enabled, w.browse.climbed = nil, false, [2]string{}
	view.pathRequest, view.errorText = "", ""
	view.setItemCountStatus(sftpItems, len(tab.folder().rows))
	m := w.owner.messages.SFTPWindow
	w.notices.showPathReason(m.BrowseSync, m.BrowseFailedFmt, directory, err.Error(), components.ToastError)
	return true
}

func (w *sftpWindow) cancelBrowseDirectoryPrompt() {
	if request := w.browse.pending; request != nil && request.confirm {
		w.browse.pending, w.browse.enabled, w.browse.climbed = nil, false, [2]string{}
		if tab := request.tabs[request.side]; tab != nil && tab.view != nil {
			tab.view.pathRequest, tab.view.errorText = "", ""
		}
	}
}

func (w *sftpWindow) createBrowseDirectory() {
	request := w.browse.pending
	if request == nil || !request.confirm || w.closed {
		if dlg := w.openDialogTab(); dlg != nil {
			w.owner.closeSFTPDialog(dlg.view)
		}
		return
	}
	tab := request.tabs[request.side]
	if tab == nil || tab.closed || !tab.ready() {
		if tab != nil && tab.view != nil {
			w.owner.closeSFTPDialog(tab.view)
		}
		return
	}
	request.confirm, request.attempted = false, true
	w.owner.closeSFTPDialog(tab.view)
	directory := request.paths[request.side]
	w.browse.creating = request
	if tab.isLocal() {
		tab.pendingLocal = directory
		go func() {
			err := os.MkdirAll(directory, 0o755)
			w.owner.aiPost(func(*State) { w.finishBrowseDirectoryCreation(request, err) })
		}()
		return
	}
	if !tab.view.worker.CreateDirectories(directory) {
		w.browse.creating = nil
		w.browseDirectoryFailed(tab, directory, errors.New(w.owner.messages.SFTPUnavailable))
		return
	}
	tab.view.busy, tab.view.operation = true, sftpclient.OperationCreateDirectory
	tab.view.status = sftpStatus{text: fmt.Sprintf(w.owner.messages.SFTPCreatingDirectoryFmt, tab.view.displayFilename(directory))}
}

func (w *sftpWindow) browseDirectoryFailed(tab *sftpPaneTab, directory string, err error) {
	w.browse.pending, w.browse.enabled, w.browse.climbed = nil, false, [2]string{}
	if tab != nil && tab.view != nil {
		tab.view.pathRequest, tab.view.errorText = "", ""
		tab.view.setItemCountStatus(sftpItems, len(tab.folder().rows))
	}
	m := w.owner.messages.SFTPWindow
	w.notices.showPathReason(m.BrowseSync, m.BrowseCreateFailedFmt, directory, err.Error(), components.ToastError)
}

func (w *sftpWindow) browseDirectoryCreatedForView(view *sftpView, result sftpclient.Result) bool {
	request := w.browse.creating
	if request == nil || view == nil || view.paneTab == nil {
		return false
	}
	tab := request.tabs[request.side]
	if tab != view.paneTab || tab.isLocal() || result.Operation != sftpclient.OperationCreateDirectory || result.Path != request.paths[request.side] {
		return false
	}
	w.finishBrowseDirectoryCreation(request, result.Err)
	return true
}

func (w *sftpWindow) finishBrowseDirectoryCreation(request *sftpBrowseRequest, err error) {
	if w.browse.creating != request {
		return
	}
	w.browse.creating = nil
	tab := request.tabs[request.side]
	if tab == nil {
		return
	}
	if tab.isLocal() {
		tab.pendingLocal = ""
	} else {
		tab.view.busy = false
	}
	if w.closed || w.browse.pending != request || !tab.ready() {
		return
	}
	directory := request.paths[request.side]
	if err != nil {
		w.browseDirectoryFailed(tab, directory, err)
		return
	}
	if !tab.isLocal() {
		tab.view.forgetListings()
	}
	w.readBrowseDirectoryForTab(tab, directory, sftpNavigationManual, 0)
}

func (w *sftpWindow) cancelBrowseNavigationForView(view *sftpView, directory string) {
	request := w.browse.pending
	if request == nil || view == nil || view.paneTab == nil {
		return
	}
	if request.tabs[request.side] != view.paneTab || request.paths[request.side] != directory {
		return
	}
	w.browse.pending, w.browse.enabled, w.browse.climbed = nil, false, [2]string{}
}

func (w *sftpWindow) openPairedBookmarkForTab(tab *sftpPaneTab, bookmark sftpBookmark) {
	if tab == nil || tab.closed || w.browse.pending != nil {
		return
	}
	remoteTab := tab
	if tab.isLocal() {
		if side, ok := w.sideOfTab(tab); ok {
			if other := w.visibleTabOn(1 - side); other != nil && !other.isLocal() && other.ready() {
				remoteTab = other
			}
		}
	}
	if bookmark.local == "" {
		w.browse.enabled = false
		w.browse.pending = nil
		if !remoteTab.isLocal() {
			w.navigateTab(remoteTab, bookmark.path)
		}
		return
	}
	if !filepath.IsAbs(bookmark.local) {
		w.browse.enabled = false
		w.browse.pending = nil
		w.notices.show(w.owner.messages.SFTPWindow.DirectoryFavorites, fmt.Sprintf(w.owner.messages.SFTPWindow.FavoriteLocalUnavailableFmt, bookmark.local), components.ToastWarning)
		if !remoteTab.isLocal() {
			w.navigateTab(remoteTab, bookmark.path)
		}
		return
	}
	side, ok := w.sideOfTab(tab)
	if !ok {
		return
	}
	other := w.visibleTabOn(1 - side)
	if other == nil || !other.ready() || other.isLocal() == tab.isLocal() {
		// Opposite pane does not hold the paired kind; navigate just this tab.
		target := bookmark.path
		if tab.isLocal() {
			target = bookmark.local
		}
		w.navigateTab(tab, target)
		return
	}
	req := &sftpBrowseRequest{side: side, rebase: true, enable: bookmark.sync}
	req.tabs[side], req.tabs[1-side] = tab, other
	if tab.isLocal() {
		req.paths[side], req.paths[1-side] = filepath.Clean(bookmark.local), path.Clean(bookmark.path)
	} else {
		req.paths[side], req.paths[1-side] = path.Clean(bookmark.path), filepath.Clean(bookmark.local)
	}
	w.browse.pending = req
	w.readBrowseDirectoryForTab(tab, req.paths[side], sftpNavigationManual, 0)
}

func (w *sftpWindow) browseDescription() string {
	format := w.owner.messages.SFTPWindow.BrowseRootsFmt
	if w.browse.descriptionRoots != w.browse.roots || w.browse.descriptionFormat != format {
		w.browse.descriptionRoots = w.browse.roots
		w.browse.descriptionFormat = format
		w.browse.description = fmt.Sprintf(format, w.browse.roots[0], w.browse.roots[1])
	}
	return w.browse.description
}

func (w *sftpWindow) browseCreateDetails() (string, string) {
	request := w.browse.pending
	if request == nil {
		return "", ""
	}
	tab := request.tabs[request.side]
	if tab == nil {
		return "", ""
	}
	return tab.title(), request.paths[request.side]
}
