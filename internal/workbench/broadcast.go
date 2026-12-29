package workbench

import (
	"fmt"
	"maps"
	"slices"

	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
)

// Broadcast input: while a tab is broadcasting, what the user types into one of
// its panes is typed into all of them. It is for running one command on several
// servers, so it follows the user's hands only: output, mouse reports, and the
// assistant's commands never leave the pane they belong to. A broadcast of the
// window reaches the panes the user picked instead, from any tab, so the
// servers need not be gathered into one tab to run one command on them, and a
// split tab can be typed into as a whole or pane by pane.

// broadcastHits is the place of the controls this file paints.
var broadcastHits = tree.Feature("broadcast")

var (
	hitBroadcast    = tree.ID(broadcastHits, "broadcast")
	hitBroadcastAll = tree.ID(broadcastHits, "broadcast-all")
	// hitBroadcastTab is the command palette's entry that toggles the tab's
	// broadcast; the toolbar's hitBroadcast opens the menu that chooses the scope.
	hitBroadcastTab = tree.ID(broadcastHits, "broadcast-tab")

	hitBroadcastMenuDismiss = tree.ID(broadcastHits, "broadcast-menu-dismiss")
	// hitBroadcastMenuGo is the row that starts or stops the broadcast; the switch
	// at its end is hitBroadcastMenuSwitch, the same toggle as a switch control.
	hitBroadcastMenuGo      = tree.ID(broadcastHits, "broadcast-menu-go")
	hitBroadcastMenuSwitch  = tree.ID(broadcastHits, "broadcast-menu-switch")
	hitBroadcastMenuAll     = tree.ID(broadcastHits, "broadcast-menu-all")
	hitBroadcastMenuCurrent = tree.ID(broadcastHits, "broadcast-menu-current")
	// hitBroadcastMenuPanes names one row of the picker, by the session in the
	// pane the row is for.
	hitBroadcastMenuPanes = tree.Sub(broadcastHits, tree.Name("broadcast-menu-pane"))
	// hitBroadcastPause toggles the pause of a single-pane terminal's broadcast
	// from its toolbar, where no pane bar carries the mark.
	hitBroadcastPause = tree.ID(broadcastHits, "broadcast-pause")
	// hitPaneBroadcastPauseList names the broadcast mark on a pane's bar, by the
	// session in the pane, so a connection can pause or resume its own broadcast.
	hitPaneBroadcastPauseList = tree.Sub(broadcastHits, tree.Name("pane-broadcast-pause"))
)

// broadcastMenu is the popover under the toolbar's broadcast button, where the
// panes the broadcast reaches are chosen. Closed, it costs nothing.
type broadcastMenu struct {
	open   bool
	anchor gfx.Rect
	// picked are the panes the broadcast would reach, chosen before it starts.
	picked []uint32
	// scopeTab remembers when the user explicitly chose "This tab" even if it is
	// currently the only tab in the window.
	scopeTab bool
}

// broadcastPaneLimit bounds how many panes one broadcast reaches without
// allocating; a tab holds no more than the restored-session limit.
const broadcastPaneLimit = 16

// typed sends what the user typed to a session's shell and, when its tab is
// broadcasting, to the shells of the other panes of the tab.
func (state *State) typed(session *Session, input []byte) bool {
	if _, submit := safetySubmission(string(input)); submit && state.broadcasting(session.ID) && !userInterrupts(input) {
		return state.sendReviewedTerminalInput(session, input, true)
	}
	if len(input) > 0 && !userInterrupts(input) {
		state.completionFlushPendingCycle(session)
	}
	session.term.broadcastPasteLine = true
	accepted := session.term.send(input)
	session.term.broadcastPasteLine = false
	if session.term.pendingBroadcastPaste.bytes != nil {
		peerInput := session.term.pendingBroadcastPaste
		session.term.pendingBroadcastPaste = injectionInput{}
		if accepted {
			state.broadcastPasteInput(session.ID, peerInput)
		}
	}
	if accepted {
		state.wakeTypingBehindProbe(session)
	}
	if accepted && state.broadcasting(session.ID) && !session.term.broadcastPasteLine && !session.term.broadcastPasteBypass {
		state.broadcastInput(session.ID, input, input, true, false, false)
	}
	return accepted
}

// sendReviewedTerminalInput keeps application sends explicit on every pane,
// including panes that cannot currently review a submission.
func (state *State) sendReviewedTerminalInput(session *Session, input []byte, broadcast bool) bool {
	targets := []reviewedTerminalTarget{snapshotReviewedTarget(session)}
	if broadcast && state.broadcasting(session.ID) {
		state.forEachBroadcastPeer(session.ID, func(peer *Session) {
			targets = append(targets, snapshotReviewedTarget(peer))
		})
	}
	return state.sendReviewedTargets(targets, func(*Session) []byte { return input }, 0, nil)
}

type reviewedTerminalTarget struct {
	id    uint32
	owner *terminal
	token string
}

func snapshotReviewedTarget(session *Session) reviewedTerminalTarget {
	return reviewedTerminalTarget{session.ID, session.term, session.term.folderToken}
}

// A confirmation resumes the remaining snapshot, never the original send
// form or a fresh broadcast selection. Cancel discards the remainder.
func (state *State) sendReviewedTargets(targets []reviewedTerminalTarget, encode func(*Session) []byte, sent int, done func(int)) bool {
	return state.sendReviewedTargetInputs(targets, func(s *Session) bool { return s.term.submitSnippet(encode(s)) }, sent, done)
}

// sendQueuedPasteTargets sends a paste queue's later rows. They were reviewed
// with the batch or line that opened the queue, so an approved row does not
// ask the explicit-send review again.
func (state *State) sendQueuedPasteTargets(targets []reviewedTerminalTarget, encode func(*Session) []byte) bool {
	return state.sendReviewedTargetInputs(targets, func(s *Session) bool { return s.term.submitQueuedPaste(encode(s)) }, 0, nil)
}

func (state *State) sendReviewedTargetInputs(targets []reviewedTerminalTarget, send func(*Session) bool, sent int, done func(int)) bool {
	if state.modal == modalCommandSafety {
		return false
	}
	resume := false
	for i, target := range targets {
		session, ok := state.sessionByIDPointer(target.id)
		if !ok || session.term == nil || session.term != target.owner || session.term.folderToken != target.token {
			continue
		}
		state.completionFlushPendingCycle(session)
		if send(session) {
			sent++
			state.wakeTypingBehindProbe(session)
		}
		if state.modal == modalCommandSafety {
			if state.commandSafety.pending.owner == target.owner {
				state.commandSafety.pending.afterSend = func() { state.sendReviewedTargetInputs(targets[i+1:], send, sent+1, done) }
			}
			resume = true
		}
	}
	if resume {
		return false
	}
	if done != nil {
		done(sent)
	}
	return sent > 0
}

// typedKey sends bytes a key encoder produced for the session's program. They
// go out as encoded, so a modified Enter chord keeps its bytes on a CR LF host.
func (state *State) typedKey(session *Session, input []byte) bool {
	if (injectionInput{bytes: input, logical: input}).literalReturn() && state.broadcasting(session.ID) {
		targets := []reviewedTerminalTarget{snapshotReviewedTarget(session)}
		state.forEachBroadcastPeer(session.ID, func(peer *Session) { targets = append(targets, snapshotReviewedTarget(peer)) })
		return state.sendReviewedTargetInputs(targets, func(s *Session) bool { return s.term.sendKey(input) }, 0, nil)
	}
	if len(input) > 0 && !userInterrupts(input) {
		state.completionFlushPendingCycle(session)
	}
	accepted := session.term.sendKey(input)
	if accepted {
		state.wakeTypingBehindProbe(session)
	}
	if accepted && state.broadcasting(session.ID) {
		state.broadcastInput(session.ID, input, input, true, false, true)
	}
	return accepted
}

// typedKeyState is typed for keys that carry key state instead of typing: a
// bare modifier or a release. The panes of a broadcasting tab need the same
// state, but their selection and view stay where the user put them.
func (state *State) typedKeyState(session *Session, input []byte) bool {
	accepted := session.term.sendKeyState(input)
	if accepted && state.broadcasting(session.ID) {
		state.broadcastInput(session.ID, input, input, false, false, true)
	}
	return accepted
}

func (state *State) typedWin32Key(session *Session, input, logical []byte, typing bool) bool {
	if session.term.transferHoldsInput {
		return false
	}
	if typing && len(logical) > 0 && !userInterrupts(logical) {
		state.completionFlushPendingCycle(session)
	}
	unknown := typing && len(logical) == 0
	accepted := session.term.sendLogicalInput(input, logical, true, typing, unknown, true)
	if accepted && typing {
		state.wakeTypingBehindProbe(session)
	}
	if accepted && state.broadcasting(session.ID) {
		state.broadcastInput(session.ID, input, logical, typing, unknown, true)
	}
	return accepted
}

// tabBroadcasting reports whether workspaceID has its own tab broadcast on.
func (state *State) tabBroadcasting(workspaceID layoutcore.WorkspaceID) bool {
	if workspaceID == 0 {
		return false
	}
	_, ok := state.broadcastTabs[workspaceID]
	return ok
}

// setTabBroadcast turns workspaceID's own tab broadcast on or off.
func (state *State) setTabBroadcast(workspaceID layoutcore.WorkspaceID, on bool) {
	if workspaceID == 0 {
		return
	}
	if !on {
		if _, broadcasting := state.broadcastTabs[workspaceID]; broadcasting {
			delete(state.broadcastTabs, workspaceID)
			state.clearBroadcastPausedForWorkspace(workspaceID)
		}
		return
	}
	if state.broadcastTabs == nil {
		state.broadcastTabs = make(map[layoutcore.WorkspaceID]struct{})
	}
	state.broadcastTabs[workspaceID] = struct{}{}
}

// broadcastOn reports whether typing in the active tab is being copied to other
// panes, either through the active tab's broadcast or the panes the user picked.
func (state *State) broadcastOn() bool {
	return state.broadcastAll || state.tabBroadcasting(state.deck.ActiveWorkspace())
}

func (state *State) broadcastPasteLine(session *Session, input []byte) bool {
	if _, submit := safetySubmission(string(input)); submit && !userInterrupts(input) {
		return state.sendReviewedTerminalInput(session, input, true)
	}
	if state.broadcasting(session.ID) {
		return session.term.deliverLogicalInput(injectionInput{bytes: input, logical: input, typing: true, broadcastPaste: true}, true)
	}
	return state.typed(session, input)
}

func (state *State) broadcastInput(source uint32, input, logical []byte, typing, unknown, verbatim bool) {
	state.broadcastPasteInput(source, injectionInput{bytes: input, logical: logical, typing: typing, unknown: unknown, verbatim: verbatim})
}

func (state *State) broadcastPasteInput(source uint32, input injectionInput) {
	state.forEachBroadcastPeer(source, func(peer *Session) {
		if input.broadcastPaste && state.safetyOn(peer) {
			peer.term.deliverLogicalInput(input, true)
			return
		}
		peer.term.deliverLogicalInput(input.withBroadcastPaste(), true)
		if input.typing {
			state.wakeTypingBehindProbe(peer)
		}
	})
}

func (state *State) forEachBroadcastPeer(source uint32, send func(*Session)) {
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(source))
	if !ok {
		return
	}
	if state.broadcastAll {
		if !state.broadcastReaches(source) {
			return
		}
		if state.broadcastPausedSession(source) {
			return
		}
		for index := range state.sessions {
			peer := &state.sessions[index]
			if peer.ID == source || !state.broadcastReaches(peer.ID) || state.broadcastPausedSession(peer.ID) || workspaceSessionState(peer) != workspacePaneConnected {
				continue
			}
			if !peer.term.transferHoldsInput {
				send(peer)
			}
		}
		return
	}
	if !state.tabBroadcasting(workspaceID) || state.broadcastPausedSession(source) {
		return
	}
	var scratch [broadcastPaneLimit]layoutcore.Pane
	for _, pane := range state.deck.Panes(workspaceID, scratch[:0]) {
		if uint32(pane.SessionID) == source {
			continue
		}
		if peer, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok && workspaceSessionState(peer) == workspacePaneConnected {
			if !peer.term.transferHoldsInput && !state.broadcastPausedSession(peer.ID) {
				send(peer)
			}
		}
	}
}

// broadcastScope is what a broadcast reaches, kept to put it back when an
// operation that cleared it is rolled back.
type broadcastScope struct {
	tabs   map[layoutcore.WorkspaceID]struct{}
	all    bool
	panes  []uint32
	paused map[uint32]struct{}
}

func (state *State) broadcastScope() broadcastScope {
	return broadcastScope{
		tabs:   maps.Clone(state.broadcastTabs),
		all:    state.broadcastAll,
		panes:  slices.Clone(state.broadcastPanes),
		paused: maps.Clone(state.broadcastPaused),
	}
}

func (state *State) restoreBroadcast(scope broadcastScope) {
	state.broadcastTabs = maps.Clone(scope.tabs)
	state.broadcastAll = scope.all
	state.broadcastPanes = slices.Clone(scope.panes)
	state.broadcastPaused = maps.Clone(scope.paused)
}

// clearBroadcast stops input from reaching other panes, in every tab or in the
// panes picked for the window. Callers use it before a connection can change
// who is typing to whom.
func (state *State) clearBroadcast() {
	clear(state.broadcastTabs)
	state.broadcastAll = false
	state.broadcastPanes = nil
	clear(state.broadcastPaused)
}

// clearWorkspaceBroadcast closes broadcast when workspaceID is its target, or
// when the broadcast reaches panes of the window and so reaches this tab.
func (state *State) clearWorkspaceBroadcast(workspaceID layoutcore.WorkspaceID) {
	wasAll := state.broadcastAll
	delete(state.broadcastTabs, workspaceID)
	state.broadcastAll = false
	state.broadcastPanes = nil
	if wasAll {
		clear(state.broadcastPaused)
	} else {
		state.clearBroadcastPausedForWorkspace(workspaceID)
	}
}

// clearBroadcastPausedForWorkspace drops pause state belonging to one tab's
// panes without disturbing another tab's active broadcast.
func (state *State) clearBroadcastPausedForWorkspace(workspaceID layoutcore.WorkspaceID) {
	var scratch [broadcastPaneLimit]layoutcore.Pane
	for _, pane := range state.deck.Panes(workspaceID, scratch[:0]) {
		delete(state.broadcastPaused, uint32(pane.SessionID))
	}
}

// broadcastParticipates reports whether the session's pane is in the active
// broadcast scope, whether or not its own broadcast is paused.
func (state *State) broadcastParticipates(sessionID uint32) bool {
	if state.broadcastAll {
		return state.broadcastReaches(sessionID)
	}
	if len(state.broadcastTabs) == 0 {
		return false
	}
	workspaceID, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID))
	return ok && state.tabBroadcasting(workspaceID)
}

// broadcastPausedSession reports whether the session's connection is paused
// from the active broadcast.
func (state *State) broadcastPausedSession(sessionID uint32) bool {
	_, paused := state.broadcastPaused[sessionID]
	return paused
}

// toggleBroadcastPause pauses or resumes one connection's part in the active
// broadcast without stopping the other panes.
func (state *State) toggleBroadcastPause(sessionID uint32) bool {
	if !state.broadcastParticipates(sessionID) {
		return false
	}
	if state.broadcastPausedSession(sessionID) {
		delete(state.broadcastPaused, sessionID)
		return true
	}
	if state.broadcastPaused == nil {
		state.broadcastPaused = make(map[uint32]struct{})
	}
	state.broadcastPaused[sessionID] = struct{}{}
	return true
}

// broadcasting reports whether typing into the session's pane is copied to
// other panes, and reaches it from them.
func (state *State) broadcasting(sessionID uint32) bool {
	return state.broadcastParticipates(sessionID) && !state.broadcastPausedSession(sessionID)
}

// broadcastReaches reports whether a broadcast over picked panes reaches the
// session's pane: every pane while none were picked, else the picked ones.
func (state *State) broadcastReaches(sessionID uint32) bool {
	if _, _, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID)); !ok {
		return false
	}
	return state.broadcastPanes == nil || slices.Contains(state.broadcastPanes, sessionID)
}

// broadcastAllStatus counts the shells the window-wide broadcast reaches and the
// panes that are still connecting.
func (state *State) broadcastAllStatus() (connected, pending int) {
	return state.broadcastCount(state.broadcastPanes)
}

// activeBroadcastLabel is shared by the window bar and the managed workspace
// header. A window-wide broadcast remains on as the user moves between tabs;
// a tab broadcast stays attached to its own tab and shows when that tab is in view.
func (state *State) activeBroadcastLabel() string {
	var connected int
	active := state.deck.ActiveWorkspace()
	switch {
	case state.broadcastAll:
		connected, _ = state.broadcastAllStatus()
	case state.tabBroadcasting(active):
		connected = state.workspaceConnectionState(active).Connected
	default:
		return ""
	}
	return fmt.Sprintf(state.messages.WorkspaceHeaderBroadcastingFmt, connected)
}

// broadcastCount is broadcastAllStatus for some panes, or for every pane when
// nil.
func (state *State) broadcastCount(panes []uint32) (connected, pending int) {
	for index := range state.sessions {
		session := &state.sessions[index]
		if _, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); !ok {
			continue
		}
		if panes != nil && !slices.Contains(panes, session.ID) {
			continue
		}
		switch workspaceSessionState(session) {
		case workspacePaneConnected:
			connected++
		case workspacePanePending:
			pending++
		}
	}
	return connected, pending
}

// broadcastRowSessions appends every pane's session in the order the picker
// lists them, tab by tab, and keeps the slice for the next paint.
func (state *State) broadcastRowSessions() []uint32 {
	rows := state.broadcastRows[:0]
	for _, tab := range state.workspaceTabs {
		rows = state.tabSessionIDs(rows, tab.ID)
	}
	state.broadcastRows = rows
	return rows
}

// tabSessionIDs appends the sessions of one tab's panes, in layout order.
func (state *State) tabSessionIDs(dst []uint32, workspaceID layoutcore.WorkspaceID) []uint32 {
	var scratch [layoutcore.MaxPanes]layoutcore.Pane
	for _, pane := range state.deck.Panes(workspaceID, scratch[:0]) {
		if pane.SessionID != 0 {
			dst = append(dst, uint32(pane.SessionID))
		}
	}
	return dst
}

// pickedIsTab reports whether the picked panes are exactly this tab's.
func (state *State) pickedIsTab(picked []uint32, workspaceID layoutcore.WorkspaceID) bool {
	var scratch [layoutcore.MaxPanes]layoutcore.Pane
	panes := state.deck.Panes(workspaceID, scratch[:0])
	if len(panes) == 0 || len(panes) != len(picked) {
		return false
	}
	for _, pane := range panes {
		if pane.SessionID == 0 || !slices.Contains(picked, uint32(pane.SessionID)) {
			return false
		}
	}
	return true
}

// broadcastPaneLabel names one pane in the picker the way its bar does.
func (state *State) broadcastPaneLabel(session *Session) string {
	if session.Title != "" {
		return session.Title
	}
	return session.Address
}

// toggleBroadcast starts or stops broadcasting in the active tab. A tab with one
// pane has nothing to broadcast to.
func (state *State) toggleBroadcast() {
	m := state.messages.Tools
	workspaceID := state.deck.ActiveWorkspace()
	if state.broadcastAll {
		state.clearBroadcast()
		state.status = m.StatusBroadcastOff
		return
	}
	if state.tabBroadcasting(workspaceID) {
		state.setTabBroadcast(workspaceID, false)
		state.status = m.StatusBroadcastOff
		return
	}
	status := state.workspaceConnectionState(workspaceID)
	if workspaceID == 0 || status.Panes < 2 {
		state.showActionWarning(m.BroadcastStart, m.StatusBroadcastNeedsSplit)
		return
	}
	if status.Pending > 0 {
		state.showActionWarning(m.BroadcastStart, m.StatusBroadcastWait)
		return
	}
	if status.Connected < 2 {
		state.showActionWarning(m.BroadcastStart, m.StatusBroadcastNeedsTwo)
		return
	}
	state.clearBroadcastPausedForWorkspace(workspaceID)
	state.setTabBroadcast(workspaceID, true)
	state.status = fmt.Sprintf(m.StatusBroadcastOnFmt, status.Connected)
}

// toggleBroadcastAll starts or stops broadcasting to every tab of the window.
func (state *State) toggleBroadcastAll() {
	m := state.messages.Tools
	if state.broadcastAll {
		state.clearBroadcast()
		state.status = m.StatusBroadcastOff
		return
	}
	if active := state.deck.ActiveWorkspace(); state.tabBroadcasting(active) {
		state.setTabBroadcast(active, false)
		state.status = m.StatusBroadcastOff
		return
	}
	connected, pending := state.broadcastAllStatus()
	switch {
	case pending > 0:
		state.showActionWarning(m.BroadcastAllStart, m.StatusBroadcastWait)
	case connected < 2:
		state.showActionWarning(m.BroadcastAllStart, m.StatusBroadcastNeedsTwo)
	default:
		clear(state.broadcastTabs)
		clear(state.broadcastPaused)
		state.broadcastAll = true
		state.status = fmt.Sprintf(m.StatusBroadcastAllOnFmt, connected)
	}
}

// broadcastAvailable reports which scopes could start now: the active tab's
// panes, and every tab of the window.
func (state *State) broadcastAvailable() (tab, all bool) {
	tab = workspaceCanBroadcast(state.workspaceConnectionState(state.deck.ActiveWorkspace()))
	connected, pending := state.broadcastAllStatus()
	return tab, pending == 0 && connected >= 2
}

func (state *State) openBroadcastMenu() {
	if state.modal != modalNone {
		return
	}
	menu := &state.broadcastMenu
	menu.open, menu.anchor = true, state.toolbarDockBounds(hitBroadcast)
	menu.picked = menu.picked[:0]
	active := state.deck.ActiveWorkspace()
	menu.scopeTab = false
	switch {
	case state.broadcastAll && state.broadcastPanes != nil:
		menu.picked = append(menu.picked, state.broadcastPanes...)
	case !state.broadcastAll && state.tabBroadcasting(active):
		menu.picked = state.tabSessionIDs(menu.picked, active)
		menu.scopeTab = true
	default:
		// Every pane: nothing is broadcasting in this tab yet, or all of them are.
		menu.picked = append(menu.picked, state.broadcastRowSessions()...)
	}
}

func (state *State) declareBroadcastMenu() {
	menu := &state.broadcastMenu
	if !menu.open {
		return
	}
	if state.modal != modalNone || !state.terminalPage() {
		menu.open = false
		return
	}
	m := state.messages.Tools
	on := state.broadcastOn()
	connected, pending := state.broadcastCount(menu.picked)
	sessions := state.broadcastRowSessions()
	var rows menuRows
	active := state.deck.ActiveWorkspace()
	// The scope rows pick every pane, or this tab's; the checkboxes under them
	// say which ones the selection came to, pane by pane.
	allPicked := len(sessions) > 0 && len(menu.picked) == len(sessions)
	for _, sessionID := range sessions {
		if !allPicked {
			break
		}
		allPicked = slices.Contains(menu.picked, sessionID)
	}
	tabPicked := state.pickedIsTab(menu.picked, active) && (menu.scopeTab || !allPicked)
	if tabPicked {
		allPicked = false
	}
	rows.addStay(components.ContextMenuItem{ID: hitBroadcastMenuAll, Label: m.BroadcastScopeAll, Kind: components.ContextMenuRadio,
		Selected: allPicked, Disabled: on})
	rows.addStay(components.ContextMenuItem{ID: hitBroadcastMenuCurrent, Label: m.BroadcastScopeTab, Kind: components.ContextMenuRadio,
		Selected: tabPicked, Disabled: on})
	rows.separate()
	for _, sessionID := range sessions {
		session, ok := state.sessionByIDPointer(sessionID)
		if !ok {
			continue
		}
		rows.addStay(components.ContextMenuItem{ID: hitBroadcastMenuPanes.At(int(sessionID)), Label: state.broadcastPaneLabel(session), Kind: components.ContextMenuCheckbox,
			Checked: slices.Contains(menu.picked, sessionID), Disabled: on})
	}
	rows.separate()
	// The last row is the broadcast's switch: the panes above choose whom it
	// reaches, and the switch itself starts and stops it. Choosing closes the
	// popover, as the action row did, so typing goes back to the terminal.
	disabled := !on && (pending > 0 || connected < 2)
	rows.add(components.ContextMenuItem{ID: hitBroadcastMenuGo, Label: m.BroadcastTip, Disabled: disabled})
	theme := state.switchTheme()
	switchWidth, switchHeight := components.SwitchExtent(theme, false)
	rows.trailing(switchWidth+4, func(canvas *gfx.Canvas, slot gfx.Rect, _ gfx.Theme) {
		bounds := gfx.Rect{
			X:      slot.X + slot.Width - switchWidth,
			Y:      slot.Y + (slot.Height-switchHeight)/2,
			Width:  switchWidth,
			Height: switchHeight,
		}
		switchControl := components.BeginSwitch(canvas, theme, hitBroadcastMenuSwitch, bounds, on).Label(m.BroadcastTip)
		if disabled {
			switchControl = switchControl.Disabled()
		}
		switchControl.Paint()
	})
	state.declareMenuAt(&menu.open, menu.anchor, false, &rows, func(id gfx.ID) { state.clickBroadcastMenu(id) })
}

// clickBroadcastMenu handles the menu's rows: a pane's checkbox, which leaves
// the menu open, and the switch that starts or stops the broadcast over the
// ticked panes.
func (state *State) clickBroadcastMenu(id gfx.ID) bool {
	menu := &state.broadcastMenu
	if index, ok := id.In(hitBroadcastMenuPanes); ok {
		if state.broadcastOn() || index < 0 {
			return true
		}
		sessionID := uint32(index)
		if _, ok := state.sessionByIDPointer(sessionID); !ok {
			return true
		}
		if at := slices.Index(menu.picked, sessionID); at >= 0 {
			menu.picked = slices.Delete(menu.picked, at, at+1)
		} else {
			menu.picked = append(menu.picked, sessionID)
		}
		menu.scopeTab = false
		return true
	}
	if id == hitBroadcastMenuAll || id == hitBroadcastMenuCurrent {
		if state.broadcastOn() {
			return true
		}
		menu.picked = menu.picked[:0]
		if id == hitBroadcastMenuCurrent {
			menu.picked = state.tabSessionIDs(menu.picked, state.deck.ActiveWorkspace())
			menu.scopeTab = true
			return true
		}
		menu.scopeTab = false
		menu.picked = append(menu.picked, state.broadcastRowSessions()...)
		return true
	}
	if id != hitBroadcastMenuGo && id != hitBroadcastMenuSwitch {
		return false
	}
	m := state.messages.Tools
	menu.open = false
	state.pendingFocus = state.activeTerminalFocusHit()
	if state.broadcastOn() {
		if state.broadcastAll {
			state.clearBroadcast()
		} else {
			state.setTabBroadcast(state.deck.ActiveWorkspace(), false)
		}
		state.status = m.StatusBroadcastOff
		return true
	}
	connected, _ := state.broadcastCount(menu.picked)
	active := state.deck.ActiveWorkspace()
	allSessions := state.broadcastRowSessions()
	// Picking exactly the active tab's panes (via "This tab" or by narrowing the
	// list down to this tab when other tabs exist) starts a tab-scoped broadcast
	// so it stays attached to this tab without overwriting other tabs' broadcasts.
	if state.pickedIsTab(menu.picked, active) && (menu.scopeTab || len(menu.picked) < len(allSessions)) {
		state.clearBroadcastPausedForWorkspace(active)
		state.setTabBroadcast(active, true)
		state.status = fmt.Sprintf(m.StatusBroadcastOnFmt, connected)
		return true
	}
	// Every pane ticked is the broadcast to the whole window, which keeps
	// reaching panes opened after it started; a smaller set is the panes as they
	// are now.
	clear(state.broadcastTabs)
	clear(state.broadcastPaused)
	state.broadcastPanes = nil
	if len(menu.picked) < len(allSessions) {
		state.broadcastPanes = slices.Clone(menu.picked)
	}
	state.broadcastAll = true
	state.status = fmt.Sprintf(m.StatusBroadcastAllOnFmt, connected)
	return true
}

// clickTerminalTools handles the controls of the terminal's tools: color
// scheme cards, highlight rules, snippets and broadcast. It reports whether the
// id was one of them.
func (state *State) clickTerminalTools(id gfx.ID) bool {
	switch {
	case state.clickThemeManagement(id):
	case id == hitBroadcast:
		state.openBroadcastMenu()
	case id == hitBroadcastTab:
		state.toggleBroadcast()
	case id == hitBroadcastAll:
		state.toggleBroadcastAll()
	case id == hitBroadcastPause:
		state.toggleBroadcastPause(state.activeSessionID)
	case state.clickBroadcastMenu(id):
	case state.clickTerminalEncoding(id):
	case id.Scope() == hitSettingsSchemeList || id.Scope() == hitSchemeDrawerList:
		index := item(id)
		if index < state.schemeTotal() {
			schemeID, _, _ := state.schemeAt(index)
			if state.setTerminalScheme(schemeID) {
				state.save()
			}
		}
	case id == hitSchemeBrowseAll:
		state.openSchemeBrowser()
	case id == hitSettingsHighlightToggle:
		if state.setHighlighting(state.highlighting.off) {
			state.save()
		}
	case id == hitAutoLog || id == hitAutoLogFolder:
		state.changeAutoLog(id == hitAutoLog)
	case id == hitAutoLogSegmentMinus:
		state.stepAutoLogFileSize(-autoLogFileSizeStep)
	case id == hitAutoLogSegmentPlus:
		state.stepAutoLogFileSize(autoLogFileSizeStep)
	case id == hitAutoLogSegmentValue:
		state.beginAutoLogFileSizeEdit()
	case id == hitAutoLogKeepMinus:
		state.stepAutoLogKeepFiles(-autoLogKeepStep)
	case id == hitAutoLogKeepPlus:
		state.stepAutoLogKeepFiles(autoLogKeepStep)
	case id == hitAutoLogKeepValue:
		state.beginAutoLogKeepEdit()
	case id == hitAutoLogReveal:
		if dir := state.autoLog.Directory; dir != "" {
			if err := state.options.OpenFolder(dir); err != nil {
				state.showFileReadFailure(state.messages.Tools.AutoLogFolder, err, state.messages.ActionFeedback.ReadFailed)
			}
		}
	case id == hitSettingsOutputSaveTime:
		state.outputSaveTime = !state.outputSaveTime
		state.save()
	case id == hitSettingsGutterDate:
		if state.setTerminalGutterDate(!state.terminalGutterDate) {
			state.save()
		}
	case id == hitSettingsGutterMillis:
		if state.setTerminalGutterMillis(!state.terminalGutterMillis) {
			state.save()
		}
	case id == hitSettingsCursorToggle:
		state.terminalCursorSteady = !state.terminalCursorSteady
		state.save()
	case id == hitSettingsCursorProgram:
		state.terminalCursorProgram = !state.terminalCursorProgram
		state.applyTerminalCursorStyle()
		state.save()
	case id == hitSettingsCopyOnSelect:
		state.terminalCopyOnSelect = !state.terminalCopyOnSelect
		state.save()
	case id == hitSettingsLatencyToggle:
		state.terminalShowLatency = !state.terminalShowLatency
		state.syncLatencyToolbarEntry()
		state.save()
	case id == hitSettingsRightClickPaste:
		state.terminalRightClickPaste = !state.terminalRightClickPaste
		state.save()
	case id == hitSettingsMiddleClickPaste:
		state.terminalMiddleClickPasteOff = !state.terminalMiddleClickPasteOff
		state.save()
	case id == hitSettingsCtrlVPaste:
		state.terminalCtrlVPasteOff = !state.terminalCtrlVPasteOff
		state.save()
	case id == hitSettingsInputClick:
		state.terminalInputClickOff = !state.terminalInputClickOff
		state.save()
	case id == hitSettingsWordWrap:
		state.toggleTerminalWordWrap()
	case id == hitSettingsAlternateScrollback:
		state.terminalAlternateScrollback = !state.terminalAlternateScrollback
		state.applyTerminalScrollback()
		state.save()
	case id == hitSettingsKeepMargins:
		state.terminalKeepMargins = !state.terminalKeepMargins
		state.applyTerminalPadding()
		state.save()
	case id == hitSettingsLigatures:
		state.terminalLigaturesOff = !state.terminalLigaturesOff
		state.save()
	case id == hitSettingsTerminalWheelZoom:
		state.terminalWheelZoomOff = !state.terminalWheelZoomOff
		state.save()
	case id == hitSettingsCommandBlocks:
		state.setTerminalCommandBlocks(!state.terminalCommandBlocks)
	case id == hitSettingsSixelCompatMode:
		state.setTerminalSixelCompatMode(!state.terminalSixelCompatMode)
	case id == hitSettingsShellIntegration:
		state.shellIntegrationOff = !state.shellIntegrationOff
		state.save()
	case id == hitSettingsBellToggle:
		state.terminalBellOff = !state.terminalBellOff
		state.save()
	case id == hitSettingsLinkDetect:
		if state.setTerminalLinkDetection(state.terminalLinkDetectionOff) {
			state.save()
		}
	case id == hitSettingsLinkPlainClick:
		state.terminalLinkPlainClick = !state.terminalLinkPlainClick
		state.save()
	case id == hitSettingsNotifyToggle:
		if state.setNotifications(state.notifyOff) {
			state.save()
		}
	case id == hitSettingsPasteImageToggle:
		if state.setPasteImage(state.pasteImageOff) {
			state.save()
		}
	case id == hitSettingsPasteConfirmToggle:
		state.pasteConfirmOff = !state.pasteConfirmOff
		if state.pasteConfirmOff {
			state.cancelAllPasteQueues()
		}
		state.save()
	case id == hitSettingsCloseConfirmToggle:
		state.closeConfirmOff = !state.closeConfirmOff
		state.save()
	case id == hitSettingsCloseWindowConfirmToggle:
		state.closeWindowConfirmOff = !state.closeWindowConfirmOff
		state.save()
	case id == hitSettingsCopyCredentialConfirmToggle:
		state.copyCredentialConfirmOff = !state.copyCredentialConfirmOff
		state.save()
	case id == hitSettingsPasswordHintToggle:
		if state.setPasswordHint(state.passwordHintOff) {
			state.save()
		}
	case id == hitSettingsProxyConfigure:
		state.openOutboundProxyDialog()
	case id == hitSettingsFontPick:
		state.openFontPicker(false)
	case id == hitSettingsFallbackAdd:
		state.openFontPicker(true)
	case id == hitSettingsFallbackClear:
		if state.clearFallbackFonts() {
			state.save()
		}
	case id == hitImportSessions:
		state.modal = modalImportSessions
	case id == hitImportAgent:
		state.modal = modalImportAgent
	case id == hitSettingsProxyProfilesManage:
		state.openSettingsManage(settingsManageProxyProfiles)
	case id == hitSettingsHostTagsManage:
		state.openSettingsManage(settingsManageHostTags)
	case state.clickProxyProfileSettings(id):
	case state.clickHostTagSettings(id):
	case id == hitSettingsHighlightManage:
		state.openRuleManager(ruleDeleteHighlight)
	case id == hitSettingsTriggerManage:
		state.openRuleManager(ruleDeleteTrigger)
	case id == hitSettingsAutofillManage:
		state.openRuleManager(ruleDeleteAutofill)
	case id == hitSettingsAutofillAdd:
		state.openAutofillDialog(nil)
	case id == hitSettingsAutofillSudo:
		state.openAutofillSudoPreset()
	case id.Scope() == hitAutofillToggleList:
		state.toggleAutofillRule(item(id))
	case id.Scope() == hitAutofillEditList:
		if index := item(id); index >= 0 && index < len(state.autofillRules.rules) {
			state.openAutofillDialog(state.autofillRules.rules[index])
		}
	case id.Scope() == hitAutofillDeleteList:
		state.askDeleteAutofillRule(item(id))
	case id.Scope() == hitSnippetSendList:
		state.sendSnippet(item(id))
		if state.modal == modalNone {
			state.returnKeyboardToTerminal()
		}
	default:
		return false
	}
	return true
}
