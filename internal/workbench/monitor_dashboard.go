package workbench

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"motty/internal/monitoring"
	"motty/internal/remotestats"
	"motty/internal/sshconn"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

var dashboardHits = tree.Feature("monitor-dashboard")
var (
	hitDashboard              = tree.ID(dashboardHits, "navigation")
	hitDashboardNew           = tree.ID(dashboardHits, "new")
	hitDashboardToggle        = tree.ID(dashboardHits, "start-stop")
	hitDashboardSwitch        = tree.ID(dashboardHits, "switch")
	hitDashboardEdit          = tree.ID(dashboardHits, "edit")
	hitDashboardDelete        = tree.ID(dashboardHits, "delete")
	hitDashboardSimple        = tree.ID(dashboardHits, "simple")
	hitDashboardDetailed      = tree.ID(dashboardHits, "detailed")
	hitDashboardSearch        = tree.ID(dashboardHits, "search")
	hitDashboardInterval      = tree.ID(dashboardHits, "interval")
	hitDashboardRetention     = tree.ID(dashboardHits, "retention")
	hitDashboardDismiss       = tree.ID(dashboardHits, "dismiss")
	hitDashboardScroll        = tree.ID(dashboardHits, "scroll")
	hitDashboardThumb         = tree.ID(dashboardHits, "thumb")
	hitDashboardXThumb        = tree.ID(dashboardHits, "horizontal-thumb")
	hitDashboardDialogSave    = tree.ID(dashboardHits, "dialog-save")
	hitDashboardDialogCancel  = tree.ID(dashboardHits, "dialog-cancel")
	hitDashboardName          = tree.ID(dashboardHits, "name")
	hitDashboardNote          = tree.ID(dashboardHits, "note")
	hitDashboardHostQuery     = tree.ID(dashboardHits, "host-query")
	hitDashboardHostScroll    = tree.ID(dashboardHits, "host-scroll")
	hitDashboardHostThumb     = tree.ID(dashboardHits, "host-thumb")
	hitDashboardPanelList     = tree.Sub(dashboardHits, tree.Name("panel"))
	hitDashboardIntervalList  = tree.Sub(dashboardHits, tree.Name("interval-option"))
	hitDashboardRetentionList = tree.Sub(dashboardHits, tree.Name("retention-option"))
	hitDashboardHostList      = tree.Sub(dashboardHits, tree.Name("host-option"))
	hitDashboardMissingList   = tree.Sub(dashboardHits, tree.Name("missing-host"))
	hitDashboardTerminalList  = tree.Sub(dashboardHits, tree.Name("terminal"))
	hitDashboardRetryList     = tree.Sub(dashboardHits, tree.Name("retry"))
)
var hitDashboardViewList = tree.Sub(dashboardHits, tree.Name("host-view"))
var hitDashboardSimpleViewList = tree.Sub(dashboardHits, tree.Name("simple-view"))
var hitDashboardSimpleMounts = tree.Sub(dashboardHits, tree.Name("simple-mounts"))
var hitDashboardSudoList = tree.Sub(dashboardHits, tree.Name("sudo"))
var hitDashboardSimpleDivider = tree.ID(dashboardHits, "simple-divider")
var hitDashboardHostLabel = tree.Sub(dashboardHits, tree.Name("host-label"))
var dashboardIntervals = [...]int{2, 5, 10, 30, 60}

// dashboardIntervalIcons is the refresh globe every interval choice shows.
var dashboardIntervalIcons = func() []gfx.Icon {
	icons := make([]gfx.Icon, len(dashboardIntervals))
	for index := range icons {
		icons[index] = remoteRefreshClock
	}
	return icons
}()
var dashboardRetentions = [...]int{15, 60, 360, 1440}

type dashboardEditor struct {
	id                            string
	name, note, query             text.Editor
	nameField, noteField          dialogField
	queryBound                    bool
	queryField                    ui.Field
	selected                      []string
	error                         string
	errorSelection                ui.TextSelectionState // what the user selected of error, to copy it
	scroll, scrollSynced, content float32
	bounds                        gfx.Rect
	fromHosts                     bool
	page                          int
	groups                        []string
	group                         string
	groupFilter, selectedOnly     bool
	orderMode                     hostOrderMode
	orderModeChoice               int
	groupChoice                   int
	groupChoices                  []int
	picker                        dashboardPicker
	orderList                     ui.ListState
	orderSelected                 []string
	orderKeys                     map[string]int
	orderKeyNext                  int
	orderInit                     bool
}
type dashboardState struct {
	panels          []monitoring.Panel
	active          string
	running         map[string]bool
	engine          monitoring.Engine
	sources         map[string]*dashboardSource
	rows            map[string]*dashboardRow
	search          text.Editor
	searchField     ui.Field
	searchBound     bool
	editor          dashboardEditor
	body            gfx.Rect
	scroll, content float32
	refresh         monitorView
	scrollSynced    float32
	addHosts        []string
	addAnchor       gfx.Rect
	visibleIDs      []string
	panelOrder      []int
	// pendingDiskFocus keeps focus on the row whose mount summary opened Disks.
	pendingDiskFocus *dashboardRow
	panelChoice      int
	modeChoice       int
	intervalChoice   int
	retentionChoice  int
	// The simple view's host column: its width once the user drags the
	// divider, the drag's pointer offset, the header's painted origin and a
	// double click waiting for the next paint to measure the names.
	simpleHost       float32
	simpleChosen     bool
	simpleFitPending bool
	simpleDragging   bool
	simpleGrab       float32
	simpleHead       gfx.Rect
	// visible reports whether the dashboard is the page the window last
	// painted, so a background panel does not repaint the window from another
	// section. Paint writes it; collector goroutines read it.
	visible atomic.Bool
}
type dashboardSource struct {
	session              Session
	interval, collecting int
	metrics              remotestats.Metrics
	cancel               context.CancelFunc
	errors               chan error
	blocked              bool
	connected            bool
	retry                int
	retryAt              time.Duration
	timer                *time.Timer
}

func (d *dashboardState) panelDefinitions() []monitoring.Panel {
	panels := slices.Clone(d.panels)
	for i := range panels {
		panels[i] = panels[i].Clone()
	}
	return panels
}

// The space keeps this reference outside the saved catalog ID namespace.
const dashboardLocalHostID = "local monitor"

// dashboardHostEligible reports whether this platform can sample the target.
func dashboardHostEligible(h Host) bool {
	if h.ID == localHostID {
		return runtime.GOOS != "js" && monitorSupported(h.System)
	}
	return h.isSSH() && !h.bootTerminal() && !h.probesDisabled()
}

func dashboardCanOpenTerminal(h Host) bool {
	return h.ID != 0 && (h.ID != localHostID || dashboardHostEligible(h))
}

// dashboardLocalHost is the dashboard's stand-in for this computer: the shape a
// local session carries, named by its hostname so several panels read plainly,
// under the reserved panel id.
func (s *State) dashboardLocalHost() Host {
	name, _ := localMachineName()
	label := s.messages.LocalTerminalTitle
	if name != "" {
		label += " (" + name + ")"
	}
	return Host{ID: localHostID, CatalogID: dashboardLocalHostID, Label: label, Address: name, System: localSystem()}
}

// dashboardHostItem is the list item number a host's dashboard controls carry.
// A saved host keeps its ID; this computer is item zero, which no saved host
// uses because host IDs start at one.
func dashboardHostItem(h Host) int {
	if h.ID == localHostID {
		return 0
	}
	return int(h.ID)
}

// dashboardHostByItem is the host a dashboard control's item number names.
func (s *State) dashboardHostByItem(item int) (Host, bool) {
	if item == 0 {
		return s.dashboardLocalHost(), true
	}
	return s.hostByID(uint32(item))
}

// dashboardCanSudo reports whether a card offers the sudo switch: a connected
// saved host on a system with sudo. This computer runs the monitor as the
// signed-in user already, so it has none.
func dashboardCanSudo(source *dashboardSource) bool {
	return source != nil && source.session.phase == sshconn.PhaseConnected &&
		source.session.host.System != sshconn.SystemWindows && source.session.host.ID != localHostID
}

// dashboardHostAddress is the address a panel card shows: this computer's name,
// or a saved host with the port it connects to.
func dashboardHostAddress(h Host) string {
	if h.ID == localHostID {
		return h.Address
	}
	port := h.Port
	if port == 0 {
		port = 22
	}
	return net.JoinHostPort(h.Address, strconv.Itoa(int(port)))
}

func (s *State) dashboardPanel() *monitoring.Panel {
	for i := range s.dashboard.panels {
		if s.dashboard.panels[i].ID == s.dashboard.active {
			return &s.dashboard.panels[i]
		}
	}
	return nil
}
func (s *State) dashboardHost(id string) (Host, bool) {
	if id == dashboardLocalHostID {
		return s.dashboardLocalHost(), true
	}
	return s.hostByCatalogID(id)
}

func (s *State) reconcileDashboard() {
	d := &s.dashboard
	if d.sources == nil {
		d.sources = make(map[string]*dashboardSource)
	}
	for _, p := range d.panels {
		d.engine.Set(p, d.running[p.ID])
	}
	wanted := d.engine.Wanted()
	for id, source := range d.sources {
		if _, ok := wanted[id]; !ok {
			s.closeDashboardSource(source)
			delete(d.sources, id)
		}
	}
	ids := make([]string, 0, len(wanted))
	for id := range wanted {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int {
		ha, oka := s.dashboardHost(a)
		hb, okb := s.dashboardHost(b)
		if oka != okb {
			if oka {
				return -1
			}
			return 1
		}
		if oka && ha.ID != hb.ID {
			if ha.ID < hb.ID {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, id := range ids {
		interval := wanted[id]
		metrics := d.engine.Metrics(id)
		host, ok := s.dashboardHost(id)
		if !ok {
			d.engine.SetStatus(id, monitoring.Missing)
			continue
		}
		if !dashboardHostEligible(host) {
			if source := d.sources[id]; source != nil {
				s.closeDashboardSource(source)
				delete(d.sources, id)
			}
			d.engine.SetStatus(id, monitoring.Unsupported)
			continue
		}
		source := d.sources[id]
		if source == nil {
			source = &dashboardSource{session: Session{ID: s.nextSessionID, HostID: host.ID, Title: host.Label, Address: s.sessionAddress(host), host: host}, interval: interval, metrics: metrics}
			s.nextSessionID++
			d.sources[id] = source
			s.connectDashboardSource(source)
		} else if source.interval != interval || source.metrics != metrics {
			source.interval = interval
			source.metrics = metrics
			source.blocked = false
			s.dashboard.engine.BeginSource(id)
			if source.cancel != nil {
				source.cancel()
				source.cancel = nil
				source.collecting = 0
				source.errors = nil
			}
		}
	}
	s.pumpDashboard()
}

func (s *State) connectDashboardSource(source *dashboardSource) {
	source.session.sudoCommands, source.session.sudoPassword = false, ""
	s.dashboard.engine.BeginSource(source.session.host.CatalogID)
	if source.cancel != nil {
		source.cancel()
		source.cancel = nil
	}
	source.collecting = 0
	source.retryAt = 0
	source.errors = nil
	if source.session.conn != nil {
		source.session.conn.Cancel()
		source.session.conn = nil
	}
	if host, ok := s.dashboardHost(source.session.host.CatalogID); ok {
		source.session.host = s.withAskedUser(source.session.host, host).forNewLogin()
		source.session.HostID = host.ID
		source.session.Title = host.Label
		source.session.Address = s.sessionAddress(source.session.host)
	}
	if source.timer != nil {
		source.timer.Stop()
		source.timer = nil
	}
	v := &source.session
	v.usernameAsked, v.usernameQueued = false, false
	v.phase = sshconn.PhaseConnecting
	v.version = 0
	v.answered = 0
	v.otpSent = nil
	v.attempt = 0
	v.round = 0
	v.prompt = 0
	v.exchange, v.seenExchange, v.factorAccepted = 0, 0, false
	v.passwordSaveChoice = passwordSaveChoice{}
	v.questions = nil
	v.err = nil
	v.pendingSecretName = ""
	v.pendingSecretValue = ""
	if source.session.host.ID == localHostID {
		// This computer has no transport to dial: the local connection is
		// connected at once, and the monitor samples it in process (Windows) or
		// with the same fixed commands a local terminal runs.
		source.session.conn = newLocalConn("", networkProxyDirect)
		source.blocked = false
		source.retryAt = 0
		s.dashboard.engine.SetStatus(source.session.host.CatalogID, monitoring.Connecting)
		return
	}
	if s.asksSSHUsername(v.host) {
		if !v.host.PromptUsername && s.pendingUsername == "" {
			v.usernameSuggested = s.askedUserSuggestion(v.host)
		}
		source.blocked = true
		source.retryAt = 0
		s.dashboard.engine.SetStatus(v.host.CatalogID, monitoring.Waiting)
		s.waitForSSHUsername(v, v.host)
		return
	}
	s.dialDashboardSource(source)
}

func (s *State) dialDashboardSource(source *dashboardSource) {
	v := &source.session
	v.phase = sshconn.PhaseConnecting
	v.Address = s.sessionAddress(v.host)
	v.endpoint = sshconn.Endpoint{Host: v.host.Address, Port: v.host.Port, User: s.login(v.host)}
	v.role = sshconn.EndpointTarget
	v.freezeDialedSSHPolicy(v.host)
	auxConn := v.host.interactiveAuxConn()
	var (
		config sshconn.Config
		ok     bool
	)
	if auxConn {
		config, ok = s.auxiliarySSHConfigFor(v, v.host)
		v.interactiveOnly = v.host.InteractiveOnly
		v.interactiveAuxConn = true
	} else {
		config, ok = s.sshConfigFor(v, v.host)
	}
	if !ok {
		v.phase = sshconn.PhaseFailed
		source.blocked = true
		s.dashboard.engine.SetStatus(v.host.CatalogID, monitoring.Failed)
		return
	}
	v.conn, v.shared = nil, false
	if s.shareConnections == shareConnectionsOn && !auxConn {
		if shared, _ := s.shareFrom(v, v.host, 0); shared != nil {
			v.conn, v.shared = shared, true
		}
	}
	if v.conn == nil {
		v.conn = s.options.Dial(config)
	}
	source.blocked = false
	source.retryAt = 0
	s.dashboard.engine.SetStatus(v.host.CatalogID, monitoring.Connecting)
}
func (s *State) closeDashboardSource(source *dashboardSource) {
	source.session.sudoCommands, source.session.sudoPassword = false, ""
	s.dashboard.engine.BeginSource(source.session.host.CatalogID)
	source.collecting = 0
	source.errors = nil
	if source.cancel != nil {
		source.cancel()
		source.cancel = nil
	}
	if source.timer != nil {
		source.timer.Stop()
		source.timer = nil
	}
	source.session.usernameQueued, source.session.usernameAsked = false, false
	source.session.usernameSuggested = ""
	if s.modalSession == source.session.ID {
		s.closeModal()
	}
	if s.modal == modalSudoSFTP && s.sudoSFTP.dashboard && s.sudoSFTP.sessionID == source.session.ID {
		s.closeModal()
	}
	if source.session.conn != nil {
		source.session.conn.Cancel()
		source.session.conn = nil
	}
}
func (s *State) closeDashboard() {
	for _, source := range s.dashboard.sources {
		s.closeDashboardSource(source)
	}
	s.dashboard.sources = nil
}

func (s *State) pumpDashboard() {
	for id, source := range s.dashboard.sources {
		host, exists := s.dashboardHost(id)
		if !exists || !dashboardHostEligible(host) {
			s.closeDashboardSource(source)
			delete(s.dashboard.sources, id)
			status := monitoring.Missing
			if exists {
				status = monitoring.Unsupported
			}
			s.dashboard.engine.SetStatus(id, status)
			continue
		}
		if s.sessionAddress(s.withAskedUser(source.session.host, host)) != source.session.Address {
			s.closeDashboardSource(source)
			source.connected = false
			source.retry = 0
			s.connectDashboardSource(source)
		}
		v := &source.session
		if source.retryAt > 0 && s.now() >= source.retryAt {
			s.connectDashboardSource(source)
		}
		if v.conn == nil {
			continue
		}
		status := v.conn.Status()
		if status.Version != v.version || status.Phase != v.phase {
			v.version, v.phase = status.Version, status.Phase
			s.adoptAuthPrompt(v, status)
			v.hostKey, v.questions, v.identity = status.HostKey, status.Questions, status.IdentityPath
			v.role, v.err = status.EndpointRole, status.Err
			if status.Endpoint.Host != "" {
				v.endpoint = status.Endpoint
			}
			s.adoptSystem(v, status)
			if s.modalSession == v.ID && !isPromptPhase(v.phase) {
				s.closeModal()
			}
			if v.phase == sshconn.PhaseConnected {
				source.connected = true
				source.retry = 0
				s.rememberSecret(v)
			}
			if v.phase == sshconn.PhaseClosed || v.phase == sshconn.PhaseFailed {
				v.sudoCommands, v.sudoPassword = false, ""
				s.dashboard.engine.BeginSource(id)
				if source.cancel != nil {
					source.cancel()
					source.cancel = nil
					source.collecting = 0
				}
				s.dashboard.engine.SetStatus(id, monitoring.Failed)
				if !v.host.PromptUsername && (!v.host.interactiveAuxConn() || source.connected) && source.connected && (errors.Is(status.Err, sshconn.ErrDisconnected) || source.retry > 0) && !reconnectTerminalError(status.Err) && s.connectionReconnect.permits(source.retry+1) {
					source.retry++
					delay := reconnectDelay(source.retry)
					source.retryAt = s.now() + delay
					if source.timer != nil {
						source.timer.Stop()
					}
					source.timer = time.AfterFunc(delay, func() {
						if s.options.Invalidate != nil {
							s.options.Invalidate()
						}
					})
				}
			}
		}
		if source.errors != nil {
			select {
			case err := <-source.errors:
				source.blocked = true
				if source.cancel != nil {
					source.cancel()
					source.cancel = nil
				}
				source.collecting = 0
				state := monitoring.Failed
				gatewayRefused := source.session.unprobedGateway() &&
					(errors.Is(err, remotestats.ErrMalformed) || errors.Is(err, remotestats.ErrStalled) || errors.Is(err, remotestats.ErrEnded))
				if errors.Is(err, remotestats.ErrUnsupported) || errors.Is(err, sshconn.ErrCommandRefused) || gatewayRefused {
					state = monitoring.Unsupported
				}
				s.dashboard.engine.SetStatus(id, state)
			default:
			}
		}
		if v.phase == sshconn.PhaseConnected && !source.blocked && source.collecting == 0 {
			s.startDashboardCollector(id, source)
		}
	}
}

func (s *State) startDashboardCollector(id string, source *dashboardSource) {
	system := source.session.host.System
	if !monitorSupported(system) || (source.session.interactiveOnlySession() && !source.session.host.interactiveAuxConn()) {
		source.blocked = true
		s.dashboard.engine.SetStatus(id, monitoring.Unsupported)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	source.cancel = cancel
	source.collecting = source.interval
	faults := make(chan error, 1)
	source.errors = faults
	// Disks and interfaces change slowly; their details keep the sidebar's
	// five-second floor even when the sample cadence is faster, so a fast
	// panel does not run df and interface counters every two seconds.
	runner := commandRunnerFor(&source.session)
	worker := startSessionMonitorWorker(&source.session, runner, nil, source.interval, source.metrics)
	details := startSessionMonitorDetails(&source.session, runner, nil, max(source.interval, 5), source.metrics)
	var detailResults <-chan remotestats.DetailResult
	if details != nil {
		detailResults = details.Results()
	}
	engine, wake, visible := &s.dashboard.engine, s.options.Invalidate, &s.dashboard.visible
	// A sample only needs a repaint while the page is on screen. Connection
	// progress still wakes the window through the session's own notify relay,
	// and a collector error below always wakes it.
	notifySample := func() {
		if wake != nil && visible.Load() {
			wake()
		}
	}
	generation := engine.BeginSource(id)
	go func() {
		defer worker.Close()
		if details != nil {
			defer details.Close()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case r, ok := <-worker.Results():
				if !ok {
					return
				}
				if ctx.Err() != nil {
					return
				}
				if r.Err != nil {
					select {
					case faults <- r.Err:
					default:
					}
					if wake != nil {
						wake()
					}
					return
				}
				if r.Details != nil {
					engine.DetailsFrom(id, generation, *r.Details, false)
				}
				engine.PublishFrom(id, generation, time.Now(), r.Sample)
				notifySample()
			case r, ok := <-detailResults:
				if !ok {
					detailResults = nil
					continue
				}
				if ctx.Err() != nil {
					return
				}
				engine.DetailsFrom(id, generation, r.Details, r.Err != nil)
				notifySample()
			}
		}
	}()
}

func (s *State) openDashboardEditor(edit bool) {
	e := dashboardEditor{}
	if edit {
		if p := s.dashboardPanel(); p != nil {
			e.id = p.ID
			e.name.Insert(p.Name)
			e.note.Insert(p.Note)
			e.selected = slices.Clone(p.Hosts)
		}
	}
	s.dashboard.editor = e
	s.modal = modalDashboard
}
func (s *State) submitDashboard() {
	d, e, m := &s.dashboard, &s.dashboard.editor, s.messages.Dashboard
	name := strings.TrimSpace(e.name.String())
	if name == "" || utf8.RuneCountInString(name) > 40 {
		e.error = m.NameRequired
		e.page = 0
		return
	}
	for _, p := range d.panels {
		if p.ID != e.id && strings.EqualFold(p.Name, name) {
			e.error = m.DuplicateName
			e.page = 0
			return
		}
	}
	if len(e.selected) == 0 {
		e.error = m.HostsRequired
		e.page = 0
		return
	}
	p := monitoring.Panel{ID: e.id, Name: name, Note: string([]rune(strings.TrimSpace(e.note.String()))[:min(160, utf8.RuneCountInString(strings.TrimSpace(e.note.String())))]), Hosts: slices.Clone(e.selected), Interval: 5, Retention: 60}
	index := -1
	for i := range d.panels {
		if d.panels[i].ID == p.ID {
			index = i
			p.Simple = d.panels[i].Simple
			p.Interval = d.panels[i].Interval
			p.Retention = d.panels[i].Retention
			p.Display = d.panels[i].Display
		}
	}
	if index < 0 {
		p.ID = rand.Text()
		d.panels = append(d.panels, p)
	} else {
		p.Normalize()
		d.panels[index] = p
	}
	d.active = p.ID
	if e.fromHosts {
		s.setActiveSection(sectionDashboard)
	}
	d.search = text.Editor{}
	d.scroll = 0
	s.pruneDashboardRows(p.ID, p.Hosts)
	s.closeModal()
	s.reconcileDashboard()
	s.save()
}
func (s *State) deleteDashboard() {
	p := s.dashboardPanel()
	if p == nil {
		return
	}
	id := p.ID
	m := s.messages.Dashboard
	s.openForm(formDialog{title: m.Delete, description: m.DeletePrompt, submit: m.Delete, danger: true, run: func(s *State, _ *formDialog) string {
		d := &s.dashboard
		d.panels = slices.DeleteFunc(d.panels, func(p monitoring.Panel) bool { return p.ID == id })
		delete(d.running, id)
		d.engine.Remove(id)
		d.active = ""
		if len(d.panels) > 0 {
			d.active = d.panels[0].ID
		}
		s.pruneDashboardRows(id, nil)
		d.search = text.Editor{}
		d.scroll = 0
		s.reconcileDashboard()
		s.save()
		return ""
	}})
}
func (s *State) dashboardEditorFor(hit gfx.ID) *text.Editor {
	if s.modal == modalDashboard {
		if s.dashboard.editor.page != 0 {
			return nil
		}
		switch hit {
		case hitDashboardName:
			return &s.dashboard.editor.name
		case hitDashboardNote:
			return &s.dashboard.editor.note
		case hitDashboardHostQuery:
			return &s.dashboard.editor.query
		}
	}
	if s.modal == modalNone && s.activeSection == sectionDashboard && hit == hitDashboardSearch {
		return &s.dashboard.search
	}
	return nil
}
func (s *State) clickDashboard(id gfx.ID) bool {
	d := &s.dashboard
	if s.clickDashboardManagement(id) {
		return true
	}
	if s.modal == modalDashboard {
		switch {
		case id == hitDashboardSelectMatches && d.editor.page == 0:
			s.toggleDashboardMatches()
		case id.Scope() == hitDashboardOrderModes && d.editor.page == 1:
			if mode := hostOrderMode(item(id)); mode <= hostOrderIP {
				s.sortDashboardHosts(mode)
			}
		case id == hitDashboardSelectedOnly:
			d.editor.selectedOnly = !d.editor.selectedOnly
			d.editor.scroll = 0
		case id.Scope() == hitDashboardGroupList:
			i := item(id)
			if i >= 0 && i <= len(d.editor.groups) {
				d.editor.groupFilter = i > 0
				if i > 0 {
					d.editor.group = d.editor.groups[i-1]
				}
				d.editor.scroll = 0
			}
		case id == hitDashboardPickTab || id == hitDashboardOrderTab:
			d.editor.page = 0
			if id == hitDashboardOrderTab {
				d.editor.page = 1
			}
			d.editor.scroll = 0
		case id.Scope() == hitDashboardMissingList:
			if i := item(id); i < len(d.editor.selected) {
				if host, ok := s.dashboardHost(d.editor.selected[i]); !ok || !dashboardHostEligible(host) {
					d.editor.selected = slices.Delete(d.editor.selected, i, i+1)
					d.editor.orderMode = hostOrderManual
				}
			}
		case id == hitDashboardDialogSave:
			s.submitDashboard()
		case id == hitDashboardDialogCancel:
			s.closeModal()
			s.showNextPrompt()
		case id.Scope() == hitDashboardHostList:
			h, ok := s.dashboardHostByItem(item(id))
			if ok && dashboardHostEligible(h) {
				d.editor.orderMode = hostOrderManual
				if slices.Contains(d.editor.selected, h.CatalogID) {
					d.editor.selected = slices.DeleteFunc(d.editor.selected, func(v string) bool { return v == h.CatalogID })
				} else {
					d.editor.selected = append(d.editor.selected, h.CatalogID)
				}
			}
		}
		return true
	}
	if id == hitDashboard && s.modal == modalNone {
		s.setActiveSection(sectionDashboard)
		s.save()
		return true
	}
	if s.activeSection != sectionDashboard || s.modal != modalNone {
		return false
	}
	p := s.dashboardPanel()
	switch {
	case id.Scope() == hitDashboardGPULayoutList && p != nil:
		if h, ok := s.dashboardHostByItem(item(id)); ok {
			r := s.dashboardRow(p, h.CatalogID, int(d.body.Width))
			r.gpuAll = !r.gpuAll
		}
	case id.Scope() == hitDashboardGPUSelect && p != nil:
		if h, ok := s.dashboardHostByItem(item(id) / remotestats.MaxGPUs); ok {
			r := s.dashboardRow(p, h.CatalogID, int(d.body.Width))
			index := item(id) % remotestats.MaxGPUs
			if index < len(r.snapshot.GPUs) {
				r.gpuKey = monitoring.GPUKey(r.snapshot.GPUs[index].Device)
				r.gpuPrepared = ""
				r.prepareGPU()
			}
		}
	case id.Scope() == hitDashboardGPUView && p != nil:
		if h, ok := s.dashboardHostByItem(item(id) / 2); ok {
			r := s.dashboardRow(p, h.CatalogID, int(d.body.Width))
			if len(r.snapshot.GPUs) > 0 {
				if item(id)%2 == 1 {
					r.simplePage = 3
				} else {
					r.page = 3
				}
			}
		}
	case id.Scope() == hitDashboardSudoList && p != nil:
		if h, ok := s.dashboardHostByItem(item(id)); ok {
			if source := d.sources[h.CatalogID]; source != nil && source.session.phase == sshconn.PhaseConnected {
				s.toggleSudoCommands(&source.session, false)
			}
		}
	case id.Scope() == hitDashboardSimpleViewList && p != nil:
		n := item(id)
		if h, ok := s.dashboardHostByItem(n / 3); ok {
			row := s.dashboardRow(p, h.CatalogID, int(d.body.Width))
			row.simplePage = n % 3
		}
	case id.Scope() == hitDashboardSimpleMounts && p != nil && p.Simple:
		if h, ok := s.dashboardHostByItem(item(id)); ok {
			row := s.dashboardRow(p, h.CatalogID, int(d.body.Width))
			if row.visible[3] {
				row.simplePage = 1
				d.pendingDiskFocus = row
			}
		}

	case id.Scope() == hitDashboardViewList && p != nil:
		n := item(id)
		if h, ok := s.dashboardHostByItem(n / 3); ok {
			row := s.dashboardRow(p, h.CatalogID, int(d.body.Width))
			row.page = n % 3
		}

	case id == hitDashboardNew:
		s.openDashboardEditor(false)
	case id == hitDashboardSort:
		s.openDashboardOrder()
	case id == hitDashboardEdit:
		s.openDashboardEditor(true)
	case id == hitDashboardDelete:
		s.deleteDashboard()
	case id.Scope() == hitDashboardPanelList:
		if i := item(id); i < len(d.panels) {
			d.active = d.panels[i].ID
			d.search = text.Editor{}
			d.scroll = 0
			s.save()
		}
	case id == hitDashboardToggle && p != nil:
		if d.running == nil {
			d.running = make(map[string]bool)
		}
		d.running[p.ID] = !d.running[p.ID]
		s.reconcileDashboard()
	case (id == hitDashboardSimple || id == hitDashboardDetailed) && p != nil:
		p.Simple = id == hitDashboardSimple
		d.scroll = 0
		s.save()
	case id.Scope() == hitDashboardIntervalList && p != nil:
		if i := item(id); i < len(dashboardIntervals) {
			p.Interval = dashboardIntervals[i]
			d.refresh.refreshReset = true
			s.reconcileDashboard()
			s.save()
		}
	case id.Scope() == hitDashboardRetentionList && p != nil:
		if i := item(id); i < len(dashboardRetentions) {
			p.Retention = dashboardRetentions[i]
			s.reconcileDashboard()
			s.save()
		}
	case id.Scope() == hitDashboardTerminalList:
		if h, ok := s.dashboardHostByItem(item(id)); ok && dashboardCanOpenTerminal(h) {
			if h.ID == localHostID {
				s.openLocalTerminal()
			} else {
				s.openHostSession(h)
			}
		}
	case id.Scope() == hitDashboardRetryList:
		if h, ok := s.dashboardHostByItem(item(id)); ok {
			if source := d.sources[h.CatalogID]; source != nil {
				if source.cancel != nil {
					source.cancel()
					source.cancel = nil
				}
				source.collecting = 0
				source.errors = nil
				source.retry = 0
				s.connectDashboardSource(source)
				s.pumpDashboard()
			}
		}
	default:
		return false
	}
	return true
}

func (s *State) dashboardStatus(status monitoring.Status, running bool, hasSample bool) string {
	m := s.messages.Dashboard
	if !running {
		if hasSample {
			return m.Stopped
		}
		return m.Waiting
	}
	switch status {
	case monitoring.Live:
		return m.Live
	case monitoring.Failed:
		return m.Failed
	case monitoring.Unsupported:
		return m.Unsupported
	case monitoring.Missing:
		return m.Missing
	default:
		return m.Connecting
	}
}
func (s *State) dashboardRetention(minutes int) string {
	m := s.messages.Dashboard
	if minutes < 60 {
		return fmt.Sprintf(m.Minutes, minutes)
	}
	return fmt.Sprintf(m.Hours, minutes/60)
}

func (s *State) pruneDashboardRows(panel string, hosts []string) {
	prefix := panel + "/"
	for key := range s.dashboard.rows {
		if strings.HasPrefix(key, prefix) && !slices.Contains(hosts, strings.TrimPrefix(key, prefix)) {
			delete(s.dashboard.rows, key)
		}
	}
}
