package workbench

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"motty/internal/i18n"
	"motty/internal/netscan"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// netScanHits is the identity-tree feature for the built-in network and port
// scanner page.
var netScanHits = tree.Feature("netscan")

var (
	hitNetScanTarget       = tree.ID(netScanHits, "target")
	hitNetScanPortHost     = tree.ID(netScanHits, "port-host")
	hitNetScanPortRange    = tree.ID(netScanHits, "port-range")
	hitNetScanAction       = tree.ID(netScanHits, "action")
	hitNetScanClear        = tree.ID(netScanHits, "clear")
	hitNetScanPresetCommon = tree.ID(netScanHits, "preset-common")
	hitNetScanPresetRemote = tree.ID(netScanHits, "preset-remote")
	hitNetScanPresetTop    = tree.ID(netScanHits, "preset-top")

	hitNetScanHostSSH   = tree.Sub(netScanHits, tree.Name("host-ssh"))
	hitNetScanHostRDP   = tree.Sub(netScanHits, tree.Name("host-rdp"))
	hitNetScanHostVNC   = tree.Sub(netScanHits, tree.Name("host-vnc"))
	hitNetScanHostPorts = tree.Sub(netScanHits, tree.Name("host-ports"))
	hitNetScanHostAdd   = tree.Sub(netScanHits, tree.Name("host-add"))

	hitNetScanPortConnect = tree.Sub(netScanHits, tree.Name("port-connect"))
	hitNetScanPortAdd     = tree.Sub(netScanHits, tree.Name("port-add"))
)

const (
	netScanModeNetwork = 0
	netScanModePorts   = 1

	netScanSidePad        = float32(18)
	netScanNetworkColumns = 6
	netScanPortColumns    = 5

	netScanProgressNotifyInterval = 50 * time.Millisecond
)

var netScanModeIndices = [...]int{netScanModeNetwork, netScanModePorts}

type netScanHostRow struct {
	id        int
	result    netscan.HostResult
	ipText    string
	hostText  string
	macText   string
	portsText string
	rttText   string
	rowLabel  string
	sshPort   uint16
	rdpPort   uint16
	vncPort   uint16
	addProto  netscan.Protocol
	addPort   uint16
	scanLabel string
	addLabel  string
	sshLabel  string
	rdpLabel  string
	vncLabel  string
}

type netScanPortRow struct {
	id           int
	result       netscan.PortResult
	portText     string
	serviceText  string
	bannerText   string
	rttText      string
	rowLabel     string
	connectable  bool
	connectLabel string
	addLabel     string
}

type netScanInbox struct {
	mu           sync.Mutex
	generation   uint64
	hosts        []netscan.HostResult
	ports        []netscan.PortResult
	done, total  int
	hasProgress  bool
	resolvedIP   string
	finished     bool
	stopped      bool
	err          error
	lastProgress time.Time
}

type netScanView struct {
	mode int

	// Network scanner input & state.
	target            text.Editor
	targetField       ui.Field
	targetBound       bool
	targetInitialized bool
	hosts             []netScanHostRow
	hostList          ui.ListState
	hostRowDecl       func(ui.ListRow)
	hostColumns       [netScanNetworkColumns]components.TableColumn
	hostHeadings      [netScanNetworkColumns]string
	networkScanned    bool

	// Port scanner input & state.
	portHost       text.Editor
	portHostField  ui.Field
	portHostBound  bool
	portRange      text.Editor
	portRangeField ui.Field
	portRangeBound bool
	portResolvedIP string
	portTarget     string
	ports          []netScanPortRow
	portList       ui.ListState
	portRowDecl    func(ui.ListRow)
	portColumns    [netScanPortColumns]components.TableColumn
	portHeadings   [netScanPortColumns]string
	portsScanned   bool

	// Active scan lifecycle (at most one active scan per window).
	nextResultID int
	running      bool
	runMode      int
	generation   uint64
	cancel       context.CancelFunc
	done         int
	total        int
	statusText   string
	errorText    string
	countText    string
	resolvedTx   string
	statusLang   i18n.Language
	inbox        netScanInbox

	// Optional hooks used by tests to override dialing/ARP/DNS locally.
	networkOpts *netscan.NetworkScanOptions
	portOpts    *netscan.PortScanOptions
}

func (state *State) initNetScan() {
	view := &state.netScan
	view.hostRowDecl = state.declareNetScanHostRow
	view.hostList.Key = func(row int) int {
		if row >= 0 && row < len(view.hosts) {
			return view.hosts[row].id
		}
		return 0
	}
	view.hostList.Label = func(row int) string {
		if row >= 0 && row < len(view.hosts) {
			return view.hosts[row].rowLabel
		}
		return ""
	}
	view.portRowDecl = state.declareNetScanPortRow
	view.portList.Key = func(row int) int {
		if row >= 0 && row < len(view.ports) {
			return view.ports[row].id
		}
		return 0
	}
	view.portList.Label = func(row int) string {
		if row >= 0 && row < len(view.ports) {
			return view.ports[row].rowLabel
		}
		return ""
	}
	if view.portRange.RuneCount() == 0 {
		view.portRange.Insert(netscan.PresetCommonPorts)
	}
	state.refreshNetScanTexts()
}

func (state *State) allocateNetScanID() int {
	state.netScan.nextResultID++
	return state.netScan.nextResultID
}

func (state *State) openNetScan() {
	state.clearBroadcast()
	state.setActiveSection(sectionNetScan)
	view := &state.netScan
	if !view.targetInitialized {
		view.targetInitialized = true
		if view.target.RuneCount() == 0 && !browserPlatform() {
			view.target.Insert(netscan.DefaultSubnet())
		}
	}
	state.refreshNetScanTexts()
	state.save()
}

func (state *State) closeNetScan() {
	state.cancelNetScan(false)
}

func (state *State) setNetScanMode(mode int) {
	if mode != netScanModeNetwork && mode != netScanModePorts {
		return
	}
	view := &state.netScan
	if view.mode == mode {
		return
	}
	view.mode = mode
	view.errorText = ""
	state.refreshNetScanTexts()
}

func (state *State) startNetScan() {
	if browserPlatform() {
		return
	}
	view := &state.netScan
	m := state.messages.NetScan
	if view.running {
		state.stopNetScan()
		return
	}
	if view.mode == netScanModePorts {
		state.startPortScan()
		return
	}

	rawTarget := strings.TrimSpace(view.target.String())
	targets, err := netscan.ParseTargets(rawTarget)
	if err != nil {
		view.errorText = netScanErrorMessage(m, err)
		view.statusText = view.errorText
		return
	}

	state.cancelNetScan(false)
	view.generation++
	gen := view.generation
	ctx, cancel := context.WithCancel(context.Background())

	view.cancel = cancel
	view.running = true
	view.runMode = netScanModeNetwork
	view.networkScanned = true
	view.hosts = view.hosts[:0]
	view.hostList.Select(-1)
	view.hostList.ScrollTo(0, ui.ListStart)
	view.done = 0
	view.total = len(targets)
	view.errorText = ""
	state.resetNetScanInbox(gen)
	state.refreshNetScanTexts()

	opts := netscan.NetworkScanOptions{
		ResolveHostnames: true,
		LookupMAC:        true,
	}
	if view.networkOpts != nil {
		opts = *view.networkOpts
	}
	invalidate := state.options.Invalidate
	go func() {
		_, scanErr := netscan.ScanNetwork(
			ctx,
			targets,
			opts,
			func(done, total int) {
				state.pushNetScanProgress(gen, done, total, invalidate)
			},
			func(host netscan.HostResult) {
				state.pushNetScanHost(gen, host, invalidate)
			},
		)
		state.pushNetScanDone(gen, "", scanErr, invalidate)
	}()
}

func (state *State) startPortScan() {
	view := &state.netScan
	m := state.messages.NetScan
	rawHost := strings.TrimSpace(view.portHost.String())
	if rawHost == "" {
		view.errorText = m.ErrEmptyTarget
		view.statusText = view.errorText
		return
	}
	rawPorts := strings.TrimSpace(view.portRange.String())
	ports, err := netscan.ParsePorts(rawPorts)
	if err != nil {
		view.errorText = netScanErrorMessage(m, err)
		view.statusText = view.errorText
		return
	}

	state.cancelNetScan(false)
	view.generation++
	gen := view.generation
	ctx, cancel := context.WithCancel(context.Background())

	view.cancel = cancel
	view.running = true
	view.runMode = netScanModePorts
	view.portsScanned = true
	view.portTarget = rawHost
	view.portResolvedIP = ""
	view.ports = view.ports[:0]
	view.portList.Select(-1)
	view.portList.ScrollTo(0, ui.ListStart)
	view.done = 0
	view.total = len(ports)
	view.errorText = ""
	state.resetNetScanInbox(gen)
	state.refreshNetScanTexts()

	opts := netscan.PortScanOptions{}
	if view.portOpts != nil {
		opts = *view.portOpts
	}
	invalidate := state.options.Invalidate
	go func() {
		resolved, _, scanErr := netscan.ScanPorts(
			ctx,
			rawHost,
			ports,
			opts,
			func(done, total int) {
				state.pushNetScanProgress(gen, done, total, invalidate)
			},
			func(port netscan.PortResult) {
				state.pushNetScanPort(gen, port, invalidate)
			},
		)
		state.pushNetScanDone(gen, resolved, scanErr, invalidate)
	}()
}

func (state *State) stopNetScan() {
	state.cancelNetScan(true)
}

func (state *State) cancelNetScan(reportStopped bool) {
	view := &state.netScan
	if view.cancel != nil {
		view.cancel()
		view.cancel = nil
	}
	wasRunning := view.running
	view.running = false
	view.generation++
	state.resetNetScanInbox(view.generation)
	if reportStopped && wasRunning {
		view.errorText = ""
		view.statusText = state.messages.NetScan.ScanStopped
	}
	state.refreshNetScanTexts()
}

func (state *State) clearNetScan() {
	view := &state.netScan
	if view.running {
		state.cancelNetScan(false)
	}
	view.errorText = ""
	view.statusText = ""
	if view.mode == netScanModePorts {
		view.ports = view.ports[:0]
		view.portsScanned = false
		view.portResolvedIP = ""
		view.portTarget = ""
		view.portList.Select(-1)
		view.portList.ScrollTo(0, ui.ListStart)
	} else {
		view.hosts = view.hosts[:0]
		view.networkScanned = false
		view.hostList.Select(-1)
		view.hostList.ScrollTo(0, ui.ListStart)
	}
	state.refreshNetScanTexts()
}

func (state *State) resetNetScanInbox(gen uint64) {
	inbox := &state.netScan.inbox
	inbox.mu.Lock()
	inbox.generation = gen
	inbox.hosts = inbox.hosts[:0]
	inbox.ports = inbox.ports[:0]
	inbox.done, inbox.total = 0, 0
	inbox.hasProgress = false
	inbox.resolvedIP = ""
	inbox.finished = false
	inbox.stopped = false
	inbox.err = nil
	inbox.lastProgress = time.Time{}
	inbox.mu.Unlock()
}

func (state *State) pushNetScanProgress(gen uint64, done, total int, invalidate func()) {
	inbox := &state.netScan.inbox
	inbox.mu.Lock()
	if inbox.generation != gen {
		inbox.mu.Unlock()
		return
	}
	inbox.done, inbox.total = done, total
	inbox.hasProgress = true
	now := time.Now()
	notify := done == total || now.Sub(inbox.lastProgress) >= netScanProgressNotifyInterval
	if notify {
		inbox.lastProgress = now
	}
	inbox.mu.Unlock()
	if notify && invalidate != nil {
		invalidate()
	}
}

func (state *State) pushNetScanHost(gen uint64, host netscan.HostResult, invalidate func()) {
	inbox := &state.netScan.inbox
	inbox.mu.Lock()
	if inbox.generation != gen {
		inbox.mu.Unlock()
		return
	}
	inbox.hosts = append(inbox.hosts, host)
	inbox.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
}

func (state *State) pushNetScanPort(gen uint64, port netscan.PortResult, invalidate func()) {
	inbox := &state.netScan.inbox
	inbox.mu.Lock()
	if inbox.generation != gen {
		inbox.mu.Unlock()
		return
	}
	inbox.ports = append(inbox.ports, port)
	inbox.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
}

func (state *State) pushNetScanDone(gen uint64, resolvedIP string, err error, invalidate func()) {
	inbox := &state.netScan.inbox
	inbox.mu.Lock()
	if inbox.generation != gen {
		inbox.mu.Unlock()
		return
	}
	if resolvedIP != "" {
		inbox.resolvedIP = resolvedIP
	}
	inbox.finished = true
	inbox.stopped = errors.Is(err, context.Canceled)
	if !inbox.stopped {
		inbox.err = err
	}
	inbox.mu.Unlock()
	if invalidate != nil {
		invalidate()
	}
}

// pumpNetScan drains scan updates on the window thread before Paint.
func (state *State) pumpNetScan() {
	view := &state.netScan
	inbox := &view.inbox
	inbox.mu.Lock()
	if inbox.generation != view.generation {
		inbox.mu.Unlock()
		return
	}
	hasHosts := len(inbox.hosts) > 0
	hasPorts := len(inbox.ports) > 0
	hasProgress := inbox.hasProgress
	finished := inbox.finished
	if !hasHosts && !hasPorts && !hasProgress && !finished {
		inbox.mu.Unlock()
		return
	}
	var hosts []netscan.HostResult
	if hasHosts {
		hosts = append(hosts, inbox.hosts...)
		inbox.hosts = inbox.hosts[:0]
	}
	var ports []netscan.PortResult
	if hasPorts {
		ports = append(ports, inbox.ports...)
		inbox.ports = inbox.ports[:0]
	}
	done, total := inbox.done, inbox.total
	inbox.hasProgress = false
	resolvedIP := inbox.resolvedIP
	stopped := inbox.stopped
	scanErr := inbox.err
	if finished {
		inbox.finished = false
		inbox.stopped = false
		inbox.err = nil
		inbox.resolvedIP = ""
	}
	inbox.mu.Unlock()

	for _, h := range hosts {
		state.upsertNetScanHost(h)
	}
	for _, p := range ports {
		state.upsertNetScanPort(p)
	}
	if hasProgress {
		view.done, view.total = done, total
	}
	if resolvedIP != "" {
		view.portResolvedIP = resolvedIP
	}
	if finished {
		view.running = false
		if view.cancel != nil {
			view.cancel()
			view.cancel = nil
		}
		m := state.messages.NetScan
		switch {
		case scanErr != nil:
			view.errorText = fmt.Sprintf(m.ErrResolveHostFmt, scanErr)
			view.statusText = view.errorText
		case stopped:
			view.errorText = ""
			view.statusText = m.ScanStopped
		default:
			view.errorText = ""
			view.statusText = m.ScanCompleted
		}
	}
	state.refreshNetScanTexts()
}

func (state *State) upsertNetScanHost(res netscan.HostResult) {
	view := &state.netScan
	for i := range view.hosts {
		if view.hosts[i].result.IP == res.IP {
			view.hosts[i] = state.buildNetScanHostRow(view.hosts[i].id, res)
			return
		}
	}
	var selectedID int
	if sel := view.hostList.Selected(); sel >= 0 && sel < len(view.hosts) {
		selectedID = view.hosts[sel].id
	}
	row := state.buildNetScanHostRow(state.allocateNetScanID(), res)
	view.hosts = append(view.hosts, row)
	slices.SortFunc(view.hosts, func(a, b netScanHostRow) int {
		return a.result.IP.Compare(b.result.IP)
	})
	if selectedID > 0 {
		if idx, ok := state.netScanHostIndexByID(selectedID); ok {
			view.hostList.Select(idx)
		}
	}
}

func (state *State) upsertNetScanPort(res netscan.PortResult) {
	view := &state.netScan
	for i := range view.ports {
		if view.ports[i].result.Port == res.Port {
			view.ports[i] = state.buildNetScanPortRow(view.ports[i].id, res)
			return
		}
	}
	var selectedID int
	if sel := view.portList.Selected(); sel >= 0 && sel < len(view.ports) {
		selectedID = view.ports[sel].id
	}
	row := state.buildNetScanPortRow(state.allocateNetScanID(), res)
	view.ports = append(view.ports, row)
	slices.SortFunc(view.ports, func(a, b netScanPortRow) int {
		if a.result.Port < b.result.Port {
			return -1
		}
		if a.result.Port > b.result.Port {
			return 1
		}
		return 0
	})
	if selectedID > 0 {
		if idx, ok := state.netScanPortIndexByID(selectedID); ok {
			view.portList.Select(idx)
		}
	}
}

func (state *State) buildNetScanHostRow(id int, res netscan.HostResult) netScanHostRow {
	m := state.messages.NetScan
	ipText := res.IP.String()
	hostText := res.Hostname
	if hostText == "" {
		hostText = "—"
	}
	macText := res.MAC
	if macText == "" {
		macText = "—"
	}
	rttText := formatNetScanRTT(res.RTT)

	var sshPort, rdpPort, vncPort uint16
	var portsBuilder strings.Builder
	for i, p := range res.OpenPorts {
		if i > 0 {
			portsBuilder.WriteString(", ")
		}
		portsBuilder.WriteString(strconv.Itoa(int(p.Port)))
		if p.Service != "" {
			portsBuilder.WriteString(" (")
			portsBuilder.WriteString(p.Service)
			portsBuilder.WriteByte(')')
		}
		if p.Protocol == netscan.ProtocolSSH && sshPort == 0 {
			sshPort = p.Port
		}
		if p.Protocol == netscan.ProtocolRDP && rdpPort == 0 {
			rdpPort = p.Port
		}
		if p.Protocol == netscan.ProtocolVNC && vncPort == 0 {
			vncPort = p.Port
		}
	}
	portsText := portsBuilder.String()
	if portsText == "" {
		portsText = "—"
	}

	addProto := netscan.ProtocolSSH
	addPort := uint16(22)
	if p, ok := res.PrimaryPort(
		netscan.ProtocolSSH,
		netscan.ProtocolRDP,
		netscan.ProtocolVNC,
		netscan.ProtocolTelnet,
		netscan.ProtocolFTP,
		netscan.ProtocolHTTPS,
		netscan.ProtocolHTTP,
	); ok {
		addProto = p.Protocol
		addPort = p.Port
	}

	rowLabel := ipText
	if res.Hostname != "" {
		rowLabel += " · " + res.Hostname
	}
	if res.MAC != "" {
		rowLabel += " · " + res.MAC
	}
	if portsText != "—" {
		rowLabel += " · " + portsText
	}

	return netScanHostRow{
		id:        id,
		result:    res,
		ipText:    ipText,
		hostText:  hostText,
		macText:   macText,
		portsText: portsText,
		rttText:   rttText,
		rowLabel:  rowLabel,
		sshPort:   sshPort,
		rdpPort:   rdpPort,
		vncPort:   vncPort,
		addProto:  addProto,
		addPort:   addPort,
		scanLabel: fmt.Sprintf(m.ScanPortsOfFmt, ipText),
		addLabel:  fmt.Sprintf(m.AddHostOfFmt, ipText),
		sshLabel:  fmt.Sprintf(m.ConnectProtocolFmt, "SSH", ipText),
		rdpLabel:  fmt.Sprintf(m.ConnectProtocolFmt, "RDP", ipText),
		vncLabel:  fmt.Sprintf(m.ConnectProtocolFmt, "VNC", ipText),
	}
}

func (state *State) buildNetScanPortRow(id int, res netscan.PortResult) netScanPortRow {
	m := state.messages.NetScan
	portText := strconv.Itoa(int(res.Port))
	serviceText := res.Service
	if serviceText == "" {
		serviceText = "—"
	}
	bannerText := res.Banner
	if bannerText == "" {
		bannerText = "—"
	}
	rttText := formatNetScanRTT(res.RTT)
	target := state.netScanPortEndpointIP()
	endpoint := target + ":" + portText
	rowLabel := portText
	if res.Service != "" {
		rowLabel += " · " + res.Service
	}
	if res.Banner != "" {
		rowLabel += " · " + res.Banner
	}
	connectLabel := ""
	if res.Protocol.Connectable() {
		connectLabel = fmt.Sprintf(m.ConnectProtocolFmt, res.Protocol.Name(), endpoint)
	}
	return netScanPortRow{
		id:           id,
		result:       res,
		portText:     portText,
		serviceText:  serviceText,
		bannerText:   bannerText,
		rttText:      rttText,
		rowLabel:     rowLabel,
		connectable:  res.Protocol.Connectable(),
		connectLabel: connectLabel,
		addLabel:     fmt.Sprintf(m.AddHostOfFmt, endpoint),
	}
}

func (state *State) netScanPortEndpointIP() string {
	view := &state.netScan
	if view.portResolvedIP != "" {
		return view.portResolvedIP
	}
	if view.portTarget != "" {
		return view.portTarget
	}
	return strings.TrimSpace(view.portHost.String())
}

func (state *State) refreshNetScanTexts() {
	view := &state.netScan
	m := state.messages.NetScan
	langChanged := view.statusLang != state.language
	view.statusLang = state.language
	if langChanged {
		for i := range view.hosts {
			view.hosts[i] = state.buildNetScanHostRow(view.hosts[i].id, view.hosts[i].result)
		}
		for i := range view.ports {
			view.ports[i] = state.buildNetScanPortRow(view.ports[i].id, view.ports[i].result)
		}
		if !view.running && view.errorText == "" {
			view.statusText = ""
		}
	}
	if view.mode == netScanModePorts {
		view.countText = fmt.Sprintf(m.PortCountFmt, len(view.ports))
	} else {
		view.countText = fmt.Sprintf(m.HostCountFmt, len(view.hosts))
	}
	if view.running && view.runMode == view.mode {
		view.statusText = fmt.Sprintf(m.ScanningProgressFmt, view.done, view.total)
	}
	if view.portResolvedIP != "" && view.portResolvedIP != view.portTarget {
		view.resolvedTx = fmt.Sprintf(m.ResolvedIPFmt, view.portResolvedIP)
	} else {
		view.resolvedTx = ""
	}
}

func (state *State) clickNetScan(id gfx.ID) bool {
	if state.activeSection != sectionNetScan {
		return false
	}
	view := &state.netScan
	switch id {
	case hitNetScanTarget, hitNetScanPortHost, hitNetScanPortRange:
		return true
	case hitNetScanAction:
		if view.running {
			state.stopNetScan()
		} else {
			state.startNetScan()
		}
		return true
	case hitNetScanClear:
		state.clearNetScan()
		return true
	case hitNetScanPresetCommon:
		state.applyNetScanPortPreset(netscan.PresetCommonPorts)
		return true
	case hitNetScanPresetRemote:
		state.applyNetScanPortPreset(netscan.PresetRemotePorts)
		return true
	case hitNetScanPresetTop:
		state.applyNetScanPortPreset(netscan.PresetWellKnownPorts)
		return true
	}

	switch id.Scope() {
	case hitNetScanHostSSH:
		if view.mode == netScanModeNetwork {
			if row, ok := state.netScanHostByID(item(id)); ok && row.sshPort > 0 {
				state.connectNetScan(netscan.ProtocolSSH, row.ipText, row.sshPort, row.result.Hostname)
				return true
			}
		}
	case hitNetScanHostRDP:
		if view.mode == netScanModeNetwork {
			if row, ok := state.netScanHostByID(item(id)); ok && row.rdpPort > 0 {
				state.connectNetScan(netscan.ProtocolRDP, row.ipText, row.rdpPort, row.result.Hostname)
				return true
			}
		}
	case hitNetScanHostVNC:
		if view.mode == netScanModeNetwork {
			if row, ok := state.netScanHostByID(item(id)); ok && row.vncPort > 0 {
				state.connectNetScan(netscan.ProtocolVNC, row.ipText, row.vncPort, row.result.Hostname)
				return true
			}
		}
	case hitNetScanHostPorts:
		if view.mode == netScanModeNetwork {
			if row, ok := state.netScanHostByID(item(id)); ok {
				state.openPortScanForHost(row.ipText)
				return true
			}
		}
	case hitNetScanHostAdd:
		if view.mode == netScanModeNetwork {
			if row, ok := state.netScanHostByID(item(id)); ok {
				state.addNetScanHost(row.addProto, row.ipText, row.addPort, row.result.Hostname)
				return true
			}
		}
	case hitNetScanPortConnect:
		if view.mode == netScanModePorts {
			if row, ok := state.netScanPortByID(item(id)); ok && row.connectable {
				state.connectNetScan(row.result.Protocol, state.netScanPortEndpointIP(), row.result.Port, "")
				return true
			}
		}
	case hitNetScanPortAdd:
		if view.mode == netScanModePorts {
			if row, ok := state.netScanPortByID(item(id)); ok {
				state.addNetScanHost(row.result.Protocol, state.netScanPortEndpointIP(), row.result.Port, "")
				return true
			}
		}
	}
	return false
}

func (state *State) applyNetScanPortPreset(preset string) {
	view := &state.netScan
	view.portRange = text.Editor{}
	view.portRange.Insert(preset)
	view.errorText = ""
}

func (state *State) openPortScanForHost(ip string) {
	view := &state.netScan
	if view.running {
		state.cancelNetScan(false)
	}
	view.mode = netScanModePorts
	view.portHost = text.Editor{}
	view.portHost.Insert(ip)
	if view.portRange.RuneCount() == 0 {
		view.portRange.Insert(netscan.PresetCommonPorts)
	}
	view.ports = view.ports[:0]
	view.portsScanned = false
	view.portResolvedIP = ""
	view.portTarget = ""
	view.errorText = ""
	state.refreshNetScanTexts()
}

func (state *State) netScanHostIndexByID(id int) (int, bool) {
	if id <= 0 {
		return -1, false
	}
	for i := range state.netScan.hosts {
		if state.netScan.hosts[i].id == id {
			return i, true
		}
	}
	return -1, false
}

func (state *State) netScanHostByID(id int) (netScanHostRow, bool) {
	if idx, ok := state.netScanHostIndexByID(id); ok {
		return state.netScan.hosts[idx], true
	}
	return netScanHostRow{}, false
}

func (state *State) netScanPortIndexByID(id int) (int, bool) {
	if id <= 0 {
		return -1, false
	}
	for i := range state.netScan.ports {
		if state.netScan.ports[i].id == id {
			return i, true
		}
	}
	return -1, false
}

func (state *State) netScanPortByID(id int) (netScanPortRow, bool) {
	if idx, ok := state.netScanPortIndexByID(id); ok {
		return state.netScan.ports[idx], true
	}
	return netScanPortRow{}, false
}

func (state *State) connectNetScan(protocol netscan.Protocol, ip string, port uint16, hostname string) {
	if ip == "" {
		return
	}
	hp := netScanHostProtocol(protocol)
	if port == 0 {
		port = Host{Protocol: hp}.defaultPort()
	}
	label := ip
	if hostname != "" {
		label = hostname
	}
	parsed := connection{
		protocol:         hp,
		label:            label,
		explicitProtocol: true,
		quickConnect:     true,
		files:            hp == protocolFTP,
	}
	parsed.host = ip
	parsed.port = port
	parsed.explicitPort = true
	state.connectParsedInNewTab(parsed)
}

func (state *State) addNetScanHost(protocol netscan.Protocol, ip string, port uint16, hostname string) {
	if ip == "" {
		return
	}
	hp := netScanHostProtocol(protocol)
	if port == 0 {
		port = Host{Protocol: hp}.defaultPort()
	}
	parsed := connection{
		protocol:         hp,
		explicitProtocol: true,
	}
	parsed.host = ip
	parsed.port = port
	parsed.explicitPort = true
	if hp == protocolWeb {
		scheme := "http"
		if protocol == netscan.ProtocolHTTPS || port == 443 || port == 8443 {
			scheme = "https"
		}
		parsed.host = fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(ip, strconv.Itoa(int(port))))
	}
	state.openHostDialog()
	state.prefillHostDialogFromConnection(parsed)
	if hostname != "" {
		state.editor.label = text.Editor{}
		state.editor.label.Insert(hostname)
	}
}

func (state *State) netScanKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalNone || state.activeSection != sectionNetScan || event.Repeat {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape && state.netScan.running {
		state.stopNetScan()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Key == gfx.KeyEnter && event.Modifiers == 0 {
		switch event.Target {
		case hitNetScanTarget, hitNetScanPortHost, hitNetScanPortRange:
			if ed := state.EditorFor(event.Target); ed != nil {
				if _, composing := ed.Composition(); composing {
					return gfx.EventResult{}, false
				}
			}
			if !state.netScan.running {
				state.startNetScan()
			}
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	return gfx.EventResult{}, false
}

func netScanHostProtocol(p netscan.Protocol) hostProtocol {
	switch p {
	case netscan.ProtocolRDP:
		return protocolRDP
	case netscan.ProtocolVNC:
		return protocolVNC
	case netscan.ProtocolTelnet:
		return protocolTelnet
	case netscan.ProtocolFTP:
		return protocolFTP
	case netscan.ProtocolHTTP, netscan.ProtocolHTTPS:
		return protocolWeb
	default:
		return protocolSSH
	}
}

func netScanErrorMessage(m i18n.NetScanMessages, err error) string {
	switch {
	case errors.Is(err, netscan.ErrEmptyTarget):
		return m.ErrEmptyTarget
	case errors.Is(err, netscan.ErrTooManyHosts):
		return m.ErrTooManyHosts
	case errors.Is(err, netscan.ErrInvalidTarget):
		return m.ErrInvalidTarget
	case errors.Is(err, netscan.ErrEmptyPorts):
		return m.ErrEmptyPorts
	case errors.Is(err, netscan.ErrInvalidPort):
		return m.ErrInvalidPorts
	default:
		return fmt.Sprintf(m.ErrScanFailedFmt, err)
	}
}

func formatNetScanRTT(d time.Duration) string {
	if d <= 0 {
		return "—"
	}
	ms := d.Milliseconds()
	if ms < 1 {
		return "<1 ms"
	}
	return fmt.Sprintf("%d ms", ms)
}
