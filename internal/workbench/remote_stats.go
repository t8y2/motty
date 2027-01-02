package workbench

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	"golang.org/x/crypto/ssh"

	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

type remoteStatsState uint8

const (
	remoteStatsMeasuring remoteStatsState = iota
	remoteStatsReady
	remoteStatsUnsupported
	remoteStatsFailed
	remoteStatsCommandRefused
	remoteStatsAuxFailed
)

// A sampler that fails transiently (a stalled or ended command, a broken
// stream, a malformed line) is restarted on its own, doubling the wait up to
// the cap. Refused and unsupported hosts stay terminal: another attempt could
// not succeed.
const (
	statsRetryFirst = time.Second
	statsRetryMax   = 5 * time.Second
)

// remoteStatsView holds the monitor and its latest reading. The reading is kept
// as preformatted metric and GPU pieces so monitor sections do not reformat it.
type remoteStatsView struct {
	panel       monitorView
	worker      *remotestats.Worker
	aux         *auxConnection
	auxError    string
	state       remoteStatsState
	text        string   // the whole reading as one line, for accessibility and tests
	parts       []string // the four metrics, then one piece per GPU when the server has any
	diagnostics remotestats.DeviceDiagnostics
	// retryStop cancels the scheduled restart, retryAt is when it comes due on
	// the workbench clock, and retryWait is the last backoff used.
	retryStop func()
	retryAt   time.Duration
	retryWait time.Duration
	// retryOnLink holds a restart until the shell is connected again instead
	// of waking through a disconnected period.
	retryOnLink bool
}

// remoteStatsMetric identifies one figure of the reading.
type remoteStatsMetric uint8

const (
	statsCPU remoteStatsMetric = iota
	statsMemory
	statsDown
	statsUp
	statsMetricCount
)

func (state *State) clickRemoteStats(id gfx.ID) bool {
	if id != hitRemoteStats {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || state.activeSection != sectionTerminal || state.modal != modalNone || !state.monitorOffered(session) {
		return true
	}
	if w := state.detachedSessionPanel(sidePanelMonitor, session.ID); w != nil && w.window != nil && !w.window.Closed() {
		w.window.Show()
		w.window.Invalidate()
		return true
	}
	if session.stats == nil || session.stats.worker == nil && session.stats.state >= remoteStatsUnsupported {
		state.stopRemoteStats(session)
		state.showMonitor()
		return true
	}
	if state.monitorShown(state.deck.ActiveWorkspace()) {
		if state.workspacePanelHiddenByDrawer(sidePanelMonitor, state.viewport) {
			state.preferredDrawerPanel = sidePanelMonitor
			state.invalidateWindow()
			return true
		}
		state.closeMonitor()
	} else {
		state.showMonitor()
	}
	return true
}

func (state *State) stopRemoteStats(session *Session) {
	if session == nil || session.stats == nil {
		return
	}
	state.cancelRemoteStatsRetry(session.stats)
	if session.stats.worker != nil {
		session.stats.worker.Close()
	}
	if session.stats.panel.worker != nil {
		session.stats.panel.worker.Close()
	}
	state.stopAuxConnection(&session.stats.aux)
	session.stats = nil
}

// cancelRemoteStatsRetry drops a scheduled or link-waiting restart.
func (state *State) cancelRemoteStatsRetry(view *remoteStatsView) {
	if view == nil {
		return
	}
	if view.retryStop != nil {
		view.retryStop()
		view.retryStop = nil
	}
	view.retryAt = 0
	view.retryWait = 0
	view.retryOnLink = false
}

// scheduleRemoteStatsRetry asks to restart the sampler after the doubled
// backoff from the last failure.
func (state *State) scheduleRemoteStatsRetry(session *Session, view *remoteStatsView) {
	if view.retryStop != nil {
		view.retryStop()
		view.retryStop = nil
	}
	wait := view.retryWait * 2
	if wait <= 0 {
		wait = statsRetryFirst
	}
	if wait > statsRetryMax {
		wait = statsRetryMax
	}
	view.retryWait = wait
	view.retryAt = state.now() + wait
	view.retryStop = state.scheduleWake(wait)
}

// startRemoteStatsWorker starts the sampling command on the session's current
// runner. It reports false for a device console that cannot open one.
func (state *State) startRemoteStatsWorker(session *Session, view *remoteStatsView) bool {
	if view.panel.device {
		vendor := deviceVendorOf(session)
		view.worker = startDeviceMonitorWorker(session, state.notifyFor(session), vendor, view.panel.interval)
		return view.worker != nil
	}
	runner := monitorCommandRunnerFor(session)
	view.worker = startSessionMonitorWorker(session, runner, state.notifyFor(session), view.panel.interval)
	return true
}

// retryRemoteStats restarts sampling after a transient failure while keeping
// the failed state shown until a reading actually arrives, so a persistent
// failure does not flicker between measuring and unavailable. A disconnected
// shell defers the restart to the reconnection's Wake.
func (state *State) retryRemoteStats(session *Session, view *remoteStatsView) {
	view.retryAt = 0
	view.retryStop = nil
	view.retryOnLink = false
	if view.panel.paused {
		state.cancelRemoteStatsRetry(view)
		return
	}
	if !state.monitorOffered(session) {
		view.retryOnLink = true
		return
	}
	if view.worker != nil {
		return
	}
	if !state.startRemoteStatsWorker(session, view) {
		view.state = remoteStatsUnsupported
		state.cancelRemoteStatsRetry(view)
	}
}

func (state *State) pumpRemoteStats(session *Session) {
	view := session.stats
	if view == nil {
		return
	}
	if view.aux != nil {
		event, err := state.pumpAuxConnection(view.aux)
		switch event {
		case auxEventConnected:
			state.ensureMonitor(session)
		case auxEventFailed:
			if view.worker != nil {
				view.worker.Close()
				view.worker = nil
			}
			if view.panel.worker != nil {
				view.panel.worker.Close()
				view.panel.worker = nil
			}
			state.stopAuxConnection(&view.aux)
			state.cancelRemoteStatsRetry(view)
			view.state = remoteStatsAuxFailed
			view.auxError = state.auxConnErrorText(err)
			view.text = ""
			return
		}
		if view.aux == nil || !view.aux.ready {
			return
		}
	}
	if view.retryAt != 0 && state.now() >= view.retryAt {
		state.retryRemoteStats(session, view)
	} else if view.retryOnLink && state.monitorOffered(session) {
		state.retryRemoteStats(session, view)
	}
	if view.panel.worker != nil {
		for reading := true; reading; {
			select {
			case result, ok := <-view.panel.worker.Results():
				if !ok {
					view.panel.worker = nil
					reading = false
					break
				}
				view.panel.detailsFailed = result.Err != nil
				if result.Err == nil {
					view.panel.data = result.Details
					view.panel.haveDetails = true
				}
				state.formatMonitor(view)
			default:
				reading = false
			}
		}
	}
	if view.worker == nil {
		return
	}
	for {
		select {
		case result, ok := <-view.worker.Results():
			if !ok {
				view.worker = nil
				if view.panel.worker != nil {
					view.panel.worker.Close()
					view.panel.worker = nil
				}
				return
			}
			view.diagnostics = result.Device
			if result.Err != nil {
				var refused *ssh.OpenChannelError
				if view.diagnostics.Console != 0 && (errors.As(result.Err, &refused) || errors.Is(result.Err, sshconn.ErrCommandRefused)) {
					view.diagnostics.Console = remotestats.DeviceRefused
				}
				gatewayRefused := session.unprobedGateway() && view.panel.count == 0 &&
					(errors.Is(result.Err, remotestats.ErrMalformed) || errors.Is(result.Err, remotestats.ErrStalled) || errors.Is(result.Err, remotestats.ErrEnded))
				terminal := true
				switch {
				case errors.Is(result.Err, remotestats.ErrUnsupported):
					view.state = remoteStatsUnsupported
				case errors.Is(result.Err, sshconn.ErrCommandRefused), gatewayRefused:
					view.state = remoteStatsCommandRefused
				default:
					view.state = remoteStatsFailed
					terminal = false
				}
				view.text = ""
				view.worker.Close()
				view.worker = nil
				if view.panel.worker != nil {
					view.panel.worker.Close()
					view.panel.worker = nil
				}
				if terminal || session.usesAuxiliaryConnection() {
					state.cancelRemoteStatsRetry(view)
					if session.usesAuxiliaryConnection() {
						state.stopAuxConnection(&view.aux)
						if view.state == remoteStatsFailed {
							view.state = remoteStatsAuxFailed
							view.auxError = state.auxConnErrorText(result.Err)
						}
					}
				} else {
					state.scheduleRemoteStatsRetry(session, view)
				}
				return
			}
			view.state = remoteStatsReady
			view.retryWait = 0
			view.retryOnLink = false
			if result.Details != nil {
				view.panel.data = *result.Details
				view.panel.haveDetails = true
			}
			view.text = formatRemoteStats(result.Sample)
			view.parts = remoteStatsParts(result.Sample)
			state.sampleMonitor(view, result.Sample)
		default:
			return
		}
	}
}

func (state *State) remoteStatsText(view *remoteStatsView) string {
	if view == nil {
		return ""
	}
	if view.state >= remoteStatsUnsupported {
		if reason := state.deviceDiagnosticsText(view.diagnostics); reason != "" {
			return reason
		}
	}
	switch view.state {
	case remoteStatsReady:
		return view.text
	case remoteStatsUnsupported:
		return state.messages.StatsUnsupported
	case remoteStatsCommandRefused:
		return state.messages.StatsCommandRefused
	case remoteStatsAuxFailed:
		if view.auxError != "" {
			return view.auxError
		}
		return state.messages.AuxConnUnsupported
	case remoteStatsFailed:
		return state.messages.StatsUnavailable
	default:
		return state.messages.StatsMeasuring
	}
}

// Format only the sampler's fixed categories. Neither a device reply nor an
// SSH error message is suitable for display, even on the retry screen.
func (state *State) deviceDiagnosticsText(d remotestats.DeviceDiagnostics) string {
	m := state.messages.Monitor
	var lines []string
	add := func(stage string, failure remotestats.DeviceFailure) {
		var reason string
		switch failure {
		case remotestats.DeviceOpenFailed:
			reason = m.DeviceOpenFailed
		case remotestats.DeviceRefused:
			reason = m.DeviceRefused
		case remotestats.DeviceTimeout:
			reason = m.DeviceTimeout
		case remotestats.DeviceEnded:
			reason = m.DeviceEnded
		case remotestats.DeviceOutputLimit:
			reason = m.DeviceOutputLimit
		case remotestats.DeviceEmpty:
			reason = m.DeviceEmpty
		case remotestats.DeviceUnrecognized:
			reason = m.DeviceUnrecognized
		default:
			return
		}
		lines = append(lines, stage+" ("+reason+")")
	}
	add(m.DeviceConsole, d.Console)
	add(m.DevicePrompt, d.Prompt)
	add(m.DevicePaging, d.Paging)
	add(m.CPU, d.CPU)
	add(m.Memory, d.Memory)
	add(m.NetworkSection, d.Interfaces)
	return strings.Join(lines, "\n")
}

// remoteStatsToggle describes the explicit opt-in beside Files: whether it is
// offered at all (only on a live, connected shell, a server's or this computer's), what its tooltip says and
// whether the monitor is running.
func (state *State) remoteStatsToggle(session *Session) (hint string, style iconButtonStyle, offered bool) {
	if !state.monitorOffered(session) {
		return "", iconButtonQuiet, false
	}
	switch {
	case session.stats == nil:
		return state.messages.TipStatsStart, iconButtonQuiet, true
	case session.stats.worker == nil && session.stats.state >= remoteStatsUnsupported:
		return state.messages.TipStatsRetry, iconButtonDanger, true
	}
	return state.messages.TipStatsStop, iconButtonActive, true
}

// remoteStatsParts formats each metric on its own, with the label that tells
// them apart now that they are colored rather than run together.
func remoteStatsParts(sample remotestats.Sample) []string {
	parts := make([]string, statsMetricCount, int(statsMetricCount)+len(sample.GPUs))
	parts[statsCPU] = fmt.Sprintf("CPU %.0f%%", sample.CPUPercent)
	if sample.CPUUnavailable {
		parts[statsCPU] = "CPU —"
	}
	parts[statsMemory] = "RAM " + formatMemory(sample.MemoryUsedBytes, sample.MemoryTotalBytes)
	parts[statsDown] = "↓" + formatRate(sample.ReceiveBytesPerSecond)
	parts[statsUp] = "↑" + formatRate(sample.SendBytesPerSecond)
	if sample.NetworkUnavailable {
		parts[statsDown], parts[statsUp] = "↓—", "↑—"
	}
	for index := range sample.GPUs {
		parts = append(parts, formatGPU(&sample.GPUs[index], len(sample.GPUs) > 1))
	}
	return parts
}

func formatRemoteStats(sample remotestats.Sample) string {
	text := fmt.Sprintf("CPU %.0f%%  RAM %s  ↓%s ↑%s", sample.CPUPercent,
		formatMemory(sample.MemoryUsedBytes, sample.MemoryTotalBytes),
		formatRate(sample.ReceiveBytesPerSecond), formatRate(sample.SendBytesPerSecond))
	if sample.CPUUnavailable || sample.NetworkUnavailable {
		text = ""
		for i, p := range remoteStatsParts(sample)[:statsMetricCount] {
			if i > 0 {
				text += "  "
			}
			text += p
		}
	}
	for index := range sample.GPUs {
		text += "  " + formatGPU(&sample.GPUs[index], len(sample.GPUs) > 1)
	}
	return text
}

// formatGPU is one accelerator as one piece of the readout: "GPU1 87% 19.5/24.0G
// 71°C 312W", with whatever the driver did not report left out. The number is
// shown only when there is more than one to tell apart.
func formatGPU(gpu *remotestats.GPU, numbered bool) string {
	text := "GPU"
	if numbered {
		text += strconv.Itoa(gpu.Index)
	}
	if gpu.UtilPercent >= 0 {
		text += fmt.Sprintf(" %.0f%%", gpu.UtilPercent)
	}
	if gpu.MemoryTotalBytes > 0 {
		text += " " + formatMemory(gpu.MemoryUsedBytes, gpu.MemoryTotalBytes)
	} else if gpu.MemoryKnown || gpu.MemoryUsedBytes > 0 {
		// Windows reports usage without a capacity; the card shows that used
		// figure, so the compact readout must not drop it.
		text += " " + formatCompactBytes(gpu.MemoryUsedBytes)
	}
	if gpu.TemperatureC >= 0 {
		text += fmt.Sprintf(" %.0f°C", gpu.TemperatureC)
	}
	if gpu.PowerWatts >= 0 {
		text += fmt.Sprintf(" %.0fW", gpu.PowerWatts)
	}
	return text
}

func formatMemory(used, total uint64) string {
	unit, divisor := byteUnit(total)
	return fmt.Sprintf("%.1f/%.1f%s", float64(used)/divisor, float64(total)/divisor, unit)
}

// formatCompactBytes is one byte count in the compact units the readout uses,
// for a value whose capacity is unknown.
func formatCompactBytes(value uint64) string {
	unit, divisor := byteUnit(value)
	if divisor == 1 {
		return fmt.Sprintf("%dB", value)
	}
	return fmt.Sprintf("%.1f%s", float64(value)/divisor, unit)
}

func formatRate(value uint64) string {
	unit, divisor := byteUnit(value)
	if divisor == 1 {
		return fmt.Sprintf("%dB/s", value)
	}
	return fmt.Sprintf("%.1f%s/s", float64(value)/divisor, unit)
}

func byteUnit(value uint64) (string, float64) {
	switch {
	case value >= 1<<40:
		return "T", 1 << 40
	case value >= 1<<30:
		return "G", 1 << 30
	case value >= 1<<20:
		return "M", 1 << 20
	case value >= 1<<10:
		return "K", 1 << 10
	default:
		return "B", 1
	}
}
