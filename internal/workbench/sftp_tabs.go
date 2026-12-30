package workbench

import (
	"fmt"
	"slices"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

// sftpManagersAvailable reports whether the pinned SFTP workspace is available
// in this window (unavailable only in terminal-only popout windows).
func (state *State) sftpManagersAvailable() bool {
	return !state.terminalOnly
}

// pinnedSFTPTabVisible reports whether the top-bar File transfer tab is shown.
// While the workspace is hosted in a detached window, the top-bar tab is hidden
// so it does not occupy space in the main window. Otherwise, with "Show file
// transfer tab by default" on it is shown until closed in this window; with it
// off the tab stays out of the bar until entered in the main window and hides
// again once all sub-tabs close.
func (state *State) pinnedSFTPTabVisible() bool {
	if !state.sftpManagersAvailable() || state.sftpPinnedTabDismissed || state.sftpWorkspaceDetached() {
		return false
	}
	return state.sftpPinnedTab || state.sftpPinnedTabRevealed && state.pinnedSFTPCount() > 0
}

// fileTransferCause names what is asking for the File transfer workspace.
type fileTransferCause uint8

const (
	// fileTransferAfterTabClose is a closed tab: the page behind it takes the
	// front, and the pinned File transfer tab only stays in the window bar.
	fileTransferAfterTabClose fileTransferCause = iota
	// fileTransferByUser is the user asking for the workspace from a session,
	// host, toolbar, command palette or the pinned tab itself.
	fileTransferByUser
)

// shouldOpenFileTransferWindow reports whether the File transfer workspace
// should be opened in its standalone window. Closing a tab never opens it, even
// with "Show file transfer tab by default" on and the last tab gone: pinning
// keeps a tab in the bar, it is not a request to pop the workspace out (#3510).
// Only a user request opens the window, and one already open is presented by
// the caller rather than opened a second time.
func shouldOpenFileTransferWindow(pinnedDefault bool, remainingTabs int, windowOpen bool, cause fileTransferCause) bool {
	if cause == fileTransferAfterTabClose {
		// Neither the setting nor tabs still open make a close a window request;
		// with tabs left the neighbour takes over, and the pinned tab stays put.
		return false
	}
	return !windowOpen
}

// pinnedSFTPClosable reports whether the top-bar File transfer tab offers its
// close button. A visible tab is always closable, whether it is shown by
// default, revealed by entry, or empty.
func (state *State) pinnedSFTPClosable() bool {
	return state.sftpManagersAvailable() && state.pinnedSFTPTabVisible()
}

// revealPinnedSFTPTab shows the top-bar File transfer tab on entry from a
// session, host or the command palette, clearing an earlier close in this window.
func (state *State) revealPinnedSFTPTab() {
	state.sftpPinnedTabDismissed = false
	if !state.sftpPinnedTab {
		state.sftpPinnedTabRevealed = true
	}
	state.chrome.geometry.valid = false
}

// closePinnedSFTPTab is the top-bar File transfer tab's close button: with open
// sub-tabs it asks before closing them all; an empty tab hides at once.
func (state *State) closePinnedSFTPTab() {
	if !state.pinnedSFTPClosable() {
		return
	}
	if state.pinnedSFTPCount() > 0 {
		state.confirmCloseAllSFTPTabs()
		return
	}
	state.sftpPinnedTabDismissed = true
	state.sftpPinnedTabRevealed = false
	state.chrome.geometry.valid = false
	state.leaveHiddenPinnedSFTPTab()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// confirmCloseAllSFTPTabs asks for a destructive confirmation before closing
// every open sub-tab in the SFTP workspace and hiding the top-bar tab.
func (state *State) confirmCloseAllSFTPTabs() {
	count := state.pinnedSFTPCount()
	if !state.pinnedSFTPClosable() || count == 0 {
		return
	}
	m := state.messages.SFTPWindow
	description := fmt.Sprintf(m.CloseAllDescriptionFmt, count)
	if state.sftpWorkspace != nil && state.sftpWorkspace.hasWork() {
		description = fmt.Sprintf(m.CloseAllActiveDescriptionFmt, count)
	}
	state.openForm(formDialog{
		title:       m.CloseAllTitle,
		description: description,
		submit:      m.CloseAllConfirm,
		danger:      true,
		run: func(state *State, _ *formDialog) string {
			// Returning to the terminal refreshes its files only after the modal is gone.
			state.closeModal()
			state.closeAllSFTPTabs()
			return ""
		},
	})
}

// closeAllPaneTabs closes workspace-level dialogs/popovers and removes every
// open sub-tab across both panes, removing inactive tabs first so intermediate
// removals do not wake a pendingConnect tab that is also being closed.
func (w *sftpWindow) closeAllPaneTabs() {
	if w == nil || w.closed {
		return
	}
	w.clearCloseConfirm()
	w.fileProperties.close()
	w.clearPendingSudoSFTP()
	w.clearTransientUI()
	var activeTabs []*sftpPaneTab
	for side := range 2 {
		activeID := w.panes[side].activeTabID
		for _, tab := range slices.Clone(w.panes[side].tabs) {
			if tab == nil || tab.closed {
				continue
			}
			if tab.id == activeID {
				activeTabs = append(activeTabs, tab)
				continue
			}
			w.removePaneTab(tab, false)
		}
	}
	for _, tab := range activeTabs {
		if tab != nil && !tab.closed {
			w.removePaneTab(tab, false)
		}
	}
}

// closeAllSFTPTabs closes every open sub-tab across both SFTP panes, hides the
// top-bar File transfer tab for this window, and persists once.
func (state *State) closeAllSFTPTabs() {
	w := state.sftpWorkspace
	if w == nil || w.closed {
		return
	}
	state.sftpPinnedTabRevealed = false
	state.sftpPinnedTabDismissed = true
	w.closeAllPaneTabs()
	state.chrome.geometry.valid = false
	state.leaveHiddenPinnedSFTPTab()
	state.save()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// leaveHiddenPinnedSFTPTab moves away from sectionSFTP when the pinned File
// transfer tab is hidden (for example after closing its last sub-tab while
// default visibility is disabled).
func (state *State) leaveHiddenPinnedSFTPTab() {
	if state.pinnedSFTPCount() == 0 {
		state.sftpPinnedTabRevealed = false
	}
	if state.activeSection != sectionSFTP || state.pinnedSFTPTabVisible() {
		return
	}
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if !state.activateTabAfterClose(0) {
		state.setActiveSection(sectionHosts)
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) activeSFTPWindow() *sftpWindow {
	if state.activeSection != sectionSFTP || state.sftpWorkspaceDetached() {
		return nil
	}
	if state.sftpWorkspace == nil || state.sftpWorkspace.closed {
		return nil
	}
	return state.sftpWorkspace
}

func (state *State) sftpFileDialogOpen() bool {
	if w := state.activeSFTPWindow(); w != nil && !w.closed {
		return w.openDialogTab() != nil
	}
	session := state.contextSession()
	return session != nil && session.files != nil && session.files.dialogOpen() && state.filesPanelAcceptsInput()
}

func (state *State) cycleWindowTabs(delta int) bool {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	pinnedStop := state.pinnedSFTPTabVisible()
	offset := 0
	if pinnedStop {
		offset = 1
	}
	activatePinned := func() bool {
		state.openPinnedSFTPTab()
		return state.activeSection == sectionSFTP
	}
	if state.tabOrientation == tabsHorizontal {
		regular := state.windowTabCount()
		count := regular + offset
		if count < 2 {
			return false
		}
		current := -1
		if pinnedStop && state.activeSection == sectionSFTP {
			current = 0
		} else if active, ok := state.activeWindowTab(); ok {
			current = state.windowTabIndex(active) + offset
		}
		next := 0
		if current < 0 {
			if delta < 0 {
				next = count - 1
			}
		} else {
			next = (current + delta%count + count) % count
		}
		if pinnedStop && next == 0 {
			return activatePinned()
		}
		tab, ok := state.windowTabAt(next - offset)
		if !ok {
			return false
		}
		return state.activateWindowTab(tab)
	}
	tabs := state.visualWorkspaceTabs()
	// The floating bar can offer Settings even though its own page restores
	// the vertical rail. Keep that stop in the cycle on both sides of the switch.
	regular := len(tabs) + state.documentTabCount()
	settings := state.settingsTab && state.borderless.enabled && slices.ContainsFunc(tabs, func(tab layoutcore.WorkspaceInfo) bool {
		return state.borderlessWorkspace(tab.ID)
	})
	count := regular + offset
	if settings {
		count++
	}
	if count < 2 {
		return false
	}
	current := -1
	switch {
	case pinnedStop && state.activeSection == sectionSFTP:
		current = 0
	case state.activeSection == sectionDocument:
		if index := state.documentTabIndex(state.activeDocumentTab); index >= 0 {
			current = len(tabs) + index + offset
		}
	case state.activeSection == sectionSettings && settings:
		current = regular + offset
	case state.activeSection == sectionTerminal:
		active := state.deck.ActiveWorkspace()
		if idx := slices.IndexFunc(tabs, func(tab layoutcore.WorkspaceInfo) bool {
			return tab.ID == active
		}); idx >= 0 {
			current = idx + offset
		}
	}
	next := 0
	if current < 0 {
		if delta < 0 {
			next = count - 1
		}
	} else {
		next = (current + delta%count + count) % count
	}
	if pinnedStop && next == 0 {
		return activatePinned()
	}
	if settings && next-offset == regular {
		state.openSettings()
		return true
	}
	return state.activateVerticalTabAt(tabs, next-offset)
}

func (state *State) activateVerticalTabAt(tabs []layoutcore.WorkspaceInfo, index int) bool {
	if index < 0 {
		return false
	}
	if index < len(tabs) {
		return state.activateTab(index)
	}
	docIndex := index - len(tabs)
	if docIndex < len(state.documentTabs) {
		return state.activateDocumentTabAt(docIndex)
	}
	if state.settingsTabShown() {
		return state.activateSettingsTab()
	}
	return false
}

func (state *State) topTabCount() int {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if state.tabOrientation == tabsVertical && state.verticalTabsGrouped() {
		return len(state.visualWorkspaceTabs()) + state.fileTabCount()
	}
	return state.windowTabCount()
}

func (state *State) activateTopTab(index int) bool {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if state.tabOrientation == tabsVertical && state.verticalTabsGrouped() {
		return state.activateVerticalTabAt(state.visualWorkspaceTabs(), index)
	}
	tab, ok := state.windowTabAt(index)
	if !ok {
		return false
	}
	return state.activateWindowTab(tab)
}

func (state *State) closeSFTPTabForSource(sessionID uint32) {
	w := state.sftpWorkspace
	if w == nil || w.closed || sessionID == 0 {
		return
	}
	for _, tab := range w.allTabs() {
		if !tab.isLocal() && !tab.ownsConnection && tab.sourceSessionID == sessionID {
			w.removePaneTab(tab, true)
		}
	}
}

func (state *State) rebuildFileTabOptions() {
	total := state.documentTabCount()
	if cap(state.fileTabOptions) < total {
		state.fileTabOptions = make([]components.TabOption, 0, total)
	} else {
		state.fileTabOptions = state.fileTabOptions[:0]
	}
	for _, doc := range state.documentTabs {
		if doc == nil || doc.closed || !doc.inMainTab {
			continue
		}
		state.fileTabOptions = append(state.fileTabOptions, components.TabOption{
			ID:    documentTabID(doc.tabID),
			Label: state.documentTabTitle(doc),
		})
	}
}

func (state *State) activeTopTabFocusHit() gfx.ID {
	if state.activeSection == sectionSFTP {
		if w := state.activeSFTPWindow(); w != nil {
			side := w.activeSide
			if w.panes[side].mode == sftpPaneSelectHost {
				return sftpPanePickerSearch[side]
			}
			if tab := w.visibleTabOn(side); tab != nil && tab.ready() {
				if !state.sftpPathVisible(tab.folder()) {
					return sftpWindowPathEdit[side]
				}
				return sftpWindowPath[side]
			}
			return sftpPaneSelectHostBtn[side]
		}
	}
	if state.activeSection == sectionDocument {
		if doc := state.activeDocumentTabWindow(); doc != nil {
			if doc.note != nil {
				return hitNoteBody
			}
			return hitDocumentInput
		}
	}
	return state.activeTerminalFocusHit()
}

const (
	fileTabPart       = "sftp-file-tab"
	fileTabLocalPart  = "local"
	fileTabRemotePart = "remote"
)

func fileTabScope() gfx.Scope {
	return tree.Sub(tree.Feature(shellPageRoot), tree.Name(fileTabPart))
}

func (state *State) fileTabOwns(id gfx.ID) bool {
	return !id.IsZero() && tree.Within(id.Scope(), fileTabScope())
}

func (state *State) fileTabHit(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	return state.fileTabOwns(id) || tree.Within(id.Scope(), sftpWindowHits)
}

// sftpTabPaneRects allocates the full edge-to-edge workspace height to the dual
// panes, reserving a slim bottom status strip only when live operational status
// (browse sync, active error/spinner, compression/deletion, or route indicator)
// needs to be shown.
func sftpTabPaneRects(bounds gfx.Rect, showStatus bool) (body, status gfx.Rect) {
	topBorder := float32(1)
	inner := gfx.Rect{
		X:      bounds.X,
		Y:      bounds.Y + topBorder,
		Width:  bounds.Width,
		Height: max(bounds.Height-topBorder, 0),
	}
	if !showStatus {
		return inner, gfx.Rect{}
	}
	statusHeight := sftpWindowStatusHeight + 1
	body = gfx.Rect{
		X:      inner.X,
		Y:      inner.Y,
		Width:  inner.Width,
		Height: max(inner.Height-statusHeight, 0),
	}
	status = gfx.Rect{
		X:      inner.X,
		Y:      body.Y + body.Height,
		Width:  inner.Width,
		Height: statusHeight,
	}
	return body, status
}

func (state *State) declareSFTPTab() {
	if state.activeSection != sectionSFTP || state.sftpWorkspaceDetached() {
		return
	}
	w := state.ensureSFTPWorkspaceInitialized()
	bounds := state.fileManagerPixelBounds(state.viewport)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.fileManagerRect = bounds
	state.declareSFTPWorkspaceIn(w, bounds)
}

func (state *State) declareSFTPWorkspaceIn(w *sftpWindow, bounds gfx.Rect) {
	if w == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	w.ui.size = gfx.Size{Width: bounds.Width, Height: bounds.Height}
	w.ui.bounds = bounds
	w.ui.body = gfx.Rect{}
	w.ui.panes[0] = sftpWindowScratch{buttons: w.ui.panes[0].buttons[:0]}
	w.ui.panes[1] = sftpWindowScratch{buttons: w.ui.panes[1].buttons[:0]}
	ui.Part(fileTabPart)
	ui.Column().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).
		Clip().Background(w.workspaceGround()).Children(func() {
		state.declareSFTPTabContent(w, bounds)
	})
	dialogBounds := bounds
	if w.detached {
		dialogBounds = ui.PageBounds()
	}
	if btab := w.openBookmarkTab(); btab != nil {
		w.placeBrowserForTab(btab).declareBookmarkDialog()
	}
	if dtab := w.openDialogTab(); dtab != nil {
		state.declareSFTPDialog(dialogBounds, dtab.view)
	}
	w.declareConfirmations()
	w.declarePlacesMenu()
	w.declareSubtabOverflowPopovers()
	w.declareSubtabContextMenu()
	w.declareWindowMenu()
	w.declareHeaderMenus(&w.ui.headerAnchor)
	w.declareDisplaySettingsPopovers()
	w.declareContainerMenu()
	state.declareSFTPFileProperties(dialogBounds, &w.fileProperties)
}

func (state *State) declareSFTPTabContent(w *sftpWindow, bounds gfx.Rect) {
	ui.Divider().Height(1).FillWidth().Background(state.sftpPaneDivider())
	showStatus := w.hasStatusBar()
	body, status := sftpTabPaneRects(bounds, showStatus)
	w.ui.body = body
	w.declarePanes(body, true)
	if showStatus {
		state.declareSFTPTabStatus(w, bounds, status)
	}
}

func (state *State) declareSFTPTabStatus(w *sftpWindow, bounds, rect gfx.Rect) {
	ui.Column().Absolute().
		Left(rect.X - bounds.X).Top(rect.Y - bounds.Y).
		Width(rect.Width).Height(rect.Height).Background(state.sftpPaneControlBg()).Children(func() {
		ui.Divider().Height(1).FillWidth().Background(state.sftpPaneDivider())
		ui.Row().Height(sftpWindowStatusHeight).FillWidth().PadX(10).Items(ui.Center).Children(func() {
			w.declareStatusLine()
		})
	})
}

func (state *State) paintSFTPTab(canvas *gfx.Canvas, bounds gfx.Rect) {
	w := state.activeSFTPWindow()
	if w == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.fileManagerRect = bounds
	canvas.Clip(bounds)
	defer canvas.Unclip()
	w.paintTabDetails(canvas, bounds)
}

// sftpTooltipHitInside reports whether the hit whose tooltip the SFTP
// workspace would paint lies inside the workspace bounds. The hover tooltip
// reads every hit in the canvas, so without this check a titlebar or assistant
// panel button would be clamped to the narrower SFTP viewport and its tooltip
// would appear beside the icon instead of under it.
func (state *State) sftpTooltipHitInside(canvas *gfx.Canvas, bounds gfx.Rect) bool {
	id := canvas.Hovered()
	if disabled := canvas.HoveredDisabled(); !disabled.IsZero() {
		id = disabled
	}
	if id.IsZero() && state.sftpWorkspace != nil {
		id = state.sftpWorkspace.ui.tooltip.Holding()
	}
	if id.IsZero() {
		id = canvas.FocusVisible()
	}
	if id.IsZero() {
		return false
	}
	hits := canvas.Hits()
	for index := len(hits) - 1; index >= 0; index-- {
		hit := hits[index]
		if hit.ID != id || hit.Block {
			continue
		}
		if hit.Hint == "" {
			return false
		}
		center := gfx.Point{X: hit.Bounds.X + hit.Bounds.Width/2, Y: hit.Bounds.Y + hit.Bounds.Height/2}
		return pointInRect(center.X, center.Y, bounds)
	}
	return false
}

func (w *sftpWindow) paintTabDetails(canvas *gfx.Canvas, bounds gfx.Rect) {
	state := w.owner
	for side := range 2 {
		tab := w.visibleTabOn(side)
		if tab != nil && !tab.isLocal() && !tab.pendingConnect && tab.view.worker == nil {
			w.paintPaneConnectingDetails(canvas, side, tab)
			continue
		}
		if s := &w.ui.panes[side]; s.list.Valid() {
			w.paintPaneDetails(canvas, s, side)
		}
	}
	w.paintPaneSubtabParts(canvas)
	w.paintPaneHeaderOverlays(canvas, true)
	if w.drag.active {
		w.paintDrag(canvas)
	} else if w.foreign.active {
		w.paintForeignDrag(canvas)
	}
	w.notices.paintAt(canvas, state.Theme(), bounds, state.toastPlacement.position())
	if !w.detached && state.sftpTooltipHitInside(canvas, bounds) {
		w.ui.tooltip.Paint(canvas, state.Theme(), bounds, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
	}
	if !w.pendingFocus.IsZero() {
		canvas.RequestFocus(w.pendingFocus)
		w.pendingFocus = gfx.ID{}
	}
}

func (state *State) SFTPTabInput(context app.TextInputContext) *app.TextInput {
	w := state.activeSFTPWindow()
	if w == nil || context.ID.IsZero() {
		return nil
	}
	return w.textInput(context)
}

func (state *State) sftpTabPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil {
		return gfx.EventResult{}, false
	}
	if state.aiPanelVisible() && state.ai.panel.rect.Width > 0 &&
		pointInRect(event.X, event.Y, state.ai.panel.rect) {
		return gfx.EventResult{}, false
	}
	if w.subtabDrag.armed || w.subtabDrag.active || w.drag.armed || w.drag.active {
		return w.pointer(event), true
	}
	owns := state.fileTabOwns(event.Target)
	if !owns && !state.fileTabHit(event.Target) && !pointInRect(event.X, event.Y, state.fileManagerRect) {
		return gfx.EventResult{}, false
	}
	return w.pointer(event), true
}

func (state *State) sftpTabKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyF2 && !event.Release && !event.Repeat && event.Modifiers == 0 {
		if w.containerMenu.open {
			return gfx.EventResult{}, false
		}
		return w.key(event), true
	}
	if w.localListBlocked() || w.drag.active || w.drag.armed || w.subtabDrag.active || w.subtabDrag.armed {
		return w.key(event), true
	}
	if !state.fileTabHit(event.Target) {
		return gfx.EventResult{}, false
	}
	return w.key(event), true
}

func (state *State) sftpTabShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil || !state.fileTabHit(event.Target) {
		return gfx.EventResult{}, false
	}
	result := w.shortcut(event)
	return result, result.Handled
}

func (state *State) sftpTabScroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil || !pointInRect(event.X, event.Y, state.fileManagerRect) {
		return gfx.EventResult{}, false
	}
	result := w.scroll(event)
	return result, result.Handled
}

func (state *State) sftpTabFileDrop(event gfx.FileDropEvent) (gfx.EventResult, bool) {
	w := state.activeSFTPWindow()
	if w == nil || event.Phase != gfx.FileDropLeave && !pointInRect(event.X, event.Y, state.fileManagerRect) {
		return gfx.EventResult{}, false
	}
	return w.fileDrop(event), true
}
