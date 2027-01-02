package workbench

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sshconn"
	"motty/internal/vault"
	layoutcore "motty/internal/workspace"
)

// Windows of one process that let a tab move between them. A Group is created
// once and given to every window's Options; each window joins it when it is made
// and leaves when it closes. All windows run on one event-loop thread, so a
// window may call another's methods from its own pointer handler.

// Group is the windows of a process.
type Group struct {
	protection    *applicationProtection
	totp          totpWindows
	sshDebugLog   atomic.Bool
	mu            sync.Mutex
	members       []*State
	historyClears map[string]*historyClearJob
	shareOnce     sync.Once
	shares        *localProxyManager
	// remoteClip is the server files the user copied, from any window. The
	// system clipboard cannot name a server path, so the process keeps them.
	remoteClip    sftpClipboard
	clipboardHold desktopClipboardHold
	// desktopPromise is the remote desktop file promise on the system
	// clipboard, shared so another window's desktop can paste it.
	desktopPromise desktopPromisedClipboard
	// primaryOwner is the terminal that last claimed the process-wide selection.
	primaryOwner terminalPrimaryOwner
	// reportProgress is what the desktop is told about the work the windows are
	// doing, and progressStep is the hundredth of the whole it was last told,
	// with -1 for no bar; progressReported says it was told anything at all.
	reportProgress   func(active int, fraction float32)
	progressStep     int
	progressReported bool
	// The native Dock icon is shared by all workbench windows.
	setDockBadge func(int)
	dockUnread   int
	// x11Remote is the built-in X11 server's TCP listener, which belongs to the
	// process rather than to one window: every window of the group shares it.
	x11Remote *x11RemoteManager
	// autoStartForwardsClaimed is set by the first window that loads the saved
	// forwards, so later windows do not start the same listeners again.
	autoStartForwardsClaimed bool
	// forwardShares are the active port forwards of this process, keyed by the
	// saved forward's ID. They belong to the group because a listener or remote
	// bind can only exist once, whichever window holds the tab.
	forwardShares map[uint32]*forwardShare
	// updateRun is the process's background update download and install. Its
	// directory and installation are shared, so every window works with one run.
	updateRun *updateRun
	// vaultSync tracks the last sync account trusted for each shared Vault
	// pointer in this process, so a newly opened window reusing a stale
	// OpenShared vault inherits stale-credential protection immediately.
	vaultSync map[*vault.Vault]groupVaultSync
	// transferEntryIDs allocates unique transfer entry IDs across all windows
	// in this group so cross-window entries never collide in detached docks or
	// when a tab's transfers are adopted by another window.
	transferEntryIDs atomic.Int64
}

type groupVaultSync struct {
	target syncState
	stale  bool
}

func (g *Group) nextTransferEntryID() int {
	return int(g.transferEntryIDs.Add(1))
}

// NewGroup returns an empty group.
func NewGroup() *Group {
	group := &Group{}
	group.x11Remote = newX11RemoteManager(group, nil)
	return group
}

// claimAutoStartForwards reports whether the calling window is the first in
// this process to start the saved auto-start forwards.
func (group *Group) claimAutoStartForwards() bool {
	group.mu.Lock()
	defer group.mu.Unlock()
	if group.autoStartForwardsClaimed {
		return false
	}
	group.autoStartForwardsClaimed = true
	return true
}

// empty reports whether no window of the group is open.
func (group *Group) empty() bool {
	group.mu.Lock()
	defer group.mu.Unlock()
	return len(group.members) == 0
}

// sharedUpdateRun is the one background update run of the process.
func (group *Group) sharedUpdateRun() *updateRun {
	group.mu.Lock()
	defer group.mu.Unlock()
	if group.updateRun == nil {
		group.updateRun = &updateRun{}
	}
	return group.updateRun
}

// updateWindows lists the windows still able to show the shared update state.
func (group *Group) updateWindows() []*State {
	group.mu.Lock()
	defer group.mu.Unlock()
	windows := make([]*State, 0, len(group.members))
	for _, member := range group.members {
		if member != nil && !member.closed && !member.callbacksClosed.Load() {
			windows = append(windows, member)
		}
	}
	return windows
}

// hasOtherUpdateWindow reports whether another open window would carry on this
// window's background update work when it closes.
func (group *Group) hasOtherUpdateWindow(state *State) bool {
	for _, member := range group.updateWindows() {
		if member != state {
			return true
		}
	}
	return false
}

// remoteClipboard returns the server files the user copied last.
func (group *Group) remoteClipboard() sftpClipboard {
	group.mu.Lock()
	defer group.mu.Unlock()
	return group.remoteClip
}

// setRemoteClipboard replaces the copied server files and repaints every window
// whose paste would now do something different.
func (group *Group) setRemoteClipboard(clip sftpClipboard) {
	group.mu.Lock()
	group.remoteClip = clip
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		member.invalidateSFTPWindows()
	}
}

// clearRemoteClipboardFrom drops the clipboard when view copied it.
func (group *Group) clearRemoteClipboardFrom(view *sftpView) {
	group.mu.Lock()
	if group.remoteClip.view != view {
		group.mu.Unlock()
		return
	}
	group.remoteClip = sftpClipboard{}
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		member.invalidateSFTPWindows()
	}
}

// ClipboardChanged tells every window the system clipboard changed. The
// watcher callback runs on an unspecified thread, so each State's own flag
// does the cross-thread handoff and its Invalidate moves the work to the
// window's thread.
func (group *Group) ClipboardChanged() {
	group.mu.Lock()
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		member.ClipboardChanged()
	}
}

// LocalProxyChanged wakes every live window that may show a shared tunnel. The
// operation belongs to the process rather than to the window which started it.
func (group *Group) LocalProxyChanged() {
	group.mu.Lock()
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		if !member.callbacksClosed.Load() && member.options.Invalidate != nil {
			member.options.Invalidate()
		}
	}
}

// settingsChanged tells every other window that origin changed configuration
// they show too. The windows of one process share one store, so each of them
// reads the change back rather than keeping what it read when it started; what
// each window has open of its own is left alone.
func (group *Group) settingsChanged(origin *State) {
	group.mu.Lock()
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		if member == origin || member.closed || !member.hasStore() || member.callbacksClosed.Load() {
			continue
		}
		if err := member.reloadSettings(); err != nil {
			// The window keeps what it has; its own next save reports the store
			// it cannot read.
			if member.options.Log != nil {
				fmt.Fprintf(member.options.Log, "settings reload: %v\n", err)
			}
		}
		member.invalidateWindow()
	}
}

// recordVaultSync records target as the trusted sync account for opened within
// this process.
func (group *Group) recordVaultSync(opened *vault.Vault, target syncState) {
	if group == nil || opened == nil {
		return
	}
	group.mu.Lock()
	if group.vaultSync == nil {
		group.vaultSync = make(map[*vault.Vault]groupVaultSync)
	}
	group.vaultSync[opened] = groupVaultSync{target: target, stale: false}
	group.mu.Unlock()
}

// markVaultSyncStale marks opened as holding credentials that may no longer
// match the shared store, so any new window reusing opened starts blocked too.
func (group *Group) markVaultSyncStale(opened *vault.Vault) {
	if group == nil || opened == nil {
		return
	}
	group.mu.Lock()
	if group.vaultSync == nil {
		group.vaultSync = make(map[*vault.Vault]groupVaultSync)
	}
	entry := group.vaultSync[opened]
	entry.stale = true
	group.vaultSync[opened] = entry
	group.mu.Unlock()
}

// observeVaultSyncOnRestore checks target against what this process already
// knows about opened: the first window registers target, while a later window
// reusing the same in-memory vault for a different target (or an already stale
// vault) inherits stale-credential protection.
func (group *Group) observeVaultSyncOnRestore(opened *vault.Vault, target syncState) (stale bool) {
	if group == nil || opened == nil {
		return false
	}
	group.mu.Lock()
	defer group.mu.Unlock()
	if group.vaultSync == nil {
		group.vaultSync = make(map[*vault.Vault]groupVaultSync)
	}
	entry, exists := group.vaultSync[opened]
	if !exists {
		group.vaultSync[opened] = groupVaultSync{target: target, stale: false}
		return false
	}
	if entry.stale || !entry.target.sameRevision(target) {
		entry.stale = true
		group.vaultSync[opened] = entry
		return true
	}
	return false
}

// syncAccountSaved notifies sibling windows that origin itself persisted fresh
// sync credentials into their shared vault and config store.
func (group *Group) syncAccountSaved(origin *State) {
	if group == nil || origin == nil || origin.secrets.vault == nil || origin.sync.staleCredentials {
		return
	}
	group.recordVaultSync(origin.secrets.vault, origin.sync)
	group.mu.Lock()
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		if member == origin || member.closed || member.callbacksClosed.Load() {
			continue
		}
		if member.secrets.vault == origin.secrets.vault && member.sync.sameRevision(origin.sync) {
			member.sync.staleCredentials = false
		}
	}
}

// syncVaultCleared clears stale-credential state across windows sharing a vault
// that origin just emptied with Vault.Clear, after refreshing their sync config.
func (group *Group) syncVaultCleared(origin *State) {
	if group == nil || origin == nil || origin.secrets.vault == nil {
		return
	}
	group.recordVaultSync(origin.secrets.vault, origin.sync)
	group.mu.Lock()
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		if member == origin || member.closed || member.callbacksClosed.Load() {
			continue
		}
		if member.secrets.vault != origin.secrets.vault {
			continue
		}
		if err := member.refreshSyncScopeFromStore(); err == nil && member.sync.sameRevision(origin.sync) {
			member.sync.staleCredentials = false
		}
	}
}

// assistantChoicesChanged tells every other window that origin changed a
// database-backed assistant choice that does not reconfigure the MCP servers,
// such as which client configuration the page shows. A window that has not
// opened the assistant keeps its store closed and reads the choice when it does.
func (group *Group) assistantChoicesChanged(origin *State) {
	group.mu.Lock()
	members := make([]*State, len(group.members))
	copy(members, group.members)
	group.mu.Unlock()
	for _, member := range members {
		if member == origin || member.closed || member.callbacksClosed.Load() || member.ai.store == nil {
			continue
		}
		member.reloadAISettings()
		member.invalidateWindow()
	}
}

// liveSessionCount is how many sessions in all the windows still hold a
// connection a restart would end. A tab whose connection already ended is not
// one: it is restored after the restart and has nothing left to disconnect.
func (group *Group) liveSessionCount() int {
	group.mu.Lock()
	defer group.mu.Unlock()
	count := 0
	for _, member := range group.members {
		count += member.liveSessionCount()
	}
	return count
}

// liveSessionCount is how many of this window's sessions a restart would end:
// one that is connecting or connected, or one whose shell ended but whose file
// panel still uses the connection. An ended connection leaves only a tab to
// restore, so it is not counted.
func (state *State) liveSessionCount() int {
	count := 0
	for index := range state.sessions {
		session := &state.sessions[index]
		switch workspaceSessionState(session) {
		case workspacePanePending, workspacePaneConnected:
			count++
		case workspacePaneSettled:
			// The shell ended, but a file panel may still be transferring over
			// the same connection; a restart ends that work too.
			if session.keptAfterShell || state.connectionInUse(session) {
				count++
			}
		}
	}
	return count
}

func (group *Group) join(state *State) {
	group.mu.Lock()
	group.members = append(group.members, state)
	job := group.historyClears[state.historyPath()]
	group.mu.Unlock()
	if job != nil {
		// Only a clear still running concerns a window that opens now.
		select {
		case <-job.done:
			job = nil
		default:
		}
	}
	state.history.clear = job
	if job != nil {
		job.subscribe(state.options.Invalidate)
	}
	state.syncSharedForwards()
}

func (group *Group) leave(state *State) {
	group.mu.Lock()
	left := false
	for index, member := range group.members {
		if member == state {
			group.members = slices.Delete(group.members, index, index+1)
			left = true
			break
		}
	}
	removedShare := false
	for id, share := range group.forwardShares {
		if share != nil && share.owner == state {
			delete(group.forwardShares, id)
			removedShare = true
		}
	}
	var remaining []*State
	if removedShare || left {
		remaining = append(remaining, group.members...)
	}
	group.mu.Unlock()
	if removedShare {
		for _, member := range remaining {
			if member == nil || member == state || member.closed || member.callbacksClosed.Load() {
				continue
			}
			member.syncSharedForwards()
			if member.options.Invalidate != nil {
				member.options.Invalidate()
			}
		}
	}
	if left {
		for _, member := range remaining {
			if member == nil || member == state || member.closed || member.callbacksClosed.Load() {
				continue
			}
			if member.sftpWorkspace != nil {
				member.sftpWorkspace.transferDock.dropState(state)
			}
			member.invalidateDetachedSFTPWorkspace()
		}
		// The work the window was doing left with it: the icon stands for the
		// windows that remain.
		group.reportTransferProgress()
		group.refreshTerminalDockBadge()
	}
}

// windowAt is the window other than state whose content area holds the screen
// point, if any. Hidden and closed windows hold nothing.
func (group *Group) windowAt(state *State, at gfx.Point) *State {
	group.mu.Lock()
	members := append([]*State(nil), group.members...)
	group.mu.Unlock()
	for _, member := range members {
		if member == state || member.closed || member.frame == nil || (member.windowVisible != nil && !member.windowVisible()) {
			continue
		}
		if frame, ok := member.frame(); ok && pointInRect(at.X, at.Y, frame) {
			return member
		}
	}
	return nil
}

// SetWindow tells the state where its window is: frame is the content area in
// screen coordinates (app.Window.Frame) and visible says the window is on
// screen. Without it the window cannot be a drop target for another window's
// tab. Call it once the window exists.
func (state *State) SetWindow(frame func() (gfx.Rect, bool), visible func() bool) {
	state.frame, state.windowVisible = frame, visible
}

// dropStates are this window and the group's other windows, this one first.
func (state *State) dropStates() []*State {
	states := []*State{state}
	group := state.options.Group
	if group == nil {
		return states
	}
	group.mu.Lock()
	members := append([]*State(nil), group.members...)
	group.mu.Unlock()
	for _, member := range members {
		if member != state {
			states = append(states, member)
		}
	}
	return states
}

// sftpWorkspaceDropTarget is the SFTP workspace tab of another main window
// under a screen point, and where in its visible folder a file drag would land.
type sftpWorkspaceDropTarget struct {
	window *sftpWindow
	side   int
	tabID  uint64
	target string
	row    int
}

// workspaceDropTargetAt finds another main window's SFTP workspace under a
// screen point. Every visible pane and sub-tab in that workspace is a target;
// the source window chooses which state owns the transfer.
func (state *State) workspaceDropTargetAt(at gfx.Point, exclude *sftpWindow) (sftpWorkspaceDropTarget, bool) {
	for _, member := range state.dropStates() {
		if member == nil || member == state || member.closed || member.terminalOnly || member.activeSection != sectionSFTP {
			continue
		}
		if member.windowVisible != nil && !member.windowVisible() {
			continue
		}
		w := member.sftpWorkspace
		if w == nil || w.closed || w == exclude || member.frame == nil {
			continue
		}
		frame, ok := member.frame()
		if !ok || !pointInRect(at.X, at.Y, frame) {
			continue
		}
		x, y := at.X-frame.X, at.Y-frame.Y
		if tab, side, dir, valid := w.subtabDropTarget(x, y, 0); valid {
			return sftpWorkspaceDropTarget{window: w, side: side, tabID: tab.id, target: dir, row: -1}, true
		}
		for side := range 2 {
			target, row, valid := w.dropTargetSide(side, x, y)
			if !valid {
				continue
			}
			tab := w.visibleTabOn(side)
			if tab == nil {
				continue
			}
			return sftpWorkspaceDropTarget{window: w, side: side, target: target, row: row}, true
		}
	}
	return sftpWorkspaceDropTarget{}, false
}

// terminalPaneAtScreen is the live terminal under a screen point in any main
// window, with the window it belongs to and the pane it fills. Only a window
// showing its terminal page has one; a file tab takes the whole page.
func (state *State) terminalPaneAtScreen(at gfx.Point) (*State, *Session, gfx.Rect, bool) {
	for _, member := range state.dropStates() {
		if member == nil || member.closed || (member.windowVisible != nil && !member.windowVisible()) {
			continue
		}
		if member.frame == nil || !member.terminalPage() {
			continue
		}
		frame, ok := member.frame()
		if !ok || !pointInRect(at.X, at.Y, frame) {
			continue
		}
		session, bounds, ok := member.terminalPaneAt(at.X-frame.X, at.Y-frame.Y)
		if !ok {
			continue
		}
		return member, session, bounds, true
	}
	return nil, nil, gfx.Rect{}, false
}

// SetShortcutCapture gives the state the window's way of taking the system's shortcuts (the
// Windows key and its chords, Alt+Tab, Ctrl+Esc) for itself while it has the keyboard focus. The
// state asks for them only while a remote desktop holds the keyboard.
func (state *State) SetShortcutCapture(capture func(bool) error) {
	state.systemKeys.take = capture
}

// tabPayload is a tab on its way from one window to another: its panes' layout
// and the live sessions in them. Nothing in it is closed or copied; the sessions
// are the ones the user was working in.
type tabPayload struct {
	totpCanceled    bool
	title           string
	dto             layoutcore.WorkspaceDTO
	sessions        []Session
	transfers       []transferEntry
	managed         bool
	managedLayout   layoutcore.LayoutSpec
	temporaryLayout layoutcore.LayoutSpec
	temporary       bool
}

// detachWorkspace takes a tab out of this window without ending its sessions.
func (state *State) detachWorkspace(id layoutcore.WorkspaceID) (*tabPayload, bool) {
	// Sessions may leave this window with the tab; the watcher follows what is
	// left here.
	defer state.syncLinkWatch()
	dto, ok := state.deck.ExportWorkspace(id)
	if !ok {
		return nil, false
	}
	for _, pane := range dto.Panes {
		session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
		// The HTTP caller is still waiting for a handle in this window.
		// Moving the tab would renumber the session before delivery.
		if ok && session.mcpDuplicate != nil {
			state.status = state.messages.Tools.TabMoveOpening
			return nil, false
		}
		// A transfer in progress owns the stream and cannot follow the tab.
		if ok && session.transferBusy() {
			state.status = state.messages.Tools.TabMoveBusy
			return nil, false
		}
	}
	payload := &tabPayload{title: dto.Title, dto: dto}
	payload.managedLayout, payload.managed = state.managedWorkspaceLayouts[id]
	payload.temporaryLayout, payload.temporary = state.temporaryWorkspaceLayouts[id]
	for _, pane := range dto.Panes {
		if pane.SessionID == 0 {
			continue
		}
		for index := range state.sessions {
			if state.sessions[index].ID == uint32(pane.SessionID) {
				payload.sessions = append(payload.sessions, state.sessions[index])
			}
		}
	}
	for index := range payload.sessions {
		session := &payload.sessions[index]
		// Pending ADB control callbacks belong to the old window and session ID.
		if view := session.remoteLogs; view != nil && view.logcat != nil {
			lc := view.logcat
			lc.processMenu = false
			lc.stopProcessList()
			retrackPkg, retrackBuf := lc.retrackPackage, lc.retrackBuffer
			wasRetracking := lc.retracking
			lc.stopRetrack()
			if wasRetracking {
				// The new window resumes the wait after the tab arrives.
				lc.retracking, lc.retrackPackage, lc.retrackBuffer = true, retrackPkg, retrackBuf
			}
			if lc.clearing {
				session.stopRemoteLogs()
			} else if lc.resolvingPID {
				if lc.lookupCancel != nil {
					lc.lookupCancel()
					lc.lookupCancel = nil
				}
				lc.resolvingPID = false
				lc.lookupPackage = ""
				lc.lookupGen++
			}
		}
		payload.transfers = state.detachTransfers(session.files, payload.transfers)
		// What belongs to this window rather than to the session ends here: the
		// reconnect timer, the port forwards that were opened through it, the
		// files open in an outside editor, and a dialog about it.
		state.cancelReconnect(session)
		// The wake callback and monotonic deadline belong to this window.
		if session.term != nil && session.term.totpWait != nil {
			session.term.cancelTOTPWait()
			payload.totpCanceled = true
		}
		state.stopSessionForwards(session.ID, false)
		state.dropExternalEdits(session.ID)
		if state.modalSession == session.ID {
			state.closeModal()
		}
		// A file panel's own connection is not a tab, but its prompt is just as
		// much this window's while the tab is here.
		if files := session.files; files != nil && files.dedicated != nil && state.modalSession == files.dedicated.session.ID {
			state.closeModal()
		}
		state.closeSessionAuxModals(session)
		state.clearWorkspaceBroadcast(id)
	}
	if state.sessionLogs.queue != nil {
		fence := state.sessionLogs.queue.Fence()
		for i := range payload.sessions {
			payload.sessions[i].logBarrier = combineLogBarriers(payload.sessions[i].logBarrier, fence)
		}
	}
	_, _ = state.deck.RemoveWorkspace(id, nil)
	delete(state.temporaryWorkspaceLayouts, id)
	delete(state.managedWorkspaceLayouts, id)
	kept := state.sessions[:0]
	for _, session := range state.sessions {
		if !payloadHolds(payload, session.ID) {
			kept = append(kept, session)
		}
	}
	for index := len(kept); index < len(state.sessions); index++ {
		state.sessions[index] = Session{}
	}
	state.sessions = kept
	state.syncActiveSession()
	if state.deck.ActiveWorkspace() == 0 {
		state.setActiveSection(sectionHosts)
		state.activeSessionID = 0
	}
	state.rebuildTabOptions()
	state.refreshWorkspaceViews()
	state.fitTerminals()
	state.fitSFTP(state.viewport)
	state.save()
	return payload, true
}

func payloadHolds(payload *tabPayload, id uint32) bool {
	for _, session := range payload.sessions {
		if session.ID == id {
			return true
		}
	}
	return false
}

// attachPayload puts a tab from another window here: as a tab at drop's place
// among the tabs, or docked beside a pane. It reports whether it did; on false
// nothing here changed.
func (state *State) attachPayload(payload *tabPayload, drop tabDrop) bool {
	// Live sessions may arrive with the tab; the watcher has to start here even
	// if no connection status wakes the window afterwards.
	defer state.syncLinkWatch()
	if payload == nil || len(payload.sessions) == 0 && len(payload.dto.Panes) == 0 {
		return false
	}
	dockInto := state.deck.ActiveWorkspace()
	docking := drop.kind == dropDock && dockInto != 0
	if docking && len(state.deck.Panes(dockInto, nil))+len(payload.dto.Panes) > state.workspacePanes() {
		return false
	}
	// The sessions get this window's identifiers.
	renamed := make(map[layoutcore.SessionID]layoutcore.SessionID, len(payload.sessions))
	added := make([]uint32, 0, len(payload.sessions))
	for _, session := range payload.sessions {
		old := session.ID
		session.ID = state.nextSessionID
		if session.tabShare != nil {
			session.tabShare.id = session.ID
		}
		state.nextSessionID++
		renamed[layoutcore.SessionID(old)] = layoutcore.SessionID(session.ID)
		session.paneSlot = 0
		if session.relay == nil {
			session.relay = newNotifyRelay(state.options.Invalidate)
		} else {
			session.relay.set(state.options.Invalidate)
		}
		if session.HostID != localHostID {
			session.HostID = 0
			if host, ok := state.hostByCatalogID(session.host.CatalogID); ok && session.host.CatalogID != "" {
				session.HostID = host.ID
			}
		}
		session.Title = cleanSessionTitle(session.Title)
		session.Mention = state.uniqueMentionName(session.Title, session.ID)
		state.sessions = append(state.sessions, session)
		moved := &state.sessions[len(state.sessions)-1]
		moved.paneSlot = state.claimPaneSlot()
		if files := moved.files; files != nil && files.dedicated != nil {
			// The hidden prompt session takes this window's numbering, so its
			// number cannot collide with a tab that arrives later.
			files.dedicated.session.ID = state.nextSessionID
			state.nextSessionID++
		}
		if moved.term != nil {
			// What the terminal kept of the window it left: its row cache is made
			// for that window's look, and its callbacks and text handlers name
			// that window and the session's old number.
			moved.term.cache = rowCache{}
			moved.term.input.OnEvent = nil
			moved.term.find.input.OnEvent = nil
			state.configureTerminal(moved)
		}
		if view := moved.remoteLogs; view != nil && view.logcat != nil {
			view.logcat.setStreamPost(func(fn func(*State)) { state.aiPost(fn) })
		}
		added = append(added, session.ID)
	}
	// A multiplexer tab names the tab it was opened from by that window's
	// number: it follows the move when that tab came along, and is forgotten
	// otherwise, so it never names an unrelated tab here.
	for _, id := range added {
		moved, ok := state.sessionByIDPointer(id)
		if !ok {
			continue
		}
		// A check the window it left was making answers there, and finds no
		// tab by the number it had: the tab here is not waiting for it.
		wasChecking := moved.muxChecking
		moved.muxChecking = false
		if wasChecking && moved.muxName != "" && moved.conn != nil && moved.term != nil && moved.term.shell == nil && moved.term.opening == nil &&
			!moved.term.ended && moved.conn.Status().Phase == sshconn.PhaseConnected {
			// It was looking for its session before its shell opened: look
			// again here, and open it.
			moved.muxCheckOnOpen = true
			state.openShell(moved)
		}
		if moved.muxSource != 0 {
			source, came := renamed[layoutcore.SessionID(moved.muxSource)]
			moved.muxSource = 0
			if came {
				moved.muxSource = uint32(source)
			}
		}
	}
	index := len(state.workspaceTabs)
	newPlace, hasNewPlace := -1, false
	if drop.kind == dropReorder {
		index = drop.boundary
		if !docking {
			newPlace, hasNewPlace = state.settingsPlaceAfterWorkspaceDrop(drop, 0)
		}
	}
	id, err := state.deck.Import(payload.dto, renamed, index)
	if err != nil {
		keep := len(state.sessions) - len(added)
		clear(state.sessions[keep:])
		state.sessions = state.sessions[:keep]
		state.nextSessionID -= uint32(len(added))
		return false
	}
	if docking {
		destinationIdentity := state.workspaceIdentity(dockInto)
		wasSingle := len(state.deck.Panes(dockInto, nil)) == 1 && !state.workspacePreservesTitle(dockInto)
		sourceIdentity := workspaceIdentity{
			managed:         payload.managed,
			managedLayout:   payload.managedLayout,
			temporary:       payload.temporary,
			temporaryLayout: payload.temporaryLayout,
		}
		if _, err := state.deck.Dock(dockInto, id, drop.pane, drop.edge.axis(), drop.edge.placement()); err != nil {
			_, _ = state.deck.RemoveWorkspace(id, nil)
			state.deck.ActivateWorkspace(dockInto)
			delete(state.temporaryWorkspaceLayouts, id)
			delete(state.managedWorkspaceLayouts, id)
			keep := len(state.sessions) - len(added)
			clear(state.sessions[keep:])
			state.sessions = state.sessions[:keep]
			state.nextSessionID -= uint32(len(added))
			return false
		}
		state.restoreWorkspaceIdentity(dockInto, mergeWorkspaceIdentities(destinationIdentity, sourceIdentity))
		if wasSingle && !state.workspacePreservesTitle(dockInto) {
			_ = state.deck.SetNamed(dockInto, false)
		}
		state.syncWorkspaceAutoTitle(dockInto)
		id = dockInto
	} else {
		state.restoreWorkspaceIdentity(id, workspaceIdentity{
			managed:         payload.managed,
			managedLayout:   payload.managedLayout,
			temporary:       payload.temporary,
			temporaryLayout: payload.temporaryLayout,
		})
	}
	for _, sessionID := range added {
		if moved, ok := state.sessionByIDPointer(sessionID); ok {
			if moved.term != nil && moved.term.outputLog.auto != nil {
				moved.term.outputLog.auto.owner.Store(state)
			}
			state.renameSession(moved, moved.Title)
			state.resumeADBLogcatAfterAttach(moved)
		}
	}
	state.adoptTransfers(payload.transfers)
	state.syncActiveSession()
	state.setActiveSection(sectionTerminal)
	state.rebuildTabOptions()
	if hasNewPlace {
		state.placeSettingsTab(newPlace)
	}
	state.refreshWorkspaceViews()
	state.fitWorkspaceTerminals(id)
	state.fitSFTP(state.viewport)
	if payload.totpCanceled {
		state.status = state.messages.Autofill.StatusTOTPCanceled
	}
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
	return true
}

// workspaceIdentity is the in-memory metadata attached to one workspace tab.
type workspaceIdentity struct {
	managed         bool
	managedLayout   layoutcore.LayoutSpec
	temporary       bool
	temporaryLayout layoutcore.LayoutSpec
}

func (state *State) workspaceIdentity(id layoutcore.WorkspaceID) workspaceIdentity {
	layout, managed := state.managedWorkspaceLayouts[id]
	temporaryLayout, temporary := state.temporaryWorkspaceLayouts[id]
	return workspaceIdentity{
		managed: managed, managedLayout: layout,
		temporary: temporary, temporaryLayout: temporaryLayout,
	}
}

func (state *State) restoreWorkspaceIdentity(id layoutcore.WorkspaceID, identity workspaceIdentity) {
	delete(state.managedWorkspaceLayouts, id)
	delete(state.temporaryWorkspaceLayouts, id)
	if identity.managed {
		state.managedWorkspaceLayouts[id] = identity.managedLayout
	}
	if identity.temporary {
		state.temporaryWorkspaceLayouts[id] = identity.temporaryLayout
	}
}

// mergeWorkspaceIdentities keeps the destination's managed layout when it has
// one. A temporary source keeps the saved-template action after the dock.
func mergeWorkspaceIdentities(destination, source workspaceIdentity) workspaceIdentity {
	result := destination
	if !result.managed && source.managed {
		result.managed, result.managedLayout = true, source.managedLayout
	}
	if source.temporary || destination.temporary {
		result.temporary = true
		if !result.managed {
			result.managed = true
			switch {
			case destination.temporary && destination.temporaryLayout.Kind != 0:
				result.managedLayout = destination.temporaryLayout
			case source.temporary && source.temporaryLayout.Kind != 0:
				result.managedLayout = source.temporaryLayout
			}
		}
		result.temporaryLayout = result.managedLayout
	}
	return result
}

func combineLogBarriers(previous, current <-chan struct{}) <-chan struct{} {
	if previous == nil {
		return current
	}
	if current == nil {
		return previous
	}
	done := make(chan struct{})
	go func() {
		<-previous
		<-current
		close(done)
	}()
	return done
}
