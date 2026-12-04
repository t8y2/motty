package workbench

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
)

// Remote tools: the server's processes and Docker containers in one dialog.
// Opening it, switching tab and refreshing run fixed commands over the captured
// connection. Polling is opt-in. Destructive actions always ask first.

// remoteToolsHits is the place of the controls this file paints.
var remoteToolsHits = tree.Feature("remote-tools")

var (
	hitRemoteNiceLower     = tree.ID(remoteToolsHits, "remote-nice-lower")
	hitRemoteNiceNormal    = tree.ID(remoteToolsHits, "remote-nice-normal")
	hitRemoteNiceHigher    = tree.ID(remoteToolsHits, "remote-nice-higher")
	hitRemoteDown          = tree.ID(remoteToolsHits, "remote-down")
	hitRemoteSortCPU       = tree.ID(remoteToolsHits, "remote-sort-cpu")
	hitRemoteSortMemory    = tree.ID(remoteToolsHits, "remote-sort-memory")
	hitRemoteTerminate     = tree.ID(remoteToolsHits, "remote-terminate")
	hitRemoteKill          = tree.ID(remoteToolsHits, "remote-kill")
	hitRemoteStart         = tree.ID(remoteToolsHits, "remote-start")
	hitRemoteStop          = tree.ID(remoteToolsHits, "remote-stop")
	hitRemoteRestart       = tree.ID(remoteToolsHits, "remote-restart")
	hitRemoteLogs          = tree.ID(remoteToolsHits, "remote-logs")
	hitRemoteShell         = tree.ID(remoteToolsHits, "remote-shell")
	hitRemoteRemove        = tree.ID(remoteToolsHits, "remote-remove")
	hitRemotePull          = tree.ID(remoteToolsHits, "remote-pull")
	hitRemoteExport        = tree.ID(remoteToolsHits, "remote-export")
	hitRemoteCreate        = tree.ID(remoteToolsHits, "remote-create")
	hitRemoteRefresh       = tree.ID(remoteToolsHits, "remote-refresh")
	hitRemoteSudo          = tree.ID(remoteToolsHits, "remote-sudo")
	hitRemoteAutoToggle    = tree.ID(remoteToolsHits, "remote-auto-toggle")
	hitRemoteClose         = tree.ID(remoteToolsHits, "remote-close")
	hitRemoteDismiss       = tree.ID(remoteToolsHits, "remote-dismiss")
	hitRemoteProcessTable  = tree.ID(remoteToolsHits, "remote-process-table")
	hitRemoteProcessScroll = tree.ID(remoteToolsHits, "remote-process-scroll")
)

// hitRemoteRowList starts the row ids: one per entry, up to the list limits.
var hitRemoteRowList = tree.Sub(remoteToolsHits, tree.Name("remote-row"))
var hitRemoteIntervals = tree.Sub(remoteToolsHits, tree.Name("remote-refresh-interval"))
var hitRemoteSortColumns = tree.Sub(remoteToolsHits, tree.Name("remote-sort-column"))
var (
	hitTerminalMenuTools = tree.ID(remoteToolsHits, "terminal-menu-tools")
	// hitRemoteToolsOpen is the command palette's entry for the dialog.
	hitRemoteToolsOpen  = tree.ID(remoteToolsHits, "remote-tools-open")
	hitProcessToolsOpen = tree.ID(remoteToolsHits, "process-tools-open")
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

// clickRemoteToolsOpen opens the dialog for the active session.
func (state *State) clickRemoteToolsOpen(id gfx.ID) bool {
	if id != hitRemoteToolsOpen && id != hitProcessToolsOpen {
		return false
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && state.modal == modalNone {
		if id == hitProcessToolsOpen {
			state.openToolsWindow(session)
		} else {
			state.openRemoteTools(session)
		}
	}
	return true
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

// remoteTabChoices are the tabs in the order the switch shows them.
var remoteTabChoices = [...]remoteTab{remoteContainers, remoteImages, remoteVolumes, remoteNetworks, remoteCompose, remoteProcesses}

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
	containers          []remotetools.Container
	containerUsage      map[string]remotetools.ContainerUsage
	containerUsageError string
	compose             []remotetools.ComposeProject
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
// A tab that has already been read is shown from its cache; only a tab that has
// not been read runs the commands that list its objects.
func (state *State) applyRemoteTab() {
	view := &state.remote
	m := state.messages.Tools
	view.selected = ""
	view.rows = nil
	view.resetScroll = true
	view.procs, view.containers, view.compose, view.resources = nil, nil, nil, nil
	view.collectedAt, view.stale, view.snapshotStatus = time.Time{}, false, ""
	view.containerUsage, view.containerUsageError = nil, ""
	view.processesTruncated, view.commandsTruncated = false, false
	if view.noDocker && view.tab != remoteProcesses {
		// Docker availability belongs to the connection, not its tab, and wins
		// over a listing read before the engine went away. Keep the empty state
		// until an explicit or timed refresh rechecks it.
		state.rebuildRemoteRows()
		view.serial++
		view.loading, view.failed, view.status = false, true, m.RemoteErrNoDocker
		return
	}
	if state.restoreRemoteTab(view.tab) {
		state.rebuildRemoteRows()
		state.updateRemoteSnapshotStatus()
		return
	}
	state.rebuildRemoteRows()
	state.refreshRemoteTools()
}

// restoreRemoteTab puts a tab's last read back into the view and reports
// whether the tab has been read at all.
func (state *State) restoreRemoteTab(tab remoteTab) bool {
	view := &state.remote
	cache := &view.tabCache[tab]
	view.loading = false
	view.procs, view.containers, view.compose, view.resources = cache.procs, cache.containers, cache.compose, cache.resources
	view.containerUsage, view.containerUsageError = cache.containerUsage, cache.containerUsageError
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
		attempted: true, procs: view.procs, containers: view.containers,
		containerUsage: view.containerUsage, containerUsageError: view.containerUsageError,
		compose: view.compose, resources: view.resources,
		processesTruncated: view.processesTruncated, commandsTruncated: view.commandsTruncated,
		collectedAt: view.collectedAt, stale: view.stale, needsPrivilege: view.needsPrivilege,
		failed: view.failed, status: view.status,
	}
}

// bindsEngine reports whether the tab's read runs more than one container
// command: the containers and their usage sample, or a network listing and the
// inspect that adds each subnet. Those reads resolve the engine once; a tab
// that runs a single command keeps it inline, which stays one command.
func (tab remoteTab) bindsEngine() bool {
	return tab == remoteContainers || tab == remoteNetworks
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

// remoteMaxColumns is the widest table's column count: the process table keeps
// six, and the container table adds CPU and memory to its five.
const remoteMaxColumns = 7

// remoteRow is one entry of either table, as the cells the table paints.
type remoteRow struct {
	cells [remoteMaxColumns]string
	// raw is what the server printed for a cell the table shows in the
	// interface's own words, so search and sort still match the server's.
	raw [remoteMaxColumns]string
	// key identifies the entry across refreshes: the process number or the
	// container's ID.
	key         string
	orderNumber float64
	orderText   string
	orderValid  bool
}

type remoteToolsView struct {
	session  uint32
	title    string
	tab      remoteTab
	sort     remotetools.SortKey
	ordering [6]components.TableSortState

	procs                  []remotetools.Process
	containers             []remotetools.Container
	containerUsage         map[string]remotetools.ContainerUsage
	containerUsageError    string
	compose                []remotetools.ComposeProject
	resources              []remotetools.Resource
	rows                   []remoteRow
	selected               string
	processColumns         [remoteMaxColumns]components.TableColumn
	searches               [6]remoteSearch
	processDetails         remoteProcessDetails
	processDetailsSerial   uint64
	containerDetails       remoteContainerDetails
	containerDetailsSerial uint64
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
	menuRow     int
	rowMenuOpen bool
	rowMenuAt   gfx.Point
	// The page's declaration functions are made once too: method values and
	// closures made in each paint allocate.
	tabLabel      func(remoteTab) string
	autoMenu      func(*ui.MenuItems)
	processMenu   func(*ui.MenuItems)
	containerMenu func(*ui.MenuItems)
	autoDraw      func(*ui.DrawContext)
	tableDraw     func(*ui.DrawContext)
	body, footer  func()
	detailsAct    func(gfx.ID)
	// ctx is the page declaration being used while the tools dialog declares
	// itself. The stored body, footer and menu functions read it, because a
	// closure cannot capture a paint's C beyond that paint.
	ctx ui.C
	// tablePressRow is the row a press took, so a release opens the process
	// details only when it is the same row.
	tablePressRow                         int
	sourceTotal                           int
	processesTruncated, commandsTruncated bool
	searchSummary                         string
	collectedAt                           time.Time
	stale                                 bool
	snapshotStatus                        string
	// tabCache is each tab's last completed read, so switching back shows the
	// listing instead of reading it again.
	tabCache [6]remoteTabCache

	loading  bool
	noDocker bool
	// needsPrivilege is set when the engine refused the login user's access to
	// its socket, so the empty state offers the sudo switch.
	needsPrivilege bool
	auto           remoteAutoRefresh
	// serial identifies the request whose answer may be applied; an answer to an
	// older one is dropped.
	serial uint32
	// status is the line under the table: progress, outcome or error.
	status string
	// note is what the last action did; it leads the status once the list has
	// been read again.
	note    string
	failed  bool
	columns [remoteMaxColumns]string
}

// remoteToolsOffered reports whether a session can list processes and
// containers: a live shell on a connected server, or on a WSL distribution,
// which runs the same Linux commands inside it. A plain local terminal is not
// offered them, since its own processes are already in the resource monitor.
func (state *State) remoteToolsOffered(session *Session) bool {
	if session == nil || session.conn == nil || session.phase != sshconn.PhaseConnected || session.term == nil || !session.term.live {
		return false
	}
	return session.hasServer() || session.wslDistro() != ""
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
	state.remote = remoteToolsView{
		session: session.ID, title: session.Title, tab: tab, sort: state.remote.sort,
		serial: state.remote.serial + 1, processDetailsSerial: detailsSerial,
		containerDetailsSerial: containerDetailsSerial,
	}
	state.modal = modalRemoteTools
	state.refreshRemoteTools()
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
	view := &state.remote
	m := state.messages.Tools
	if id == hitRemoteSudo {
		if session, ok := state.remoteSession(); ok {
			state.toggleSudoCommands(session, true)
		}
		return
	}
	if remoteMutation(id) && (view.stale || view.loading || view.collectedAt.IsZero()) {
		view.status, view.failed = m.RemoteRefreshRequired, true
		return
	}
	switch {
	case id == hitRemoteClose || id == hitRemoteDismiss:
		state.closeRemoteToolsSurface()
	case id == hitRemoteTerminate || id == hitRemoteKill:
		process, ok := state.selectedProcess()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		if !state.remoteProcessReady(process, view.session) {
			return
		}
		signal, title := remotetools.Terminate, m.RemoteConfirmTerminateTitle
		if id == hitRemoteKill {
			signal, title = remotetools.Kill, m.RemoteConfirmKillTitle
		}
		sourceID := view.session
		state.confirmRemote(title, fmt.Sprintf(m.RemoteConfirmProcessFmt, process.PID, shortCommand(process.Command)), m.RemoteTerminate, func(state *State) {
			if !state.remoteProcessReady(process, sourceID) {
				return
			}
			label := "TERM"
			if signal == remotetools.Kill {
				label = "KILL"
			}
			state.runRemoteAction(fmt.Sprintf(m.RemoteSignalSentFmt, label, process.PID), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.SendSignalToProcess(ctx, runner, process, signal)
			})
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
		})
	case (id == hitRemoteStart || id == hitRemoteStop || id == hitRemoteRestart || id == hitRemoteDown) && view.tab == remoteCompose:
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
		run := func(state *State) {
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, label+" "+project.Name), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.DoCompose(ctx, runner, action, project.Name)
			})
		}
		if action == remotetools.ComposeDown {
			state.confirmRemote(m.RemoteConfirmDownTitle, fmt.Sprintf(m.RemoteConfirmDownFmt, project.Name), m.RemoteDown, run)
		} else {
			run(state)
		}
	case id == hitRemoteStart || id == hitRemoteStop || id == hitRemoteRestart:
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		action, label := remotetools.Start, m.RemoteStart
		switch id {
		case hitRemoteStop:
			action, label = remotetools.Stop, m.RemoteStop
		case hitRemoteRestart:
			action, label = remotetools.Restart, m.RemoteRestart
		}
		state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, label+" "+container.Name), func(ctx context.Context, runner remotetools.Runner) error {
			return remotetools.Do(ctx, runner, action, container.ID)
		})
	case id == hitRemotePull:
		state.askPullImage()
	case id == hitRemoteExport:
		state.askExportImage()
	case id == hitRemoteCreate:
		state.askCreateResource()
	case id == hitRemoteRemove && view.tab != remoteContainers:
		state.removeSelectedResource()
	case id == hitRemoteRemove:
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		state.confirmRemote(m.RemoteConfirmRemoveTitle, fmt.Sprintf(m.RemoteConfirmRemoveFmt, container.Name), m.RemoteRemove, func(state *State) {
			state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteRemove+" "+container.Name), func(ctx context.Context, runner remotetools.Runner) error {
				return remotetools.Do(ctx, runner, remotetools.Remove, container.ID)
			})
		})
	case id == hitRemoteLogs:
		container, ok := state.selectedContainer()
		if !ok {
			view.status, view.failed = m.RemoteNeedSelection, true
			return
		}
		state.followContainerLog(container)
	case id == hitRemoteShell && view.tab == remoteContainers:
		source, ok := state.remoteSession()
		if !ok || commandSystem(source) == sshconn.SystemWindows {
			view.status, view.failed = m.RemoteShellUnsupportedHost, true
			return
		}
		container, ok := state.selectedContainer()
		if !ok || !container.Running() {
			view.status, view.failed = m.RemoteShellRequiresRunning, true
			return
		}
		state.openContainerShell(container)
	case id == hitRemoteContainerDetails && view.tab == remoteContainers:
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
			if state.remote.stale || state.remote.loading || state.remote.collectedAt.IsZero() {
				return m.RemoteRefreshRequired
			}
			reference := strings.TrimSpace(form.value(0))
			if !remotetools.ValidReference(reference) {
				return m.RemoteBadImage
			}
			state.runContainerTerminalAction(remoteImages, "",
				func(_ context.Context, _ remotetools.Runner, runtime remotetools.Runtime) (string, error) {
					command, _ := remotetools.PullCommand(runtime, reference)
					return command, nil
				},
				func(state *State, session *Session, command string) error {
					if !state.typeRemoteCommand(session, command) {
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
			if state.remote.stale || state.remote.loading || state.remote.collectedAt.IsZero() {
				return m.RemoteRefreshRequired
			}
			target := strings.TrimSpace(form.value(0))
			if !remotetools.ValidSavePath(target) {
				return m.RemoteBadExportPath
			}
			state.runContainerTerminalAction(remoteImages, "",
				func(_ context.Context, _ remotetools.Runner, runtime remotetools.Runtime) (string, error) {
					command, _ := remotetools.SaveCommand(runtime, image.Key, target)
					return command, nil
				},
				func(state *State, session *Session, command string) error {
					if !state.typeRemoteCommand(session, command) {
						return errors.New(state.messages.History.StatusNotConnected)
					}
					state.status = command
					return nil
				})
			back(state)
			return ""
		},
		cancel: back,
	}, formField{label: m.RemoteExportPathField})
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
			})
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
	title, format := m.RemoteConfirmRemoveImageTitle, m.RemoteConfirmRemoveImageFmt
	switch kind {
	case remotetools.Volumes:
		title, format = m.RemoteConfirmRemoveVolumeTitle, m.RemoteConfirmRemoveVolumeFmt
	case remotetools.Networks:
		title, format = m.RemoteConfirmRemoveNetworkTitle, m.RemoteConfirmRemoveNetworkFmt
	}
	state.confirmRemote(title, fmt.Sprintf(format, resource.Cells[0]), m.RemoteRemove, func(state *State) {
		state.runRemoteAction(fmt.Sprintf(m.RemoteActionDoneFmt, m.RemoteRemove+" "+resource.Cells[0]), func(ctx context.Context, runner remotetools.Runner) error {
			return remotetools.RemoveResource(ctx, runner, kind, resource.Key)
		})
	})
}

func (state *State) selectedCompose() (remotetools.ComposeProject, bool) {
	for _, project := range state.remote.compose {
		if state.remote.selected == project.Name {
			return project, true
		}
	}
	return remotetools.ComposeProject{}, false
}

func (state *State) selectedContainer() (remotetools.Container, bool) {
	for _, container := range state.remote.containers {
		if state.remote.selected == container.ID {
			return container, true
		}
	}
	return remotetools.Container{}, false
}

// refreshRemoteTools reads the current tab again, off the window thread.
func (state *State) refreshRemoteTools() {
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	view.serial++
	serial, tab, key, sourceID := view.serial, view.tab, view.sort, session.ID
	view.loading, view.failed, view.status = true, false, state.messages.Tools.RemoteLoading
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
		defer cancel()
		var (
			procs      []remotetools.Process
			snapshot   remotetools.ProcessSnapshot
			containers []remotetools.Container
			compose    []remotetools.ComposeProject
			resources  []remotetools.Resource
			usages     []remotetools.ContainerUsage
			usageErr   error
			err        error
		)
		// A read that runs several container commands resolves the engine once,
		// instead of running the discovery chain — and on a WSL distribution
		// whose Docker Desktop CLI reaches no engine, two failed version probes —
		// before each one.
		if tab.bindsEngine() {
			runner, _, err = remotetools.ResolveEngine(ctx, runner)
		}
		if err == nil {
			if kind, isResource := tab.kind(); isResource {
				resources, err = remotetools.Resources(ctx, runner, kind)
			} else if tab == remoteCompose {
				compose, err = remotetools.Compose(ctx, runner)
			} else if tab == remoteProcesses {
				snapshot, err = remotetools.ReadSafeProcessSnapshot(ctx, runner, key)
				procs = snapshot.Processes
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
		}
		collectedAt := time.Now()
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			if view.serial != serial || view.session != sourceID || view.tab != tab || !state.remoteToolsVisible() {
				return
			}
			view.loading = false
			if tab != remoteProcesses {
				view.noDocker = errors.Is(err, remotetools.ErrNoContainerRuntime)
			}
			view.needsPrivilege = tab != remoteProcesses && errors.Is(err, remotetools.ErrContainerPermission)
			if err != nil {
				view.failed, view.status = true, state.remoteErrorText(err)
				view.stale = !view.collectedAt.IsZero()
				state.updateRemoteSnapshotStatus()
				state.rebuildRemoteRows()
				state.storeRemoteTab(tab)
				return
			}
			view.collectedAt, view.stale = collectedAt, false
			view.procs, view.containers, view.compose, view.resources = procs, containers, compose, resources
			view.containerUsage, view.containerUsageError = nil, ""
			if tab == remoteContainers {
				view.containerUsage = mergeContainerUsage(containers, usages)
				if usageErr != nil {
					view.containerUsageError = state.remoteErrorText(usageErr)
				}
			}
			view.processesTruncated, view.commandsTruncated = snapshot.Truncated, snapshot.CommandsTruncated
			state.updateRemoteSnapshotStatus()
			state.rebuildRemoteRows()
			m := state.messages.Tools
			empty := ""
			switch tab {
			case remoteContainers:
				empty = m.RemoteEmptyContainers
			case remoteCompose:
				empty = m.RemoteEmptyCompose
			case remoteImages:
				empty = m.RemoteEmptyImages
			case remoteVolumes:
				empty = m.RemoteEmptyVolumes
			case remoteNetworks:
				empty = m.RemoteEmptyNetworks
			}
			switch {
			case empty != "" && view.sourceTotal == 0:
				view.status = empty
			default:
				// The count beside the snapshot's time says what was read.
				view.status = ""
			}
			if view.containerUsageError != "" && view.sourceTotal > 0 {
				view.status += " · " + fmt.Sprintf(m.RemoteContainerUsageFailedFmt, view.containerUsageError)
			}
			if view.note != "" {
				view.status, view.note = view.note+" "+view.status, ""
			}
			state.storeRemoteTab(tab)
		})
	}()
}

// runRemoteAction runs a change on the server and then reads the list again.
func (state *State) runRemoteAction(done string, action func(context.Context, remotetools.Runner) error) {
	view := &state.remote
	if view.stale || view.loading || view.collectedAt.IsZero() {
		view.status, view.failed = state.messages.Tools.RemoteRefreshRequired, true
		return
	}
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	view.serial++
	serial, tab, sourceID := view.serial, view.tab, session.ID
	view.loading, view.failed, view.status = true, false, state.messages.Tools.RemoteLoading
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
		defer cancel()
		err := action(ctx, runner)
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			if view.serial != serial || view.session != sourceID || view.tab != tab || !state.remoteToolsVisible() {
				return
			}
			if err != nil {
				view.loading, view.failed, view.status = false, true, state.remoteErrorText(err)
				if tab == remoteProcesses {
					view.stale, view.selected = true, ""
					state.updateRemoteSnapshotStatus()
					state.rebuildRemoteRows()
				}
				return
			}
			state.refreshRemoteTools()
			view.note = done
		})
	}()
}

func (state *State) closeRemoteToolsSurface() {
	state.remote.auto.enabled, state.remote.auto.open = false, false
	state.remote.tablePressRow = -1
	state.closeRemoteProcessDetails()
	state.closeRemoteContainerDetails()
	state.remote.serial++
	state.closeModal()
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
	case errors.Is(err, remotetools.ErrNoContainerRuntime):
		return m.RemoteErrNoDocker
	case errors.Is(err, remotetools.ErrNoShell):
		return m.RemoteErrNoShell
	case errors.Is(err, remotetools.ErrUnsupported) && errors.As(err, &failure):
		return fmt.Sprintf(m.RemoteErrUnsupportedFmt, failure.Message)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf(m.RemoteErrFailedFmt, "timeout")
	}
	return fmt.Sprintf(m.RemoteErrFailedFmt, err)
}

func (state *State) openContainerShell(container remotetools.Container) {
	preferBash := state.containerPreferBash
	if w := state.remoteWindow; w != nil {
		preferBash = w.owner.containerPreferBash
	}
	state.runContainerTerminalAction(remoteContainers, container.ID,
		func(ctx context.Context, runner remotetools.Runner, runtime remotetools.Runtime) (string, error) {
			return remotetools.ShellCommand(ctx, runner, runtime, container.ID, preferBash)
		},
		func(state *State, session *Session, command string) error {
			return state.openRemoteContainerTab(session.ID, container.Name, command)
		})
}

// followContainerLog types the log command into the session's terminal, where
// the user can read, scroll and stop it as they would any command.
func (state *State) followContainerLog(container remotetools.Container) {
	state.runContainerTerminalAction(remoteContainers, container.ID,
		func(_ context.Context, _ remotetools.Runner, runtime remotetools.Runtime) (string, error) {
			command, ok := remotetools.LogsCommand(runtime, container.ID)
			if !ok {
				return "", fmt.Errorf("remotetools: %q is not a container id", container.ID)
			}
			return command, nil
		},
		func(state *State, session *Session, command string) error {
			if !state.typeRemoteCommand(session, command) {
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
	tab remoteTab, selected string,
	build func(context.Context, remotetools.Runner, remotetools.Runtime) (string, error),
	apply func(*State, *Session, string) error,
) {
	view := &state.remote
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	view.serial++
	serial, sourceID := view.serial, session.ID
	view.loading, view.failed, view.status = true, false, state.messages.Tools.RemoteLoading
	runner := remotetools.ForSystem(commandRunnerFor(session), commandSystem(session).String())
	go func() {
		ctx, cancel := context.WithTimeout(state.remoteToolsContext(), remoteTimeout)
		defer cancel()
		var command string
		// A container action may inspect and try several shells; resolve the
		// engine once for all of them instead of once per command.
		runner, runtime, err := remotetools.ResolveEngine(ctx, runner)
		if err == nil {
			command, err = build(ctx, runner, runtime)
		}
		state.postRemoteToolsUpdate(func(state *State) {
			view := &state.remote
			if !state.remoteToolsVisible() || view.serial != serial || view.session != sourceID || view.tab != tab {
				return
			}
			view.loading = false
			if selected != "" && view.selected != selected || state.activeSessionID != sourceID {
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
			view.serial++
			state.finishRemoteTerminalAction()
		})
	}()
}

func (state *State) rebuildRemoteRows() {
	view := &state.remote
	view.rows = view.rows[:0]
	if view.tab == remoteProcesses {
		for _, process := range view.procs {
			view.rows = append(view.rows, remoteRow{key: remotetools.ProcessKey(process), cells: [remoteMaxColumns]string{
				strconv.Itoa(process.PID), process.User, strconv.FormatFloat(process.CPU, 'f', 1, 64),
				strconv.FormatFloat(process.Memory, 'f', 1, 64), process.Elapsed, process.Command,
			}})
		}
	} else if view.tab == remoteCompose {
		for _, project := range view.compose {
			view.rows = append(view.rows, remoteRow{key: project.Name, cells: [remoteMaxColumns]string{project.Name, project.Status, project.ConfigFiles}})
		}
	} else if _, isResource := view.tab.kind(); isResource {
		for _, resource := range view.resources {
			row := remoteRow{key: resource.Key}
			copy(row.cells[:], resource.Cells)
			view.rows = append(view.rows, row)
		}
	} else {
		for _, container := range view.containers {
			cpu, memory := "—", "—"
			if usage, ok := view.containerUsage[container.ID]; ok {
				cpu = formatContainerCPU(usage.CPUPercent)
				memory = usage.MemoryUsed + " / " + usage.MemoryLimit
			}
			view.rows = append(view.rows, remoteRow{key: container.ID, cells: [remoteMaxColumns]string{
				container.Name, container.Image, cpu, memory,
				remoteContainerStateText(container.State, state.messages.Tools), container.ID,
				remoteContainerStatusText(container.Status, state.messages.Tools),
			}, raw: [remoteMaxColumns]string{4: container.State, 6: container.Status}})
		}
	}
	state.filterRemoteRows()
	state.sortRemoteRows()
}

// remoteContainerActions are the actions a container offers, in the order the
// row's menu lists them: everything the engine can do to it, each enabled only
// where it means something for the container's state.
// An action the selected container's state has no use for is not offered: the
// menu lists it disabled, and the footer leaves it out.
func (state *State) remoteContainerActions() (actions [8]components.ButtonAction, offered [8]bool, count int) {
	m, view := state.messages.Tools, &state.remote
	source, connected := state.remoteSession()
	container, selected := state.selectedContainer()
	blocked := view.loading || view.stale || view.collectedAt.IsZero() || !connected || view.noDocker
	add := func(id gfx.ID, label string, applicable bool, variant components.ButtonVariant) {
		actions[count] = components.ButtonAction{ID: id, Label: label, Variant: variant, Disabled: !applicable || blocked}
		offered[count] = applicable
		count++
	}
	// An engine accepts start on anything that is not running, stop on anything
	// that is up, and restart on anything that has run.
	up := selected && (container.State == "running" || container.State == "paused" || container.State == "restarting")
	down := selected && (container.State == "exited" || container.State == "created" || container.State == "dead" || container.State == "paused")
	settled := selected && container.State != "created" && container.State != "dead" && container.State != "removing" && container.State != "restarting"
	add(hitRemoteContainerDetails, m.RemoteContainerDetails, selected, components.ButtonOutline)
	add(hitRemoteStart, m.RemoteStart, down, components.ButtonOutline)
	add(hitRemoteStop, m.RemoteStop, up, components.ButtonOutline)
	add(hitRemoteRestart, m.RemoteRestart, settled, components.ButtonOutline)
	add(hitRemoteLogs, m.RemoteLogs, selected, components.ButtonOutline)
	add(hitRemoteShell, m.RemoteEnterShell,
		selected && container.Running() && commandSystem(source) != sshconn.SystemWindows, components.ButtonOutline)
	add(hitRemoteRemove, m.RemoteRemove, selected, components.ButtonDestructive)
	return actions, offered, count
}

// remoteToolActions are the footer's actions for the current tab. The container
// footer keeps what the selected container's state calls for; the details and
// the removal belong to the row's menu, which lists every action.
func (state *State) remoteToolActions() (actions [8]components.ButtonAction, count int) {
	m, view := state.messages.Tools, &state.remote
	_, connected := state.remoteSession()
	add := func(action components.ButtonAction) {
		actions[count] = action
		count++
	}
	processBlocked := false
	if view.tab == remoteProcesses {
		process, selected := state.selectedProcess()
		processBlocked = !selected || process.PID <= 1 || process.StartIdentity == ""
		add(components.ButtonAction{ID: hitRemoteTerminate, Label: m.RemoteTerminate, Variant: components.ButtonOutline})
		add(components.ButtonAction{ID: hitRemoteKill, Label: m.RemoteForceKill, Variant: components.ButtonDestructive})
		add(components.ButtonAction{ID: hitRemoteNiceLower, Label: m.RemoteReniceLower, Variant: components.ButtonOutline})
		add(components.ButtonAction{ID: hitRemoteNiceNormal, Label: m.RemoteReniceNormal, Variant: components.ButtonOutline})
		add(components.ButtonAction{ID: hitRemoteNiceHigher, Label: m.RemoteReniceHigher, Variant: components.ButtonOutline})
	} else if view.tab == remoteCompose {
		add(components.ButtonAction{ID: hitRemoteStart, Label: m.RemoteStart, Variant: components.ButtonOutline})
		add(components.ButtonAction{ID: hitRemoteStop, Label: m.RemoteStop, Variant: components.ButtonOutline})
		add(components.ButtonAction{ID: hitRemoteRestart, Label: m.RemoteRestart, Variant: components.ButtonOutline})
		add(components.ButtonAction{ID: hitRemoteDown, Label: m.RemoteDown, Variant: components.ButtonDestructive})
	} else if _, isResource := view.tab.kind(); isResource {
		if view.tab == remoteImages {
			add(components.ButtonAction{ID: hitRemotePull, Label: m.RemotePull, Variant: components.ButtonOutline})
			_, selected := state.selectedResource()
			add(components.ButtonAction{ID: hitRemoteExport, Label: m.RemoteExport, Variant: components.ButtonOutline, Disabled: !selected})
		} else {
			add(components.ButtonAction{ID: hitRemoteCreate, Label: m.RemoteCreate, Variant: components.ButtonOutline})
		}
		add(components.ButtonAction{ID: hitRemoteRemove, Label: m.RemoteRemove, Variant: components.ButtonDestructive})
	} else if view.tab == remoteContainers {
		container, offered, total := state.remoteContainerActions()
		for index := 0; index < total; index++ {
			if !offered[index] || container[index].ID == hitRemoteContainerDetails || container[index].ID == hitRemoteRemove {
				continue
			}
			add(container[index])
		}
	}
	for i := 0; i < count; i++ {
		actions[i].Disabled = actions[i].Disabled || view.loading || view.stale || view.collectedAt.IsZero() || !connected || view.noDocker && view.tab != remoteProcesses
		actions[i].Disabled = actions[i].Disabled || processBlocked
	}
	// Closing comes last, as a dialog's dismissal does.
	add(components.ButtonAction{ID: hitRemoteClose, Label: m.RemoteClose, Variant: components.ButtonGhost})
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

// formatContainerCPU prints docker stats' CPU figure without its percent sign,
// so the sortable column reads as one number, as the process table's does.
func formatContainerCPU(percent float64) string {
	return strconv.FormatFloat(percent, 'f', 2, 64)
}

// containerPercent is the figure as docker stats prints it, with its sign.
func containerPercent(percent float64) string {
	return formatContainerCPU(percent) + "%"
}
