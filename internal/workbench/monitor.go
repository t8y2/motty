package workbench

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/remotestats"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

var monitorHits = tree.Feature("connection-monitor")
var (
	hitMonitorDivider         = tree.ID(monitorHits, "divider")
	hitMonitorClose           = tree.ID(monitorHits, "close")
	hitMonitorPause           = tree.ID(monitorHits, "pause")
	hitMonitorInterval        = tree.ID(monitorHits, "interval")
	hitMonitorMenuDismiss     = tree.ID(monitorHits, "interval-dismiss")
	hitMonitorEvery1          = tree.ID(monitorHits, "every-1")
	hitMonitorEvery2          = tree.ID(monitorHits, "every-2")
	hitMonitorEvery5          = tree.ID(monitorHits, "every-5")
	hitMonitorEvery10         = tree.ID(monitorHits, "every-10")
	hitMonitorDisks           = tree.ID(monitorHits, "more-disks")
	hitMonitorHardware        = tree.ID(monitorHits, "hardware")
	hitMonitorLogins          = tree.ID(monitorHits, "logins")
	hitMonitorOverview        = tree.ID(monitorHits, "overview")
	hitMonitorDiskPage        = tree.ID(monitorHits, "disk-page")
	hitMonitorNetworkPage     = tree.ID(monitorHits, "network-page")
	hitMonitorProcessPage     = tree.ID(monitorHits, "process-page")
	hitMonitorMemory          = tree.ID(monitorHits, "memory-collapse")
	hitMonitorProcesses       = tree.ID(monitorHits, "processes-collapse")
	hitMonitorProcSearch      = tree.ID(monitorHits, "processes-search")
	hitMonitorProcSort        = tree.ID(monitorHits, "processes-sort")
	hitMonitorSortCPU         = tree.ID(monitorHits, "sort-cpu")
	hitMonitorSortMemory      = tree.ID(monitorHits, "sort-memory")
	hitMonitorSortPID         = tree.ID(monitorHits, "sort-pid")
	hitMonitorSortName        = tree.ID(monitorHits, "sort-name")
	hitMonitorNetSearch       = tree.ID(monitorHits, "network-search")
	hitMonitorNetSort         = tree.ID(monitorHits, "network-sort")
	hitMonitorSortNetDefault  = tree.ID(monitorHits, "sort-network-default")
	hitMonitorSortNetActivity = tree.ID(monitorHits, "sort-network-activity")
	hitMonitorSortNetName     = tree.ID(monitorHits, "sort-network-name")
	hitMonitorSortNetRx       = tree.ID(monitorHits, "sort-network-rx")
	hitMonitorSortNetTx       = tree.ID(monitorHits, "sort-network-tx")
	hitMonitorSortNetTotalRx  = tree.ID(monitorHits, "sort-network-total-rx")
	hitMonitorSortNetTotalTx  = tree.ID(monitorHits, "sort-network-total-tx")
	hitMonitorNetRow          = tree.Sub(monitorHits, tree.Name("network-row"))
	hitMonitorHostName        = tree.ID(monitorHits, "host-name")
	hitMonitorHostAddress     = tree.ID(monitorHits, "host-address")
	hitMonitorHostUser        = tree.ID(monitorHits, "host-user")
	hitMonitorCores           = tree.ID(monitorHits, "cores")
	hitMonitorCoresMore       = tree.ID(monitorHits, "cores-more")
	hitMonitorDisksCollapse   = tree.ID(monitorHits, "disks-collapse")
	hitMonitorListens         = tree.ID(monitorHits, "listens-collapse")
	hitMonitorRetry           = tree.ID(monitorHits, "retry")
	hitMonitorScroll          = tree.ID(monitorHits, "scroll")
	hitMonitorThumb           = tree.ID(monitorHits, "scroll-thumb")
)

const monitorWidth = layoutcore.DefaultMonitorWidth

// Activating a quiet pane must not depend on its terminal producing another
// wake-up before the visible monitor starts following it.
func (state *State) syncMonitorTarget() {
	if state.monitorMenuSession != state.activeSessionID && !state.sidePanelDetachedForSession(sidePanelMonitor, state.monitorMenuSession) {
		state.monitorMenu = false
	}
	// Details the monitor opened belong to the session whose rows they came
	// from; another session's panel must not show them.
	if state.remote.processDetails.fromMonitor && state.remote.session != state.activeSessionID &&
		!state.sidePanelDetachedForSession(sidePanelMonitor, state.remote.session) {
		state.closeRemoteProcessDetails()
	}
	if state.monitorShown(state.deck.ActiveWorkspace()) || state.sidePanelDetached(sidePanelMonitor) {
		state.ensureMonitor(state.contextSession())
	}
}

type monitorDiskText struct {
	path, capacity, percent string
	read, write             string
	value                   float64
	virtual                 bool
}

// monitorListenText is one listening socket's row: the address it binds, what
// it speaks, and who owns it where the host says.
type monitorListenText struct {
	proto, address, process string
	port, pid               int
}

// monitorProcessText is one process row: what it is called with the pid it runs
// under, and the two shares the host gave it. The values stay beside the text so
// the sort control can order the rows it already has.
type monitorProcessText struct {
	name, cpu, memory, rss string
	pid                    int
	cpuValue, memoryValue  float64
}

// monitorMemoryText is one line of the memory breakdown: the pool it names, and
// how much of the host's memory is in it.
type monitorMemoryText struct{ label, value string }

// The process list's sort orders: the collected rows are re-ordered in place, so
// changing one never asks the host for another reading.
const (
	monitorSortCPU = iota
	monitorSortMemory
	monitorSortPID
	monitorSortName
)

type monitorCoreText struct {
	label, percent string
	value          float64
}
type monitorGPUProcessText struct {
	label, memory string
}
type monitorGPUText struct {
	name, memory, util, power, temperature               string
	memoryValue, utilValue, powerValue, temperatureValue float64
	processes                                            []monitorGPUProcessText
	// processesKnown is false for a card whose vendor the monitor does not
	// collect processes for: the section is left out rather than claiming none.
	processesKnown bool
}

// Fixed storage bounds the last minute of samples, independent of session age.
type monitorView struct {
	emptyLines                                []string
	emptyText                                 string
	emptyWidth                                float32
	page                                      int
	coresCollapsed, coresMore, disksCollapsed bool
	// noPerCore is a host whose system has no per-core source (macOS): the
	// section is left out rather than shown empty.
	noPerCore                                                 bool
	cores                                                     []monitorCoreText
	coresTitle, coreMoreText, cpuNote, diskText, diskCapacity string
	gpuRows                                                   []monitorGPUText
	memoryLabel, utilLabel, powerLabel, temperatureLabel      string
	processLabel, noProcessLabel                              string
	diskValue                                                 float64
	diskAvailable                                             bool

	worker *remotestats.DetailsWorker
	// device marks a network device console: its page has only the overview and
	// the interfaces, since it has no disks, processes or logins to show.
	device                                                   bool
	data                                                     remotestats.Details
	sample                                                   remotestats.Sample
	haveDetails, detailsFailed, paused                       bool
	interval                                                 int
	disksOpen, hardwareOpen, loginsClosed, loginsUnsupported bool
	scroll, scrollSynced, contentHeight                      float32
	count                                                    int
	origin                                                   time.Time
	x, cpu, memory, disk, down, up                           [61]float32
	diskIdentity, networkIdentity                            string
	charts                                                   [4]monitorChart
	refreshStarted                                           time.Duration
	refreshVersion                                           uint32
	refreshRunning                                           bool
	refreshReset                                             bool
	version                                                  uint32
	cpuText                                                  string
	memoryText                                               string
	memoryCapacity                                           string
	availableMemory                                          string
	downText                                                 string
	upText                                                   string
	loadText                                                 string
	coresText                                                string
	uptimeText                                               string
	networkText                                              string
	intervalText                                             string
	moreDisks                                                string
	disks                                                    []monitorDiskText
	networks                                                 []remotestats.Network
	// networkShown is the list the card draws: the host's interfaces ordered by
	// networkSort and narrowed by networkQuery.
	networkShown      []remotestats.Network
	networkQuery      string
	networkSearch     ui.Field
	networkSort       int
	networkSortDir    int
	networkSortMenu   bool
	networkSortAnchor gfx.Rect
	listens           []monitorListenText
	listensOpen       bool
	procs             []monitorProcessText
	// procShown is the rows the list draws: procs narrowed by the search box,
	// so clearing the query brings the whole reading back without another one.
	procShown []monitorProcessText
	procQuery string
	// procSearch is the box itself; its editor owns the caret and the input
	// method, so it survives a repaint and the page keeps no copy of the text.
	procSearch                      ui.Field
	memoryRows                      []monitorMemoryText
	procsOpen, memoryOpen, sortMenu bool
	// procMenu is the process row a secondary press opened the actions of:
	// its pid is kept beside the point, so a reading that reorders
	// the list cannot retarget the menu.
	procMenu     bool
	procMenuPID  int
	procMenuAt   gfx.Point
	actionStatus string
	actionFailed bool
	actionAt     time.Time
	procSort     int
	// procSortDir reverses the order procSort chose: asking again for the
	// order already in force flips it.
	procSortDir int
	// sortAnchor is where the process list's sort control was last painted: the
	// card is part of the hand-painted page, so the menu hangs off its rectangle.
	sortAnchor gfx.Rect
	language   string
}

// Panel width is workspace state. Narrow windows use a drawer without
// overwriting the preferred desktop width.
func (state *State) monitorShown(workspace layoutcore.WorkspaceID) bool {
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == sidePanelMonitor && !w.closed {
		return true
	}
	c, ok := state.deck.Context(workspace)
	return ok && c.MonitorOpen
}

// aiPreferredWidth returns the configured or default width of the AI panel,
// without querying aiPanelLimits or aiSharedWidth (avoiding circular recursion
// with independentMonitorReserve).
func (state *State) aiPreferredWidth(size gfx.Size) float32 {
	if state.ai.panelWidth > 0 {
		return max(state.ai.panelWidth, aiPanelMin)
	}
	return min(aiPanelWidth, size.Width*0.42)
}

// monitorAndAICanCoexist reports whether the workspace has room to dock both the
// resource monitor and the assistant beside the terminal and context panels.
func (state *State) monitorAndAICanCoexist(workspace layoutcore.WorkspaceID, size gfx.Size) bool {
	plan := state.workspaceDockPlanWith(workspace, size, state.baseWorkspacePixelBounds(size), true, true)
	return plan.docked(sidePanelAssistant) && plan.docked(sidePanelMonitor)
}

// monitorDrawer reports whether the monitor is currently the active workspace
// modal drawer over the panes at narrow widths.
func (state *State) monitorDrawer(size gfx.Size) bool {
	panel, ok := state.activeWorkspaceDrawerPanel(size)
	return ok && panel == sidePanelMonitor
}

func (state *State) ensureMonitor(session *Session) {
	if session == nil || !state.monitorOffered(session) {
		return
	}
	if session.stats == nil {
		session.stats = &remoteStatsView{state: remoteStatsMeasuring}
		session.stats.panel.interval = 2
		// The memory breakdown and the process list are the page's inventory:
		// they open with it rather than making the user find the chevrons first
		// — the list's search box lives inside it and would be hidden too.
		session.stats.panel.memoryOpen = true
		session.stats.panel.procsOpen = true
		session.stats.panel.hardwareOpen = !session.isLocal()
	}
	v := session.stats
	system := commandSystem(session)
	if !monitorSupported(system) {
		v.state = remoteStatsUnsupported
		return
	}
	vendor := deviceVendorOf(session)
	if deviceConsoleSession(session) {
		if vendor == 0 {
			v.state = remoteStatsUnsupported
			return
		}
		if !v.panel.device {
			v.panel.device = true
			v.panel.page = 0
			v.panel.noPerCore = true
			v.panel.loginsUnsupported = true
		}
	} else if session.interactiveOnlySession() {
		v.state = remoteStatsCommandRefused
		return
	}
	if v.panel.paused {
		return
	}
	if v.panel.device {
		if v.worker == nil && v.state < remoteStatsUnsupported {
			state.cancelRemoteStatsRetry(v)
			if !state.startRemoteStatsWorker(session, v) {
				v.state = remoteStatsUnsupported
			}
		}
		return
	}
	v.panel.noPerCore = system == sshconn.SystemDarwin
	runner := commandRunnerFor(session)
	if v.worker == nil && v.state < remoteStatsUnsupported {
		state.cancelRemoteStatsRetry(v)
		state.startRemoteStatsWorker(session, v)
	}
	if v.panel.worker == nil && v.state < remoteStatsUnsupported {
		v.panel.worker = startMonitorDetails(runner, state.notifyFor(session), system, 5)
	}
}

// openMonitor shows the monitor beside one workspace. Only the workspace on
// screen has a dock plan to refit and the assistant to make room with; a
// background workspace starts sampling when it is activated.
func (state *State) openMonitor(workspaceID layoutcore.WorkspaceID) {
	c, ok := state.deck.Context(workspaceID)
	if !ok {
		return
	}
	active := workspaceID == state.deck.ActiveWorkspace()
	wsSessionID := state.workspaceActiveSessionID(workspaceID)
	willDetach := active && (state.sidePanelDetachedForSession(sidePanelMonitor, wsSessionID) || state.moduleDefaultDetached(moduleMonitorPanel))
	if active && state.terminalPage() && !willDetach && state.ai.openWorkspaces[workspaceID] && !state.sidePanelDetached(sidePanelAssistant) && !state.monitorAndAICanCoexist(workspaceID, state.viewport) {
		state.setAIPanelOpen(false)
	}
	c.MonitorOpen = true
	if state.monitorWidth > 0 && (c.MonitorWidth <= 0 || c.MonitorWidth == layoutcore.DefaultMonitorWidth) {
		c.MonitorWidth = state.monitorWidth
	}
	_ = state.deck.SetContext(workspaceID, c)
	if active {
		state.ensureMonitor(state.contextSession())
		state.monitorMenu = false
		state.contextRect = gfx.Rect{}
		if willDetach {
			state.detachSidePanelForSessionAt(sidePanelMonitor, wsSessionID, nil)
		} else if state.viewport.Width > 0 && state.viewport.Height > 0 {
			state.reconcileWorkspacePanels(state.viewport, sidePanelMonitor)
		}
		state.fitWorkspaceTerminals(workspaceID)
		state.fitSFTP(state.viewport)
	}
	state.save()
}

func (state *State) showMonitor() {
	if state.contextSession() == nil {
		return
	}
	state.openMonitor(state.deck.ActiveWorkspace())
}

// autoOpenMonitor opens the monitor beside a workspace whose session just
// connected when the Connection setting asks for it. Like showMonitor it makes
// room, refits the workspace and saves; checking on connection keeps a panel the
// user closes during the connection closed, until the session connects again.
func (state *State) autoOpenMonitor(session *Session) {
	if !state.monitorPanelAutoOpen || state.terminalOnly || !monitorCapable(session) || session.phase != sshconn.PhaseConnected {
		return
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	if !ok {
		return
	}
	if c, ok := state.deck.Context(workspaceID); !ok || c.MonitorOpen {
		return
	}
	state.openMonitor(workspaceID)
}

func (state *State) closeMonitor() {
	targetSessionID := state.activeSessionID
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == sidePanelMonitor {
		targetSessionID = w.sessionID
		state.closeDetachedPanelWindow(w)
	} else {
		state.closeDetachedSidePanel(sidePanelMonitor)
	}
	id := state.activePanelWorkspace()
	c, _ := state.deck.Context(id)
	c.MonitorOpen = false
	_ = state.deck.SetContext(id, c)
	state.stopRemoteStats(state.contextSession())
	if state.monitorMenuSession == targetSessionID {
		state.monitorMenu = false
	}
	if state.remote.processDetails.fromMonitor && state.remote.session == targetSessionID {
		state.closeRemoteProcessDetails()
	}
	state.monitorRect = gfx.Rect{}
	state.fitWorkspaceTerminals(id)
	state.fitSFTP(state.viewport)
	state.save()
}

func (state *State) clickMonitor(id gfx.ID) bool {
	switch id {
	case hitMonitorClose:
		state.closeMonitor()
		return true
	case hitMonitorMenuDismiss:
		state.monitorMenu = false
		return true
	}
	s := state.contextSession()
	if s == nil || s.stats == nil {
		return false
	}
	v := s.stats
	switch id {
	case hitMonitorHostAddress:
		state.copyMonitorHostAddress(s)
	case hitMonitorPause:
		v.panel.refreshReset = true
		v.panel.paused = !v.panel.paused
		if v.panel.paused {
			state.cancelRemoteStatsRetry(v)
			if v.worker != nil {
				v.worker.Close()
				v.worker = nil
			}
			if v.panel.worker != nil {
				v.panel.worker.Close()
				v.panel.worker = nil
			}
		} else {
			v.state = remoteStatsMeasuring
			state.ensureMonitor(s)
		}
	case hitMonitorInterval:
		own := state.monitorMenu && state.monitorMenuSession == s.ID
		state.monitorMenu = !own
		state.monitorMenuSession = s.ID
	case hitMonitorEvery1, hitMonitorEvery2, hitMonitorEvery5, hitMonitorEvery10:
		if state.monitorMenuSession != s.ID {
			state.monitorMenu = false
			return true
		}
		n := 2
		if id == hitMonitorEvery1 {
			n = 1
		}
		if id == hitMonitorEvery5 {
			n = 5
		}
		if id == hitMonitorEvery10 {
			n = 10
		}
		v.panel.interval = n
		v.panel.refreshReset = true
		state.monitorMenu = false
		if v.worker != nil {
			v.worker.Close()
			v.worker = nil
		}
		if !v.panel.paused {
			v.state = remoteStatsMeasuring
			state.ensureMonitor(s)
		}
		state.formatMonitor(v)
	case hitMonitorDisks:
		v.panel.disksOpen = !v.panel.disksOpen
	case hitMonitorHardware:
		v.panel.hardwareOpen = !v.panel.hardwareOpen
	case hitMonitorLogins:
		v.panel.loginsClosed = !v.panel.loginsClosed
	case hitMonitorOverview, hitMonitorDiskPage, hitMonitorNetworkPage, hitMonitorProcessPage:
		v.panel.page = 0
		if id == hitMonitorProcessPage {
			v.panel.page = 1
		}
		if id == hitMonitorDiskPage {
			v.panel.page = 2
		}
		if id == hitMonitorNetworkPage {
			v.panel.page = 3
		}
		v.panel.scroll = 0
	case hitMonitorCores:
		v.panel.coresCollapsed = !v.panel.coresCollapsed
	case hitMonitorCoresMore:
		v.panel.coresMore = !v.panel.coresMore
	case hitMonitorListens:
		v.panel.listensOpen = !v.panel.listensOpen
	case hitMonitorMemory:
		v.panel.memoryOpen = !v.panel.memoryOpen
	case hitMonitorProcesses:
		v.panel.procsOpen = !v.panel.procsOpen
	case hitMonitorProcSort:
		v.panel.sortMenu = !v.panel.sortMenu
	case hitMonitorSortCPU, hitMonitorSortMemory, hitMonitorSortPID, hitMonitorSortName:
		chosen := monitorSortCPU
		if id == hitMonitorSortMemory {
			chosen = monitorSortMemory
		}
		if id == hitMonitorSortPID {
			chosen = monitorSortPID
		}
		if id == hitMonitorSortName {
			chosen = monitorSortName
		}
		if v.panel.procSort == chosen {
			// The order in force was asked for again: reverse it.
			v.panel.procSortDir = -v.panel.procSortDir
		} else {
			v.panel.procSort, v.panel.procSortDir = chosen, 1
		}
		if v.panel.procSortDir == 0 {
			v.panel.procSortDir = -1
		}
		v.panel.sortMenu = false
		// The host already sent these rows: the order is the panel's to change.
		sortMonitorProcesses(&v.panel)
	case hitMonitorNetSort:
		v.panel.networkSortMenu = !v.panel.networkSortMenu
	case hitMonitorSortNetDefault, hitMonitorSortNetActivity, hitMonitorSortNetName, hitMonitorSortNetRx, hitMonitorSortNetTx, hitMonitorSortNetTotalRx, hitMonitorSortNetTotalTx:
		chosen := networkSortDefault
		switch id {
		case hitMonitorSortNetActivity:
			chosen = networkSortActivity
		case hitMonitorSortNetName:
			chosen = networkSortName
		case hitMonitorSortNetRx:
			chosen = networkSortReceive
		case hitMonitorSortNetTx:
			chosen = networkSortSend
		case hitMonitorSortNetTotalRx:
			chosen = networkSortReceivedTotal
		case hitMonitorSortNetTotalTx:
			chosen = networkSortSentTotal
		}
		switch {
		case chosen == networkSortDefault:
			v.panel.networkSort, v.panel.networkSortDir = networkSortDefault, 1
		case chosen == networkSortActivity:
			v.panel.networkSort, v.panel.networkSortDir = networkSortActivity, 1
		case v.panel.networkSort == chosen:
			// Asking again for the order in force flips it.
			if v.panel.networkSortDir < 0 {
				v.panel.networkSortDir = 1
			} else {
				v.panel.networkSortDir = -1
			}
		default:
			v.panel.networkSort, v.panel.networkSortDir = chosen, 1
		}
		v.panel.networkSortMenu = false
		v.panel.refilterNetworks()
	case hitMonitorDisksCollapse:
		v.panel.disksCollapsed = !v.panel.disksCollapsed
	case hitMonitorRetry:
		state.stopRemoteStats(s)
		state.ensureMonitor(s)
	default:
		return false
	}
	return true
}

// One bounded, timestamped buffer for every metric; missing observations remain
// gaps rather than zeroes. Slow disk metadata is held only while available.
func (state *State) sampleMonitor(v *remoteStatsView, sample remotestats.Sample) {
	p := &v.panel
	p.sample = sample
	if p.interval == 0 {
		p.interval = 2
	}
	state.formatMonitor(v)
	if p.origin.IsZero() {
		p.origin = time.Now()
	}
	p.appendHistory(float32(time.Since(p.origin).Seconds()))
}

func (p *monitorView) appendHistory(seconds float32) {
	if p.count > 0 && seconds-p.x[p.count-1] > max(5, float32(p.interval*3)) {
		// Pause, lost sampling, or a slow response must not draw an interpolated
		// line across an interval for which no observation exists.
		p.pushHistory(p.x[p.count-1] + float32(max(p.interval, 1)))
	}
	p.pushHistory(seconds)
	i := p.count - 1
	sample := p.sample
	if !sample.CPUUnavailable {
		p.cpu[i] = float32(sample.CPUPercent)
	}
	if sample.MemoryTotalBytes > 0 {
		p.memory[i] = 100 * float32(sample.MemoryUsedBytes) / float32(sample.MemoryTotalBytes)
	}
	if p.diskAvailable && !p.detailsFailed {
		p.disk[i] = float32(p.diskValue)
	}
	if !sample.NetworkUnavailable {
		p.down[i] = float32(sample.ReceiveBytesPerSecond) / 1024
		p.up[i] = float32(sample.SendBytesPerSecond) / 1024
	}
	if p.networkIdentity != sample.NetworkInterface {
		nan := float32(math.NaN())
		for j := 0; j < i; j++ {
			p.down[j], p.up[j] = nan, nan
		}
		p.networkIdentity = sample.NetworkInterface
	}
	p.version++
}

func (p *monitorView) pushHistory(seconds float32) {
	arrays := [...]*[61]float32{&p.x, &p.cpu, &p.memory, &p.disk, &p.down, &p.up}
	if p.count == len(p.x) {
		for _, a := range arrays {
			copy(a[:], a[1:])
		}
	} else {
		p.count++
	}
	i := p.count - 1
	p.x[i] = seconds
	nan := float32(math.NaN())
	p.cpu[i], p.memory[i], p.disk[i], p.down[i], p.up[i] = nan, nan, nan, nan, nan
}

func (state *State) formatMonitor(v *remoteStatsView) {
	p := &v.panel
	m := state.messages.Monitor
	p.language = state.language.String()
	p.memoryLabel, p.utilLabel, p.powerLabel, p.temperatureLabel = m.GPUMemory, m.Utilization, m.Power, m.Temperature
	p.processLabel, p.noProcessLabel = m.Processes, m.NoProcesses
	p.cpuText = fmt.Sprintf("%.1f%%", p.sample.CPUPercent)
	if p.sample.CPUUnavailable {
		p.cpuText = "—"
	}
	p.memoryText = "—"
	if p.sample.MemoryTotalBytes > 0 {
		p.memoryText = fmt.Sprintf("%.0f%%", 100*float64(p.sample.MemoryUsedBytes)/float64(p.sample.MemoryTotalBytes))
	}
	p.memoryCapacity = monitorCapacity(p.sample.MemoryUsedBytes, p.sample.MemoryTotalBytes)
	p.availableMemory = "—"
	if p.sample.MemoryTotalBytes > 0 && p.sample.MemoryUsedBytes <= p.sample.MemoryTotalBytes {
		p.availableMemory = monitorBytes(p.sample.MemoryTotalBytes - p.sample.MemoryUsedBytes)
	}
	p.downText = monitorBytes(p.sample.ReceiveBytesPerSecond) + "/s"
	p.upText = monitorBytes(p.sample.SendBytesPerSecond) + "/s"
	if p.sample.NetworkUnavailable {
		p.downText, p.upText = "—", "—"
	}
	p.networkText = m.Network + " · " + m.AllNetworks
	if p.sample.NetworkInterface != "" {
		p.networkText = m.Network + " · " + p.sample.NetworkInterface
	}
	p.loadText = m.WaitingDetails
	p.coresText = "—"
	if p.haveDetails && p.data.CPUCount > 0 {
		p.coresText = fmt.Sprintf(m.CPUCountFmt, p.data.CPUCount)
		p.loadText = fmt.Sprintf(m.LoadFmt, p.data.Load[0], p.data.Load[1], p.data.Load[2])
	}
	if p.data.LoadUnavailable {
		p.loadText = m.LoadUnavailable
	}
	p.cpuNote = p.coresText
	if p.haveDetails && !p.data.LoadUnavailable {
		p.cpuNote += " · " + fmt.Sprintf(m.LoadShortFmt, p.data.Load[0])
	}
	if p.device {
		// A device has no logical cores or load average to put under the CPU
		// reading; the tile keeps the reading alone.
		p.cpuNote = ""
	}
	p.cores = p.cores[:0]
	singleGroup := true
	for _, core := range p.sample.Cores {
		if strings.Contains(core.ID, ",") && !strings.HasPrefix(core.ID, "0,") {
			singleGroup = false
			break
		}
	}
	for _, core := range p.sample.Cores {
		name := strings.ReplaceAll(core.ID, ",", ":")
		id := core.ID
		if singleGroup {
			id = strings.TrimPrefix(id, "0,")
		}
		if n, err := strconv.Atoi(id); err == nil {
			name = strconv.Itoa(n + 1)
		}
		p.cores = append(p.cores, monitorCoreText{label: state.noteText("Core ", "核心 ", "Ядро ") + name, percent: fmt.Sprintf("%.1f%%", core.Percent), value: core.Percent})
	}
	p.coresTitle = fmt.Sprintf(m.CoresTitleFmt, max(p.data.CPUCount, len(p.cores)))
	if p.data.CPUCount == 0 && len(p.cores) == 0 {
		p.coresTitle = m.CPU + " · " + m.Unavailable
	}
	p.coreMoreText = fmt.Sprintf(m.CoresMoreFmt, len(p.cores))
	if p.data.CPUCount > len(p.cores) {
		p.coreMoreText = fmt.Sprintf(m.PartialCoresFmt, len(p.cores), p.data.CPUCount)
	}
	up := p.sample.UptimeSeconds
	if up == 0 {
		up = p.data.Uptime
	}
	p.uptimeText = fmt.Sprintf(m.UptimeFmt, int(up)/86400, int(up)%86400/3600)
	if p.interval == 0 {
		p.interval = 2
	}
	p.intervalText = fmt.Sprintf(m.IntervalFmt, p.interval)
	p.disks = p.disks[:0]
	for _, d := range p.data.Disks {
		read, write := "—", "—"
		if d.HasIO {
			read, write = monitorBytes(d.ReadBytesPerSecond)+"/s", monitorBytes(d.WriteBytesPerSecond)+"/s"
		}
		p.disks = append(p.disks, monitorDiskText{path: d.Path, capacity: monitorCapacity(d.Used, d.Total), percent: fmt.Sprintf("%.0f%%", d.Percent), read: read, write: write, value: d.Percent, virtual: d.Virtual})
	}
	diskIdentity := ""
	p.diskAvailable = false
	p.diskValue = 0
	p.diskText, p.diskCapacity = "—", m.Unavailable
	for _, d := range p.disks {
		if !d.virtual {
			if p.diskAvailable && !strings.EqualFold(d.path, p.data.PrimaryDisk) {
				continue
			}
			diskIdentity = d.path
			p.diskAvailable = true
			p.diskText = d.percent
			p.diskCapacity = d.capacity
			p.diskValue = d.value
			if p.data.PrimaryDisk == "" || strings.EqualFold(d.path, p.data.PrimaryDisk) {
				break
			}
		}
	}
	if diskIdentity != p.diskIdentity {
		for i := 0; i < p.count; i++ {
			p.disk[i] = float32(math.NaN())
		}
		p.diskIdentity = diskIdentity
	}
	visible := 0
	for _, d := range p.disks {
		if !d.virtual && visible < 3 {
			visible++
		}
	}
	p.moreDisks = fmt.Sprintf(m.MoreDisksFmt, max(0, len(p.disks)-visible))
	// The raw interfaces stay in the host's order; sortNetworks and the search
	// query produce the copy the card draws without touching the reading.
	p.networks = append(p.networks[:0], p.data.Networks...)
	p.networkQuery = p.networkSearch.Text()
	p.refilterNetworks()
	p.listens = p.listens[:0]
	for _, l := range p.data.Listens {
		p.listens = append(p.listens, monitorListenText{proto: l.Proto, address: l.Address, process: l.Process, port: l.Port, pid: l.PID})
	}
	p.procs = p.procs[:0]
	for _, process := range p.data.Processes {
		p.procs = append(p.procs, monitorProcessText{
			name: process.Name, pid: process.PID,
			cpu:      fmt.Sprintf("%.1f%%", process.CPUPercent),
			memory:   fmt.Sprintf("%.1f%%", process.MemoryPercent),
			rss:      monitorBytes(process.MemoryBytes),
			cpuValue: process.CPUPercent, memoryValue: process.MemoryPercent,
		})
	}
	sortMonitorProcesses(p)
	memory := p.data.Memory
	pool := func(bytes uint64) string {
		if memory.Total == 0 {
			return "—"
		}
		return monitorBytes(bytes)
	}
	// Swap reads used over total: a host with none configured says so once.
	swap := func() string {
		if memory.SwapTotal == 0 {
			return "—"
		}
		return monitorBytes(memory.SwapTotal-memory.SwapFree) + " / " + monitorBytes(memory.SwapTotal)
	}
	p.memoryRows = append(p.memoryRows[:0],
		monitorMemoryText{label: m.MemoryTotal, value: pool(memory.Total)},
		monitorMemoryText{label: m.MemoryAvailable, value: pool(memory.Available)},
		monitorMemoryText{label: m.MemoryFree, value: pool(memory.Free)},
		monitorMemoryText{label: m.MemoryBuffers, value: pool(memory.Buffers)},
		monitorMemoryText{label: m.MemoryCached, value: pool(memory.Cached)},
		monitorMemoryText{label: m.MemorySwap, value: swap()},
	)
	p.gpuRows = p.gpuRows[:0]
	for index := range p.sample.GPUs {
		gpu := &p.sample.GPUs[index]
		name := gpu.Name
		if len(p.sample.GPUs) > 1 {
			name = fmt.Sprintf("GPU%d · %s", gpu.Index, gpu.Name)
		}
		row := monitorGPUText{
			name:             name,
			memory:           monitorGPUUsage(gpu.MemoryUsedBytes, gpu.MemoryTotalBytes, gpu.MemoryKnown),
			memoryValue:      percentOf(gpu.MemoryUsedBytes, gpu.MemoryTotalBytes),
			util:             "—",
			utilValue:        -1,
			power:            "—",
			powerValue:       -1,
			temperature:      "—",
			temperatureValue: -1,
			processesKnown:   gpu.ProcessesKnown,
		}
		if gpu.UtilPercent >= 0 {
			row.util = fmt.Sprintf("%.0f%%", gpu.UtilPercent)
			row.utilValue = gpu.UtilPercent
		}
		if gpu.PowerLimitWatts > 0 && gpu.PowerWatts >= 0 {
			row.power = fmt.Sprintf("%.0f / %.0f W", gpu.PowerWatts, gpu.PowerLimitWatts)
			row.powerValue = 100 * gpu.PowerWatts / gpu.PowerLimitWatts
		} else if gpu.PowerWatts >= 0 {
			row.power = fmt.Sprintf("%.0f W", gpu.PowerWatts)
		}
		if gpu.TemperatureC >= 0 {
			row.temperature = fmt.Sprintf("%.0f°C", gpu.TemperatureC)
			row.temperatureValue = gpu.TemperatureC / 110 * 100
		}
		for _, process := range gpu.Processes {
			memory := "—"
			if process.MemoryKnown {
				memory = monitorBytes(process.MemoryUsedBytes)
			}
			row.processes = append(row.processes, monitorGPUProcessText{
				label:  fmt.Sprintf("%s · PID %d", process.Name, process.PID),
				memory: memory,
			})
		}
		p.gpuRows = append(p.gpuRows, row)
	}
}

func percentOf(value, total uint64) float64 {
	if total == 0 {
		return -1
	}
	return min(100, 100*float64(value)/float64(total))
}

func monitorGPUUsage(used, total uint64, known bool) string {
	if total > 0 {
		return monitorCapacity(used, total)
	}
	if known || used > 0 {
		return monitorBytes(used)
	}
	return "—"
}

func monitorBytes(value uint64) string {
	units := [...]string{"B", "KiB", "MiB", "GiB", "TiB"}
	v := float64(value)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", value)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
func monitorCapacity(used, total uint64) string {
	if total == 0 {
		return "—"
	}
	units := [...]string{"B", "KiB", "MiB", "GiB", "TiB"}
	scale := float64(1)
	i := 0
	for float64(total)/scale >= 1024 && i < len(units)-1 {
		scale *= 1024
		i++
	}
	if used > 0 && float64(used)/scale < .1 {
		return fmt.Sprintf("%s / %.1f %s", monitorBytes(used), float64(total)/scale, units[i])
	}
	return fmt.Sprintf("%.1f / %.1f %s", float64(used)/scale, float64(total)/scale, units[i])
}

// refilterProcesses rebuilds the rows the list shows: everything the host
// reported, narrowed by the search box. The snapshot itself is kept, so
// clearing the query needs no new reading.
func (p *monitorView) refilterProcesses() {
	query := strings.ToLower(strings.TrimSpace(p.procQuery))
	p.procShown = p.procShown[:0]
	for _, process := range p.procs {
		if query == "" || strings.Contains(strings.ToLower(process.name), query) || strings.Contains(strconv.Itoa(process.pid), query) {
			p.procShown = append(p.procShown, process)
		}
	}
}

// sortMonitorProcesses orders the rows the panel already has, never the host's
// list: the CPU and memory orders are largest first, and a tie keeps the rows in
// pid order so the list does not reshuffle itself on every reading.
func sortMonitorProcesses(p *monitorView) {
	reversed := p.procSortDir < 0
	sort.SliceStable(p.procs, func(i, j int) bool {
		a, b := p.procs[i], p.procs[j]
		if reversed {
			a, b = b, a
		}
		switch p.procSort {
		case monitorSortMemory:
			if a.memoryValue != b.memoryValue {
				return a.memoryValue > b.memoryValue
			}
		case monitorSortPID:
			return a.pid < b.pid
		case monitorSortName:
			first, second := strings.ToLower(a.name), strings.ToLower(b.name)
			if first != second {
				return first < second
			}
		default:
			if a.cpuValue != b.cpuValue {
				return a.cpuValue > b.cpuValue
			}
		}
		return a.pid < b.pid
	})
}

// refilterNetworks rebuilds the interface rows the card draws: the host's
// reading narrowed by the search box and ordered by the chosen sort. The raw
// reading is kept, so clearing the query needs no new reading from the host.
func (p *monitorView) refilterNetworks() {
	p.networkQuery = p.networkSearch.Text()
	p.networkShown = sortNetworks(filterNetworks(p.networks, p.networkQuery), p.networkSort, p.networkSortDir)
}

// monitorNetworkAddress is the line under an interface's name: its first two
// addresses, IPv4 first as the collector orders them.
func monitorNetworkAddress(addresses []string) string { return networkAddressLine(addresses) }
