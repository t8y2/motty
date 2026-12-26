package workbench

import (
	"slices"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	layoutcore "motty/internal/workspace"
)

// The unified terminal side drawer hosts the terminal tools — system monitor,
// file transfer, scripts, AI assistant and notes — inside one dockable panel
// with a shared tab header. It is an opt-in layout mode controlled from
// Settings > Terminal > Side drawer; while off, each panel keeps its own
// independent dock edge and behavior unchanged.

var sideDrawerHits = tree.Feature("side-drawer")

var (
	hitSideDrawerDivider = tree.ID(sideDrawerHits, "divider")
	hitSideDrawerClose   = tree.ID(sideDrawerHits, "close")
	hitSideDrawerMore    = tree.ID(sideDrawerHits, "more")
	hitSideDrawerDock    = tree.ID(sideDrawerHits, "dock")
	hitSideDrawerSurface = tree.ID(sideDrawerHits, "surface")
	hitSideDrawerTab     = tree.Sub(sideDrawerHits, tree.Name("tab"))
)

const (
	sideDrawerDefaultWidth = float32(360)
	sideDrawerMinWidth     = float32(260)
	sideDrawerMaxWidth     = float32(720)
	sideDrawerMaxShare     = float32(0.55)
	sideDrawerTabButton    = float32(28)
	sideDrawerTabGap       = float32(4)
)

// sideDrawerTab identifies one tool hosted inside the unified side drawer.
type sideDrawerTab uint8

const (
	drawerTabMonitor sideDrawerTab = iota
	drawerTabFiles
	drawerTabCommands
	drawerTabAssistant
	drawerTabNotes
	drawerTabCount
)

type sideDrawerTabSpec struct {
	tab  sideDrawerTab
	key  string
	icon uint8
}

// sideDrawerCatalog lists the built-in drawer tools in their default order.
var sideDrawerCatalog = [drawerTabCount]sideDrawerTabSpec{
	{tab: drawerTabMonitor, key: "monitor", icon: iconGauge},
	{tab: drawerTabFiles, key: "files", icon: iconFolderOpen},
	{tab: drawerTabCommands, key: "commands", icon: iconPlay},
	{tab: drawerTabAssistant, key: "assistant", icon: iconBot},
	{tab: drawerTabNotes, key: "notes", icon: iconNotebook},
}

// sideDrawerTabChoices lists every tab for settings controls.
var sideDrawerTabChoices = [drawerTabCount]sideDrawerTab{
	drawerTabMonitor,
	drawerTabFiles,
	drawerTabCommands,
	drawerTabAssistant,
	drawerTabNotes,
}

// sideDrawerEdgeChoices lists the three edges the unified drawer may dock to.
var sideDrawerEdgeChoices = [3]components.DockEdge{
	components.DockLeft,
	components.DockRight,
	components.DockBottom,
}

// sideDrawerTabPref stores the order and visibility of one drawer tab.
type sideDrawerTabPref struct {
	Key     string `json:"key"`
	Enabled bool   `json:"enabled"`
}

func (tab sideDrawerTab) key() string {
	if int(tab) < len(sideDrawerCatalog) {
		return sideDrawerCatalog[tab].key
	}
	return sideDrawerCatalog[drawerTabMonitor].key
}

func (tab sideDrawerTab) icon() uint8 {
	if int(tab) < len(sideDrawerCatalog) {
		return sideDrawerCatalog[tab].icon
	}
	return sideDrawerCatalog[drawerTabMonitor].icon
}

func sideDrawerTabFromKey(key string) (sideDrawerTab, bool) {
	for _, spec := range sideDrawerCatalog {
		if spec.key == key {
			return spec.tab, true
		}
	}
	return drawerTabMonitor, false
}

func normalizeSideDrawerTab(key string) sideDrawerTab {
	if tab, ok := sideDrawerTabFromKey(key); ok {
		return tab
	}
	return drawerTabMonitor
}

func defaultSideDrawerTabs() []sideDrawerTabPref {
	out := make([]sideDrawerTabPref, len(sideDrawerCatalog))
	for i, spec := range sideDrawerCatalog {
		out[i] = sideDrawerTabPref{Key: spec.key, Enabled: true}
	}
	return out
}

// normalizeSideDrawerTabs validates a saved tab list, dropping unknown or
// duplicate entries, appending newly introduced built-in tabs, and ensuring at
// least one tab remains enabled.
func normalizeSideDrawerTabs(entries []sideDrawerTabPref) []sideDrawerTabPref {
	if len(entries) == 0 {
		return nil
	}
	out := make([]sideDrawerTabPref, 0, len(sideDrawerCatalog))
	seen := [drawerTabCount]bool{}
	for _, entry := range entries {
		tab, ok := sideDrawerTabFromKey(entry.Key)
		if !ok || seen[tab] {
			continue
		}
		seen[tab] = true
		out = append(out, sideDrawerTabPref{Key: specKey(tab), Enabled: entry.Enabled})
	}
	for _, spec := range sideDrawerCatalog {
		if !seen[spec.tab] {
			out = append(out, sideDrawerTabPref{Key: spec.key, Enabled: true})
		}
	}
	anyEnabled := false
	for _, entry := range out {
		if entry.Enabled {
			anyEnabled = true
			break
		}
	}
	if !anyEnabled && len(out) > 0 {
		out[0].Enabled = true
	}
	if isDefaultSideDrawerTabs(out) {
		return nil
	}
	return out
}

func specKey(tab sideDrawerTab) string {
	return sideDrawerCatalog[tab].key
}

func isDefaultSideDrawerTabs(entries []sideDrawerTabPref) bool {
	if len(entries) != len(sideDrawerCatalog) {
		return false
	}
	for i, spec := range sideDrawerCatalog {
		if entries[i].Key != spec.key || !entries[i].Enabled {
			return false
		}
	}
	return true
}

// sideDrawerWorkspace keeps one workspace tab's drawer visibility and active
// tool, plus whether auto-open has already run for it.
type sideDrawerWorkspace struct {
	open        bool
	tab         sideDrawerTab
	initialized bool
}

// sideDrawerState holds the unified drawer's preferences and runtime layout.
type sideDrawerState struct {
	enabled           bool
	autoOpenRemote    bool
	autoOpenRemoteSet bool
	autoOpenLocal     bool
	defaultTab        sideDrawerTab
	tabs              []sideDrawerTabPref
	width             float32

	workspaces map[layoutcore.WorkspaceID]*sideDrawerWorkspace

	// Runtime paint state, refreshed each frame.
	rect           gfx.Rect
	bodyRect       gfx.Rect
	docked         bool
	drawerOpen     bool
	overflowOpen   bool
	dockMenuOpen   bool
	overflowAnchor ui.Box
	dockMenuAnchor ui.Box
	overflowTabs   [drawerTabCount]sideDrawerTab
	overflowCount  int
}

func (state *State) sideDrawerTabLabel(tab sideDrawerTab) string {
	m := state.messages.SideDrawer
	switch tab {
	case drawerTabFiles:
		return m.TabFiles
	case drawerTabCommands:
		return m.TabCommands
	case drawerTabAssistant:
		return m.TabAssistant
	case drawerTabNotes:
		return m.TabNotes
	default:
		return m.TabMonitor
	}
}

func (state *State) sideDrawerEdgeLabel(edge components.DockEdge) string {
	m := state.messages.SideDrawer
	switch edge {
	case components.DockLeft:
		return m.DockLeft
	case components.DockBottom:
		return m.DockBottom
	default:
		return m.DockRight
	}
}

// sideDrawerEntries returns the ordered drawer tab preferences, falling back to
// the built-in defaults when untouched.
func (state *State) sideDrawerEntries() []sideDrawerTabPref {
	if len(state.sideDrawer.tabs) == 0 {
		return defaultSideDrawerTabs()
	}
	return state.sideDrawer.tabs
}

// sideDrawerTabEnabled reports whether tab is turned on in settings.
func (state *State) sideDrawerTabEnabled(tab sideDrawerTab) bool {
	if len(state.sideDrawer.tabs) == 0 {
		return true
	}
	key := tab.key()
	for _, entry := range state.sideDrawer.tabs {
		if entry.Key == key {
			return entry.Enabled
		}
	}
	return true
}

// sideDrawerActive reports whether the unified terminal side drawer mode is in
// effect for the current page.
func (state *State) sideDrawerActive() bool {
	return state.sideDrawer.enabled && !state.terminalOnly && state.terminalPage()
}

func (state *State) sideDrawerWorkspace(id layoutcore.WorkspaceID, create bool) *sideDrawerWorkspace {
	if id == 0 {
		return nil
	}
	if state.sideDrawer.workspaces == nil {
		if !create {
			return nil
		}
		state.sideDrawer.workspaces = make(map[layoutcore.WorkspaceID]*sideDrawerWorkspace)
	}
	ws := state.sideDrawer.workspaces[id]
	if ws == nil && create {
		ws = &sideDrawerWorkspace{tab: state.sideDrawer.defaultTab}
		state.sideDrawer.workspaces[id] = ws
	}
	return ws
}

// sideDrawerOpenFor reports whether workspace has the unified drawer open.
func (state *State) sideDrawerOpenFor(id layoutcore.WorkspaceID) bool {
	if !state.sideDrawer.enabled || state.terminalOnly {
		return false
	}
	ws := state.sideDrawerWorkspace(id, false)
	return ws != nil && ws.open
}

// sideDrawerOpen reports whether the unified drawer is currently visible on the
// active terminal workspace.
func (state *State) sideDrawerOpen() bool {
	return state.sideDrawerActive() && state.sideDrawerOpenFor(state.deck.ActiveWorkspace())
}

// sideDrawerTabFor returns the active tool tab for workspace.
func (state *State) sideDrawerTabFor(id layoutcore.WorkspaceID) sideDrawerTab {
	if ws := state.sideDrawerWorkspace(id, false); ws != nil {
		return ws.tab
	}
	return state.sideDrawer.defaultTab
}

// sideDrawerHosting reports whether tab is actively shown inside the unified
// drawer on the current terminal page.
func (state *State) sideDrawerHosting(tab sideDrawerTab) bool {
	return state.sideDrawerOpen() && state.sideDrawerTabFor(state.deck.ActiveWorkspace()) == tab
}

// sideDrawerHostingFor reports whether workspace hosts tab in its open unified
// drawer.
func (state *State) sideDrawerHostingFor(id layoutcore.WorkspaceID, tab sideDrawerTab) bool {
	return state.sideDrawerOpenFor(id) && state.sideDrawerTabFor(id) == tab
}

// sideDrawerTabAvailable reports whether tab makes sense for session.
func (state *State) sideDrawerTabAvailable(tab sideDrawerTab, session *Session) bool {
	if state.elevated && (tab == drawerTabAssistant || tab == drawerTabNotes) {
		return false
	}
	switch tab {
	case drawerTabMonitor:
		// Offer the monitor tab as soon as a monitor-capable session is bound
		// (even while the SSH handshake is still in progress) so auto-open does
		// not fall back to Files before PhaseConnected; ensureMonitor begins
		// sampling as soon as the session connects.
		return session == nil || session.isLocal() || session.hasServer()
	case drawerTabFiles:
		return session == nil || session.canBrowseFiles()
	case drawerTabCommands:
		if session != nil && session.host.isDesktop() {
			return false
		}
		return true
	default:
		return true
	}
}

// sideDrawerVisibleTabs appends the tabs shown in the header for session in the
// user's configured order. If active is hidden in preferences it is still kept
// reachable while selected.
func (state *State) sideDrawerVisibleTabs(dst []sideDrawerTab, session *Session, active sideDrawerTab) []sideDrawerTab {
	dst = dst[:0]
	entries := state.sideDrawerEntries()
	for _, entry := range entries {
		if !entry.Enabled {
			continue
		}
		tab, ok := sideDrawerTabFromKey(entry.Key)
		if !ok || !state.sideDrawerTabAvailable(tab, session) {
			continue
		}
		dst = append(dst, tab)
	}
	if state.sideDrawerTabAvailable(active, session) && !slices.Contains(dst, active) {
		dst = append(dst, active)
	}
	return dst
}

// sideDrawerPreferredWidth returns the width the unified drawer asks for inside
// room, clamped to its limits.
func (state *State) sideDrawerPreferredWidth(room float32) float32 {
	width := state.sideDrawer.width
	if width <= 0 {
		width = sideDrawerDefaultWidth
	}
	most := sideDrawerMaxWidth
	if room > 0 {
		most = min(most, max(room*sideDrawerMaxShare, sideDrawerMinWidth))
	}
	return min(max(width, sideDrawerMinWidth), most)
}

// sideDrawerWorkspaceSession returns the active pane's session for workspace id
// even when another section (such as Settings) is currently displayed.
func (state *State) sideDrawerWorkspaceSession(id layoutcore.WorkspaceID) *Session {
	if id == 0 {
		return nil
	}
	if id == state.deck.ActiveWorkspace() && state.activeSessionID != 0 {
		if session, ok := state.sessionByIDPointer(state.activeSessionID); ok {
			return session
		}
	}
	pane, ok := state.deck.Pane(id, state.deck.ActivePane(id))
	if !ok || pane.SessionID == 0 {
		return nil
	}
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok {
		return nil
	}
	return session
}

// stopWorkspaceMonitorStats stops monitor sampling for every session bound to
// workspace id so turning off or hiding the monitor leaves no background worker
// running.
func (state *State) stopWorkspaceMonitorStats(id layoutcore.WorkspaceID) {
	if id == 0 {
		return
	}
	for _, pane := range state.deck.Panes(id, nil) {
		if session, ok := state.sessionByIDPointer(uint32(pane.SessionID)); ok {
			state.stopRemoteStats(session)
		}
	}
	if session := state.sideDrawerWorkspaceSession(id); session != nil {
		state.stopRemoteStats(session)
	}
}

// setSideDrawerEnabled toggles unified side drawer mode and reconciles panel
// visibility and background tool lifecycles across both transitions.
func (state *State) setSideDrawerEnabled(enabled bool) {
	if state.sideDrawer.enabled == enabled {
		return
	}
	state.sideDrawer.enabled = enabled
	state.reconcileSideDrawerMode(!enabled)
	state.panelDockChanged()
}

// reconcileSideDrawerMode updates workspace panels, assistant open state, and
// background tool lifecycles whenever state.sideDrawer.enabled flips (from
// Settings or Restore defaults).
func (state *State) reconcileSideDrawerMode(wasEnabled bool) {
	if state.sideDrawer.enabled == wasEnabled {
		return
	}
	state.sideDrawer.overflowOpen = false
	state.sideDrawer.dockMenuOpen = false
	if state.sideDrawer.enabled {
		// Entering unified mode: preserve a legacy monitor auto-open choice
		// unless the user has explicitly toggled the drawer's own remote
		// auto-open preference, close any detached standalone tool windows so
		// their detached flags do not suppress headers or input inside the
		// unified drawer, carry the currently visible panel on the active
		// workspace into the unified drawer, clear superseded independent flags
		// so later disabling unified mode does not resurrect stale panels, and
		// deactivate any background tools that are no longer visible.
		if !state.sideDrawer.autoOpenRemoteSet && state.monitorPanelAutoOpen {
			state.sideDrawer.autoOpenRemote = true
		}
		state.closeDetachedSidePanel(sidePanelMonitor)
		state.closeDetachedSidePanel(sidePanelFiles)
		state.closeDetachedSidePanel(sidePanelAssistant)
		state.closeDetachedSidePanel(sidePanelNotes)
		activeID := state.deck.ActiveWorkspace()
		if activeID != 0 {
			context, _ := state.deck.Context(activeID)
			switch {
			case (state.ai.open || state.ai.openWorkspaces[activeID]) && !state.elevated:
				state.ai.open = true
				ws := state.sideDrawerWorkspace(activeID, true)
				ws.open, ws.tab, ws.initialized = true, drawerTabAssistant, true
			case context.MonitorOpen:
				ws := state.sideDrawerWorkspace(activeID, true)
				ws.open, ws.tab, ws.initialized = true, drawerTabMonitor, true
			case context.Open && context.Kind == layoutcore.ContextSFTP:
				ws := state.sideDrawerWorkspace(activeID, true)
				ws.open, ws.tab, ws.initialized = true, drawerTabFiles, true
			case state.noteSidebars[activeID] != nil && state.noteSidebars[activeID].open && !state.elevated:
				ws := state.sideDrawerWorkspace(activeID, true)
				ws.open, ws.tab, ws.initialized = true, drawerTabNotes, true
			case state.commands.shown && state.commands.placement == commandsPlacementSide && !state.terminalOnly:
				ws := state.sideDrawerWorkspace(activeID, true)
				ws.open, ws.tab, ws.initialized = true, drawerTabCommands, true
			}
		}
		for _, tab := range state.workspaceTabs {
			id := tab.ID
			if id == 0 {
				continue
			}
			context, ok := state.deck.Context(id)
			if ok && (context.MonitorOpen || (context.Open && context.Kind == layoutcore.ContextSFTP)) {
				hadMonitor := context.MonitorOpen
				hadFiles := context.Open && context.Kind == layoutcore.ContextSFTP
				context.MonitorOpen = false
				if hadFiles {
					context.Open = false
				}
				_ = state.deck.SetContext(id, context)
				if hadMonitor && !state.monitorShown(id) {
					state.stopWorkspaceMonitorStats(id)
				}
				if hadFiles && !state.sideDrawerHostingFor(id, drawerTabFiles) {
					state.releaseIdleSFTP(state.sideDrawerWorkspaceSession(id))
				}
			}
			if v := state.noteSidebars[id]; v != nil && v.open {
				v.open = false
				if !state.sideDrawerHostingFor(id, drawerTabNotes) {
					v.stopCapture()
					v.bounds = gfx.Rect{}
				}
			}
		}
		if state.commands.shown && state.commands.placement == commandsPlacementSide && !state.terminalOnly {
			state.commands.shown = false
			state.commands.filterOpen = false
			state.commands.sortOpen = false
			state.commands.resizing = false
			state.commands.bar = gfx.Rect{}
			state.commands.maxOffset = 0
		}
		if len(state.ai.openWorkspaces) > 0 {
			clear(state.ai.openWorkspaces)
		}
		if activeID != 0 {
			state.reconcileSideDrawerAssistantFor(activeID)
		}
		return
	}

	// Disabling unified mode: close every unified drawer workspace and
	// deactivate its selected tool so monitor sampling, idle SFTP, note capture
	// and embedded script bounds do not outlive the drawer. Keep state.ai.open
	// reconciled so an open assistant transitions cleanly to independent mode.
	state.sideDrawer.rect = gfx.Rect{}
	state.sideDrawer.bodyRect = gfx.Rect{}
	state.sideDrawer.docked = false
	state.commands.embeddedBar = gfx.Rect{}
	state.commands.embeddedMaxOffset = 0
	for id, ws := range state.sideDrawer.workspaces {
		if ws == nil || !ws.open {
			continue
		}
		prevTab := ws.tab
		ws.open = false
		if prevTab == drawerTabAssistant && state.ai.open && !state.elevated {
			if state.ai.openWorkspaces == nil {
				state.ai.openWorkspaces = make(map[layoutcore.WorkspaceID]bool)
			}
			state.ai.openWorkspaces[id] = true
		}
		session := state.sideDrawerWorkspaceSession(id)
		state.deactivateSideDrawerTab(prevTab, id, session, false)
	}
	state.aiPanelSync()
}

// syncSideDrawerAssistantOpen keeps unified drawer workspaces aligned when the
// assistant is opened or closed outside the terminal page.
func (state *State) syncSideDrawerAssistantOpen(open bool) {
	if !state.sideDrawer.enabled || state.terminalOnly {
		return
	}
	if !open {
		for _, ws := range state.sideDrawer.workspaces {
			if ws != nil && ws.open && ws.tab == drawerTabAssistant {
				ws.open = false
			}
		}
		return
	}
	if state.elevated {
		return
	}
	if id := state.deck.ActiveWorkspace(); id != 0 {
		state.reconcileSideDrawerAssistantFor(id)
	}
}

// reconcileSideDrawerAssistantFor ensures workspace id's unified drawer matches
// the window-wide state.ai.open flag when unified mode is enabled.
func (state *State) reconcileSideDrawerAssistantFor(id layoutcore.WorkspaceID) {
	if !state.sideDrawer.enabled || state.terminalOnly || id == 0 {
		return
	}
	ws := state.sideDrawerWorkspace(id, false)
	if state.ai.open && !state.elevated {
		session := state.sideDrawerWorkspaceSession(id)
		if !state.sideDrawerTabAvailable(drawerTabAssistant, session) {
			return
		}
		if ws == nil {
			ws = state.sideDrawerWorkspace(id, true)
		}
		wasOpen, prevTab := ws.open, ws.tab
		if wasOpen && prevTab == drawerTabAssistant {
			return
		}
		ws.open = true
		ws.tab = drawerTabAssistant
		ws.initialized = true
		state.sideDrawer.overflowOpen = false
		state.sideDrawer.dockMenuOpen = false
		if wasOpen && prevTab != drawerTabAssistant {
			state.deactivateSideDrawerTab(prevTab, id, session, false)
		}
		state.activateSideDrawerTab(drawerTabAssistant, session)
		return
	}
	if ws != nil && ws.open && ws.tab == drawerTabAssistant {
		ws.open = false
		state.sideDrawer.overflowOpen = false
		state.sideDrawer.dockMenuOpen = false
		state.deactivateSideDrawerTab(drawerTabAssistant, id, state.sideDrawerWorkspaceSession(id), true)
	}
}

// openSideDrawer opens the unified drawer on tab in the active workspace, or
// switches to tab if the drawer is already open.
func (state *State) openSideDrawer(tab sideDrawerTab) {
	if !state.sideDrawerActive() {
		return
	}
	session := state.contextSession()
	if !state.sideDrawerTabAvailable(tab, session) {
		return
	}
	id := state.deck.ActiveWorkspace()
	if id == 0 {
		return
	}
	ws := state.sideDrawerWorkspace(id, true)
	wasOpen, prevTab := ws.open, ws.tab
	ws.open = true
	ws.tab = tab
	ws.initialized = true
	state.sideDrawer.overflowOpen = false
	state.sideDrawer.dockMenuOpen = false
	if wasOpen && prevTab != tab {
		state.deactivateSideDrawerTab(prevTab, id, session, true)
	}
	state.activateSideDrawerTab(tab, session)
	state.fitWorkspaceTerminals(id)
	state.fitSFTP(state.viewport)
	state.save()
}

// toggleSideDrawerTab opens the unified drawer on tab, or closes the drawer if
// it is already showing tab.
func (state *State) toggleSideDrawerTab(tab sideDrawerTab) {
	if !state.sideDrawerActive() {
		return
	}
	id := state.deck.ActiveWorkspace()
	if state.sideDrawerOpenFor(id) && state.sideDrawerTabFor(id) == tab {
		state.closeSideDrawer()
		return
	}
	state.openSideDrawer(tab)
}

// closeSideDrawer closes the unified drawer in the active workspace and returns
// focus to the active terminal.
func (state *State) closeSideDrawer() {
	id := state.deck.ActiveWorkspace()
	ws := state.sideDrawerWorkspace(id, false)
	if ws == nil || !ws.open {
		return
	}
	prevTab := ws.tab
	ws.open = false
	state.sideDrawer.overflowOpen = false
	state.sideDrawer.dockMenuOpen = false
	state.sideDrawer.rect = gfx.Rect{}
	state.sideDrawer.bodyRect = gfx.Rect{}
	state.deactivateSideDrawerTab(prevTab, id, state.sideDrawerWorkspaceSession(id), true)
	if state.modal == modalNone {
		if focus := state.activeTerminalFocusHit(); !focus.IsZero() {
			state.pendingFocus = focus
		}
	}
	state.fitWorkspaceTerminals(id)
	state.fitSFTP(state.viewport)
	state.save()
}

func (state *State) activateSideDrawerTab(tab sideDrawerTab, session *Session) {
	switch tab {
	case drawerTabMonitor:
		state.monitorMenu = false
		if session != nil {
			state.ensureMonitor(session)
		}
	case drawerTabFiles:
		if session != nil && session.canBrowseFiles() {
			state.openSFTP(session)
		}
	case drawerTabCommands:
		state.commands.filterOpen = false
		state.commands.sortOpen = false
	case drawerTabAssistant:
		state.ai.open = true
		state.ai.panel.focusBack = false
		_, _ = state.aiStore()
	case drawerTabNotes:
		state.refreshNoteHosts()
	}
}

func (state *State) deactivateSideDrawerTab(tab sideDrawerTab, id layoutcore.WorkspaceID, session *Session, closeAI bool) {
	switch tab {
	case drawerTabMonitor:
		state.monitorMenu = false
		state.monitorRect = gfx.Rect{}
		if state.remote.processDetails.fromMonitor {
			state.closeRemoteProcessDetails()
		}
		if session != nil {
			state.stopRemoteStats(session)
		}
		if id != 0 && !state.monitorShown(id) {
			state.stopWorkspaceMonitorStats(id)
		}
	case drawerTabFiles:
		state.releaseIdleSFTP(session)
		state.contextRect = gfx.Rect{}
	case drawerTabCommands:
		state.commands.filterOpen = false
		state.commands.sortOpen = false
		state.commands.embeddedBar = gfx.Rect{}
		state.commands.embeddedMaxOffset = 0
		if state.snippetMenu.fromDrawer {
			state.snippetMenu.open = false
		}
	case drawerTabAssistant:
		if closeAI {
			state.ai.open = false
		}
		if state.ai.panel.messageScroll != nil {
			state.ai.panel.restoreOffset = state.ai.panel.messageScroll.Offset
			state.ai.panel.restoreMessage = !state.ai.panel.messageScroll.AtEnd()
		}
		state.ai.panel.targetOpen = false
		state.ai.panel.history = false
		state.ai.panel.modelMenu = false
		state.ai.panel.autoMenu = false
		state.ai.panel.clearAITextSelection()
		state.ai.panel.rect = gfx.Rect{}
	case drawerTabNotes:
		if v := state.noteSidebars[id]; v != nil {
			v.stopCapture()
			v.bounds = gfx.Rect{}
		}
	}
}

// initializeSideDrawer applies the auto-open preference once when a workspace
// binds its first session.
func (state *State) initializeSideDrawer(id layoutcore.WorkspaceID, restoring bool) {
	if !state.sideDrawer.enabled || state.terminalOnly || id == 0 {
		return
	}
	ws := state.sideDrawerWorkspace(id, true)
	if ws.initialized && !restoring {
		return
	}
	pane, _ := state.deck.Pane(id, state.deck.ActivePane(id))
	session, ok := state.sessionByIDPointer(uint32(pane.SessionID))
	if !ok {
		return
	}
	ws.initialized = true
	if state.ai.open && !state.elevated && state.sideDrawerTabAvailable(drawerTabAssistant, session) {
		ws.open = true
		ws.tab = drawerTabAssistant
		if id == state.deck.ActiveWorkspace() {
			state.activateSideDrawerTab(drawerTabAssistant, session)
		}
		return
	}
	shouldOpen := state.sideDrawer.autoOpenRemote
	if session.isLocal() {
		shouldOpen = state.sideDrawer.autoOpenLocal
	}
	if !shouldOpen {
		return
	}
	tab := state.resolveSideDrawerAutoOpenTab(session)
	if tab >= drawerTabCount {
		return
	}
	ws.open = true
	ws.tab = tab
	if id == state.deck.ActiveWorkspace() {
		state.activateSideDrawerTab(tab, session)
	}
}

// resolveSideDrawerAutoOpenTab picks the configured default tab if enabled and
// available for session, otherwise the first enabled and available tab.
func (state *State) resolveSideDrawerAutoOpenTab(session *Session) sideDrawerTab {
	preferred := state.sideDrawer.defaultTab
	if state.sideDrawerTabEnabled(preferred) && state.sideDrawerTabAvailable(preferred, session) {
		return preferred
	}
	var available [drawerTabCount]sideDrawerTab
	tabs := state.sideDrawerVisibleTabs(available[:0], session, preferred)
	for _, tab := range tabs {
		if state.sideDrawerTabEnabled(tab) && state.sideDrawerTabAvailable(tab, session) {
			return tab
		}
	}
	return drawerTabCount
}

// syncSideDrawerSession keeps the hosted tool synchronized when the active
// workspace or focused pane changes.
func (state *State) syncSideDrawerSession() {
	if !state.sideDrawerOpen() {
		return
	}
	id := state.deck.ActiveWorkspace()
	session := state.contextSession()
	tab := state.sideDrawerTabFor(id)
	if !state.sideDrawerTabAvailable(tab, session) {
		if fallback := state.resolveSideDrawerAutoOpenTab(session); fallback < drawerTabCount {
			ws := state.sideDrawerWorkspace(id, true)
			state.deactivateSideDrawerTab(tab, id, session, true)
			ws.tab = fallback
			tab = fallback
			state.activateSideDrawerTab(tab, session)
		}
	}
	switch tab {
	case drawerTabMonitor:
		if session != nil {
			state.ensureMonitor(session)
		}
	case drawerTabFiles:
		if session != nil && session.canBrowseFiles() {
			if view := session.files; view == nil || (!view.localOnly && view.worker == nil) {
				state.openSFTP(session)
			}
		}
	case drawerTabNotes:
		state.refreshNoteHosts()
	}
}
