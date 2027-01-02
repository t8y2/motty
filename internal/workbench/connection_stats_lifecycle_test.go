package workbench

import (
	"testing"

	layoutcore "motty/internal/workspace"
)

func TestConnectionStatsWorkerOutlivesTheSidePanel(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	state.connectionStats = true
	state.openMonitor(state.deck.ActiveWorkspace())
	state.ensureMonitor(session)
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("the terminal bar did not start the monitor worker")
	}

	state.clickMonitor(hitMonitorPause)
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("pausing the side panel stopped the visible terminal bar")
	}

	state.setConnectionStats(false)
	if session.stats == nil {
		t.Fatal("turning the bar off discarded the open paused monitor view")
	}
	if session.stats.worker != nil || session.stats.panel.worker != nil {
		t.Fatal("workers kept running after both the bar and paused monitor released them")
	}

	state.clickMonitor(hitMonitorPause)
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("resuming the monitor did not restart its worker")
	}
}

// Changing the interval while the side panel is paused closes its CPU worker.
// If the terminal bar is still visible, the worker must be recreated for it.
func TestConnectionStatsIntervalChangeKeepsTheBarSamplingWhilePaused(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	state.connectionStats = true
	state.openMonitor(state.deck.ActiveWorkspace())
	state.ensureMonitor(session)
	state.clickMonitor(hitMonitorPause)
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("pausing the side panel stopped the terminal bar before the interval change")
	}

	state.monitorMenuSession = session.ID
	state.clickMonitor(hitMonitorEvery5)
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("changing the interval while paused left the visible terminal bar without a worker")
	}
	if session.stats.panel.interval != 5 {
		t.Fatalf("monitor interval = %d, want 5", session.stats.panel.interval)
	}
}

// Split panes deliberately use their title/status bar instead of the connection
// bar. No sampler should remain alive solely for metrics nobody renders.
func TestConnectionStatsStopsSamplingWhenTheWorkspaceSplits(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	state.connectionStats = true
	state.applyConnectionStats()
	if session.stats == nil || session.stats.worker == nil {
		t.Fatal("the single terminal bar did not start sampling")
	}
	if !state.splitActivePane(layoutcore.Horizontal) {
		t.Fatal("could not split the workspace")
	}
	if !state.paneInSplit(session.ID) {
		t.Fatal("the original session is not in the split workspace")
	}
	state.Wake()
	if state.connectionStatsBarShown(session) {
		t.Fatal("a split pane still reports that its hidden connection bar needs samples")
	}
	if session.stats != nil {
		t.Fatal("the split pane kept sampling without a terminal bar or side monitor")
	}
}

func TestConnectionStatsSettingPersistsAndSyncs(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.setConnectionStats(true)
	if !state.snapshot().ConnectionStats {
		t.Fatal("snapshot omitted the connection statistics setting")
	}
	if !syncedSettings["connection_stats"] {
		t.Fatal("connection statistics is missing from synced settings")
	}
	state.Close()

	again := newTestState(t, options)
	t.Cleanup(again.Close)
	if !again.connectionStats {
		t.Fatal("connection statistics did not survive a restart")
	}
}

func TestConnectionStatsSettingControlsTheMonitor(t *testing.T) {
	state, _ := panelState(t, nil)
	session := &state.sessions[0]
	before, _ := state.terminalChromeForSession(session.ID)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.Click(hitSettingsConnectionStatsToggle)
	if !state.connectionStats {
		t.Fatal("the setting did not turn on")
	}
	if session.stats == nil || session.stats.worker == nil {
		t.Fatalf("turning the setting on started no monitor: %+v", session.stats)
	}
	withBar, _ := state.terminalChromeForSession(session.ID)
	if withBar.top != before.top+infoBarHeight {
		t.Fatalf("resource bar chrome = %.0f, want %.0f", withBar.top, before.top+infoBarHeight)
	}
	state.Click(hitSettingsConnectionStatsToggle)
	if state.connectionStats {
		t.Fatal("the setting did not turn off")
	}
	if session.stats != nil {
		t.Fatal("turning the setting off kept an unused sampler alive")
	}
	withoutBar, _ := state.terminalChromeForSession(session.ID)
	if withoutBar.top != before.top {
		t.Fatalf("turning the resource bar off left chrome at %.0f, want %.0f", withoutBar.top, before.top)
	}
}
