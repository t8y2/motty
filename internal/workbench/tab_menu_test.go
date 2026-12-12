package workbench

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	layoutcore "motty/internal/workspace"
)

func rightClickTab(state *State, target gfx.ID) gfx.EventResult {
	return pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: target, X: 300, Y: 14, Viewport: state.viewport})
}

func tabsOf(state *State) []layoutcore.WorkspaceID {
	var ids []layoutcore.WorkspaceID
	for _, tab := range state.deck.Workspaces(nil) {
		ids = append(ids, tab.ID)
	}
	return ids
}

func fourTabs(t *testing.T) (*State, []layoutcore.WorkspaceID) {
	t.Helper()
	state := newTestState(t, testOptions(t))
	for range 4 {
		openEmptyTab(state)
	}
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	return state, tabsOf(state)
}

func TestRightClickOnATabOpensItsMenu(t *testing.T) {
	state, tabs := fourTabs(t)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := menuHit(&canvas, state, hitTabMenuClose); ok {
		t.Fatal("the menu is up before any click")
	}
	if result := rightClickTab(state, hitTabList.At(int(tabs[1]))); !result.Handled || !result.Repaint {
		t.Fatalf("right click = %+v", result)
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, id := range []gfx.ID{hitTabMenuClose, hitTabMenuCloseOthers, hitTabMenuCloseRight} {
		hit, ok := hitByID(&canvas, id)
		if !ok || hit.Disabled {
			t.Errorf("menu item %d: %+v, found %v", id, hit, ok)
		}
	}
	if state.deck.ActiveWorkspace() != tabs[3] {
		t.Fatal("right-clicking a tab must not switch to it")
	}
}

func TestTabMenuOffersDuplicateForSessionTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	workspace := state.deck.ActiveWorkspace()
	rightClickTab(state, hitTabList.At(int(workspace)))

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	// Duplicate Tab opens a new connection; its label names that now that the
	// menu also offers a terminal on the shared one.
	if hit, ok := hitByID(&canvas, hitTabMenuDuplicate); !ok || hit.Disabled {
		t.Fatalf("a session tab does not offer Duplicate Tab: %+v, found %v", hit, ok)
	}
}

func TestTabMenuEditsTheSavedHostOfTheClickedTab(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	workspace := state.deck.ActiveWorkspace()
	first := state.sessions[0].host
	state.newHostSession(state.hosts[1])
	if state.deck.ActiveWorkspace() == workspace {
		t.Fatal("setup did not activate the second tab")
	}
	rightClickTab(state, hitTabList.At(int(workspace)))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := menuHit(&canvas, state, hitTabMenuEditHost); !ok || hit.Disabled {
		t.Fatalf("edit host: found=%v disabled=%v", ok, hit.Disabled)
	}
	chooseMenu(t, state, hitTabMenuEditHost)
	index := state.hostIndex(state.hostDialogID)
	if index < 0 {
		t.Fatalf("host dialog refers to missing host %d", state.hostDialogID)
	}
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogEdit || state.editor.value(fieldLabel) != first.Label ||
		state.hosts[index].CatalogID != first.CatalogID {
		t.Fatalf("wrong host opened for editing: modal=%v mode=%v id=%d label=%q", state.modal, state.hostDialogMode, state.hostDialogID, state.editor.value(fieldLabel))
	}
	if state.deck.ActiveWorkspace() == workspace || state.tabMenu.open {
		t.Fatal("editing the clicked tab changed the active workspace or left the menu open")
	}
}

func TestTabMenuCannotEditAnUncataloguedSession(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	workspace := state.deck.ActiveWorkspace()
	state.sessions[0].host.CatalogID = ""
	rightClickTab(state, hitTabList.At(int(workspace)))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, ok := menuHit(&canvas, state, hitTabMenuEditHost); !ok || !hit.Disabled {
		t.Fatalf("temporary session edit: found=%v disabled=%v", ok, hit.Disabled)
	}
	chooseMenu(t, state, hitTabMenuEditHost)
	if state.modal != modalNone {
		t.Fatal("a temporary session opened the host editor")
	}
}

func TestTabMenuCopiesTheActiveSessionsAddressAndConnectionName(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	var copied []string
	state.options.SetClipboardText = func(value string) error {
		copied = append(copied, value)
		return nil
	}
	workspace := state.deck.ActiveWorkspace()

	rightClickTab(state, hitTabList.At(int(workspace)))
	chooseMenu(t, state, hitTabMenuCopyHost)
	if state.tabMenu.open || len(copied) != 1 || copied[0] != session.host.Address {
		t.Fatalf("Copy Host Address: open=%v copied=%q target=%q", state.tabMenu.open, copied, session.host.Address)
	}

	rightClickTab(state, hitTabList.At(int(workspace)))
	chooseMenu(t, state, hitTabMenuCopyAddress)
	wantAddress := net.JoinHostPort(session.host.Address, strconv.Itoa(int(session.host.Port)))
	if state.tabMenu.open || len(copied) != 2 || copied[1] != wantAddress {
		t.Fatalf("Copy Address and Port: open=%v copied=%q target=%q", state.tabMenu.open, copied, wantAddress)
	}

	rightClickTab(state, hitTabList.At(int(workspace)))
	chooseMenu(t, state, hitTabMenuCopyName)
	if state.tabMenu.open || len(copied) != 3 || copied[2] != session.host.Label {
		t.Fatalf("Copy Connection Name: open=%v copied=%q target=%q", state.tabMenu.open, copied, session.host.Label)
	}
}

func TestTabMenuPlacesConnectionCopiesBelowDuplicate(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	workspace := state.deck.ActiveWorkspace()
	rightClickTab(state, hitTabList.At(int(workspace)))

	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	duplicate, duplicateOK := menuHit(&canvas, state, hitTabMenuDuplicate)
	terminal, terminalOK := menuHit(&canvas, state, hitTabMenuDuplicateTerminal)
	host, hostOK := menuHit(&canvas, state, hitTabMenuCopyHost)
	address, addressOK := menuHit(&canvas, state, hitTabMenuCopyAddress)
	name, nameOK := menuHit(&canvas, state, hitTabMenuCopyName)
	copyInfo, copyInfoOK := menuHit(&canvas, state, hitTabMenuCopyInfo)
	if !duplicateOK || !terminalOK || !hostOK || !addressOK || !nameOK || !copyInfoOK {
		t.Fatalf("menu items: duplicate=%v terminal=%v host=%v address=%v name=%v copyInfo=%v", duplicateOK, terminalOK, hostOK, addressOK, nameOK, copyInfoOK)
	}
	if !(terminal.Bounds.Y < duplicate.Bounds.Y && duplicate.Bounds.Y < host.Bounds.Y && host.Bounds.Y < address.Bounds.Y && address.Bounds.Y < name.Bounds.Y && name.Bounds.Y < copyInfo.Bounds.Y) {
		t.Fatalf("row order duplicate=%+v terminal=%+v host=%+v address=%+v name=%+v copyInfo=%+v", duplicate.Bounds, terminal.Bounds, host.Bounds, address.Bounds, name.Bounds, copyInfo.Bounds)
	}
}

func TestTabMenuDisablesConnectionCopyOnAnEmptyTab(t *testing.T) {
	state, tabs := fourTabs(t)
	rightClickTab(state, hitTabList.At(int(tabs[0])))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, id := range []gfx.ID{hitTabMenuDuplicateTerminal, hitTabMenuCopyHost, hitTabMenuCopyAddress, hitTabMenuCopyName, hitTabMenuEditHost} {
		if hit, ok := hitByID(&canvas, id); !ok || !hit.Disabled {
			t.Fatalf("item %d: found=%v disabled=%v, want disabled", id, ok, hit.Disabled)
		}
	}
	if _, ok := hitByID(&canvas, hitTabMenuCopyInfo); ok {
		t.Fatal("empty tab showed Copy Connection Info (with Password)")
	}
}

func TestHostAddressCopySkipsLocalAndSerialEndpoints(t *testing.T) {
	local := Host{ID: localHostID, Address: "this-machine"}
	if got := connectionHostAddress(local); got != "" {
		t.Fatalf("a local shell offered %q", got)
	}
	serial := Host{Address: "/dev/ttyUSB0", Protocol: protocolSerial}
	if got := connectionHostAddress(serial); got != "" {
		t.Fatalf("a serial device offered %q", got)
	}
	host := Host{Address: "203.0.113.7", Port: 22}
	if got := connectionHostAddress(host); got != "203.0.113.7" {
		t.Fatalf("host address = %q", got)
	}
}

func TestTabMenuDuplicateOpensAnIndependentSessionForTheSameHost(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	originalWorkspace := state.deck.ActiveWorkspace()
	firstPane := state.sessions[0]
	openHostInSplit(t, state, 2, layoutcore.Horizontal)
	const sourceOnly = "source-only-output"
	sourceTerminal := state.sessions[1].term
	sourceTerminal.screen.Write([]byte(sourceOnly))
	sourceShell := &fakeShell{done: make(chan struct{})}
	sourceTerminal.shell = sourceShell
	source := state.sessions[1]
	if state.activeSessionID != source.ID || source.HostID == firstPane.HostID {
		t.Fatalf("split setup active=%d source=%d hosts=%d/%d", state.activeSessionID, source.ID, firstPane.HostID, source.HostID)
	}
	rightClickTab(state, hitTabList.At(int(originalWorkspace)))

	chooseMenu(t, state, hitTabMenuDuplicate)

	workspaces := state.deck.Workspaces(nil)
	if len(workspaces) != 2 || len(state.sessions) != 3 {
		t.Fatalf("duplicate created workspaces=%d sessions=%d, want 2/3", len(workspaces), len(state.sessions))
	}
	duplicate := state.sessions[2]
	if duplicate.ID == source.ID || duplicate.HostID != source.HostID || duplicate.Address != source.Address ||
		duplicate.host.CatalogID != source.host.CatalogID || duplicate.host.Address != source.host.Address {
		t.Fatalf("duplicate = %+v, active source = %+v", duplicate, source)
	}
	if duplicate.term == nil || source.term == nil || duplicate.term == source.term || duplicate.term.screen == source.term.screen || duplicate.term.shell == sourceShell {
		t.Fatalf("duplicate terminal/screen/shell = %p/%p/%p, source = %p/%p/%p; want independent state",
			duplicate.term, duplicate.term.screen, duplicate.term.shell, source.term, source.term.screen, source.term.shell)
	}
	if text := duplicate.term.screen.Text(); strings.Contains(text, sourceOnly) {
		t.Fatalf("duplicate copied source terminal buffer: %q", text)
	}
	if state.deck.ActiveWorkspace() == originalWorkspace || state.activeSessionID != duplicate.ID {
		t.Fatalf("active workspace/session = %d/%d, want the duplicate %d", state.deck.ActiveWorkspace(), state.activeSessionID, duplicate.ID)
	}
}

func TestTabMenuDuplicateTerminalSharesTheCurrentConnection(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	world.connectFirst(t, state)
	workspace := state.deck.ActiveWorkspace()
	state.newHostSession(state.hosts[1])
	dialsBefore := len(world.conns)
	rightClickTab(state, hitTabList.At(int(workspace)))

	chooseMenu(t, state, hitTabMenuDuplicateTerminal)

	if state.deck.ActiveWorkspace() != workspace || len(state.deck.Panes(workspace, nil)) != 2 || len(state.sessions) != 3 {
		t.Fatalf("duplicate terminal: workspace=%d panes=%d sessions=%d", state.deck.ActiveWorkspace(), len(state.deck.Panes(workspace, nil)), len(state.sessions))
	}
	copied, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || !copied.shared || copied.splitFrom != state.sessions[0].ID || copied.term == state.sessions[0].term {
		t.Fatalf("copied session = %+v, source = %+v", copied, state.sessions[0])
	}
	if len(world.conns) != dialsBefore || len(world.shared) != 1 {
		t.Fatalf("dials=%d shares=%d, want the existing transport reused", len(world.conns), len(world.shared))
	}

	// Duplicate Tab remains a new independent transport, so a bastion presents
	// its asset menu again instead of inheriting the source terminal's asset.
	rightClickTab(state, hitTabList.At(int(workspace)))
	chooseMenu(t, state, hitTabMenuDuplicate)
	if state.deck.ActiveWorkspace() == workspace || len(world.conns) != dialsBefore+1 || len(world.shared) != 1 {
		t.Fatalf("duplicate tab: workspace=%d dials=%d shares=%d", state.deck.ActiveWorkspace(), len(world.conns), len(world.shared))
	}
}

func TestTabMenuDuplicateTerminalHonorsDisabledConnectionSharing(t *testing.T) {
	world, options := newSharingWorld(t)
	state := newTestState(t, options)
	state.setShareConnections(shareConnectionsOff)
	world.connectFirst(t, state)
	workspace := state.deck.ActiveWorkspace()
	rightClickTab(state, hitTabList.At(int(workspace)))

	chooseMenu(t, state, hitTabMenuDuplicateTerminal)

	copied, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || copied.shared || len(world.conns) != 2 || len(world.shared) != 0 {
		t.Fatalf("copied shared=%v dials=%d shares=%d, want an independent dial", copied.shared, len(world.conns), len(world.shared))
	}
}

// The tab menu's two copy rows read alike; their labels are what tell a bastion
// user which will ask for a new login and asset. The terminal row may promise
// the shared connection only while sharing is on.
func TestTabMenuNamesWhatEachCopyWillDo(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	workspace := state.deck.ActiveWorkspace()
	rightClickTab(state, hitTabList.At(int(workspace)))

	painted := func() map[string]bool {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		labels := make(map[string]bool)
		for _, hit := range canvas.Hits() {
			if hit.Role == gfx.RoleMenuItem {
				labels[hit.Label] = true
			}
		}
		return labels
	}
	labels := painted()
	if !labels[state.messages.MenuDuplicateTabNewConnection] {
		t.Fatal("Duplicate Tab does not say it dials a new connection")
	}
	if !labels[state.messages.MenuDuplicateTerminalShared] {
		t.Fatal("Duplicate Current Terminal does not say it shares the connection")
	}
	if labels[state.messages.MenuDuplicateTerminalNew] {
		t.Fatal("Duplicate Current Terminal says new connection while sharing is on")
	}

	state.setShareConnections(shareConnectionsOff)
	state.tabMenu.open = false
	rightClickTab(state, hitTabList.At(int(workspace)))

	labels = painted()
	if labels[state.messages.MenuDuplicateTerminalShared] {
		t.Fatal("Duplicate Current Terminal still promises a shared connection with sharing off")
	}
	if !labels[state.messages.MenuDuplicateTerminalNew] {
		t.Fatal("Duplicate Current Terminal does not say it dials a new connection with sharing off")
	}
}

func TestTabMenuDuplicateDoesNotConsumeAPendingEmptyPane(t *testing.T) {
	state := newTestState(t, testOptions(t))
	openHost(state)
	sourceWorkspace := state.deck.ActiveWorkspace()
	openEmptyTab(state)
	pendingWorkspace := state.deck.ActiveWorkspace()
	pendingPane := state.deck.ActivePane(pendingWorkspace)
	state.chooseHostSection()
	rightClickTab(state, hitTabList.At(int(sourceWorkspace)))

	chooseMenu(t, state, hitTabMenuDuplicate)

	if workspaces := state.deck.Workspaces(nil); len(workspaces) != 3 {
		t.Fatalf("duplicate created %d workspaces, want a new third tab", len(workspaces))
	}
	pane, ok := state.deck.Pane(pendingWorkspace, pendingPane)
	if !ok || pane.SessionID != 0 {
		t.Fatalf("pending pane = %+v, found %v; want it left empty", pane, ok)
	}
	if state.pendingWorkspace != 0 || state.pendingPane != 0 {
		t.Fatalf("pending target survived duplicate: workspace=%d pane=%d", state.pendingWorkspace, state.pendingPane)
	}
}

func TestRightClickOnACloseButtonOpensTheMenuToo(t *testing.T) {
	state, tabs := fourTabs(t)
	rightClickTab(state, hitTabCloseList.At(int(tabs[0])))
	if !state.tabMenu.open || state.tabMenu.workspace != tabs[0] {
		t.Fatalf("menu = %+v", state.tabMenu)
	}
}

func TestTabMenuDisablesWhatCannotApply(t *testing.T) {
	state, tabs := fourTabs(t)
	rightClickTab(state, hitTabList.At(int(tabs[3])))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, _ := menuHit(&canvas, state, hitTabMenuCloseRight); !hit.Disabled {
		t.Fatal("the last tab has nothing to its right to close")
	}
	state.tabMenu.open = false
	for _, id := range tabs[1:] {
		state.closeWorkspace(id)
	}
	rightClickTab(state, hitTabList.At(int(tabs[0])))
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if hit, _ := menuHit(&canvas, state, hitTabMenuCloseOthers); !hit.Disabled {
		t.Fatal("a lone tab has no others to close")
	}
}

func TestTabMenuCloseAndCloseOthersAndCloseRight(t *testing.T) {
	state, tabs := fourTabs(t)
	rightClickTab(state, hitTabList.At(int(tabs[1])))
	chooseMenu(t, state, hitTabMenuClose)
	if got := tabsOf(state); len(got) != 3 || got[0] != tabs[0] || got[1] != tabs[2] {
		t.Fatalf("after Close: %v", got)
	}

	state, tabs = fourTabs(t)
	// Only one tab to the right of the third: no question for a single tab.
	rightClickTab(state, hitTabList.At(int(tabs[2])))
	chooseMenu(t, state, hitTabMenuCloseRight)
	if state.modal != modalNone || len(tabsOf(state)) != 3 {
		t.Fatalf("closing one tab asked first or did not close it: modal=%v tabs=%d", state.modal, len(tabsOf(state)))
	}

	state, tabs = fourTabs(t)
	rightClickTab(state, hitTabList.At(int(tabs[1])))
	chooseMenu(t, state, hitTabMenuCloseRight)
	if state.modal != modalCloseTabs || len(tabsOf(state)) != 4 {
		t.Fatalf("closing two tabs did not ask first: modal=%v tabs=%d", state.modal, len(tabsOf(state)))
	}
	state.Click(hitTabsCloseConfirm)
	if got := tabsOf(state); len(got) != 2 || got[1] != tabs[1] {
		t.Fatalf("after Close to the Right: %v", got)
	}
	if state.deck.ActiveWorkspace() != tabs[1] {
		t.Fatalf("active = %d, want the tab the menu was opened on (%d)", state.deck.ActiveWorkspace(), tabs[1])
	}

	state, tabs = fourTabs(t)
	rightClickTab(state, hitTabList.At(int(tabs[1])))
	chooseMenu(t, state, hitTabMenuCloseOthers)
	state.Click(hitTabsCloseCancel)
	if state.modal != modalNone || len(tabsOf(state)) != 4 {
		t.Fatalf("cancel closed tabs: modal=%v tabs=%d", state.modal, len(tabsOf(state)))
	}
	rightClickTab(state, hitTabList.At(int(tabs[1])))
	chooseMenu(t, state, hitTabMenuCloseOthers)
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitTabsCloseConfirm})
	if got := tabsOf(state); len(got) != 1 || got[0] != tabs[1] {
		t.Fatalf("after Close Others: %v", got)
	}
	if state.deck.ActiveWorkspace() != tabs[1] || state.activeSection != sectionTerminal {
		t.Fatalf("active = %d section %v", state.deck.ActiveWorkspace(), state.activeSection)
	}
}

func TestTabMenuOffersReconnectOnlyForATabThatNeedsIt(t *testing.T) {
	_, options := newWorld(t)
	first := newTestState(t, options)
	openHost(first)
	first.save()

	state := newTestState(t, options)
	state.Paint(&gfx.Canvas{}, gfx.Size{Width: 1400, Height: 900})
	tab := state.deck.ActiveWorkspace()
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	if !session.restored {
		t.Fatal("setup: not restored")
	}
	rightClickTab(state, hitTabList.At(int(tab)))
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := menuHit(&canvas, state, hitTabMenuReconnect); !ok {
		t.Fatal("a restored tab offers no Reconnect")
	}
	chooseMenu(t, state, hitTabMenuReconnect)
	if session.conn == nil {
		t.Fatal("Reconnect did not dial")
	}
	rightClickTab(state, hitTabList.At(int(tab)))
	canvas = gfx.Canvas{}
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := menuHit(&canvas, state, hitTabMenuReconnect); ok {
		t.Fatal("a tab that is connecting still offers Reconnect")
	}
}

func TestTabMenuStaysInsideTheWindow(t *testing.T) {
	state, tabs := fourTabs(t)
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonSecondary, Target: hitTabList.At(int(tabs[0])), X: 1399, Y: 895, Viewport: state.viewport})
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	hit, ok := menuHit(&canvas, state, hitTabMenuCloseRight)
	if !ok || hit.Bounds.X+hit.Bounds.Width > 1400 || hit.Bounds.Y+hit.Bounds.Height > 900 {
		t.Fatalf("the menu runs off the window: %+v %v", hit.Bounds, ok)
	}
}
