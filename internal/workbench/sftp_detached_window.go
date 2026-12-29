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
	"motty/internal/workbench/icons"
)

var (
	hitSFTPDetachedChip       = tree.ID(sftpWindowHits, "detached-chip")
	hitSFTPDetachedDock       = tree.ID(sftpWindowHits, "detached-dock")
	hitSFTPDetachedPin        = tree.ID(sftpWindowHits, "detached-pin")
	hitPinnedSFTPMenuDismiss  = tree.ID(sftpWindowHits, "pinned-menu-dismiss")
	hitPinnedSFTPMenuPopOut   = tree.ID(sftpWindowHits, "pinned-menu-pop-out")
	hitPinnedSFTPMenuDockBack = tree.ID(sftpWindowHits, "pinned-menu-dock-back")
)

var sftpDetachedPageSeq atomic.Uint64

// pinnedSFTPMenu is the right-click context menu on the pinned top SFTP tab.
type pinnedSFTPMenu struct {
	open bool
	at   gfx.Point
}

// sftpWorkspaceDetached reports whether the singleton dual-pane SFTP workspace
// is currently hosted inside its own system ContentWindow.
func (state *State) sftpWorkspaceDetached() bool {
	w := state.sftpWorkspace
	return w != nil && !w.closed && w.detached && !w.detachedWindow.Load().Closed()
}

// detachSFTPWorkspaceAt moves the pinned SFTP workspace into an independent
// system window without disturbing any open tabs, SSH connections, or transfers.
func (state *State) detachSFTPWorkspaceAt(drop *gfx.Point) bool {
	if state == nil || state.closed || state.terminalOnly || state.options.OpenContentWindow == nil {
		return false
	}
	w := state.ensureSFTPWorkspaceOnEntry(true)
	for side := range 2 {
		if tab := w.visibleTabOn(side); tab != nil && tab.pendingConnect {
			w.connectPendingTab(tab, false)
		}
	}
	if state.sftpWorkspaceDetached() {
		win := w.detachedWindow.Load()
		win.Show()
		win.Invalidate()
		return true
	}
	w.clearTransientUI()
	w.clearCloseConfirm()
	width, height, origin := state.detachedWindowBounds(moduleSFTPWorkspace, drop)
	cfg := w.detachedConfig(width, height, origin)
	var win *app.ContentWindow
	onClosed := cfg.OnClosed
	cfg.OnClosed = func() {
		// A docked host can finish closing after a new host has opened.
		if current := w.detachedWindow.Load(); current == nil || current == win {
			onClosed()
		}
	}
	win, err := state.options.OpenContentWindow(cfg, nil)
	if err != nil {
		state.fileOpenNotice(nil, state.messages.SFTPWindow.Title, err.Error(), components.ToastError)
		return false
	}
	w.detached = true
	w.detachedInactive = false
	w.detachedWindow.Store(win)
	state.pinnedSFTPMenu.open = false
	state.chrome.geometry.valid = false
	state.leaveHiddenPinnedSFTPTab()
	w.activate()
	win.Show()
	win.Invalidate()
	state.invalidateWindow()
	return true
}

// dockSFTPWorkspaceToMain returns a detached SFTP workspace window back to the
// main workbench's pinned SFTP tab without closing any tabs or connections.
func (state *State) dockSFTPWorkspaceToMain(activate bool) {
	if state == nil || state.closed {
		return
	}
	w := state.sftpWorkspace
	if w == nil || w.closed || !w.detached {
		if activate {
			state.openPinnedSFTPTabInMain()
		}
		return
	}
	w.chipDrag.cancel()
	w.transferDock.clearTransient()
	w.clearTransientUI()
	w.clearCloseConfirm()
	w.detached = false
	w.detachedInactive = false
	win := w.detachedWindow.Swap(nil)
	state.chrome.geometry.valid = false
	if win != nil {
		win.Close()
	}
	if activate {
		state.openPinnedSFTPTabInMain()
	}
	if state.options.Raise != nil {
		state.options.Raise()
	}
	state.invalidateWindow()
}

func (state *State) closeDetachedSFTPWorkspace() {
	w := state.sftpWorkspace
	if w == nil {
		return
	}
	w.chipDrag.cancel()
	w.transferDock.clearTransient()
	w.clearTransientUI()
	w.clearCloseConfirm()
	w.detached = false
	w.detachedInactive = false
	win := w.detachedWindow.Swap(nil)
	state.chrome.geometry.valid = false
	if win != nil {
		win.Close()
	}
}

func (state *State) invalidateDetachedSFTPWorkspace() {
	if state.sftpWorkspaceDetached() {
		state.sftpWorkspace.detachedWindow.Load().Invalidate()
	}
}

func (state *State) invalidateTransferDocks() {
	for _, member := range state.dropStates() {
		member.invalidateDetachedSFTPWorkspace()
	}
}

func (w *sftpWindow) ensureDetachedPage() *ui.Page {
	if w.detachedPage == nil {
		w.detachedRoot = fmt.Sprintf("sftp-detached-%d", sftpDetachedPageSeq.Add(1))
		w.detachedPage = ui.NewPage(ui.PageConfig{
			Tree:     &tree,
			Root:     w.detachedRoot,
			Theme:    &w.owner.theme,
			EditMenu: &w.owner.editMenu,
			View:     w.declareDetachedWindowView,
		})
	}
	return w.detachedPage
}

func (w *sftpWindow) declareDetachedWindowView() {
	if w == nil || w.closed || w.owner == nil {
		return
	}
	state := w.owner
	window := w.detachedWindow.Load()
	bounds := ui.PageBounds()
	bodyBounds := gfx.Rect{
		X:      0,
		Y:      standaloneTitlebarHeight,
		Width:  bounds.Width,
		Height: max(bounds.Height-standaloneTitlebarHeight, 0),
	}
	if w.transferDock.syncSplit(bodyBounds.Height) {
		ui.After(func() { state.save() })
	}
	upperH, dockH, showSplit := w.transferDock.clampedHeight(bodyBounds.Height)
	upperBounds := gfx.Rect{
		X:      bodyBounds.X,
		Y:      bodyBounds.Y,
		Width:  bodyBounds.Width,
		Height: upperH,
	}
	dockY := bodyBounds.Y + upperH
	if showSplit {
		dockY += sftpTransferDockSplitThickness
	}
	dockBounds := gfx.Rect{
		X:      bodyBounds.X,
		Y:      dockY,
		Width:  bodyBounds.Width,
		Height: dockH,
	}
	ui.Column().Fill().Children(func() {
		declareDetachedTitlebar(state.pal, detachedTitlebarSpec{
			icon:      lucideIcons[iconFolderOpen],
			title:     state.messages.SFTPWindow.Title,
			subtitle:  w.detachedSubtitle(),
			chipID:    hitSFTPDetachedChip,
			chipHint:  state.messages.ModuleWindows.DragChipHint,
			pinID:     hitSFTPDetachedPin,
			pinHint:   state.messages.ModuleWindows.Pin,
			unpinHint: state.messages.ModuleWindows.Unpin,
			pinned:    pinnedContentWindow(window),
			onPin:     func() { toggleContentWindowPinned(window) },
			dockID:    hitSFTPDetachedDock,
			dockHint:  state.messages.ModuleWindows.DockBack,
			onDock:    func() { state.dockSFTPWorkspaceToMain(true) },
		})
		ui.Slot().Grow(1).FillWidth()
	})
	state.declareSFTPWorkspaceIn(w, upperBounds)
	w.declareDetachedTransferDock(dockBounds)
	// Declare the vertical splitter after both panels so its 8px grab strip
	// and 3px hover/press bar are not occluded by upper rows or the dock header.
	ui.Column().Absolute().Left(bodyBounds.X).Top(bodyBounds.Y).Width(bodyBounds.Width).Height(bodyBounds.Height).Children(func() {
		ui.Slot().Height(upperH).FillWidth().Shrink(0)
		if showSplit {
			usable := max(bodyBounds.Height-sftpTransferDockSplitThickness, 0)
			minUpper, minDock := sftpTransferDockMinUpperHeight, sftpTransferDockMinHeight
			if usable < minUpper+minDock && usable > 0 {
				minUpper = usable * 0.55
				minDock = usable - minUpper
			}
			ui.Splitter(&w.transferDock.split).SplitterThickness(sftpTransferDockSplitThickness).
				Mins(minUpper, minDock).Background(state.sftpPaneDivider()).
				Label(state.messages.Transfers.DockResize).
				Hit(hitSFTPTransferDockSplit, state.messages.Transfers.DockResize)
		} else if dockH > 0 {
			ui.Divider().Height(1).FillWidth().Background(state.sftpPaneDivider())
		}
		ui.Slot().Height(dockH).FillWidth().Shrink(0)
	})
	if w.transferDock.split.Dragging() || w.transferDock.splitDrag {
		ui.After(func() {
			if w.transferDock.split.Dragging() {
				w.transferDock.splitDrag = true
				return
			}
			if w.transferDock.splitDrag {
				w.transferDock.splitDrag = false
				state.save()
			}
		})
	}
	w.declareDetachedTransferDockPreview(bounds)
}

func (w *sftpWindow) detachedSubtitle() string {
	var left, right string
	if tab := w.visibleTabOn(0); tab != nil {
		left = strings.TrimSpace(tab.title())
	}
	if tab := w.visibleTabOn(1); tab != nil {
		right = strings.TrimSpace(tab.title())
	}
	if left == w.detachedSubLeft && right == w.detachedSubRight {
		return w.detachedSubText
	}
	w.detachedSubLeft, w.detachedSubRight = left, right
	switch {
	case left != "" && right != "":
		w.detachedSubText = left + " ⇄ " + right
	case left != "":
		w.detachedSubText = left
	default:
		w.detachedSubText = right
	}
	return w.detachedSubText
}

func (w *sftpWindow) detachedConfig(width, height int, origin *gfx.Point) app.Config {
	state := w.owner
	minW, minH := moduleSFTPWorkspace.minSize()
	base := app.Config{
		Title:             state.messages.SFTPWindow.Title,
		Icon:              state.WindowIcon(),
		Width:             width,
		Height:            height,
		MinWidth:          minW,
		MinHeight:         minH,
		Origin:            origin,
		WindowMode:        app.WindowCustomTitlebar,
		TitlebarHeight:    standaloneTitlebarHeight,
		WindowControls:    state.WindowControlsStyle,
		ClearColor:        windowClearColor(state.sftpPaneListBg()),
		WindowBorderColor: state.WindowBorderColor,
		Tree:              &tree,
		Paint:             w.paintDetachedWindow,
		OnPointer:         w.pointer,
		OnKey:             w.key,
		OnShortcut:        w.shortcut,
		OnScroll:          w.scroll,
		OnFileDrop:        w.fileDrop,
		TextInput:         w.textInput,
		OnWake:            w.wakeEmbedded,
		OnCloseRequest:    w.requestDetachedClose,
		OnClosed:          w.onDetachedClosed,
		OnFrameChange: func(frame gfx.Rect) {
			state.rememberModuleWindowFrame(moduleSFTPWorkspace, frame)
		},
	}
	cfg := desktop.Configure(w.ensureDetachedPage(), base)
	cfg.Paint = w.paintDetachedWindow
	previousActivate := cfg.OnActivate
	cfg.OnActivate = func() {
		w.detachedInactive = false
		if previousActivate != nil {
			previousActivate()
		}
	}
	previousDeactivate := cfg.OnDeactivate
	cfg.OnDeactivate = func() gfx.EventResult {
		w.detachedInactive = true
		w.transferDock.clearPressed()
		w.transferDock.details.dismiss()
		if previousDeactivate != nil {
			return previousDeactivate()
		}
		return gfx.EventResult{}
	}
	pagePointer := cfg.OnPointer
	cfg.OnPointer = func(event gfx.PointerEvent) gfx.EventResult {
		if res, handled := w.chipDrag.handlePointer(w.owner, event, hitSFTPDetachedChip, moduleSFTPWorkspace,
			w.owner.messages.SFTPWindow.Title, w.detachedSubtitle(),
			func(target *State, _ *components.DockEdge) {
				w.owner.dockSFTPWorkspaceToMain(true)
			}); handled {
			return res
		}
		if pagePointer != nil {
			return pagePointer(event)
		}
		return w.pointer(event)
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
		return w.key(event)
	}
	return cfg
}

func (w *sftpWindow) paintDetachedWindow(canvas *gfx.Canvas, size gfx.Size) {
	if w == nil || w.closed || w.owner == nil {
		return
	}
	state := w.owner
	defer canvas.SetReduceMotion(state.beginInterfacePaint(canvas))
	w.language, w.pal = state.language, state.pal
	canvas.SetTree(&tree)
	if id, ok := canvas.ClickTarget(); ok {
		canvas.AfterPaint(func() { w.detachedClick(id) })
	}
	full := gfx.Rect{Width: size.Width, Height: size.Height}
	canvas.Fill(full, state.sftpPaneListBg())
	w.ensureDetachedPage().Draw(canvas, full, w.declareDetachedWindowView)
	w.recordTransferDockDetailAnchors(canvas)
	paneBounds := w.ui.bounds
	if paneBounds.Width > 0 && paneBounds.Height > 0 {
		canvas.Clip(paneBounds)
		w.paintTabDetails(canvas, paneBounds)
		canvas.Unclip()
	}
	if state.sftpTooltipHitInside(canvas, full) {
		w.ui.tooltip.Paint(canvas, state.Theme(), full, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
	}
}

func (w *sftpWindow) detachedClick(id gfx.ID) {
	// Dock-back and pin are handled once by declareDetachedTitlebar's
	// btn.Clicked(); the workspace body must not see their hit IDs.
	if id == hitSFTPDetachedDock || id == hitSFTPDetachedPin {
		return
	}
	if w.clickTransferDock(id) {
		return
	}
	w.click(id)
}

// Only the explicit "Don't keep" choice can discard idle tabs silently.
// Closing a pane also cancels local copies, which are not worker transfers.
func (w *sftpWindow) canDiscardDetachedTabs() bool {
	if !w.owner.DiscardsWindowsOnExit() {
		return false
	}
	for _, tab := range w.allTabs() {
		if tab.locked || tab.hasWork() || len(tab.localCopies) != 0 {
			return false
		}
		for _, view := range tab.locationViews() {
			if view.busy || view.localBusy || view.deletingRemote() {
				return false
			}
		}
	}
	return true
}

func (w *sftpWindow) requestDetachedClose(allow func()) {
	if w == nil || w.closed || !w.detached {
		allow()
		return
	}
	if w.closeConfirm {
		w.invalidate()
		return
	}
	count := w.totalTabCount()
	if count == 0 {
		allow()
		return
	}
	closeAllAndAllow := func() {
		w.closeAllPaneTabs()
		if w.owner != nil {
			w.owner.sftpPinnedTabRevealed = false
			w.owner.chrome.geometry.valid = false
			w.owner.save()
		}
		allow()
	}
	if w.canDiscardDetachedTabs() {
		closeAllAndAllow()
		return
	}
	w.clearTransientUI()
	w.closeConfirm = true
	if w.hasWork() {
		w.closingTab = nil
		for side := range 2 {
			for _, tab := range w.panes[side].tabs {
				if tab != nil && !tab.closed && tab.hasWork() {
					w.panes[side].activeTabID = tab.id
					w.panes[side].mode = sftpPaneTabs
					w.activeSide = side
					w.closingTab = tab
					break
				}
			}
			if w.closingTab != nil {
				break
			}
		}
		w.closeConfirmTitle = ""
		w.closeConfirmDesc = ""
		w.closeConfirmAction = ""
	} else {
		m := w.owner.messages.SFTPWindow
		w.closingTab = nil
		w.closeConfirmTitle = m.CloseWindowTitle
		w.closeConfirmDesc = fmt.Sprintf(m.CloseWindowDescriptionFmt, count)
		w.closeConfirmAction = m.CloseAllConfirm
	}
	w.allowClose = closeAllAndAllow
	w.invalidate()
}

func (w *sftpWindow) onDetachedClosed() {
	if w == nil {
		return
	}
	w.chipDrag.cancel()
	if !w.detached {
		return
	}
	w.detached = false
	w.detachedInactive = false
	w.detachedWindow.Store(nil)
	w.transferDock.clearTransient()
	w.clearTransientUI()
	w.clearCloseConfirm()
	if w.owner != nil {
		w.owner.chrome.geometry.valid = false
		w.owner.invalidateWindow()
	}
}

func (w *sftpWindow) endSubtabDrag() {
	w.subtabDrag = sftpSubtabDrag{}
}

func (w *sftpWindow) closeAllPopovers() {
	if w == nil {
		return
	}
	w.ui.menuOpen = false
	w.closeDisplaySettings()
	w.closeSubtabMenus()
	w.closeSubtabContextMenu()
}

// declarePinnedSFTPMenu declares the right-click menu on the pinned SFTP tab.
func (state *State) declarePinnedSFTPMenu() {
	menu := &state.pinnedSFTPMenu
	if !menu.open {
		return
	}
	if state.modal != modalNone || state.terminalOnly || state.options.OpenContentWindow == nil || !state.pinnedSFTPTabVisible() {
		menu.open = false
		return
	}
	var rows menuRows
	if state.sftpWorkspaceDetached() {
		rows.add(components.ContextMenuItem{ID: hitPinnedSFTPMenuDockBack, Label: state.messages.ModuleWindows.DockBack, Icon: icons.PanelsTopLeft})
	} else {
		rows.add(components.ContextMenuItem{ID: hitPinnedSFTPMenuPopOut, Label: state.messages.ModuleWindows.PopOut, Icon: icons.ExternalLink})
	}
	state.declareRowsMenu(&menu.open, menu.at, hitPinnedSFTPMenuDismiss, &rows, func(id gfx.ID) {
		switch id {
		case hitPinnedSFTPMenuPopOut:
			state.detachSFTPWorkspaceAt(nil)
		case hitPinnedSFTPMenuDockBack:
			state.dockSFTPWorkspaceToMain(true)
		}
	})
}
