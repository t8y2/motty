package workbench

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

type sftpPaneKind uint8

const (
	sftpPaneLocal sftpPaneKind = iota
	sftpPaneRemote
)

type sftpPaneViewMode uint8

const (
	sftpPaneEmpty sftpPaneViewMode = iota
	sftpPaneSelectHost
	sftpPaneTabs
)

const (
	sftpSubtabStripHeight = float32(34)
	sftpPickerGroupAll    = ""
	sftpPickerGroupConn   = "__connected__"
)

var (
	sftpPaneSelectHostBtn       = [2]gfx.ID{tree.ID(sftpWindowLocal, "select-host"), tree.ID(sftpWindowRemote, "select-host")}
	sftpPaneOpenLocalBtn        = [2]gfx.ID{tree.ID(sftpWindowLocal, "open-local"), tree.ID(sftpWindowRemote, "open-local")}
	sftpPanePickerBack          = [2]gfx.ID{tree.ID(sftpWindowLocal, "picker-back"), tree.ID(sftpWindowRemote, "picker-back")}
	sftpPanePickerLocal         = [2]gfx.ID{tree.ID(sftpWindowLocal, "picker-local"), tree.ID(sftpWindowRemote, "picker-local")}
	sftpPanePickerSearch        = [2]gfx.ID{tree.ID(sftpWindowLocal, "picker-search"), tree.ID(sftpWindowRemote, "picker-search")}
	sftpPanePickerGroupHits     = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("picker-groups")), tree.Sub(sftpWindowRemote, tree.Name("picker-groups"))}
	sftpPanePickerHostHits      = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("picker-hosts")), tree.Sub(sftpWindowRemote, tree.Name("picker-hosts"))}
	sftpPaneSubtabHits          = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("subtabs")), tree.Sub(sftpWindowRemote, tree.Name("subtabs"))}
	sftpPaneSubtabCloseHits     = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("subtab-close")), tree.Sub(sftpWindowRemote, tree.Name("subtab-close"))}
	sftpPaneSubtabAdd           = [2]gfx.ID{tree.ID(sftpWindowLocal, "subtab-add"), tree.ID(sftpWindowRemote, "subtab-add")}
	sftpPaneSubtabOverflow      = [2]gfx.ID{tree.ID(sftpWindowLocal, "subtab-overflow"), tree.ID(sftpWindowRemote, "subtab-overflow")}
	sftpPaneSubtabMenuScope     = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("subtab-menu")), tree.Sub(sftpWindowRemote, tree.Name("subtab-menu"))}
	sftpPaneSubtabMenuCard      = [2]gfx.ID{tree.ID(sftpWindowLocal, "subtab-menu-card"), tree.ID(sftpWindowRemote, "subtab-menu-card")}
	sftpPaneSubtabMenuHits      = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("subtab-menu-item")), tree.Sub(sftpWindowRemote, tree.Name("subtab-menu-item"))}
	sftpPaneSubtabMenuCloseHits = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("subtab-menu-close")), tree.Sub(sftpWindowRemote, tree.Name("subtab-menu-close"))}
	sftpPaneConnectClose        = [2]gfx.ID{tree.ID(sftpWindowLocal, "connect-close"), tree.ID(sftpWindowRemote, "connect-close")}
	sftpPaneConnectRetry        = [2]gfx.ID{tree.ID(sftpWindowLocal, "connect-retry"), tree.ID(sftpWindowRemote, "connect-retry")}
	sftpPaneConnectAuth         = [2]gfx.ID{tree.ID(sftpWindowLocal, "connect-auth"), tree.ID(sftpWindowRemote, "connect-auth")}
	sftpPaneConnectStart        = [2]gfx.ID{tree.ID(sftpWindowLocal, "connect-start"), tree.ID(sftpWindowRemote, "connect-start")}
	sftpPaneContainer           = [2]gfx.ID{tree.ID(sftpWindowLocal, "container"), tree.ID(sftpWindowRemote, "container")}
	sftpPaneSudoMode            = [2]gfx.ID{tree.ID(sftpWindowLocal, "sudo-mode"), tree.ID(sftpWindowRemote, "sudo-mode")}
	sftpPanePlacesList          = [2]gfx.ID{tree.ID(sftpWindowLocal, "places-list"), tree.ID(sftpWindowRemote, "places-list")}
	sftpPanePlacesStar          = [2]gfx.ID{tree.ID(sftpWindowLocal, "places-star"), tree.ID(sftpWindowRemote, "places-star")}
	sftpPanePlacesCopy          = [2]gfx.ID{tree.ID(sftpWindowLocal, "places-copy"), tree.ID(sftpWindowRemote, "places-copy")}
	sftpPaneTransferBtn         = [2]gfx.ID{tree.ID(sftpWindowLocal, "transfer-btn"), tree.ID(sftpWindowRemote, "transfer-btn")}
)

// sftpSubtabDrag tracks pointer drag-to-reorder (and cross-pane move) of a
// pane sub-tab, mirroring top-bar session tab drag behavior.
type sftpSubtabDrag struct {
	armed     bool
	active    bool
	side      int
	crossSide int
	tabID     uint64
	startX    float32
	startY    float32
	atX       float32
	atY       float32
	grabX     float32
	width     float32
	rectY     float32
	rectH     float32
	moved     bool
}

// sftpSubtabBox tracks the laid-out rect and painted parts (host/OS badge and
// connection status light) of a pane sub-tab, aligning its appearance with
// top-bar session tabs and supporting drag-and-drop onto any sub-tab header.
type sftpSubtabBox struct {
	tabID      uint64
	box        ui.Box
	badge      ui.Box
	title      ui.Box
	light      ui.Box
	editing    bool
	background gfx.Color
	host       Host
	showLight  bool
	lightKind  lightKind
	lightColor gfx.Color
}

type sftpPickerBadge struct {
	host       Host
	box        ui.Box
	background gfx.Color
}

// sftpHostPicker holds inline host-selection state for one pane of the workspace.
type sftpHostPicker struct {
	searchEditor text.Editor
	searchInput  app.TextInput
	searchField  ui.Field
	searchBound  bool
	groupFilter  string
	groups       []string
	hosts        []Host
	badges       []sftpPickerBadge
	listClip     ui.Box
}

// sftpPaneTab represents one open local or remote file browser tab inside
// either the left (side 0) or right (side 1) pane of the pinned SFTP workspace.
type sftpPaneTab struct {
	id               uint64
	owner            *sftpWindow
	kind             sftpPaneKind
	hostID           uint32
	session          Session
	ownsConnection   bool
	sourceSessionID  uint32
	sourceConn       Connection
	boundConn        Connection
	view             *sftpView
	hostView         *sftpView // the host's own view, kept while a container is shown
	container        *sftpContainerLocation
	containers       map[string]*sftpContainerLocation
	directoryTree    sftpDirectoryTree
	sort             sftpWindowSort
	selection        sftpWindowSelection
	offset           float32
	offsetSynced     float32
	shownPath        string
	pendingLocal     string
	localRefresh     bool
	localCopySeq     uint64
	localCopies      map[uint64]context.CancelFunc
	initialPath      string
	customTitle      string
	locked           bool
	restoredPath     bool
	fromTerminalCwd  bool
	pendingConnect   bool
	pendingContainer *sftpPendingContainer
	closed           bool
	closedSignal     atomic.Bool
}

// sftpPendingContainer stores the container a tab should open in once its
// pending connection is established.
type sftpPendingContainer struct {
	id, name, path string
	engine         sftpContainerEngine
}

type sftpWorkspacePane struct {
	mode                 sftpPaneViewMode
	tabs                 []*sftpPaneTab
	activeTabID          uint64
	picker               sftpHostPicker
	subtabs              []sftpSubtabBox
	subtabStrip          ui.Box
	subtabClip           ui.Box
	subtabOverflowAnchor ui.Box
	subtabScroll         float32
	subtabMaxScroll      float32
	subtabEnsureActive   bool
	subtabEnsureTabID    uint64
	subtabOverflow       bool
	subtabMenuOpen       bool
	subtabMenuPinned     bool
	subtabMenuRect       gfx.Rect
}

type savedSFTPPaneTab struct {
	Kind   string `json:"kind"`
	HostID uint32 `json:"host_id,omitempty"`
	Path   string `json:"path,omitempty"`
	Title  string `json:"title,omitempty"`
	Locked bool   `json:"locked,omitempty"`
}

type savedSFTPWorkspacePane struct {
	Tabs        []savedSFTPPaneTab `json:"tabs"`
	ActiveIndex int                `json:"active_index,omitempty"`
}

type savedSFTPWorkspace struct {
	Initialized           bool                      `json:"initialized"`
	SplitRatio            float32                   `json:"split_ratio,omitempty"`
	TransferDockHeight    float32                   `json:"transfer_dock_height,omitempty"`
	TransferDockCollapsed bool                      `json:"transfer_dock_collapsed,omitempty"`
	Panes                 [2]savedSFTPWorkspacePane `json:"panes"`
}

func (tab *sftpPaneTab) isLocal() bool {
	return tab != nil && tab.kind == sftpPaneLocal
}

func (tab *sftpPaneTab) folder() *sftpFolder {
	if tab == nil || tab.view == nil {
		return nil
	}
	if tab.isLocal() {
		return &tab.view.lfolder
	}
	return &tab.view.sftpFolder
}

func (tab *sftpPaneTab) connected() bool {
	if tab == nil || tab.closed {
		return false
	}
	if tab.isLocal() {
		return true
	}
	return tab.session.conn != nil && tab.session.conn.Status().Phase == sshconn.PhaseConnected
}

func (tab *sftpPaneTab) ready() bool {
	if tab == nil || tab.closed || tab.view == nil {
		return false
	}
	if tab.isLocal() {
		return true
	}
	return !tab.pendingConnect && tab.view.worker != nil
}

func (tab *sftpPaneTab) connecting() bool {
	if tab == nil || tab.closed || tab.isLocal() || tab.pendingConnect {
		return false
	}
	return tab.session.phase == sshconn.PhaseConnecting || isPromptPhase(tab.session.phase)
}

func (tab *sftpPaneTab) canReconnectOwned() bool {
	return tab != nil && !tab.isLocal() && tab.ownsConnection && !tab.closed && !tab.connected() &&
		(tab.session.phase == sshconn.PhaseClosed || tab.session.phase == sshconn.PhaseFailed)
}

func (tab *sftpPaneTab) defaultTitle() string {
	if tab == nil {
		return ""
	}
	if tab.isLocal() {
		if tab.owner != nil && tab.owner.owner != nil {
			return tab.owner.owner.messages.SFTPWindow.Local
		}
		return "Local"
	}
	if tab.container != nil {
		name := tab.container.name
		if name == "" {
			name = tab.container.id
		}
		host := tab.session.Title
		if host == "" {
			host = tab.session.Address
		}
		if host == "" {
			return name
		}
		return host + " / " + name
	}
	if tab.session.Title != "" {
		return tab.session.Title
	}
	return tab.session.Address
}

func (tab *sftpPaneTab) title() string {
	if tab == nil {
		return ""
	}
	if tab.customTitle != "" {
		return tab.customTitle
	}
	return tab.defaultTitle()
}

func (tab *sftpPaneTab) currentDirectory() string {
	if tab == nil {
		return ""
	}
	if folder := tab.folder(); folder != nil && folder.path != "" {
		return folder.path
	}
	return tab.initialPath
}

// hostDirectory is the folder the tab shows on the host itself, which is where a
// copy of a tab that is inside a container belongs.
func (tab *sftpPaneTab) hostDirectory() string {
	if tab == nil || tab.hostView == nil {
		return ""
	}
	if tab.hostView.sftpFolder.path != "" {
		return tab.hostView.sftpFolder.path
	}
	return tab.hostView.restorePath
}

func (tab *sftpPaneTab) address() string {
	if tab == nil {
		return ""
	}
	if tab.isLocal() {
		if folder := tab.folder(); folder != nil {
			return folder.path
		}
		return ""
	}
	return tab.session.Address
}

func (tab *sftpPaneTab) hasWork() bool {
	if tab == nil || tab.closed || tab.view == nil || tab.owner == nil || tab.owner.owner == nil {
		return false
	}
	state := tab.owner.owner
	for _, view := range tab.locationViews() {
		if view.extracting {
			return true
		}
		if state.edits.opening.active && (state.edits.opening.originTab == tab || state.edits.opening.view == view) {
			return true
		}
		for i := range state.edits.list {
			if state.edits.list[i].originTab == tab || state.edits.list[i].view == view {
				return true
			}
		}
		if len(view.outgoingCopies) > 0 {
			return true
		}
		if view.worker != nil && sftpTransfersActive(view.worker.Transfers(nil)) {
			return true
		}
	}
	return false
}

func (w *sftpWindow) activeTabOn(side int) *sftpPaneTab {
	if w == nil || side < 0 || side > 1 {
		return nil
	}
	pane := &w.panes[side]
	for _, tab := range pane.tabs {
		if tab != nil && !tab.closed && tab.id == pane.activeTabID {
			return tab
		}
	}
	for _, tab := range pane.tabs {
		if tab != nil && !tab.closed {
			pane.activeTabID = tab.id
			return tab
		}
	}
	return nil
}

// visibleTabOn returns the active tab of side only while that pane is displaying
// its tabs (not empty and not showing the inline host picker).
func (w *sftpWindow) visibleTabOn(side int) *sftpPaneTab {
	if w == nil || side < 0 || side > 1 || w.panes[side].mode != sftpPaneTabs {
		return nil
	}
	return w.activeTabOn(side)
}

func (w *sftpWindow) findTabByID(id uint64) (*sftpPaneTab, int) {
	if w == nil || id == 0 {
		return nil, -1
	}
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab != nil && !tab.closed && tab.id == id {
				return tab, side
			}
		}
	}
	return nil, -1
}

func (w *sftpWindow) sideOfTab(target *sftpPaneTab) (int, bool) {
	if w == nil || target == nil {
		return -1, false
	}
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab == target {
				return side, true
			}
		}
	}
	return -1, false
}

func (w *sftpWindow) allTabs() []*sftpPaneTab {
	if w == nil {
		return nil
	}
	total := len(w.panes[0].tabs) + len(w.panes[1].tabs)
	out := make([]*sftpPaneTab, 0, total)
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab != nil && !tab.closed {
				out = append(out, tab)
			}
		}
	}
	return out
}

func (w *sftpWindow) totalTabCount() int {
	if w == nil {
		return 0
	}
	count := 0
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab != nil && !tab.closed {
				count++
			}
		}
	}
	return count
}

func (w *sftpWindow) activeSideTab() *sftpPaneTab {
	if w == nil {
		return nil
	}
	if tab := w.visibleTabOn(w.activeSide); tab != nil {
		return tab
	}
	return w.visibleTabOn(1 - w.activeSide)
}

func (w *sftpWindow) setActiveSide(side int) {
	if w == nil || side < 0 || side > 1 {
		return
	}
	w.activeSide = side
	if tab := w.activeTabOn(side); tab != nil && tab.view != nil {
		tab.view.local = tab.isLocal()
	}
}

func (w *sftpWindow) sideFolder(side int) *sftpFolder {
	if tab := w.visibleTabOn(side); tab != nil {
		return tab.folder()
	}
	return nil
}

func (w *sftpWindow) sideView(side int) *sftpView {
	if tab := w.visibleTabOn(side); tab != nil {
		return tab.view
	}
	return nil
}

func (w *sftpWindow) sideTree(side int) *sftpDirectoryTree {
	if tab := w.visibleTabOn(side); tab != nil {
		return &tab.directoryTree
	}
	return nil
}

func (w *sftpWindow) sideSelection(side int) sftpWindowSelection {
	tab := w.visibleTabOn(side)
	if tab == nil {
		return sftpWindowSelection{}
	}
	folder := tab.folder()
	if folder == nil {
		return sftpWindowSelection{}
	}
	cache := &tab.selection
	if !cache.valid {
		cache.count, cache.index = 0, -1
		cache.hasDirectory = false
		for i := range folder.rows {
			if folder.rows[i].selected {
				cache.count++
				cache.index = i
				cache.hasDirectory = cache.hasDirectory || folder.rows[i].entry.IsDir()
			}
		}
		cache.valid = true
	}
	return *cache
}

func (w *sftpWindow) markSideSelectionChanged(side int) {
	if tab := w.activeTabOn(side); tab != nil {
		tab.selection.valid = false
	}
}

func (w *sftpWindow) markTabSelectionChanged(tab *sftpPaneTab) {
	if tab != nil {
		tab.selection.valid = false
	}
}

func (w *sftpWindow) sideReady(side int) bool {
	tab := w.visibleTabOn(side)
	return tab != nil && tab.ready()
}

func (w *sftpWindow) sideBusy(side int) bool {
	tab := w.visibleTabOn(side)
	if tab == nil || tab.view == nil {
		return true
	}
	if tab.isLocal() {
		return tab.pendingLocal != "" || tab.view.localBusy
	}
	return tab.view.busy || !tab.connected()
}

func (w *sftpWindow) sideNavigationBusy(side int) bool {
	if w.browse.pending != nil {
		return true
	}
	tab := w.visibleTabOn(side)
	if tab == nil || tab.view == nil {
		return true
	}
	if tab.isLocal() {
		return tab.pendingLocal != ""
	}
	return tab.view.busy
}

func (w *sftpWindow) anyModalOpen() bool {
	if w == nil {
		return false
	}
	if w.fileProperties.open || w.closeConfirm || w.sudoSFTPOpen || w.externalConflict != 0 || w.transferConflictOpen() {
		return true
	}
	for _, tab := range w.allTabs() {
		if tab.view != nil && (tab.view.dialog != sftpDialogNone || tab.view.bookmark.open) {
			return true
		}
	}
	return false
}

func (w *sftpWindow) openDialogTab() *sftpPaneTab {
	if w == nil {
		return nil
	}
	for _, side := range [...]int{w.activeSide, 1 - w.activeSide} {
		if tab := w.visibleTabOn(side); tab != nil && tab.view != nil && tab.view.dialog != sftpDialogNone {
			return tab
		}
	}
	for _, tab := range w.allTabs() {
		if tab.view != nil && tab.view.dialog != sftpDialogNone {
			return tab
		}
	}
	return nil
}

func (w *sftpWindow) openBookmarkTab() *sftpPaneTab {
	if w == nil {
		return nil
	}
	for _, side := range [...]int{w.activeSide, 1 - w.activeSide} {
		if tab := w.visibleTabOn(side); tab != nil && tab.view != nil && tab.view.bookmark.open {
			return tab
		}
	}
	for _, tab := range w.allTabs() {
		if tab.view != nil && tab.view.bookmark.open {
			return tab
		}
	}
	return nil
}

func (w *sftpWindow) openPlacesMenuTab() (*sftpPaneTab, int) {
	if w == nil {
		return nil, -1
	}
	for side := range 2 {
		if tab := w.visibleTabOn(side); tab != nil && tab.view != nil && tab.view.bookmarksOpen {
			return tab, side
		}
	}
	return nil, -1
}

// ensureSFTPWorkspace returns the singleton SFTP workspace hosted in the pinned
// top SFTP tab, creating it on first use.
func (state *State) ensureSFTPWorkspace() *sftpWindow {
	if state.sftpWorkspace != nil && !state.sftpWorkspace.closed {
		return state.sftpWorkspace
	}
	w := &sftpWindow{
		owner:      state,
		wakeMain:   state.options.Invalidate,
		notices:    fileNotices{mount: sftpWindowHits},
		activeSide: 0,
		language:   state.language,
		pal:        state.pal,
	}
	w.ui.split = ui.SplitterState{Ratio: .5}
	state.sftpWorkspace = w
	return w
}

// ensureSFTPWorkspaceInitialized applies the first-open default (Left = Local,
// Right = Empty) once when no prior persisted layout exists.
func (state *State) ensureSFTPWorkspaceInitialized() *sftpWindow {
	w := state.ensureSFTPWorkspace()
	if state.sftpWorkspaceInitialized {
		return w
	}
	state.sftpWorkspaceInitialized = true
	w.openLocalTab(0, state.localSideStart(), false)
	w.panes[1].mode = sftpPaneEmpty
	w.activeSide = 0
	state.save()
	return w
}

// ensureSFTPWorkspaceOnEntry ensures the dual-pane workspace is initialized
// and, whenever the user enters an empty workspace (first open or re-entry
// after closing every sub-tab), automatically opens a Local tab in the left
// pane without disturbing any existing tabs.
func (state *State) ensureSFTPWorkspaceOnEntry(persist bool) *sftpWindow {
	w := state.ensureSFTPWorkspaceInitialized()
	if w.totalTabCount() == 0 {
		w.openLocalTab(0, state.localSideStart(), false)
		w.panes[1].mode = sftpPaneEmpty
		w.activeSide = 0
		state.chrome.geometry.valid = false
		if persist {
			state.save()
		}
	}
	return w
}

// presentSFTPWorkspace displays the SFTP workspace in its detached window when
// requested (falling back to the main window if opening the window fails), or
// reveals and activates the pinned tab in the main window.
func (state *State) presentSFTPWorkspace(useWindow bool) {
	if useWindow && state.detachSFTPWorkspaceAt(nil) {
		return
	}
	state.revealPinnedSFTPTab()
	changed := state.activeSection != sectionSFTP
	state.setActiveSection(sectionSFTP)
	if w := state.sftpWorkspace; w != nil && !w.closed && changed && state.modal == modalNone {
		w.activate()
	}
}

// openPinnedSFTPTab activates the SFTP workspace, routing to its detached
// window if already popped out or configured to open in a separate window.
func (state *State) openPinnedSFTPTab() {
	if !state.sftpManagersAvailable() {
		return
	}
	if state.sftpWorkspaceDetached() {
		state.ensureSFTPWorkspaceOnEntry(true)
		win := state.sftpWorkspace.detachedWindow.Load()
		win.Show()
		win.Invalidate()
		return
	}
	if state.moduleDefaultDetached(moduleSFTPWorkspace) &&
		shouldOpenFileTransferWindow(state.sftpPinnedTab, state.windowTabCount(), state.sftpWorkspaceDetached(), fileTransferByUser) {
		if state.detachSFTPWorkspaceAt(nil) {
			return
		}
	}
	state.openPinnedSFTPTabInMain()
}

// openPinnedSFTPTabInMain switches to the pinned top SFTP tab inside the main
// window, initializing the first-open layout if needed and activating any
// restored active remote tab.
func (state *State) openPinnedSFTPTabInMain() {
	if !state.sftpManagersAvailable() {
		return
	}
	w := state.ensureSFTPWorkspaceOnEntry(false)
	state.revealPinnedSFTPTab()
	changed := state.activeSection != sectionSFTP
	state.clearBroadcast()
	state.setActiveSection(sectionSFTP)
	for side := range 2 {
		if tab := w.visibleTabOn(side); tab != nil && tab.pendingConnect {
			w.connectPendingTab(tab, false)
		}
	}
	if changed && state.modal == modalNone {
		w.activate()
	}
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// activeSessionHasSFTPTab reports whether the workspace already has a remote
// tab for the active session, using the same match as openSFTPWindow so a
// top-bar switch only focuses an existing tab and never resets manual browsing.
// Quick-connect hosts have host.ID == 0 and still match by sourceSessionID.
func (state *State) activeSessionHasSFTPTab() bool {
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session == nil {
		return false
	}
	tab, _ := state.sftpWorkspace.findOpenTabForSession(session)
	return tab != nil
}

// openFileTransferFromActiveSession routes an explicit "File transfer" action
// to the active connected server, opening or focusing its tab and moving it to
// the terminal's current directory. Callers suspend the active session's idle
// sidebar panel first, as every File transfer entry does.
func (state *State) openFileTransferFromActiveSession() bool {
	if state.terminalOnly || !state.sftpManagersAvailable() {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.conn == nil || !session.hasServer() || session.phase != sshconn.PhaseConnected {
		return false
	}
	state.openSFTPWindow(session)
	return true
}

// openSFTPFromCommandPalette opens the dual-pane SFTP workspace from the
// command palette even when the top-bar File transfer tab is hidden by default,
// routing to the active session when possible.
func (state *State) openSFTPFromCommandPalette() {
	if !state.sftpManagersAvailable() {
		return
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
		state.suspendIdleSFTP(session)
	}
	if state.openFileTransferFromActiveSession() {
		return
	}
	state.openPinnedSFTPTab()
}

func (w *sftpWindow) nextPaneTabID() uint64 {
	w.nextTabID++
	return w.nextTabID
}

func (w *sftpWindow) newLocalPaneTab(side int, initialPath string) *sftpPaneTab {
	state := w.owner
	order := sftpDefaultOrders[state.sftpDefaultSort]
	if initialPath == "" {
		initialPath = state.localSideStart()
	}
	tab := &sftpPaneTab{
		id:          w.nextPaneTabID(),
		owner:       w,
		kind:        sftpPaneLocal,
		sort:        order,
		initialPath: initialPath,
	}
	view := &sftpView{
		detached:  w,
		paneTab:   tab,
		local:     true,
		localOnly: true,
	}
	view.lfolder.showHidden = state.sftpLocalShowHidden
	view.lfolder.selected = -1
	view.selected = -1
	tab.view = view
	tab.session.files = view
	tab.directoryTree.enabled = state.sftpDirectoryTree
	return tab
}

func (w *sftpWindow) newRemotePaneTab(side int, source Session, ownsConnection bool, sourceSessionID uint32, initialPath string) *sftpPaneTab {
	state := w.owner
	order := sftpDefaultOrders[state.sftpDefaultSort]
	tab := &sftpPaneTab{
		id:              w.nextPaneTabID(),
		owner:           w,
		kind:            sftpPaneRemote,
		hostID:          source.HostID,
		ownsConnection:  ownsConnection,
		sourceSessionID: sourceSessionID,
		sourceConn:      source.conn,
		sort:            order,
		initialPath:     initialPath,
	}
	view := &sftpView{
		detached:  w,
		paneTab:   tab,
		local:     false,
		busy:      true,
		operation: sftpclient.OperationList,
	}
	view.startListingStatus(state.messages.SFTPLoading)
	view.sftpFolder.showHidden = state.sftpShowHidden
	view.lfolder.showHidden = state.sftpLocalShowHidden
	view.transferServer, view.transferAddress = source.Title, source.Address
	view.transferHost = transferHostFor(&source)
	view.selected, view.lfolder.selected = -1, -1
	tab.view = view
	tab.hostView = view
	tab.session = Session{
		ID:       source.ID,
		HostID:   source.HostID,
		Title:    source.Title,
		Address:  source.Address,
		host:     source.host,
		conn:     source.conn,
		endpoint: source.endpoint,
		phase:    source.phase,
		files:    view,
	}
	tab.session.inheritDialedSSHPolicy(&source)
	tab.directoryTree.enabled = state.sftpDirectoryTree
	return tab
}

func (w *sftpWindow) openLocalTab(side int, initialPath string, persist bool) *sftpPaneTab {
	if side < 0 || side > 1 {
		side = 0
	}
	tab := w.newLocalPaneTab(side, initialPath)
	pane := &w.panes[side]
	pane.tabs = append(pane.tabs, tab)
	pane.activeTabID = tab.id
	pane.subtabEnsureActive = true
	pane.mode = sftpPaneTabs
	w.activeSide = side
	w.browse.enabled, w.browse.pending = false, nil

	startDir := tab.initialPath
	if err := w.owner.listLocal(tab.view, startDir); err != nil {
		fallback := w.owner.localSideStart()
		if fallback != startDir {
			_ = w.owner.listLocal(tab.view, fallback)
			startDir = fallback
		}
	}
	if tab.directoryTree.enabled {
		w.enableDirectoryTreeForTab(tab, startDir)
	}
	if persist {
		w.owner.save()
	}
	w.invalidate()
	return tab
}

func (w *sftpWindow) openRemoteTabFromSession(side int, source *Session, persist bool) *sftpPaneTab {
	if source == nil {
		return nil
	}
	initialRemote := ""
	if source.files != nil {
		initialRemote = source.files.path
	}
	if source.files != nil && source.files.container && source.filesContainer != nil {
		return w.openRemoteTabFromSessionInContainer(side, source, persist)
	}
	fromTerminalCwd := false
	if directory, ok := w.owner.terminalStartupDirectory(source); ok {
		initialRemote = directory
		fromTerminalCwd = true
	}
	return w.openRemoteTabFromSessionAt(side, source, initialRemote, false, fromTerminalCwd, persist)
}

func sessionContainerDirectory(view *sftpView) string {
	if view == nil {
		return "/"
	}
	if directory := view.sftpFolder.path; directory != "" {
		return directory
	}
	if directory := view.restorePath; directory != "" {
		return directory
	}
	if directory := view.path; directory != "" {
		return directory
	}
	return "/"
}

func (w *sftpWindow) openRemoteTabFromSessionInContainer(side int, source *Session, persist bool) *sftpPaneTab {
	if source == nil || source.files == nil || source.filesContainer == nil {
		return nil
	}
	if side < 0 || side > 1 {
		side = 1
	}
	// The tab's host view is a host folder: the container's directory is what
	// the seeded container view starts in, and must not become the path the
	// host view (or a later Host Filesystem switch) lists.
	tab := w.newRemotePaneTab(side, *source, false, source.ID, "")
	w.seedTabContainer(tab, source.filesContainer, sessionContainerDirectory(source.files))
	pane := &w.panes[side]
	pane.tabs = append(pane.tabs, tab)
	pane.activeTabID = tab.id
	pane.subtabEnsureActive = true
	pane.mode = sftpPaneTabs
	w.activeSide = side
	w.browse.enabled, w.browse.pending = false, nil
	tab.startBrowser()
	if persist {
		w.owner.save()
	}
	w.invalidate()
	return tab
}

// seedTabContainer makes the tab start in the given container instead of the
// host's filesystem; startBrowser reads tab.container before opening a worker.
func (w *sftpWindow) seedTabContainer(tab *sftpPaneTab, sourceLocation *sftpContainerLocation, directory string) {
	if w == nil || tab == nil || sourceLocation == nil || tab.isLocal() || tab.view == nil {
		return
	}
	if tab.containers == nil {
		tab.containers = map[string]*sftpContainerLocation{}
	}
	location := &sftpContainerLocation{id: sourceLocation.id, name: sourceLocation.name, engine: sourceLocation.engine}
	view := w.newContainerView(tab, location)
	if directory != "" {
		view.restorePath = directory
	}
	location.view = view
	tab.containers[location.id] = location
	tab.container = location
	tab.view = view
	tab.session.files = view
}

func (w *sftpWindow) prepareTabContainer(tab *sftpPaneTab, sourceLocation *sftpContainerLocation, directory string) {
	if w == nil || tab == nil || sourceLocation == nil {
		return
	}
	if tab.containers == nil {
		tab.containers = map[string]*sftpContainerLocation{}
	}
	location := tab.containers[sourceLocation.id]
	if location == nil {
		location = &sftpContainerLocation{id: sourceLocation.id, name: sourceLocation.name, engine: sourceLocation.engine}
		tab.containers[location.id] = location
	} else {
		location.name, location.engine = sourceLocation.name, sourceLocation.engine
	}
	if location.view == nil {
		location.view = w.newContainerView(tab, location)
		if directory != "" {
			location.view.restorePath = directory
		}
	}
}

// showSessionContainerOnTab brings an already open tab to the container and
// directory the docked session file panel is showing.
func (w *sftpWindow) showSessionContainerOnTab(tab *sftpPaneTab, side int, source *Session) bool {
	if w == nil || tab == nil || source == nil || source.files == nil || !source.files.container || source.filesContainer == nil {
		return false
	}
	location := source.filesContainer
	directory := sessionContainerDirectory(source.files)
	sameContainer := tab.container != nil && tab.container.id == location.id && tab.view != nil && tab.view.container
	if !sameContainer {
		w.prepareTabContainer(tab, location, directory)
		if !w.switchTabContainer(tab, side, &sftpContainerTarget{id: location.id, name: location.name, engine: location.engine}) {
			return false
		}
	}
	if tab.view == nil || !tab.view.container || tab.container == nil || tab.container.id != location.id {
		return false
	}
	if tab.view.sftpFolder.path != directory {
		w.startBrowseNavigationForTab(tab, directory, sftpNavigationManual, 0)
	}
	w.invalidate()
	return true
}

func (w *sftpWindow) openRemoteTabFromSessionAt(side int, source *Session, initialRemote string, explicitPath, fromTerminalCwd, persist bool) *sftpPaneTab {
	if source == nil {
		return nil
	}
	if side < 0 || side > 1 {
		side = 1
	}
	tab := w.newRemotePaneTab(side, *source, false, source.ID, initialRemote)
	if explicitPath && initialRemote != "" {
		tab.restoredPath = true
	}
	tab.fromTerminalCwd = fromTerminalCwd && initialRemote != ""
	pane := &w.panes[side]
	pane.tabs = append(pane.tabs, tab)
	pane.activeTabID = tab.id
	pane.subtabEnsureActive = true
	pane.mode = sftpPaneTabs
	w.activeSide = side
	w.browse.enabled, w.browse.pending = false, nil
	tab.startBrowser()
	if persist {
		w.owner.save()
	}
	w.invalidate()
	return tab
}

func (w *sftpWindow) openRemoteTabFromHost(side int, host Host, initialPath string, persist bool) *sftpPaneTab {
	if !host.fileEndpoint() {
		return nil
	}
	if side < 0 || side > 1 {
		side = 1
	}
	state := w.owner
	// Reuse a live connected terminal session for the same host when available.
	// A link carrying its own one-time password authenticates on its own
	// connection instead of borrowing a session from another credential origin.
	if host.ID != 0 {
		if live := state.connectedFileSessionForHost(host); live != nil {
			if initialPath != "" {
				return w.openRemoteTabFromSessionAt(side, live, initialPath, true, false, persist)
			}
			return w.openRemoteTabFromSession(side, live, persist)
		}
	}
	sessionID := state.nextSessionID
	state.nextSessionID++
	source := Session{
		ID:      sessionID,
		HostID:  host.ID,
		Title:   host.Label,
		Address: state.sessionAddress(host),
		host:    host,
		phase:   sshconn.PhaseConnecting,
	}
	tab := w.newRemotePaneTab(side, source, true, 0, initialPath)
	if initialPath != "" {
		tab.restoredPath = true
	}
	pane := &w.panes[side]
	pane.tabs = append(pane.tabs, tab)
	pane.activeTabID = tab.id
	pane.subtabEnsureActive = true
	pane.mode = sftpPaneTabs
	w.activeSide = side
	w.browse.enabled, w.browse.pending = false, nil
	tab.connect()
	if persist {
		state.save()
	}
	w.invalidate()
	return tab
}

// A temporary launch can have a different file policy from the saved
// host it matched. Never borrow a less restricted transport for that host.
func (session *Session) matchesFileHost(host Host) bool {
	if session.HostID != host.ID || session.host.Protocol != host.Protocol || session.host.linkOrigin != host.linkOrigin {
		return false
	}
	if session.conn == nil {
		return session.host.interactiveOnly() == host.interactiveOnly() && session.host.InteractiveSFTP == host.InteractiveSFTP
	}
	return (session.interactiveOnly || session.deviceConsole) == host.interactiveOnly() && session.interactiveSFTP == host.InteractiveSFTP
}

func (state *State) connectedFileSessionForHost(host Host) *Session {
	if host.ID == 0 {
		return nil
	}
	if active, ok := state.sessionByIDPointer(state.activeSessionID); ok &&
		active.matchesFileHost(host) && active.hasServer() && active.conn != nil && active.conn.Status().Phase == sshconn.PhaseConnected {
		return active
	}
	for i := range state.sessions {
		s := &state.sessions[i]
		if s.matchesFileHost(host) && s.hasServer() && s.conn != nil && s.conn.Status().Phase == sshconn.PhaseConnected {
			return s
		}
	}
	return nil
}

func (w *sftpWindow) connectPendingTab(tab *sftpPaneTab, persist bool) {
	if tab == nil || tab.closed || tab.isLocal() || !tab.pendingConnect {
		return
	}
	tab.pendingConnect = false
	state := w.owner
	if tab.hostID != 0 {
		if live := state.connectedFileSessionForHost(tab.session.host); live != nil {
			tab.ownsConnection = false
			tab.sourceSessionID = live.ID
			tab.sourceConn = live.conn
			tab.session.ID = live.ID
			tab.session.conn = live.conn
			tab.session.phase = live.phase
			tab.session.endpoint = live.endpoint
			tab.session.host = live.host
			tab.session.inheritDialedSSHPolicy(live)
			tab.session.Title = live.Title
			tab.session.Address = live.Address
			tab.view.transferServer, tab.view.transferAddress = live.Title, live.Address
			tab.view.transferHost = transferHostFor(live)
			tab.startBrowser()
			if persist {
				state.save()
			}
			w.invalidate()
			return
		}
	}
	tab.connect()
	if persist {
		state.save()
	}
	w.invalidate()
}

// movePaneTabToSide transfers an existing open sub-tab from fromSide to toSide
// without interrupting its connection, directory tree, or active external edits.
func (w *sftpWindow) movePaneTabToSide(fromSide, toSide int, tabID uint64) bool {
	if w == nil || fromSide < 0 || fromSide > 1 || toSide < 0 || toSide > 1 || fromSide == toSide {
		return false
	}
	srcPane := &w.panes[fromSide]
	idx := -1
	for i, tab := range srcPane.tabs {
		if tab != nil && !tab.closed && tab.id == tabID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	tab := srcPane.tabs[idx]
	srcPane.tabs = append(srcPane.tabs[:idx], srcPane.tabs[idx+1:]...)
	if len(srcPane.tabs) == 0 {
		srcPane.activeTabID = 0
		srcPane.mode = sftpPaneEmpty
	} else if srcPane.activeTabID == tab.id {
		next := min(idx, len(srcPane.tabs)-1)
		srcPane.activeTabID = srcPane.tabs[next].id
		if srcPane.tabs[next].pendingConnect {
			w.connectPendingTab(srcPane.tabs[next], false)
		}
	}

	dstPane := &w.panes[toSide]
	dstPane.tabs = append(dstPane.tabs, tab)
	dstPane.activeTabID = tab.id
	dstPane.subtabEnsureActive = true
	dstPane.mode = sftpPaneTabs
	w.activeSide = toSide
	w.browse.enabled, w.browse.pending = false, nil
	if w.owner != nil {
		w.owner.save()
	}
	w.invalidate()
	return true
}

// promotePaneTabToFront moves tabID to index 0 of side's sub-tab strip and
// resets horizontal scroll so selecting a tab from the overflow popover always
// places it first and visibly active.
func (w *sftpWindow) promotePaneTabToFront(side int, tabID uint64) {
	if w == nil || side < 0 || side > 1 {
		return
	}
	pane := &w.panes[side]
	idx := -1
	for i, tab := range pane.tabs {
		if tab != nil && !tab.closed && tab.id == tabID {
			idx = i
			break
		}
	}
	if idx > 0 {
		chosen := pane.tabs[idx]
		copy(pane.tabs[1:idx+1], pane.tabs[0:idx])
		pane.tabs[0] = chosen
		if w.owner != nil {
			w.owner.save()
		}
	}
	pane.subtabScroll = 0
}

func (w *sftpWindow) selectPaneTab(side int, tabID uint64) {
	if w == nil || side < 0 || side > 1 {
		return
	}
	pane := &w.panes[side]
	var chosen *sftpPaneTab
	for _, tab := range pane.tabs {
		if tab != nil && !tab.closed && tab.id == tabID {
			chosen = tab
			break
		}
	}
	if chosen == nil {
		return
	}
	changed := pane.activeTabID != tabID || pane.mode != sftpPaneTabs
	w.closeContainerMenu()
	pane.activeTabID = tabID
	pane.subtabEnsureActive = true
	pane.mode = sftpPaneTabs
	w.activeSide = side
	if changed {
		w.cancelDrag()
		w.closeHeaderMenu()
		w.ui.menuOpen = false
		w.browse.enabled, w.browse.pending = false, nil
		if chosen.pendingConnect {
			w.connectPendingTab(chosen, false)
		}
		w.owner.save()
	}
	w.invalidate()
}

func (w *sftpWindow) openPaneHostPicker(side int) {
	if w == nil || side < 0 || side > 1 {
		return
	}
	w.clearTransientUI()
	w.activeSide = side
	pane := &w.panes[side]
	pane.mode = sftpPaneSelectHost
	pane.picker.searchEditor = *text.NewEditor("")
	pane.picker.groupFilter = sftpPickerGroupAll
	w.pendingFocus = sftpPanePickerSearch[side]
	w.invalidate()
}

func (w *sftpWindow) closePaneHostPicker(side int) {
	if w == nil || side < 0 || side > 1 {
		return
	}
	pane := &w.panes[side]
	if len(pane.tabs) > 0 {
		pane.mode = sftpPaneTabs
	} else {
		pane.mode = sftpPaneEmpty
	}
	w.invalidate()
}

func (w *sftpWindow) requestClosePaneTab(side int, tabID uint64) {
	tab, foundSide := w.findTabByID(tabID)
	if tab == nil || foundSide != side {
		return
	}
	if tab.hasWork() || tab.locked {
		m := w.owner.messages
		w.clearTransientUI()
		w.panes[side].activeTabID = tab.id
		w.panes[side].mode = sftpPaneTabs
		w.activeSide = side
		w.closingTab = tab
		w.closeConfirm = true
		if tab.hasWork() {
			w.closeConfirmTitle = m.SFTPWindow.CloseTitle
			w.closeConfirmDesc = m.SFTPWindow.CloseTabDescription
			w.closeConfirmAction = m.SFTPWindow.CloseTransfers
		} else {
			w.closeConfirmTitle = m.SFTPWindow.CloseLockedPaneTabTitle
			w.closeConfirmDesc = fmt.Sprintf(m.SFTPWindow.CloseLockedPaneTabDescriptionFmt, tab.title())
			w.closeConfirmAction = m.SFTPWindow.ClosePaneTab
		}
		w.allowClose = func() {
			w.clearCloseConfirm()
			w.removePaneTab(tab, true)
		}
		w.invalidate()
		return
	}
	w.removePaneTab(tab, true)
}

func (w *sftpWindow) removePaneTab(tab *sftpPaneTab, persist bool) {
	if tab == nil || w == nil {
		return
	}
	if w.subtabInline.tabID == tab.id {
		w.cancelSubtabInline()
	}
	if w.subtabContextMenu.open && w.subtabContextMenu.tabID == tab.id {
		w.closeSubtabContextMenu()
	}
	if w.containerMenu.open && w.containerMenu.tabID == tab.id {
		w.closeContainerMenu()
	}
	side, ok := w.sideOfTab(tab)
	if !ok {
		return
	}
	pane := &w.panes[side]
	index := slices.Index(pane.tabs, tab)
	if index >= 0 {
		pane.tabs = append(pane.tabs[:index], pane.tabs[index+1:]...)
	}
	if len(pane.tabs) == 0 {
		pane.activeTabID = 0
		pane.mode = sftpPaneEmpty
	} else if pane.activeTabID == tab.id {
		next := min(index, len(pane.tabs)-1)
		pane.activeTabID = pane.tabs[next].id
		if pane.tabs[next].pendingConnect {
			w.connectPendingTab(pane.tabs[next], false)
		}
	}
	if w.browse.enabled && (w.browse.tabIDs[0] == tab.id || w.browse.tabIDs[1] == tab.id) {
		w.browse.enabled, w.browse.pending = false, nil
	}
	tab.onClosed()
	if !tab.isLocal() && (tab.ownsConnection || tab.sourceSessionID != 0 || (tab.view != nil && len(tab.view.outgoingCopies) > 0)) {
		w.retired = append(w.retired, tab)
	}
	if w.owner != nil && !w.owner.pinnedSFTPTabVisible() {
		w.owner.chrome.geometry.valid = false
		w.owner.leaveHiddenPinnedSFTPTab()
	}
	if persist {
		w.owner.save()
	}
	w.invalidate()
}

func (tab *sftpPaneTab) startBrowser() {
	if tab != nil && !tab.closed && !tab.isLocal() && tab.connected() && tab.pendingContainer != nil && tab.view != nil && tab.view.worker == nil {
		pending := tab.pendingContainer
		tab.pendingContainer = nil
		tab.owner.seedTabContainer(tab, &sftpContainerLocation{id: pending.id, name: pending.name, engine: pending.engine}, pending.path)
	}
	if tab == nil || tab.closed || tab.isLocal() || tab.view == nil || tab.view.worker != nil || !tab.connected() {
		return
	}
	w := tab.owner
	state := w.owner
	if tab.container != nil && tab.container.view != nil {
		tab.view = tab.container.view
		tab.session.files = tab.view
		w.startContainerWorker(tab, tab.container)
		if tab.view.worker != nil {
			target := tab.view.sftpFolder.path
			if target == "" {
				target = tab.view.restorePath
			}
			if target == "" {
				target = "/"
			}
			state.listSFTP(tab.view, target)
		}
		w.invalidate()
		return
	}
	connection, mode := tab.session.conn, tab.session.host.Transfer
	tab.boundConn = connection
	if !tab.ownsConnection {
		tab.sourceConn = connection
	}
	tab.clearDirectoryTreeRequests()
	tab.view.startFileWorker(remoteFilesOpener(connection, mode), state.notifyForView(&tab.session, tab.view))
	tab.view.adoptSFTPFilenameEncoding(tab.session.host.Encoding)
	state.configureSFTPWorker(tab.view)
	remote := tab.initialPath
	host := tab.session.host
	_, remoteStart := hostStartupFolders(host)
	switch {
	case !tab.restoredPath && tab.fromTerminalCwd && remote != "":
		// An explicit transfer opened from a terminal starts in the shell's
		// current folder, ahead of the host's startup and last folders. If that
		// folder has since disappeared, fall back in the old order.
		state.listSFTPStartup(tab.view, remote,
			uniqueSFTPFallbacks(remoteStart, state.lastSFTPRemoteDir(host, tab.session.Address))...)
	case !tab.restoredPath && remoteStart != "":
		state.listSFTPStartup(tab.view, remoteStart, remote)
	case !tab.restoredPath && remote == "":
		if lastRemote := state.lastSFTPRemoteDir(host, tab.session.Address); lastRemote != "" {
			state.listSFTPStartup(tab.view, lastRemote, "")
		} else {
			state.listSFTP(tab.view, remote)
		}
	default:
		state.listSFTP(tab.view, remote)
	}
	if !tab.restoredPath {
		dir := localStartupFolder(host)
		if dir == "" {
			dir = state.lastSFTPLocalDir(host, tab.session.Address)
		}
		if dir != "" {
			if side, ok := w.sideOfTab(tab); ok {
				if other := w.visibleTabOn(1 - side); other != nil && other.isLocal() && other.folder() != nil {
					current := other.folder().path
					if current == "" {
						current = other.pendingLocal
					}
					if sameLocalFolder(current, state.localSideStart()) {
						_ = state.listLocal(other.view, dir)
					}
				}
			}
		}
	}
	if tab.directoryTree.enabled {
		w.enableDirectoryTreeForTab(tab, remote)
	}
	w.invalidate()
}

func (tab *sftpPaneTab) syncBorrowedConnection() {
	if tab == nil || tab.closed || tab.isLocal() || tab.ownsConnection || tab.owner == nil || tab.owner.owner == nil {
		return
	}
	state := tab.owner.owner
	source, ok := state.sessionByIDPointer(tab.sourceSessionID)
	if !ok {
		return
	}
	if source.conn != tab.sourceConn {
		tab.sourceConn = source.conn
		tab.session.conn = source.conn
		tab.session.phase = source.phase
		tab.session.endpoint = source.endpoint
		tab.session.inheritDialedSSHPolicy(source)
		tab.session.sudoCommands, tab.session.sudoPassword = false, ""
		tab.owner.clearPendingSudoSFTP()
		tab.owner.invalidate()
	}
	if tab.connected() && (tab.boundConn != tab.sourceConn || tab.view.worker == nil) {
		tab.reconnectBrowser(source)
	}
}

func (tab *sftpPaneTab) reconnectBrowser(source *Session) {
	if tab == nil || tab.closed || tab.isLocal() || source == nil || !tab.connected() {
		return
	}
	if tab.container != nil && tab.view == tab.container.view {
		tab.reconnectContainerBrowser(source)
		return
	}
	w := tab.owner
	state := w.owner
	prevAddress := tab.view.transferAddress
	if prevAddress == "" {
		prevAddress = tab.session.Address
	}
	endpointChanged := source.Address != "" && prevAddress != "" && source.Address != prevAddress

	state.abandonSFTPDelete(tab.view, true)
	if tab.view.worker != nil {
		tab.view.worker.Interrupt()
		tab.view.worker.Close()
		state.refreshSFTPTransfers(tab.view)
		state.archiveTransfers(tab.view)
	}
	for id := range tab.view.remoteCopies {
		state.releaseRemoteCopySource(tab.view, id)
	}
	tab.view.remoteCopies = nil
	tab.clearDirectoryTreeRequests()
	invalidateDirectoryTreeState(&tab.directoryTree)
	tab.view.forgetListings()
	tab.view.remoteSeq++
	tab.view.navigation = sftpNavigation{}
	tab.view.waitingNavigation = sftpNavigation{}
	tab.view.waiting = ""
	tab.view.preparingPath = ""
	tab.view.abandonedPath = ""
	tab.view.pathRequest = ""
	tab.view.errorText = ""
	tab.view.refreshStatus = sftpStatus{}
	tab.view.status = sftpStatus{}
	tab.view.setSudo("", false)
	w.clearPendingSudoSFTP()
	tab.view.busy = false
	if w.browse.enabled && (w.browse.tabIDs[0] == tab.id || w.browse.tabIDs[1] == tab.id) {
		w.browse.enabled, w.browse.pending = false, nil
	}

	if !tab.ownsConnection {
		tab.sourceConn = source.conn
		tab.session.HostID = source.HostID
		tab.session.Title = source.Title
		tab.session.Address = source.Address
		tab.session.host = source.host
		tab.session.conn = source.conn
		tab.session.phase = source.phase
		tab.session.endpoint = source.endpoint
		tab.session.inheritDialedSSHPolicy(source)
		tab.session.sudoCommands, tab.session.sudoPassword = false, ""
		tab.view.transferServer, tab.view.transferAddress = source.Title, source.Address
		tab.view.transferHost = transferHostFor(source)
	}

	targetDir := tab.view.sftpFolder.path
	if targetDir == "" {
		if tab.view.restorePath != "" {
			targetDir = tab.view.restorePath
		} else {
			targetDir = tab.initialPath
		}
	}
	if endpointChanged {
		targetDir = ""
		tab.initialPath = ""
		tab.view.sftpFolder.history = sftpHistory{}
		tab.view.sftpFolder.path = ""
		tab.view.sftpFolder.setListingRows(nil)
		tab.view.sftpFolder.rows = nil
		tab.view.sftpFolder.crumbs = nil
		tab.view.restorePath = ""
		resetDirectoryTree(&tab.directoryTree)
	} else {
		tab.view.restorePath = targetDir
	}

	connection, mode := tab.session.conn, tab.session.host.Transfer
	tab.boundConn = connection
	tab.view.startFileWorker(remoteFilesOpener(connection, mode), state.notifyForView(&tab.session, tab.view))
	tab.view.adoptSFTPFilenameEncoding(tab.session.host.Encoding)
	state.configureSFTPWorker(tab.view)

	tab.view.resetSharedFiles()
	for _, document := range state.fileWindows.documents {
		if document.view == tab.view && !document.local && !document.closed && document.worker != nil {
			document.worker.Close()
			document.openRemoteWorker(tab.view.acquireFiles())
		}
	}
	state.listSFTP(tab.view, targetDir)
	if tab.directoryTree.enabled {
		if tab.directoryTree.rootPath == "" {
			w.enableDirectoryTreeForTab(tab, targetDir)
		} else {
			w.loadExpandedDirectoryTreeForTab(tab)
		}
	}
	w.invalidate()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (tab *sftpPaneTab) pump() {
	if tab == nil || tab.closed || tab.view == nil {
		return
	}
	w := tab.owner
	state := w.owner
	state.pumpSFTP(&tab.session)
	if !tab.isLocal() && tab.view.worker != nil {
		if !tab.connected() {
			if tab.view.sudo {
				state.forgetSFTPDocumentAccess(tab.view)
				state.abandonSFTPDelete(tab.view, true)
				tab.view.worker.Interrupt()
				tab.view.worker.Close()
				state.refreshSFTPTransfers(tab.view)
				state.archiveTransfers(tab.view)
				tab.view.worker = nil
				tab.view.openFiles = nil
				tab.view.setSudo("", false)
				tab.boundConn = nil
			}
			if w.browse.enabled && (w.browse.tabIDs[0] == tab.id || w.browse.tabIDs[1] == tab.id) {
				w.browse.enabled, w.browse.pending = false, nil
			}
			if tab.view.dialog == sftpDialogBrowseCreateDirectory {
				state.closeSFTPDialog(tab.view)
			}
			w.clearPendingSudoSFTP()
		}
	}
	if tab.view.dialog != sftpDialogNone {
		w.cancelDrag()
	}
	tab.view.local = tab.isLocal()
	if tab.isLocal() && tab.localRefresh && tab.pendingLocal == "" && !state.hasActiveTransfersToLocal(tab.folder().path) {
		tab.localRefresh = false
		_ = state.listLocal(tab.view, tab.view.lfolder.path)
	}
	if folder := tab.folder(); folder != nil && folder.path != tab.shownPath {
		tab.offset = 0
		tab.shownPath = folder.path
		if side, ok := w.sideOfTab(tab); ok && w.activeTabOn(side) == tab {
			w.ui.offset[side] = 0
		}
		if folder.path != "" {
			state.save()
		}
	}
}

func (state *State) hasActiveTransfersToLocal(dir string) bool {
	if dir == "" {
		return false
	}
	clean := filepath.Clean(dir)
	for i := range state.transfers.entries {
		e := &state.transfers.entries[i]
		if e.removed {
			continue
		}
		switch e.snapshot.State {
		case sftpclient.TransferQueued, sftpclient.TransferRunning:
			if e.snapshot.Operation == sftpclient.OperationDownload {
				if sameLocalFolder(filepath.Dir(e.snapshot.Destination), clean) {
					return true
				}
			}
		}
	}
	return false
}

// refreshLocalViewsForDownload asks every local workspace tab showing a
// finished download's folder to read it again, including a tab in another
// window that received a cross-window drag.
func (state *State) refreshLocalViewsForDownload(localPath string) {
	if localPath == "" {
		return
	}
	dir := filepath.Dir(localPath)
	for _, member := range state.dropStates() {
		if member == nil || member.closed || member.callbacksClosed.Load() {
			continue
		}
		w := member.sftpWorkspace
		if w == nil || w.closed {
			continue
		}
		for _, tab := range w.allTabs() {
			if !tab.isLocal() {
				continue
			}
			folder := tab.folder()
			if folder == nil {
				continue
			}
			current := folder.path
			if current == "" {
				current = tab.pendingLocal
			}
			if !sameLocalFolder(current, dir) {
				continue
			}
			tab.localRefresh = true
			if member != state {
				member.invalidateWindow()
			}
		}
	}
}

func (tab *sftpPaneTab) onClosed() {
	if tab == nil || tab.closedSignal.Swap(true) {
		return
	}
	tab.closed = true
	w := tab.owner
	state := w.owner
	state.cancelReconnect(&tab.session)
	if tab.ownsConnection && state.modalSession == tab.session.ID {
		state.closeModal()
	}
	views := tab.locationViews()
	if len(views) == 0 && tab.view != nil {
		views = []*sftpView{tab.view}
	}
	for _, view := range views {
		if view == nil {
			continue
		}
		view.sftpFolder.stopSizeCalculation()
		view.lfolder.stopSizeCalculation()
		view.localSeq++
		view.remoteSeq++
		if tab.ownsConnection {
			state.clearSFTPRemoteClipboardFrom(view)
		}
		state.cancelRemoteCopiesFrom(view)
		view.resetACL()
		if view.cancelExtract != nil {
			view.cancelExtract()
		}
		view.extracting = false
		view.compression = nil
		if view.sudo {
			state.forgetSFTPDocumentAccess(view)
		}
		if view.worker != nil {
			state.abandonSFTPDelete(view, false)
			view.worker.Interrupt()
			view.worker.Close()
			state.refreshSFTPTransfers(view)
			state.archiveTransfers(view)
		}
		view.openFiles = nil
		view.worker = nil
		view.setSudo("", false)
		view.rows = nil
		view.columnFit = sftpColumnFit{}
		view.lfolder.rows = nil
		view.lfolder.columnFit = sftpColumnFit{}
		view.forgetListings()
	}
	tab.clearDirectoryTreeRequests()
	for id, cancel := range tab.localCopies {
		cancel()
		delete(tab.localCopies, id)
	}
	state.dropTabExternalEdits(tab)
	tab.releaseConnection()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (tab *sftpPaneTab) releaseConnection() {
	if tab == nil || !tab.closed || tab.isLocal() {
		return
	}
	if tab.hasOutgoingCopies() {
		return
	}
	state := tab.owner.owner
	for _, d := range state.fileWindows.documents {
		if d == nil || d.local || d.closed {
			continue
		}
		if d.originTab == tab {
			return
		}
		for _, view := range tab.locationViews() {
			if d.view == view {
				return
			}
		}
	}
	if tab.ownsConnection {
		tab.ownsConnection = false
		if tab.session.conn != nil && tab.session.conn.Status().Phase != sshconn.PhaseClosed {
			tab.session.conn.Cancel()
		}
	}
	if tab.sourceSessionID != 0 {
		sourceID := tab.sourceSessionID
		tab.sourceSessionID = 0
		if session, ok := state.sessionByIDPointer(sourceID); ok {
			state.releaseKeptConnection(session)
		}
	}
}

func (tab *sftpPaneTab) clearDirectoryTreeRequests() {
	if tab == nil {
		return
	}
	tree := &tab.directoryTree
	tree.generation++
	clear(tree.requests)
	for _, node := range tree.nodes {
		if node.loading {
			node.loading = false
		}
	}
}

func invalidateDirectoryTreeState(tree *sftpDirectoryTree) {
	if tree == nil {
		return
	}
	tree.generation++
	clear(tree.requests)
	for _, node := range tree.nodes {
		node.loaded, node.loading = false, false
		node.err = ""
		node.requestID++
	}
}

// transferBetweenTabs queues transfers in all 4 combinations:
// Local -> Remote (upload), Remote -> Local (download), Remote -> Remote
// (server-run direct copy with streamed memory fallback), and Local -> Local.
// All remote transfers are recorded in the unified transfer history; whether a
// progress notice opens depends on the originating window and user preferences.
func (w *sftpWindow) transferBetweenTabs(src, dst *sftpPaneTab, entries []sftpclient.Entry, sourceDir, targetDir string) {
	w.transferBetweenTabsWith(src, dst, entries, sourceDir, targetDir, nil)
}

func (w *sftpWindow) transferBetweenTabsWith(src, dst *sftpPaneTab, entries []sftpclient.Entry, sourceDir, targetDir string, run sftpclient.ArchiveCommand) {
	if w == nil || src == nil || dst == nil || src == dst || len(entries) == 0 || sourceDir == "" || targetDir == "" {
		return
	}
	if w.anyModalOpen() || !src.ready() || !dst.ready() || src.pendingLocal != "" || dst.pendingLocal != "" {
		return
	}
	state := w.owner
	switch {
	case src.isLocal() && !dst.isLocal():
		if !dst.connected() || dst.view.worker == nil || (dst.view.busy && w.remoteNavigationAwayTab(dst, targetDir)) {
			return
		}
		queued := 0
		var batch []uint64
		if run != nil && len(entries) > 1 {
			type uploadEntry struct {
				local, remote string
				recursive     bool
			}
			var bundled, individual []uploadEntry
			for _, entry := range entries {
				if entry.LinkBroken {
					continue
				}
				name, err := dst.view.remoteFilename(entry.Name)
				if err != nil {
					w.notices.show(state.messages.SFTPWindow.Title, state.sftpNameEncodingError(dst.view, entry.Name), components.ToastError)
					continue
				}
				item := uploadEntry{
					local:     filepath.Join(sourceDir, entry.Name),
					remote:    path.Join(targetDir, name),
					recursive: entry.IsDir() && !entry.IsLink(),
				}
				if entry.IsLink() {
					individual = append(individual, item)
					continue
				}
				bundled = append(bundled, item)
			}
			if len(bundled) > 1 {
				locals := make([]string, len(bundled))
				anyDir := false
				for index := range bundled {
					locals[index] = bundled[index].local
					if bundled[index].recursive {
						anyDir = true
					}
				}
				if id, accepted := dst.view.worker.QueueCompressedUploads(locals, targetDir, anyDir, run); accepted {
					queued += len(bundled)
					batch = append(batch, id)
				}
			} else {
				individual = append(individual, bundled...)
			}
			for _, item := range individual {
				if id, accepted := dst.view.enqueueUploadWithFallback(item.local, item.remote, item.recursive, run, false); accepted {
					queued++
					batch = append(batch, id)
				}
			}
		} else {
			for _, entry := range entries {
				if entry.LinkBroken {
					continue
				}
				name, err := dst.view.remoteFilename(entry.Name)
				if err != nil {
					w.notices.show(state.messages.SFTPWindow.Title, state.sftpNameEncodingError(dst.view, entry.Name), components.ToastError)
					continue
				}
				local, remote := filepath.Join(sourceDir, entry.Name), path.Join(targetDir, name)
				recursive := entry.IsDir() && !entry.IsLink()
				entryRun, fallback := run, false
				if entryRun == nil {
					entryRun, fallback = state.automaticArchiveUpload(&dst.session, dst.view, recursive)
				}
				if id, accepted := dst.view.enqueueUploadWithFallback(local, remote, recursive, entryRun, fallback); accepted {
					queued++
					batch = append(batch, id)
				}
			}
		}
		dst.view.recordUploadBatch(batch)
		if queued > 0 {
			dst.view.status = sftpStatus{text: fmt.Sprintf(state.messages.SFTPQueuedFmt, fmt.Sprintf("%d → %s", queued, dst.view.displayFilename(targetDir)))}
			dst.view.errorText = ""
			state.notifyTransferQueuedFrom(w)
			state.refreshSFTPTransfers(dst.view)
		}
		if queued < len(entries) {
			w.notices.show(state.messages.SFTPWindow.Title, fmt.Sprintf(state.messages.SFTPWindow.QueueRejectedFmt, len(entries)-queued), components.ToastWarning)
		}

	case !src.isLocal() && dst.isLocal():
		if !src.connected() || src.view.worker == nil || (src.view.busy && w.remoteNavigationAwayTab(src, sourceDir)) {
			return
		}
		requests := make([]sftpDownloadRequest, 0, len(entries))
		for _, entry := range entries {
			var rejection string
			if entry.LinkBroken {
				rejection = state.messages.Tools.LinkBroken
			}
			requests = append(requests, sftpDownloadRequest{
				view:           src.view,
				archiveCommand: run,
				rejection:      rejection,
				remoteDir:      sourceDir,
				entry:          entry,
				localPath:      filepath.Join(targetDir, safeLocalName(src.folder().displayFilename(entry.Name))),
			})
		}
		queued := state.queueSFTPDownloads(src.view, requests)
		if queued > 0 {
			dst.localRefresh = true
		}
		if queued < len(entries) && src.view.dialog == sftpDialogNone {
			w.notices.show(state.messages.SFTPWindow.Title, fmt.Sprintf(state.messages.SFTPWindow.QueueRejectedFmt, len(entries)-queued), components.ToastWarning)
		}

	case !src.isLocal() && !dst.isLocal():
		if !src.connected() || !dst.connected() || src.view.worker == nil || dst.view.worker == nil || (dst.view.busy && w.remoteNavigationAwayTab(dst, targetDir)) {
			return
		}
		if path.Clean(sourceDir) == path.Clean(targetDir) && sameRemoteServerTab(src, dst) {
			// Host views of the same server share one filesystem, but two
			// containers (or a container and its host) do not, even when both
			// show the same path such as "/".
			if !src.view.container && !dst.view.container {
				return
			}
			if src.view.container && dst.view.container && src.container != nil && dst.container != nil && src.container.id == dst.container.id {
				return
			}
		}
		queued, rejected := state.queueRemoteCopies(dst.view, copySourceFromView(src.view), sourceDir, targetDir, entries)
		w.reportRemoteCopy(queued, rejected, targetDir)

	case src.isLocal() && dst.isLocal():
		if src.view.localBusy || dst.view.localBusy || sameLocalFolder(sourceDir, targetDir) {
			return
		}
		w.copyLocalEntriesBetweenTabs(dst, sourceDir, targetDir, entries)
	}
}

func (w *sftpWindow) showWarningNotice(title, message string) {
	if w != nil {
		w.notices.show(title, message, components.ToastWarning)
	}
}

func sameRemoteServerTab(a, b *sftpPaneTab) bool {
	if a == nil || b == nil || a.isLocal() || b.isLocal() {
		return false
	}
	if a.boundConn != nil && a.boundConn == b.boundConn {
		return true
	}
	if a.hostID != 0 && a.hostID == b.hostID {
		return true
	}
	return a.session.Address != "" && a.session.Address == b.session.Address
}

func (w *sftpWindow) remoteNavigationAwayTab(tab *sftpPaneTab, target string) bool {
	if tab == nil || tab.view == nil {
		return false
	}
	for _, pending := range [...]string{tab.view.pathRequest, tab.view.preparingPath} {
		if pending != "" && pending != target {
			return true
		}
	}
	return false
}

func (w *sftpWindow) copyLocalEntriesBetweenTabs(dst *sftpPaneTab, sourceDir, targetDir string, entries []sftpclient.Entry) {
	ctx, cancel := context.WithCancel(context.Background())
	dst.localCopySeq++
	copyID := dst.localCopySeq
	if dst.localCopies == nil {
		dst.localCopies = make(map[uint64]context.CancelFunc)
	}
	dst.localCopies[copyID] = cancel
	dst.view.localBusy = true
	copied := make([]sftpclient.Entry, len(entries))
	copy(copied, entries)
	go func() {
		defer cancel()
		var firstErr error
		count := 0
		for _, entry := range copied {
			if ctx.Err() != nil {
				break
			}
			if entry.LinkBroken {
				continue
			}
			srcPath := filepath.Join(sourceDir, entry.Name)
			dstPath := filepath.Join(targetDir, entry.Name)
			if err := copyLocalTree(ctx, srcPath, dstPath); err != nil {
				if ctx.Err() != nil {
					break
				}
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			count++
		}
		canceled := ctx.Err() != nil
		w.owner.aiPost(func(state *State) {
			delete(dst.localCopies, copyID)
			dst.view.localBusy = len(dst.localCopies) > 0
			if !canceled {
				if firstErr != nil {
					w.notices.show(state.messages.SFTPWindow.Title, firstErr.Error(), components.ToastError)
				} else if count > 0 {
					w.notices.show(state.messages.SFTPWindow.Title, fmt.Sprintf(state.messages.SFTPCopiedCountFmt, count, targetDir), components.ToastSuccess)
				}
			}
			if !dst.closed && dst.folder().path != "" {
				_ = state.listLocal(dst.view, dst.folder().path)
			}
			w.invalidate()
		})
	}()
}

func copyLocalTree(ctx context.Context, src, dst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s: already exists", filepath.Base(dst))
	}
	if info.IsDir() {
		if err := os.MkdirAll(dst, info.Mode().Perm()); err != nil {
			return err
		}
		items, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := copyLocalTree(ctx, filepath.Join(src, item.Name()), filepath.Join(dst, item.Name())); err != nil {
				return err
			}
		}
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	buf := make([]byte, 32*1024)
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				copyErr = werr
				break
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				copyErr = rerr
			}
			break
		}
	}
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	return closeErr
}

// savedSFTPWorkspace captures the current dual-pane workspace tabs, paths, and
// split ratio for persistence across restarts.
func (state *State) savedSFTPWorkspace() *savedSFTPWorkspace {
	if !state.sftpWorkspaceInitialized && state.sftpWorkspace == nil {
		return nil
	}
	snap := &savedSFTPWorkspace{
		Initialized: state.sftpWorkspaceInitialized,
		SplitRatio:  .5,
	}
	w := state.sftpWorkspace
	if w == nil {
		return snap
	}
	if w.ui.split.Ratio > 0.1 && w.ui.split.Ratio < 0.9 {
		snap.SplitRatio = w.ui.split.Ratio
	}
	if w.transferDock.height >= sftpTransferDockMinHeight {
		snap.TransferDockHeight = w.transferDock.height
	}
	snap.TransferDockCollapsed = w.transferDock.collapsed
	for side := range 2 {
		pane := &w.panes[side]
		savedPane := &snap.Panes[side]
		for _, tab := range pane.tabs {
			if tab == nil || tab.closed {
				continue
			}
			entry := savedSFTPPaneTab{
				Title:  tab.customTitle,
				Locked: tab.locked,
			}
			if tab.isLocal() {
				entry.Kind = "local"
				if folder := tab.folder(); folder != nil && folder.path != "" {
					entry.Path = folder.path
				} else {
					entry.Path = tab.initialPath
				}
			} else {
				if tab.hostID == 0 {
					continue // skip unsaved one-off link targets
				}
				entry.Kind = "remote"
				entry.HostID = tab.hostID
				hostView := tab.hostView
				if hostView == nil {
					hostView = tab.view
				}
				if hostView != nil && hostView.sftpFolder.path != "" {
					entry.Path = hostView.sftpFolder.path
				} else {
					entry.Path = tab.initialPath
				}
			}
			if tab.id == pane.activeTabID {
				savedPane.ActiveIndex = len(savedPane.Tabs)
			}
			savedPane.Tabs = append(savedPane.Tabs, entry)
		}
	}
	return snap
}

// restoreSFTPWorkspace restores the remembered dual-pane layout from disk.
// Active remote tabs connect on demand when the user opens the SFTP tab;
// background remote tabs stay in pendingConnect until activated.
func (state *State) restoreSFTPWorkspace(saved *savedSFTPWorkspace) {
	if saved == nil || !saved.Initialized {
		state.sftpWorkspaceInitialized = false
		return
	}
	state.sftpWorkspaceInitialized = true
	w := state.ensureSFTPWorkspace()
	if saved.SplitRatio > 0.1 && saved.SplitRatio < 0.9 {
		w.ui.split.Ratio = saved.SplitRatio
	}
	if saved.TransferDockHeight >= sftpTransferDockMinHeight {
		w.transferDock.height = saved.TransferDockHeight
	}
	w.transferDock.collapsed = saved.TransferDockCollapsed
	for side := range 2 {
		pane := &w.panes[side]
		for _, existing := range pane.tabs {
			if existing != nil {
				existing.onClosed()
			}
		}
		pane.tabs = nil
		pane.activeTabID = 0
		savedPane := saved.Panes[side]
		for _, item := range savedPane.Tabs {
			switch item.Kind {
			case "local":
				dir := item.Path
				if dir == "" || !validLocalDirectory(dir) {
					dir = state.localSideStart()
				}
				tab := w.newLocalPaneTab(side, dir)
				tab.customTitle = strings.TrimSpace(item.Title)
				tab.locked = item.Locked
				pane.tabs = append(pane.tabs, tab)
				_ = state.listLocal(tab.view, dir)
				if tab.directoryTree.enabled {
					w.enableDirectoryTreeForTab(tab, dir)
				}
			case "remote":
				host, ok := state.hostByID(item.HostID)
				if !ok || !host.fileEndpoint() {
					continue
				}
				sessionID := state.nextSessionID
				state.nextSessionID++
				source := Session{
					ID:      sessionID,
					HostID:  host.ID,
					Title:   host.Label,
					Address: state.sessionAddress(host),
					host:    host,
					phase:   sshconn.PhaseClosed,
				}
				tab := w.newRemotePaneTab(side, source, true, 0, item.Path)
				tab.customTitle = strings.TrimSpace(item.Title)
				tab.locked = item.Locked
				tab.restoredPath = item.Path != ""
				tab.pendingConnect = true
				tab.view.busy = false
				tab.view.status = sftpStatus{}
				pane.tabs = append(pane.tabs, tab)
			}
		}
		if len(pane.tabs) == 0 {
			pane.mode = sftpPaneEmpty
		} else {
			idx := savedPane.ActiveIndex
			if idx < 0 || idx >= len(pane.tabs) {
				idx = 0
			}
			pane.activeTabID = pane.tabs[idx].id
			pane.mode = sftpPaneTabs
		}
	}
	state.chrome.geometry.valid = false
	state.leaveHiddenPinnedSFTPTab()
}

func (state *State) hostByID(id uint32) (Host, bool) {
	if id == 0 {
		return Host{}, false
	}
	for _, host := range state.hosts {
		if host.ID == id {
			return host, true
		}
	}
	return Host{}, false
}

// targetSideForEntry picks which pane receives a newly opened remote host from
// a terminal or Hosts card. Right pane is preferred unless Left is empty while
// Right already holds a remote host.
func (w *sftpWindow) targetSideForRemoteEntry() int {
	if w == nil {
		return 1
	}
	if len(w.panes[1].tabs) == 0 {
		return 1
	}
	if len(w.panes[0].tabs) == 0 {
		return 0
	}
	return 1
}

func (w *sftpWindow) findOpenTabForSession(source *Session) (*sftpPaneTab, int) {
	if w == nil || source == nil || source.ID == 0 {
		return nil, -1
	}
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab == nil || tab.closed || tab.isLocal() {
				continue
			}
			// Match strictly by owning terminal session so same-host tabs (and
			// standalone host tabs) never steal focus or directory updates from
			// another terminal tab.
			if tab.sourceSessionID == source.ID {
				return tab, side
			}
		}
	}
	return nil, -1
}

func (w *sftpWindow) findOpenTabForHost(host Host) (*sftpPaneTab, int) {
	if w == nil || host.ID == 0 {
		return nil, -1
	}
	for side := range 2 {
		for _, tab := range w.panes[side].tabs {
			if tab == nil || tab.closed || tab.isLocal() {
				continue
			}
			if tab.session.matchesFileHost(host) {
				return tab, side
			}
		}
	}
	return nil, -1
}

func (state *State) sftpHostFilterMatch(host Host, query, groupFilter string) bool {
	if !host.fileEndpoint() {
		return false
	}
	switch groupFilter {
	case sftpPickerGroupAll:
	case sftpPickerGroupConn:
		if state.connectedFileSessionForHost(host) == nil {
			return false
		}
	default:
		if host.Group != groupFilter {
			return false
		}
	}
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return true
	}
	return strings.Contains(strings.ToLower(host.Label), q) ||
		strings.Contains(strings.ToLower(host.Address), q) ||
		strings.Contains(strings.ToLower(host.User), q) ||
		strings.Contains(strings.ToLower(host.Group), q)
}
