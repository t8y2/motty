package workbench

import (
	"fmt"
	"strconv"
	"strings"

	"motty/internal/i18n"
)

// The container table shows a container's state and status in the interface's
// language, while search and sort keep working on docker's own words: a row
// keeps those in remoteRow.raw.

// remoteContainerStateText names a docker state in the interface's language.
// A state this does not know keeps docker's word.
func remoteContainerStateText(state string, m i18n.ToolsMessages) string {
	switch state {
	case "running":
		return m.RemoteStateRunning
	case "paused":
		return m.RemoteStatePaused
	case "exited":
		return m.RemoteStateExited
	case "created":
		return m.RemoteStateCreated
	case "restarting":
		return m.RemoteStateRestarting
	case "removing":
		return m.RemoteStateRemoving
	case "dead":
		return m.RemoteStateDead
	}
	return state
}

// remoteContainerStatusText reads docker's status line in the interface's
// language: how long a running container has been up, and when and with which
// code a container exited. A status line this does not read keeps docker's
// words, and a state the status column has nothing to add to shows a dash.
func remoteContainerStatusText(status string, m i18n.ToolsMessages) string {
	text := strings.TrimSpace(status)
	if rest, ok := strings.CutPrefix(text, "Up "); ok {
		// "Up 30 minutes ago", "Up 6 days ago (Paused)".
		if note := strings.Index(rest, " ("); note >= 0 {
			rest = rest[:note]
		}
		return remoteDockerDuration(strings.TrimSuffix(rest, " ago"), false, m)
	}
	if rest, ok := strings.CutPrefix(text, "Exited ("); ok {
		// "Exited (0) 3 days ago".
		if code, after, found := strings.Cut(rest, ") "); found {
			return fmt.Sprintf(m.RemoteStatusExitedFmt, code, remoteDockerDuration(strings.TrimSuffix(after, " ago"), true, m))
		}
	}
	switch text {
	case "", "Created", "Restarting", "Removal In Progress", "Dead":
		return m.RemoteStatusNone
	}
	return text
}

// remoteContainerHealth reads the health Docker folds into a container's status
// line: "Up 2 hours (healthy)", "(unhealthy)", "(health: starting)". A container
// with no health check reports "". "unhealthy" contains "healthy" as a
// substring, so it is matched first.
func remoteContainerHealth(status string) string {
	text := strings.ToLower(status)
	switch {
	case strings.Contains(text, "(unhealthy)"):
		return "unhealthy"
	case strings.Contains(text, "(healthy)"):
		return "healthy"
	case strings.Contains(text, "(health: starting)"):
		return "starting"
	}
	return ""
}

// remoteContainerHealthText names a health state in the interface's language.
func remoteContainerHealthText(health string, m i18n.ToolsMessages) string {
	switch health {
	case "healthy":
		return m.RemoteHealthHealthy
	case "unhealthy":
		return m.RemoteHealthUnhealthy
	case "starting":
		return m.RemoteHealthStarting
	}
	return m.RemoteHealthNone
}

// formatContainerNetRate prints a container's network throughput as the list
// shows it ("0.0 B/s", "12.2 KB/s", "1.3 MB/s").
func formatContainerNetRate(bytesPerSecond uint64) string {
	switch {
	case bytesPerSecond < 1<<10:
		return fmt.Sprintf("%.1f B/s", float64(bytesPerSecond))
	case bytesPerSecond < 1<<20:
		return fmt.Sprintf("%.1f KB/s", float64(bytesPerSecond)/(1<<10))
	case bytesPerSecond < 1<<30:
		return fmt.Sprintf("%.1f MB/s", float64(bytesPerSecond)/(1<<20))
	default:
		return fmt.Sprintf("%.1f GB/s", float64(bytesPerSecond)/(1<<30))
	}
}

// remoteDockerDuration reads one of docker's humanized durations ("30 minutes",
// "an hour", "About a minute", "Less than a second") as the interface spells
// it, either as a length of time or as a moment in the past.
func remoteDockerDuration(value string, ago bool, m i18n.ToolsMessages) string {
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(value)))
	if len(fields) == 0 {
		return value
	}
	if fields[0] == "less" {
		return m.RemoteDurationJustNow
	}
	unit := strings.TrimSuffix(fields[len(fields)-1], "s")
	if unit == "second" {
		return m.RemoteDurationJustNow
	}
	count := 1
	if len(fields) > 1 {
		if number, err := strconv.Atoi(fields[len(fields)-2]); err == nil {
			count = number
		}
	}
	name := ""
	switch unit {
	case "minute":
		name = m.RemoteUnitMinutes
	case "hour":
		name = m.RemoteUnitHours
	case "day":
		name = m.RemoteUnitDays
	case "week":
		name = m.RemoteUnitWeeks
	case "month":
		name = m.RemoteUnitMonths
	case "year":
		name = m.RemoteUnitYears
	default:
		return value
	}
	format := m.RemoteDurationFmt
	if ago {
		format = m.RemoteDurationAgoFmt
	}
	return fmt.Sprintf(format, count, name)
}
