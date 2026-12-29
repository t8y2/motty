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
	hitSFTPDetachedTransfers  = tree.ID(sftpWindowHits, "transfer-center")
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
	// A new host always starts in the workspace scope, even if the
	// previous detached window was showing all transfers.
	w.transfers = transferCenterView{detached: w}
	if state.activeSection == sectionSFTP && state.transfers.open {
		w.transfers.open = true
		w.transfers.compact = state.transfers.compact
		w.transfers.filter = state.transfers.filter
		w.transfers.scroll = 0
		state.transfers.close()
	}
	state.describeTransferView(&w.transfers)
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
	w.clearTransientUI()
	w.clearCloseConfirm()
	transferOpen, transferCompact, transferFilter := w.transfers.open, w.transfers.compact, w.transfers.filter
	w.transfers = transferCenterView{}
	w.presentedConflict = transferTarget{}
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
	if transferOpen && !state.transfers.open {
		state.transfers.close()
		state.transfers.open = true
		state.transfers.compact = transferCompact
		state.transfers.filter = transferFilter
		state.transfers.scroll = 0
		state.describeTransferView(&state.transfers.transferCenterView)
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
	w.clearTransientUI()
	w.clearCloseConfirm()
	w.transfers = transferCenterView{}
	w.presentedConflict = transferTarget{}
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
	ui.Column().Fill().Children(func() {
		declareDetachedTitlebar(state.pal, detachedTitlebarSpec{
			icon:     lucideIcons[iconFolderOpen],
			title:    state.messages.SFTPWindow.Title,
			subtitle: w.detachedSubtitle(),
			chipID:   hitSFTPDetachedChip,
			chipHint: state.messages.ModuleWindows.DragChipHint,
			extraActions: func() {
				w.declareDetachedTransferButton()
			},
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
	state.declareSFTPWorkspaceIn(w, bodyBounds)
	state.declareDetachedTransferCenter(w, bodyBounds)
}

func (w *sftpWindow) declareDetachedTransferButton() {
	state := w.owner
	if state == nil {
		return
	}
	view, pal := &w.transfers, state.pal
	view.detached = w
	active := view.open || view.hoverOpen
	var bg gfx.Color
	if active {
		bg = pal.tabHover
	}
	label := view.buttonLabel
	if label == "" {
		label = state.messages.Transfers.Title
	}
	view.triggerBox = ui.Row().Height(24).Shrink(0).PadX(6).Gap(5).Items(ui.Center).
		Radius(radius.control).Background(bg).
		Hover(ui.Look{}.Background(pal.tabHover)).
		Focus(ui.Look{}.Ring(1.5, pal.focus)).
		HitWith(hitSFTPDetachedTransfers, label, gfx.HitOptions{
			Role: gfx.RoleButton, Expanded: view.open,
		}).Children(func() {
		iconColor := pal.muted
		if active || view.scopeActive > 0 {
			iconColor = pal.text
		}
		ui.Icon(lucideIcons[iconTransfer]).Size(14, 14).Color(iconColor).Shrink(0)
		if view.scopeActive > 0 && view.badge != "" {
			ui.Badge(view.badge).Height(15).PadX(5).PadY(0).Items(ui.Center).Shrink(0).Radius(7.5).
				Background(pal.accent).Children(func() {
				ui.Text(view.badge).FontSize(10).Weight(gfx.WeightSemibold).Color(pal.onAccent)
			})
		} else if view.scopePending > 0 || view.scopeFailed > 0 {
			dot := pal.warning
			if view.scopePending == 0 {
				dot = pal.danger
			}
			ui.Slot().Size(6, 6).Radius(3).Background(dot).Shrink(0)
		}
	}).DrawOver(func(d *ui.DrawContext) {
		if view.anchor != d.Rect && (view.open || view.hoverOpen) {
			d.Canvas.RequestFrame()
		}
		view.anchor = d.Rect
		view.anchorZone = toolbarDockTop
		if active {
			d.Canvas.Rounded(gfx.Rect{
				X:      d.Rect.X + 4,
				Y:      d.Rect.Y + d.Rect.Height - 2,
				Width:  max(0, d.Rect.Width-8),
				Height: 2,
			}, 1, pal.accent)
		}
	})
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
		var result gfx.EventResult
		if previousDeactivate != nil {
			result = previousDeactivate()
		}
		result.Repaint = result.Repaint || w.transfers.hoverOpen
		w.transfers.closeHover()
		return result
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
	bodyBounds := gfx.Rect{
		X:      0,
		Y:      standaloneTitlebarHeight,
		Width:  size.Width,
		Height: max(size.Height-standaloneTitlebarHeight, 0),
	}
	w.ensureDetachedPage().Draw(canvas, full, w.declareDetachedWindowView)
	state.recordTransferDetailAnchorsFor(canvas, &w.transfers)
	w.transfers.recordHoverPointer(canvas)
	if bodyBounds.Width > 0 && bodyBounds.Height > 0 {
		canvas.Clip(bodyBounds)
		w.paintTabDetails(canvas, bodyBounds)
		canvas.Unclip()
	}
}

func (w *sftpWindow) detachedClick(id gfx.ID) {
	// Dock-back and pin are handled once by declareDetachedTitlebar's
	// btn.Clicked(); the workspace body must not see their hit IDs.
	if id == hitSFTPDetachedDock || id == hitSFTPDetachedPin {
		return
	}
	if w.owner != nil && w.presentedTransferConflict() == nil {
		w.transfers.detached = w
		if w.owner.clickTransferCenterFor(&w.transfers, id) {
			w.invalidate()
			w.owner.invalidateWindow()
			return
		}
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
		w.transfers.close()
		allow()
		return
	}
	closeAllAndAllow := func() {
		w.transfers.close()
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
	w.transfers.closeHover()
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
	w.transfers = transferCenterView{}
	w.presentedConflict = transferTarget{}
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
