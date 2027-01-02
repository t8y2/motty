package workbench

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/remotestats"
	"motty/internal/workbench/icons"
	layoutcore "motty/internal/workspace"
)

var connectionStatsHits = tree.Feature("connection-stats")
var (
	hitConnectionStatsAddress = tree.Sub(connectionStatsHits, tree.Name("address"))
	hitConnectionStatsCopy    = tree.Sub(connectionStatsHits, tree.Name("copy"))
	hitConnectionStatsMetric  = tree.Sub(connectionStatsHits, tree.Name("metric")) // + session id * barMetricCount + metric
)

const barMetricCount = 6

// connectionCopyText is what the connection bar puts on the clipboard: the
// account and address, with the port only when it is not SSH's default. A shell
// on this computer names its local account; a WSL or device endpoint keeps its
// own address without inventing a TCP port.
func connectionCopyText(host Host, localUser string) string {
	if host.ID == localHostID || host.Protocol == protocolLocal {
		user := localAccountName(localUser)
		if user == "" {
			return "localhost"
		}
		return user + "@localhost"
	}
	address := strings.TrimSpace(host.Address)
	if address == "" {
		return ""
	}
	if host.isWSL() {
		return host.wslTarget(address)
	}
	switch host.Protocol {
	case protocolSerial, protocolADB, protocolWeb:
		return address
	}
	user := strings.TrimSpace(host.User)
	port := int(host.Port)
	if port == 0 {
		port = int(host.defaultPort())
	}
	hostText := address
	includePort := port > 0 && !(host.Protocol == protocolSSH && port == int(defaultPort))
	if includePort {
		hostText = net.JoinHostPort(address, strconv.Itoa(port))
	} else if strings.Contains(address, ":") {
		hostText = "[" + address + "]"
	}
	if user == "" {
		return hostText
	}
	return user + "@" + hostText
}

// localAccountName is the account a local shell copies: the platform's login
// without the Windows domain prefix, so DOMAIN\Administrator becomes
// Administrator.
func localAccountName(value string) string {
	value = strings.TrimSpace(value)
	if index := strings.LastIndexAny(value, `\/`); index >= 0 {
		value = value[index+1:]
	}
	return value
}

// connectionStatsLabels are the words the compact reading uses. They come from
// the active language so the accessibility hint agrees with the interface
// instead of carrying English words in every locale.
type connectionStatsLabels struct{ cpu, ram, disk string }

// connectionStatsLabels returns the active language's words for the reading.
func (state *State) connectionStatsLabels() connectionStatsLabels {
	return connectionStatsLabels{
		cpu:  state.messages.ConnectionStatsCPU,
		ram:  state.messages.ConnectionStatsRAM,
		disk: state.messages.ConnectionStatsDisk,
	}
}

// connectionStatsLine is the compact reading the accessibility hint and tests
// use: CPU with its core count, memory, the primary disk, network rates and the
// existing latency. The bar itself shows each figure beside its icon.
func connectionStatsLine(labels connectionStatsLabels, sample remotestats.Sample, details remotestats.Details, haveDetails bool, latency string) string {
	var parts []string
	if sample.CPUUnavailable {
		parts = append(parts, labels.cpu+" —")
	} else {
		cores := len(sample.Cores)
		if haveDetails && details.CPUCount > 0 {
			cores = details.CPUCount
		}
		if cores > 0 {
			parts = append(parts, fmt.Sprintf("%s %.0f%% (%dC)", labels.cpu, sample.CPUPercent, cores))
		} else {
			parts = append(parts, fmt.Sprintf("%s %.0f%%", labels.cpu, sample.CPUPercent))
		}
	}
	if sample.MemoryTotalBytes == 0 {
		parts = append(parts, labels.ram+" —")
	} else {
		parts = append(parts, labels.ram+" "+formatMemory(sample.MemoryUsedBytes, sample.MemoryTotalBytes))
	}
	if disk, ok := primaryDisk(details); haveDetails && ok && disk.Total > 0 {
		percent := disk.Percent
		if percent == 0 && disk.Used > 0 {
			percent = float64(disk.Used) * 100 / float64(disk.Total)
		}
		parts = append(parts, fmt.Sprintf("%s %s (%.0f%%)", labels.disk, formatMemory(disk.Used, disk.Total), percent))
	} else {
		parts = append(parts, labels.disk+" —")
	}
	if sample.NetworkUnavailable {
		parts = append(parts, "↓— ↑—")
	} else {
		parts = append(parts, "↓"+formatRate(sample.ReceiveBytesPerSecond)+" ↑"+formatRate(sample.SendBytesPerSecond))
	}
	if latency != "" {
		parts = append(parts, latency)
	}
	return strings.Join(parts, "  ")
}

// primaryDisk is the disk the side monitor calls the primary one: the named
// disk when it is present, otherwise the first physical disk.
func primaryDisk(details remotestats.Details) (remotestats.Disk, bool) {
	for _, disk := range details.Disks {
		if !disk.Virtual && details.PrimaryDisk != "" && strings.EqualFold(disk.Path, details.PrimaryDisk) {
			return disk, true
		}
	}
	for _, disk := range details.Disks {
		if !disk.Virtual {
			return disk, true
		}
	}
	return remotestats.Disk{}, false
}

// connectionStatsBarShown reports whether this session has a rendered surface
// that needs the monitor. Split panes keep their own title/status bar and do
// not show the connection bar, so they must not keep a sampler alive for it.
func (state *State) connectionStatsBarShown(session *Session) bool {
	return state.connectionStats && session != nil && !state.paneInSplit(session.ID) && state.monitorOffered(session)
}

// setConnectionStats turns the global terminal reading on or off and applies it
// to every session already open.
func (state *State) setConnectionStats(on bool) {
	if state.connectionStats == on {
		return
	}
	state.connectionStats = on
	state.applyConnectionStats()
	state.save()
}

// applyConnectionStats starts the monitor for every visible single-terminal
// bar and releases workers that neither the bar nor a running side panel wants.
func (state *State) applyConnectionStats() {
	for index := range state.sessions {
		session := &state.sessions[index]
		if state.connectionStatsBarShown(session) {
			state.ensureMonitor(session)
			continue
		}
		state.stopRemoteStatsIfUnused(session)
	}
}

// statsSurfaceShown reports whether the side monitor still owns a view for this
// session's workspace.
func (state *State) statsSurfaceShown(session *Session) bool {
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == sidePanelMonitor && !w.closed {
		return w.sessionID == session.ID
	}
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	return ok && state.monitorShown(workspace)
}

// statsKeptByMonitor reports whether the side panel wants live samples. A paused
// panel keeps its view but no worker.
func (state *State) statsKeptByMonitor(session *Session) bool {
	if !state.statsSurfaceShown(session) {
		return false
	}
	return session.stats == nil || !session.stats.panel.paused
}

// statsWanted reports whether any surface still needs live sampling.
func (state *State) statsWanted(session *Session) bool {
	return state.connectionStatsBarShown(session) || state.statsKeptByMonitor(session)
}

// closeRemoteStatsWorkers stops sampling while optionally leaving the monitor
// view and its paused state in place.
func (state *State) closeRemoteStatsWorkers(session *Session) {
	if session == nil || session.stats == nil {
		return
	}
	state.cancelRemoteStatsRetry(session.stats)
	if session.stats.worker != nil {
		session.stats.worker.Close()
		session.stats.worker = nil
	}
	if session.stats.panel.worker != nil {
		session.stats.panel.worker.Close()
		session.stats.panel.worker = nil
	}
}

// stopRemoteStatsIfUnused releases sampling when neither surface wants it. An
// open paused monitor keeps its view so unpausing resumes in place.
func (state *State) stopRemoteStatsIfUnused(session *Session) {
	if session == nil || session.stats == nil || state.statsWanted(session) {
		return
	}
	if state.statsSurfaceShown(session) {
		state.closeRemoteStatsWorkers(session)
		return
	}
	state.stopRemoteStats(session)
}

// connectionStatsAddress is the text the bar copies: the login that reaches
// this session, not the host's saved account alone.
func (state *State) connectionStatsAddress(session *Session) string {
	if session == nil {
		return ""
	}
	host := session.host
	if host.isWSL() && strings.TrimSpace(host.Address) == "" {
		address := strings.TrimSpace(session.Address)
		if host.User != "" {
			address = strings.TrimPrefix(address, host.User+"@")
		} else if index := strings.IndexByte(address, '@'); index >= 0 {
			address = address[index+1:]
		}
		host.Address = address
	}
	if !session.isLocal() {
		host.User = state.login(host)
	}
	return connectionCopyText(host, systemLogin())
}

// connectionBarAddress caches the copyable address while the resource bar is on.
func (state *State) connectionBarAddress(session *Session) string {
	if session == nil {
		return ""
	}
	if session.barAddress == "" {
		session.barAddress = state.connectionStatsAddress(session)
	}
	return session.barAddress
}

// connectionStatsText is the full reading, used for tests and tooltips.
func (state *State) connectionStatsText(session *Session) string {
	if session == nil || session.stats == nil || session.stats.state != remoteStatsReady {
		return "…"
	}
	latency := ""
	if ms, ok := state.latencySampleAvailable(session); ok {
		latency = fmt.Sprintf("%dms", ms)
	}
	return connectionStatsLine(state.connectionStatsLabels(), session.stats.panel.sample, session.stats.panel.data, session.stats.panel.haveDetails, latency)
}

// copyConnectionStatsAddress copies the bar's address and leaves the success
// tint the bar's address shows.
func (state *State) copyConnectionStatsAddress(session *Session) {
	text := state.connectionBarAddress(session)
	if text == "" || state.options.SetClipboardText == nil {
		return
	}
	if err := state.options.SetClipboardText(text); err != nil {
		state.status = err.Error()
		return
	}
	session.barCopiedAddress = text
	session.barCopiedUntil = state.now() + 2*time.Second
}

// connectionBarMetric is one icon and its figure in the bar.
type connectionBarMetric struct {
	icon  gfx.Icon
	value string
	level float64 // 0..100 for the water layer; -1 for no water
	color gfx.Color
	water bool
}

// connectionBandColor is the water colour for a percentage: success through
// 25%, warning through 50%, a warning/danger mix through 75%, and danger above.
func (state *State) connectionBandColor(percent float64) gfx.Color {
	pal := state.pal
	switch {
	case percent <= 25:
		return pal.success
	case percent <= 50:
		return pal.warning
	case percent <= 75:
		return pal.warning.Mix(pal.danger, 0.5)
	default:
		return pal.danger
	}
}

// connectionPingColor follows the latency bands: success through 50ms, warning
// through 100ms, a warning/danger mix through 200ms, danger above.
func (state *State) connectionPingColor(ms int64) gfx.Color {
	pal := state.pal
	switch {
	case ms <= 50:
		return pal.success
	case ms <= 100:
		return pal.warning
	case ms <= 200:
		return pal.warning.Mix(pal.danger, 0.5)
	default:
		return pal.danger
	}
}

// connectionBarMetrics formats the six figures. Unsupported or not-yet-sampled
// sessions keep the icons with a dash value and no water.
func (state *State) connectionBarMetrics(session *Session) [barMetricCount]connectionBarMetric {
	var metrics [barMetricCount]connectionBarMetric
	metrics[0].icon, metrics[0].value, metrics[0].level = icons.Cpu, "--", -1
	metrics[1].icon, metrics[1].value, metrics[1].level = icons.MemoryStick, "--", -1
	metrics[2].icon, metrics[2].value, metrics[2].level = icons.HardDrive, "--", -1
	metrics[3].icon, metrics[3].value, metrics[3].level = icons.ArrowUp, "--", -1
	metrics[4].icon, metrics[4].value, metrics[4].level = icons.ArrowDown, "--", -1
	metrics[5].icon, metrics[5].value, metrics[5].level = icons.Activity, "--", -1
	metrics[0].water, metrics[1].water, metrics[2].water, metrics[5].water = true, true, true, true
	if session == nil || session.stats == nil || session.stats.state != remoteStatsReady {
		return metrics
	}
	view := session.stats
	sample, details := view.panel.sample, view.panel.data
	if !sample.CPUUnavailable {
		cores := len(sample.Cores)
		if view.panel.haveDetails && details.CPUCount > 0 {
			cores = details.CPUCount
		}
		if cores > 0 {
			metrics[0].value = fmt.Sprintf("%.0f%% (%dC)", sample.CPUPercent, cores)
		} else {
			metrics[0].value = fmt.Sprintf("%.0f%%", sample.CPUPercent)
		}
		metrics[0].level = sample.CPUPercent
		metrics[0].color = state.connectionBandColor(sample.CPUPercent)
	} else {
		metrics[0].water = false
	}
	if sample.MemoryTotalBytes > 0 {
		metrics[1].value = formatMemory(sample.MemoryUsedBytes, sample.MemoryTotalBytes)
		metrics[1].level = float64(sample.MemoryUsedBytes) * 100 / float64(sample.MemoryTotalBytes)
		metrics[1].color = state.connectionBandColor(metrics[1].level)
	} else {
		metrics[1].water = false
	}
	if disk, ok := primaryDisk(details); view.panel.haveDetails && ok && disk.Total > 0 {
		percent := disk.Percent
		if percent == 0 && disk.Used > 0 {
			percent = float64(disk.Used) * 100 / float64(disk.Total)
		}
		metrics[2].value = fmt.Sprintf("%s (%.0f%%)", formatMemory(disk.Used, disk.Total), percent)
		metrics[2].level = percent
		metrics[2].color = state.connectionBandColor(percent)
	} else {
		metrics[2].water = false
	}
	if sample.NetworkUnavailable {
		metrics[3].value, metrics[4].value = "--", "--"
	} else {
		metrics[3].value = formatRate(sample.SendBytesPerSecond)
		metrics[4].value = formatRate(sample.ReceiveBytesPerSecond)
	}
	if ms, ok := state.latencySampleAvailable(session); ok {
		metrics[5].value = fmt.Sprintf("%dms", ms)
		metrics[5].level = min(float64(ms)*100/200, 100)
		metrics[5].color = state.connectionPingColor(ms)
	} else {
		metrics[5].water = false
	}
	return metrics
}

// connectionBarAddressBudget leaves the three actions whole. It reserves all
// six icon cells only while that still leaves a useful address; in a narrower
// bar the address keeps its minimum and fewer trailing metrics are drawn.
func connectionBarAddressBudget(width float32, addressWidth float32) float32 {
	const (
		sidePadding = float32(10)
		actionWidth = float32(22)
		addressGap  = float32(6)
		minAddress  = float32(24)
	)
	content := max(width-2*sidePadding-actionWidth-addressGap, 0)
	metricIcons := float32(barMetricCount * (14 + 10))
	budget := min(max(content-metricIcons, minAddress), content)
	return min(addressWidth, max(budget, 0))
}

// declareConnectionBar lays out the opt-in resource bar: the copyable address,
// its copy action and the six figures. A split pane keeps its own bar with the
// session name, so this runs only for a terminal that fills its workspace.
func (state *State) declareConnectionBar(session *Session, width float32) {
	if !state.connectionStats || session == nil || session.term == nil || width <= 0 {
		return
	}
	canvas := ui.Canvas()
	pal := state.pal
	address := state.connectionBarAddress(session)

	copied, feedback := false, time.Duration(0)
	if address != "" && session.barCopiedAddress == address {
		if feedback = session.barCopiedUntil - state.now(); feedback > 0 {
			copied = true
			canvas.RequestFrameIn(feedback)
		}
	}
	addressWidth := canvas.TextWidthWeight(address, metrics.FontSizeS, gfx.WeightMedium) + 2
	addressMax := connectionBarAddressBudget(width, addressWidth)
	right := width - 10

	ui.Row().FillHeight().PadSides(0, 10, 0, 10).Items(ui.Center).Children(func() {
		left := float32(10)
		if address != "" && addressMax >= 24 && left+addressMax <= right {
			color := pal.text
			if copied {
				color = pal.success
			}
			ui.Text(address).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).LineHeight(20).
				Width(addressMax).Ellipsis().Shrink(1).MarginSides(0, 6, 0, 0).
				HitWith(hitConnectionStatsAddress.At(int(session.ID)), address,
					gfx.HitOptions{Role: gfx.RoleButton, Value: address, Hint: state.messages.CopyConnectionAddress})
			left += addressMax + 6
		}
		action := func(id gfx.ID, icon uint8, hint string, disabled bool) {
			if left+18 > right {
				return
			}
			state.declareIconButtonWithOptions(id, icon, hint, disabled, iconButtonQuiet, 14, gfx.HitOptions{}).
				Size(18, 18).MarginSides(0, 4, 0, 0)
			left += 22
		}
		action(hitConnectionStatsCopy.At(int(session.ID)), iconCopy, state.messages.CopyConnectionAddress, address == "")
		figures := state.connectionBarMetrics(session)
		// Try the values first; if they do not fit, keep the icons and drop the
		// values. The water layer stays either way.
		fullWidth := float32(0)
		for _, metric := range figures {
			fullWidth += 14 + 4 + canvas.TextWidthWeight(metric.value, metrics.FontSizeS, gfx.WeightMedium) + 10
		}
		showValues := left+fullWidth <= right
		for index, metric := range figures {
			cell := float32(14)
			if showValues {
				cell += 4 + canvas.TextWidthWeight(metric.value, metrics.FontSizeS, gfx.WeightMedium)
			}
			if left+cell > right {
				break
			}
			state.declareConnectionMetric(session, index, metric, showValues)
			left += cell + 10
		}
	})
}

// declareConnectionMetric is one figure of the bar: the icon with its water
// level and, when the row has room, the value beside it. The hit is a status
// reading, so assistive tools can announce the figure without taking a tab stop.
func (state *State) declareConnectionMetric(session *Session, index int, metric connectionBarMetric, showValues bool) {
	pal := state.pal
	id := hitConnectionStatsMetric.At(int(session.ID)*barMetricCount + index)
	ui.Row().Items(ui.Center).Shrink(0).MarginSides(0, 10, 0, 0).
		HitWith(id, metric.value, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: metric.value}).Children(func() {
		ui.Stack().Size(14, 14).Shrink(0).Children(func() {
			// The water rises from the icon's bottom; a brighter line marks its
			// top so a small reading still shows.
			if metric.water && metric.level >= 0 {
				fill := 14 * float32(min(max(metric.level, 0), 100)) / 100
				if fill > 0 {
					ui.Column().FillWidth().Height(fill).Self(ui.End).Background(withAlpha(metric.color, 0.45)).Children(func() {
						ui.Row().FillWidth().Height(1).Background(withAlpha(metric.color, 0.9))
					})
				}
			}
			ui.Icon(metric.icon).Size(14, 14).Color(pal.muted)
		})
		if showValues {
			ui.Text(metric.value).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).
				LineHeight(20).MarginSides(4, 0, 0, 0)
		}
	})
}
