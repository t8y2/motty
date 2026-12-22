package workbench

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
	layoutcore "motty/internal/workspace"
)

// unfoldConnectPicker opens every group of the picker's host tree, which
// starts folded, so the open picker lists each host it offers.
func unfoldConnectPicker(state *State) {
	for _, group := range state.hostGroups {
		state.foldConnectGroup(connectPickerTreeGroupKey(group.Name), true)
	}
}

// switchPickerRow is the visible row of the open picker that chooses target.
func switchPickerRow(t *testing.T, state *State, target gfx.ID) int {
	t.Helper()
	unfoldConnectPicker(state)
	for visible, entry := range state.commandPalette.visible {
		if state.commandPalette.entries[entry].target == target {
			return visible
		}
	}
	t.Fatalf("picker has no row for %v", target)
	return -1
}

// tabbedWorkspace opens a workspace of the given hosts shown as tabs.
func tabbedWorkspace(t *testing.T, hosts ...int) (*State, layoutcore.WorkspaceID) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	id := launchTemporaryWorkspace(t, state, hosts...)
	state.managedWorkspaceLayouts[id] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutTabs}
	state.refreshWorkspaceViews()
	return state, id
}

func TestSwitchConnectionReplacesTheSessionInItsPane(t *testing.T) {
	state, world, oldConn, _ := liveSession(t)
	oldID := state.activeSessionID
	workspaceID, paneID, ok := state.deck.PaneForSession(layoutcore.SessionID(oldID))
	if !ok {
		t.Fatal("live terminal has no pane")
	}
	state.closeConfirmOff = true
	state.Click(hitSwitchConnection)
	if state.modal != modalCommandPalette || state.commandPalette.switchSession != oldID {
		t.Fatalf("toolbar button did not open the picker for the terminal: modal=%v switch=%d", state.modal, state.commandPalette.switchSession)
	}
	if title, _, _ := state.commandPaletteTexts(); title != state.messages.SwitchConnection {
		t.Fatalf("picker title = %q, want %q", title, state.messages.SwitchConnection)
	}
	state.Click(hitCommandPaletteDismiss)
	if state.modal != modalNone || state.commandPalette.switchSession != 0 || state.activeSessionID != oldID {
		t.Fatal("dismissing the picker changed the terminal")
	}
	state.Click(hitSwitchConnection)
	target := state.hosts[1]
	before := len(world.conns)
	state.Click(hitCommandPaletteItems.At(switchPickerRow(t, state, hitConnectPickList.At(int(target.ID)))))
	if state.modal != modalNone || len(world.conns) != before+1 {
		t.Fatalf("choosing a host dialed %d connections, want one", len(world.conns)-before)
	}
	if _, ok := state.sessionByIDPointer(oldID); ok || oldConn.canceled != 1 {
		t.Fatalf("old session still open or its connection canceled %d times", oldConn.canceled)
	}
	pane, ok := state.deck.Pane(workspaceID, paneID)
	if !ok || pane.SessionID == 0 {
		t.Fatal("the pane did not keep its place for the new session")
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok || session.HostID != target.ID || state.activeSessionID != session.ID {
		t.Fatalf("pane holds %+v, want the active session on %q", session, target.Label)
	}
}

func TestSwitchConnectionKeepsTheOtherPanesAndTheSplit(t *testing.T) {
	state := threeVisiblePaneState(t)
	workspaceID := state.deck.ActiveWorkspace()
	before := state.deck.Panes(workspaceID, nil)
	layout, _ := state.deck.Layout(workspaceID)
	spec := layout.Spec()
	first := uint32(before[0].SessionID)
	state.closeConfirmOff = true
	state.chooseSwitchConnection(first, hitConnectPickList.At(int(state.hosts[1].ID)))
	after := state.deck.Panes(workspaceID, nil)
	if len(after) != len(before) {
		t.Fatalf("switch changed the split from %d panes to %d", len(before), len(after))
	}
	for index := range after {
		if after[index].ID != before[index].ID {
			t.Fatalf("pane order changed: %+v -> %+v", before, after)
		}
		if index > 0 && after[index].SessionID != before[index].SessionID {
			t.Fatalf("switching the first pane replaced pane %d too", index)
		}
	}
	if after[0].SessionID == 0 || uint32(after[0].SessionID) == first {
		t.Fatal("the first pane was not given a new session")
	}
	if layout, _ := state.deck.Layout(workspaceID); !reflect.DeepEqual(layout.Spec(), spec) {
		t.Fatalf("layout changed: %+v -> %+v", spec, layout.Spec())
	}
}

func TestPaneBarSwitchButtonTargetsItsOwnConnection(t *testing.T) {
	state := threeVisiblePaneState(t)
	background := state.sessions[0].ID
	active := state.activeSessionID
	if background == active {
		t.Fatal("fixture left no background pane")
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), true)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	switchHit := panelHit(t, canvas, hitPaneSwitchConnectionList.At(int(background)))
	panelHit(t, canvas, hitPaneSwitchConnectionList.At(int(active)))
	pause := panelHit(t, canvas, hitPaneBroadcastPauseList.At(int(background)))
	closing := panelHit(t, canvas, hitPaneBarCloseList.At(int(background)))
	if rectsOverlap(switchHit.Bounds, pause.Bounds) || rectsOverlap(switchHit.Bounds, closing.Bounds) {
		t.Fatalf("switch button %v overlaps the broadcast pause %v or close %v", switchHit.Bounds, pause.Bounds, closing.Bounds)
	}
	state.setTabBroadcast(state.deck.ActiveWorkspace(), false)
	state.Click(hitPaneSwitchConnectionList.At(int(background)))
	if state.commandPalette.switchSession != background || state.activeSessionID != active {
		t.Fatalf("background pane's button chose session %d (active %d), want %d", state.commandPalette.switchSession, state.activeSessionID, background)
	}
}

// pressPainted presses the middle of a painted control the way a pointer
// would: through whatever hit is on top there, which must be id itself.
func pressPainted(t *testing.T, state *State, canvas *gfx.Canvas, id gfx.ID) {
	t.Helper()
	bounds := panelHit(t, canvas, id).Bounds
	x, y := bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2
	hits := canvas.Hits()
	for i := len(hits) - 1; i >= 0; i-- {
		hit := hits[i]
		if hit.Block || hit.ID == (gfx.ID{}) || x < hit.Bounds.X || y < hit.Bounds.Y ||
			x >= hit.Bounds.X+hit.Bounds.Width || y >= hit.Bounds.Y+hit.Bounds.Height {
			continue
		}
		if hit.ID != id {
			t.Fatalf("pressing %v reaches %v", id, hit.ID)
		}
		state.Click(hit.ID)
		return
	}
	t.Fatalf("nothing to press at %v", id)
}

func TestPaneTabSwitchButtonsTargetTheirSessions(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	panes := state.deck.Panes(id, nil)
	first, second := uint32(panes[0].SessionID), uint32(panes[1].SessionID)
	state.activatePane(id, panes[0].ID)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	panelHit(t, canvas, hitPaneTabSwitchConnectionList.At(int(first)))
	pressPainted(t, state, canvas, hitPaneTabSwitchConnectionList.At(int(second)))
	if state.commandPalette.switchSession != second || state.activeSessionID != first {
		t.Fatalf("pane tab button chose session %d (active %d), want %d with the first tab kept", state.commandPalette.switchSession, state.activeSessionID, second)
	}
	state.closeCommandPalette()
	state.togglePaneMaximized(0)
	canvas, _ = paintAt(state, gfx.Size{Width: 1400, Height: 900})
	panelHit(t, canvas, hitFocusTabSwitchConnectionList.At(int(first)))
	pressPainted(t, state, canvas, hitFocusTabSwitchConnectionList.At(int(second)))
	if state.commandPalette.switchSession != second || state.activeSessionID != first {
		t.Fatalf("maximized tab button chose session %d (active %d), want %d with the first tab kept", state.commandPalette.switchSession, state.activeSessionID, second)
	}
}

func TestPaneTabSwitchTargetsTheFrontPaneOfASplitTab(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	openHostInSplit(t, state, 3, layoutcore.Horizontal)
	state.refreshWorkspaceViews()
	if len(state.workspacePaneTabIndices) != 2 {
		t.Fatalf("split inside a tab gave %d tabs, want 2", len(state.workspacePaneTabIndices))
	}
	front := state.activeSessionID
	if front == uint32(panes[0].SessionID) || front == uint32(panes[1].SessionID) {
		t.Fatal("the split did not put a new pane in front of the first tab")
	}
	state.activatePane(id, panes[1].ID)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	pressPainted(t, state, canvas, hitPaneTabSwitchConnectionList.At(int(front)))
	if state.commandPalette.switchSession != front {
		t.Fatalf("the split tab's button chose session %d, want its front pane's %d", state.commandPalette.switchSession, front)
	}
}

func TestPaneTabsRoveLikeATabStrip(t *testing.T) {
	state, id := tabbedWorkspace(t, 0, 1)
	panes := state.deck.Panes(id, nil)
	state.activatePane(id, panes[0].ID)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	if panelHit(t, canvas, hitWorkspacePaneTabs.At(0)).SkipTab || !panelHit(t, canvas, hitWorkspacePaneTabs.At(1)).SkipTab {
		t.Fatal("only the chosen tab should be a Tab stop")
	}
	if !panelHit(t, canvas, hitPaneTabSwitchConnectionList.At(int(panes[1].SessionID))).SkipTab {
		t.Fatal("an unchosen tab's switch button should not be a Tab stop")
	}
	pressPainted(t, state, canvas, hitWorkspacePaneTabs.At(1))
	if state.deck.ActivePane(id) != panes[1].ID {
		t.Fatal("pressing the second tab did not choose it")
	}
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyHome, Target: hitWorkspacePaneTabs.At(1)})
	if !result.Handled || result.Focus != hitWorkspacePaneTabs.At(0) || result.Activate != hitWorkspacePaneTabs.At(0) {
		t.Fatalf("Home did not move to and choose the first tab: %+v", result)
	}
	state.Click(result.Activate)
	if state.deck.ActivePane(id) != panes[0].ID {
		t.Fatal("activating the first tab did not choose it")
	}
}

func TestSwitchConnectionAsksBeforeReplacingARunningSession(t *testing.T) {
	state, world, _, _ := liveSession(t)
	oldID := state.activeSessionID
	target := hitConnectPickList.At(int(state.hosts[1].ID))
	before := len(world.conns)
	state.chooseSwitchConnection(oldID, target)
	if state.modal != modalCloseTabs || state.tabsClose.switchTo == nil {
		t.Fatal("switch did not ask before closing the running session")
	}
	state.Click(hitTabsCloseCancel)
	if _, ok := state.sessionByIDPointer(oldID); !ok || state.modal != modalNone || len(world.conns) != before || state.tabsClose.switchTo != nil {
		t.Fatal("cancel did not keep the running session")
	}
	state.chooseSwitchConnection(oldID, target)
	state.Click(hitTabsCloseConfirm)
	if _, ok := state.sessionByIDPointer(oldID); ok || len(world.conns) != before+1 {
		t.Fatal("confirming did not switch the session")
	}
	if len(state.deck.Panes(state.deck.ActiveWorkspace(), nil)) != 1 {
		t.Fatal("confirming closed the pane instead of switching it")
	}
	if focus := state.activeTerminalFocusHit(); focus.IsZero() || state.pendingFocus != focus {
		t.Fatalf("after confirming, the keyboard goes to %v, want the new terminal %v", state.pendingFocus, focus)
	}
}

func TestSwitchConnectionReturnsTheKeyboardToTheTerminal(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.closeConfirmOff = true
	state.Click(hitSwitchConnection)
	state.commandPalette.selected = switchPickerRow(t, state, hitConnectPickList.At(int(state.hosts[1].ID)))
	result := state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if focus := state.activeTerminalFocusHit(); !result.Handled || focus.IsZero() || result.Focus != focus {
		t.Fatalf("choosing with Enter focused %v, want the new terminal %v", result.Focus, focus)
	}
}

func TestSwitchConnectionKeepsTheShellChosenWhileAsking(t *testing.T) {
	state, _, _, _ := liveSession(t)
	closeShells(t, state)
	state.localShellMenu.choices = []localshell.Choice{{Name: "Sh", Path: "/bin/sh"}}
	state.chooseSwitchConnection(state.activeSessionID, hitConnectPickShells.At(0))
	if state.modal != modalCloseTabs {
		t.Fatal("switch did not ask before closing the running session")
	}
	// The shell list is read again while the question is open.
	state.localShellMenu.choices = []localshell.Choice{{Name: "Other", Path: "/bin/false"}, {Name: "Sh", Path: "/bin/sh"}}
	state.Click(hitTabsCloseConfirm)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.isLocal() || session.host.localShell != "/bin/sh" {
		t.Fatalf("switched to %+v, want the shell chosen before the list changed", session)
	}
}

func TestSwitchSessionDoesNotOutliveThePicker(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.Click(hitSwitchConnection)
	if !state.commandPalette.switching() {
		t.Fatal("the switch picker did not open")
	}
	// A path that leaves the palette without closing it, then the snippet
	// picker reusing the palette.
	state.modal = modalNone
	state.openSnippetPicker()
	if state.commandPalette.switching() || state.commandPalette.switchSession != 0 {
		t.Fatal("the snippet picker still chooses a replacement connection")
	}
	state.commandPalette.connect, state.commandPalette.switchSession = false, state.activeSessionID
	if state.commandPalette.switching() {
		t.Fatal("a palette that is not the connect picker reports switching")
	}
}

func TestSwitchConnectionLeavesWebHostsOut(t *testing.T) {
	for _, recent := range []bool{false, true} {
		state, _, _, _ := liveSession(t)
		state.recentConnectSort = recent
		oldID := state.activeSessionID
		web := addStreamHost(state, Host{Label: "Panel", Address: "https://panel.example.com", Protocol: protocolWeb})
		state.closeConfirmOff = true
		state.Click(hitSwitchConnection)
		for _, entry := range state.commandPalette.entries {
			if entry.target == hitConnectPickList.At(int(web.ID)) {
				t.Fatalf("recent=%v: a web host is offered to replace a terminal", recent)
			}
		}
		state.closeCommandPalette()
		state.openConnectPicker()
		found := false
		for _, entry := range state.commandPalette.entries {
			found = found || entry.target == hitConnectPickList.At(int(web.ID))
		}
		if !found {
			t.Fatalf("recent=%v: the new-tab picker lost the web host", recent)
		}
		state.closeCommandPalette()
		state.chooseSwitchConnection(oldID, hitConnectPickList.At(int(web.ID)))
		if _, ok := state.sessionByIDPointer(oldID); !ok {
			t.Fatal("choosing a web host closed the terminal")
		}
	}
}

func TestSwitchConnectionPickerOffersNoTypedConnection(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.Click(hitSwitchConnection)
	typeInto(state, hitCommandPaletteSearch, "10.0.0.9")
	state.refreshCommandPalette()
	for _, index := range state.commandPalette.visible {
		if state.commandPalette.entries[index].quickConnect != nil {
			t.Fatal("the switch picker offers a typed address")
		}
	}
}

func TestSwitchConnectionNamesAnUnnamedTabAfterTheNewHost(t *testing.T) {
	state, _, _, _ := liveSession(t)
	id := state.deck.ActiveWorkspace()
	state.closeConfirmOff = true
	state.chooseSwitchConnection(state.activeSessionID, hitConnectPickList.At(int(state.hosts[1].ID)))
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		t.Fatal("no session after the switch")
	}
	if got := state.workspaceTitle(id); got != session.Title {
		t.Fatalf("tab reads %q, want the new host %q", got, session.Title)
	}
}

func TestSwitchConnectionKeepsATabNameTheUserSet(t *testing.T) {
	state, _, _, _ := liveSession(t)
	id := state.deck.ActiveWorkspace()
	if err := state.deck.Rename(id, "Deploys"); err != nil {
		t.Fatal(err)
	}
	if err := state.deck.SetNamed(id, true); err != nil {
		t.Fatal(err)
	}
	state.rebuildTabOptions()
	state.closeConfirmOff = true
	state.chooseSwitchConnection(state.activeSessionID, hitConnectPickList.At(int(state.hosts[1].ID)))
	if got := state.workspaceTitle(id); got != "Deploys" {
		t.Fatalf("tab reads %q, want the user's name", got)
	}
}

func TestSwitchConnectionKeepsALockedTab(t *testing.T) {
	state, _, _, _ := liveSession(t)
	id := state.deck.ActiveWorkspace()
	if err := state.deck.SetLocked(id, true); err != nil {
		t.Fatal(err)
	}
	oldID := state.activeSessionID
	state.closeConfirmOff = true
	state.chooseSwitchConnection(oldID, hitConnectPickList.At(int(state.hosts[1].ID)))
	if state.modal != modalNone {
		t.Fatalf("switching a locked tab's terminal asked to close the tab: modal=%v", state.modal)
	}
	if _, ok := state.sessionByIDPointer(oldID); ok || state.deck.ActiveWorkspace() != id || !state.deck.Locked(id) {
		t.Fatal("the locked tab did not keep its place with the new session")
	}
}

// pickerTargets reports whether the open picker lists any saved host and
// whether it lists the Local Terminal row.
func pickerTargets(state *State) (hosts, local bool) {
	for _, entry := range state.commandPalette.entries {
		hosts = hosts || entry.target.Scope() == hitConnectPickList
		local = local || entry.target == hitConnectPickLocal
	}
	return hosts, local
}

func TestSwitchConnectionReachesNoHostInATerminalOnlyWindow(t *testing.T) {
	for _, elevated := range []bool{false, true} {
		state, world, _, _ := liveSession(t)
		state.elevated = elevated
		state.setTerminalOnly(true)
		state.activeSection = sectionTerminal
		oldID := state.activeSessionID
		state.openSwitchConnectionPicker(oldID)
		if hosts, local := pickerTargets(state); hosts || !local {
			t.Fatalf("elevated=%v: picker lists hosts=%v, local terminal=%v; want only local", elevated, hosts, local)
		}
		state.closeCommandPalette()
		state.closeConfirmOff = true
		host := state.hosts[1]
		before := len(world.conns)
		state.chooseSwitchConnection(oldID, hitConnectPickList.At(int(host.ID)))
		state.switchConnection(oldID, connectionChoice{host: host.ID})
		if _, ok := state.sessionByIDPointer(oldID); !ok || len(world.conns) != before {
			t.Fatalf("elevated=%v: a host replaced the terminal (dials %d)", elevated, len(world.conns)-before)
		}
	}
}

func TestSwitchConnectionListsHostsInANormalWindow(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.openSwitchConnectionPicker(state.activeSessionID)
	if hosts, local := pickerTargets(state); !hosts || !local {
		t.Fatalf("picker lists hosts=%v, local terminal=%v; want both", hosts, local)
	}
}

func TestSwitchConnectionPickerShowsNoGroupCount(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.recentConnectSort = false
	addStreamHost(state, Host{Label: "Box", Group: "Mixed", Address: "box.example.com", Protocol: protocolSSH})
	addStreamHost(state, Host{Label: "Panel", Group: "Mixed", Address: "https://panel.example.com", Protocol: protocolWeb})
	header := func() (commandPaletteEntry, bool) {
		for _, entry := range state.commandPalette.entries {
			if entry.header && entry.label == "Mixed" {
				return entry, true
			}
		}
		return commandPaletteEntry{}, false
	}
	state.openConnectPicker()
	if entry, ok := header(); !ok || entry.detail != "(2)" {
		t.Fatalf("new-tab picker header = %+v, want the count (2)", entry)
	}
	state.closeCommandPalette()
	state.openSwitchConnectionPicker(state.activeSessionID)
	if entry, ok := header(); !ok || entry.detail != "" {
		t.Fatalf("switch picker header = %+v, want no count", entry)
	}
}

func TestSwitchConnectionReachesPanesWithoutALiveTerminal(t *testing.T) {
	state := threeVisiblePaneState(t)
	restored, connecting := &state.sessions[0], &state.sessions[1]
	restored.restored, restored.term = true, nil
	connecting.term.live, connecting.term.shell = false, nil
	restoredID, connectingID := restored.ID, connecting.ID
	state.ActivatePane(state.sessions[2].ID)
	state.openSwitchConnectionPicker(restoredID)
	if state.modal != modalCommandPalette || state.commandPalette.switchSession != restoredID {
		t.Fatal("a restored pane cannot be switched")
	}
	state.closeCommandPalette()
	for _, id := range []uint32{restoredID, connectingID} {
		canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
		pressPainted(t, state, canvas, hitPaneSwitchConnectionList.At(int(id)))
		if state.commandPalette.switchSession != id {
			t.Fatalf("the bar of pane %d opened the picker for %d", id, state.commandPalette.switchSession)
		}
		state.closeCommandPalette()
	}
	state.closeConfirmOff = true
	state.chooseSwitchConnection(restoredID, hitConnectPickList.At(int(state.hosts[1].ID)))
	if _, ok := state.sessionByIDPointer(restoredID); ok || len(state.deck.Panes(state.deck.ActiveWorkspace(), nil)) != 3 {
		t.Fatal("the restored pane was not replaced in place")
	}
}

func TestSwitchConnectionPickerHasNoEditPencil(t *testing.T) {
	state, _, _, _ := liveSession(t)
	pencils := func() int {
		canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
		count := 0
		for _, hit := range canvas.Hits() {
			if hit.ID.Scope() == hitConnectPickEdit {
				count++
			}
		}
		return count
	}
	state.openConnectPicker()
	unfoldConnectPicker(state)
	if pencils() == 0 {
		t.Fatal("the new-tab picker lost its edit pencils")
	}
	state.closeCommandPalette()
	state.openSwitchConnectionPicker(state.activeSessionID)
	if n := pencils(); n != 0 {
		t.Fatalf("the switch picker shows %d edit pencils", n)
	}
}

func TestSwitchConnectionButtonOnASplitDesktopPane(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Protocol = protocolRDP
	openHost(state)
	desk := &state.sessions[0]
	desk.term.live = true
	desk.desk = newDesktopView(&desktopNotesRecorder{followingDesktop: newFollowingDesktop(800, 600, false)}, false)
	deskID := desk.ID
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	state.ActivatePane(deskID)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	panelHit(t, canvas, hitPaneBarCloseList.At(int(deskID)))
	pressPainted(t, state, canvas, hitPaneSwitchConnectionList.At(int(deskID)))
	if state.modal != modalCommandPalette || state.commandPalette.switchSession != deskID {
		t.Fatalf("the desktop pane's button opened modal %v for session %d, want the picker for %d", state.modal, state.commandPalette.switchSession, deskID)
	}
}

func TestSwitchConnectionKeepsATemplateOrTemporaryTitle(t *testing.T) {
	for _, temporary := range []bool{false, true} {
		state, _, _, _ := liveSession(t)
		id := state.deck.ActiveWorkspace()
		if err := state.deck.Rename(id, "ProdTemplate"); err != nil {
			t.Fatal(err)
		}
		if temporary {
			state.temporaryWorkspaceLayouts[id] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutGrid}
		} else {
			state.managedWorkspaceLayouts[id] = layoutcore.LayoutSpec{Kind: layoutcore.LayoutGrid}
		}
		state.rebuildTabOptions()
		state.closeConfirmOff = true
		state.chooseSwitchConnection(state.activeSessionID, hitConnectPickList.At(int(state.hosts[1].ID)))
		if got := state.workspaceTitle(id); got != "ProdTemplate" {
			t.Fatalf("temporary=%v: tab reads %q after a switch, want the workspace's own title", temporary, got)
		}
	}
}

// expectSwitchPicker fails unless the switch picker is open for session.
func expectSwitchPicker(t *testing.T, state *State, session uint32, what string) {
	t.Helper()
	if state.modal != modalCommandPalette || state.commandPalette.switchSession != session {
		t.Fatalf("%s opened modal %v for session %d, want the picker for %d", what, state.modal, state.commandPalette.switchSession, session)
	}
	state.closeCommandPalette()
}

func TestSwitchConnectionOnARestoredSinglePane(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	session.restored, session.term = true, nil
	id := session.ID
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	pressPainted(t, state, canvas, hitPaneSwitchConnectionList.At(int(id)))
	expectSwitchPicker(t, state, id, "the restored pane's button")
}

func TestSwitchConnectionStaysEnabledWhileConnecting(t *testing.T) {
	state, _, _, _ := liveSession(t)
	session := &state.sessions[0]
	session.term.live, session.term.shell = false, nil
	if !state.showsProgress(session) {
		t.Fatal("the pane shows no progress")
	}
	id := session.ID
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	hit := panelHit(t, canvas, hitSwitchConnection)
	if hit.Disabled {
		t.Fatal("the rail's switch is disabled while the pane connects")
	}
	if _, ok := hitByID(canvas, hitPaneSwitchConnectionList.At(int(id))); ok {
		t.Fatal("a connecting pane alone in its tab repeats the rail's switch")
	}
	pressPainted(t, state, canvas, hitSwitchConnection)
	expectSwitchPicker(t, state, id, "the rail's switch")
}

func TestSwitchConnectionInATerminalOnlyWindow(t *testing.T) {
	for _, elevated := range []bool{false, true} {
		state, _, _, _ := liveSession(t)
		state.elevated = elevated
		state.setTerminalOnly(true)
		state.activeSection = sectionTerminal
		session := &state.sessions[0]
		id := session.ID
		// A live terminal: the terminal menu has the row.
		var canvas gfx.Canvas
		size := gfx.Size{Width: 1400, Height: 900}
		state.openTerminalMenu(session)
		state.Paint(&canvas, size)
		hit, ok := hitByLabelRole(&canvas, state.messages.SwitchConnection, gfx.RoleMenuItem)
		if !ok {
			t.Fatalf("elevated=%v: the terminal menu has no switch row", elevated)
		}
		canvas.Reset()
		canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
		state.Paint(&canvas, size)
		canvas.EndEventPass()
		canvas.RunAfterPaint()
		expectSwitchPicker(t, state, id, "the terminal menu's row")
		// A connecting one: the window has no rail, so the pane has the button.
		session.term.live, session.term.shell = false, nil
		painted, _ := paintAt(state, size)
		pressPainted(t, state, painted, hitPaneSwitchConnectionList.At(int(id)))
		expectSwitchPicker(t, state, id, "the connecting pane's button")
	}
}

func TestSwitchConnectionButtonOnASingleDesktopPane(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.hosts[0].Protocol = protocolRDP
	openHost(state)
	desk := &state.sessions[0]
	desk.term.live = true
	desk.desk = newDesktopView(&desktopNotesRecorder{followingDesktop: newFollowingDesktop(800, 600, false)}, false)
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	pressPainted(t, state, canvas, hitPaneSwitchConnectionList.At(int(desk.ID)))
	expectSwitchPicker(t, state, desk.ID, "the desktop's button")
}

func TestSwitchConnectionDesktopToolbarVisibility(t *testing.T) {
	state, session, _, _, _ := followState(t, 1, false, gfx.Size{Width: 1400, Height: 900})
	driver := desktopDriver(t, state)
	switchID := hitPaneSwitchConnectionList.At(int(session.ID))
	hitOf(t, driver, switchID)

	state.toolbarEditor.group = toolbarTerminal
	state.clickToolbarSettings(hitToolbarToggles.At(toolbarEntryIndex(toolbarTerminal, "switch-connection")))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), switchID); ok {
		t.Error("the desktop info bar still shows the hidden switch button")
	}

	clickDesktopBar(t, driver, state, hitDesktopFullscreen)
	hitOf(t, driver, switchID)
	unpinDesktopBar(t, driver, state)
	moveDesktopPointer(t, driver, state, state.viewport.Width/2, state.viewport.Height/2)
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), switchID); ok {
		t.Fatal("the switch button stayed over the picture after the fullscreen bar retracted")
	}
}

func TestSwitchConnectionLeavesDesktopPictureClear(t *testing.T) {
	state, session, remote, _, _ := followState(t, 1, false, gfx.Size{Width: 1400, Height: 900})
	driver := desktopDriver(t, state)
	switchID := hitPaneSwitchConnectionList.At(int(session.ID))
	button := hitOf(t, driver, switchID).Bounds
	state.setDesktopChromeless(session, true)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if _, ok := hitByIDInSnapshot(driver.Snapshot(), switchID); ok {
		t.Error("a switch button covers the desktop picture")
	}
	x, y := button.X+button.Width/2, button.Y+button.Height/2
	if target, ok := driver.HitTest(x, y); !ok || target != hitTerminalList.At(int(session.ID)) {
		t.Fatalf("expected the remote desktop at the former switch button location, got %v", target)
	}
	if err := driver.Click(x, y); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalNone {
		t.Fatalf("clicking the picture opened local modal %v", state.modal)
	}
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if len(remote.pointer) == 0 {
		t.Fatal("clicking the former switch button location did not reach the remote desktop")
	}
}

func TestSwitchConnectionKeepsDesktopSplitControls(t *testing.T) {
	state, _, session, size := desktopNotesState(t)
	state.setDesktopChromeless(session, true)
	id := session.ID
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	canvas, _ := paintAt(state, size)
	if _, ok := hitByID(canvas, hitPaneSwitchConnectionList.At(int(id))); ok {
		t.Fatal("a switch button covers the split desktop picture")
	}
	_, pane, _ := state.deck.PaneForSession(layoutcore.SessionID(id))
	panelHit(t, canvas, hitPaneMaximizeList.At(int(pane)))
	panelHit(t, canvas, hitPaneBarCloseList.At(int(id)))
}

func TestSwitchConnectionButtonOnAFullscreenDesktop(t *testing.T) {
	state, session, driver := openFullscreenDesktop(t)
	if !session.desk.fullscreen {
		t.Fatal("the desktop is not fullscreen")
	}
	button, ok := hitByIDInSnapshot(driver.Snapshot(), hitPaneSwitchConnectionList.At(int(session.ID)))
	if !ok {
		t.Fatal("the fullscreen bar has no switch button")
	}
	if err := driver.Click(button.Bounds.X+button.Bounds.Width/2, button.Bounds.Y+button.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	expectSwitchPicker(t, state, session.ID, "the fullscreen bar's button")
}

// A custom shell chosen in the switch picker starts as it does from the
// new-tab picker: with its own arguments and environment.
func TestSwitchConnectionStartsACustomShellWithItsSettings(t *testing.T) {
	state, _, _, _ := liveSession(t)
	custom := filepath.Join(t.TempDir(), "custom-shell")
	setupLocalShellMenu(state, []localshell.Choice{{Name: "sh", Path: "/bin/sh", Default: true}}, nil)
	state.openNewCustomShellDialog()
	fillCustomShellDialog(state, "Custom", custom, "-l -x", "FOO=bar\r\n", "", hostIconAuto)
	state.Click(hitLocalStartupSubmit)
	if state.modal != modalNone || len(state.localCustomShells) != 1 {
		t.Fatalf("saving the custom shell: modal=%v error=%q", state.modal, state.dialogError)
	}
	index := slices.IndexFunc(state.localShellMenu.choices, func(choice localshell.Choice) bool { return choice.Path == custom })
	if index < 0 {
		t.Fatal("the custom shell is not offered")
	}
	state.closeConfirmOff = true
	state.openSwitchConnectionPicker(state.activeSessionID)
	state.chooseSwitchConnection(state.activeSessionID, hitConnectPickShells.At(index))
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !session.isLocal() || session.host.localShell != custom {
		t.Fatalf("switched to %+v, want the custom shell", session)
	}
	conn, ok := session.conn.(*localConn)
	if !ok {
		t.Fatalf("the new session's connection is %T", session.conn)
	}
	if !slices.Equal(conn.args, []string{"-l", "-x"}) || !slices.Equal(conn.env, []string{"FOO=bar"}) {
		t.Fatalf("custom shell started with args %q env %q", conn.args, conn.env)
	}
}

// An empty pane has nothing to switch: the toolbar's button is disabled there.
func TestSwitchConnectionIsDisabledOnAnEmptyPane(t *testing.T) {
	state := threeVisiblePaneState(t)
	if !state.splitActivePane(layoutcore.Horizontal) || state.activeSessionID != 0 {
		t.Fatalf("no empty active pane: active session %d", state.activeSessionID)
	}
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := hitByID(canvas, hitSwitchConnection); ok && !hit.Disabled {
		t.Fatal("the toolbar's switch is enabled on an empty pane")
	}
}

// A folder whose hosts the switch picker leaves out is left out with them.
func TestSwitchConnectionPickerLeavesOutFoldersWithNothingToSwitchTo(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.recentConnectSort = false
	addStreamHost(state, Host{Label: "Panel", Group: "Web only", Address: "https://panel.example.com", Protocol: protocolWeb})
	addStreamHost(state, Host{Label: "Box", Group: "Mixed", Address: "box.example.com", Protocol: protocolSSH})
	headers := func() []string {
		var labels []string
		for _, entry := range state.commandPalette.entries {
			if entry.header {
				labels = append(labels, entry.label)
			}
		}
		return labels
	}
	state.openConnectPicker()
	if labels := headers(); !slices.Contains(labels, "Web only") || !slices.Contains(labels, "Mixed") {
		t.Fatalf("new-tab picker folders = %q", labels)
	}
	state.closeCommandPalette()
	state.openSwitchConnectionPicker(state.activeSessionID)
	if labels := headers(); slices.Contains(labels, "Web only") || !slices.Contains(labels, "Mixed") {
		t.Fatalf("switch picker folders = %q, want Mixed but not Web only", labels)
	}
}
