package workbench

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/monitoring"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
)

func TestMonitorInteractiveOnlyDoesNotRunExecAndShowsGuidance(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	var streamCalls, cmdCalls atomic.Int32
	fake.streamCommand = func(context.Context, string, int, func([]byte) bool) error {
		streamCalls.Add(1)
		return nil
	}
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		cmdCalls.Add(1)
		return nil, nil
	}

	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.host.InteractiveOnly = true

	state.Click(hitRemoteStats)
	if session.stats == nil {
		t.Fatal("expected monitor stats view after opening monitor")
	}
	if session.stats.state != remoteStatsCommandRefused {
		t.Fatalf("monitor state = %v, want remoteStatsCommandRefused", session.stats.state)
	}
	if session.stats.worker != nil || session.stats.panel.worker != nil {
		t.Fatal("interactive-only host should not start background monitor workers")
	}
	if streamCalls.Load() != 0 || cmdCalls.Load() != 0 {
		t.Fatalf("interactive-only host ran %d stream and %d command calls, want 0", streamCalls.Load(), cmdCalls.Load())
	}
	if got := state.remoteStatsText(session.stats); got != state.messages.StatsCommandRefused {
		t.Fatalf("remoteStatsText = %q, want %q", got, state.messages.StatsCommandRefused)
	}
}

func TestMonitorSingleChannelBannerDoesNotRunExec(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	var streamCalls atomic.Int32
	fake.streamCommand = func(context.Context, string, int, func([]byte) bool) error {
		streamCalls.Add(1)
		return nil
	}
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.serverVersion = "SSH-2.0-BHostSSH_7.0"

	state.Click(hitRemoteStats)
	if session.stats == nil || session.stats.state != remoteStatsCommandRefused {
		t.Fatalf("monitor state = %+v, want remoteStatsCommandRefused", session.stats)
	}
	if streamCalls.Load() != 0 {
		t.Fatalf("single-channel banner ran %d stream calls, want 0", streamCalls.Load())
	}
}

func TestMonitorCommandRefusedShowsBastionGuidance(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	fake.streamCommand = func(context.Context, string, int, func([]byte) bool) error {
		return sshconn.ErrCommandRefused
	}
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return nil, sshconn.ErrCommandRefused
	}

	state.Click(hitRemoteStats)
	waitRemoteStats(t, state, func(view *remoteStatsView) bool {
		return view.state == remoteStatsCommandRefused && view.worker == nil
	})
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if got := state.remoteStatsText(session.stats); got != state.messages.StatsCommandRefused {
		t.Fatalf("remoteStatsText = %q, want %q", got, state.messages.StatsCommandRefused)
	}
}

func TestMonitorJumpServerPseudoAcceptedExecShowsBastionGuidance(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.serverVersion = "SSH-2.0-Go"

	fake.streamCommand = streamReadings("Welcome to JumpServer open source fortress system\n", "Opt> \n")
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		return []byte("Welcome to JumpServer\nOpt> "), nil
	}

	state.Click(hitRemoteStats)
	waitRemoteStats(t, state, func(view *remoteStatsView) bool {
		return view.state == remoteStatsCommandRefused && view.worker == nil
	})
	if got := state.remoteStatsText(session.stats); got != state.messages.StatsCommandRefused {
		t.Fatalf("remoteStatsText = %q, want %q", got, state.messages.StatsCommandRefused)
	}
}

func TestRemoteToolsInteractiveOnlyDoesNotRunExecAndShowsGuidance(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	var cmdCalls atomic.Int32
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		cmdCalls.Add(1)
		return nil, nil
	}

	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.host.InteractiveOnly = true

	state.openRemoteToolsTab(session, remoteContainers, true)
	if state.remote.loading || !state.remote.failed || !state.remote.commandRefused {
		t.Fatalf("unexpected remote state: loading=%v failed=%v commandRefused=%v", state.remote.loading, state.remote.failed, state.remote.commandRefused)
	}
	if state.remote.status != state.messages.Tools.RemoteErrCommandRefused {
		t.Fatalf("remote status = %q, want %q", state.remote.status, state.messages.Tools.RemoteErrCommandRefused)
	}
	if cmdCalls.Load() != 0 {
		t.Fatalf("interactive-only host ran %d commands, want 0", cmdCalls.Load())
	}
}

func TestRemoteToolsJumpServerPseudoAcceptedExecCachesRefusalAcrossTabs(t *testing.T) {
	state, _, fake, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	session.serverVersion = "SSH-2.0-JumpServer"

	var cmdCalls atomic.Int32
	fake.runCommand = func(context.Context, string, int) ([]byte, error) {
		cmdCalls.Add(1)
		// JumpServer KoKo accepts exec, prints its interactive menu and exits 0.
		return []byte("Welcome to JumpServer\n[JMS] Opt> \n"), nil
	}

	state.openRemoteToolsTab(session, remoteContainers, true)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if !state.remote.loading {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if state.remote.loading || !state.remote.failed || !state.remote.commandRefused {
		t.Fatalf("expected cached commandRefused state, got loading=%v failed=%v commandRefused=%v", state.remote.loading, state.remote.failed, state.remote.commandRefused)
	}
	if state.remote.status != state.messages.Tools.RemoteErrCommandRefused {
		t.Fatalf("remote status = %q, want %q", state.remote.status, state.messages.Tools.RemoteErrCommandRefused)
	}
	if strings.Contains(state.remote.status, "motty-container-runtime") || strings.Contains(state.remote.status, "unexpected output") {
		t.Fatalf("remote status leaked raw error: %q", state.remote.status)
	}
	callsAfterFirstTab := cmdCalls.Load()

	// Switching tabs should reuse commandRefused without firing more exec calls.
	state.clickRemoteTools(hitRemoteTabChoice.At(int(remoteCompose)))
	state.clickRemoteTools(hitRemoteTabChoice.At(int(remoteImages)))
	state.clickRemoteTools(hitRemoteTabChoice.At(int(remoteProcesses)))
	if cmdCalls.Load() != callsAfterFirstTab {
		t.Fatalf("switching tabs fired %d extra commands, want 0", cmdCalls.Load()-callsAfterFirstTab)
	}
	if state.remote.status != state.messages.Tools.RemoteErrCommandRefused {
		t.Fatalf("processes tab status = %q, want %q", state.remote.status, state.messages.Tools.RemoteErrCommandRefused)
	}

	// Standard server ErrMalformed is localized rather than raw Go package text.
	if got := state.remoteErrorText(remotetools.ErrMalformed); got != state.messages.Tools.RemoteErrMalformed {
		t.Fatalf("remoteErrorText(ErrMalformed) = %q, want %q", got, state.messages.Tools.RemoteErrMalformed)
	}
}

func TestDashboardExcludesInteractiveOnlyHosts(t *testing.T) {
	sshHost := Host{ID: 1, Protocol: protocolSSH, Address: "server.example", Port: 22, User: "ops"}
	bastion := Host{ID: 2, Protocol: protocolSSH, Address: "jump.example", Port: 2222, User: "ops", InteractiveOnly: true}
	device := Host{ID: 3, Protocol: protocolSSH, Address: "switch.example", Port: 22, User: "admin", DeviceConsole: true}

	if !dashboardHostEligible(sshHost) {
		t.Fatal("regular SSH host should be eligible for dashboard")
	}
	if dashboardHostEligible(bastion) {
		t.Fatal("interactive-only bastion host should not be eligible for dashboard")
	}
	if dashboardHostEligible(device) {
		t.Fatal("device console host should not be eligible for dashboard")
	}

	state, _, fake, _ := liveSession(t)
	var streamCalls atomic.Int32
	fake.streamCommand = func(context.Context, string, int, func([]byte) bool) error {
		streamCalls.Add(1)
		return nil
	}
	source := &dashboardSource{
		session: Session{
			host:  bastion,
			conn:  fake,
			phase: sshconn.PhaseConnected,
		},
		interval: 2,
	}
	state.dashboard.engine.Set(monitoring.Panel{ID: "p1", Hosts: []string{"bastion-1"}, Interval: 2}, true)
	state.startDashboardCollector("bastion-1", source)
	if !source.blocked {
		t.Fatal("interactive-only dashboard source should be marked blocked")
	}
	if streamCalls.Load() != 0 {
		t.Fatalf("interactive-only dashboard source ran %d stream calls, want 0", streamCalls.Load())
	}
	snap, ok := state.dashboard.engine.Read("p1", "bastion-1", 10, 0)
	if !ok || snap.Status != monitoring.Unsupported {
		t.Fatalf("dashboard status = (%v, %v), want (Unsupported, true)", snap.Status, ok)
	}
}
