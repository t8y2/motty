package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func launchWorkspaceWithConnections(t *testing.T, hosts []Host) (*State, layoutcore.WorkspaceID, []Session) {
	t.Helper()
	world, options := newWorld(t)
	state := newTestState(t, options)
	plan := WorkspaceLaunchPlan{Hosts: hosts, Layout: layoutcore.GridSpec(uint8(min(len(hosts), 3)))}
	workspaceID, sessions, err := state.launchWorkspace(plan, "Broadcast")
	if err != nil {
		t.Fatal(err)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for index := range sessions {
		session, _ := state.sessionByIDPointer(sessions[index].ID)
		session.term.live = true
	}
	return state, workspaceID, sessions
}

func TestWorkspaceBroadcastWaitsForEveryAttemptAndTwoShells(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	plan := WorkspaceLaunchPlan{
		Hosts: []Host{
			testWorkspaceHost("web", "web.example.com"),
			testWorkspaceHost("db", "db.example.com"),
		},
		Layout: layoutcore.GridSpec(2),
	}
	workspaceID, sessions, err := state.launchWorkspace(plan, "Broadcast")
	if err != nil {
		t.Fatal(err)
	}

	state.Click(hitBroadcastTab)
	if state.broadcastOn() || state.status != state.messages.Tools.StatusBroadcastWait {
		t.Fatalf("early broadcast = %v, status = %q", state.broadcastTabs, state.status)
	}

	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	first, _ := state.sessionByIDPointer(sessions[0].ID)
	first.term.live = true
	state.Click(hitBroadcastTab)
	if state.broadcastOn() || state.status != state.messages.Tools.StatusBroadcastWait {
		t.Fatalf("shell-wait broadcast = %v, status = %q", state.broadcastTabs, state.status)
	}

	second, _ := state.sessionByIDPointer(sessions[1].ID)
	second.term.live = true
	state.Click(hitBroadcastTab)
	if !state.tabBroadcasting(workspaceID) || state.status == state.messages.Tools.StatusBroadcastWait {
		t.Fatalf("ready broadcast = %v, status = %q", state.broadcastTabs, state.status)
	}
}

func TestWorkspaceBroadcastNeedsTwoConnectedShellsAfterFailuresSettle(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	plan := WorkspaceLaunchPlan{
		Hosts: []Host{
			testWorkspaceHost("web", "web.example.com"),
			testWorkspaceHost("db", "db.example.com"),
			testWorkspaceHost("cache", "cache.example.com"),
		},
		Layout: layoutcore.GridSpec(3),
	}
	workspaceID, sessions, err := state.launchWorkspace(plan, "Broadcast")
	if err != nil {
		t.Fatal(err)
	}
	for index := range world.conns {
		world.conns[index].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for _, index := range []int{0, 1, 2} {
		session, _ := state.sessionByIDPointer(sessions[index].ID)
		if session.term != nil && session.term.shell != nil {
			session.term.live = true
		}
	}
	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = errTestWorkspaceFailure
	})
	world.conns[2].set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseClosed })
	state.Wake()
	if workspaceCanBroadcast(state.workspaceConnectionState(workspaceID)) {
		t.Fatal("one connected shell could broadcast")
	}
	state.Click(hitBroadcastTab)
	if state.broadcastOn() || state.status != state.messages.Tools.StatusBroadcastNeedsTwo {
		t.Fatalf("broadcast = %v, status = %q", state.broadcastTabs, state.status)
	}
}

func TestWorkspaceBroadcastButtonIsDisabledUntilReady(t *testing.T) {
	state, _, sessions := launchWorkspaceWithConnections(t, []Host{
		testWorkspaceHost("web", "web.example.com"),
		testWorkspaceHost("db", "db.example.com"),
	})
	for _, launched := range sessions {
		session, _ := state.sessionByIDPointer(launched.ID)
		session.term.live = false
	}
	if !state.ActivatePane(sessions[0].ID) {
		t.Fatal("activate the first pane")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(&canvas, hitBroadcast); !ok || !hit.Disabled {
		t.Fatalf("broadcast hit = %+v, present=%v", hit, ok)
	}
}

func TestWorkspaceBroadcastSurvivesTabChangeAndClearsOnLeaveAndNewLaunch(t *testing.T) {
	state, workspaceID, sessions := launchWorkspaceWithConnections(t, []Host{
		testWorkspaceHost("web", "web.example.com"),
		testWorkspaceHost("db", "db.example.com"),
	})
	state.Click(hitBroadcastTab)
	if !state.tabBroadcasting(workspaceID) {
		t.Fatalf("broadcast = %v", state.broadcastTabs)
	}

	otherWorkspace, _, err := state.deck.Create("Other")
	if err != nil {
		t.Fatal(err)
	}
	if !state.activateWorkspace(otherWorkspace) || state.broadcastOn() || !state.tabBroadcasting(workspaceID) {
		t.Fatalf("tab change: activeOn=%v broadcast=%v", state.broadcastOn(), state.broadcastTabs)
	}

	if !state.activateWorkspace(workspaceID) {
		t.Fatal("return to workspace")
	}
	if !state.broadcastOn() || !state.tabBroadcasting(workspaceID) {
		t.Fatalf("returning to workspace lost broadcast: activeOn=%v broadcast=%v", state.broadcastOn(), state.broadcastTabs)
	}
	for _, launched := range sessions {
		session, _ := state.sessionByIDPointer(launched.ID)
		session.term.live = true
	}
	state.activeSection = sectionHosts
	state.leaveTerminalSection()
	if state.broadcastOn() || len(state.broadcastTabs) != 0 {
		t.Fatalf("leaving the workspace left broadcast %v", state.broadcastTabs)
	}

	state.activeSection = sectionTerminal
	state.Click(hitBroadcastTab)
	if !state.tabBroadcasting(workspaceID) {
		t.Fatalf("re-enabling broadcast failed: %v", state.broadcastTabs)
	}
	if _, _, err := state.launchWorkspace(WorkspaceLaunchPlan{
		Hosts:  []Host{testWorkspaceHost("api", "api.example.com"), testWorkspaceHost("cache", "cache.example.com")},
		Layout: layoutcore.GridSpec(2),
	}, "New"); err != nil {
		t.Fatal(err)
	}
	if state.broadcastOn() || len(state.broadcastTabs) != 0 {
		t.Fatalf("new workspace inherited broadcast %v", state.broadcastTabs)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d", len(sessions))
	}
}

// Switching from temporary workspace 1 (broadcasting) to temporary workspace 2
// and back must keep workspace 1's broadcast active without leaking input or
// indicators into workspace 2 (issue #2298).
func TestTemporaryWorkspaceBroadcastSurvivesSwitchingBetweenTemporaryWorkspaces(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	ws1 := launchTemporaryWorkspace(t, state, 0, 1)
	ws2 := launchTemporaryWorkspace(t, state, 0, 1)
	for _, conn := range world.conns {
		finishWorkspaceConnection(t, state, conn)
	}
	ws1Panes := state.deck.Panes(ws1, nil)
	ws2Panes := state.deck.Panes(ws2, nil)
	ws1A, _ := state.sessionByIDPointer(uint32(ws1Panes[0].SessionID))
	ws1B, _ := state.sessionByIDPointer(uint32(ws1Panes[1].SessionID))
	ws2A, _ := state.sessionByIDPointer(uint32(ws2Panes[0].SessionID))
	ws2B, _ := state.sessionByIDPointer(uint32(ws2Panes[1].SessionID))
	clearInput := func(sessions ...*Session) {
		for _, session := range sessions {
			shell := session.term.shell.(*fakeShell)
			shell.mu.Lock()
			shell.input = nil
			shell.mu.Unlock()
		}
	}
	clearInput(ws1A, ws1B, ws2A, ws2B)

	size := gfx.Size{Width: 1400, Height: 900}
	wantLabel := fmt.Sprintf(state.messages.WorkspaceHeaderBroadcastingFmt, 2)

	if !state.activateWorkspace(ws1) {
		t.Fatal("activate temporary workspace 1")
	}
	state.Click(hitWorkspaceHeaderBroadcast)
	if !state.tabBroadcasting(ws1) || !state.broadcastOn() {
		t.Fatalf("ws1 broadcast did not start: %v", state.broadcastTabs)
	}
	canvas, texts := paintAt(state, size)
	if !panelHit(t, canvas, hitWorkspaceHeaderBroadcast).Checked || !hasText(texts, wantLabel) {
		t.Fatal("ws1 header does not show active broadcast")
	}

	// Switch to temporary workspace 2: its header is off and typing stays in its active pane.
	if !state.activateWorkspace(ws2) {
		t.Fatal("switch to temporary workspace 2")
	}
	if state.broadcastOn() || state.activeBroadcastLabel() != "" {
		t.Fatalf("ws2 inherited broadcast indicator: on=%v label=%q", state.broadcastOn(), state.activeBroadcastLabel())
	}
	canvas, texts = paintAt(state, size)
	if panelHit(t, canvas, hitWorkspaceHeaderBroadcast).Checked || hasText(texts, wantLabel) {
		t.Fatal("ws2 header showed ws1's broadcast")
	}
	state.typed(ws2A, []byte("only-ws2\r"))
	if got := ws2A.term.shell.(*fakeShell).typed(); got != "only-ws2\r" {
		t.Fatalf("ws2A received %q", got)
	}
	if got := ws2B.term.shell.(*fakeShell).typed(); got != "" {
		t.Fatalf("ws2B received unexpected broadcast %q", got)
	}
	if ws1A.term.shell.(*fakeShell).typed() != "" || ws1B.term.shell.(*fakeShell).typed() != "" {
		t.Fatal("typing in ws2 leaked into ws1")
	}

	// Switch back to temporary workspace 1: broadcast is still active and delivers to both panes.
	if !state.activateWorkspace(ws1) {
		t.Fatal("return to temporary workspace 1")
	}
	if !state.broadcastOn() || !state.tabBroadcasting(ws1) || state.activeBroadcastLabel() != wantLabel {
		t.Fatalf("ws1 lost broadcast after switching back: on=%v tabs=%v label=%q",
			state.broadcastOn(), state.broadcastTabs, state.activeBroadcastLabel())
	}
	canvas, texts = paintAt(state, size)
	if !panelHit(t, canvas, hitWorkspaceHeaderBroadcast).Checked || !hasText(texts, wantLabel) {
		t.Fatal("ws1 header did not restore active broadcast state")
	}
	state.typed(ws1A, []byte("both-ws1\r"))
	if ws1A.term.shell.(*fakeShell).typed() != "both-ws1\r" || ws1B.term.shell.(*fakeShell).typed() != "both-ws1\r" {
		t.Fatalf("ws1 broadcast after returning: A=%q B=%q",
			ws1A.term.shell.(*fakeShell).typed(), ws1B.term.shell.(*fakeShell).typed())
	}
	if ws2B.term.shell.(*fakeShell).typed() != "" {
		t.Fatal("ws1 broadcast leaked into ws2")
	}

	// Independent broadcasts in both workspaces keep working and stop independently.
	clearInput(ws1A, ws1B, ws2A, ws2B)
	if !state.activateWorkspace(ws2) {
		t.Fatal("activate ws2 to enable its own broadcast")
	}
	state.Click(hitWorkspaceHeaderBroadcast)
	if !state.tabBroadcasting(ws1) || !state.tabBroadcasting(ws2) {
		t.Fatalf("expected both workspaces broadcasting: %v", state.broadcastTabs)
	}
	state.typed(ws2A, []byte("ws2-sync\r"))
	if ws2A.term.shell.(*fakeShell).typed() != "ws2-sync\r" || ws2B.term.shell.(*fakeShell).typed() != "ws2-sync\r" {
		t.Fatalf("ws2 broadcast failed: A=%q B=%q",
			ws2A.term.shell.(*fakeShell).typed(), ws2B.term.shell.(*fakeShell).typed())
	}
	if ws1A.term.shell.(*fakeShell).typed() != "" || ws1B.term.shell.(*fakeShell).typed() != "" {
		t.Fatal("ws2 broadcast leaked into ws1")
	}

	if !state.activateWorkspace(ws1) {
		t.Fatal("return to ws1 to stop its broadcast")
	}
	state.Click(hitWorkspaceHeaderBroadcast)
	if state.tabBroadcasting(ws1) || !state.tabBroadcasting(ws2) {
		t.Fatalf("stopping ws1 should keep ws2 broadcasting: %v", state.broadcastTabs)
	}
}

func TestWorkspaceBroadcastIsUnaffectedByAnotherWorkspacesDisconnect(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)

	ws1 := launchTemporaryWorkspace(t, state, 0, 1)
	ws2 := launchTemporaryWorkspace(t, state, 0, 1)
	for _, conn := range world.conns {
		finishWorkspaceConnection(t, state, conn)
	}
	if !state.activateWorkspace(ws1) {
		t.Fatal("activate ws1")
	}
	state.Click(hitWorkspaceHeaderBroadcast)
	if !state.tabBroadcasting(ws1) {
		t.Fatal("ws1 broadcast did not start")
	}
	// Disconnect a connection belonging to ws2 (conns[2] belongs to ws2).
	world.conns[2].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()
	if !state.tabBroadcasting(ws1) || !state.broadcastOn() {
		t.Fatalf("ws2 disconnect cleared ws1 broadcast: %v", state.broadcastTabs)
	}
	if state.tabBroadcasting(ws2) {
		t.Fatalf("ws2 should not be broadcasting: %v", state.broadcastTabs)
	}
}

func TestWorkspaceBroadcastClearsWhenAPaneReconnects(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	workspaceID, sessions, err := state.launchWorkspace(WorkspaceLaunchPlan{
		Hosts:  []Host{testWorkspaceHost("web", "web.example.com"), testWorkspaceHost("db", "db.example.com")},
		Layout: layoutcore.GridSpec(2),
	}, "Reconnect")
	if err != nil {
		t.Fatal(err)
	}
	for _, connection := range world.conns {
		connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for _, launched := range sessions {
		session, _ := state.sessionByIDPointer(launched.ID)
		session.term.live = true
	}
	state.Click(hitBroadcastTab)
	if !state.tabBroadcasting(workspaceID) {
		t.Fatalf("broadcast = %v", state.broadcastTabs)
	}
	reconnected, _ := state.sessionByIDPointer(sessions[0].ID)
	state.reconnect(reconnected)
	if state.broadcastOn() || state.tabBroadcasting(workspaceID) {
		t.Fatalf("reconnect left broadcast %v", state.broadcastTabs)
	}
}

func TestWorkspaceBroadcastSkipsAFailedShellAndStopsOnReconnect(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	workspaceID, sessions, err := state.launchWorkspace(WorkspaceLaunchPlan{
		Hosts: []Host{
			testWorkspaceHost("web", "web.example.com"),
			testWorkspaceHost("db", "db.example.com"),
			testWorkspaceHost("cache", "cache.example.com"),
		},
		Layout: layoutcore.GridSpec(3),
	}, "Filtered")
	if err != nil {
		t.Fatal(err)
	}
	for _, connection := range world.conns {
		connection.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	}
	state.Wake()
	for _, launched := range sessions[:2] {
		session, _ := state.sessionByIDPointer(launched.ID)
		session.term.live = true
	}
	world.conns[2].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseFailed
		status.Err = errTestWorkspaceFailure
	})
	state.Wake()
	state.Click(hitBroadcastTab)
	if !state.tabBroadcasting(workspaceID) {
		t.Fatalf("broadcast = %v", state.broadcastTabs)
	}
	source, _ := state.sessionByIDPointer(sessions[0].ID)
	firstPeers, _ := state.sessionByIDPointer(sessions[1].ID)
	firstPeers.term.shell.(*fakeShell).mu.Lock()
	firstPeers.term.shell.(*fakeShell).input = nil
	firstPeers.term.shell.(*fakeShell).mu.Unlock()
	state.typed(source, []byte("uptime\r"))
	if got := firstPeers.term.shell.(*fakeShell).typed(); got != "uptime\r" {
		t.Fatalf("connected peer received %q", got)
	}

	world.conns[1].set(func(status *sshconn.Status) {
		status.Phase = sshconn.PhaseClosed
		status.Err = sshconn.ErrDisconnected
	})
	state.Wake()
	if state.broadcastOn() || state.tabBroadcasting(workspaceID) {
		t.Fatalf("a reconnect left broadcast %v", state.broadcastTabs)
	}
}

var errTestWorkspaceFailure = workspaceTestError("workspace test failure")

type workspaceTestError string

func (err workspaceTestError) Error() string { return string(err) }
