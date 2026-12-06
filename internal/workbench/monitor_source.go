package workbench

import (
	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

// sessionRunner is where a session's fixed commands run: an authenticated
// server connection, this computer, or a WSL distribution on it.
type sessionRunner interface {
	remotestats.Runner
	remotestats.DetailRunner
}

// monitorSupported reports whether the resource monitor has a command for a
// system. A host whose system is not known yet gets the Linux one, which says
// plainly what it found when it is something else.
func monitorSupported(system sshconn.RemoteSystem) bool {
	return system == sshconn.SystemUnknown || system.IsLinux() || system == sshconn.SystemWindows || system == sshconn.SystemDarwin
}

// monitorOffered reports whether a session can be monitored: a live shell on a
// connected server, or on this computer. Unlike the remote tools it needs no
// server and no WSL distribution, since a local terminal is sampled by running
// the same commands here.
func (state *State) monitorOffered(session *Session) bool {
	if session == nil || session.conn == nil || session.phase != sshconn.PhaseConnected || session.term == nil || !session.term.live {
		return false
	}
	return session.isLocal() || session.hasServer()
}

// interactiveOnlySession reports whether auxiliary exec channels must be
// withheld for this session: by host setting, device CLI, or a single-channel
// bastion banner.
func (session *Session) interactiveOnlySession() bool {
	return session != nil && !session.isLocal() && (session.host.interactiveOnly() || sshconn.InteractiveOnlyBanner(session.serverVersion))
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
func startMonitorDetails(runner remotestats.DetailRunner, notify func(), system sshconn.RemoteSystem, seconds int, selected ...remotestats.Metrics) *remotestats.DetailsWorker {
	switch system {
	case sshconn.SystemWindows:
		return nil
	case sshconn.SystemDarwin:
		return remotestats.StartDetailsDarwin(runner, notify, seconds, selected...)
	}
	return remotestats.StartDetailsWithInterval(runner, notify, seconds, selected...)
}
