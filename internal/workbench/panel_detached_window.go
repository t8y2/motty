package workbench

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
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

var detachedPanelPageSeq atomic.Uint64

// detachedPanelWindow hosts one of the four detachable side panels (files,
// monitor, notes, assistant) in an independent system ContentWindow while
// reading and mutating the owning workbench State's live model directly.
type detachedPanelWindow struct {
	owner     *State
	panel     sidePanel
	module    detachableModule
	window    *app.ContentWindow
	page      *ui.Page
	root      string
	chipDrag  detachedChipDrag
	closed    bool
	docking   bool
	onDockFn  func()
	actionsFn func()
}

// sidePanelDetached reports whether panel currently has a live standalone
// ContentWindow open. Kept as a pure field check so hot paint/layout callers
// inline it without altering escape analysis.
func (state *State) sidePanelDetached(panel sidePanel) bool {
	return state != nil && panel < sidePanelCount && state.moduleWindows.detached[panel]
}

// detachSidePanelAt opens (or raises) a standalone ContentWindow for panel and
// removes it from the main window's docked layout, freeing room for terminals.
func (state *State) detachSidePanelAt(panel sidePanel, drop *gfx.Point) bool {
	if state == nil || state.closed || state.terminalOnly || state.options.OpenContentWindow == nil {
		return false
	}
	mod, ok := sidePanelDetachable(panel)
	if !ok {
		return false
	}
	state.ensureSidePanelOpenState(panel)
	if existing := state.moduleWindows.panels[panel]; existing != nil && !existing.closed && existing.window != nil && !existing.window.Closed() {
		existing.window.Show()
		existing.window.Invalidate()
		return true
	}
	w := &detachedPanelWindow{
		owner:  state,
		panel:  panel,
		module: mod,
	}
	w.onDockFn = func() { state.dockSidePanelToMain(panel, nil) }
	w.actionsFn = w.titlebarActions()
	width, height, origin := state.detachedWindowBounds(mod, drop)
	win, err := state.options.OpenContentWindow(w.config(width, height, origin), nil)
	if err != nil {
		state.fileOpenNotice(nil, state.moduleLabel(mod), err.Error(), components.ToastError)
		return false
	}
	w.window = win
	state.moduleWindows.panels[panel] = w
	state.moduleWindows.detached[panel] = true
	state.panelDockChanged()
	win.Show()
	win.Invalidate()
	state.invalidateWindow()
	return true
}

// dockSidePanelToMain closes the detached window for panel and restores it into
// the main window (optionally moving it to edge if dropped on a dock zone).
func (state *State) dockSidePanelToMain(panel sidePanel, edge *components.DockEdge) {
	if state == nil || state.closed || panel >= sidePanelCount {
		return
	}
	w := state.moduleWindows.panels[panel]
	if w != nil {
		w.chipDrag.cancel()
		w.docking = true
		w.closed = true
		state.moduleWindows.panels[panel] = nil
		state.moduleWindows.detached[panel] = false
		if w.window != nil {
			w.window.Close()
		}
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

func (state *State) closeDetachedSidePanel(panel sidePanel) {
	if state == nil || panel >= sidePanelCount {
		return
	}
	w := state.moduleWindows.panels[panel]
	if w == nil {
		return
	}
	w.chipDrag.cancel()
	w.docking = true
	w.closed = true
	state.moduleWindows.panels[panel] = nil
	state.moduleWindows.detached[panel] = false
	if w.window != nil {
		w.window.Close()
	}
}

func (state *State) closeAllDetachedPanels() {
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		state.closeDetachedSidePanel(panel)
	}
}

func (state *State) invalidateDetachedPanels() {
	for panel := sidePanel(0); panel < sidePanelCount; panel++ {
		if w := state.moduleWindows.panels[panel]; w != nil && !w.closed && w.window != nil && !w.window.Closed() {
			w.window.Invalidate()
		}
	}
}

// syncDetachedPanels keeps live detached side panels aligned with the main
// window's currently active terminal session and background data updates.
func (state *State) syncDetachedPanels() {
	if state == nil || state.closed {
		return
	}
	if state.sidePanelDetached(sidePanelFiles) {
		state.ensureContextSFTP()
		state.moduleWindows.panels[sidePanelFiles].window.Invalidate()
	}
	if state.sidePanelDetached(sidePanelMonitor) {
		state.ensureMonitor(state.contextSession())
		state.moduleWindows.panels[sidePanelMonitor].window.Invalidate()
	}
	if state.sidePanelDetached(sidePanelNotes) {
		state.syncNoteSidebar()
		state.moduleWindows.panels[sidePanelNotes].window.Invalidate()
	}
	if state.sidePanelDetached(sidePanelAssistant) {
		state.moduleWindows.panels[sidePanelAssistant].window.Invalidate()
	}
}

func (state *State) ensureSidePanelOpenState(panel sidePanel) {
	switch panel {
	case sidePanelFiles:
		ws := state.deck.ActiveWorkspace()
		if ws != 0 {
			ctx, _ := state.deck.Context(ws)
			ctx.Kind = layoutcore.ContextSFTP
			ctx.Open = true
			if state.sftpPanelWidth > 0 && (ctx.Width <= 0 || ctx.Width == layoutcore.DefaultContextWidth) {
				ctx.Width = state.sftpPanelWidth
			}
			_ = state.deck.SetContext(ws, ctx)
		}
		state.openSFTP(state.contextSession())
	case sidePanelMonitor:
		ws := state.deck.ActiveWorkspace()
		if ws != 0 {
			ctx, _ := state.deck.Context(ws)
			ctx.MonitorOpen = true
			if state.monitorWidth > 0 && (ctx.MonitorWidth <= 0 || ctx.MonitorWidth == layoutcore.DefaultMonitorWidth) {
				ctx.MonitorWidth = state.monitorWidth
			}
			_ = state.deck.SetContext(ws, ctx)
		}
		state.ensureMonitor(state.contextSession())
	case sidePanelNotes:
		v := state.noteSidebarState()
		v.open = true
		state.refreshNoteHosts()
	case sidePanelAssistant:
		if !state.elevated {
			_, _ = state.aiStore()
			state.ai.open = true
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
	prevDetachedInput := state.moduleWindows.detachedInput
	state.moduleWindows.detachedInput = true
	prevOwner := state.moduleWindows.detachedOwner
	state.moduleWindows.detachedOwner = w
	prevSection := state.activeSection
	prevEpoch := state.activeSectionEpoch
	if terminal && prevSection != sectionTerminal {
		state.activeSection = sectionTerminal
	}
	defer func() {
		state.moduleWindows.detachedInput = prevDetachedInput
		state.moduleWindows.detachedOwner = prevOwner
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
		panel := w.panel
		onDock = func() { state.dockSidePanelToMain(panel, nil) }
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
}

func (w *detachedPanelWindow) subtitle() string {
	state := w.owner
	switch w.panel {
	case sidePanelFiles, sidePanelMonitor:
		if session := state.contextSession(); session != nil {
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
	base := app.Config{
		Title:          state.moduleLabel(w.module),
		Icon:           state.WindowIcon(),
		Width:          width,
		Height:         height,
		MinWidth:       minW,
		MinHeight:      minH,
		Origin:         origin,
		WindowMode:     app.WindowCustomTitlebar,
		TitlebarHeight: standaloneTitlebarHeight,
		WindowControls: state.WindowControlsStyle,
		ClearColor:     windowClearColor(state.pal.workspace),
		WindowBorderColor: func() app.Color {
			return windowClearColor(state.pal.windowStroke)
		},
		Tree:       &tree,
		Paint:      w.paint,
		OnPointer:  w.bodyPointer,
		OnKey:      w.bodyKey,
		OnShortcut: w.shortcut,
		OnScroll:   w.bodyScroll,
		OnFileDrop: w.fileDrop,
		TextInput:  w.bodyTextInput,
		OnClosed:   w.onClosed,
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
				w.owner.dockSidePanelToMain(w.panel, edge)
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
	if w.panel == sidePanelAssistant {
		state.ai.panel.targetBounds = gfx.Rect{}
		state.aiPanelBeginPaint()
	}
	w.ensurePage().Draw(canvas, full, w.declareView)
	if w.panel == sidePanelAssistant && state.ai.panel.declared {
		state.paintAIPanel(canvas, size)
		state.ai.panel.declared = false
	}
}

func (state *State) declareDetachedFilesBody(root string, body gfx.Rect) {
	session := state.contextSession()
	prevDocked, prevDrawer := state.contextPanelDocked, state.contextDrawerOpen
	state.contextPanelDocked = true
	state.contextDrawerOpen = false
	defer func() {
		state.contextPanelDocked = prevDocked
		state.contextDrawerOpen = prevDrawer
	}()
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
	panel.body.newChat = state.declareIconButton(hitAINew, iconPlus, m.NewConversation, false, iconButtonQuiet).Size(24, 24)
	panel.body.history = state.declareIconButton(hitAIHistory, iconHistory, m.HistoryTitle, false, historyStyle(panel.history)).Size(24, 24)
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

func (w *detachedPanelWindow) click(id gfx.ID) {
	if w == nil || w.closed || w.owner == nil {
		return
	}
	state := w.owner
	// Dock-back is handled once by declareDetachedTitlebar's btn.Clicked().
	if id == detachedPanelDockIDs[w.panel] {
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
	if w == nil || w.closed || w.owner == nil {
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
			if state.aiTrackPointer(event) {
				res, handled = gfx.EventResult{Repaint: true}, true
				return
			}
			res, handled = state.aiPointer(event)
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
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() { res, handled = state.sftpKey(event) })
		if handled {
			return res
		}
	case sidePanelMonitor:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(true, func() { res, handled = state.monitorKey(event) })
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
		w.withDetachedContext(false, func() { res, handled = state.aiPanelKey(event) })
		if handled {
			return res
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) shortcut(event gfx.KeyEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil {
		return gfx.EventResult{}
	}
	state := w.owner
	switch w.panel {
	case sidePanelNotes:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.notesKey(event) })
		if res.Handled || res.Repaint {
			return res
		}
	case sidePanelAssistant:
		var res gfx.EventResult
		var handled bool
		w.withDetachedContext(false, func() { res, handled = state.aiPanelKey(event) })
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
		w.withDetachedContext(false, func() { res, handled = state.aiScroll(event) })
		if handled {
			return res
		}
	}
	return gfx.EventResult{}
}

func (w *detachedPanelWindow) fileDrop(event gfx.FileDropEvent) gfx.EventResult {
	if w == nil || w.closed || w.owner == nil {
		return gfx.EventResult{}
	}
	state := w.owner
	switch w.panel {
	case sidePanelFiles:
		var res gfx.EventResult
		w.withDetachedContext(true, func() { res = state.fileDropOnPage(event) })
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
	w.chipDrag.cancel()
	w.closed = true
	if state.moduleWindows.panels[w.panel] == w {
		state.moduleWindows.panels[w.panel] = nil
		state.moduleWindows.detached[w.panel] = false
	}
	if w.docking || state.closed {
		return
	}
	// Closing the detached window via OS chrome closes the logical panel so it
	// does not unexpectedly claim space inside the main window.
	switch w.panel {
	case sidePanelFiles:
		state.hideFilesPanel(state.contextSession())
	case sidePanelMonitor:
		state.closeMonitor()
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
