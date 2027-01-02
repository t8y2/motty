package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/remotetools"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// Remote tools: the server's processes and Docker containers in one dialog.
// Opening it, switching tab and refreshing run fixed commands over the captured
// connection. Polling is opt-in. Destructive actions always ask first.

// remoteToolsHits is the place of the controls this file paints.
var remoteToolsHits = tree.Feature("remote-tools")

var (
	hitRemoteNiceLower          = tree.ID(remoteToolsHits, "remote-nice-lower")
	hitRemoteNiceNormal         = tree.ID(remoteToolsHits, "remote-nice-normal")
	hitRemoteNiceHigher         = tree.ID(remoteToolsHits, "remote-nice-higher")
	hitRemoteDown               = tree.ID(remoteToolsHits, "remote-down")
	hitRemoteSortCPU            = tree.ID(remoteToolsHits, "remote-sort-cpu")
	hitRemoteSortMemory         = tree.ID(remoteToolsHits, "remote-sort-memory")
	hitRemoteTerminate          = tree.ID(remoteToolsHits, "remote-terminate")
	hitRemoteKill               = tree.ID(remoteToolsHits, "remote-kill")
	hitRemoteStart              = tree.ID(remoteToolsHits, "remote-start")
	hitRemoteStop               = tree.ID(remoteToolsHits, "remote-stop")
	hitRemoteRestart            = tree.ID(remoteToolsHits, "remote-restart")
	hitRemotePause              = tree.ID(remoteToolsHits, "remote-pause")
	hitRemoteUnpause            = tree.ID(remoteToolsHits, "remote-unpause")
	hitRemoteRename             = tree.ID(remoteToolsHits, "remote-rename")
	hitRemoteLogs               = tree.ID(remoteToolsHits, "remote-logs")
	hitRemoteShell              = tree.ID(remoteToolsHits, "remote-shell")
	hitRemoteRemove             = tree.ID(remoteToolsHits, "remote-remove")
	hitRemotePull               = tree.ID(remoteToolsHits, "remote-pull")
	hitRemoteExport             = tree.ID(remoteToolsHits, "remote-export")
	hitRemoteImageTag           = tree.ID(remoteToolsHits, "remote-image-tag")
	hitRemoteImageHistory       = tree.ID(remoteToolsHits, "remote-image-history")
	hitRemotePruneDangling      = tree.ID(remoteToolsHits, "remote-prune-dangling")
	hitRemoteDiskUsage          = tree.ID(remoteToolsHits, "remote-disk-usage")
	hitRemoteComposeViewConfig  = tree.ID(remoteToolsHits, "remote-compose-view-config")
	hitRemoteComposeExpandAll   = tree.ID(remoteToolsHits, "remote-compose-expand-all")
	hitRemoteComposeCollapseAll = tree.ID(remoteToolsHits, "remote-compose-collapse-all")
	hitRemoteGroupExpandAll     = tree.ID(remoteToolsHits, "remote-group-expand-all")
	hitRemoteGroupCollapseAll   = tree.ID(remoteToolsHits, "remote-group-collapse-all")
	hitRemoteOpenPeerWindow     = tree.ID(remoteToolsHits, "remote-open-peer-window")
	hitRemoteSelectAll          = tree.ID(remoteToolsHits, "remote-select-all")
	hitRemoteClearSelection     = tree.ID(remoteToolsHits, "remote-clear-selection")
	hitRemoteCreate             = tree.ID(remoteToolsHits, "remote-create")
	hitRemoteRefresh            = tree.ID(remoteToolsHits, "remote-refresh")
	hitRemoteDockerContext      = tree.ID(remoteToolsHits, "remote-docker-context")
	hitRemoteSudo               = tree.ID(remoteToolsHits, "remote-sudo")
	hitRemoteAutoToggle         = tree.ID(remoteToolsHits, "remote-auto-toggle")
	hitRemoteClose              = tree.ID(remoteToolsHits, "remote-close")
	hitRemoteDismiss            = tree.ID(remoteToolsHits, "remote-dismiss")
	hitRemoteProcessTable       = tree.ID(remoteToolsHits, "remote-process-table")
	hitRemoteProcessScroll      = tree.ID(remoteToolsHits, "remote-process-scroll")
)

// hitRemoteRowList starts the row ids: one per entry, up to the list limits.
var hitRemoteRowList = tree.Sub(remoteToolsHits, tree.Name("remote-row"))
var hitRemoteRowCheck = tree.Sub(remoteToolsHits, tree.Name("remote-row-check"))
var hitRemoteRowExpand = tree.Sub(remoteToolsHits, tree.Name("remote-row-expand"))
var hitRemoteTabChoice = tree.Sub(remoteToolsHits, tree.Name("remote-tab-choice"))
var hitRemoteIntervals = tree.Sub(remoteToolsHits, tree.Name("remote-refresh-interval"))
var hitRemoteSortColumns = tree.Sub(remoteToolsHits, tree.Name("remote-sort-column"))
var (
	hitTerminalMenuTools     = tree.ID(remoteToolsHits, "terminal-menu-tools")
	hitTerminalMenuProcesses = tree.ID(remoteToolsHits, "terminal-menu-processes")
	// hitRemoteToolsOpen is the command palette's legacy entry; the dedicated
	// container and process entries each open their own independent window.
	hitRemoteToolsOpen        = tree.ID(remoteToolsHits, "remote-tools-open")
	hitContainerToolsOpen     = tree.ID(remoteToolsHits, "container-tools-open")
	hitProcessToolsOpen       = tree.ID(remoteToolsHits, "process-tools-open")
	hitContainerToolsOpenOnly = tree.ID(remoteToolsHits, "container-tools-open-only")
	hitProcessToolsOpenOnly   = tree.ID(remoteToolsHits, "process-tools-open-only")
)

const (
	remoteDefaultVisibleRows = 12
	remoteMaxRows            = 200
	remoteTimeout            = 20 * time.Second
	remoteToolbarHeight      = float32(34)
	// remoteToolsInlineToolbarWidth is how wide the tools' content must be for
	// the tabs and the refresh controls to share one line.
	remoteToolsInlineToolbarWidth = 800
	// remoteTabStripWidth and remoteSearchWidth are the toolbar's two flexible
	// controls; the strip shrinks before the field does.
	remoteTabStripWidth = float32(420)
	remoteSearchWidth   = float32(280)
	// The container table's own widths: what its columns take in a table with
	// nothing to spare, the least the status column keeps, and how much more
	// the name and the image take from a wide table.
	remoteContainerNameWidth    = float32(160)
	remoteContainerImageWidth   = float32(150)
	remoteContainerCPUWidth     = float32(72)
	remoteContainerMemoryWidth  = float32(140)
	remoteContainerStateWidth   = float32(88)
	remoteContainerIDWidth      = float32(120)
	remoteContainerStatusWidth  = float32(148)
	remoteContainerNameStretch  = float32(190)
	remoteContainerImageStretch = float32(300)
)

// clickRemoteToolsOpen opens (or toggles closed when docked, for toolbar
// buttons) the dedicated tools surface for the active session.
func (state *State) clickRemoteToolsOpen(id gfx.ID) bool {
	if id != hitRemoteToolsOpen && id != hitContainerToolsOpen && id != hitProcessToolsOpen &&
		id != hitContainerToolsOpenOnly && id != hitProcessToolsOpenOnly {
		return false
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && state.modal == modalNone {
		switch id {
		case hitContainerToolsOpen:
			state.toggleContainerToolsWindow(session)
		case hitProcessToolsOpen:
			state.toggleProcessToolsWindow(session)
		case hitContainerToolsOpenOnly:
			state.openContainerToolsWindow(session)
		case hitProcessToolsOpenOnly:
			state.openProcessToolsWindow(session)
		default:
			state.openRemoteTools(session)
		}
	}
	return true
}

type remoteToolsMode uint8

const (
	remoteModeContainers remoteToolsMode = iota
	remoteModeProcesses
)

func remoteModeForTab(tab remoteTab) remoteToolsMode {
	if tab == remoteProcesses {
		return remoteModeProcesses
	}
	return remoteModeContainers
}

type remoteTab uint8

// The tab values are also their default: the window opens on the first tab,
// which is the containers it is named for.
const (
	remoteContainers remoteTab = iota
	remoteImages
	remoteVolumes
	remoteNetworks
	remoteCompose
	remoteProcesses
)

// containerTabChoices are the container management window's pure container
// ecosystem tabs, without mixing host OS processes into Docker management.
var containerTabChoices = [...]remoteTab{remoteContainers, remoteCompose, remoteImages, remoteVolumes, remoteNetworks}

// containerToolForSession uses the host setting until a runtime is explicitly
// selected in this session. An explicit empty choice requests automatic discovery.
func containerToolForSession(session *Session) string {
	if session.containerToolOverride != nil {
		return *session.containerToolOverride
	}
	return session.host.ContainerTool
}

// remoteCRI reports whether the current server uses a CRI runtime, whose API
// has no Compose, volume or network views.
func (state *State) remoteCRI() bool {
	return state.remote.runtimeKnown && state.remote.runtime.IsCRI()
}

// containerTabs are the tabs this engine can actually show. CRI keeps
// containers and images; the Docker-only tabs are left out instead of opening
// onto an unsupported-operation error.
func (state *State) containerTabs() []remoteTab {
	if state.remoteCRI() {
		return []remoteTab{remoteContainers, remoteImages}
	}
	return containerTabChoices[:]
}

var (
	remoteProcessScopeChoices    = [...]remoteProcessScope{processScopeAll, processScopeHost, processScopeContainer}
	remoteContainerFilterChoices = [...]remoteContainerFilter{containerFilterAll, containerFilterRunning, containerFilterStopped}
	remoteImageFilterChoices     = [...]remoteImageFilter{imageFilterAll, imageFilterDangling}
)

// remoteTabChoices preserves the full enum ordering for cache indexing.
var remoteTabChoices = [...]remoteTab{remoteContainers, remoteImages, remoteVolumes, remoteNetworks, remoteCompose, remoteProcesses}

type remoteContainerFilter uint8

const (
	containerFilterAll remoteContainerFilter = iota
	containerFilterRunning
	containerFilterStopped
)

type remoteImageFilter uint8

const (
	imageFilterAll remoteImageFilter = iota
	imageFilterDangling
)

type remoteProcessScope uint8

const (
	processScopeAll remoteProcessScope = iota
	processScopeHost
	processScopeContainer
)

type remoteRowKind uint8

const (
	remoteRowNormal remoteRowKind = iota
	remoteRowGroupHeader
	remoteRowComposeProject
	remoteRowComposeChild
	// remoteRowResourceGroup is a network or image the tab can fold open, and
	// remoteRowContainerChild one container that uses it.
	remoteRowResourceGroup
	remoteRowContainerChild
)

// groupRow reports whether the row heads a tree: it carries a chevron and the
// group surface, and the rows under it follow it.
func (kind remoteRowKind) groupRow() bool {
	return kind == remoteRowGroupHeader || kind == remoteRowComposeProject || kind == remoteRowResourceGroup
}

// expandable reports whether activating the row folds it open or shut.
func (kind remoteRowKind) expandable() bool { return kind.groupRow() }

func (state *State) remoteTabLabel(tab remoteTab) string {
	m := state.messages.Tools
	switch tab {
	case remoteProcesses:
		return m.RemoteTabProcesses
	case remoteImages:
		return m.RemoteTabImages
	case remoteVolumes:
		return m.RemoteTabVolumes
	case remoteNetworks:
		return m.RemoteTabNetworks
	case remoteCompose:
		return m.RemoteTabCompose
	}
	return m.RemoteTabContainers
}

// remoteTabCache is one tab's last completed read. Switching back to a tab
// shows it instead of reading the server again; the status line keeps the time
// of that reading, and Refresh or auto refresh reads the objects again.
type remoteTabCache struct {
	attempted           bool
	procs               []remotetools.Process
	hasContainerEngine  bool
	containers          []remotetools.Container
	containerUsage      map[string]remotetools.ContainerUsage
	containerUsageError string
	netRate             map[string]uint64
	prevUsage           map[string]remotetools.ContainerUsage
	prevUsageAt         time.Time
	compose             []remotetools.ComposeProject
	composeGroups       []remotetools.ComposeGroup
	resourceGroups      []remotetools.ResourceGroup
	resources           []remotetools.Resource
	processesTruncated  bool
	commandsTruncated   bool
	collectedAt         time.Time
	stale               bool
	needsPrivilege      bool
	failed              bool
	status              string
}

// applyRemoteTab resets the view for the tab the page's choice already wrote.
// A tab that has already been read is shown from its cache, a tab whose read
// is still running keeps waiting for it, and only a tab with neither runs the
// commands that list its objects.
func (state *State) applyRemoteTab() {
	view := &state.remote
	m := state.messages.Tools
	view.selected = ""
	clear(view.checkedKeys)
	view.rows = nil
	view.resetScroll = true
	view.procs, view.containers, view.compose, view.composeGroups, view.resourceGroups, view.resources = nil, nil, nil, nil, nil, nil
	view.collectedAt, view.stale, view.snapshotStatus = time.Time{}, false, ""
	view.containerUsage, view.containerUsageError = nil, ""
	view.netRate = nil
	view.processesTruncated, view.commandsTruncated = false, false
	if view.auxFailed {
		state.rebuildRemoteRows()
		view.serial++
		view.tabReads = [6]uint32{}
		view.loading, view.failed = false, true
		return
	}
	if view.commandRefused {
		state.rebuildRemoteRows()
		view.serial++
		view.tabReads = [6]uint32{}
		view.loading, view.failed, view.status = false, true, m.RemoteErrCommandRefused
		return
	}
	if view.noDocker && view.tab != remoteProcesses {
		// Docker availability belongs to the connection, not its tab, and wins
		// over a listing read before the engine went away. Keep the empty state
		// until an explicit or timed refresh rechecks it.
		state.rebuildRemoteRows()
		view.serial++
		view.tabReads = [6]uint32{}
		view.loading, view.failed, view.status = false, true, m.RemoteErrNoDocker
		return
	}
	if state.restoreRemoteTab(view.tab) {
		state.rebuildRemoteRows()
		state.updateRemoteSnapshotStatus()
		if view.tabReads[view.tab] != 0 {
			view.loading, view.failed, view.status = true, false, m.RemoteLoading
		}
		return
	}
	state.rebuildRemoteRows()
	// A read that started before the tab was left is still running; wait for
	// it instead of starting the same listing commands again.
	if view.tabReads[view.tab] != 0 {
		view.loading, view.failed, view.status = true, false, m.RemoteLoading
		return
	}
	state.startRemoteToolsRead(view.tab)
}

// restoreRemoteTab puts a tab's last read back into the view and reports
// whether the tab has been read at all.
func (state *State) restoreRemoteTab(tab remoteTab) bool {
	view := &state.remote
	cache := &view.tabCache[tab]
	view.loading = false
	view.procs, view.hasContainerEngine = cache.procs, cache.hasContainerEngine
	view.containers, view.compose, view.composeGroups, view.resourceGroups, view.resources = cache.containers, cache.compose, cache.composeGroups, cache.resourceGroups, cache.resources
	view.containerUsage, view.containerUsageError = cache.containerUsage, cache.containerUsageError
	view.netRate, view.prevUsage, view.prevUsageAt = cache.netRate, cache.prevUsage, cache.prevUsageAt
	view.processesTruncated, view.commandsTruncated = cache.processesTruncated, cache.commandsTruncated
	view.collectedAt, view.stale = cache.collectedAt, cache.stale
	view.needsPrivilege = cache.needsPrivilege
	view.failed, view.status = cache.failed, cache.status
	return cache.attempted
}

// storeRemoteTab keeps the read the view now shows, so switching away and back
// does not run it again.
func (state *State) storeRemoteTab(tab remoteTab) {
	view := &state.remote
	view.tabCache[tab] = remoteTabCache{
		attempted: true, procs: view.procs, hasContainerEngine: view.hasContainerEngine,
		containers: view.containers, containerUsage: view.containerUsage, containerUsageError: view.containerUsageError,
		netRate: view.netRate, prevUsage: view.prevUsage, prevUsageAt: view.prevUsageAt,
		compose: view.compose, composeGroups: view.composeGroups, resourceGroups: view.resourceGroups, resources: view.resources,
		processesTruncated: view.processesTruncated, commandsTruncated: view.commandsTruncated,
		collectedAt: view.collectedAt, stale: view.stale, needsPrivilege: view.needsPrivilege,
		failed: view.failed, status: view.status,
	}
}

// bindsEngine reports whether the tab's read runs more than one container
// command: containers + usage, compose projects + containers, volume + mount
// lookup, or network listing + subnet inspect.
func (tab remoteTab) bindsEngine() bool {
	return tab == remoteContainers || tab == remoteCompose || tab == remoteVolumes || tab == remoteNetworks
}

// hasContainerGroups reports whether the tab folds each resource open into the
// containers that use it: a network's endpoints or an image's containers. A
// volume's users are a column of the volume's own line.
func (tab remoteTab) hasContainerGroups() bool {
	return tab == remoteNetworks || tab == remoteImages
}

// kind is the Docker object kind of an images, volumes or networks tab.
func (tab remoteTab) kind() (remotetools.Kind, bool) {
	switch tab {
	case remoteImages:
		return remotetools.Images, true
	case remoteVolumes:
		return remotetools.Volumes, true
	case remoteNetworks:
		return remotetools.Networks, true
	}
	return 0, false
}

// remoteMaxColumns is the widest table's column count: the container table
// keeps its usage, state, ports and status columns and adds network throughput
// and health at its end.
const remoteMaxColumns = 9

// remoteRow is one entry of either table, as the cells the table paints.
type remoteRow struct {
	cells [remoteMaxColumns]string
	// raw is what the server printed for a cell the table shows in the
	// interface's own words, so search and sort still match the server's.
	raw [remoteMaxColumns]string
	// key identifies the entry across refreshes: the process number or the
	// container's ID (or compose project name / child container ID).
	key           string
	kind          remoteRowKind
	parentKey     string
	containerID   string
	expanded      bool
	selectable    bool
	state         string  // container state ("running","paused","exited") or compose state ("all","partial","stopped")
	health        string  // container health ("healthy","unhealthy","starting") or "" when none
	ports         string  // published ports summary for badge rendering
	networks      string  // networks the container is on, as docker ps lists them
	service       string  // compose service name for child badge
	shortID       string  // short 8-char container ID for inline display
	dangling      bool    // untagged <none>:<none> image
	inUse         bool    // a container uses this image or volume
	usageUnknown  bool    // the volume usage lookup failed
	containerName string  // owning container name for process scope badge
	cpuPercent    float64 // numeric CPU% for warning highlight
	usageText     string  // compose child metrics, displayed beside the state pill
	memberCount   int     // compose group total member count
	runningCount  int     // compose group running member count
	isLastChild   bool    // last child in a compose group (for tree branch drawing)
	ipv4          string  // network member address, without the prefix length
	ipv6          string  // network member IPv6 address when the engine reports one
	mac           string  // network member link address
	listed        bool    // the member is in the container listing too
	orderNumber   float64
	orderText     string
	orderValid    bool
}

// remoteActionScope identifies the remote workspace when an action starts.
// Listing refreshes do not change it, so they cannot discard pending actions.
type remoteActionScope struct {
	session       uint32
	dockerContext string
	engineEpoch   uint64
}

func (view *remoteToolsView) actionScope() remoteActionScope {
	return remoteActionScope{session: view.session, dockerContext: view.dockerContext, engineEpoch: view.engineEpoch}
}

type remoteToolsView struct {
	session  uint32
	title    string
	mode     remoteToolsMode
	tab      remoteTab
	sort     remotetools.SortKey
	ordering [6]components.TableSortState

	procs                  []remotetools.Process
	hasContainerEngine     bool
	runtime                remotetools.Runtime
	runtimeKnown           bool
	dockerContexts         []remotetools.DockerContext
	dockerContextsLoaded   bool
	dockerContext          string
	dockerContextMenuOpen  bool
	containers             []remotetools.Container
	containerUsage         map[string]remotetools.ContainerUsage
	containerUsageError    string
	netRate                map[string]uint64
	prevUsage              map[string]remotetools.ContainerUsage
	prevUsageAt            time.Time
	compose                []remotetools.ComposeProject
	composeGroups          []remotetools.ComposeGroup
	composeExpanded        map[string]bool
	groupExpanded          map[string]bool
	resourceGroups         []remotetools.ResourceGroup
	resourceExpanded       map[string]bool
	containerGroupMode     bool
	containerFilter        remoteContainerFilter
	imageFilter            remoteImageFilter
	processScope           remoteProcessScope
	checkedKeys            map[string]bool
	resources              []remotetools.Resource
	rows                   []remoteRow
	selected               string
	processColumns         [remoteMaxColumns]components.TableColumn
	searches               [6]remoteSearch
	processDetails         remoteProcessDetails
	processDetailsSerial   uint64
	containerDetails       remoteContainerDetails
	containerDetailsSerial uint64
	diskUsage              remoteDiskUsageDialog
	composeConfig          remoteComposeConfigDialog
	imageHistory           remoteImageHistoryDialog
	// tableHandlers, refreshHandlers and autoHandlers take the page controls'
	// input. They are made once, not in each paint.
	tableHandlers   ui.Handlers
	refreshHandlers ui.Handlers
	autoHandlers    ui.Handlers
	// The table is a page List: one ListState per tab keeps each tab's choice
	// and scroll, and rowDecl declares a visible row. They are made once.
	lists      [6]ui.ListState
	rowDecl    func(ui.ListRow)
	rowMenu    func(*ui.MenuItems)
	headerDraw func(*ui.DrawContext)
	borderDraw func(*ui.DrawContext)
	// rowDraws holds one cells painter per row index, made the first time the
	// row shows and kept, so painting an unchanged table allocates nothing.
	// rebuildRemoteRows keeps as many as the rows it builds, and never fewer
	// than remoteRowDrawsKept, so their number is bounded by the longest list
	// that is still showing.
	rowDraws []func(*ui.DrawContext)
	// emptyDraw and loadingDraw paint the placeholders the old table control
	// painted: components.Empty and the centered spinner over its label.
	emptyDraw   func(*ui.DrawContext)
	loadingDraw func(*ui.DrawContext)
	// paintTab is the tab the table declaration laid out; the row and header
	// hooks read it rather than the tab a click may have switched to mid-paint.
	paintTab remoteTab
	// tableColumns, tableHeadings, tableHeaderCells and tableCount are what the
	// current declaration fitted, so the header paint and row cells share them.
	tableColumns     [remoteMaxColumns]components.TableColumn
	tableCellStyles  [remoteMaxColumns]remoteCellStyle
	tableHeadings    [remoteMaxColumns]string
	tableHeaderCells [remoteMaxColumns]components.TableHeader
	tableCount       int
	tableRowHeight   float32
	tableScroll      *ui.ScrollState
	resetScroll      bool
	// columnWidths points at the workbench's chosen widths for each tab. The
	// dialog and every content window share them, so closing and reopening a
	// surface keeps the sizes for the session.
	columnWidths *[6]remoteTableColumnWidths
	columnResize remoteTableColumnResize
	// menuRow and rowMenuAt are the row a secondary press opened the context
	// menu for; rowMenuOpen is the menu's own dismissal state.
	menuRow         int
	rowMenuOpen     bool
	rowMenuAt       gfx.Point
	shellCustomLast string
	// The page's declaration functions are made once too: method values and
	// closures made in each paint allocate.
	tabLabel           func(remoteTab) string
	processScopeLabel  func(remoteProcessScope) string
	containerFilterLbl func(remoteContainerFilter) string
	imageFilterLbl     func(remoteImageFilter) string
	autoMenu           func(*ui.MenuItems)
	processMenu        func(*ui.MenuItems)
	containerMenu      func(*ui.MenuItems)
	autoDraw           func(*ui.DrawContext)
	tableDraw          func(*ui.DrawContext)
	body, footer       func()
	detailsAct         func(gfx.ID)
	// ctx is the page declaration being used while the tools dialog declares
	// itself. The stored body, footer and menu functions read it, because a
	// closure cannot capture a paint's C beyond that paint.
	// tablePressRow is the row a press took, so a release opens the process
	// details only when it is the same row.
	tablePressRow                         int
	sourceTotal                           int
	processesTruncated, commandsTruncated bool
	searchSummary                         string
	aux                                   *auxConnection
	auxFailed                             bool
	collectedAt                           time.Time
	stale                                 bool
	snapshotStatus                        string
	// tabCache is each tab's last completed read, so switching back shows the
	// listing instead of reading it again.
	tabCache [6]remoteTabCache

	loading bool
	// pendingActions maps each target whose change is running to that
	// change's token: only those targets' controls are disabled, so a start on
	// one container leaves the other rows usable while it runs.
	pendingActions map[string]uint64
	// actionSeq numbers changes so an older completion cannot clear the mark a
	// newer change on the same target left after the surface was reopened.
	actionSeq uint64
	// engineEpoch advances on selection changes, including a switch back to
	// the same runtime or context, and when a modal is reopened.
	engineEpoch uint64
	// refreshQueued asks for one more listing read of a tab after the one in
	// flight ends, because a change finished while that read was running.
	refreshQueued         [6]bool
	refreshQueuedExplicit [6]bool
	noDocker              bool
	commandRefused        bool
	// needsPrivilege is set when the engine refused the login user's access to
	// its socket, so the empty state offers the sudo switch.
	needsPrivilege bool
	auto           remoteAutoRefresh
	// serial identifies the surface whose answers may be applied. Switching
	// tabs leaves it alone, so a read for the tab just left still fills that
	// tab's cache; closing the surface, changing Docker context or an explicit
	// refresh bumps it to forget every read in flight.
	serial uint32
	// tabReads holds the token of each tab's read in flight, zero when none.
	tabReads [6]uint32
	readSeq  uint32
	// status is the line under the table: progress, outcome or error.
	status string
	// note is what the last action did; it leads the status once the list has
	// been read again.
	note    string
	failed  bool
	columns [remoteMaxColumns]string
}

// remoteToolsOffered reports whether a session can list processes and
// containers: a live shell on a connected server, a WSL distribution, or a
// local terminal on this computer, where the same commands run locally.
func (state *State) remoteToolsOffered(session *Session) bool {
	if session == nil || session.conn == nil || session.phase != sshconn.PhaseConnected || session.term == nil || !session.term.live {
		return false
	}
	return session.hasServer() || session.isLocal()
}

func (state *State) openRemoteTools(session *Session) {
	state.openRemoteToolsTab(session, state.remote.tab, false)
}

func (state *State) openRemoteToolsTab(session *Session, tab remoteTab, switchTab bool) {
	if !state.remoteToolsOffered(session) {
		return
	}
	if state.options.OpenContentWindow != nil {
		state.openRemoteToolsWindowTab(session, tab, switchTab)
		return
	}
	// Detail generations survive replacing the presentation state. Environment
	// requests from a closed tools surface must never be accepted by a later
	// surface that happens to use the same session and process.
	detailsSerial := state.remote.processDetailsSerial
	containerDetailsSerial := state.remote.containerDetailsSerial
	state.cancelRemoteProcessCommand()
	state.cancelRemoteProcessEnvironment()
	state.cancelRemoteContainerEnvironment()
	state.cancelRemoteContainerInspect()
	state.cancelRemoteContainerProcesses()
	state.closeRemoteDiskUsage()
	state.closeRemoteComposeConfig()
	state.closeRemoteImageHistory()
	state.stopAuxConnection(&state.remote.aux)
	state.remote = remoteToolsView{
		session: session.ID, title: session.Title, mode: remoteModeForTab(tab), tab: tab, sort: state.remote.sort,
		serial: state.remote.serial + 1, actionSeq: state.remote.actionSeq, engineEpoch: state.remote.engineEpoch + 1,
		processDetailsSerial: detailsSerial, containerDetailsSerial: containerDetailsSerial,
	}
	state.modal = modalRemoteTools
	if session.usesAuxiliaryConnection() && !state.ensureRemoteToolsAux(session, true) {
		return
	}
	state.refreshRemoteTools()
	state.prefetchRemoteToolsTabs()
}

// prefetchRemoteToolsTabs starts the first read of the other tab the
// container manager opens with, so switching between containers and images
// shows what the server answered instead of waiting for that listing. The
// read lands in that tab's cache; it does not disturb the tab on screen.
func (state *State) prefetchRemoteToolsTabs() {
	view := &state.remote
	if view.mode != remoteModeContainers {
		return
	}
	var other remoteTab
	switch view.tab {
	case remoteContainers:
		other = remoteImages
	case remoteImages:
		other = remoteContainers
	default:
		return
	}
	if view.tabCache[other].attempted || view.tabReads[other] != 0 {
		return
	}
	state.startRemoteToolsRead(other)
}

func (state *State) remoteToolsVisible() bool {
	return state.modal == modalRemoteTools
}

func (state *State) remoteSession() (*Session, bool) {
	if window := state.remoteWindow; window != nil {
		owner, session, ok := window.source()
		if !ok || !owner.remoteToolsOffered(session) {
			return nil, false
		}
		return &window.session, true
	}
	session, ok := state.sessionByIDPointer(state.remote.session)
	return session, ok && session.conn != nil
}

func (state *State) clickRemoteTools(id gfx.ID) {
	state.clickRemoteToolsMode(id, true)
}

// clickRemoteRowAction dispatches an action triggered directly on a single row
// (inline quick-action buttons or row context menu), always targeting the
// selected row rather than any checked batch selection.
func (state *State) clickRemoteRowAction(id gfx.ID) {
	state.clickRemoteToolsMode(id, false)
}

func (state *State) clickRemoteToolsMode(id gfx.ID, allowBatch bool) {
	view := &state.remote
	m := state.messages.Tools
	if id == hitRemoteSudo || id == hitRemoteContainersSudo {
		if session, ok := state.remoteSession(); ok {
			state.toggleSudoCommands(session, true)
		}
		return
	}
	if id == hitRemoteOpenPeerWindow {
		state.openRemotePeerWindow()
		return
	}
	if id == hitRemoteSelectAll || id == hitRemoteContainersSelectAll {
		state.toggleRemoteSelectAll()
		return
	}
	if id == hitRemoteClearSelection {
		state.clearRemoteSelection()
		return
	}
	if id == hitRemoteComposeExpandAll {
		state.setAllComposeExpanded(true)
		return
	}
	if id == hitRemoteComposeCollapseAll {
		state.setAllComposeExpanded(false)
		return
	}
	if id == hitRemoteGroupExpandAll {
		state.setAllResourceGroupsExpanded(true)
		return
	}
	if id == hitRemoteGroupCollapseAll {
		state.setAllResourceGroupsExpanded(false)
		return
	}
	if id.Scope() == hitRemoteRowCheck || id.Scope() == hitRemoteContainersRowCheck {
		if idx := item(id); idx >= 0 && idx < len(view.rows) {
			row := view.rows[idx]
			state.toggleRemoteRowCheck(row.key, row.kind)
		}
		return
	}
	if id.Scope() == hitRemoteRowExpand {
		if idx := item(id); idx >= 0 && idx < len(view.rows) {
			row := view.rows[idx]
			state.toggleRemoteRowExpand(row.key, row.kind)
		}
		return
	}
	if id == hitRemoteDiskUsage {
		state.openRemoteDiskUsage()
		return
	}
	if id == hitRemoteComposeViewConfig {
		state.openRemoteComposeConfig()
		return
	}
	if id == hitRemoteImageHistory {
		state.openRemoteImageHistory()
		return
	}
	if state.remoteCRI() {
		switch id {
		case hitRemotePause, hitRemoteUnpause, hitRemoteRename, hitRemoteExport, hitRemoteImageTag:
			return
		}
	}
	if remoteMutation(id) && (view.stale || view.collectedAt.IsZero()) {
		view.status, view.failed = m.RemoteRefreshRequired, true
		return
	}
	switch {
	case id == hitRemoteClose || id == hitRemoteDismiss:
		state.closeRemoteToolsSurface()
	case id == hitRemoteTerminate || id == hitRemoteKill:
		signal := remotetools.Terminate
		if id == hitRemoteKill {
			signal = remotetools.Kill
		}
		if allowBatch && state.checkedCount() > 0 {
			state.confirmBatchProcessSignal(signal)
			return
		}
		process, ok := state.selectedProcess()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		if !state.remoteProcessReady(process, view.session) {
			return
		}
		title := m.RemoteConfirmTerminateTitle
		confirmLabel := m.RemoteTerminate
		if id == hitRemoteKill {
			title = m.RemoteConfirmKillTitle
			confirmLabel = m.RemoteForceKill
		}
		sourceID := view.session
		state.confirmRemote(title, fmt.Sprintf(m.RemoteConfirmProcessFmt, process.PID, shortCommand(process.Command)), confirmLabel, func(state *State) {
			if !state.remoteProcessReady(process, sourceID) {
				return
			}
			label := "TERM"
			if signal == remotetools.Kill {
				label = "KILL"
			}
			state.runRemoteAction(fmt.Sprintf(m.RemoteSignalSentFmt, label, process.PID), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.SendSignalToProcess(ctx, runner, process, signal)
			}, remoteProcessPendingKey(remotetools.ProcessKey(process)))
		})
	case id == hitRemoteNiceLower || id == hitRemoteNiceNormal || id == hitRemoteNiceHigher:
		process, ok := state.selectedProcess()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		if !state.remoteProcessReady(process, view.session) {
			return
		}
		nice := 0
		switch id {
		case hitRemoteNiceLower:
			nice = 10
		case hitRemoteNiceHigher:
			nice = -5
		}
		state.runRemoteAction(fmt.Sprintf(m.RemoteReniceDoneFmt, process.PID, nice), func(ctx context.Context, runner remotetools.Runner) error {
			return remotetools.ReniceProcess(ctx, runner, process, nice)
		}, remoteProcessPendingKey(remotetools.ProcessKey(process)))
	case (id == hitRemoteStart || id == hitRemoteStop || id == hitRemoteRestart || id == hitRemoteDown) && view.tab == remoteCompose:
		// If checkboxes are checked in Compose tree, batch-act on those child containers
		// only when triggered from the batch bar (never from a single row's controls).
		if allowBatch && id != hitRemoteDown && state.checkedCount() > 0 {
			action := remotetools.Start
			if id == hitRemoteStop {
				action = remotetools.Stop
			} else if id == hitRemoteRestart {
				action = remotetools.Restart
			}
			state.runOrConfirmBatchContainers(action)
			return
		}
		// If a child container row is selected in Compose tree, act on that container directly.
		if id != hitRemoteDown {
			if child, ok := state.selectedComposeChildContainer(); ok {
				action, label := remotetools.Start, m.RemoteStart
				if id == hitRemoteStop {
					action, label = remotetools.Stop, m.RemoteStop
				} else if id == hitRemoteRestart {
					action, label = remotetools.Restart, m.RemoteRestart
				}
				state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, label+" "+child.Name), func(ctx context.Context, runner remotetools.Runner) error {
					return remotetools.Do(ctx, runner, action, child.ID)
				}, remoteContainerPendingKey(child.ID))
				return
			}
		}
		project, ok := state.selectedCompose()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		action, label := remotetools.ComposeStart, m.RemoteStart
		switch id {
		case hitRemoteStop:
			action, label = remotetools.ComposeStop, m.RemoteStop
		case hitRemoteRestart:
			action, label = remotetools.ComposeRestart, m.RemoteRestart
		case hitRemoteDown:
			action, label = remotetools.ComposeDown, m.RemoteDown
		}
		keys := state.composeProjectActionKeys(project.Name)
		run := func(state *State) {
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, label+" "+project.Name), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.DoCompose(ctx, runner, action, project.Name)
			}, keys...)
		}
		if action == remotetools.ComposeDown {
			state.confirmRemote(m.RemoteConfirmDownTitle, fmt.Sprintf(m.RemoteConfirmDownFmt, project.Name), m.RemoteDown, run)
		} else {
			run(state)
		}
	case id == hitRemoteStart || id == hitRemoteStop || id == hitRemoteRestart || id == hitRemotePause || id == hitRemoteUnpause:
		action, label := remotetools.Start, m.RemoteStart
		switch id {
		case hitRemoteStop:
			action, label = remotetools.Stop, m.RemoteStop
		case hitRemoteRestart:
			action, label = remotetools.Restart, m.RemoteRestart
		case hitRemotePause:
			action, label = remotetools.Pause, m.RemotePause
		case hitRemoteUnpause:
			action, label = remotetools.Unpause, m.RemoteUnpause
		}
		if allowBatch && state.checkedCount() > 0 {
			state.runOrConfirmBatchContainers(action)
			return
		}
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, label+" "+container.Name), func(ctx context.Context, runner remotetools.Runner) error {
			return remotetools.Do(ctx, runner, action, container.ID)
		}, remoteContainerPendingKey(container.ID))
	case id == hitRemoteRename && (view.tab == remoteContainers || view.tab == remoteCompose):
		state.askRenameContainer()
	case id == hitRemotePruneDangling:
		state.askPruneDanglingImages()
	case id == hitRemotePull:
		state.askPullImage()
	case id == hitRemoteExport:
		state.askExportImage()
	case id == hitRemoteImageTag:
		state.askTagImage()
	case id == hitRemoteCreate:
		state.askCreateResource()
	case id == hitRemoteRemove && view.tab != remoteContainers && view.tab != remoteCompose:
		if allowBatch && state.checkedCount() > 0 {
			state.confirmBatchRemoveResources()
			return
		}
		// A member row opened under a resource is a container, so its remove
		// addresses that container rather than the resource it sits under.
		if container, isChild := state.selectedGroupChildContainer(); isChild {
			state.confirmRemoteRemoveContainer(container)
			return
		}
		state.removeSelectedResource()
	case id == hitRemoteRemove:
		if allowBatch && state.checkedCount() > 0 {
			state.runOrConfirmBatchContainers(remotetools.Remove)
			return
		}
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		state.confirmRemoteRemoveContainer(container)
	case id == hitRemoteLogs:
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		state.followContainerLog(container)
	case id == hitRemoteShell && (view.tab == remoteContainers || view.tab == remoteCompose || view.tab.hasContainerGroups()):
		source, ok := state.remoteSession()
		if !ok || !containerShellSupported(source) {
			view.status, view.failed = m.RemoteShellUnsupportedHost, true
			return
		}
		container, ok := state.selectedContainer()
		if !ok || !container.Running() {
			view.status, view.failed = m.RemoteShellRequiresRunning, true
			return
		}
		state.openContainerShell(container)
	case id == hitRemoteContainerDetails && (view.tab == remoteContainers || view.tab == remoteCompose || view.tab.hasContainerGroups()):
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		state.openRemoteContainerDetails(container)
	}
}

func shortCommand(command string) string {
	runes := []rune(command)
	if len(runes) > 60 {
		return string(runes[:60]) + "…"
	}
	return command
}

// confirmRemote asks before something destructive; yes runs the action, and
// either answer returns to the tools.
func (state *State) confirmRemote(title, description, confirm string, yes func(*State)) {
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	state.openForm(formDialog{
		title: title, description: description, submit: confirm, danger: true,
		run: func(state *State, _ *formDialog) string {
			state.restoreRemoteToolsSurface()
			yes(state)
			return ""
		},
		cancel: back,
	})
}

// restoreRemoteToolsSurface returns a form or confirmation to the tools
// surface that opened it.
func (state *State) restoreRemoteToolsSurface() {
	state.modal = modalRemoteTools
}

func (state *State) selectedProcess() (remotetools.Process, bool) {
	if state.remote.selected == "" {
		return remotetools.Process{}, false
	}
	pidText, identity, _ := strings.Cut(state.remote.selected, ":")
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		return remotetools.Process{}, false
	}
	for _, process := range state.remote.procs {
		if process.PID == pid && process.StartIdentity == identity {
			return process, true
		}
	}
	return remotetools.Process{}, false
}

// askPullImage asks for an image reference, then types the pull into the
// terminal, as the container log is: a pull is as long as the network and
// prints progress the user may want to stop.
func (state *State) askPullImage() {
	m := state.messages.Tools
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	state.openForm(formDialog{
		title: m.RemotePullTitle, description: m.RemotePullDescription, submit: m.RemotePull,
		run: func(state *State, form *formDialog) string {
			if state.remote.stale || state.remote.collectedAt.IsZero() {
				return m.RemoteRefreshRequired
			}
			reference := strings.TrimSpace(form.value(0))
			if !remotetools.ValidReference(reference) {
				return m.RemoteBadImage
			}
			state.runContainerTerminalAction(remoteImages, "", remotePullPendingKey,
				func(_ context.Context, _ remotetools.Runner, runtime remotetools.Runtime) (string, error) {
					command, _ := remotetools.PullCommand(runtime, reference)
					return command, nil
				},
				func(state *State, session *Session, command string) error {
					if !state.typeRemoteCommand(session, command, false) {
						return errors.New(state.messages.History.StatusNotConnected)
					}
					state.status = command
					return nil
				})
			// The command is built off the window thread, and its result is
			// applied only where the tools are on show: the form gives way to them
			// rather than to nothing, as its cancel does.
			back(state)
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteImageField, placeholder: m.RemoteImagePlaceholder})
}

// selectedResource is the selected image, volume or network row.
func (state *State) selectedResource() (remotetools.Resource, bool) {
	for _, candidate := range state.remote.resources {
		if candidate.Key == state.remote.selected {
			return candidate, true
		}
	}
	return remotetools.Resource{}, false
}

// askExportImage asks where on the server to write the selected image, then
// types the export into the terminal, as the pull is: an archive is as large as
// the image and the user may want to stop it. Getting the file to this computer
// is the Files panel's download.
func (state *State) askExportImage() {
	m := state.messages.Tools
	image, ok := state.selectedResource()
	if !ok {
		state.remote.status, state.remote.failed = m.RemoteNeedSelection, true
		return
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	form := state.openForm(formDialog{
		title: m.RemoteExportTitle, description: m.RemoteExportDescription, submit: m.RemoteExport,
		run: func(state *State, form *formDialog) string {
			if state.remote.stale || state.remote.collectedAt.IsZero() {
				return m.RemoteRefreshRequired
			}
			target := strings.TrimSpace(form.value(0))
			if !remotetools.ValidSavePath(target) {
				return m.RemoteBadExportPath
			}
			state.runContainerTerminalAction(remoteImages, "", remoteResourcePendingKey(remoteImages, image.Key),
				func(_ context.Context, _ remotetools.Runner, runtime remotetools.Runtime) (string, error) {
					command, _ := remotetools.SaveCommand(runtime, image.Key, target)
					return command, nil
				},
				func(state *State, session *Session, command string) error {
					if !state.typeRemoteCommand(session, command, false) {
						return errors.New(state.messages.History.StatusNotConnected)
					}
					state.status = command
					return nil
				})
			back(state)
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteExportPathField, path: true})
	form.set(0, remotetools.SaveFileName(image.Key))
}

// askCreateResource asks for a name, then creates the volume or network.
func (state *State) askCreateResource() {
	m := state.messages.Tools
	kind, ok := state.remote.tab.kind()
	if !ok || kind == remotetools.Images {
		return
	}
	title, description := m.RemoteCreateVolumeTitle, m.RemoteCreateVolumeDescription
	if kind == remotetools.Networks {
		title, description = m.RemoteCreateNetworkTitle, m.RemoteCreateNetworkDescription
	}
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	tab := state.remote.tab
	state.openForm(formDialog{
		title: title, description: description, submit: m.RemoteCreate,
		run: func(state *State, form *formDialog) string {
			name := strings.TrimSpace(form.value(0))
			if !remotetools.ValidName(name) {
				return m.RemoteBadName
			}
			state.restoreRemoteToolsSurface()
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteCreate+" "+name), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.CreateResource(ctx, runner, kind, name)
			}, remoteCreatePendingKey(tab))
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteNameField})
}

// removeSelectedResource asks, then removes the selected image, volume or
// network. Docker refuses what is in use; its reason becomes the status line.
func (state *State) removeSelectedResource() {
	view := &state.remote
	m := state.messages.Tools
	kind, ok := view.tab.kind()
	if !ok {
		return
	}
	resource, found := state.selectedResource()
	if !found {
		view.status, view.failed = m.RemoteNeedSelection, true
		return
	}
	if resource.InUse {
		if kind == remotetools.Volumes {
			view.status, view.failed = m.RemoteVolumeInUseRemove, true
		} else {
			view.status, view.failed = m.RemoteImageInUseRemove, true
		}
		return
	}
	if resource.VolumeUsageError != nil {
		view.status, view.failed = state.volumeUsageErrorText(resource.VolumeUsageError), true
		return
	}
	title, format := m.RemoteConfirmRemoveImageTitle, m.RemoteConfirmRemoveImageFmt
	if state.remoteCRI() {
		format = m.RemoteConfirmRemoveImageCRIFmt
	}
	switch kind {
	case remotetools.Volumes:
		title, format = m.RemoteConfirmRemoveVolumeTitle, m.RemoteConfirmRemoveVolumeFmt
	case remotetools.Networks:
		title, format = m.RemoteConfirmRemoveNetworkTitle, m.RemoteConfirmRemoveNetworkFmt
	}
	tab := view.tab
	state.confirmRemote(title, fmt.Sprintf(format, resource.Cells[0]), m.RemoteRemove, func(state *State) {
		state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteRemove+" "+resource.Cells[0]), func(ctx context.Context, runner remotetools.Runner) error {
			return remotetools.RemoveResource(ctx, runner, kind, resource.Key)
		}, remoteResourcePendingKey(tab, resource.Key))
	})
}

func (state *State) selectedCompose() (remotetools.ComposeProject, bool) {
	for _, group := range state.remote.composeGroups {
		if state.remote.selected == group.Project.Name {
			return group.Project, true
		}
	}
	for _, project := range state.remote.compose {
		if state.remote.selected == project.Name {
			return project, true
		}
	}
	return remotetools.ComposeProject{}, false
}

func (state *State) selectedComposeChildContainer() (remotetools.Container, bool) {
	if state.remote.tab != remoteCompose {
		return remotetools.Container{}, false
	}
	for _, row := range state.remote.rows {
		if row.key == state.remote.selected && row.kind == remoteRowComposeChild && row.containerID != "" {
			for _, c := range state.remote.containers {
				if c.ID == row.containerID {
					return c, true
				}
			}
		}
	}
	return remotetools.Container{}, false
}

func (state *State) selectedContainer() (remotetools.Container, bool) {
	if state.remote.tab == remoteCompose {
		return state.selectedComposeChildContainer()
	}
	if state.remote.tab.hasContainerGroups() {
		return state.selectedGroupChildContainer()
	}
	for _, container := range state.remote.containers {
		if state.remote.selected == container.ID {
			return container, true
		}
	}
	return remotetools.Container{}, false
}

func (state *State) remoteBaseRunner(session *Session) sessionRunner {
	if w := state.remoteWindow; w != nil && w.aux != nil && w.aux.ready && w.aux.conn != nil {
		return commandRunnerForConnection(session, w.aux.conn)
	}
	if state.remoteWindow == nil && state.remote.aux != nil && state.remote.aux.ready && state.remote.aux.conn != nil {
		return commandRunnerForConnection(session, state.remote.aux.conn)
	}
	return commandRunnerFor(session)
}

func (state *State) remoteCommandRunner(session *Session) remotetools.Runner {
	runner := remotetools.ForContainerTool(state.remoteBaseRunner(session), commandSystem(session).String(), containerToolForSession(session))
	if state.remote.mode == remoteModeContainers {
		runner = remotetools.ForContext(runner, state.remote.dockerContext)
	}
	return runner
}

func (state *State) activeDockerContext() string {
	view := &state.remote
	if view.dockerContext != "" {
		return view.dockerContext
	}
	for _, ctx := range view.dockerContexts {
		if ctx.Current {
			return ctx.Name
		}
	}
	if len(view.dockerContexts) > 0 {
		return view.dockerContexts[0].Name
	}
	return ""
}

func (state *State) selectDockerContext(name string) {
	view := &state.remote
	if !remotetools.ValidContextName(name) || view.dockerContext == name {
		return
	}
	view.dockerContext = name
	view.engineEpoch++
	view.note = ""
	view.dockerContextMenuOpen = false
	state.closeRemoteContainerDetails()
	state.closeRemoteDiskUsage()
	state.closeRemoteComposeConfig()
	state.closeRemoteImageHistory()
	view.selected = ""
	clear(view.checkedKeys)
	view.pendingActions = nil
	view.refreshQueued, view.refreshQueuedExplicit = [6]bool{}, [6]bool{}
	view.serial++
	view.tabReads = [6]uint32{}
	view.rows = nil
	view.procs, view.containers, view.compose, view.composeGroups, view.resourceGroups, view.resources = nil, nil, nil, nil, nil, nil
	view.containerUsage, view.containerUsageError = nil, ""
	view.netRate = nil
	view.processesTruncated, view.commandsTruncated = false, false
	view.resetScroll = true
	view.noDocker, view.needsPrivilege, view.commandRefused = false, false, false
	view.collectedAt, view.stale, view.snapshotStatus = time.Time{}, false, ""
	view.prevUsage, view.prevUsageAt = nil, time.Time{}
	for tab := range view.tabCache {
		if remoteTab(tab) != remoteProcesses {
			view.tabCache[tab] = remoteTabCache{}
		}
	}
	state.refreshRemoteTools()
}

// selectRemoteContainerTool switches this session's container manager between
// automatic discovery and a fixed CLI. The choice is not written to
// the host: it lasts for the session, and the view is read again from scratch
// because every cached listing belongs to the runtime that produced it.
func (state *State) selectRemoteContainerTool(tool string) {
	session, ok := state.remoteSession()
	if !ok || !slices.Contains(hostContainerTools(commandSystem(session)), tool) || containerToolForSession(session) == tool {
		return
	}
	if w := state.remoteWindow; w != nil {
		owner, source, found := w.source()
		if !found || !owner.remoteToolsOffered(source) {
			return
		}
		source.containerToolOverride = &tool
	}
	session.containerToolOverride = &tool
	view := &state.remote
	view.engineEpoch++
	view.note = ""
	view.runtimeKnown, view.runtime = false, remotetools.RuntimeDocker
	switch tool {
	case "docker":
		view.runtimeKnown, view.runtime = true, remotetools.RuntimeDocker
	case "crictl":
		view.runtimeKnown, view.runtime = true, remotetools.RuntimeContainerdCRI
	}
	switch view.tab {
	case remoteContainers, remoteImages:
	default:
		if tool == "crictl" {
			view.tab = remoteContainers
		}
	}
	state.closeRemoteContainerDetails()
	state.closeRemoteDiskUsage()
	state.closeRemoteComposeConfig()
	state.closeRemoteImageHistory()
	view.dockerContext = ""
	view.dockerContexts, view.dockerContextsLoaded = nil, false
	view.dockerContextMenuOpen = false
	view.selected = ""
	clear(view.checkedKeys)
	view.pendingActions = nil
	view.refreshQueued, view.refreshQueuedExplicit = [6]bool{}, [6]bool{}
	view.serial++
	view.tabReads = [6]uint32{}
	view.rows = nil
	view.procs, view.containers, view.compose, view.composeGroups, view.resourceGroups, view.resources = nil, nil, nil, nil, nil, nil
	view.containerUsage, view.containerUsageError = nil, ""
	view.netRate = nil
	view.processesTruncated, view.commandsTruncated = false, false
	view.resetScroll = true
	view.noDocker, view.needsPrivilege, view.commandRefused = false, false, false
	view.collectedAt, view.stale, view.snapshotStatus = time.Time{}, false, ""
	view.prevUsage, view.prevUsageAt = nil, time.Time{}
	for tab := range view.tabCache {
		view.tabCache[tab] = remoteTabCache{}
	}
	state.refreshRemoteTools()
}

func (state *State) declareRemoteDockerContextMenu(menu *ui.MenuItems) {
	active := state.activeDockerContext()
	for _, ctx := range state.remote.dockerContexts {
		item := ctx
		if menu.Item(item.Name).Chosen(item.Name == active).Clicked() {
			state.selectDockerContext(item.Name)
		}
	}
}

// refreshRemoteTools reads the current tab again, off the window thread.
func (state *State) refreshRemoteTools() {
	state.startRemoteToolsRead(state.remote.tab)
}

// startRemoteToolsRead runs one tab's listing commands off the window thread.
// A read for the tab on screen drives its loading state; a read for another
// tab (the prefetch of the tab the container manager opens with, or one a
// switch left behind) fills that tab's cache without disturbing the view.
func (state *State) startRemoteToolsRead(tab remoteTab) {
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	m := state.messages.Tools
	if session.usesAuxiliaryConnection() {
		if !state.ensureRemoteToolsAux(session, false) {
			return
		}
	} else if session.interactiveOnlySession() {
		if view.tab == tab {
			view.commandRefused = true
			view.loading, view.failed, view.status = false, true, m.RemoteErrCommandRefused
			state.storeRemoteTab(tab)
		}
		return
	}
	view.readSeq++
	token := view.readSeq
	view.tabReads[tab] = token
	visible := view.tab == tab
	if visible {
		view.loading, view.failed, view.status = true, false, m.RemoteLoading
		view.refreshQueued[tab], view.refreshQueuedExplicit[tab] = false, false
	}
	serial, key, sourceID := view.serial, view.sort, session.ID
	unprobedGateway := session.unprobedGateway()
	hadSnapshot := !view.collectedAt.IsZero() || view.runtimeKnown
	loadContexts := view.mode == remoteModeContainers && !view.dockerContextsLoaded && visible
	baseTool := containerToolForSession(session)
	baseRunner := remotetools.ForContainerTool(state.remoteBaseRunner(session), commandSystem(session).String(), baseTool)
	runner := remotetools.ForContext(baseRunner, view.dockerContext)
	if view.mode != remoteModeContainers {
		runner = baseRunner
	}
	go func() {
		timeout := remoteTimeout
		if unprobedGateway && !hadSnapshot {
			timeout = 6 * time.Second
		}
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), timeout)
		defer cancel()
		var (
			procs           []remotetools.Process
			hasEngine       bool
			runtime         remotetools.Runtime
			runtimeKnown    bool
			probeFailed     bool
			snapshot        remotetools.ProcessSnapshot
			containers      []remotetools.Container
			compose         []remotetools.ComposeProject
			composeGroups   []remotetools.ComposeGroup
			resourceGroups  []remotetools.ResourceGroup
			resources       []remotetools.Resource
			usages          []remotetools.ContainerUsage
			contexts        []remotetools.DockerContext
			contextsChecked bool
			contextsOK      bool
			usageErr        error
			err             error
		)
		// A read that runs several container commands resolves the engine once.
		if tab.bindsEngine() {
			runner, runtime, err = remotetools.ResolveEngine(ctx, runner)
			if err == nil {
				runtimeKnown = true
			} else {
				probeFailed = true
			}
		}
		if err == nil {
			var contextsWG sync.WaitGroup
			if loadContexts && (!runtimeKnown || runtime == remotetools.RuntimeDocker) {
				contextsWG.Add(1)
				go func() {
					defer contextsWG.Done()
					if list, ctxErr := remotetools.Contexts(ctx, baseRunner); ctxErr == nil {
						contexts = list
						contextsOK = true
					}
					contextsChecked = true
				}()
			}
			if kind, isResource := tab.kind(); isResource {
				switch tab {
				case remoteNetworks:
					// The network listing, its one inspect and the container
					// listing are independent; the members join them in memory.
					var waiting sync.WaitGroup
					var inventory remotetools.NetworkInventory
					var networksErr, containersErr error
					waiting.Add(2)
					go func() {
						defer waiting.Done()
						inventory, networksErr = remotetools.ReadNetworks(ctx, runner)
					}()
					go func() {
						defer waiting.Done()
						containers, containersErr = remotetools.Containers(ctx, runner)
					}()
					waiting.Wait()
					resources, err = inventory.Networks, networksErr
					if err == nil && containersErr == nil {
						resourceGroups = remotetools.BuildNetworkGroups(inventory, containers)
					} else if err == nil {
						// A container listing that failed still leaves the
						// members, without the columns it would have filled.
						resourceGroups = remotetools.BuildNetworkGroups(inventory, nil)
					}
				case remoteImages:
					// The listing and the containers built from it are separate
					// reads; the members join them in memory.
					var waiting sync.WaitGroup
					var containersErr error
					waiting.Add(2)
					go func() {
						defer waiting.Done()
						resources, err = remotetools.Resources(ctx, runner, kind)
					}()
					go func() {
						defer waiting.Done()
						containers, containersErr = remotetools.Containers(ctx, runner)
					}()
					waiting.Wait()
					if err != nil {
						break
					}
					if containersErr != nil {
						containers = nil
					}
					resourceGroups = remotetools.BuildImageGroups(resources, containers)
				default:
					resources, err = remotetools.Resources(ctx, runner, kind)
				}
			} else if tab == remoteCompose {
				var waiting sync.WaitGroup
				var composeErr, containersErr error
				waiting.Add(3)
				go func() {
					defer waiting.Done()
					compose, composeErr = remotetools.Compose(ctx, runner)
				}()
				go func() {
					defer waiting.Done()
					containers, containersErr = remotetools.Containers(ctx, runner)
				}()
				go func() {
					defer waiting.Done()
					usages, usageErr = remotetools.ContainerUsages(ctx, runner)
				}()
				waiting.Wait()
				composeGroups = remotetools.BuildComposeGroups(compose, containers)
				// Allow synthetic Compose groups from container labels even when
				// docker compose ls is missing or unsupported, while keeping real
				// engine errors visible when there are no groups at all.
				if composeErr != nil {
					if len(composeGroups) > 0 && (errors.Is(composeErr, remotetools.ErrNoCompose) || errors.Is(composeErr, remotetools.ErrComposeListUnsupported)) {
						err = nil
					} else {
						err = composeErr
					}
				} else if containersErr != nil && len(compose) == 0 {
					err = containersErr
				}
			} else if tab == remoteProcesses {
				// Fetch socket owners independently of ps and container discovery.
				ports := make(chan map[int]string, 1)
				go func() {
					portCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
					defer cancel()
					ports <- remotetools.ReadProcessPorts(portCtx, runner)
				}()
				snapshot, err = remotetools.ReadSafeProcessSnapshot(ctx, runner, key)
				procs = snapshot.Processes
				if err == nil && len(procs) > 0 {
					annotateCtx, annotateCancel := context.WithTimeout(ctx, 3*time.Second)
					procs, hasEngine = remotetools.AnnotateProcessContainers(annotateCtx, runner, procs)
					annotateCancel()
					byPID := <-ports
					for i := range procs {
						procs[i].ListeningPorts = byPID[procs[i].PID]
					}
				}
			} else {
				// The list and its usage sample are independent commands; one
				// stats sample can take seconds, so both are read at once.
				var waiting sync.WaitGroup
				waiting.Add(2)
				go func() {
					defer waiting.Done()
					containers, err = remotetools.Containers(ctx, runner)
				}()
				go func() {
					defer waiting.Done()
					usages, usageErr = remotetools.ContainerUsages(ctx, runner)
				}()
				waiting.Wait()
			}
			contextsWG.Wait()
		}
		if err != nil && !errors.Is(err, sshconn.ErrCommandRefused) && unprobedGateway && !hadSnapshot {
			if probeFailed && baseTool == "" && !errors.Is(err, remotetools.ErrNoContainerRuntime) && !errors.Is(err, remotetools.ErrContainerPermission) {
				err = sshconn.ErrCommandRefused
			} else if !probeFailed && (errors.Is(err, remotetools.ErrMalformed) || errors.Is(err, context.DeadlineExceeded)) {
				err = sshconn.ErrCommandRefused
			}
		}
		collectedAt := time.Now()
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			if state.closed || view.serial != serial || view.session != sourceID || view.tabReads[tab] != token {
				return
			}
			view.tabReads[tab] = 0
			if contextsChecked {
				view.dockerContextsLoaded = true
			}
			if contextsOK {
				view.dockerContexts = contexts
				if view.dockerContext != "" {
					found := false
					for _, c := range contexts {
						if c.Name == view.dockerContext {
							found = true
							break
						}
					}
					if !found {
						view.dockerContext = ""
					}
				}
				if view.dockerContext == "" {
					view.dockerContext = state.activeDockerContext()
				}
			}
			if runtimeKnown {
				view.runtime, view.runtimeKnown = runtime, true
			}
			if view.mode == remoteModeContainers && state.remoteCRI() &&
				view.tab != remoteContainers && view.tab != remoteImages {
				view.tab = remoteContainers
				state.applyRemoteTab()
				return
			}
			visible := view.tab == tab
			if visible {
				view.loading = false
				view.commandRefused = errors.Is(err, sshconn.ErrCommandRefused)
				if tab != remoteProcesses {
					view.noDocker = errors.Is(err, remotetools.ErrNoContainerRuntime)
				}
				view.needsPrivilege = tab != remoteProcesses && errors.Is(err, remotetools.ErrContainerPermission)
			}
			previousCollectedAt := view.tabCache[tab].collectedAt
			if visible {
				previousCollectedAt = view.collectedAt
			}
			needsPrivilege := tab != remoteProcesses && errors.Is(err, remotetools.ErrContainerPermission)
			if err != nil {
				if !visible {
					if state.dropStaleQueuedRemoteRead(tab) {
						return
					}
					entry := view.tabCache[tab]
					entry.attempted = true
					entry.failed, entry.status = true, state.remoteErrorText(err)
					entry.stale = !entry.collectedAt.IsZero()
					entry.needsPrivilege = needsPrivilege
					view.tabCache[tab] = entry
					return
				}
				// A failed read keeps the rows the tab already showed, marked stale.
				view.failed, view.status = true, state.remoteErrorText(err)
				view.stale = !previousCollectedAt.IsZero()
				view.needsPrivilege = needsPrivilege
				state.updateRemoteSnapshotStatus()
				state.rebuildRemoteRows()
				state.storeRemoteTab(tab)
				state.flushQueuedRemoteRefresh(tab)
				return
			}
			entry := remoteTabCache{attempted: true, needsPrivilege: needsPrivilege}
			entry.procs, entry.hasContainerEngine = procs, hasEngine
			entry.containers, entry.compose, entry.composeGroups = containers, compose, composeGroups
			entry.resourceGroups, entry.resources = resourceGroups, resources
			entry.processesTruncated, entry.commandsTruncated = snapshot.Truncated, snapshot.CommandsTruncated
			entry.collectedAt = collectedAt
			if tab == remoteContainers || tab == remoteCompose {
				entry.containerUsage = mergeContainerUsage(containers, usages)
				if usageErr != nil && tab == remoteContainers {
					entry.containerUsageError = state.remoteErrorText(usageErr)
				}
				prevUsage, prevUsageAt := view.tabCache[tab].prevUsage, view.tabCache[tab].prevUsageAt
				if visible {
					prevUsage, prevUsageAt = view.prevUsage, view.prevUsageAt
				}
				entry.netRate = containerNetRates(prevUsage, prevUsageAt, entry.containerUsage, collectedAt)
				entry.prevUsage, entry.prevUsageAt = entry.containerUsage, collectedAt
			}
			view.tabCache[tab] = entry
			if !visible {
				if state.dropStaleQueuedRemoteRead(tab) {
					return
				}
				entry.status, entry.failed = state.remoteTabEntryStatus(tab, &entry)
				view.tabCache[tab] = entry
				return
			}
			state.restoreRemoteTab(tab)
			state.pruneStaleCheckedKeys()
			state.updateRemoteSnapshotStatus()
			state.rebuildRemoteRows()
			m := state.messages.Tools
			empty := state.remoteTabEmptyMessage(tab)
			switch {
			case empty != "" && view.sourceTotal == 0:
				view.status = empty
			default:
				// The count beside the snapshot's time says what was read.
				view.status = ""
			}
			if view.containerUsageError != "" && view.sourceTotal > 0 {
				view.status += " " + fmt.Sprintf(m.RemoteContainerUsageFailedFmt, view.containerUsageError)
			}
			for _, resource := range resources {
				if resource.VolumeUsageError != nil {
					view.status, view.failed = state.volumeUsageErrorText(resource.VolumeUsageError), true
					break
				}
			}
			if len(view.pendingActions) > 0 && view.status == "" {
				view.status = m.RemoteLoading
			}
			// A note from a finished change is kept for the read queued after
			// the one that was already running when it finished.
			if view.note != "" && !view.refreshQueued[tab] {
				view.status, view.note = view.note+" "+view.status, ""
			}
			state.storeRemoteTab(tab)
			state.flushQueuedRemoteRefresh(tab)
		})
	}()
}

// dropStaleQueuedRemoteRead forgets a tab's answer that landed after a change
// finished while the read was running. Returning to the tab reads the server
// again instead of showing the state before the change.
func (state *State) dropStaleQueuedRemoteRead(tab remoteTab) bool {
	view := &state.remote
	if !view.refreshQueued[tab] {
		return false
	}
	view.refreshQueued[tab], view.refreshQueuedExplicit[tab] = false, false
	view.tabCache[tab] = remoteTabCache{}
	return true
}

// remoteTabEmptyMessage is the status line a tab shows when its read returned
// no entries.
func (state *State) remoteTabEmptyMessage(tab remoteTab) string {
	m := state.messages.Tools
	switch tab {
	case remoteContainers:
		return m.RemoteEmptyContainers
	case remoteCompose:
		return m.RemoteEmptyCompose
	case remoteImages:
		return m.RemoteEmptyImages
	case remoteVolumes:
		return m.RemoteEmptyVolumes
	case remoteNetworks:
		return m.RemoteEmptyNetworks
	}
	return ""
}

// remoteTabEntryStatus decides the status line of a read that finished while
// another tab was on screen. The tab's rows are not rebuilt, so the count the
// empty-list message depends on comes from the read itself.
func (state *State) remoteTabEntryStatus(tab remoteTab, entry *remoteTabCache) (string, bool) {
	total := state.remoteTabSourceTotal(tab, entry)
	status := ""
	if empty := state.remoteTabEmptyMessage(tab); empty != "" && total == 0 {
		status = empty
	}
	if entry.containerUsageError != "" && total > 0 {
		status += " " + fmt.Sprintf(state.messages.Tools.RemoteContainerUsageFailedFmt, entry.containerUsageError)
	}
	failed := false
	for _, resource := range entry.resources {
		if resource.VolumeUsageError != nil {
			status, failed = state.volumeUsageErrorText(resource.VolumeUsageError), true
			break
		}
	}
	return status, failed
}

// remoteTabSourceTotal counts the entries of a cached read that the tab's
// filters keep, the number rebuildRemoteRows records as sourceTotal.
func (state *State) remoteTabSourceTotal(tab remoteTab, entry *remoteTabCache) int {
	view := &state.remote
	switch tab {
	case remoteContainers:
		total := 0
		for _, container := range entry.containers {
			if remoteContainerMatchesFilter(view.containerFilter, container) {
				total++
			}
		}
		return total
	case remoteCompose:
		groups := entry.composeGroups
		if len(groups) == 0 && len(entry.compose) > 0 {
			groups = remotetools.BuildComposeGroups(entry.compose, entry.containers)
		}
		return len(groups)
	case remoteImages:
		groups := entry.resourceGroups
		if len(groups) == 0 && len(entry.resources) > 0 {
			groups = remotetools.BuildImageGroups(entry.resources, entry.containers)
		}
		total := 0
		for _, group := range groups {
			if view.imageFilter == imageFilterDangling && !group.Resource.Dangling {
				continue
			}
			total++
		}
		return total
	case remoteNetworks:
		groups := entry.resourceGroups
		if len(groups) == 0 && len(entry.resources) > 0 {
			groups = remotetools.BuildNetworkGroups(remotetools.NetworkInventory{Networks: entry.resources}, entry.containers)
		}
		return len(groups)
	case remoteVolumes:
		return len(entry.resources)
	}
	return 0
}

// runRemoteAction runs a change on the server and then reads the list again.
// keys name every target the change touches: only their controls wait for it,
// while other targets stay usable and their changes run alongside it.
func (state *State) runRemoteAction(done string, action func(context.Context, remotetools.Runner) error, keys ...string) {
	view := &state.remote
	if view.stale || view.collectedAt.IsZero() {
		view.status, view.failed = state.messages.Tools.RemoteRefreshRequired, true
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	token := state.beginRemoteAction(keys)
	if token == 0 {
		return
	}
	tab, scope := view.tab, view.actionScope()
	view.failed, view.status = false, state.messages.Tools.RemoteLoading
	runner := state.remoteCommandRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
		defer cancel()
		err := action(ctx, runner)
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			state.endRemoteAction(keys, token)
			if view.actionScope() != scope {
				return
			}
			if view.tab != tab || !state.remoteToolsVisible() {
				// The change ran while another tab was shown; the tab it
				// changed no longer holds what the server answered before it.
				if view.tab != tab {
					view.tabCache[tab] = remoteTabCache{}
					view.tabReads[tab] = 0
					if view.refreshQueued[tab] {
						view.refreshQueued[tab], view.refreshQueuedExplicit[tab] = false, false
					}
				}
				return
			}
			if err != nil {
				view.failed, view.status = true, state.remoteErrorText(err)
				if tab == remoteProcesses {
					view.stale, view.selected = true, ""
					state.updateRemoteSnapshotStatus()
					state.rebuildRemoteRows()
				}
				return
			}
			state.requestRemoteRefresh(false)
			state.setRemoteActionNote(done)
		})
	}()
}

func (state *State) ensureRemoteToolsAux(session *Session, allowDial bool) bool {
	if !session.usesAuxiliaryConnection() {
		return true
	}
	view := &state.remote
	if w := state.remoteWindow; w != nil {
		if w.aux != nil && w.aux.ready {
			return true
		}
		if w.aux != nil {
			view.loading, view.failed, view.status = true, false, w.owner.messages.AuxConnConnecting
			return false
		}
		if view.auxFailed || !allowDial {
			return false
		}
		owner, source, ok := w.source()
		if !ok {
			return false
		}
		aux, err := owner.dialAuxConnection(source, w.invalidate)
		if err != nil {
			view.auxFailed = true
			view.auto.enabled = false
			view.loading, view.failed, view.status = false, true, owner.auxConnErrorText(err)
			return false
		}
		w.aux = aux
		view.auxFailed = false
		view.loading, view.failed, view.status = true, false, owner.messages.AuxConnConnecting
		return false
	}
	if view.aux != nil && view.aux.ready {
		return true
	}
	if view.aux != nil {
		view.loading, view.failed, view.status = true, false, state.messages.AuxConnConnecting
		return false
	}
	if view.auxFailed || !allowDial {
		return false
	}
	aux, err := state.dialAuxConnection(session, nil)
	if err != nil {
		view.auxFailed = true
		view.auto.enabled = false
		view.loading, view.failed, view.status = false, true, state.auxConnErrorText(err)
		return false
	}
	view.aux = aux
	view.auxFailed = false
	view.loading, view.failed, view.status = true, false, state.messages.AuxConnConnecting
	return false
}

func (state *State) pumpRemoteToolsAux() {
	if state.remote.aux != nil {
		if state.modal != modalRemoteTools {
			state.stopAuxConnection(&state.remote.aux)
		} else {
			event, err := state.pumpAuxConnection(state.remote.aux)
			switch event {
			case auxEventConnected:
				state.refreshRemoteTools()
				state.prefetchRemoteToolsTabs()
			case auxEventFailed:
				state.stopAuxConnection(&state.remote.aux)
				state.remote.auxFailed = true
				state.remote.auto.enabled = false
				state.remote.loading, state.remote.failed, state.remote.status = false, true, state.auxConnErrorText(err)
			}
		}
	}
	for _, w := range state.remoteWindows {
		if w == nil || w.closed || w.aux == nil {
			continue
		}
		event, err := state.pumpAuxConnection(w.aux)
		switch event {
		case auxEventConnected:
			w.ui.refreshRemoteTools()
			w.ui.prefetchRemoteToolsTabs()
			if w.invalidate != nil {
				w.invalidate()
			}
		case auxEventFailed:
			state.stopAuxConnection(&w.aux)
			w.ui.remote.auxFailed = true
			w.ui.remote.auto.enabled = false
			w.ui.remote.loading, w.ui.remote.failed, w.ui.remote.status = false, true, state.auxConnErrorText(err)
			if w.invalidate != nil {
				w.invalidate()
			}
		}
	}
}

func (state *State) closeRemoteToolsSurface() {
	state.stopAuxConnection(&state.remote.aux)
	state.remote.auxFailed = false
	state.remote.auto.enabled, state.remote.auto.open = false, false
	state.remote.tablePressRow = -1
	state.closeRemoteProcessDetails()
	state.closeRemoteContainerDetails()
	state.closeRemoteDiskUsage()
	state.closeRemoteComposeConfig()
	state.closeRemoteImageHistory()
	state.remote.serial++
	state.closeModal()
}

func (state *State) volumeUsageErrorText(err error) string {
	return fmt.Sprintf(state.messages.Tools.RemoteVolumeUsageFailedFmt, state.remoteErrorText(err))
}

func (state *State) remoteErrorText(err error) string {
	m := state.messages.Tools
	var failure *remotetools.Failure
	switch {
	case errors.Is(err, remotetools.ErrProcessChanged):
		return m.RemoteProcessChanged
	case errors.Is(err, remotetools.ErrProcessUnverifiable):
		return m.RemoteProcessUnverifiable
	case errors.Is(err, remotetools.ErrProcessEnvironmentUnsupported):
		return m.RemoteProcessEnvironmentUnsupported
	case errors.Is(err, remotetools.ErrProcessEnvironmentUnreadable):
		return m.RemoteProcessEnvironmentUnreadable
	case errors.Is(err, remotetools.ErrProcessEnvironmentTooLarge):
		return m.RemoteProcessEnvironmentTooLarge
	case errors.Is(err, remotetools.ErrNoCompose):
		return m.RemoteErrNoCompose
	case errors.Is(err, remotetools.ErrComposeListUnsupported):
		return m.RemoteErrComposeListUnsupported
	case errors.Is(err, sshconn.ErrCommandRefused):
		return m.RemoteErrCommandRefused
	case errors.Is(err, remotetools.ErrMalformed):
		return m.RemoteErrMalformed
	case errors.Is(err, remotetools.ErrNoContainerRuntime):
		return m.RemoteErrNoDocker
	case errors.Is(err, remotetools.ErrEngineUnsupported):
		return m.RemoteErrEngineUnsupported
	case errors.Is(err, remotetools.ErrNoShell):
		return m.RemoteErrNoShell
	case errors.Is(err, remotetools.ErrUnsupported) && errors.As(err, &failure):
		return fmt.Sprintf(m.RemoteErrUnsupportedFmt, failure.Message)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf(m.RemoteErrFailedFmt, "timeout")
	}
	return fmt.Sprintf(m.RemoteErrFailedFmt, err)
}

const composeChildRowPrefix = "compose-child:"

func remoteContainerRowKey(tab remoteTab, containerID string) string {
	if tab == remoteCompose {
		return composeChildRowPrefix + containerID
	}
	return containerID
}

// A change is keyed by the target it touches, so only that target's controls
// wait for it: one container's start never disables another container's row.
const (
	remotePrunePendingKey = "prune:images"
	remotePullPendingKey  = "pull:images"
)

func remoteContainerPendingKey(id string) string { return "container:" + id }
func remoteComposePendingKey(name string) string { return "compose:" + name }
func remoteProcessPendingKey(key string) string  { return "process:" + key }
func remoteResourcePendingKey(tab remoteTab, key string) string {
	return "resource:" + strconv.Itoa(int(tab)) + ":" + key
}
func remoteCreatePendingKey(tab remoteTab) string { return "create:" + strconv.Itoa(int(tab)) }

func (view *remoteToolsView) actionPending(key string) bool { return view.pendingActions[key] != 0 }

// beginRemoteAction marks each target key as changing and returns the change's
// token. A zero token means one of the keys is already changing; the caller
// ignores the click rather than starting a second change on the same target.
func (state *State) beginRemoteAction(keys []string) uint64 {
	view := &state.remote
	for _, key := range keys {
		if view.actionPending(key) {
			return 0
		}
	}
	view.actionSeq++
	token := view.actionSeq
	if view.pendingActions == nil {
		view.pendingActions = make(map[string]uint64)
	}
	for _, key := range keys {
		view.pendingActions[key] = token
	}
	return token
}

// endRemoteAction clears the keys this change marked, leaving any newer change
// on a reopened surface alone.
func (state *State) endRemoteAction(keys []string, token uint64) {
	view := &state.remote
	for _, key := range keys {
		if view.pendingActions[key] == token {
			delete(view.pendingActions, key)
		}
	}
}

// setRemoteActionNote records what a finished change did. Changes run side by
// side, so a note already waiting for the next read is kept beside this one.
func (state *State) setRemoteActionNote(done string) {
	view := &state.remote
	if view.note == "" {
		view.note = done
		return
	}
	view.note += " " + done
}

// remoteComposeProjectPending reports whether the project or one of its
// containers has a change running: starting a project must wait for a member
// that is already changing, and starting a member must wait for its project.
func (state *State) remoteComposeProjectPending(name string) bool {
	view := &state.remote
	if view.actionPending(remoteComposePendingKey(name)) {
		return true
	}
	for _, container := range view.containers {
		if container.ComposeProject == name && view.actionPending(remoteContainerPendingKey(container.ID)) {
			return true
		}
	}
	return false
}

// composeProjectActionKeys names a project and its listed containers, so a
// project-wide change disables the project row and each container it touches.
func (state *State) composeProjectActionKeys(name string) []string {
	keys := []string{remoteComposePendingKey(name)}
	for _, container := range state.remote.containers {
		if container.ComposeProject == name {
			keys = append(keys, remoteContainerPendingKey(container.ID))
		}
	}
	return keys
}

// remoteRowActionPending reports whether the row's own target has a change
// running and reports progress.
func (state *State) remoteRowActionPending(row *remoteRow, tab remoteTab) bool {
	view := &state.remote
	if len(view.pendingActions) == 0 {
		return false
	}
	if tab == remoteProcesses {
		return view.actionPending(remoteProcessPendingKey(row.key))
	}
	if row.kind == remoteRowComposeProject || row.kind == remoteRowGroupHeader {
		name := row.parentKey
		if row.kind == remoteRowComposeProject {
			name = row.key
		}
		return state.remoteComposeProjectPending(name)
	}
	if row.containerID != "" {
		return view.actionPending(remoteContainerPendingKey(row.containerID))
	}
	if tab == remoteImages || tab == remoteVolumes || tab == remoteNetworks {
		return view.actionPending(remoteResourcePendingKey(tab, row.key))
	}
	return false
}

func (state *State) remoteSelectedRow() (remoteRow, bool) {
	view := &state.remote
	for index := range view.rows {
		if view.rows[index].key == view.selected {
			return view.rows[index], true
		}
	}
	return remoteRow{}, false
}

// remoteSelectedActionPending reports whether the selected row is changing;
// its footer and context-menu actions wait for it, while other rows do not.
func (state *State) remoteSelectedActionPending() bool {
	if len(state.remote.pendingActions) == 0 {
		return false
	}
	row, ok := state.remoteSelectedRow()
	if !ok {
		return false
	}
	return state.remoteRowActionPending(&row, state.remote.tab)
}

// remoteCheckedActionPending reports whether any checked target is changing.
func (state *State) remoteCheckedActionPending() bool {
	view := &state.remote
	if len(view.pendingActions) == 0 {
		return false
	}
	switch view.tab {
	case remoteContainers, remoteCompose:
		for _, container := range state.checkedContainers() {
			if view.actionPending(remoteContainerPendingKey(container.ID)) {
				return true
			}
		}
	case remoteProcesses:
		for _, process := range state.checkedProcesses() {
			if view.actionPending(remoteProcessPendingKey(remotetools.ProcessKey(process))) {
				return true
			}
		}
	default:
		for _, resource := range state.checkedResources() {
			if view.actionPending(remoteResourcePendingKey(view.tab, resource.Key)) {
				return true
			}
		}
	}
	return false
}

// requestRemoteRefresh reads the list again now, or once the read in flight
// ends. A change that finishes during a read must not be lost behind that
// read's older answer, and queueing one re-read keeps a burst of changes from
// starting a read each.
func (state *State) requestRemoteRefresh(explicit bool) {
	view := &state.remote
	tab := view.tab
	if view.tabReads[tab] != 0 {
		view.refreshQueued[tab] = true
		view.refreshQueuedExplicit[tab] = view.refreshQueuedExplicit[tab] || explicit
		return
	}
	if explicit {
		state.refreshRemoteToolsExplicit()
		return
	}
	state.startRemoteToolsRead(tab)
}

func (state *State) flushQueuedRemoteRefresh(tab remoteTab) {
	view := &state.remote
	if !view.refreshQueued[tab] {
		return
	}
	explicit := view.refreshQueuedExplicit[tab]
	view.refreshQueued[tab], view.refreshQueuedExplicit[tab] = false, false
	if view.tab != tab {
		return
	}
	state.requestRemoteRefresh(explicit)
}

var containerShellPresets = [...]string{"bash", "sh", "ash", "zsh"}

func (state *State) remoteShellSupported() bool {
	source, ok := state.remoteSession()
	return ok && containerShellSupported(source)
}

func (state *State) effectiveContainerShellConfig() (containerShellMode, string) {
	if w := state.remoteWindow; w != nil {
		return w.owner.containerShellMode, strings.TrimSpace(w.owner.containerShellCommand)
	}
	return state.containerShellMode, strings.TrimSpace(state.containerShellCommand)
}

func (state *State) lastCustomContainerShell() string {
	if cmd := strings.TrimSpace(state.remote.shellCustomLast); cmd != "" {
		return cmd
	}
	if w := state.remoteWindow; w != nil {
		if cmd := strings.TrimSpace(w.owner.remote.shellCustomLast); cmd != "" {
			return cmd
		}
	}
	_, configured := state.effectiveContainerShellConfig()
	return configured
}

func (state *State) rememberCustomContainerShell(command string) {
	state.remote.shellCustomLast = command
	if w := state.remoteWindow; w != nil {
		w.owner.remote.shellCustomLast = command
	}
}

func (state *State) declareContainerShellMenuItems(menu *ui.MenuItems, after func(func())) {
	m := state.messages.Tools
	run := func(fn func()) {
		if after != nil {
			after(fn)
			return
		}
		fn()
	}
	prepare := func() (remotetools.Container, bool) {
		if !state.remoteShellSupported() {
			state.remote.status, state.remote.failed = m.RemoteShellUnsupportedHost, true
			return remotetools.Container{}, false
		}
		container, ok := state.selectedContainer()
		if !ok || !container.Running() {
			state.remote.status, state.remote.failed = m.RemoteShellRequiresRunning, true
			return remotetools.Container{}, false
		}
		return container, true
	}
	for _, shell := range containerShellPresets {
		chosen := shell
		if menu.Item(chosen).Icon(lucideIcons[iconTerminal]).Clicked() {
			run(func() {
				if container, ok := prepare(); ok {
					state.openContainerShellWith(container, chosen)
				}
			})
		}
	}
	menu.Separator()
	if menu.Item(m.RemoteShellCustom).Icon(lucideIcons[iconPencil]).Clicked() {
		run(func() {
			if container, ok := prepare(); ok {
				state.askCustomContainerShell(container)
			}
		})
	}
}

func (state *State) openContainerShell(container remotetools.Container) {
	mode, customCmd := state.effectiveContainerShellConfig()
	if mode == containerShellCustom {
		if customCmd == "" {
			state.askCustomContainerShell(container)
			return
		}
		if _, ok := remotetools.ParseCustomShellCommand(customCmd); !ok {
			state.remote.status, state.remote.failed = state.messages.Tools.RemoteShellCustomInvalid, true
			return
		}
		state.openContainerShellCustom(container, customCmd)
		return
	}
	preferred := mode.String()
	state.runContainerShell(container, func(ctx context.Context, runner remotetools.Runner, runtime remotetools.Runtime) (string, []string, error) {
		if preferred == "" {
			return remotetools.ShellCommandArgv(ctx, runner, runtime, container.ID)
		}
		return remotetools.ShellCommandPreferArgv(ctx, runner, runtime, container.ID, preferred)
	})
}

func (state *State) openContainerShellWith(container remotetools.Container, shell string) {
	state.runContainerShell(container, func(ctx context.Context, runner remotetools.Runner, runtime remotetools.Runtime) (string, []string, error) {
		return remotetools.ShellCommandWithArgv(ctx, runner, runtime, container.ID, shell)
	})
}

func (state *State) openContainerShellCustom(container remotetools.Container, command string) {
	state.runContainerShell(container, func(ctx context.Context, runner remotetools.Runner, runtime remotetools.Runtime) (string, []string, error) {
		return remotetools.CustomShellCommandArgv(ctx, runner, runtime, container.ID, command)
	})
}

// Keep the engine resolved for this shell. The tools window can change
// Docker contexts or close before the user opens the file panel.
func (state *State) runContainerShell(container remotetools.Container, build func(context.Context, remotetools.Runner, remotetools.Runtime) (string, []string, error)) {
	target := sftpContainerTarget{id: container.ID, name: container.Name}
	var argv []string
	state.runContainerTerminalAction(state.remote.tab, state.containerRowKey(container.ID), remoteContainerPendingKey(container.ID),
		func(ctx context.Context, runner remotetools.Runner, runtime remotetools.Runtime) (string, error) {
			if program, _, dockerContext, ok := remotetools.ResolvedEngine(runner); ok {
				target.engine = sftpContainerEngine{program: program, dockerContext: dockerContext, runtime: runtime}
			}
			cmd, args, err := build(ctx, runner, runtime)
			argv = args
			return cmd, err
		},
		func(state *State, session *Session, command string) error {
			return state.openRemoteContainerTab(session.ID, target, command, argv)
		})
}

func (state *State) askCustomContainerShell(container remotetools.Container) {
	m := state.messages.Tools
	back := func(state *State) { state.restoreRemoteToolsSurface() }
	form := state.openForm(formDialog{
		title: m.RemoteShellCustomTitle, description: m.RemoteShellCustomDescription, submit: m.RemoteShellCustomSubmit,
		run: func(state *State, form *formDialog) string {
			if state.remote.stale || state.remote.collectedAt.IsZero() {
				return m.RemoteRefreshRequired
			}
			command := strings.TrimSpace(form.value(0))
			if _, ok := remotetools.ParseCustomShellCommand(command); !ok {
				return m.RemoteShellCustomInvalid
			}
			state.rememberCustomContainerShell(command)
			state.openContainerShellCustom(container, command)
			back(state)
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteShellCustomField, placeholder: m.RemoteShellCustomPlaceholder})
	if last := state.lastCustomContainerShell(); last != "" {
		form.set(0, last)
	}
}

// followContainerLog types the log command into the session's terminal, where
// the user can read, scroll and stop it as they would any command.
func (state *State) followContainerLog(container remotetools.Container) {
	tab := state.remote.tab
	state.runContainerTerminalAction(tab, state.containerRowKey(container.ID), remoteContainerPendingKey(container.ID),
		func(_ context.Context, _ remotetools.Runner, runtime remotetools.Runtime) (string, error) {
			command, ok := remotetools.LogsCommand(runtime, container.ID)
			if !ok {
				return "", fmt.Errorf("remotetools: %q is not a container id", container.ID)
			}
			return command, nil
		},
		func(state *State, session *Session, command string) error {
			if !state.typeRemoteCommand(session, command, true) {
				return errors.New(state.messages.History.StatusNotConnected)
			}
			state.status = fmt.Sprintf(state.messages.Tools.RemoteLogsFmt, container.Name)
			return nil
		})
}

// runContainerTerminalAction finds the container engine the server runs, builds
// a terminal command for it off the window thread, and applies the command
// where the tab's selection still holds. An empty selected means the action
// does not target a row.
func (state *State) runContainerTerminalAction(
	tab remoteTab, selected, key string,
	build func(context.Context, remotetools.Runner, remotetools.Runtime) (string, error),
	apply func(*State, *Session, string) error,
) {
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	keys := []string{key}
	token := state.beginRemoteAction(keys)
	if token == 0 {
		return
	}
	scope := view.actionScope()
	view.failed, view.status = false, state.messages.Tools.RemoteLoading
	runner := state.remoteCommandRunner(session)
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
		defer cancel()
		var command string
		// A container action may inspect and try several shells; resolve the
		// engine once for all of them instead of once per command.
		runner, runtime, err := remotetools.ResolveEngine(ctx, runner)
		if err == nil {
			command, err = build(ctx, runner, runtime)
			if err == nil {
				command = remotetools.CommandWithContext(runtime, command, scope.dockerContext)
			}
		}
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			state.endRemoteAction(keys, token)
			if !state.remoteToolsVisible() || view.actionScope() != scope || view.tab != tab {
				return
			}
			if selected != "" && view.selected != selected || state.activeSessionID != scope.session {
				view.status, view.failed = "", false
				return
			}
			if err == nil {
				if session, found := state.remoteSession(); found {
					err = apply(state, session, command)
				} else {
					err = errors.New(state.messages.History.StatusNotConnected)
				}
			}
			if err != nil {
				view.failed, view.status = true, state.remoteErrorText(err)
				return
			}
			// The terminal has its command; the footer's "reading" was about
			// finding it, and stays on show when the window is brought back.
			view.status = ""
			state.finishRemoteTerminalAction()
		})
	}()
}

// remoteRowDrawsKept is how many row painters stay however few rows show.
const remoteRowDrawsKept = 1024

func (state *State) rebuildRemoteRows() {
	view := &state.remote
	view.rows = view.rows[:0]
	query := strings.ToLower(strings.TrimSpace(view.searches[view.tab].queryEditor().String()))
	defer func() {
		// A long list shown once must not keep a painter per row afterwards.
		// A short one keeps a floor of them, so a search or a tab switch that
		// shortens the list for a moment makes few of them again.
		if keep := max(len(view.rows), remoteRowDrawsKept); len(view.rowDraws) > keep {
			clear(view.rowDraws[keep:])
			view.rowDraws = view.rowDraws[:keep]
		}
	}()
	if view.tab == remoteProcesses {
		for _, process := range view.procs {
			if view.processScope == processScopeHost && process.ContainerName != "" {
				continue
			}
			if view.processScope == processScopeContainer && process.ContainerName == "" {
				continue
			}
			cmdCell := process.Command
			view.rows = append(view.rows, remoteRow{
				key:           remotetools.ProcessKey(process),
				kind:          remoteRowNormal,
				containerID:   process.ContainerID,
				containerName: process.ContainerName,
				cpuPercent:    process.CPU,
				selectable:    process.PID > 1 && process.StartIdentity != "",
				cells: [remoteMaxColumns]string{
					strconv.Itoa(process.PID), process.User, strconv.FormatFloat(process.CPU, 'f', 1, 64),
					strconv.FormatFloat(process.Memory, 'f', 1, 64), process.Elapsed, process.ListeningPorts, cmdCell,
				},
			})
		}
		state.filterRemoteRows()
		state.sortRemoteRows()
		state.pruneHiddenCheckedKeys()
		return
	}
	if view.tab == remoteCompose {
		groups := view.composeGroups
		if len(groups) == 0 && len(view.compose) > 0 {
			groups = remotetools.BuildComposeGroups(view.compose, view.containers)
		}
		view.sourceTotal = len(groups)
		for _, group := range groups {
			project := group.Project
			running := 0
			for _, member := range group.Containers {
				if member.Running() {
					running++
				}
			}
			status := project.Status
			if len(group.Containers) > 0 {
				badge := fmt.Sprintf(state.messages.Tools.RemoteComposeMembersFmt, running, len(group.Containers))
				if status == "" {
					status = badge
				} else {
					status = badge + " · " + status
				}
			}
			projectMatches := query == "" ||
				strings.Contains(strings.ToLower(project.Name), query) ||
				strings.Contains(strings.ToLower(status), query) ||
				strings.Contains(strings.ToLower(project.ConfigFiles), query)
			var matchedChildren []remotetools.Container
			for _, member := range group.Containers {
				if query == "" || containerMatchesQuery(member, query) {
					matchedChildren = append(matchedChildren, member)
				}
			}
			if !projectMatches && len(matchedChildren) == 0 {
				continue
			}
			expanded := view.composeExpanded[project.Name] || (query != "" && len(matchedChildren) > 0)
			groupState := "stopped"
			if len(group.Containers) > 0 && running == len(group.Containers) {
				groupState = "all"
			} else if running > 0 {
				groupState = "partial"
			}
			view.rows = append(view.rows, remoteRow{
				key:          project.Name,
				kind:         remoteRowComposeProject,
				expanded:     expanded,
				selectable:   len(group.Containers) > 0,
				state:        groupState,
				memberCount:  len(group.Containers),
				runningCount: running,
				cells:        [remoteMaxColumns]string{project.Name, status, project.ConfigFiles},
			})
			if expanded {
				children := group.Containers
				if query != "" && !projectMatches {
					children = matchedChildren
				}
				for idx, member := range children {
					label := member.Name
					statusCell := member.Status
					var usageText string
					var cpuPct float64
					if usage, ok := view.containerUsage[member.ID]; ok {
						cpuPct = usage.CPUPercent
						usageText = fmt.Sprintf("CPU %s%% · %s", formatContainerCPU(usage.CPUPercent), usage.MemoryUsed)
						statusCell = member.State + " " + usageText
					}
					shortID := member.ID
					if len(shortID) > 8 {
						shortID = shortID[:8]
					}
					view.rows = append(view.rows, remoteRow{
						key:         remoteContainerRowKey(remoteCompose, member.ID),
						kind:        remoteRowComposeChild,
						parentKey:   project.Name,
						containerID: member.ID,
						selectable:  true,
						state:       member.State,
						service:     member.ComposeService,
						shortID:     shortID,
						ports:       member.Ports,
						cpuPercent:  cpuPct,
						usageText:   usageText,
						isLastChild: idx == len(children)-1,
						cells:       [remoteMaxColumns]string{label, statusCell, member.Image},
					})
				}
			}
		}
		state.finalizeRemoteSearchSummary()
		state.pruneHiddenCheckedKeys()
		return
	}
	if view.tab.hasContainerGroups() {
		groups := state.sortedResourceGroups()
		view.sourceTotal = 0
		for _, group := range groups {
			resource := group.Resource
			if view.tab == remoteImages && view.imageFilter == imageFilterDangling && !resource.Dangling {
				continue
			}
			view.sourceTotal++
			running := 0
			for _, member := range group.Members {
				if member.Container.Running() {
					running++
				}
			}
			row := remoteRow{
				key:          resource.Key,
				kind:         remoteRowResourceGroup,
				selectable:   true,
				dangling:     resource.Dangling,
				inUse:        resource.InUse,
				state:        groupState(running, len(group.Members)),
				memberCount:  len(group.Members),
				runningCount: running,
				cells:        resourceGroupRowCells(resource),
			}
			switch view.tab {
			case remoteNetworks:
				// The usage column sits between the subnet and the ID; the listing
				// carries the other cells in order.
				base := resourceGroupRowCells(resource)
				row.cells = [remoteMaxColumns]string{
					base[0], base[1], state.groupUsageLabel(&row), base[2], base[3], base[4],
				}
			case remoteImages:
				// The usage cell the listing does not carry comes after the
				// age. Its text is the badge's label, so search and assistive
				// reading see the state.
				if resource.InUse {
					row.cells[4] = state.messages.Tools.RemoteColInUse
				} else {
					row.cells[4] = state.messages.Tools.RemoteUnused
				}
				if row.memberCount > 0 {
					row.cells[4] = fmt.Sprintf("%s (%d)", row.cells[4], row.memberCount)
				}
			}
			resourceMatches := query == "" || resourceRowMatchesQuery(row.cells, query)
			var matchedMembers []remotetools.Member
			for _, member := range group.Members {
				if query == "" || memberMatchesQuery(member, query) {
					matchedMembers = append(matchedMembers, member)
				}
			}
			if !resourceMatches && len(matchedMembers) == 0 {
				continue
			}
			groupKey := state.resourceGroupKey(resource.Key)
			row.expanded = len(group.Members) > 0 &&
				(view.resourceExpanded[groupKey] || (query != "" && len(matchedMembers) > 0))
			view.rows = append(view.rows, row)
			if !row.expanded {
				continue
			}
			members := group.Members
			if query != "" && !resourceMatches {
				members = matchedMembers
			}
			resourceName := ""
			if len(resource.Cells) > 0 {
				resourceName = resource.Cells[0]
			}
			for index, member := range members {
				view.rows = append(view.rows, containerChildRow(
					view.tab, resource.Key, resourceName, member, index == len(members)-1, state.messages.Tools,
				))
			}
		}
		state.finalizeRemoteSearchSummary()
		state.pruneHiddenCheckedKeys()
		return
	}
	if _, isResource := view.tab.kind(); isResource {
		// The volumes tab lists its resources as they are: the volumes' users
		// are the listing's own usage column, not rows folded open under them.
		for _, resource := range view.resources {
			row := remoteRow{
				key:        resource.Key,
				kind:       remoteRowNormal,
				selectable: true,
				dangling:   resource.Dangling,
				inUse:      resource.InUse,
				cells:      resourceGroupRowCells(resource),
			}
			row.usageUnknown = resource.VolumeUsageError != nil
			if !resource.InUse {
				row.cells[3] = state.messages.Tools.RemoteUnused
				if row.usageUnknown {
					row.cells[3] = state.messages.Tools.RemoteVolumeUsageUnknown
				}
			} else if row.usageUnknown && row.cells[3] != "" {
				row.cells[3] = fmt.Sprintf(state.messages.Tools.RemoteVolumeUsagePartialFmt, row.cells[3])
			}
			view.rows = append(view.rows, row)
		}
		state.filterRemoteRows()
		state.sortRemoteRows()
		state.pruneHiddenCheckedKeys()
		return
	}
	// Containers tab: filter by state, optionally group by Compose project.
	var filtered []remotetools.Container
	for _, container := range view.containers {
		if !remoteContainerMatchesFilter(view.containerFilter, container) {
			continue
		}
		filtered = append(filtered, container)
	}
	makeContainerRow := func(container remotetools.Container, kind remoteRowKind, parent string, isLast bool) remoteRow {
		cpu, memory := "—", "—"
		var cpuPct float64
		if usage, ok := view.containerUsage[container.ID]; ok {
			cpuPct = usage.CPUPercent
			cpu = formatContainerCPU(usage.CPUPercent)
			memory = usage.MemoryUsed
			if usage.MemoryLimit != "" {
				memory += " / " + usage.MemoryLimit
			}
		}
		netCell, netRaw := "—", ""
		if rate, ok := view.netRate[container.ID]; ok {
			netCell = formatContainerNetRate(rate)
			netRaw = strconv.FormatUint(rate, 10)
		}
		health := remoteContainerHealth(container.Status)
		shortID := container.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		return remoteRow{
			key:         container.ID,
			kind:        kind,
			parentKey:   parent,
			containerID: container.ID,
			selectable:  true,
			state:       container.State,
			health:      health,
			ports:       container.Ports,
			networks:    container.Networks,
			service:     container.ComposeService,
			shortID:     shortID,
			cpuPercent:  cpuPct,
			isLastChild: isLast,
			cells: [remoteMaxColumns]string{
				container.Name, container.Image, cpu, memory,
				remoteContainerStateText(container.State, state.messages.Tools), container.ID,
				netCell, remoteContainerHealthText(health, state.messages.Tools),
				remoteContainerStatusText(container.Status, state.messages.Tools),
			},
			raw: [remoteMaxColumns]string{4: container.State, 6: netRaw, 7: health, 8: container.Status},
		}
	}
	if view.containerGroupMode && !state.remoteCRI() {
		groups := remotetools.BuildComposeGroups(nil, filtered)
		var standalone []remotetools.Container
		for _, c := range filtered {
			if c.ComposeProject == "" {
				standalone = append(standalone, c)
			}
		}
		view.sourceTotal = len(filtered)
		for _, g := range groups {
			var members []remotetools.Container
			for _, m := range g.Containers {
				if query == "" || containerMatchesQuery(m, query) || strings.Contains(strings.ToLower(g.Project.Name), query) {
					members = append(members, m)
				}
			}
			if len(members) == 0 {
				continue
			}
			running := 0
			for _, m := range members {
				if m.Running() {
					running++
				}
			}
			expanded := true
			if collapsed, set := view.groupExpanded[g.Project.Name]; set {
				expanded = collapsed
			}
			if query != "" {
				expanded = true
			}
			groupState := "stopped"
			if running == len(members) {
				groupState = "all"
			} else if running > 0 {
				groupState = "partial"
			}
			view.rows = append(view.rows, remoteRow{
				key:          "group:" + g.Project.Name,
				kind:         remoteRowGroupHeader,
				parentKey:    g.Project.Name,
				expanded:     expanded,
				selectable:   true,
				state:        groupState,
				memberCount:  len(members),
				runningCount: running,
				cells: [remoteMaxColumns]string{
					g.Project.Name,
					fmt.Sprintf(state.messages.Tools.RemoteComposeMembersFmt, running, len(members)),
					"", "", "", "", "",
				},
			})
			if expanded {
				for idx, m := range members {
					view.rows = append(view.rows, makeContainerRow(m, remoteRowComposeChild, g.Project.Name, idx == len(members)-1))
				}
			}
		}
		for _, c := range standalone {
			if query == "" || containerMatchesQuery(c, query) {
				view.rows = append(view.rows, makeContainerRow(c, remoteRowNormal, "", false))
			}
		}
		state.finalizeRemoteSearchSummary()
		state.pruneHiddenCheckedKeys()
		return
	}
	for _, container := range filtered {
		view.rows = append(view.rows, makeContainerRow(container, remoteRowNormal, "", false))
	}
	state.filterRemoteRows()
	state.sortRemoteRows()
	state.pruneHiddenCheckedKeys()
}

func containerMatchesQuery(c remotetools.Container, query string) bool {
	return strings.Contains(strings.ToLower(c.Name), query) ||
		strings.Contains(strings.ToLower(c.Image), query) ||
		strings.Contains(strings.ToLower(c.ID), query) ||
		strings.Contains(strings.ToLower(c.State), query) ||
		strings.Contains(strings.ToLower(c.Status), query) ||
		strings.Contains(strings.ToLower(c.Ports), query) ||
		strings.Contains(strings.ToLower(c.ComposeProject), query) ||
		strings.Contains(strings.ToLower(c.ComposeService), query)
}

func (state *State) remoteToolActions() (actions [10]components.ButtonAction, count int) {
	return state.remoteToolActionsMode(true)
}

// remoteRowToolActions returns the actions for the single selected/right-clicked
// row, never substituting the footer's batch bar when other rows are checked.
func (state *State) remoteRowToolActions() (actions [10]components.ButtonAction, count int) {
	return state.remoteToolActionsMode(false)
}

func (state *State) remoteToolActionsMode(allowBatch bool) (actions [10]components.ButtonAction, count int) {
	m, view := state.messages.Tools, &state.remote
	source, connected := state.remoteSession()
	selectedPending := state.remoteSelectedActionPending()
	add := func(action components.ButtonAction) {
		if count < len(actions) {
			actions[count] = action
			count++
		}
	}
	// When rows are checked via checkboxes, switch footer to the batch context bar.
	if allowBatch {
		if n := state.checkedCount(); n > 0 {
			add(components.ButtonAction{ID: hitRemoteClearSelection, Label: fmt.Sprintf("%s (%d)", m.RemoteClearSelection, n), Variant: components.ButtonSecondary})
			switch view.tab {
			case remoteProcesses:
				add(components.ButtonAction{ID: hitRemoteTerminate, Label: m.RemoteTerminate, Variant: components.ButtonDefault})
				add(components.ButtonAction{ID: hitRemoteKill, Label: m.RemoteForceKill, Variant: components.ButtonDanger})
			case remoteContainers, remoteCompose:
				add(components.ButtonAction{ID: hitRemoteStart, Label: m.RemoteStart, Variant: components.ButtonDefault})
				add(components.ButtonAction{ID: hitRemoteStop, Label: m.RemoteStop, Variant: components.ButtonDefault})
				add(components.ButtonAction{ID: hitRemoteRestart, Label: m.RemoteRestart, Variant: components.ButtonDefault})
				add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger})
			default:
				removeDisabled := false
				if view.tab == remoteImages || view.tab == remoteVolumes {
					for _, resource := range state.checkedResources() {
						removeDisabled = removeDisabled || resource.InUse || resource.VolumeUsageError != nil
					}
				}
				add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger, Disabled: removeDisabled})
			}
			checkedPending := state.remoteCheckedActionPending()
			for i := 1; i < count; i++ {
				actions[i].Disabled = actions[i].Disabled || checkedPending || view.stale || view.collectedAt.IsZero() || !connected || view.noDocker && view.tab != remoteProcesses
			}
			return actions, count
		}
	}

	add(components.ButtonAction{ID: hitRemoteClose, Label: m.RemoteClose, Variant: components.ButtonSecondary})
	processBlocked := false
	if view.tab == remoteProcesses {
		process, selected := state.selectedProcess()
		processBlocked = !selected || process.PID <= 1 || process.StartIdentity == ""
		add(components.ButtonAction{ID: hitRemoteTerminate, Label: m.RemoteTerminate, Variant: components.ButtonDefault})
		add(components.ButtonAction{ID: hitRemoteKill, Label: m.RemoteForceKill, Variant: components.ButtonDanger})
		add(components.ButtonAction{ID: hitRemoteNiceLower, Label: m.RemoteReniceLower, Variant: components.ButtonDefault})
		add(components.ButtonAction{ID: hitRemoteNiceNormal, Label: m.RemoteReniceNormal, Variant: components.ButtonDefault})
		add(components.ButtonAction{ID: hitRemoteNiceHigher, Label: m.RemoteReniceHigher, Variant: components.ButtonDefault})
	} else if view.tab == remoteCompose {
		if child, isChild := state.selectedComposeChildContainer(); isChild {
			add(components.ButtonAction{ID: hitRemoteContainerDetails, Label: m.RemoteContainerDetails, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteStart, Label: m.RemoteStart, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteStop, Label: m.RemoteStop, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteRestart, Label: m.RemoteRestart, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteLogs, Label: m.RemoteLogs, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteShell, Label: m.RemoteEnterShell, Variant: components.ButtonDefault, Disabled: !child.Running() || selectedPending || !connected || !containerShellSupported(source)})
			add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger})
		} else {
			project, selected := state.selectedCompose()
			add(components.ButtonAction{ID: hitRemoteComposeViewConfig, Label: m.RemoteComposeViewConfig, Variant: components.ButtonDefault, Disabled: !selected || strings.TrimSpace(project.ConfigFiles) == ""})
			add(components.ButtonAction{ID: hitRemoteStart, Label: m.RemoteStart, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteStop, Label: m.RemoteStop, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteRestart, Label: m.RemoteRestart, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteDown, Label: m.RemoteDown, Variant: components.ButtonDanger})
		}
	} else if view.tab.hasContainerGroups() {
		// A member row is a container and offers the container's actions; the
		// resource row itself keeps the resource's own.
		if child, isChild := state.selectedGroupChildContainer(); isChild {
			add(components.ButtonAction{ID: hitRemoteContainerDetails, Label: m.RemoteContainerDetails, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteStart, Label: m.RemoteStart, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteStop, Label: m.RemoteStop, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteRestart, Label: m.RemoteRestart, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteLogs, Label: m.RemoteLogs, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteShell, Label: m.RemoteEnterShell, Variant: components.ButtonDefault, Disabled: !child.Running() || selectedPending || !connected || !containerShellSupported(source)})
			add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger})
		} else if view.tab == remoteImages {
			// An image row keeps the image's actions; its members have their own.
			add(components.ButtonAction{ID: hitRemotePull, Label: m.RemotePull, Variant: components.ButtonDefault})
			if !state.remoteCRI() {
				_, selected := state.selectedResource()
				add(components.ButtonAction{ID: hitRemoteImageHistory, Label: m.RemoteImageHistory, Variant: components.ButtonDefault, Disabled: !selected})
				add(components.ButtonAction{ID: hitRemoteImageTag, Label: m.RemoteImageTag, Variant: components.ButtonDefault, Disabled: !selected})
				add(components.ButtonAction{ID: hitRemoteExport, Label: m.RemoteExport, Variant: components.ButtonDefault, Disabled: !selected})
			}
			removeDisabled := false
			if resource, ok := state.selectedResource(); ok {
				removeDisabled = resource.InUse || resource.VolumeUsageError != nil
			}
			add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger, Disabled: removeDisabled})
		} else {
			// A network row keeps the network's own actions.
			add(components.ButtonAction{ID: hitRemoteCreate, Label: m.RemoteCreate, Variant: components.ButtonDefault})
			add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger})
		}
	} else if _, isResource := view.tab.kind(); isResource {
		// The volumes tab keeps the resource's own actions: which containers use a
		// volume is a cell of its line, not rows folded open under it.
		add(components.ButtonAction{ID: hitRemoteCreate, Label: m.RemoteCreate, Variant: components.ButtonDefault})
		removeDisabled := false
		if resource, ok := state.selectedResource(); ok {
			removeDisabled = resource.InUse || resource.VolumeUsageError != nil
		}
		add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger, Disabled: removeDisabled})
	} else if view.tab == remoteContainers {
		container, selected := state.selectedContainer()
		add(components.ButtonAction{ID: hitRemoteContainerDetails, Label: m.RemoteContainerDetails, Variant: components.ButtonDefault, Disabled: !selected})
		add(components.ButtonAction{ID: hitRemoteStart, Label: m.RemoteStart, Variant: components.ButtonDefault})
		add(components.ButtonAction{ID: hitRemoteStop, Label: m.RemoteStop, Variant: components.ButtonDefault})
		add(components.ButtonAction{ID: hitRemoteRestart, Label: m.RemoteRestart, Variant: components.ButtonDefault})
		if !state.remoteCRI() {
			if selected && container.Paused() {
				add(components.ButtonAction{ID: hitRemoteUnpause, Label: m.RemoteUnpause, Variant: components.ButtonDefault})
			} else {
				add(components.ButtonAction{ID: hitRemotePause, Label: m.RemotePause, Variant: components.ButtonDefault, Disabled: !selected || !container.Running()})
			}
			add(components.ButtonAction{ID: hitRemoteRename, Label: m.RemoteRename, Variant: components.ButtonDefault, Disabled: !selected})
		}
		add(components.ButtonAction{ID: hitRemoteLogs, Label: m.RemoteLogs, Variant: components.ButtonDefault})
		add(components.ButtonAction{ID: hitRemoteShell, Label: m.RemoteEnterShell, Variant: components.ButtonDefault, Disabled: !selected || !container.Running() || selectedPending || !connected || !containerShellSupported(source)})
		add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDanger})
	}
	for i := 1; i < count; i++ {
		if actions[i].ID == hitRemoteContainerDetails || actions[i].ID == hitRemoteComposeViewConfig || actions[i].ID == hitRemoteImageHistory {
			continue
		}
		targetPending := selectedPending
		switch actions[i].ID {
		case hitRemoteCreate:
			targetPending = view.actionPending(remoteCreatePendingKey(view.tab))
		case hitRemotePull:
			targetPending = view.actionPending(remotePullPendingKey)
		}
		actions[i].Disabled = actions[i].Disabled || targetPending || view.stale || view.collectedAt.IsZero() || !connected || view.noDocker && view.tab != remoteProcesses
		actions[i].Disabled = actions[i].Disabled || processBlocked
	}
	return actions, count
}

// mergeContainerUsage keys one docker stats sample by the container ID the
// listing uses. docker prints the same short ID as ps, but the match accepts
// either side being the truncated form so a daemon that prints longer IDs
// still joins its figures to the right row.
func mergeContainerUsage(
	containers []remotetools.Container,
	usages []remotetools.ContainerUsage,
) map[string]remotetools.ContainerUsage {
	if len(containers) == 0 || len(usages) == 0 {
		return nil
	}
	merged := make(map[string]remotetools.ContainerUsage, min(len(containers), len(usages)))
	for _, usage := range usages {
		for _, container := range containers {
			if containerIDsMatch(container.ID, usage.ID) {
				merged[container.ID] = usage
				break
			}
		}
	}
	return merged
}

func containerIDsMatch(a, b string) bool {
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// containerNetRates differences two docker stats NET I/O samples into a
// per-container bytes-per-second rate. Docker reports cumulative totals, so a
// rate needs the previous sample and the time between the two reads; without a
// baseline, or when the counter went backwards (a container restart), that
// container gets no entry and the column shows a dash.
func containerNetRates(prev map[string]remotetools.ContainerUsage, prevAt time.Time, cur map[string]remotetools.ContainerUsage, curAt time.Time) map[string]uint64 {
	if len(prev) == 0 || len(cur) == 0 || prevAt.IsZero() {
		return nil
	}
	seconds := curAt.Sub(prevAt).Seconds()
	if seconds <= 0 {
		return nil
	}
	rates := make(map[string]uint64, len(cur))
	for id, now := range cur {
		before, ok := prev[id]
		if !ok {
			continue
		}
		nowBytes, okNow := remotetools.ContainerNetIOBytes(now.NetIO)
		beforeBytes, okBefore := remotetools.ContainerNetIOBytes(before.NetIO)
		if !okNow || !okBefore || nowBytes < beforeBytes {
			continue
		}
		rates[id] = uint64(float64(nowBytes-beforeBytes) / seconds)
	}
	return rates
}

// formatContainerCPU prints docker stats' CPU figure without its percent sign,
// so the sortable column reads as one number, as the process table's does.
func formatContainerCPU(percent float64) string {
	return strconv.FormatFloat(percent, 'f', 2, 64)
}

// containerPercent is the figure as docker stats prints it, with its sign.
func containerPercent(percent float64) string {
	return formatContainerCPU(percent) + "%"
}
