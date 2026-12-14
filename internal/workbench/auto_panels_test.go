package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

func TestAutoPanelSettingsDefaultOffPersistAndSearch(t *testing.T) {
	state, _, _, _ := openTestSFTP(t)
	if state.aiPanelAutoOpen || state.notesPanelAutoOpen || state.monitorPanelAutoOpen {
		t.Fatal("side panel auto-open switches must default off")
	}
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsFiles)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 1100})
	for _, id := range []gfx.ID{hitSettingsAIPanelAutoOpen, hitSettingsNotesPanelAutoOpen, hitSettingsMonitorPanelAutoOpen} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Fatal("missing auto panel setting", id)
		}
		state.Click(id)
	}
	saved, _, err := loadState(state.options.StatePath)
	if err != nil || !saved.AIPanelAutoOpen || !saved.NotesPanelAutoOpen || !saved.MonitorPanelAutoOpen {
		t.Fatalf("auto panel settings were not saved: %+v, %v", saved, err)
	}
	restored := newTestState(t, state.options)
	if !restored.aiPanelAutoOpen || !restored.notesPanelAutoOpen || !restored.monitorPanelAutoOpen {
		t.Fatal("auto panel settings were not restored")
	}
	for _, language := range []i18n.Language{i18n.Chinese, i18n.English} {
		state.setLanguage(language)
		for _, label := range []string{state.messages.Tools.FilesAIPanelAutoOpen, state.messages.Tools.FilesNotesPanelAutoOpen, state.messages.Tools.FilesMonitorPanelAutoOpen} {
			app.TextEvent{Kind: app.TextCommandEvent, Command: app.TextSelectAll}.Apply(&state.settings.search)
			searchSettings(t, state, label)
			found := false
			for _, row := range state.settings.results[:state.settings.count] {
				if row.category == settingsFiles && row.label == label {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("auto panel setting is missing from search", label)
			}
		}
	}
}

func connectLiveAutoPanelSession(t *testing.T, state *State, world *world, host Host) *Session {
	t.Helper()
	dials := len(world.conns)
	session := state.newHostSession(host)
	if session == nil || len(world.conns) != dials+1 {
		t.Fatal("the session was not created and dialed")
	}
	fake := world.conns[len(world.conns)-1]
	fake.set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseConnected
		status.ServerVersion = "SSH-2.0-Test"
		status.Method = "password"
	})
	state.Wake()
	shell := fake.shell(t)
	shell.say("\x1b[0m")
	state.Wake()
	return session
}

func TestAutoPanelsOpenOnNewSession(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.aiPanelAutoOpen, state.notesPanelAutoOpen, state.monitorPanelAutoOpen = true, true, true
	session := connectLiveAutoPanelSession(t, state, world, state.hosts[0])
	workspace := state.deck.ActiveWorkspace()
	context, _ := state.deck.Context(workspace)
	if !state.aiPanelVisible() || !state.notesPanelOpenFor(workspace) || !context.MonitorOpen {
		t.Fatalf("enabled panels did not open: ai=%v notes=%v monitor=%v", state.aiPanelVisible(), state.notesPanelOpenFor(workspace), context.MonitorOpen)
	}
	if !state.monitorOffered(session) {
		t.Fatal("monitor opened before the session was connected and live")
	}
	state.setAIPanelOpen(false)
	second := connectLiveAutoPanelSession(t, state, world, state.hosts[1])
	secondWorkspace := state.deck.ActiveWorkspace()
	secondContext, _ := state.deck.Context(secondWorkspace)
	if state.aiPanelVisible() {
		t.Fatal("a second workspace reopened the global assistant panel")
	}
	if !state.notesPanelOpenFor(secondWorkspace) || !secondContext.MonitorOpen || second.ID == session.ID {
		t.Fatal("the second workspace did not open its own workspace panels")
	}
}

func TestAutoPanelsDoNotReopenOnRestore(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.aiPanelAutoOpen, state.notesPanelAutoOpen, state.monitorPanelAutoOpen = true, true, true
	connectLiveAutoPanelSession(t, state, world, state.hosts[0])
	workspace := state.deck.ActiveWorkspace()
	state.setAIPanelOpen(false)
	state.closeNoteSidebar(workspace)
	state.closeMonitor()
	state.save()
	restored := newTestState(t, state.options)
	restoredWorkspace := restored.deck.ActiveWorkspace()
	context, _ := restored.deck.Context(restoredWorkspace)
	if restored.aiPanelVisible() || restored.notesPanelOpenFor(restoredWorkspace) || context.MonitorOpen {
		t.Fatalf("restore reopened closed panels: ai=%v notes=%v monitor=%v", restored.aiPanelVisible(), restored.notesPanelOpenFor(restoredWorkspace), context.MonitorOpen)
	}
	if !restored.aiPanelAutoOpen || !restored.notesPanelAutoOpen || !restored.monitorPanelAutoOpen {
		t.Fatal("restore lost the auto panel switches")
	}
}

func TestAutoPanelsKeepMonitorOverAssistantWhenSpaceIsTight(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.viewport = gfx.Size{Width: 1200, Height: 800}
	state.aiPanelAutoOpen, state.monitorPanelAutoOpen = true, true
	connectLiveAutoPanelSession(t, state, world, state.hosts[0])
	workspace := state.deck.ActiveWorkspace()
	if state.monitorAndAICanCoexist(workspace, state.viewport) {
		t.Fatal("the test window is wide enough to dock both panels")
	}
	if !state.monitorShown(workspace) || state.aiPanelVisible() {
		t.Fatalf("tight space kept assistant=%v monitor=%v", state.aiPanelVisible(), state.monitorShown(workspace))
	}
}

func TestOldStateWithoutAutoPanelSettingsLoadsWithThemOff(t *testing.T) {
	_, options := newWorld(t)
	if err := saveState(options.StatePath, savedState{
		Hosts:             sampleHosts,
		SFTPPanelAutoOpen: true,
		Toolbars:          &savedToolbars{Window: toolbarDefaults[toolbarWindow]},
	}); err != nil {
		t.Fatal(err)
	}
	state := newTestState(t, options)
	if state.aiPanelAutoOpen || state.notesPanelAutoOpen || state.monitorPanelAutoOpen {
		t.Fatal("old state loaded new auto panel switches as on")
	}
	if !state.sftpPanelAutoOpen {
		t.Fatal("old state lost unrelated panel setting")
	}
}
