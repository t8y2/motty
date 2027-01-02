package workbench

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

var detachedPanelHits = tree.Feature("detached-panel")

var detachedPanelChipIDs = [sidePanelCount]gfx.ID{
	sidePanelFiles:     tree.ID(detachedPanelHits, "chip-files"),
	sidePanelMonitor:   tree.ID(detachedPanelHits, "chip-monitor"),
	sidePanelNotes:     tree.ID(detachedPanelHits, "chip-notes"),
	sidePanelAssistant: tree.ID(detachedPanelHits, "chip-assistant"),
}

var detachedPanelDockIDs = [sidePanelCount]gfx.ID{
	sidePanelFiles:     tree.ID(detachedPanelHits, "dock-files"),
	sidePanelMonitor:   tree.ID(detachedPanelHits, "dock-monitor"),
	sidePanelNotes:     tree.ID(detachedPanelHits, "dock-notes"),
	sidePanelAssistant: tree.ID(detachedPanelHits, "dock-assistant"),
}

var detachedPanelPinIDs = [sidePanelCount]gfx.ID{
	sidePanelFiles:     tree.ID(detachedPanelHits, "pin-files"),
	sidePanelMonitor:   tree.ID(detachedPanelHits, "pin-monitor"),
	sidePanelNotes:     tree.ID(detachedPanelHits, "pin-notes"),
	sidePanelAssistant: tree.ID(detachedPanelHits, "pin-assistant"),
}

var detachedPanelPageSeq atomic.Uint64

// detachedPanelWindow hosts one of the detachable side panels in an independent
// system ContentWindow while reading and mutating the owning workbench State's
// live model directly. Session-bound panels (files, monitor) bind to one
// specific sessionID so each session owns its own independent window, matching
// Processes and Containers; global panels (notes, assistant) remain singletons.
type detachedPanelWindow struct {
	owner          *State
	panel          sidePanel
	module         detachableModule
	sessionID      uint32 // non-zero for per-session panels (files, monitor)
	window         *app.ContentWindow
	page           *ui.Page
	root           string
	chipDrag       detachedChipDrag
	bodyRect       gfx.Rect
	bodyScope      gfx.Scope
	contextMode    contextPanelMode
	sftpPanel      sftpPanelScratch
	sftpEmpty      sftpEmptyScratch
	sftpColumnDrag sftpColumnHeaderDrag
	closed         bool
	docking        bool
	onDockFn       func()
	actionsFn      func()
	// popups is the popup menus of this window's own page, such as the
	// assistant's target selector list, kept apart from the main window's.
	popups popupMenus
	// tooltip shows the hover hints of this window's own hits, such as the
	// assistant target list's elided rows.
	tooltip components.HoverTooltip
	// form hosts modal form dialogs opened from this detached window (such as
	// Host memory) so they stay inside this window instead of the main one.
	formOpen   bool
	form       formDialog
	formSerial uint32
}

func panelIsPerSession(panel sidePanel) bool {
	return panel == sidePanelFiles || panel == sidePanelMonitor
}

func (state *State) workspaceActiveSessionID(workspace layoutcore.WorkspaceID) uint32 {
	if state == nil || workspace == 0 {
		return 0
	}
	if workspace == state.deck.ActiveWorkspace() {
		return state.activeSessionID
	}
	paneID := state.deck.ActivePane(workspace)
	if paneID == 0 {
		return 0
	}
	pane, ok := state.deck.Pane(workspace, paneID)
	if !ok {
		return 0
	}
	return uint32(pane.SessionID)
}

// activePanelWorkspace returns the workspace of the detached panel window
// currently being painted or handling an event (for per-session panels), or
// the main window's active workspace otherwise.
func (state *State) activePanelWorkspace() layoutcore.WorkspaceID {
	if state == nil {
		return 0
	}
	if w := state.moduleWindows.detachedOwner; w != nil && w.sessionID != 0 {
		if ws, _, ok := state.deck.PaneForSession(layoutcore.SessionID(w.sessionID)); ok {
			return ws
		}
		return 0
	}
	return state.deck.ActiveWorkspace()
}

func (state *State) detachedSessionPanel(panel sidePanel, sessionID uint32) *detachedPanelWindow {
	if state == nil || !state.moduleWindows.hasSessionPanels || sessionID == 0 {
		return nil
	}
	for _, w := range state.moduleWindows.sessionPanels {
		if w != nil && !w.closed && w.panel == panel && w.sessionID == sessionID {
			return w
		}
	}
	return nil
}

func (state *State) detachedPanelFor(panel sidePanel, sessionID uint32) *detachedPanelWindow {
	if state == nil || panel >= sidePanelCount {
		return nil
	}
	if panelIsPerSession(panel) {
		return state.detachedSessionPanel(panel, sessionID)
	}
	if w := state.moduleWindows.panels[panel]; w != nil && !w.closed {
		return w
	}
	return nil
}

// sidePanelDetachedForSession reports whether panel has a live standalone
// ContentWindow open for sessionID (or globally for non-session panels).
func (state *State) sidePanelDetachedForSession(panel sidePanel, sessionID uint32) bool {
	if state == nil || panel >= sidePanelCount {
		return false
	}
	if !panelIsPerSession(panel) {
		return state.moduleWindows.detached[panel]
	}
	if !state.moduleWindows.hasSessionPanels || sessionID == 0 {
		return false
	}
	return state.detachedSessionPanel(panel, sessionID) != nil
}

// sidePanelDetachedForWorkspace reports whether panel is detached for the
// session currently active in workspace.
func (state *State) sidePanelDetachedForWorkspace(panel sidePanel, workspace layoutcore.WorkspaceID) bool {
	if state == nil || panel >= sidePanelCount {
		return false
	}
	if !panelIsPerSession(panel) {
		return state.moduleWindows.detached[panel]
	}
	if !state.moduleWindows.hasSessionPanels {
		return false
	}
	return state.sidePanelDetachedForSession(panel, state.workspaceActiveSessionID(workspace))
}

// sidePanelDetached reports whether panel currently has a live standalone
// ContentWindow open for the active session (or globally for Notes/Assistant).
// Hot paint/layout paths stay fast and allocation-free via hasSessionPanels.
func (state *State) sidePanelDetached(panel sidePanel) bool {
	if state == nil || panel >= sidePanelCount {
		return false
	}
	if !panelIsPerSession(panel) {
		return state.moduleWindows.detached[panel]
	}
	if !state.moduleWindows.hasSessionPanels {
		return false
	}
	if w := state.moduleWindows.detachedOwner; w != nil && w.panel == panel && !w.closed {
		return true
	}
	return state.detachedSessionPanel(panel, state.activeSessionID) != nil
}

// detachSidePanelAt opens (or raises) a standalone ContentWindow for panel and
// removes it from the main window's docked layout, freeing room for terminals.
func (state *State) detachSidePanelAt(panel sidePanel, drop *gfx.Point) bool {
	if panelIsPerSession(panel) {
		return state.detachSidePanelForSessionAt(panel, state.activeSessionID, drop)
	}
	return state.detachSidePanelForSessionAt(panel, 0, drop)
}

func (state *State) detachSidePanelForSessionAt(panel sidePanel, sessionID uint32, drop *gfx.Point) bool {
	if state == nil || state.closed || state.terminalOnly || state.options.OpenContentWindow == nil {
		return false
	}
	if panel == sidePanelProcesses || panel == sidePanelContainers {
		return state.popOutDockedRemoteToolPanel(panel, drop)
	}
	mod, ok := sidePanelDetachable(panel)
	if !ok {
		return false
	}
	perSession := panelIsPerSession(panel)
	if perSession {
		if sessionID == 0 {
			sessionID = state.activeSessionID
		}
		if sessionID == 0 {
			return false
		}
		if _, exists := state.sessionByIDPointer(sessionID); !exists {
			return false
		}
	} else {
		sessionID = 0
	}
	state.ensureSidePanelOpenStateForSession(panel, sessionID)
	if existing := state.detachedPanelFor(panel, sessionID); existing != nil && existing.window != nil && !existing.window.Closed() {
		existing.window.Show()
		existing.window.Invalidate()
		return true
	}
	w := &detachedPanelWindow{
		owner:     state,
		panel:     panel,
		module:    mod,
		sessionID: sessionID,
	}
	w.onDockFn = func() { state.dockDetachedPanelWindow(w, nil) }
	w.actionsFn = w.titlebarActions()
	width, height, origin := state.detachedWindowBounds(mod, drop)
	win, err := state.options.OpenContentWindow(w.config(width, height, origin), nil)
	if err != nil {
		state.fileOpenNotice(nil, state.moduleLabel(mod), err.Error(), components.ToastError)
		return false
	}
	w.window = win
	if perSession {
		state.moduleWindows.sessionPanels = append(state.moduleWindows.sessionPanels, w)
		state.moduleWindows.hasSessionPanels = true
	} else {
		state.moduleWindows.panels[panel] = w
		state.moduleWindows.detached[panel] = true
	}
	state.panelDockChanged()
	win.Show()
	win.Invalidate()
	state.invalidateWindow()
	return true
}

// pinnedContentWindow reports the window's granted level, and
// toggleContentWindowPinned asks for the opposite one. Every standalone window
// host — detached panels, the SFTP workspace, document and note windows —
// routes its titlebar pin through these two, so all the pins behave alike: a
// host that cannot keep the level leaves the button unpinned, and a closed
// window neither panics nor resurrects a request.
func pinnedContentWindow(window *app.ContentWindow) bool {
	return window != nil && !window.Closed() && window.AlwaysOnTop()
}

func toggleContentWindowPinned(window *app.ContentWindow) {
	if window == nil || window.Closed() {
		return
	}
	_ = window.SetAlwaysOnTop(!pinnedContentWindow(window))
	window.Invalidate()
}

// pinned reports whether this panel window's level request is currently
// accepted. The state lives in the window (which only records successful
// requests), so a host that cannot keep the level — a best-effort window
// manager, a closed window — reads as unpinned without extra bookkeeping here.
func (w *detachedPanelWindow) pinned() bool {
	return w != nil && !w.closed && pinnedContentWindow(w.window)
}

// togglePinned asks the window for the opposite level. The titlebar re-reads
// pinned() on the next frame, so a rejected request leaves the button alone
// instead of showing a level the window manager denied.
func (w *detachedPanelWindow) togglePinned() {
	if w == nil || w.closed {
		return
	}
	toggleContentWindowPinned(w.window)
}

func (state *State) removeDetachedPanelRecord(w *detachedPanelWindow) {
	if state == nil || w == nil {
		return
	}
	if panelIsPerSession(w.panel) {
		state.moduleWindows.sessionPanels = slices.DeleteFunc(state.moduleWindows.sessionPanels, func(other *detachedPanelWindow) bool {
			return other == nil || other == w || other.closed
		})
		state.moduleWindows.hasSessionPanels = len(state.moduleWindows.sessionPanels) > 0
		return
	}
	if state.moduleWindows.panels[w.panel] == w {
		state.moduleWindows.panels[w.panel] = nil
		state.moduleWindows.detached[w.panel] = false
	}
}

// dockDetachedPanelWindow closes one specific detached panel window and
// restores it into the main window (activating its bound session for
// per-session panels and moving it to edge if dropped on a dock zone).
func (state *State) dockDetachedPanelWindow(w *detachedPanelWindow, edge *components.DockEdge) {
	if state == nil || state.closed || w == nil || w.owner != state {
		return
	}
	panel, sessionID := w.panel, w.sessionID
	w.closeForm()
	w.chipDrag.cancel()
	w.docking = true
	w.closed = true
	state.removeDetachedPanelRecord(w)
	if w.window != nil {
		w.window.Close()
	}
	if sessionID != 0 {
		if ws, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID)); ok {
			state.deck.ActivateWorkspace(ws)
			state.deck.ActivatePane(ws, pane)
			state.activeSessionID = sessionID
			state.setActiveSection(sectionTerminal)
			state.syncActiveSession()
		}
	}
	if edge != nil {
		state.setPanelEdge(panel, *edge)
	}
	state.ensureSidePanelOpenStateForSession(panel, sessionID)
	state.panelDockChanged()
	if state.options.Raise != nil {
		state.options.Raise()
	}
	state.invalidateWindow()
}

// dockSidePanelToMain closes the detached window for panel (for the active
// session if per-session) and restores it into the main window.
func (state *State) dockSidePanelToMain(panel sidePanel, edge *components.DockEdge) {
	if state == nil || state.closed || panel >= sidePanelCount {
		return
	}
	if panel == sidePanelProcesses || panel == sidePanelContainers {
		state.dockRemoteToolPanelToMain(panel, edge)
		return
	}
	if w := state.detachedPanelFor(panel, state.activeSessionID); w != nil {
		state.dockDetachedPanelWindow(w, edge)
		return
	}
	if edge != nil {
		state.setPanelEdge(panel, *edge)
	}
	state.ensureSidePanelOpenState(panel)
	state.panelDockChanged()
	if state.options.Raise != nil {
		state.options.Raise()
	}
	state.invalidateWindow()
}

func (state *State) closeDetachedPanelWindow(w *detachedPanelWindow) {
	if state == nil || w == nil {
		return
	}
	w.closeForm()
	w.chipDrag.cancel()
	w.docking = true
	w.closed = true
	state.removeDetachedPanelRecord(w)
	if w.window != nil {
		w.window.Close()
	}
}

func (state *State) closeDetachedSidePanelForSession(panel sidePanel, sessionID uint32) {
	if state == nil || panel >= sidePanelCount {
		return
	}
	if !panelIsPerSession(panel) {
		state.closeDetachedSidePanel(panel)
		return
	}
	if w := state.detachedSessionPanel(panel, sessionID); w != nil {
		state.closeDetachedPanelWindow(w)
	}
}

func (state *State) closeDetachedPanelsForSession(sessionID uint32) {
	if state == nil || !state.moduleWindows.hasSessionPanels || sessionID == 0 {
		return
	}
	var closedMonitor, closedFiles bool
	for i := len(state.moduleWindows.sessionPanels) - 1; i >= 0; i-- {
		if w := state.moduleWindows.sessionPanels[i]; w != nil && w.sessionID == sessionID {
			if w.panel == sidePanelMonitor {
				closedMonitor = true
			} else if w.panel == sidePanelFiles {
				closedFiles = true
			}
			state.closeDetachedPanelWindow(w)
		}
	}
	if closedMonitor || closedFiles {
		if ws, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(sessionID)); ok &&
			len(state.deck.Panes(ws, nil)) > 1 && state.deck.ActivePane(ws) == pane {
			if ctx, has := state.deck.Context(ws); has {
				changed := false
				if closedMonitor && ctx.MonitorOpen {
					ctx.MonitorOpen = false
					changed = true
				}
				if closedFiles && ctx.Open {
					ctx.Open = false
					changed = true
				}
				if changed {
					_ = state.deck.SetContext(ws, ctx)
				}
			}
		}
	}
}

func (state *State) closeDetachedSidePanel(panel sidePanel) {
	if state == nil || panel >= sidePanelCount {
		return
	}
	if panelIsPerSession(panel) {
		state.closeDetachedSidePanelForSession(panel, state.activeSessionID)
		return
	}
	if w := state.moduleWindows.panels[panel]; w != nil {
		state.closeDetachedPanelWindow(w)
	}
}

func (state *State) closeAllDetachedPanels() {
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if !panelIsPerSession(panel) {
			state.closeDetachedSidePanel(panel)
		}
	}
	for len(state.moduleWindows.sessionPanels) > 0 {
		state.closeDetachedPanelWindow(state.moduleWindows.sessionPanels[len(state.moduleWindows.sessionPanels)-1])
	}
}

func (state *State) invalidateDetachedPanels() {
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if w := state.moduleWindows.panels[panel]; w != nil && !w.closed && w.window != nil && !w.window.Closed() {
			w.window.Invalidate()
		}
	}
	if state.moduleWindows.hasSessionPanels {
		for _, w := range state.moduleWindows.sessionPanels {
			if w != nil && !w.closed && w.window != nil && !w.window.Closed() {
				w.window.Invalidate()
			}
		}
	}
}

// syncDetachedPanels keeps global detached panels (notes, assistant) aligned
// with the main window and keeps per-session detached windows (monitor, files)
// bound to their own sessions, closing any whose session ended.
func (state *State) syncDetachedPanels() {
	if state == nil || state.closed {
		return
	}
	if state.moduleWindows.hasSessionPanels {
		for i := len(state.moduleWindows.sessionPanels) - 1; i >= 0; i-- {
			w := state.moduleWindows.sessionPanels[i]
			if w == nil || w.closed {
				state.removeDetachedPanelRecord(w)
				continue
			}
			session, ok := state.sessionByIDPointer(w.sessionID)
			if !ok {
				state.closeDetachedPanelWindow(w)
				continue
			}
			switch w.panel {
			case sidePanelMonitor:
				state.ensureMonitor(session)
			case sidePanelFiles:
				if session.needsFilePanelWorker() {
					state.openSFTP(session)
				}
			}
			if w.window != nil && !w.window.Closed() {
				w.window.Invalidate()
			}
		}
	}
	if state.sidePanelDetached(sidePanelNotes) {
		state.syncNoteSidebar()
		if w := state.moduleWindows.panels[sidePanelNotes]; w != nil && w.window != nil {
			w.window.Invalidate()
		}
	}
	if state.sidePanelDetached(sidePanelAssistant) {
		if w := state.moduleWindows.panels[sidePanelAssistant]; w != nil && w.window != nil {
			w.window.Invalidate()
		}
	}
}

func (state *State) ensureSidePanelOpenState(panel sidePanel) {
	state.ensureSidePanelOpenStateForSession(panel, state.activeSessionID)
}

func (state *State) ensureSidePanelOpenStateForSession(panel sidePanel, sessionID uint32) {
	switch panel {
	case sidePanelFiles:
		var session *Session
		var ws layoutcore.WorkspaceID
		if sessionID != 0 {
			var ok bool
			session, ok = state.sessionByIDPointer(sessionID)
			if !ok {
				return
			}
			if foundWS, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok {
				ws = foundWS
			}
		} else {
			session = state.contextSession()
			ws = state.deck.ActiveWorkspace()
		}
		if ws != 0 {
			ctx, _ := state.deck.Context(ws)
			ctx.Kind = layoutcore.ContextSFTP
			ctx.Open = true
			if state.sftpPanelWidth > 0 && (ctx.Width <= 0 || ctx.Width == layoutcore.DefaultContextWidth) {
				ctx.Width = state.sftpPanelWidth
			}
			_ = state.deck.SetContext(ws, ctx)
		}
		if session != nil {
			state.openSFTP(session)
		}
	case sidePanelMonitor:
		var session *Session
		var ws layoutcore.WorkspaceID
		if sessionID != 0 {
			var ok bool
			session, ok = state.sessionByIDPointer(sessionID)
			if !ok {
				return
			}
			if foundWS, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID)); ok {
				ws = foundWS
			}
		} else {
			session = state.contextSession()
			ws = state.deck.ActiveWorkspace()
		}
		if ws != 0 {
			ctx, _ := state.deck.Context(ws)
			ctx.MonitorOpen = true
			if state.monitorWidth > 0 && (ctx.MonitorWidth <= 0 || ctx.MonitorWidth == layoutcore.DefaultMonitorWidth) {
				ctx.MonitorWidth = state.monitorWidth
			}
			_ = state.deck.SetContext(ws, ctx)
		}
		if session != nil {
			state.ensureMonitor(session)
		}
	case sidePanelNotes:
		v := state.noteSidebarState()
		v.open = true
		state.refreshNoteHosts()
	case sidePanelAssistant:
		if !state.elevated {
			_, _ = state.aiStore()
			state.setAIPanelVisibility(true)
		}
	}
}

func (w *detachedPanelWindow) ensurePage() *ui.Page {
	if w.page == nil {
		w.root = fmt.Sprintf("detached-panel-%d-%d", w.panel, detachedPanelPageSeq.Add(1))
		w.page = ui.NewPage(ui.PageConfig{
			Tree:     &tree,
			Root:     w.root,
			Theme:    &w.owner.theme,
			EditMenu: &w.owner.editMenu,
			View:     w.declareView,
		})
	}
	return w.page
}

func (w *detachedPanelWindow) withDetachedContext(terminal bool, fn func()) {
	state := w.owner
	if state.moduleWindows.detachedOwner == w && (!terminal || state.activeSection == sectionTerminal) {
		fn()
		return
	}
	prevDetachedInput := state.moduleWindows.detachedInput
	state.moduleWindows.detachedInput = true
	prevOwner := state.moduleWindows.detachedOwner
	state.moduleWindows.detachedOwner = w
	prevMainSection := state.moduleWindows.detachedMainSection
	prevMainSession := state.moduleWindows.detachedMainSession
	prevSection := state.activeSection
	prevEpoch := state.activeSectionEpoch
	prevSessionID := state.activeSessionID
	if !prevDetachedInput {
		state.moduleWindows.detachedMainSection = prevSection
		state.moduleWindows.detachedMainSession = prevSessionID
	}
	if terminal && prevSection != sectionTerminal {
		state.activeSection = sectionTerminal
	}
	prevMonitorRect := state.monitorRect
	prevContextRect := state.contextRect
	prevContextScope := state.contextPanelScope
	prevContextDocked := state.contextPanelDocked
	prevContextDrawer := state.contextDrawerOpen
	prevContextMode := state.contextPanelMode
	var prevSFTPPanel sftpPanelScratch
	var prevSFTPEmpty sftpEmptyScratch
	var prevColumnDrag sftpColumnHeaderDrag
	if w.sessionID != 0 {
		state.activeSessionID = w.sessionID
		if w.panel == sidePanelMonitor {
			state.monitorRect = w.bodyRect
		} else if w.panel == sidePanelFiles {
			prevSFTPPanel = state.chrome.sftpPanel
			prevSFTPEmpty = state.chrome.sftpEmpty
			prevColumnDrag = state.sftpColumnDrag
			state.contextRect = w.bodyRect
			state.contextPanelScope = w.bodyScope
			state.contextPanelDocked = true
			state.contextDrawerOpen = false
			state.contextPanelMode = w.contextMode
			state.chrome.sftpPanel = w.sftpPanel
			state.chrome.sftpEmpty = w.sftpEmpty
			state.sftpColumnDrag = w.sftpColumnDrag
		}
	}
	defer func() {
		if w.sessionID != 0 {
			if w.panel == sidePanelMonitor {
				w.bodyRect = state.monitorRect
			} else if w.panel == sidePanelFiles {
				w.bodyRect = state.contextRect
				w.bodyScope = state.contextPanelScope
				w.contextMode = state.contextPanelMode
				w.sftpPanel = state.chrome.sftpPanel
				w.sftpEmpty = state.chrome.sftpEmpty
				w.sftpColumnDrag = state.sftpColumnDrag
				state.chrome.sftpPanel = prevSFTPPanel
				state.chrome.sftpEmpty = prevSFTPEmpty
				state.sftpColumnDrag = prevColumnDrag
				state.contextPanelDocked = prevContextDocked
				state.contextDrawerOpen = prevContextDrawer
				state.contextPanelMode = prevContextMode
			}
			state.activeSessionID = prevSessionID
			state.monitorRect = prevMonitorRect
			state.contextRect = prevContextRect
			state.contextPanelScope = prevContextScope
		}
		state.moduleWindows.detachedInput = prevDetachedInput
		state.moduleWindows.detachedOwner = prevOwner
		state.moduleWindows.detachedMainSection = prevMainSection
		state.moduleWindows.detachedMainSession = prevMainSession
		if terminal && state.activeSectionEpoch == prevEpoch {
			state.activeSection = prevSection
		}
	}()
	fn()
}

func (w *detachedPanelWindow) declareView() {
	if w == nil || w.closed || w.owner == nil || w.owner.closed {
		return
	}
	w.withDetachedContext(w.panel != sidePanelAssistant, w.declareViewBody)
}

func (w *detachedPanelWindow) declareViewBody() {
	state := w.owner
	bounds := ui.PageBounds()
	body := gfx.Rect{
		X:      0,
		Y:      standaloneTitlebarHeight,
		Width:  bounds.Width,
		Height: max(bounds.Height-standaloneTitlebarHeight, 0),
	}
	onDock := w.onDockFn
	if onDock == nil {
		onDock = func() { state.dockDetachedPanelWindow(w, nil) }
		w.onDockFn = onDock
	}
	ui.Column().Fill().Children(func() {
		declareDetachedTitlebar(state.pal, detachedTitlebarSpec{
			icon:         lucideIcons[w.module.icon()],
			title:        state.moduleLabel(w.module),
			subtitle:     w.subtitle(),
			chipID:       detachedPanelChipIDs[w.panel],
			chipHint:     state.messages.ModuleWindows.DragChipHint,
			extraActions: w.actionsFn,
			pinID:        detachedPanelPinIDs[w.panel],
			pinHint:      state.messages.ModuleWindows.Pin,
			unpinHint:    state.messages.ModuleWindows.Unpin,
			pinned:       w.pinned(),
			onPin:        w.togglePinned,
			dockID:       detachedPanelDockIDs[w.panel],
			dockHint:     state.messages.ModuleWindows.DockBack,
			onDock:       onDock,
		})
		ui.Slot().Grow(1).FillWidth()
	})
	if body.Width <= 0 || body.Height <= 0 {
		return
	}
	switch w.panel {
	case sidePanelFiles:
		state.declareDetachedFilesBody(w.root, body)
	case sidePanelMonitor:
		state.declareDetachedMonitorBody(body)
	case sidePanelNotes:
		state.declareDetachedNotesBody(body)
	case sidePanelAssistant:
		state.declareDetachedAssistantBody(body)
	}
	if w.formOpen {
		state.declareFormDialogFor(&w.form, w.formSerial)
	}
}

func (w *detachedPanelWindow) boundSession() *Session {
	if w == nil || w.owner == nil {
		return nil
	}
	if w.sessionID != 0 {
		session, ok := w.owner.sessionByIDPointer(w.sessionID)
		if !ok {
			return nil
		}
		return session
	}
	return w.owner.contextSession()
}

func (w *detachedPanelWindow) subtitle() string {
	state := w.owner
	switch w.panel {
	case sidePanelFiles, sidePanelMonitor:
		if session := w.boundSession(); session != nil {
			title := strings.TrimSpace(session.Title)
			if title != "" {
				return title
			}
			return session.Address
		}
	case sidePanelNotes:
		v := state.noteSidebarState()
		if v != nil && v.content.selected != "" {
			if idx := state.noteIndex(v.content.selected); idx >= 0 {
				if title := strings.TrimSpace(state.notes.list[idx].Title); title != "" {
					return title
				}
			}
		}
		if session := state.contextSession(); session != nil && session.Title != "" {
			return session.Title
		}
	case sidePanelAssistant:
		return strings.TrimSpace(state.ai.convTitle)
	}
	return ""
}

func (w *detachedPanelWindow) config(width, height int, origin *gfx.Point) app.Config {
	state := w.owner
	minW, minH := w.module.minSize()
	title := state.moduleLabel(w.module)
	if sub := w.subtitle(); sub != "" && panelIsPerSession(w.panel) {
		title = sub + " — " + title
	}
	base := app.Config{
		Title:             title,
		Icon:              state.WindowIcon(),
		Width:             width,
		Height:            height,
		MinWidth:          minW,
		MinHeight:         minH,
		Origin:            origin,
		WindowMode:        app.WindowCustomTitlebar,
		TitlebarHeight:    standaloneTitlebarHeight,
		WindowControls:    state.WindowControlsStyle,
		ClearColor:        windowClearColor(state.pal.workspace),
		WindowBorderColor: state.WindowBorderColor,
		Tree:              &tree,
		Paint:             w.paint,
		OnPointer:         w.bodyPointer,
		OnKey:             w.bodyKey,
		OnShortcut:        w.shortcut,
		OnScroll:          w.bodyScroll,
		OnFileDrop:        w.fileDrop,
		TextInput:         w.bodyTextInput,
		OnClosed:          w.onClosed,
		OnFrameChange: func(frame gfx.Rect) {
			state.rememberModuleWindowFrame(w.module, frame)
		},
	}
	cfg := desktop.Configure(w.ensurePage(), base)
	cfg.Paint = w.paint
	pagePointer := cfg.OnPointer
	cfg.OnPointer = func(event gfx.PointerEvent) gfx.EventResult {
		if w == nil || w.closed || w.owner == nil {
			return gfx.EventResult{}
		}
		if res, handled := w.chipDrag.handlePointer(w.owner, event, detachedPanelChipIDs[w.panel], w.module,
			w.owner.moduleLabel(w.module), w.subtitle(),
			func(target *State, edge *components.DockEdge) {
				w.owner.dockDetachedPanelWindow(w, edge)
			}); handled {
			return res
		}
		if pagePointer != nil {
			return pagePointer(event)
		}
		return w.bodyPointer(event)
	}
	pageKey := cfg.OnKey
	cfg.OnKey = func(event gfx.KeyEvent) gfx.EventResult {
		if event.Key == gfx.KeyEscape && w.chipDrag.pressed {
			w.chipDrag.cancel()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if pageKey != nil {
			return pageKey(event)
		}
		return w.bodyKey(event)
	}
	return cfg
}

func (w *detachedPanelWindow) paint(canvas *gfx.Canvas, size gfx.Size) {
	if w == nil || w.closed || w.owner == nil || w.owner.closed {
		return
	}
	state := w.owner
	canvas.SetTree(&tree)
	if id, ok := canvas.ClickTarget(); ok {
		canvas.AfterPaint(func() { w.click(id) })
	}
	full := gfx.Rect{Width: size.Width, Height: size.Height}
	canvas.Fill(full, state.pal.workspace)
	w.withDetachedContext(w.panel != sidePanelAssistant, func() {
		prevFlagsUsed, prevFlagsStops := state.chrome.flags.used, state.chrome.flags.stopCount
		state.chrome.flags.used, state.chrome.flags.stopCount = 0, 0
		defer func() {
			state.chrome.flags.used, state.chrome.flags.stopCount = prevFlagsUsed, prevFlagsStops
		}()
		if w.panel == sidePanelAssistant {
			state.ai.panel.targetBounds = gfx.Rect{}
			state.aiPanelBeginPaint()
			w.popups.begin()
		}
		w.ensurePage().Draw(canvas, full, w.declareView)
		if w.panel == sidePanelAssistant {
			if state.ai.panel.declared {
				state.paintAIPanel(canvas, size)
				state.paintAITargetSelect(canvas, aiTargetSelectFrame{
					window: full,
					area:   gfx.Rect{Y: standaloneTitlebarHeight, Width: size.Width, Height: max(size.Height-standaloneTitlebarHeight, 0)},
				}, &w.popups)
				state.ai.panel.declared = false
			}
			w.popups.end()
		}
		// Last, so a tooltip is never covered by what it describes.
		w.tooltip.Paint(canvas, state.Theme(), full, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
	})
}

func (state *State) declareDetachedFilesBody(root string, body gfx.Rect) {
	session := state.contextSession()
	state.declareContextPanelBody(body, gfx.Point{}, session)
	state.contextPanelScope = tree.Sub(tree.Feature(root), tree.Name(contextPanelPart))
	if session != nil && session.files != nil && session.files.dialog != sftpDialogNone {
		state.declareSFTPDialog(body, session.files)
	}
	state.declareSFTPBookmarkDialog(session)
	state.declareSFTPMenu()
}

func (w *detachedPanelWindow) titlebarActions() func() {
	switch w.panel {
	case sidePanelMonitor:
		return w.declareMonitorTitlebarActions
	case sidePanelFiles:
		return w.declareFilesTitlebarActions
	case sidePanelAssistant:
		return w.declareAssistantTitlebarActions
	}
	return nil
}

func (w *detachedPanelWindow) declareMonitorTitlebarActions() {
	state := w.owner
	session := state.contextSession()
	if session == nil || session.stats == nil {
		return
	}
	m := state.messages.Monitor
	p := &session.stats.panel
	live := session.stats.state == remoteStatsReady
	interval := state.declareMonitorInterval(p, live)
	interval.Height(24).Shrink(0)
	state.declareMonitorMenu(interval)
	pause, hint := uint8(iconPause), m.Pause
	if p.paused {
		pause, hint = iconPlay, m.Resume
	}
	state.declareIconButton(hitMonitorPause, pause, hint, false, iconButtonQuiet).Size(24, 24)
}

func (w *detachedPanelWindow) declareFilesTitlebarActions() {
	state := w.owner
	session := state.contextSession()
	if session == nil || !session.hasServer() {
		return
	}
	disabled := session.phase != sshconn.PhaseConnected || !state.sftpManagersAvailable()
	state.declareIconButton(hitSFTPDetachPanel, iconSFTPTransfer, state.messages.SFTPWindow.Open, disabled, iconButtonQuiet).Size(24, 24)
}

func (w *detachedPanelWindow) declareAssistantTitlebarActions() {
	state := w.owner
	m := state.messages.AIPanel
	panel := &state.ai.panel
	state.declareAIFindButton(24)
	panel.body.newChat = state.declareIconButton(hitAINew, iconPlus, m.NewConversation, false, iconButtonQuiet).Size(24, 24)
	panel.body.history = state.declareIconButton(hitAIHistory, iconHistory, m.HistoryTitle, false, historyStyle(panel.history)).Size(24, 24)
	state.declareAIHostMemoryButton(24)
}

func (state *State) declareDetachedMonitorBody(body gfx.Rect) {
	state.monitorRect = body
	ui.Column().Absolute().Left(body.X).Top(body.Y).Size(body.Width, body.Height).
		Draw(func(d *ui.DrawContext) {
			state.monitorRect = d.Rect
			state.paintMonitorSurfaceWithHeader(d.Canvas, d.Rect, false)
		}).
		Children(func() {
			state.declareMonitorContentWithHeader(body.Width, body.Height, false)
		})
}

func (state *State) declareDetachedNotesBody(body gfx.Rect) {
	v := state.noteSidebarState()
	n := &v.content
	state.noteTokens()
	state.noteTokensFor(&n.view)
	p := state.ensureNotePage(n, noteSurfaceSidebar)
	v.bounds = body
	n.sourceBounds, n.previewBounds = gfx.Rect{}, gfx.Rect{}
	state.syncNoteSidebar()
	state.noteTreeRows(n, true)
	column := ui.Column().Absolute().Left(body.X).Top(body.Y).Width(body.Width).Height(body.Height)
	column.DrawOver(p.afterLayout)
	column.Children(func() {
		state.declareNoteSidebarColumn(n, body, body.Width)
	})
	state.declareNoteOverlays(n)
	state.declareNoteExit()
	if focus := n.view.focus; !focus.IsZero() {
		ui.Canvas().RequestFocusOnce(focus)
		n.view.focus = gfx.ID{}
	}
	state.autosaveNotes(ui.Canvas())
}

func (state *State) declareDetachedAssistantBody(body gfx.Rect) {
	panel, pal := &state.ai.panel, state.pal
	panel.declared = true
	panel.mode = aiPanelDocked
	panel.rect = body
	if panel.overDraw == nil {
		panel.overDraw = state.paintAIPanelOver
	}
	ui.Part(aiPanelPart)
	ui.Key("panel")
	ui.Column().Absolute().Left(body.X).Top(body.Y).Width(body.Width).Height(body.Height).
		Background(pal.workspace).Clip().DrawOver(panel.overDraw).Children(func() {
		state.declareAIPanelBody()
	})
}

func (w *detachedPanelWindow) openForm(form formDialog, fields ...formField) *formDialog {
	w.formSerial++
	w.formOpen = true
	initForm(&w.form, form, fields...)
	if w.window != nil && !w.window.Closed() {
		w.window.Invalidate()
	}
	return &w.form
}

func (w *detachedPanelWindow) closeForm() {
	if w == nil {
		return
	}
	w.formOpen = false
	w.form = formDialog{}
}

func (w *detachedPanelWindow) formEditor(hit gfx.ID) *text.Editor {
	if w == nil || !w.formOpen {
		return nil
	}
	return w.form.editor(hit)
}

func (w *detachedPanelWindow) formMultilineField(hit gfx.ID) *formField {
	if w == nil || !w.formOpen {
		return nil
	}
	return w.form.multilineField(hit)
}

func (w *detachedPanelWindow) submitForm() {
	if w == nil || !w.formOpen || w.owner == nil {
		return
	}
	form := &w.form
	if form.run == nil {
		w.closeForm()
		return
	}
	serial := w.formSerial
	message := form.run(w.owner, form)
	if w.formSerial != serial || !w.formOpen {
		return // run opened another form or closed this one
	}
	if message != "" {
		form.dialogError = message
		form.revealProblem = true
		return
	}
	w.closeForm()
}

func (w *detachedPanelWindow) clickForm(id gfx.ID) {
	if w == nil || !w.formOpen || w.owner == nil {
		return
	}
	switch id {
	case hitFormCheckbox:
		if w.form.checkLabel != "" {
			w.form.checked = !w.form.checked
		}
	case hitFormSubmit:
		w.submitForm()
	case hitFormBack:
		if w.form.back != nil {
			form := w.form
			w.closeForm()
			form.back(w.owner, &form)
		}
	case hitFormAlt:
		alt := w.form.alt
		w.closeForm()
		if alt != nil {
			alt(w.owner)
		}
	case hitFormCancel, hitFormClose:
		cancel := w.form.cancel
		w.closeForm()
		if cancel != nil {
			cancel(w.owner)
		}
	}
}

func (w *detachedPanelWindow) formKey(event gfx.KeyEvent) gfx.EventResult {
	if w == nil || !w.formOpen || w.owner == nil || event.Release || event.Repeat {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape {
		if editor := w.formEditor(event.Target); editor != nil {
			if _, composing := editor.Composition(); composing {
				return gfx.EventResult{}
			}
		}
		w.withDetachedContext(w.panel != sidePanelAssistant, func() { w.clickForm(hitFormClose) })
		if !w.closed && w.window != nil {
			w.window.Invalidate()
		}
		w.owner.invalidateWindow()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if event.Key == gfx.KeyEnter && event.Modifiers == 0 {
		if editor := w.formEditor(event.Target); editor != nil && w.formMultilineField(event.Target) == nil {
			if _, composing := editor.Composition(); !composing {
				w.withDetachedContext(w.panel != sidePanelAssistant, w.submitForm)
				if !w.closed && w.window != nil {
					w.window.Invalidate()
				}
				w.owner.invalidateWindow()
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) click(id gfx.ID) {
	if w == nil || w.closed || w.owner == nil {
		return
	}
	state := w.owner
	// Dock-back and pin are handled once by declareDetachedTitlebar's
	// btn.Clicked(); the panels must not see their hit IDs.
	if id == detachedPanelDockIDs[w.panel] || id == detachedPanelPinIDs[w.panel] {
		return
	}
	if w.formOpen {
		w.withDetachedContext(w.panel != sidePanelAssistant, func() { w.clickForm(id) })
		if !w.closed && w.window != nil {
			w.window.Invalidate()
		}
		state.invalidateWindow()
		return
	}
	switch w.panel {
	case sidePanelFiles:
		w.withDetachedContext(true, func() { state.clickSFTP(id) })
	case sidePanelMonitor:
		w.withDetachedContext(true, func() { state.clickMonitor(id) })
	case sidePanelNotes:
		w.withDetachedContext(true, func() { state.clickNoteSidebar(id) })
	case sidePanelAssistant:
		w.withDetachedContext(false, func() { state.aiPanelClick(id) })
	}
	if !w.closed && w.window != nil {
		w.window.Invalidate()
	}
	state.invalidateWindow()
}

func (w *detachedPanelWindow) bodyPointer(event gfx.PointerEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil || w.formOpen {
		return gfx.EventResult{}
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.sftpPanelPointer(event) })
		return res
	case sidePanelMonitor:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() { res, handled = state.monitorPointer(event) })
		if handled {
			return res
		}
	case sidePanelNotes:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.noteSidebarPointer(event) })
		if res.Handled || res.Repaint {
			return res
		}
	case sidePanelAssistant:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(false, func() {
			if res, handled = w.popups.pointer(event); handled {
				return
			}
			repaint := state.aiTrackPointer(event)
			res, handled = state.aiPointer(event)
			res.Repaint = res.Repaint || repaint
			handled = handled || repaint
		})
		if handled {
			return res
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) bodyKey(event gfx.KeyEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil {
		return gfx.EventResult{}
	}
	if w.formOpen {
		return w.formKey(event)
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() {
			if res, handled = state.sftpBookmarkKey(event); handled {
				return
			}
			res, handled = state.sftpKey(event)
		})
		if handled {
			return res
		}
	case sidePanelMonitor:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() {
			if state.monitorProcessDetailsOpen() {
				if res, handled = state.remoteProcessDetailsKey(event); handled {
					return
				}
			}
			res, handled = state.monitorKey(event)
		})
		if handled {
			return res
		}
	case sidePanelNotes:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.notesKey(event) })
		if res.Handled || res.Repaint {
			return res
		}
	case sidePanelAssistant:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(false, func() {
			if res, handled = state.menuScrollKey(&w.popups, event); handled {
				return
			}
			if res, handled = state.selectTypeaheadKey(event); handled {
				return
			}
			res, handled = state.aiPanelKey(event)
		})
		if handled {
			return res
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) shortcut(event gfx.KeyEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil || w.formOpen {
		return gfx.EventResult{}
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() {
			if chord, ok := keymap.FromEvent(event); ok {
				action := state.workspaceShortcut(chord, event.Target)
				if res, handled = state.sftpClipboardShortcut(event, action); handled {
					return
				}
				if res, handled = state.sftpDialogClipboardShortcut(event, action); handled {
					return
				}
				if action == shortcutFind {
					if res, handled = state.sftpFilterShortcut(event.Target); handled {
						return
					}
				}
				if action == shortcutFilesPath {
					if res, handled = state.sftpPathShortcut(event.Target); handled {
						return
					}
				}
			}
		})
		if handled {
			return res
		}
	case sidePanelMonitor:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() {
			if state.monitorProcessDetailsOpen() {
				res, handled = state.remoteDetailShortcut(event)
			}
		})
		if handled {
			return res
		}
	case sidePanelNotes:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.notesKey(event) })
		if res.Handled || res.Repaint {
			return res
		}
	case sidePanelAssistant:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(false, func() {
			if res, handled = state.aiPanelShortcut(event); !handled {
				res, handled = state.aiPanelKey(event)
			}
		})
		if handled {
			return res
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) bodyScroll(event gfx.ScrollEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil {
		return gfx.EventResult{}
	}
	if w.formOpen {
		return gfx.EventResult{Handled: true}
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		w.withDetachedContext(true, func() {
			if session := state.contextSession(); session != nil && session.files != nil {
				res = state.scrollSFTP(session.files, event)
			}
		})
		if res.Handled || res.Repaint {
			return res
		}
	case sidePanelMonitor:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() { res, handled = state.scrollMonitor(event) })
		if handled {
			return res
		}
	case sidePanelNotes:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.notesScroll(event) })
		if res.Handled || res.Repaint {
			return res
		}
	case sidePanelAssistant:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(false, func() {
			if res, handled = w.popups.wheel(event); handled {
				return
			}
			res, handled = state.aiScroll(event)
		})
		if handled {
			return res
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) fileDrop(event gfx.FileDropEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil || w.formOpen {
		return gfx.EventResult{}
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.fileDropOnDetachedFilesPanel(event) })
		return res
	case sidePanelAssistant:
		if event.Phase == gfx.FileDropLeave {
			return gfx.EventResult{Repaint: state.aiDropHover(false)}
		}
		if event.Phase == gfx.FileDropOver {
			return gfx.EventResult{Handled: true, Repaint: state.aiDropHover(true)}
		}
		state.aiDropHover(false)
		state.aiAttachPaths(event.Paths)
		return gfx.EventResult{Handled: len(event.Paths) > 0, Repaint: true}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) bodyTextInput(context app.TextInputContext) *app.TextInput {
	if w == nil || w.closed || w.owner == nil || context.ID.IsZero() {
		return nil
	}
	if w.formOpen {
		if editor := w.formEditor(context.ID); editor != nil {
			return &app.TextInput{Editor: editor}
		}
		return nil
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var input *app.TextInput
		w.withDetachedContext(true, func() { input = state.SFTPInput(context) })
		return input
	case sidePanelNotes:
		var input *app.TextInput
		w.withDetachedContext(true, func() { input = state.NotesInput(context) })
		return input
	case sidePanelAssistant:
		var input *app.TextInput
		w.withDetachedContext(false, func() { input = state.AIPanelInput(context) })
		return input
	}
	return nil
}

func (w *detachedPanelWindow) onClosed() {
	if w == nil || w.owner == nil {
		return
	}
	state := w.owner
	w.closeForm()
	w.chipDrag.cancel()
	w.closed = true
	state.removeDetachedPanelRecord(w)
	if w.docking || state.closed {
		return
	}
	// Closing the detached window via OS chrome closes the logical panel for its
	// bound session (or global panel) so it does not unexpectedly claim space
	// inside the main window.
	switch w.panel {
	case sidePanelFiles:
		session, _ := state.sessionByIDPointer(w.sessionID)
		state.releaseIdleSFTP(session)
		if state.sftpMenu.session == w.sessionID {
			state.sftpMenu.open = false
		}
		if ws, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(w.sessionID)); ok && state.deck.ActivePane(ws) == pane {
			if ctx, has := state.deck.Context(ws); has && ctx.Open {
				ctx.Open = false
				_ = state.deck.SetContext(ws, ctx)
				if ws == state.deck.ActiveWorkspace() {
					state.fitWorkspaceTerminals(ws)
				}
				state.save()
			}
		}
	case sidePanelMonitor:
		session, _ := state.sessionByIDPointer(w.sessionID)
		state.stopRemoteStats(session)
		if state.monitorMenuSession == w.sessionID {
			state.monitorMenu = false
		}
		if state.remote.processDetails.fromMonitor && state.remote.session == w.sessionID {
			state.closeRemoteProcessDetails()
		}
		if ws, pane, ok := state.deck.PaneForSession(layoutcore.SessionID(w.sessionID)); ok && state.deck.ActivePane(ws) == pane {
			if ctx, has := state.deck.Context(ws); has && ctx.MonitorOpen {
				ctx.MonitorOpen = false
				_ = state.deck.SetContext(ws, ctx)
				if ws == state.deck.ActiveWorkspace() {
					state.fitWorkspaceTerminals(ws)
					state.fitSFTP(state.viewport)
				}
				state.save()
			}
		}
	case sidePanelNotes:
		v := state.noteSidebarState()
		if v != nil && v.open {
			v.open = false
			v.stopCapture()
			state.save()
		}
	case sidePanelAssistant:
		state.setAIPanelOpen(false)
	}
	state.invalidateWindow()
}
