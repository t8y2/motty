package workbench

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	"motty/internal/remotestats"
	"motty/internal/workbench/icons"
	layoutcore "motty/internal/workspace"
)

var connectionStatsHits = tree.Feature("connection-stats")
var (
	hitConnectionStatsAddress    = tree.Sub(connectionStatsHits, tree.Name("address"))
	hitConnectionStatsCopy       = tree.Sub(connectionStatsHits, tree.Name("copy"))
	hitConnectionStatsDisconnect = tree.Sub(connectionStatsHits, tree.Name("disconnect"))
	hitConnectionStatsRestart    = tree.Sub(connectionStatsHits, tree.Name("restart"))
	hitConnectionStatsMetric     = tree.Sub(connectionStatsHits, tree.Name("metric")) // + session id * barMetricCount + metric
)

const barMetricCount = 6

// connectionCopyText is what the connection bar puts on the clipboard: the
// account and address, with the port only when it is not SSH's default. A local
// shell names the account on this computer and localhost, never a network
// address.
func connectionCopyText(host Host, localUser string) string {
	if host.ID == localHostID {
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
	user := strings.TrimSpace(host.User)
	port := int(host.Port)
	if port == 0 {
		port = int(host.defaultPort())
	}
	hostText := address
	includePort := !(host.Protocol == protocolSSH && port == int(host.defaultPort()))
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

// connectionStatsBarShown reports whether this session's metrics need the
// monitor: the setting is on and the session can be sampled.
func (state *State) connectionStatsBarShown(session *Session) bool {
	return state.connectionStats && state.monitorOffered(session)
}

// setConnectionStats turns the global connection reading on or off and applies
// it to every session already open.
func (state *State) setConnectionStats(on bool) {
	if state.connectionStats == on {
		return
	}
	state.connectionStats = on
	state.applyConnectionStats()
	state.save()
}

// applyConnectionStats starts the monitor for every live session when the
// setting is on, and stops it when neither the setting nor the side panel wants
// it. The side panel is per workspace, so a session keeps its worker while its
// own workspace has the panel open.
func (state *State) applyConnectionStats() {
	for index := range state.sessions {
		session := &state.sessions[index]
		if state.connectionStats {
			if state.monitorOffered(session) {
				state.ensureMonitor(session)
			}
			continue
		}
		state.stopRemoteStatsIfUnused(session)
	}
}

// statsWanted reports whether any surface still needs this session's worker:
// the terminal bar's setting or the side panel of its workspace.
func (state *State) statsWanted(session *Session) bool {
	return state.connectionStatsBarShown(session) || state.statsKeptByMonitor(session)
}

// stopRemoteStatsIfUnused releases a session's workers only when neither the
// terminal bar nor the side panel wants them. stopRemoteStats itself stays
// unconditional for disconnect, close and retries.
func (state *State) stopRemoteStatsIfUnused(session *Session) {
	if state.statsWanted(session) {
		return
	}
	state.stopRemoteStats(session)
}

// statsKeptByMonitor reports whether the side panel still needs this session's
// worker after the connection setting was turned off.
func (state *State) statsKeptByMonitor(session *Session) bool {
	workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	return ok && state.monitorShown(workspace)
}

// connectionStatsAddress is the text the bar copies: the login that reaches
// this session, not the host's saved account alone.
func (state *State) connectionStatsAddress(session *Session) string {
	if session == nil {
		return ""
	}
	host := session.host
	if !session.isLocal() {
		host.User = state.login(host)
	}
	return connectionCopyText(host, systemLogin())
}

// connectionBarColor is the selected tab's own fill, including a custom tab
// colour, so the bar continues that tab rather than approximating it with the
// palette's uncoloured active tab.
func (state *State) connectionBarColor(session *Session) gfx.Color {
	if workspace, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok {
		for index := range state.workspaceTabs {
			if state.workspaceTabs[index].ID == workspace {
				return tabFill(state.pal, state.pal.tabActive, state.tabColor(state.workspaceTabs[index]), true, false)
			}
		}
	}
	return state.pal.tabActive
}

// connectionBarAddress caches the copyable address for the always-present bar.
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
	if text, _, ok := state.latencyInfo(session); ok {
		latency = strings.TrimPrefix(text, "RTT ")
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
// sessions keep the icons with an em dash value and no water.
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
		if view.panel.haveDetails && details.CPUCount > 0 {
			metrics[0].value = fmt.Sprintf("%.0f%% (%dC)", sample.CPUPercent, details.CPUCount)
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
	if state.latencyAvailable(session) {
		ms := atomic.LoadInt64(&session.rttMs)
		metrics[5].value = fmt.Sprintf("%dms", ms)
		metrics[5].level = min(float64(ms)*100/200, 100)
		metrics[5].color = state.connectionPingColor(ms)
	} else {
		metrics[5].water = false
	}
	return metrics
}

// declareConnectionBar lays out a single terminal's connection bar: the
// copyable address, the connection actions and, when the setting is on, the six
// figures. A split pane keeps its own bar with the session name, so this runs
// only for a terminal that fills its workspace.
func (state *State) declareConnectionBar(c ui.C, session *Session, width float32) {
	if session == nil || session.term == nil || width <= 0 {
		return
	}
	canvas := c.Canvas()
	pal := state.pal
	address := state.connectionBarAddress(session)

	copied, feedback := false, time.Duration(0)
	if address != "" && session.barCopiedAddress == address {
		if feedback = session.barCopiedUntil - state.now(); feedback > 0 {
			copied = true
			canvas.RequestFrameIn(feedback)
		}
	}
	// Keep the address and its three actions whole, and reserve the six metric
	// icons when the setting is on; only then let the address elide.
	metricReserve := float32(0)
	if state.connectionStats {
		metricReserve = barMetricCount * (14 + 10)
	}
	addressWidth := canvas.TextWidthWeight(address, metrics.FontSizeS, gfx.WeightMedium) + 2
	addressMax := min(addressWidth, max(width-20-3*22-metricReserve, 0))
	right := width - 10

	ui.Row(c).FillHeight().PadSides(0, 10, 0, 10).Items(ui.Center).Children(func() {
		left := float32(10)
		if address != "" && addressMax >= 24 && left+addressMax <= right {
			color := pal.text
			if copied {
				color = pal.success
			}
			ui.Text(c, address).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).LineHeight(20).
				Width(addressMax).Ellipsis().Shrink(1).MarginSides(0, 6, 0, 0).
				HitWith(hitConnectionStatsAddress.At(int(session.ID)), address,
					gfx.HitOptions{Role: gfx.RoleButton, Value: address, Hint: state.messages.CopyConnectionAddress})
			left += addressMax + 6
		}
		action := func(id gfx.ID, icon uint8, hint string, disabled bool) {
			if left+18 > right {
				return
			}
			state.declareIconButtonWithOptions(c, id, icon, hint, disabled, iconButtonQuiet, 14, gfx.HitOptions{}).
				Size(18, 18).MarginSides(0, 4, 0, 0)
			left += 22
		}
		action(hitConnectionStatsCopy.At(int(session.ID)), iconCopy, state.messages.CopyConnectionAddress, address == "")
		action(hitConnectionStatsDisconnect.At(int(session.ID)), iconStop, state.messages.MenuDisconnect, !state.canDisconnect(session))
		action(hitConnectionStatsRestart.At(int(session.ID)), iconRefresh, state.messages.MenuReconnect,
			!(state.canReconnect(session) || state.canReconnectLive(session)))
		if !state.connectionStats {
			return
		}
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
			state.declareConnectionMetric(c, session, index, metric, showValues)
			left += cell + 10
		}
	})
}

// declareConnectionMetric is one figure of the bar: the icon with its water
// level and, when the row has room, the value beside it. The hit is a status
// reading, so assistive tools can announce the figure without taking a tab stop.
func (state *State) declareConnectionMetric(c ui.C, session *Session, index int, metric connectionBarMetric, showValues bool) {
	pal := state.pal
	id := hitConnectionStatsMetric.At(int(session.ID)*barMetricCount + index)
	ui.Row(c).Items(ui.Center).Shrink(0).MarginSides(0, 10, 0, 0).
		HitWith(id, metric.value, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: metric.value}).Children(func() {
		ui.Stack(c).Size(14, 14).Shrink(0).Children(func() {
			// The water rises from the icon's bottom; a brighter line marks its
			// top so a small reading still shows.
			if metric.water && metric.level >= 0 {
				fill := 14 * float32(min(max(metric.level, 0), 100)) / 100
				if fill > 0 {
					ui.Column(c).FillWidth().Height(fill).Self(ui.End).Background(withAlpha(metric.color, 0.45)).Children(func() {
						ui.Row(c).FillWidth().Height(1).Background(withAlpha(metric.color, 0.9))
					})
				}
			}
			ui.Icon(c, metric.icon).Size(14, 14).Color(pal.muted)
		})
		if showValues {
			ui.Text(c, metric.value).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).
				LineHeight(20).MarginSides(4, 0, 0, 0)
		}
	})
}
