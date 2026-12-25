package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/sshconn"
)

var (
	hitSFTPSubtabInline = tree.ID(sftpWindowHits, "subtab-inline")

	hitSFTPSubtabMenuDismiss      = tree.ID(sftpWindowHits, "subtab-ctx-dismiss")
	hitSFTPSubtabMenuRename       = tree.ID(sftpWindowHits, "subtab-ctx-rename")
	hitSFTPSubtabMenuLock         = tree.ID(sftpWindowHits, "subtab-ctx-lock")
	hitSFTPSubtabMenuDuplicate    = tree.ID(sftpWindowHits, "subtab-ctx-duplicate")
	hitSFTPSubtabMenuMoveOther    = tree.ID(sftpWindowHits, "subtab-ctx-move-other")
	hitSFTPSubtabMenuCopyPath     = tree.ID(sftpWindowHits, "subtab-ctx-copy-path")
	hitSFTPSubtabMenuOpenTerminal = tree.ID(sftpWindowHits, "subtab-ctx-open-terminal")
	hitSFTPSubtabMenuCopyHost     = tree.ID(sftpWindowHits, "subtab-ctx-copy-host")
	hitSFTPSubtabMenuCopyName     = tree.ID(sftpWindowHits, "subtab-ctx-copy-name")
	hitSFTPSubtabMenuEditHost     = tree.ID(sftpWindowHits, "subtab-ctx-edit-host")
	hitSFTPSubtabMenuConnect      = tree.ID(sftpWindowHits, "subtab-ctx-connect")
	hitSFTPSubtabMenuClose        = tree.ID(sftpWindowHits, "subtab-ctx-close")
	hitSFTPSubtabMenuCloseOthers  = tree.ID(sftpWindowHits, "subtab-ctx-close-others")
	hitSFTPSubtabMenuCloseRight   = tree.ID(sftpWindowHits, "subtab-ctx-close-right")
)

// sftpSubtabInline holds in-place rename state for one SFTP pane sub-tab,
// mirroring top-bar tabInline editing behavior.
type sftpSubtabInline struct {
	tabID        uint64
	editor       text.Editor
	input        app.TextInput
	blink        components.CaretBlink
	focusPending bool
}

// sftpSubtabContextMenu tracks the right-click context menu of a pane sub-tab.
type sftpSubtabContextMenu struct {
	open  bool
	side  int
	tabID uint64
	at    gfx.Point
}

func (edit *sftpSubtabInline) composition() text.Range {
	if r, ok := edit.editor.Composition(); ok && r.Start != r.End {
		return text.Range{Start: edit.editor.ByteOffset(r.Start), End: edit.editor.ByteOffset(r.End)}
	}
	return text.Range{}
}

func (w *sftpWindow) subtabInlineActive() bool {
	return w != nil && !w.closed && w.subtabInline.tabID != 0
}

func (w *sftpWindow) subtabInlineEditing(tabID uint64) bool {
	return w.subtabInlineActive() && w.subtabInline.tabID == tabID
}

// clearTransientUI dismisses ephemeral sub-tab, menu, and drag state before
// opening a confirmation dialog, host picker, or closing the workspace.
func (w *sftpWindow) clearTransientUI() {
	if w == nil {
		return
	}
	w.cancelDrag()
	w.cancelSubtabDrag()
	w.cancelSubtabInline()
	w.closeSubtabContextMenu()
	w.closeSubtabMenus()
	w.closeHeaderMenu()
	w.closeDisplaySettings()
	w.closeContainerMenu()
	w.ui.menuOpen = false
}

// leaveSFTPSection clears transient SFTP menus, drags, and inline rename state
// when switching away from the SFTP section.
func (state *State) leaveSFTPSection() {
	w := state.sftpWorkspace
	if w == nil || w.closed {
		return
	}
	if w.subtabInlineActive() && !w.commitSubtabInline() {
		w.cancelSubtabInline()
	}
	w.clearTransientUI()
}

func (w *sftpWindow) beginSubtabInline(side int, tabID uint64) bool {
	if w == nil || w.closed || w.owner == nil || w.owner.modal != modalNone || w.anyModalOpen() {
		return false
	}
	if side < 0 || side > 1 || w.panes[side].mode != sftpPaneTabs {
		return false
	}
	tab, foundSide := w.findTabByID(tabID)
	if tab == nil || foundSide != side {
		return false
	}
	w.cancelDrag()
	w.cancelSubtabDrag()
	w.closeSubtabMenus()
	w.closeSubtabContextMenu()
	w.panes[side].subtabEnsureTabID = tabID
	w.panes[side].subtabEnsureActive = true
	w.subtabInline = sftpSubtabInline{tabID: tabID, focusPending: true}
	w.subtabInline.editor.Insert(tab.title())
	w.subtabInline.editor.SetSelection(text.Range{End: w.subtabInline.editor.RuneCount()})
	w.subtabInline.input = app.TextInput{Editor: &w.subtabInline.editor}
	w.invalidate()
	return true
}

// commitSubtabInline applies the drafted sub-tab title. Clearing the field
// restores the tab's default host/local label. Returns false while an IME is
// actively composing so the caller keeps focus in the field.
func (w *sftpWindow) commitSubtabInline() bool {
	if !w.subtabInlineActive() {
		return true
	}
	if r, ok := w.subtabInline.editor.Composition(); ok && r.Start != r.End {
		return false
	}
	tabID := w.subtabInline.tabID
	name := strings.TrimSpace(w.subtabInline.editor.String())
	w.subtabInline = sftpSubtabInline{}
	if tab, _ := w.findTabByID(tabID); tab != nil {
		if name == "" || name == tab.defaultTitle() {
			tab.customTitle = ""
		} else {
			tab.customTitle = name
		}
		if w.owner != nil {
			w.owner.save()
		}
	}
	w.invalidate()
	return true
}

func (w *sftpWindow) cancelSubtabInline() bool {
	if !w.subtabInlineActive() {
		return false
	}
	w.subtabInline = sftpSubtabInline{}
	w.invalidate()
	return true
}

func (w *sftpWindow) subtabHitFor(tabID uint64) gfx.ID {
	tab, side := w.findTabByID(tabID)
	if tab == nil || side < 0 || side > 1 {
		return gfx.ID{}
	}
	if idx := slices.Index(w.panes[side].tabs, tab); idx >= 0 {
		return sftpPaneSubtabHits[side].At(idx)
	}
	return gfx.ID{}
}

func (w *sftpWindow) subtabInlineKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if w == nil || w.closed || w.owner == nil || w.owner.modal != modalNone || event.Release || event.Repeat {
		return gfx.EventResult{}, false
	}
	if !w.subtabInlineActive() {
		if event.Key == gfx.KeyF2 && event.Modifiers == 0 {
			for side := range 2 {
				if idx, ok := event.Target.In(sftpPaneSubtabHits[side]); ok && idx >= 0 && idx < len(w.panes[side].tabs) {
					if tab := w.panes[side].tabs[idx]; tab != nil && !tab.closed && w.beginSubtabInline(side, tab.id) {
						return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPSubtabInline}, true
					}
				}
			}
		}
		return gfx.EventResult{}, false
	}
	if r, ok := w.subtabInline.editor.Composition(); ok && r.Start != r.End {
		return gfx.EventResult{}, false
	}
	focusHit := w.subtabHitFor(w.subtabInline.tabID)
	switch event.Key {
	case gfx.KeyEscape:
		w.cancelSubtabInline()
	case gfx.KeyEnter, gfx.KeyTab:
		if event.Target != hitSFTPSubtabInline {
			return gfx.EventResult{}, false
		}
		w.commitSubtabInline()
	default:
		return gfx.EventResult{}, false
	}
	result := gfx.EventResult{Handled: true, Repaint: true, Focus: focusHit}
	if event.Key == gfx.KeyTab {
		result.FocusVisible = true
	}
	return result, true
}

func (w *sftpWindow) paintSubtabInlineField(canvas *gfx.Canvas, title gfx.Rect) {
	if !w.subtabInlineActive() || w.owner == nil {
		return
	}
	if w.subtabInline.focusPending {
		canvas.RequestFocusOnce(hitSFTPSubtabInline)
		w.subtabInline.focusPending = false
	}
	focused := canvas.Focused() == hitSFTPSubtabInline
	editor := &w.subtabInline.editor
	value := editor.String()
	caret := editor.ByteOffset(editor.Caret())
	selection := editor.Selection()
	content := title
	if scroll := tabInlineScroll(canvas, title, value, caret); scroll > 0 {
		content.X -= scroll
		content.Width += scroll
	}
	canvas.Clip(title)
	defer canvas.Unclip()
	components.PaintInputContent(canvas, w.owner.theme, title, content, components.InputSnapshot{
		ID: hitSFTPSubtabInline, Label: w.owner.messages.RenameTabField, Value: value,
		Placeholder: w.owner.messages.RenameTabPlaceholder, Focused: focused,
		HideEditorText: true, ShowCaret: focused, Blink: &w.subtabInline.blink,
		Caret:            caret,
		SelectionStart:   editor.ByteOffset(selection.Start),
		SelectionEnd:     editor.ByteOffset(selection.End),
		CompositionStart: w.subtabInline.composition().Start,
		CompositionEnd:   w.subtabInline.composition().End,
		Text:             components.InputTextStyle{Size: metrics.FontSizeS, Weight: gfx.WeightMedium},
	})
}

// subtabTargetAt resolves a sub-tab strip or overflow-menu hit to its side and tab.
func (w *sftpWindow) subtabTargetAt(id gfx.ID, includeClose bool) (int, *sftpPaneTab, bool) {
	for side := range 2 {
		pane := &w.panes[side]
		if idx, ok := id.In(sftpPaneSubtabHits[side]); ok && idx >= 0 && idx < len(pane.tabs) {
			if tab := pane.tabs[idx]; tab != nil && !tab.closed {
				return side, tab, true
			}
		}
		if idx, ok := id.In(sftpPaneSubtabMenuHits[side]); ok && idx >= 0 && idx < len(pane.tabs) {
			if tab := pane.tabs[idx]; tab != nil && !tab.closed {
				return side, tab, true
			}
		}
		if includeClose {
			if idx, ok := id.In(sftpPaneSubtabCloseHits[side]); ok && idx >= 0 && idx < len(pane.tabs) {
				if tab := pane.tabs[idx]; tab != nil && !tab.closed {
					return side, tab, true
				}
			}
			if idx, ok := id.In(sftpPaneSubtabMenuCloseHits[side]); ok && idx >= 0 && idx < len(pane.tabs) {
				if tab := pane.tabs[idx]; tab != nil && !tab.closed {
					return side, tab, true
				}
			}
		}
	}
	return -1, nil, false
}

// handleSubtabDoubleClick reuses the General -> Double-click tab setting
// (state.tabDoubleClick) on SFTP pane sub-tabs.
func (w *sftpWindow) handleSubtabDoubleClick(side int, tab *sftpPaneTab) gfx.EventResult {
	if w == nil || tab == nil || w.owner == nil {
		return gfx.EventResult{Handled: true}
	}
	w.cancelDrag()
	w.cancelSubtabDrag()
	w.closeSubtabMenus()
	w.closeSubtabContextMenu()
	switch w.owner.tabDoubleClick {
	case tabDoubleClickRename, tabDoubleClickTerminal:
		if w.beginSubtabInline(side, tab.id) {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitSFTPSubtabInline}
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	case tabDoubleClickClose:
		w.requestClosePaneTab(side, tab.id)
		return gfx.EventResult{Handled: true, Repaint: true}
	case tabDoubleClickNone:
		return gfx.EventResult{Handled: true}
	default:
		// tabDoubleClickDuplicate
		w.duplicatePaneTab(side, tab.id)
		return gfx.EventResult{Handled: true, Repaint: true}
	}
}

// subtabActionHost resolves the Host used for duplicating a remote sub-tab and
// building its context-menu actions. A password-bearing link tab
// (session.host.linkOrigin != 0) keeps its own credential origin and metadata
// instead of substituting the saved catalog host.
func (tab *sftpPaneTab) subtabActionHost() (Host, bool) {
	if tab == nil || tab.isLocal() {
		return Host{ID: localHostID}, false
	}
	if tab.session.host.linkOrigin != 0 {
		return tab.session.host, false
	}
	state := tab.owner.owner
	if state != nil {
		hostID := tab.hostID
		if hostID == 0 {
			hostID = tab.session.HostID
		}
		if hostID != 0 {
			if saved, ok := state.hostByID(hostID); ok {
				return saved, true
			}
		}
	}
	return tab.subtabHost(), false
}

// duplicatePaneTab creates a new sub-tab in the same pane immediately after
// tabID, preserving its host/local target and current directory.
func (w *sftpWindow) duplicatePaneTab(side int, tabID uint64) *sftpPaneTab {
	if w == nil || w.closed || w.owner == nil || side < 0 || side > 1 {
		return nil
	}
	src, foundSide := w.findTabByID(tabID)
	if src == nil || foundSide != side {
		return nil
	}
	pane := &w.panes[side]
	srcIdx := slices.Index(pane.tabs, src)
	dir := src.currentDirectory()
	if src.container != nil {
		// A tab showing a container is copied as the host tab it belongs to: the
		// copy lists the host's own folder, never a path that only exists inside
		// the container.
		dir = src.hostDirectory()
	}
	state := w.owner

	var dup *sftpPaneTab
	if src.isLocal() {
		if dir == "" {
			dir = state.localSideStart()
		}
		dup = w.openLocalTab(side, dir, false)
	} else {
		if !src.ownsConnection && src.sourceSessionID != 0 {
			if live, ok := state.sessionByIDPointer(src.sourceSessionID); ok &&
				live.conn != nil && live.hasServer() && live.conn.Status().Phase == sshconn.PhaseConnected {
				dup = w.openRemoteTabFromSessionAt(side, live, dir, dir != "", false, false)
			}
		}
		if dup == nil {
			host, _ := src.subtabActionHost()
			if src.container != nil && dir == "" {
				// The copy is a host tab even when the tab never listed a host
				// folder. It takes the host's default folder rather than reusing a
				// live panel, which may itself be showing a container.
				if live := state.connectedSessionForHostID(host.ID, host.linkOrigin); live != nil {
					dup = w.openRemoteTabFromSessionAt(side, live, "", false, false, false)
				}
			}
			if dup == nil {
				dup = w.openRemoteTabFromHost(side, host, dir, false)
			}
		}
	}
	if dup == nil {
		return nil
	}
	// Place the duplicate right beside its source tab.
	if srcIdx >= 0 {
		if dupIdx := slices.Index(pane.tabs, dup); dupIdx > srcIdx+1 {
			copy(pane.tabs[srcIdx+2:dupIdx+1], pane.tabs[srcIdx+1:dupIdx])
			pane.tabs[srcIdx+1] = dup
		}
	}
	pane.activeTabID = dup.id
	pane.subtabEnsureActive = true
	w.activeSide = side
	state.save()
	w.invalidate()
	return dup
}

func (w *sftpWindow) toggleSubtabLocked(side int, tabID uint64) {
	tab, foundSide := w.findTabByID(tabID)
	if tab == nil || foundSide != side {
		return
	}
	tab.locked = !tab.locked
	if w.owner != nil {
		w.owner.save()
	}
	w.invalidate()
}

func (w *sftpWindow) openSubtabContextMenu(side int, tabID uint64, at gfx.Point) {
	if w == nil || w.closed || w.owner == nil || w.owner.modal != modalNone {
		return
	}
	tab, foundSide := w.findTabByID(tabID)
	if tab == nil || foundSide != side {
		return
	}
	w.cancelDrag()
	w.cancelSubtabDrag()
	w.closeSubtabMenus()
	w.closeHeaderMenu()
	w.closeContainerMenu()
	w.ui.menuOpen = false
	if w.subtabInlineActive() {
		w.commitSubtabInline()
	}
	w.subtabContextMenu = sftpSubtabContextMenu{
		open:  true,
		side:  side,
		tabID: tabID,
		at:    at,
	}
	w.invalidate()
}

func (w *sftpWindow) closeSubtabContextMenu() bool {
	if w == nil || !w.subtabContextMenu.open {
		return false
	}
	w.subtabContextMenu = sftpSubtabContextMenu{}
	return true
}

func (w *sftpWindow) subtabBatchCloseTargets(side int, tabID uint64, rightOnly bool) []*sftpPaneTab {
	if w == nil || side < 0 || side > 1 {
		return nil
	}
	pane := &w.panes[side]
	anchor := -1
	for i, tab := range pane.tabs {
		if tab != nil && !tab.closed && tab.id == tabID {
			anchor = i
			break
		}
	}
	if anchor < 0 {
		return nil
	}
	var targets []*sftpPaneTab
	for i, tab := range pane.tabs {
		if tab == nil || tab.closed || tab.id == tabID || tab.locked {
			continue
		}
		if rightOnly && i <= anchor {
			continue
		}
		targets = append(targets, tab)
	}
	return targets
}

// requestCloseSubtabBatch closes all unlocked candidate tabs in one pane.
// If any target tab still has active transfers, extraction, or external edits,
// it shows a single aggregated warning confirmation before closing them all.
func (w *sftpWindow) requestCloseSubtabBatch(side int, keepID uint64, rightOnly bool) {
	targets := w.subtabBatchCloseTargets(side, keepID, rightOnly)
	if len(targets) == 0 {
		return
	}
	activeWork := 0
	for _, tab := range targets {
		if tab.hasWork() {
			activeWork++
		}
	}
	runClose := func() {
		// Close non-active tabs first so intermediate removals do not wake a
		// pendingConnect tab that is also scheduled to close in this batch.
		var activeTarget *sftpPaneTab
		activeID := w.panes[side].activeTabID
		for _, tab := range targets {
			if tab == nil || tab.closed || tab.locked {
				continue
			}
			if tab.id == activeID {
				activeTarget = tab
				continue
			}
			w.removePaneTab(tab, false)
		}
		if activeTarget != nil && !activeTarget.closed && !activeTarget.locked {
			w.removePaneTab(activeTarget, false)
		}
		if w.owner != nil {
			w.owner.save()
		}
		w.invalidate()
	}
	if activeWork == 0 {
		runClose()
		return
	}
	m := w.owner.messages
	w.clearTransientUI()
	w.closeConfirm = true
	w.closeConfirmTitle = m.SFTPWindow.CloseTitle
	w.closeConfirmDesc = fmt.Sprintf(m.SFTPWindow.CloseBatchActiveDescriptionFmt, len(targets), activeWork)
	w.closeConfirmAction = m.SFTPWindow.CloseTransfers
	w.closingTab = nil
	w.allowClose = func() {
		w.clearCloseConfirm()
		runClose()
	}
	w.invalidate()
}

func (w *sftpWindow) openSubtabInTerminal(tab *sftpPaneTab) {
	if w == nil || tab == nil || tab.isLocal() || w.owner == nil {
		return
	}
	state := w.owner
	if !tab.ownsConnection && tab.sourceSessionID != 0 {
		if state.RevealSession(tab.sourceSessionID) {
			return
		}
	}
	if tab.hostID != 0 {
		if live := state.connectedSessionForHostID(tab.hostID, tab.session.host.linkOrigin); live != nil {
			if state.RevealSession(live.ID) {
				return
			}
		}
	}
	if host, hasSaved := tab.subtabActionHost(); hasSaved {
		state.openHostSession(host)
		return
	}
	if tab.session.host.Address != "" {
		state.openHostSession(tab.session.host)
	}
}

func (w *sftpWindow) declareSubtabContextMenu() {
	if w == nil || !w.subtabContextMenu.open || w.owner == nil {
		return
	}
	if w.owner.modal != modalNone || w.anyModalOpen() {
		w.closeSubtabContextMenu()
		return
	}
	side := w.subtabContextMenu.side
	tab, foundSide := w.findTabByID(w.subtabContextMenu.tabID)
	if tab == nil || foundSide != side {
		w.closeSubtabContextMenu()
		return
	}
	state := w.owner
	m := state.messages
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	var rows menuRows

	// Group 1: tab management
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuRename, Label: m.MenuRenameTab, Icon: icon(iconPencil)})
	lockLabel := m.SFTPWindow.LockPaneTab
	if tab.locked {
		lockLabel = m.SFTPWindow.UnlockPaneTab
	}
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuLock, Label: lockLabel, Icon: icon(iconLock)})
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuDuplicate, Label: m.SFTPWindow.DuplicatePaneTab, Icon: icon(iconCopy)})
	moveLabel := m.SFTPWindow.MovePaneTabRight
	if side == 1 {
		moveLabel = m.SFTPWindow.MovePaneTabLeft
	}
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuMoveOther, Label: moveLabel, Icon: icon(iconColumns2)})

	// Group 2: path & host linkage
	rows.separate()
	dir := tab.currentDirectory()
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuCopyPath, Label: m.SFTPWindow.CopyCurrentPath, Icon: icon(iconCopy), Disabled: dir == ""})
	if !tab.isLocal() {
		host, hasSavedHost := tab.subtabActionHost()
		rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuOpenTerminal, Label: m.SFTPWindow.OpenInTerminal, Icon: icon(iconTerminal), Disabled: !hasSavedHost && host.Address == ""})
		rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuCopyHost, Label: m.CopyHostAddress, Icon: icon(iconCopy), Disabled: connectionHostAddress(host) == ""})
		rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuCopyName, Label: m.CopyConnectionName, Icon: icon(iconCopy), Disabled: host.Label == ""})
		if hasSavedHost {
			rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuEditHost, Label: m.EditHostTitle, Icon: icon(iconPencil)})
		}
	}

	// Group 3: connection control (remote only when pending or reconnectable)
	if !tab.isLocal() && (tab.pendingConnect || tab.canReconnectOwned()) {
		rows.separate()
		if tab.pendingConnect {
			rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuConnect, Label: m.SFTPWindow.ConnectNow, Icon: icon(iconPlug)})
		} else {
			rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuConnect, Label: m.SessionReconnect, Icon: icon(iconRefresh)})
		}
	}

	// Group 4: close actions
	rows.separate()
	otherTargets := w.subtabBatchCloseTargets(side, tab.id, false)
	rightTargets := w.subtabBatchCloseTargets(side, tab.id, true)
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuClose, Label: m.SFTPWindow.ClosePaneTab, Icon: icon(iconClose)})
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuCloseOthers, Label: m.SFTPWindow.CloseOtherPaneTabs, Icon: icon(iconCloseOthers), Disabled: len(otherTargets) == 0})
	rows.add(components.ContextMenuItem{ID: hitSFTPSubtabMenuCloseRight, Label: m.SFTPWindow.ClosePaneTabsToRight, Icon: icon(iconCloseRight), Disabled: len(rightTargets) == 0})

	tabID := tab.id
	state.declareRowsMenu(&w.subtabContextMenu.open, w.subtabContextMenu.at, hitSFTPSubtabMenuDismiss, &rows, func(id gfx.ID) {
		w.chooseSubtabContextMenuFor(side, tabID, id)
	})
}

func (w *sftpWindow) chooseSubtabContextMenuFor(side int, tabID uint64, id gfx.ID) {
	if w == nil || w.owner == nil {
		return
	}
	tab, foundSide := w.findTabByID(tabID)
	if tab == nil || foundSide != side {
		return
	}
	state := w.owner
	switch id {
	case hitSFTPSubtabMenuRename:
		w.beginSubtabInline(side, tabID)
	case hitSFTPSubtabMenuLock:
		w.toggleSubtabLocked(side, tabID)
	case hitSFTPSubtabMenuDuplicate:
		w.duplicatePaneTab(side, tabID)
	case hitSFTPSubtabMenuMoveOther:
		if w.movePaneTabToSide(side, 1-side, tabID) {
			if hit := w.subtabHitFor(tabID); !hit.IsZero() {
				w.pendingFocus = hit
			}
		}
	case hitSFTPSubtabMenuCopyPath:
		if dir := tab.currentDirectory(); dir != "" {
			state.copyConnectionText(dir)
		}
	case hitSFTPSubtabMenuOpenTerminal:
		w.openSubtabInTerminal(tab)
	case hitSFTPSubtabMenuCopyHost:
		if !tab.isLocal() {
			host, _ := tab.subtabActionHost()
			state.copyConnectionText(connectionHostAddress(host))
		}
	case hitSFTPSubtabMenuCopyName:
		if !tab.isLocal() {
			host, _ := tab.subtabActionHost()
			state.copyConnectionText(host.Label)
		}
	case hitSFTPSubtabMenuEditHost:
		if !tab.isLocal() {
			if host, hasSaved := tab.subtabActionHost(); hasSaved && host.ID != 0 {
				state.openEditHostID(host.ID)
			}
		}
	case hitSFTPSubtabMenuConnect:
		if !tab.isLocal() {
			wasPending := tab.pendingConnect
			w.selectPaneTab(side, tabID)
			if wasPending {
				if tab.pendingConnect {
					w.connectPendingTab(tab, true)
				}
			} else if tab.canReconnectOwned() {
				tab.dialOwned(false)
			}
		}
	case hitSFTPSubtabMenuClose:
		w.requestClosePaneTab(side, tabID)
	case hitSFTPSubtabMenuCloseOthers:
		w.requestCloseSubtabBatch(side, tabID, false)
	case hitSFTPSubtabMenuCloseRight:
		w.requestCloseSubtabBatch(side, tabID, true)
	}
}
