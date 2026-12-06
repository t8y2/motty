package workbench

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

const (
	sftpDirectoryTreeRowHeight = float32(28)
	maxDirectoryTreeChildren   = 20000
	maxDirectoryTreeDepth      = 64
	directoryTreeMinWidth      = float32(140)
	directoryListMinWidth      = float32(150)
	directoryTreeGap           = float32(6)
	// A narrow step keeps deep rows readable: the hierarchy stays a real
	// progressive indent, and a deep row drops its size and modified columns
	// (see declareSFTPTreeEntry) rather than squeezing its name out.
	sftpDirectoryTreeIndent   = float32(10)
	directoryTreeLabelReserve = float32(80)
	sftpDirectoryTreeMinLabel = float32(96)
	// Tree listings share the worker queue with ordinary navigation. Keep
	// their IDs in a separate high range so results cannot be consumed by the
	// wrong cache when both use the same sequence number.
	sftpDirectoryTreeRequestBit uint64 = 1 << 63
)

// sftpTreeNode names one entry in a directory: a folder or a file. Folders
// load their children lazily when expanded; files are leaves. The view owns
// the cache for as long as it stays open.
type sftpTreeNode struct {
	// key names the node in the page Tree, stable while rows open above it.
	key       int
	path      string
	name      string
	isFile    bool    // a file is a leaf: no children, never expanded or loaded
	row       sftpRow // presentation data shared with the file list: icon, name, size, date
	children  []*sftpTreeNode
	expanded  bool
	loaded    bool
	loading   bool
	err       string
	truncated bool
	requestID uint64
}

type sftpTreeVisibleRow struct {
	node  *sftpTreeNode
	depth uint8
}

type sftpDirectoryTree struct {
	enabled      bool
	overridden   bool
	rootPath     string
	roots        []*sftpTreeNode
	nodes        map[string]*sftpTreeNode
	requests     map[uint64]string
	selectedPath string
	followPath   string // Navigation waiting for an ancestor's background read.
	visible      []sftpTreeVisibleRow
	// tree is the page Tree over visible: it owns the rows, their choice, the
	// scroll offset and the keys. c, label and content are the paint's context
	// and the functions it asked for, made once.
	tree           ui.TreeState
	treeBox        ui.Box
	scrollOffset   float32
	c              ui.C
	label          func(int) string
	content        func(int)
	bounds         gfx.Rect // the pane width, for how deep a row may indent
	contentWidth   float32  // the room a row's name is indented against
	rowWidth       float32  // width a row is painted at, shared with the file list
	sizeWidth      float32  // width of the size column, shared with the file list
	modifiedWidth  float32  // width of the modified column, shared with the file list
	nextKey        int
	requestID      uint64
	generation     uint64
	revealSelected bool
}

func (view *sftpView) enableDirectoryTree(side int, location string) {
	if view == nil || view.closed || side < 0 || side > 1 {
		return
	}
	tree := &view.directoryTree[side]
	tree.enabled = true
	view.syncDirectoryTreeToPath(side == 0, location)
	view.invalidate()
}

func (w *sftpWindow) setDirectoryTreeDefault(enabled bool) {
	for side := range 2 {
		tree := &w.directoryTree[side]
		if tree.overridden {
			continue
		}
		location := w.folder(side == 0).path
		if location == "" {
			if side == 0 {
				location = w.initialLocal
			} else {
				location = w.initialRemote
			}
		}
		tree.enabled = enabled
		if enabled {
			w.view.enableDirectoryTree(side, location)
		} else {
			resetDirectoryTree(tree)
		}
	}
	w.invalidate()
}

func (w *sftpWindow) toggleDirectoryTree(local bool) {
	side := sideIndex(local)
	tree := &w.directoryTree[side]
	tree.overridden = true
	tree.enabled = !tree.enabled
	if tree.enabled {
		w.view.enableDirectoryTree(side, w.folder(local).path)
	} else {
		resetDirectoryTree(tree)
		w.invalidate()
	}
}

func resetDirectoryTree(tree *sftpDirectoryTree) {
	tree.generation++
	tree.rootPath = ""
	tree.roots = nil
	tree.nodes = nil
	tree.requests = nil
	tree.selectedPath = ""
	tree.followPath = ""
	tree.visible = nil
	tree.tree = ui.TreeState{}
	tree.label, tree.content = nil, nil
	tree.bounds = gfx.Rect{}
	tree.revealSelected = false
}

func (view *sftpView) clearDirectoryTreeRequests() {
	for side := range 2 {
		tree := &view.directoryTree[side]
		tree.generation++
		clear(tree.requests)
		for _, node := range tree.nodes {
			if node.loading {
				node.loading = false
			}
		}
	}
}

// Keep node identities and expansion while forgetting readings made before a
// mutation or an explicit refresh. Collapsed branches stay lazy.
func (view *sftpView) invalidateDirectoryTree(local bool) {
	if view == nil || view.closed {
		return
	}
	tree := &view.directoryTree[sideIndex(local)]
	tree.generation++
	clear(tree.requests)
	for _, node := range tree.nodes {
		node.loaded, node.loading = false, false
		// The old reading is what failed, not the folder: a fresh read decides.
		node.err = ""
		node.requestID++
	}
}

// takeDirectoryTreeNode makes the tree row a key or press named the actions'
// subject, the way its right-click menu does, and reports whether the target
// names a tree row at all. Keyboard actions then run through the same paths
// the menu's actions do, without borrowing the folder's state.
func (view *sftpView) takeDirectoryTreeNode(target gfx.ID) (*sftpTreeNode, int, bool) {
	node, side, ok := view.directoryTreeNode(target)
	if !ok {
		return nil, 0, false
	}
	view.menuEntry, view.menuEntrySet, view.menuEntryPanel = node.row, true, true
	view.menuDirectory[side] = path.Dir(node.path)
	tree := &view.directoryTree[side]
	tree.selectedPath, tree.revealSelected = node.path, false
	return node, side, true
}

// directoryTreeNode returns the tree row a target refers to, including file
// leaves. The context menu uses it to act on the entry under the pointer.
func (view *sftpView) directoryTreeNode(target gfx.ID) (*sftpTreeNode, int, bool) {
	if view == nil {
		return nil, 0, false
	}
	side := sideIndex(view.local)
	tree := &view.directoryTree[side]
	if !tree.enabled {
		return nil, 0, false
	}
	for index, row := range tree.visible {
		if target == tree.tree.RowID(index) || target == tree.tree.DisclosureID(index) {
			return row.node, side, true
		}
	}
	return nil, 0, false
}

func (view *sftpView) directoryTreePath(target gfx.ID) (string, bool) {
	if view == nil {
		return "", false
	}
	side := sideIndex(view.local)
	tree := &view.directoryTree[side]
	if !tree.enabled {
		return "", false
	}
	for index, row := range tree.visible {
		if row.node.isFile {
			continue
		}
		if target == tree.tree.RowID(index) || target == tree.tree.DisclosureID(index) {
			return row.node.path, true
		}
	}
	return "", false
}

func (view *sftpView) refreshDirectoryTreeVisibility(local bool) {
	if view == nil || view.closed || !view.directoryTree[sideIndex(local)].enabled {
		return
	}
	view.invalidateDirectoryTree(local)
	view.loadExpandedDirectoryTree(local)
	view.invalidate()
}

func (view *sftpView) loadExpandedDirectoryTree(local bool) {
	if view == nil || view.closed {
		return
	}
	side := sideIndex(local)
	tree := &view.directoryTree[side]
	if !tree.enabled || len(tree.requests) != 0 {
		return
	}
	// Refresh one branch at a time. Its result advances the next branch, leaving
	// the worker's bounded queue available for navigation and other user actions.
	for _, node := range tree.nodes {
		if node.loading {
			return
		}
	}
	var load func(*sftpTreeNode) bool
	load = func(node *sftpTreeNode) bool {
		if !node.expanded {
			return false
		}
		if !node.loaded {
			reveal := tree.revealSelected
			view.loadDirectoryTreeNode(side, node)
			tree.revealSelected = reveal
			return true
		}
		for _, child := range node.children {
			if load(child) {
				return true
			}
		}
		return false
	}
	for _, root := range tree.roots {
		if load(root) {
			return
		}
	}
}

func cancelDirectoryTreeRead(tree *sftpDirectoryTree, local bool, node *sftpTreeNode) {
	if directory, ok := tree.requests[node.requestID]; ok && sameDirectoryTreePath(local, directory, node.path) {
		delete(tree.requests, node.requestID)
	}
	node.requestID++
	node.loading = false
}

func directoryTreeRoot(local bool, location string) string {
	if !local {
		return "/"
	}
	location = filepath.Clean(location)
	volume := filepath.VolumeName(location)
	if volume != "" {
		if strings.HasPrefix(volume, `\\`) {
			return volume + string(filepath.Separator)
		}
		return volume + string(filepath.Separator)
	}
	return string(filepath.Separator)
}

func directoryTreeRootLabel(root string) string {
	root = filepath.Clean(root)
	if root == string(filepath.Separator) {
		return root
	}
	return strings.TrimSuffix(root, string(filepath.Separator))
}

func directoryTreePaneWidths(contentWidth float32) (float32, bool) {
	if contentWidth < directoryTreeMinWidth+directoryListMinWidth+directoryTreeGap {
		return 0, false
	}
	treeWidth := min(float32(240), max(directoryTreeMinWidth, contentWidth*.28))
	treeWidth = min(treeWidth, contentWidth-directoryListMinWidth-directoryTreeGap)
	return treeWidth, true
}

func directoryTreeToggleDisabled(enabled bool, contentWidth float32) bool {
	_, fits := directoryTreePaneWidths(contentWidth)
	return !enabled && !fits
}

func directoryTreeDisplayDepth(depth uint8, width, reserve float32) uint8 {
	maxDepth := int(max((width-reserve)/sftpDirectoryTreeIndent, 0))
	return uint8(min(int(depth), maxDepth))
}

func directoryTreePathKey(local bool, location string) string {
	if local {
		location = filepath.Clean(location)
		if runtime.GOOS == "windows" {
			return strings.ToLower(location)
		}
		return location
	}
	return path.Clean(location)
}

func sameDirectoryTreePath(local bool, left, right string) bool {
	return directoryTreePathKey(local, left) == directoryTreePathKey(local, right)
}

func sameDirectoryTreeLocation(local bool, left, right string) bool {
	if sameDirectoryTreePath(local, left, right) {
		return true
	}
	if !local {
		return false
	}
	leftInfo, leftErr := os.Stat(left)
	rightInfo, rightErr := os.Stat(right)
	return leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo)
}

// Windows can expose the same directory through both its long name and an
// 8.3 alias (for example RUNNER~1). The tree cache uses the long name returned
// by its directory listing, so retry a missing local child by file identity.
// Identity is read from the file system, not from the listing, so a node whose
// listing a refresh has marked stale still answers: a refresh marks every node
// stale before its own listing arrives, and must still find the node to update.
// Restricting this to real directories avoids confusing a symlink with a
// separate entry that happens to target the same location.
func directoryTreeLocalAliasChild(node *sftpTreeNode, location string) *sftpTreeNode {
	if node == nil {
		return nil
	}
	target, err := os.Lstat(location)
	if err != nil || !target.IsDir() || target.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	for _, child := range node.children {
		info, err := os.Lstat(child.path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if os.SameFile(target, info) {
			return child
		}
	}
	return nil
}

// directoryTreeChild resolves one path component under node. The direct key is
// the normal case; a local miss retries by file identity so an 8.3 alias and
// the long name its listing recorded reach the same node.
func directoryTreeChild(tree *sftpDirectoryTree, local bool, node *sftpTreeNode, location string) *sftpTreeNode {
	child := tree.nodes[directoryTreePathKey(local, location)]
	if child == nil && local {
		child = directoryTreeLocalAliasChild(node, location)
	}
	return child
}

// directoryTreeResolveNode finds the cached node for location, walking from the
// root the way syncDirectoryTreeToPath does. The direct key answers whenever the
// cache still knows the path, including a node a refresh has not reread yet.
// A local miss retries the selection's canonical path and then the walk, whose
// file-identity fallback proves two names are one folder.
func directoryTreeResolveNode(tree *sftpDirectoryTree, local bool, location string) *sftpTreeNode {
	if tree == nil || location == "" {
		return nil
	}
	if node := tree.nodes[directoryTreePathKey(local, location)]; node != nil {
		return node
	}
	if len(tree.roots) == 0 {
		return nil
	}
	if !local {
		return nil
	}
	if tree.selectedPath != "" && sameDirectoryTreeLocation(true, tree.selectedPath, location) {
		if node := tree.nodes[directoryTreePathKey(true, tree.selectedPath)]; node != nil {
			return node
		}
	}
	root := tree.roots[0]
	parts, inside := directoryTreeRelativeParts(local, root.path, location)
	if !inside {
		return nil
	}
	node := root
	for _, part := range parts {
		nextPath := filepath.Join(node.path, part)
		node = directoryTreeChild(tree, true, node, nextPath)
		if node == nil {
			return nil
		}
	}
	return node
}

func cleanDirectoryTreePath(local bool, location string) string {
	if local {
		return filepath.Clean(location)
	}
	return path.Clean(location)
}

func directoryTreeRelativeParts(local bool, root, location string) ([]string, bool) {
	root = cleanDirectoryTreePath(local, root)
	location = cleanDirectoryTreePath(local, location)
	var relative string
	if local {
		var err error
		relative, err = filepath.Rel(root, location)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return nil, false
		}
		if relative == "." {
			return nil, true
		}
		return strings.Split(relative, string(filepath.Separator)), true
	}
	switch {
	case location == root:
		return nil, true
	case root == "/" && path.IsAbs(location):
		relative = strings.TrimPrefix(location, "/")
	case strings.HasPrefix(location, root+"/"):
		relative = strings.TrimPrefix(location, root+"/")
	default:
		return nil, false
	}
	if relative == "" {
		return nil, true
	}
	return strings.Split(relative, "/"), true
}

func (view *sftpView) syncDirectoryTreeToPath(local bool, location string) {
	if view == nil || view.closed {
		return
	}
	side := sideIndex(local)
	tree := &view.directoryTree[side]
	if !tree.enabled || location == "" {
		return
	}
	tree.followPath = ""
	location = cleanDirectoryTreePath(local, location)
	rootPath := directoryTreeRoot(local, location)
	if tree.rootPath == "" || !sameDirectoryTreePath(local, tree.rootPath, rootPath) {
		tree.generation++
		tree.rootPath = rootPath
		root := &sftpTreeNode{path: rootPath, name: directoryTreeRootLabel(rootPath)}
		tree.nextKey++
		root.key = tree.nextKey
		tree.roots = []*sftpTreeNode{root}
		tree.nodes = map[string]*sftpTreeNode{directoryTreePathKey(local, rootPath): root}
		tree.requests = make(map[uint64]string)
	}
	tree.selectedPath = location
	tree.revealSelected = true
	if len(tree.roots) == 0 {
		return
	}
	root := tree.roots[0]
	root.expanded = true
	parts, inside := directoryTreeRelativeParts(local, root.path, location)
	if !inside {
		return
	}
	node := root
	for _, part := range parts {
		if !node.loaded {
			tree.followPath = location
			view.loadDirectoryTreeNode(side, node)
			return
		}
		node.expanded = true
		nextPath := part
		if local {
			nextPath = filepath.Join(node.path, part)
		} else {
			nextPath = path.Join(node.path, part)
		}
		next := directoryTreeChild(tree, local, node, nextPath)
		if next == nil {
			return
		}
		node = next
	}
	node.expanded = true
	if local && !sameDirectoryTreePath(true, node.path, location) {
		target, targetErr := os.Lstat(location)
		actual, actualErr := os.Lstat(node.path)
		if targetErr == nil && actualErr == nil && os.SameFile(target, actual) {
			// Keep selection and reveal logic keyed to the node's canonical
			// long path rather than the caller's short-path alias.
			location = node.path
			tree.selectedPath = node.path
		}
	}
	if sameDirectoryTreePath(local, node.path, location) && !node.loaded {
		folder := view.folder(local)
		if sameDirectoryTreeLocation(local, folder.path, location) {
			entries := make([]sftpclient.Entry, len(folder.allRows))
			for index := range folder.allRows {
				entries[index] = folder.allRows[index].entry
			}
			cancelDirectoryTreeRead(tree, local, node)
			view.setDirectoryTreeChildren(tree, local, node, entries)
		}
	}
}

// Only unfinished navigation follows background reads. Refreshing an already
// displayed folder must keep the user's collapsed branches and tree selection.
func (view *sftpView) syncDirectoryTreeAfterBackgroundLoad(local bool) {
	if view == nil || view.closed {
		return
	}
	current := view.folder(local).path
	tree := &view.directoryTree[sideIndex(local)]
	if tree.followPath == "" {
		return
	}
	if current == "" || !sameDirectoryTreeLocation(local, tree.selectedPath, current) || !sameDirectoryTreeLocation(local, tree.followPath, current) {
		tree.followPath = ""
		return
	}
	view.syncDirectoryTreeToPath(local, current)
}

func (view *sftpView) loadDirectoryTreeNode(side int, node *sftpTreeNode) {
	if view == nil || view.closed || side < 0 || side > 1 || node == nil || node.loaded || node.loading {
		return
	}
	tree := &view.directoryTree[side]
	node.loading, node.err = true, ""
	tree.revealSelected = true
	if side == 0 {
		if view.owner == nil {
			node.loading = false
			return
		}
		generation := tree.generation
		node.requestID++
		requestID := node.requestID
		directory := node.path
		go func() {
			children, err := readLocalDirectoryTreeChildren(directory)
			view.owner.aiPost(func(*State) {
				view.applyLocalDirectoryTreeResult(tree, node, generation, requestID, directory, children, err)
			})
		}()
		return
	}
	if view.worker == nil {
		node.loading = false
		if view.owner != nil {
			node.err = view.owner.messages.SFTPUnavailable
		}
		return
	}
	tree.requestID++
	if tree.requests == nil {
		tree.requests = make(map[uint64]string)
	}
	id := sftpDirectoryTreeRequestBit | tree.requestID
	if !view.worker.PrefetchWithID(node.path, id) {
		node.loading = false
		if view.owner != nil {
			node.err = view.owner.messages.SFTPUnavailable
		}
		return
	}
	node.requestID = id
	tree.requests[id] = node.path
}

func (view *sftpView) applyLocalDirectoryTreeResult(tree *sftpDirectoryTree, node *sftpTreeNode, generation, requestID uint64, directory string, children []sftpclient.Entry, err error) {
	if view == nil || view.closed || tree.generation != generation || node.requestID != requestID {
		return
	}
	// The map lookup is not enough: a refresh can remove this path and create a
	// new node with the same name before an old local read returns. The pointer
	// check keeps that stale result away from the replacement node.
	if tree.nodes[directoryTreePathKey(true, directory)] != node {
		return
	}
	node.loading = false
	if err != nil {
		node.err = err.Error()
		node.loaded = true
	} else {
		view.setDirectoryTreeChildren(tree, true, node, children)
	}
	view.syncDirectoryTreeAfterBackgroundLoad(true)
	view.loadExpandedDirectoryTree(true)
	view.invalidate()
}

func readLocalDirectoryTreeChildren(directory string) ([]sftpclient.Entry, error) {
	file, err := os.Open(directory)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// The whole directory: the cap is applied after the folders-first sort, so
	// a folder never loses its place to files that happened to come first in
	// the raw directory order.
	items, err := file.ReadDir(-1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	entries := make([]sftpclient.Entry, 0, len(items))
	for _, item := range items {
		mode := item.Type()
		linkDir, linkBroken := false, false
		if mode&os.ModeSymlink != 0 {
			// Only a symlink needs a stat; regular entries carry their type
			// from the directory itself.
			if statInfo, statErr := os.Stat(filepath.Join(directory, item.Name())); statErr == nil {
				linkDir = statInfo.IsDir()
				if linkDir {
					mode |= os.ModeDir
				}
			} else {
				linkBroken = true
			}
		}
		if mode.IsDir() {
			mode |= os.ModeDir
		}
		entry := sftpclient.Entry{Name: item.Name(), Mode: mode, LinkDir: linkDir, LinkBroken: linkBroken}
		// The hidden flag: POSIX reads the dot prefix, Windows reads the
		// entry's attributes. item.Info stats every entry, so only Windows
		// pays for it.
		if runtime.GOOS == "windows" {
			if info, infoErr := item.Info(); infoErr == nil {
				entry.LocalHidden = localFileHidden(item.Name(), info)
			}
		} else {
			entry.LocalHidden = localFileHidden(item.Name(), nil)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// directoryEntries keeps the entries the tree shows: folders and files, but
// never broken links or hidden names while hidden files are off. Folders come
// first, then the folder's column sort, so a leaf is easy to find under its
// folder and the tree keeps matching the list's header. The sort runs before
// the cap: a folder must not lose its place to files that happened to come
// first in the raw directory order.
func directoryEntries(entries []sftpclient.Entry, local, showHidden bool, order sftpWindowSort) ([]sftpclient.Entry, bool) {
	kept := make([]sftpclient.Entry, 0, len(entries))
	for _, entry := range entries {
		hidden := strings.HasPrefix(entry.Name, ".")
		if local {
			hidden = entry.LocalHidden
		}
		if hidden && !showHidden {
			continue
		}
		if entry.LinkBroken {
			continue
		}
		kept = append(kept, entry)
	}
	slices.SortFunc(kept, func(left, right sftpclient.Entry) int {
		return compareSFTPEntries(left, right, order)
	})
	// The cap applies after the sort: a folder must not lose its place to
	// files that happened to come first in the raw directory order.
	truncated := len(kept) > maxDirectoryTreeChildren
	if truncated {
		kept = kept[:maxDirectoryTreeChildren]
	}
	return kept, truncated
}

func (view *sftpView) setDirectoryTreeChildren(tree *sftpDirectoryTree, local bool, node *sftpTreeNode, entries []sftpclient.Entry) {
	existing := make(map[string]*sftpTreeNode, len(node.children))
	for _, child := range node.children {
		existing[directoryTreePathKey(local, child.path)] = child
	}
	folder := view.folder(local)
	shown, truncated := directoryEntries(entries, local, folder.showHidden, folder.sortOrder)
	children := make([]*sftpTreeNode, 0, len(shown))
	retained := make(map[string]struct{}, len(shown))
	// One pass prepares every row: a per-entry call redoes the shared sizing
	// work, which a large folder pays for thousands of times over.
	prepared := prepareSFTPRows(nil, shown)
	for index, entry := range shown {
		location := path.Join(node.path, entry.Name)
		if local {
			location = filepath.Join(node.path, entry.Name)
		}
		key := directoryTreePathKey(local, location)
		child := existing[key]
		if child == nil {
			child = &sftpTreeNode{path: location}
		}
		child.name = folder.displayFilename(entry.Name)
		// A name can change kind between listings (a file replaced by a folder,
		// or the reverse). Reuse the node's identity but drop stale children and
		// expansion so a file never keeps a folder's loaded branch.
		if child.isFile != !entry.IsDir() {
			child.children = nil
			child.expanded = false
			child.loaded = false
			child.err = ""
		}
		child.isFile = !entry.IsDir()
		if child.isFile {
			child.loaded = true
			child.expanded = false
		}
		// Keep the same icon, name colour and size/date cells the file list
		// uses for this entry, so a tree row looks like the list row it replaces.
		child.row = prepared[index]
		tree.nodes[key] = child
		children = append(children, child)
		retained[key] = struct{}{}
	}
	for _, child := range node.children {
		key := directoryTreePathKey(local, child.path)
		if _, ok := retained[key]; ok {
			continue
		}
		if _, selected := directoryTreeRelativeParts(local, child.path, tree.selectedPath); selected {
			tree.selectedPath = node.path
			tree.revealSelected = true
		}
		removeDirectoryTreeSubtree(tree, local, child)
	}
	node.children = children
	node.loaded = true
	node.loading = false
	node.err = ""
	node.truncated = truncated
}

func removeDirectoryTreeSubtree(tree *sftpDirectoryTree, local bool, node *sftpTreeNode) {
	if node == nil {
		return
	}
	for _, child := range node.children {
		removeDirectoryTreeSubtree(tree, local, child)
	}
	delete(tree.nodes, directoryTreePathKey(local, node.path))
	for id, location := range tree.requests {
		if sameDirectoryTreePath(local, location, node.path) {
			delete(tree.requests, id)
		}
	}
}

func (view *sftpView) observeDirectoryTreeListing(local bool, directory string, entries []sftpclient.Entry) {
	if view == nil || view.closed {
		return
	}
	tree := &view.directoryTree[sideIndex(local)]
	if !tree.enabled {
		return
	}
	// The panel can name a local folder by an 8.3 alias while the node holds
	// the long name its listing recorded; resolve it as navigation does.
	node := directoryTreeResolveNode(tree, local, directory)
	if node != nil {
		cancelDirectoryTreeRead(tree, local, node)
		view.setDirectoryTreeChildren(tree, local, node, entries)
	}
	view.loadExpandedDirectoryTree(local)
	view.invalidate()
}

// acceptDirectoryTreeResult consumes only the background listings started by
// a tree disclosure. Other prefetches continue through the existing listing
// cache unchanged.
func (view *sftpView) acceptDirectoryTreeResult(result sftpclient.Result) bool {
	if view == nil || view.closed || result.Operation != sftpclient.OperationList || result.ListID == 0 {
		return false
	}
	tree := &view.directoryTree[1]
	directory, ok := tree.requests[result.ListID]
	if !ok || !sameDirectoryTreePath(false, directory, result.Path) {
		return false
	}
	node := tree.nodes[directoryTreePathKey(false, result.Path)]
	if node == nil {
		delete(tree.requests, result.ListID)
		return true
	}
	if result.Err != nil {
		node.loading = false
		node.loaded = true
		node.err = result.Err.Error()
		delete(tree.requests, result.ListID)
	} else {
		if result.LinksPending && !result.FollowUp {
			return true
		}
		view.setDirectoryTreeChildren(tree, false, node, result.Entries)
		delete(tree.requests, result.ListID)
		view.syncDirectoryTreeAfterBackgroundLoad(false)
	}
	view.loadExpandedDirectoryTree(false)
	view.invalidate()
	return true
}

func (view *sftpView) flattenDirectoryTree(side int) []sftpTreeVisibleRow {
	tree := &view.directoryTree[side]
	tree.visible = tree.visible[:0]
	// The folder's filter narrows the tree to the entries whose name matches,
	// keeping every match's ancestors so the rows stay reachable. A collapsed
	// folder only shows while its own name matches: its children are not
	// loaded to search, the deep search stays the filter's subfolder toggle.
	query := ""
	if tree.enabled {
		if folder := view.folder(side == 0); folder.filterOpen {
			query = strings.ToLower(strings.TrimSpace(folder.filterInputEditor().String()))
		}
	}
	// Two passes: mark the nodes a filter keeps (a match or an ancestor of
	// one), then emit them in tree order — parents before children, exactly
	// as the unfiltered walk does.
	keep := make(map[*sftpTreeNode]bool)
	var marked func(*sftpTreeNode) bool
	marked = func(node *sftpTreeNode) bool {
		if result, ok := keep[node]; ok {
			return result
		}
		result := strings.Contains(strings.ToLower(node.name), query)
		if !result && node.expanded {
			for _, child := range node.children {
				if marked(child) {
					result = true
					break
				}
			}
		}
		keep[node] = result
		return result
	}
	var appendNode func(*sftpTreeNode, uint8)
	appendNode = func(node *sftpTreeNode, depth uint8) {
		if node == nil || depth > maxDirectoryTreeDepth {
			return
		}
		if node.key == 0 {
			tree.nextKey++
			node.key = tree.nextKey
		}
		if query != "" && !marked(node) {
			return
		}
		tree.visible = append(tree.visible, sftpTreeVisibleRow{node: node, depth: depth})
		if !node.expanded {
			return
		}
		for _, child := range node.children {
			appendNode(child, depth+1)
		}
	}
	for _, root := range tree.roots {
		appendNode(root, 0)
	}
	return tree.visible
}

// declareDirectoryTreePane declares one side's directory tree in the pane: the
// frame the window always drew around it, and inside it the page Tree. The page
// owns the rows, their scroll offset, their choice and their keys; the window
// reads what it delivered after the declaration and opens, closes or navigates.
func (w *sftpWindow) declareDirectoryTreePane(c ui.C, side int, width float32) ui.Box {
	tree := &w.directoryTree[side]
	if !tree.enabled {
		tree.visible = tree.visible[:0]
		return ui.Box{}
	}
	theme := w.owner.Theme()
	tree.bounds = gfx.Rect{Width: width}
	rows := w.view.flattenDirectoryTree(side)
	w.initDirectoryTreeState(side)
	// Indent by each row's display depth against the room the tree actually
	// has, as the painted tree did; the row keeps its real depth for keys and
	// navigation.
	tree.tree.Indent = sftpDirectoryTreeIndent
	tree.contentWidth = max(width-14, 0)
	if tree.revealSelected {
		for index, row := range rows {
			if sameDirectoryTreePath(side == 0, row.node.path, tree.selectedPath) {
				tree.tree.ScrollIntoView(index)
				break
			}
		}
		tree.revealSelected = false
	}
	frame := ui.Column(c).Width(width).Grow(1).Pad(2).Background(theme.Background).Radius(cornerPx(6)).
		Border(1, theme.Border.Mix(theme.MutedForeground, .35))
	frame.Children(func() {
		if len(rows) == 0 {
			ui.Column(c).Grow(1).Items(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, w.owner.messages.SFTPWindow.DirectoryTree).
					FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground)
			})
			return
		}
		tree.c = c
		tree.treeBox = ui.Tree(c, &tree.tree, len(rows), tree.label, tree.content).Grow(1).AlwaysScrollbars().ScrollbarSize(10).
			ScrollbarIDs(sftpWindowTreeBar[side], gfx.ID{}).ScrollbarLabels(w.owner.messages.SFTPWindow.DirectoryTree, "")
		w.directoryTreeChanges(side, rows)
		tree.c = nil
	})
	return frame
}

// initDirectoryTreeState makes the functions the Tree asks about each row once,
// so a warm paint allocates nothing.
func (w *sftpWindow) initDirectoryTreeState(side int) {
	tree := &w.directoryTree[side]
	if tree.content != nil {
		return
	}
	tree.tree.RowHeight = sftpDirectoryTreeRowHeight
	tree.tree.Indent = sftpDirectoryTreeIndent
	tree.tree.DisplayDepth = func(depth int) int {
		return int(directoryTreeDisplayDepth(uint8(min(depth, 255)), tree.contentWidth, directoryTreeLabelReserve))
	}
	tree.tree.Key = func(index int) int {
		visible := w.directoryTree[side].visible
		if index < 0 || index >= len(visible) {
			return 0
		}
		return visible[index].node.key
	}
	tree.tree.Node = func(index int) ui.TreeNode {
		tree := &w.directoryTree[side]
		if index < 0 || index >= len(tree.visible) {
			return ui.TreeNode{}
		}
		row := tree.visible[index]
		node := row.node
		// Depth is the folder's own level: the tree reads it for keyboard
		// movement between a parent and its children. DisplayDepth compresses
		// only the indent a deep path draws with.
		return ui.TreeNode{
			Depth: int(row.depth), Branch: !node.isFile,
			Expanded: node.expanded, Selected: sameDirectoryTreePath(side == 0, node.path, tree.selectedPath),
		}
	}
	tree.label = func(index int) string {
		tree := &w.directoryTree[side]
		if index < 0 || index >= len(tree.visible) {
			return ""
		}
		node := tree.visible[index].node
		switch {
		case node.err != "":
			return fmt.Sprintf(w.owner.messages.SFTPWindow.DirectoryTreeLoadFailedFmt, node.name, node.err)
		case node.truncated:
			return node.name + " · " + w.owner.messages.SFTPWindow.DirectoryTreeTruncated
		}
		return node.name
	}
	tree.content = func(index int) {
		tree := &w.directoryTree[side]
		if index < 0 || index >= len(tree.visible) || tree.c == nil {
			return
		}
		w.declareDirectoryTreeRow(tree.c, side, index)
	}
}

// declareDirectoryTreeRow declares what one visible row shows after its chevron:
// a folder, its name, and what a background read is doing.
func (w *sftpWindow) declareDirectoryTreeRow(c ui.C, side, index int) {
	tree := &w.directoryTree[side]
	row := tree.visible[index]
	node := row.node
	theme := w.owner.Theme()
	// Use the same file-type icon and name colour as the list beside this pane.
	entry := &node.row
	tint := gfx.Color{Alpha: 1}
	if entry.mono {
		tint = theme.MutedForeground
		if entry.entry.Mode&os.ModeSymlink != 0 {
			tint = w.owner.pal.accent
		}
	}
	if entry.icon == nil && !entry.typeIcon.ready() && !entry.appIcon.ready() {
		glyph := uint8(iconFolderOpen)
		if node.isFile {
			glyph = iconFile
		}
		ui.Icon(c, lucideIcons[glyph]).Size(16, 16).Color(theme.MutedForeground).Shrink(0)
	} else {
		w.owner.declareSFTPRowIcon(c, entry, tint)
	}
	color := w.owner.sftpEntryNameColor(entry.entry.Mode)
	if node.err != "" || entry.entry.LinkBroken {
		color = w.owner.pal.danger
	}
	// An inline rename paints over the name, as it does on a list row; in tree
	// mode the list is not on show, so the tree row carries the field.
	if w.owner.declareSFTPRename(c, w.view, tree.tree.RowID(index), entry.entry, side == 0) {
		return
	}
	// A deep row's name may give up characters before it ends; the tooltip
	// then holds the whole name.
	ui.Text(c, node.name).FontSize(theme.Metrics.FontSizeS).Color(color).Ellipsis().EllipsisTooltip(true).Grow(1)
	indicator, indicatorColor := "", theme.MutedForeground
	switch {
	case node.loading:
		indicator = "…"
	case node.err != "":
		indicator, indicatorColor = "!", w.owner.pal.danger
	case node.truncated:
		indicator, indicatorColor = "…", w.owner.pal.warning
	}
	if indicator != "" {
		ui.Text(c, indicator).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(indicatorColor).Shrink(0)
	}
}

// directoryTreeChanges applies what the page Tree delivered: a chevron opens or
// closes a branch, choosing a row navigates there, and the focused row is the
// selected one.
func (w *sftpWindow) directoryTreeChanges(side int, rows []sftpTreeVisibleRow) {
	tree := &w.directoryTree[side]
	if index, ok := tree.tree.Toggled(); ok && index >= 0 && index < len(rows) {
		w.toggleDirectoryTreeRow(side, index)
	}
	if index, ok := tree.tree.Chosen(); ok && index >= 0 && index < len(rows) {
		// Match the file list: one click selects; a double click or Enter opens.
		if info, inPass := tree.c.Canvas().ClickInfo(); inPass && info.Clicks == 1 {
			tree.selectedPath = rows[index].node.path
			w.invalidate()
		} else {
			w.chooseDirectoryTreeRow(side, index)
		}
	}
	if focused := tree.c.Canvas().Focused(); !focused.IsZero() {
		for index := range rows {
			if tree.tree.RowID(index) == focused {
				tree.selectedPath = rows[index].node.path
				break
			}
		}
	}
}

// toggleDirectoryTreeRow opens or closes the branch at a visible row, reading
// its children again when it opens: SFTP has no change notifications.
func (w *sftpWindow) toggleDirectoryTreeRow(side, index int) {
	tree := &w.directoryTree[side]
	if index < 0 || index >= len(tree.visible) {
		return
	}
	node := tree.visible[index].node
	if node.isFile {
		return
	}
	tree.selectedPath = node.path
	tree.revealSelected = true
	w.activeLocal, w.view.local = side == 0, side == 0
	node.expanded = !node.expanded
	if node.expanded {
		cancelDirectoryTreeRead(tree, side == 0, node)
		node.loaded = false
		w.view.loadDirectoryTreeNode(side, node)
	}
	w.invalidate()
}

// chooseDirectoryTreeRow navigates to the folder at a visible row, or opens a
// file row in a document window.
func (w *sftpWindow) chooseDirectoryTreeRow(side, index int) {
	tree := &w.directoryTree[side]
	if index < 0 || index >= len(tree.visible) {
		return
	}
	node := tree.visible[index].node
	tree.selectedPath = node.path
	tree.revealSelected = true
	w.activeLocal, w.view.local = side == 0, side == 0
	if node.isFile {
		w.owner.openFileWindow(w.view, node.path, side == 0)
		w.invalidate()
		return
	}
	if !sameDirectoryTreePath(side == 0, w.folder(side == 0).path, node.path) {
		w.navigate(side == 0, node.path)
	}
	w.invalidate()
}

// directoryTreeNodeAt resolves the tree row a pointer named on either side of
// the dual-pane window; the view helper above only knows the shown side.
func (w *sftpWindow) directoryTreeNodeAt(target gfx.ID) (*sftpTreeNode, int, bool) {
	for side := range 2 {
		tree := &w.view.directoryTree[side]
		if !tree.enabled {
			continue
		}
		for index, row := range tree.visible {
			if target == tree.tree.RowID(index) || target == tree.tree.DisclosureID(index) {
				return row.node, side, true
			}
		}
	}
	return nil, 0, false
}

// openTreeEntryMenu opens the file menu on a directory-tree row: the row is
// the menu's subject, the folder points at the row's parent, and the tree
// neither scrolls nor navigates, as the docked panel's does.
func (w *sftpWindow) openTreeEntryMenu(node *sftpTreeNode, side int, at gfx.Point, handled gfx.EventResult) gfx.EventResult {
	local := side == 0
	if w.closeConfirm || w.view.dialog != sftpDialogNone || w.browse.pending != nil ||
		local && (w.pendingLocal != "" || w.view.localBusy) || !local && (!w.connected() || w.view.busy) {
		return handled
	}
	w.cancelDrag()
	w.activeLocal, w.view.local = local, local
	tree := &w.view.directoryTree[side]
	tree.selectedPath, tree.revealSelected = node.path, false
	// The menu acts in the row's parent (see the panel's openSFTPContextMenu):
	// the folder's own path and selection stay untouched.
	w.view.menuEntry, w.view.menuEntrySet, w.view.menuEntryPanel = node.row, true, false
	w.view.menuDirectory[side] = path.Dir(node.path)
	w.ui.menuOpen, w.ui.menuAt = true, at
	w.invalidate()
	return handled
}

// refreshDirectoryTreeNode invalidates a cached tree node after a move touches
// it, reloading its children immediately when it is expanded on screen.
func (view *sftpView) refreshDirectoryTreeNode(local bool, dir string) {
	if view == nil || view.closed || dir == "" {
		return
	}
	side := sideIndex(local)
	tree := &view.directoryTree[side]
	if !tree.enabled || len(tree.nodes) == 0 {
		return
	}
	node := directoryTreeResolveNode(tree, local, dir)
	if node == nil {
		return
	}
	node.loaded = false
	node.err = ""
	if node.expanded {
		view.loadDirectoryTreeNode(side, node)
	}
}

// refreshDirectoryTreeNode invalidates a cached tree node after a move touches
// it, reloading its children immediately when it is expanded on screen.
func (w *sftpWindow) refreshDirectoryTreeNode(local bool, dir string) {
	if dir == "" {
		return
	}
	side := sideIndex(local)
	tree := &w.directoryTree[side]
	if !tree.enabled || len(tree.nodes) == 0 {
		return
	}
	node := directoryTreeResolveNode(tree, local, dir)
	if node == nil {
		return
	}
	node.loaded = false
	node.err = ""
	if node.expanded {
		w.loadDirectoryTreeNode(side, node)
	}
}

// directoryTreeHasEntry reports whether the side's directory tree holds the
// named entry of directory. Tree mode paints no list rows, so a rename draft's
// entry is vouched for by the tree rather than by the folder's rows.
func (view *sftpView) directoryTreeHasEntry(local bool, directory, name string) bool {
	if view == nil || view.closed || directory == "" || name == "" {
		return false
	}
	tree := &view.directoryTree[sideIndex(local)]
	if !tree.enabled || len(tree.nodes) == 0 {
		return false
	}
	location := path.Join(directory, name)
	if local {
		location = filepath.Join(directory, name)
	}
	return directoryTreeResolveNode(tree, local, location) != nil
}

// ---- the window's directory-only tree: the panel tree mode below shares
// the node types but keeps the window tree's own semantics and helpers. ----

func directoryEntryDirectories(entries []sftpclient.Entry) []sftpclient.Entry {
	directories := make([]sftpclient.Entry, 0, min(len(entries), maxDirectoryTreeChildren))
	for _, entry := range entries {
		if entry.IsDir() && !entry.LinkBroken {
			directories = append(directories, entry)
			if len(directories) == maxDirectoryTreeChildren {
				break
			}
		}
	}
	slices.SortFunc(directories, func(left, right sftpclient.Entry) int {
		return strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
	})
	return directories
}

func readLocalDirectoryTreeDirectories(directory string) ([]sftpclient.Entry, bool, error) {
	file, err := os.Open(directory)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	items, err := file.ReadDir(maxDirectoryTreeChildren + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	truncated := len(items) > maxDirectoryTreeChildren
	if truncated {
		items = items[:maxDirectoryTreeChildren]
	}
	entries := make([]sftpclient.Entry, 0, len(items))
	for _, item := range items {
		isDirectory := item.IsDir()
		if item.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(directory, item.Name())); statErr == nil {
				isDirectory = info.IsDir()
			}
		}
		if !isDirectory {
			continue
		}
		entries = append(entries, sftpclient.Entry{Name: item.Name(), Mode: item.Type() | os.ModeDir})
	}
	slices.SortFunc(entries, func(left, right sftpclient.Entry) int {
		return strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
	})
	return entries, truncated, nil
}

func (w *sftpWindow) enableDirectoryTree(side int, location string) {
	if side < 0 || side > 1 {
		return
	}
	tree := &w.directoryTree[side]
	tree.enabled = true
	w.syncDirectoryTreeToPath(side == 0, location)
	w.invalidate()
}

func (w *sftpWindow) clearDirectoryTreeRequests() {
	for side := range 2 {
		tree := &w.directoryTree[side]
		tree.generation++
		clear(tree.requests)
		for _, node := range tree.nodes {
			if node.loading {
				node.loading = false
			}
		}
	}
}

// Keep node identities and expansion while forgetting readings made before a
// mutation or an explicit refresh. Collapsed branches stay lazy.
func (w *sftpWindow) invalidateDirectoryTree(local bool) {
	tree := &w.directoryTree[sideIndex(local)]
	tree.generation++
	clear(tree.requests)
	for _, node := range tree.nodes {
		node.loaded, node.loading = false, false
		// The old reading is what failed, not the folder: a fresh read decides.
		node.err = ""
		node.requestID++
	}
}

func (w *sftpWindow) loadExpandedDirectoryTree(local bool) {
	side := sideIndex(local)
	tree := &w.directoryTree[side]
	if !tree.enabled || w.closed || len(tree.requests) != 0 {
		return
	}
	// Refresh one branch at a time. Its result advances the next branch, leaving
	// the worker's bounded queue available for navigation and other user actions.
	for _, node := range tree.nodes {
		if node.loading {
			return
		}
	}
	var load func(*sftpTreeNode) bool
	load = func(node *sftpTreeNode) bool {
		if !node.expanded {
			return false
		}
		if !node.loaded {
			reveal := tree.revealSelected
			w.loadDirectoryTreeNode(side, node)
			tree.revealSelected = reveal
			return true
		}
		for _, child := range node.children {
			if load(child) {
				return true
			}
		}
		return false
	}
	for _, root := range tree.roots {
		if load(root) {
			return
		}
	}
}

func (w *sftpWindow) loadDirectoryTreeNode(side int, node *sftpTreeNode) {
	if node == nil || node.loaded || node.loading {
		return
	}
	tree := &w.directoryTree[side]
	node.loading, node.err = true, ""
	tree.revealSelected = true
	if side == 0 {
		generation := tree.generation
		node.requestID++
		requestID := node.requestID
		directory := node.path
		go func() {
			children, truncated, err := readLocalDirectoryTreeDirectories(directory)
			w.owner.aiPost(func(*State) {
				w.applyLocalDirectoryTreeResult(tree, node, generation, requestID, directory, children, truncated, err)
			})
		}()
		return
	}
	if w.view.worker == nil {
		node.loading = false
		node.err = w.owner.messages.SFTPUnavailable
		return
	}
	tree.requestID++
	if tree.requests == nil {
		tree.requests = make(map[uint64]string)
	}
	id := sftpDirectoryTreeRequestBit | tree.requestID
	if !w.view.worker.PrefetchWithID(node.path, id) {
		node.loading = false
		node.err = w.owner.messages.SFTPUnavailable
		return
	}
	node.requestID = id
	tree.requests[id] = node.path
}

func (w *sftpWindow) observeDirectoryTreeListing(local bool, directory string, entries []sftpclient.Entry) {
	if w == nil {
		return
	}
	tree := &w.directoryTree[sideIndex(local)]
	if !tree.enabled {
		return
	}
	// The panel can name a local folder by an 8.3 alias while the node holds
	// the long name its listing recorded; resolve it as navigation does.
	node := directoryTreeResolveNode(tree, local, directory)
	if node != nil {
		cancelDirectoryTreeRead(tree, local, node)
		w.setDirectoryTreeChildren(tree, local, node, entries, len(entries) > maxDirectoryTreeChildren)
	}
	w.loadExpandedDirectoryTree(local)
	w.invalidate()
}

// acceptDirectoryTreeResult consumes only the background listings started by
// a tree disclosure. Other prefetches continue through the existing listing
// cache unchanged.
func (w *sftpWindow) acceptDirectoryTreeResult(result sftpclient.Result) bool {
	if w == nil || result.Operation != sftpclient.OperationList || result.ListID == 0 {
		return false
	}
	tree := &w.directoryTree[1]
	directory, ok := tree.requests[result.ListID]
	if !ok || !sameDirectoryTreePath(false, directory, result.Path) {
		return false
	}
	node := tree.nodes[directoryTreePathKey(false, result.Path)]
	if node == nil {
		delete(tree.requests, result.ListID)
		return true
	}
	if result.Err != nil {
		node.loading = false
		node.loaded = true
		node.err = result.Err.Error()
		delete(tree.requests, result.ListID)
	} else {
		if result.LinksPending && !result.FollowUp {
			return true
		}
		w.setDirectoryTreeChildren(tree, false, node, result.Entries, len(result.Entries) > maxDirectoryTreeChildren)
		delete(tree.requests, result.ListID)
		w.syncDirectoryTreeAfterBackgroundLoad(false)
	}
	w.loadExpandedDirectoryTree(false)
	w.invalidate()
	return true
}

func (w *sftpWindow) applyLocalDirectoryTreeResult(tree *sftpDirectoryTree, node *sftpTreeNode, generation, requestID uint64, directory string, children []sftpclient.Entry, truncated bool, err error) {
	if w.closed || tree.generation != generation || node.requestID != requestID {
		return
	}
	// The map lookup is not enough: a refresh can remove this path and create a
	// new node with the same name before an old local read returns. The pointer
	// check keeps that stale result away from the replacement node.
	if tree.nodes[directoryTreePathKey(true, directory)] != node {
		return
	}
	node.loading = false
	if err != nil {
		node.err = err.Error()
		node.loaded = true
	} else {
		w.setDirectoryTreeChildren(tree, true, node, children, truncated)
	}
	w.syncDirectoryTreeAfterBackgroundLoad(true)
	w.loadExpandedDirectoryTree(true)
	w.invalidate()
}

func (w *sftpWindow) setDirectoryTreeChildren(tree *sftpDirectoryTree, local bool, node *sftpTreeNode, entries []sftpclient.Entry, truncated bool) {
	existing := make(map[string]*sftpTreeNode, len(node.children))
	for _, child := range node.children {
		existing[directoryTreePathKey(local, child.path)] = child
	}
	directories := directoryEntryDirectories(entries)
	children := make([]*sftpTreeNode, 0, len(directories))
	retained := make(map[string]struct{}, len(directories))
	for _, entry := range directories {
		location := path.Join(node.path, entry.Name)
		if local {
			location = filepath.Join(node.path, entry.Name)
		}
		key := directoryTreePathKey(local, location)
		child := existing[key]
		if child == nil {
			child = &sftpTreeNode{path: location}
		}
		child.name = w.folder(local).displayFilename(entry.Name)
		tree.nodes[key] = child
		children = append(children, child)
		retained[key] = struct{}{}
	}
	for _, child := range node.children {
		key := directoryTreePathKey(local, child.path)
		if _, ok := retained[key]; ok {
			continue
		}
		if _, selected := directoryTreeRelativeParts(local, child.path, tree.selectedPath); selected {
			tree.selectedPath = node.path
			tree.revealSelected = true
		}
		removeDirectoryTreeSubtree(tree, local, child)
	}
	node.children = children
	node.loaded = true
	node.loading = false
	node.err = ""
	node.truncated = truncated
}

// Only unfinished navigation follows background reads. Refreshing an already
// displayed folder must keep the user's collapsed branches and tree selection.
func (w *sftpWindow) syncDirectoryTreeAfterBackgroundLoad(local bool) {
	current := w.folder(local).path
	tree := &w.directoryTree[sideIndex(local)]
	if tree.followPath == "" {
		return
	}
	if current == "" || !sameDirectoryTreeLocation(local, tree.selectedPath, current) || !sameDirectoryTreeLocation(local, tree.followPath, current) {
		tree.followPath = ""
		return
	}
	w.syncDirectoryTreeToPath(local, current)
}

func (w *sftpWindow) syncDirectoryTreeToPath(local bool, location string) {
	side := sideIndex(local)
	tree := &w.directoryTree[side]
	if !tree.enabled || location == "" {
		return
	}
	tree.followPath = ""
	location = cleanDirectoryTreePath(local, location)
	rootPath := directoryTreeRoot(local, location)
	if tree.rootPath == "" || !sameDirectoryTreePath(local, tree.rootPath, rootPath) {
		tree.generation++
		tree.rootPath = rootPath
		root := &sftpTreeNode{path: rootPath, name: directoryTreeRootLabel(rootPath)}
		tree.nextKey++
		root.key = tree.nextKey
		tree.roots = []*sftpTreeNode{root}
		tree.nodes = map[string]*sftpTreeNode{directoryTreePathKey(local, rootPath): root}
		tree.requests = make(map[uint64]string)
	}
	tree.selectedPath = location
	tree.revealSelected = true
	if len(tree.roots) == 0 {
		return
	}
	root := tree.roots[0]
	root.expanded = true
	parts, inside := directoryTreeRelativeParts(local, root.path, location)
	if !inside {
		return
	}
	node := root
	for _, part := range parts {
		if !node.loaded {
			tree.followPath = location
			w.loadDirectoryTreeNode(side, node)
			return
		}
		node.expanded = true
		nextPath := part
		if local {
			nextPath = filepath.Join(node.path, part)
		} else {
			nextPath = path.Join(node.path, part)
		}
		next := directoryTreeChild(tree, local, node, nextPath)
		if next == nil {
			return
		}
		node = next
	}
	node.expanded = true
	if local && !sameDirectoryTreePath(true, node.path, location) {
		target, targetErr := os.Lstat(location)
		actual, actualErr := os.Lstat(node.path)
		if targetErr == nil && actualErr == nil && os.SameFile(target, actual) {
			// Keep selection and reveal logic keyed to the node's canonical
			// long path rather than the caller's short-path alias.
			location = node.path
			tree.selectedPath = node.path
		}
	}
	if sameDirectoryTreePath(local, node.path, location) && !node.loaded {
		folder := w.folder(local)
		if sameDirectoryTreeLocation(local, folder.path, location) {
			entries := make([]sftpclient.Entry, len(folder.allRows))
			for index := range folder.allRows {
				entries[index] = folder.allRows[index].entry
			}
			cancelDirectoryTreeRead(tree, local, node)
			w.setDirectoryTreeChildren(tree, local, node, entries, false)
		}
	}
}

func (w *sftpWindow) flattenDirectoryTree(side int) []sftpTreeVisibleRow {
	tree := &w.directoryTree[side]
	tree.visible = tree.visible[:0]
	var appendNode func(*sftpTreeNode, uint8)
	appendNode = func(node *sftpTreeNode, depth uint8) {
		if node == nil || depth > maxDirectoryTreeDepth {
			return
		}
		if node.key == 0 {
			tree.nextKey++
			node.key = tree.nextKey
		}
		tree.visible = append(tree.visible, sftpTreeVisibleRow{node: node, depth: depth})
		if !node.expanded {
			return
		}
		for _, child := range node.children {
			appendNode(child, depth+1)
		}
	}
	for _, root := range tree.roots {
		appendNode(root, 0)
	}
	return tree.visible
}
