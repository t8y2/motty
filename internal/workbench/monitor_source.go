package workbench

import (
	"strings"

	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

// sessionRunner is where a session's fixed commands run: an authenticated
// server connection, this computer, or a WSL distribution on it.
type sessionRunner interface {
	remotestats.Runner
	remotestats.DetailRunner
}

// deviceConsoleSession reports whether the interactive session is a network
// device's command line rather than a shell. A device that names its vendor in
// its identification string is one without the host setting.
func deviceConsoleSession(session *Session) bool {
	return session != nil && (session.deviceConsole || sshconn.DeviceBanner(session.serverVersion))
}

// deviceVendorOf names the command language a device console speaks. A device
// whose vendor is not named, or whose commands the monitor does not have, is
// the zero vendor: the monitor says plainly that it has no reading for it.
func deviceVendorOf(session *Session) remotestats.DeviceVendor {
	if session == nil {
		return 0
	}
	software, ok := sshconn.DeviceSoftware(session.serverVersion)
	if !ok {
		return 0
	}
	switch {
	case strings.EqualFold(software, "huawei"), strings.EqualFold(software, "vrp"):
		return remotestats.DeviceVRP
	case strings.EqualFold(software, "cisco"):
		return remotestats.DeviceIOS
	case strings.EqualFold(software, "h3c"), strings.EqualFold(software, "comware"):
		return remotestats.DeviceComware
	}
	return 0
}

// startDeviceMonitorWorker samples a device through a command line of its own.
// The SSH connection opens that console; a connection that cannot (another
// kind of transport) has no device reading to offer.
func startDeviceMonitorWorker(session *Session, notify func(), vendor remotestats.DeviceVendor, seconds int) *remotestats.Worker {
	opener, ok := session.conn.(remotestats.ConsoleOpener)
	if !ok {
		return nil
	}
	return remotestats.StartDeviceConsole(opener, notify, vendor, seconds)
}

// monitorSupported reports whether the resource monitor has a command for a
// system. A host whose system is not known yet gets the Linux one, which says
// plainly what it found when it is something else.
func monitorSupported(system sshconn.RemoteSystem) bool {
	return system == sshconn.SystemUnknown || system.IsLinux() || system == sshconn.SystemWindows || system == sshconn.SystemDarwin
}

// monitorCapable reports whether a session has a source the resource monitor
// can sample: a shell on this computer or on a server. Desktop connections and
// other transports have none.
func monitorCapable(session *Session) bool {
	return session != nil && session.conn != nil && session.term != nil && (session.isLocal() || session.hasServer() || session.host.Protocol == protocolADB)
}

// monitorOffered reports whether a session can be monitored: a live shell on a
// connected server, or on this computer. Unlike the remote tools it needs no
// server and no WSL distribution, since a local terminal is sampled by running
// the same commands here.
func (state *State) monitorOffered(session *Session) bool {
	return monitorCapable(session) && session.phase == sshconn.PhaseConnected && session.term.live
}

// interactiveOnlySession reports whether auxiliary exec channels must be
// withheld for this session: by host setting, device CLI, or a single-channel
// bastion banner.
func (session *Session) interactiveOnlySession() bool {
	return session != nil && !session.isLocal() && (session.host.probesDisabled() || sshconn.InteractiveOnlyBanner(session.serverVersion))
}

// unprobedGateway reports whether the session is connected to an SSH bastion or
// proxy banner (such as JumpServer KoKo or Teleport) that has never answered a
// command probe. When such a gateway accepts an exec channel only to print its
// menu or wait for input, initial probe failures reflect interactive-only
// access rather than a broken daemon on a target host.
func (session *Session) unprobedGateway() bool {
	return session != nil && !session.isLocal() && !session.host.ProbesAnswered && sshconn.GatewayBanner(session.serverVersion)
}

// commandSystem is the system a session's fixed commands assume. A WSL shell is
// a distribution running on this computer, not the computer itself: its
// commands run inside the distribution, so it is Linux whatever Windows
// reports.
func commandSystem(session *Session) sshconn.RemoteSystem {
	if session.wslDistro() != "" {
		return sshconn.SystemLinux
	}
	return session.host.System
}

// singleChannelMonitorSession reports whether this monitor runs over an
// auxiliary connection to a single-channel gateway where opening a second
// concurrent exec channel (metrics + details) would tear down the connection.
func singleChannelMonitorSession(session *Session) bool {
	return session != nil && !session.isLocal() && (session.usesAuxiliaryConnection() || session.host.interactiveAuxConn())
}

func startSessionMonitorWorker(session *Session, runner remotestats.Runner, notify func(), seconds int, selected ...remotestats.Metrics) *remotestats.Worker {
	if session != nil && session.host.Protocol == protocolADB {
		return remotestats.StartAndroid(runner, notify, seconds, selected...)
	}
	if singleChannelMonitorSession(session) {
		return startSingleChannelMonitorWorker(runner, notify, commandSystem(session), seconds, max(seconds, 5), selected...)
	}
	return startMonitorWorker(runner, notify, commandSystem(session), seconds, selected...)
}

func startSessionMonitorDetails(session *Session, runner sessionRunner, notify func(), seconds int, selected ...remotestats.Metrics) *remotestats.DetailsWorker {
	if session != nil && session.host.Protocol == protocolADB {
		return remotestats.StartDetailsAndroid(runner, notify, seconds, selected...)
	}
	if singleChannelMonitorSession(session) {
		return nil
	}
	return startMonitorDetails(runner, notify, commandSystem(session), seconds, selected...)
}

func startSingleChannelMonitorWorker(runner remotestats.Runner, notify func(), system sshconn.RemoteSystem, seconds, detailSeconds int, selected ...remotestats.Metrics) *remotestats.Worker {
	switch system {
	case sshconn.SystemWindows:
		return remotestats.StartWindows(runner, notify, seconds, selected...)
	case sshconn.SystemDarwin:
		return remotestats.StartSingleChannelDarwin(runner, notify, seconds, detailSeconds, selected...)
	}
	return remotestats.StartSingleChannelWithInterval(runner, notify, seconds, detailSeconds, selected...)
}

func startMonitorWorker(runner remotestats.Runner, notify func(), system sshconn.RemoteSystem, seconds int, selected ...remotestats.Metrics) *remotestats.Worker {
	switch system {
	case sshconn.SystemWindows:
		return remotestats.StartWindows(runner, notify, seconds, selected...)
	case sshconn.SystemDarwin:
		return remotestats.StartDarwin(runner, notify, seconds, selected...)
	}
	return remotestats.StartWithInterval(runner, notify, seconds, selected...)
}

// startMonitorDetails starts the slow disk, interface and load readings, or
// returns nil for a system whose stream already carries them.
func startMonitorDetails(runner remotestats.Runner, notify func(), system sshconn.RemoteSystem, seconds int, selected ...remotestats.Metrics) *remotestats.DetailsWorker {
	switch system {
	case sshconn.SystemWindows:
		return nil
	case sshconn.SystemDarwin:
		return remotestats.StartDetailsDarwin(runner, notify, seconds, selected...)
	}
	return remotestats.StartDetailsWithInterval(runner, notify, seconds, selected...)
}
