package workbench

import (
	"fmt"
	"os"

	"motty/internal/sftpclient"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var sftpWindowHits = tree.Feature("sftp-window")
var (
	hitSFTPDetach                = tree.ID(sftpHits, "detach")
	sftpWindowSides              = tree.Sub(sftpWindowHits, tree.Name("sides"))
	sftpWindowLocal              = tree.Sub(sftpWindowSides, tree.Name("local"))
	sftpWindowRemote             = tree.Sub(sftpWindowSides, tree.Name("remote"))
	sftpWindowRows               = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("rows")), tree.Sub(sftpWindowRemote, tree.Name("rows"))}
	sftpWindowListRows           = [2]gfx.Scope{}
	sftpWindowFilter             = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter"), tree.ID(sftpWindowRemote, "filter")}
	sftpWindowFilterClear        = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-clear"), tree.ID(sftpWindowRemote, "filter-clear")}
	sftpWindowFilterMatchCase    = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-match-case"), tree.ID(sftpWindowRemote, "filter-match-case")}
	sftpWindowFilterWildcard     = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-wildcard"), tree.ID(sftpWindowRemote, "filter-wildcard")}
	sftpWindowFilterRegexp       = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-regexp"), tree.ID(sftpWindowRemote, "filter-regexp")}
	sftpWindowFilterError        = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-error"), tree.ID(sftpWindowRemote, "filter-error")}
	sftpWindowTreeToggle         = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree-toggle"), tree.ID(sftpWindowRemote, "tree-toggle")}
	sftpWindowTreeRows           = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("tree-rows")), tree.Sub(sftpWindowRemote, tree.Name("tree-rows"))}
	sftpWindowTreeDisclosures    = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("tree-disclosures")), tree.Sub(sftpWindowRemote, tree.Name("tree-disclosures"))}
	sftpWindowTreeViewport       = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree"), tree.ID(sftpWindowRemote, "tree")}
	sftpWindowTreeBar            = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree-scroll"), tree.ID(sftpWindowRemote, "tree-scroll")}
	sftpWindowTreeSplit          = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree-split"), tree.ID(sftpWindowRemote, "tree-split")}
	sftpWindowCoverage           = [2]gfx.ID{tree.ID(sftpWindowLocal, "coverage"), tree.ID(sftpWindowRemote, "coverage")}
	sftpWindowHeaderEditor       = [2]gfx.ID{tree.ID(sftpWindowLocal, "header-editor"), tree.ID(sftpWindowRemote, "header-editor")}
	sftpWindowHidden             = [2]gfx.ID{tree.ID(sftpWindowLocal, "hidden"), tree.ID(sftpWindowRemote, "hidden")}
	sftpWindowDisplaySettings    = [2]gfx.ID{tree.ID(sftpWindowLocal, "display-settings"), tree.ID(sftpWindowRemote, "display-settings")}
	sftpWindowMore               = [2]gfx.ID{tree.ID(sftpWindowLocal, "more"), tree.ID(sftpWindowRemote, "more")}
	sftpWindowFilterToggle       = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-toggle"), tree.ID(sftpWindowRemote, "filter-toggle")}
	hitSFTPWindowHeaderDismiss   = tree.ID(sftpWindowHits, "header-dismiss")
	sftpWindowPath               = [2]gfx.ID{tree.ID(sftpWindowLocal, "path"), tree.ID(sftpWindowRemote, "path")}
	sftpWindowPathEdit           = [2]gfx.ID{tree.ID(sftpWindowLocal, "path-edit"), tree.ID(sftpWindowRemote, "path-edit")}
	sftpWindowBreadcrumbs        = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("breadcrumbs")), tree.Sub(sftpWindowRemote, tree.Name("breadcrumbs"))}
	sftpWindowList               = [2]gfx.ID{tree.ID(sftpWindowLocal, "list"), tree.ID(sftpWindowRemote, "list")}
	sftpWindowSortHits           = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("sort")), tree.Sub(sftpWindowRemote, tree.Name("sort"))}
	sftpWindowActions            = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("actions")), tree.Sub(sftpWindowRemote, tree.Name("actions"))}
	sftpWindowMenuActions        = tree.Sub(sftpWindowHits, tree.Name("menu-actions"))
	sftpWindowUp                 = [2]gfx.ID{tree.ID(sftpWindowLocal, "up"), tree.ID(sftpWindowRemote, "up")}
	sftpWindowParentRow          = [2]gfx.ID{tree.ID(sftpWindowLocal, "parent-row"), tree.ID(sftpWindowRemote, "parent-row")}
	sftpWindowRefresh            = [2]gfx.ID{tree.ID(sftpWindowLocal, "refresh"), tree.ID(sftpWindowRemote, "refresh")}
	sftpWindowNewFile            = [2]gfx.ID{tree.ID(sftpWindowLocal, "new-file"), tree.ID(sftpWindowRemote, "new-file")}
	sftpWindowNewFolder          = [2]gfx.ID{tree.ID(sftpWindowLocal, "new-folder"), tree.ID(sftpWindowRemote, "new-folder")}
	hitSFTPWindowSplit           = tree.ID(sftpWindowHits, "split")
	hitSFTPWindowCloseCancel     = tree.ID(sftpWindowHits, "close-cancel")
	hitSFTPWindowCloseConfirm    = tree.ID(sftpWindowHits, "close-confirm")
	hitSFTPWindowExternalReplace = tree.ID(sftpWindowHits, "external-replace")
	hitSFTPWindowExternalKeep    = tree.ID(sftpWindowHits, "external-keep")
	hitSFTPWindowExternalReload  = tree.ID(sftpWindowHits, "external-reload")
	hitSFTPWindowMenuDismiss     = tree.ID(sftpWindowHits, "menu-dismiss")
	hitSFTPWindowMenuCopy        = tree.ID(sftpWindowHits, "menu-copy")
	hitSFTPWindowMenuCopyName    = tree.ID(sftpWindowHits, "menu-copy-name")
	hitSFTPWindowMenuRefresh     = tree.ID(sftpWindowHits, "menu-refresh")
	sftpWindowContainerMenu      = tree.Sub(sftpWindowHits, tree.Name("container-menu"))
	hitSFTPContainerCard         = tree.ID(sftpWindowContainerMenu, "card")
	hitSFTPContainerSearch       = tree.ID(sftpWindowContainerMenu, "search")
	hitSFTPContainerHost         = tree.ID(sftpWindowContainerMenu, "host")
	hitSFTPContainerRefresh      = tree.ID(sftpWindowContainerMenu, "refresh")
	hitSFTPContainerDetailCard   = tree.ID(sftpWindowHits, "container-detail-card")
	sftpWindowContainerRows      = tree.Sub(sftpWindowContainerMenu, tree.Name("row"))
	sftpWindowContainerDetails   = tree.Sub(sftpWindowContainerMenu, tree.Name("detail"))
)

type sftpWindowUI struct {
	panes                 [2]sftpWindowScratch
	body                  gfx.Rect
	connect               [2]sftpWindowConnectScratch
	size                  gfx.Size
	bounds                gfx.Rect
	list                  [2]gfx.Rect
	listRows              [2]gfx.Rect
	parentRow             [2]gfx.Rect
	offset                [2]float32
	offsetSynced          [2]float32
	typeahead             [2]components.MenuTypeahead
	treeBarDrag           int
	treeBarGrab           float32
	columnDragging        [2]bool
	columnDrag            [2]int
	columnFitPending      [2]bool
	columnFitDivider      [2]int
	columnArea            [2]gfx.Rect
	columnWidths          [2]sftpColumnMetrics
	columnReorder         [2]sftpColumnHeaderDrag
	split                 ui.SplitterState
	tooltip               components.HoverTooltip
	menuOpen              bool
	menuAt                gfx.Point
	headerAnchor          [2]ui.Box
	displaySettingsAnchor [2]ui.Box
	displaySettingsOpen   [2]bool
	placesAnchor          [2]ui.Box
	containerAnchor       [2]ui.Box
}

type sftpWindowScratch struct {
	bounds         gfx.Rect
	side           int
	local          bool
	scrollX        float32
	columns        sftpColumnPreferences
	compactColumns bool
	header         ui.Box
	address        ui.Box
	addressWidth   float32
	listTopPad     float32
	parentRow      ui.Box
	list           ui.Box
	tree           ui.Box
	treeSet        bool
	filter         ui.Box
	sudoMode       ui.Box
	buttons        []sftpIconButton
}

func (s *sftpWindowScratch) recordButton(box ui.Box, id gfx.ID) {
	s.buttons = append(s.buttons, sftpIconButton{box: box, id: id})
}

func (s *sftpWindowScratch) columnsResizable() bool {
	return !s.compactColumns && s.columns.resizeAvailable()
}

type sftpWindowConnectScratch struct{ badge ui.Box }

func sideIndex(local bool) int {
	if local {
		return 0
	}
	return 1
}

const (
	sftpWindowPad          = float32(0)
	sftpWindowGap          = float32(0)
	sftpWindowStatusHeight = float32(24)
	sftpWindowSplitExtent  = float32(1)
)

func (w *sftpWindow) paneSplitWidth(bodyWidth float32) float32 {
	least := float32(220)
	most := max(bodyWidth-sftpWindowSplitExtent-least, least)
	width := w.ui.split.Pos
	if w.ui.split.Ratio > 0 {
		width = w.ui.split.Ratio * (bodyWidth - sftpWindowSplitExtent)
	}
	if width <= 0 {
		width = max(min((bodyWidth-sftpWindowSplitExtent)/2, most), least)
	}
	return min(max(width, least), most)
}

func (w *sftpWindow) workspaceGround() gfx.Color {
	color := w.owner.sftpPaneListBg()
	if !w.owner.sftpWorkspaceDetached() {
		return w.owner.wallpaperSurface(color)
	}
	return color
}

func (w *sftpWindow) declarePanes(body gfx.Rect, parts bool) {
	w.owner.measureSFTPColumnText(ui.Canvas())
	width := w.paneSplitWidth(body.Width)
	w.ui.split.Pos = width
	secondWidth := max(body.Width-width-sftpWindowSplitExtent, 0)
	ui.Row().Height(body.Height).FillWidth().Shrink(0).Children(func() {
		w.declarePaneSide(0, gfx.Rect{Width: width, Height: body.Height}, parts)
		ui.Splitter(&w.ui.split).SplitterThickness(sftpWindowSplitExtent).Mins(220, 220).
			Background(w.owner.sftpPaneDivider()).Label(w.owner.messages.SFTPWindow.Title).
			Hit(hitSFTPWindowSplit, w.owner.messages.SFTPWindow.Title)
		w.declarePaneSide(1, gfx.Rect{Width: secondWidth, Height: body.Height}, parts)
	})
}

func (w *sftpWindow) declareConfirmations() {
	m := w.owner.messages
	// The event pass still belongs to the last published prompt. Do not
	// retarget its button IDs while the pointer is down or being released.
	if _, clicked := ui.Canvas().ClickTarget(); !clicked && ui.Canvas().Pressed().IsZero() {
		if view := w.windowTransferConflict(); view != nil {
			w.presentedConflict = view.conflictPrompt.targets[0]
		} else {
			w.presentedConflict = transferTarget{}
		}
	}
	if view := w.presentedTransferConflict(); view != nil {
		w.owner.declareTransferConflict(view)
	}
	if w.closeConfirm {
		dialog := ui.Dialog(ui.DialogSpec{
			Title: w.closeConfirmTitleText(), Description: w.closeDescription(), Width: 512,
			Layer: dialogLayer + 1, Scope: dialogScope, CloseID: hitSFTPWindowCloseCancel,
			InitialFocusID: hitSFTPWindowCloseCancel, NoClose: true,
		})
		dialog.Footer(func() {
			w.owner.dialogActionFooter(
				components.ButtonAction{ID: hitSFTPWindowCloseCancel, Label: m.Cancel, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSFTPWindowCloseConfirm, Label: w.closeConfirmButtonText(), Variant: components.ButtonDanger},
			)
		})
	}
	if w.sudoSFTPOpen && !w.closeConfirm {
		w.owner.declareStyledSudoDialogActions(&w.sudoSFTP, w.submitSudoSFTP, w.cancelSudoSFTP)
	}
	if w.externalConflict != 0 && !w.closeConfirm && !w.sudoSFTPOpen && w.openDialogTab() == nil {
		if edit := w.owner.editByID(w.externalConflict); edit != nil {
			tools := m.Tools
			dialog := ui.Dialog(ui.DialogSpec{
				Title: tools.ExtEditConflictTitle, Description: fmt.Sprintf(tools.ExtEditConflictDescriptionFmt, edit.name), Width: 512,
				Layer: dialogLayer + 1, Scope: dialogScope, CloseID: hitSFTPWindowExternalKeep,
				InitialFocusID: hitSFTPWindowExternalKeep, NoClose: true,
			})
			dialog.Footer(func() {
				busy := !w.owner.externalEditReady()
				w.owner.dialogActionFooter(
					components.ButtonAction{ID: hitSFTPWindowExternalKeep, Label: tools.ExtEditKeepLocal, Variant: components.ButtonDefault},
					components.ButtonAction{ID: hitSFTPWindowExternalReload, Label: tools.ExtEditReloadServer, Variant: components.ButtonDefault, Disabled: busy},
					components.ButtonAction{ID: hitSFTPWindowExternalReplace, Label: tools.ExtEditReplace, Variant: components.ButtonDanger, Disabled: busy},
				)
			})
		}
	}
}

func (w *sftpWindow) declarePaneSide(side int, bounds gfx.Rect, part bool) {
	w.ui.containerAnchor[side] = ui.Box{}
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	s := &w.ui.panes[side]
	*s = sftpWindowScratch{side: side, bounds: bounds, buttons: s.buttons[:0]}
	if part {
		name := fileTabLocalPart
		if side == 1 {
			name = fileTabRemotePart
		}
		ui.Part(name)
	}
	ui.KeyInt(side)
	ui.Column().Width(bounds.Width).Height(bounds.Height).Shrink(0).
		Clip().
		Children(func() {
			pane := &w.panes[side]
			switch pane.mode {
			case sftpPaneEmpty:
				w.declarePaneEmpty(side, bounds)
			case sftpPaneSelectHost:
				w.declarePaneHostPicker(side, bounds)
			case sftpPaneTabs:
				tab := w.activeTabOn(side)
				if tab == nil {
					pane.mode = sftpPaneEmpty
					w.declarePaneEmpty(side, bounds)
					return
				}
				w.declarePaneSubtabStrip(side, bounds.Width)
				contentBounds := gfx.Rect{Width: bounds.Width, Height: max(bounds.Height-sftpSubtabStripHeight-1, 0)}
				s.bounds = contentBounds
				s.local = tab.isLocal()
				if !tab.isLocal() && tab.pendingConnect {
					w.declarePanePendingConnect(side, tab, contentBounds)
					return
				}
				if !tab.isLocal() && tab.view.worker == nil {
					w.ui.connect[side] = sftpWindowConnectScratch{}
					w.declarePaneConnecting(side, tab, contentBounds)
					return
				}
				w.declarePane(s, side, tab)
			}
		})
}

// listingErrorText reports the error a tab's empty list shows in place of rows:
// a remote listing that failed while nothing else is on screen. The pane paints
// it in its list area, so it is not repeated in the status line.
func (w *sftpWindow) listingErrorText(tab *sftpPaneTab) string {
	if tab == nil || tab.isLocal() || tab.view == nil || tab.view.busy || tab.view.errorText == "" {
		return ""
	}
	if folder := tab.folder(); folder != nil && len(folder.rows) > 0 {
		return ""
	}
	return tab.view.errorText
}

// hasStatusBar reports whether the bottom workspace status bar has live
// operational information to show (browse sync, active error/busy/deletion/
// compression, or disconnected state). When idle the bar collapses so panes
// occupy the full workspace height.
func (w *sftpWindow) hasStatusBar() bool {
	if w == nil {
		return false
	}
	if w.browse.enabled {
		return true
	}
	for _, tab := range []*sftpPaneTab{w.activeSideTab(), w.visibleTabOn(1 - w.activeSide)} {
		if tab == nil || tab.view == nil {
			continue
		}
		v := tab.view
		if v.deletingRemote() || v.compression != nil || v.extracting || v.busy || v.localBusy || v.errorText != "" && w.listingErrorText(tab) == "" || v.status.text != "" {
			return true
		}
		if !tab.isLocal() && !tab.connected() && !tab.pendingConnect && tab.view.worker != nil {
			return true
		}
	}
	return false
}

func (w *sftpWindow) declareStatusLine() {
	m := w.owner.messages
	theme := w.owner.Theme()
	pal := w.owner.pal

	activeTab := w.activeSideTab()
	otherTab := w.visibleTabOn(1 - w.activeSide)
	status := ""
	busy := false
	var deletingTab *sftpPaneTab
	var compressionTab *sftpPaneTab
	var openingTab *sftpPaneTab
	for _, candidate := range []*sftpPaneTab{activeTab, otherTab} {
		if candidate == nil || candidate.view == nil {
			continue
		}
		v := candidate.view
		if v.deletingRemote() && deletingTab == nil {
			deletingTab = candidate
		}
		if (v.compression != nil || v.extracting) && compressionTab == nil {
			compressionTab = candidate
		}
		if v.busy || v.localBusy {
			busy = true
		}
		if w.owner.sftpOpeningDocument(v) {
			busy = true
			if openingTab == nil {
				openingTab = candidate
			}
		}
	}
	if deletingTab != nil && !deletingTab.view.busy {
		status = w.owner.sftpDeleteStatus(deletingTab.view)
		busy = true
	}
	if status == "" && activeTab != nil && activeTab.view != nil {
		v := activeTab.view
		status = v.status.text
		if v.errorText != "" && w.listingErrorText(activeTab) == "" {
			status = v.errorText
		}
		if !activeTab.isLocal() && !activeTab.connected() {
			if activeTab.pendingConnect {
				status = m.SFTPWindow.PendingConnectHint
			} else if activeTab.ownsConnection && activeTab.session.reconnectPending {
				status = w.owner.reconnectStatusText(ui.Canvas(), &activeTab.session)
			} else if activeTab.session.host.Protocol == protocolFTP && activeTab.session.failed() {
				status = m.HostStateFailed
			} else if activeTab.connecting() {
				status = fmt.Sprintf(m.SFTPWindow.ConnectingFmt, activeTab.session.Title)
			} else {
				status = m.SFTPWindow.Disconnected
			}
		}
	}
	if status == "" && otherTab != nil && otherTab.view != nil {
		if otherTab.view.errorText != "" && w.listingErrorText(otherTab) == "" {
			status = otherTab.view.errorText
		} else if otherTab.view.status.text != "" {
			status = otherTab.view.status.text
		}
	}
	if status == "" && w.browse.enabled {
		status = w.browseDescription()
	}

	cancelOpen := func() {
		if openingTab == nil || !w.owner.sftpOpeningDocument(openingTab.view) {
			return
		}
		if ui.Button(m.SFTPCancelTransfer).XSmall().Ghost().Shrink(0).Clicked() {
			w.owner.cancelSFTPDocumentOpen(openingTab.view)
			w.invalidate()
		}
	}
	cancelDelete := func() {
		if deletingTab == nil || deletingTab.view == nil || !deletingTab.view.deletingRemote() {
			return
		}
		if ui.Button(m.SFTPCancelTransfer).XSmall().Ghost().Shrink(0).Clicked() {
			w.owner.cancelSFTPDelete(deletingTab.view)
			w.invalidate()
		}
	}

	if w.browse.enabled {
		ui.Row().Height(sftpWindowStatusHeight).Gap(6).Items(ui.Center).Children(func() {
			if busy {
				ui.Spinner().Size(16, 16).Shrink(0)
			}
			ui.Icon(lucideIcons[iconSFTPBrowseSync]).Size(14, 14).Color(pal.success)
			ui.Text(m.SFTPWindow.BrowseRootLabel).FontSize(theme.Metrics.FontSizeS).Color(theme.Foreground)
			ui.Text(w.browse.roots[0]).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
			ui.Icon(lucideIcons[iconForward]).Size(12, 12).Color(theme.MutedForeground)
			ui.Text(w.browse.roots[1]).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
			if status != "" && status != w.browseDescription() {
				ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
			}
			cancelDelete()
			cancelOpen()
			if compressionTab != nil && compressionTab.view != nil {
				w.owner.declareSFTPCompression(compressionTab.view)
			}
		})
		return
	}
	ui.Row().Height(sftpWindowStatusHeight).Gap(6).Items(ui.Center).Children(func() {
		if busy {
			ui.Spinner().Size(16, 16).Shrink(0)
		}
		ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1).LineHeight(sftpWindowStatusHeight)
		cancelDelete()
		cancelOpen()
		if compressionTab != nil && compressionTab.view != nil {
			w.owner.declareSFTPCompression(compressionTab.view)
		}
	})
}

// declareRemoteRouteBadge draws a compact direct-copy or memory-relay badge
// next to the left pane's title whenever both visible panes are ready remote
// servers.
func (w *sftpWindow) declareRemoteRouteBadge() {
	l, r := w.visibleTabOn(0), w.visibleTabOn(1)
	if l == nil || r == nil || !l.ready() || !r.ready() || l.isLocal() || r.isLocal() {
		return
	}
	pal, m := w.owner.pal, w.owner.messages.SFTPWindow
	_, _, direct := w.owner.directCopier(l.view)
	if direct {
		_, host, port, ok := w.owner.directTarget(r.view)
		direct = ok && w.owner.directKnownHosts(host, port) != ""
	}
	label, color := m.RelayRoute, pal.warning
	if direct {
		label, color = m.DirectAvailable, pal.success
	}
	ui.Row().Height(20).Shrink(0).PadSides(0, 7, 0, 7).Items(ui.Center).Radius(cornerPx(10)).
		Background(withAlpha(color, 0.13)).Border(1, withAlpha(color, 0.28)).Children(func() {
		ui.Text(label).FontSize(11).Weight(gfx.WeightMedium).Color(color).LineHeight(16)
	})
}

func (w *sftpWindow) canTransferFrom(fromSide int) bool {
	src := w.visibleTabOn(fromSide)
	dst := w.visibleTabOn(1 - fromSide)
	if src == nil || dst == nil || !src.ready() || !dst.ready() || w.anyModalOpen() || w.browse.pending != nil {
		return false
	}
	if src.pendingLocal != "" || dst.pendingLocal != "" {
		return false
	}
	sf, df := src.folder(), dst.folder()
	if sf == nil || df == nil || sf.path == "" || df.path == "" {
		return false
	}
	if src.isLocal() && src.view.localBusy || dst.isLocal() && dst.view.localBusy {
		return false
	}
	if !src.isLocal() && src.view.busy && w.remoteNavigationAwayTab(src, sf.path) {
		return false
	}
	if !dst.isLocal() && dst.view.busy && w.remoteNavigationAwayTab(dst, df.path) {
		return false
	}
	return w.sideSelection(fromSide).count > 0
}

func (w *sftpWindow) paintPaneHeaderOverlays(canvas *gfx.Canvas, dividers bool) {
	for side := range w.ui.panes {
		header := w.ui.panes[side].header
		if !header.Valid() {
			continue
		}
		rect := header.Rect()
		if rect.Width <= 16 || rect.Height <= 0 {
			continue
		}
		w.ui.columnArea[side] = gfx.Rect{X: rect.X + 8 - w.ui.panes[side].scrollX, Y: rect.Y, Width: rect.Width - 16, Height: rect.Height}
		if dividers && w.ui.panes[side].columnsResizable() {
			w.paintColumnDividers(canvas, side, rect)
		}
		w.paintColumnReorder(canvas, side)
	}
}

func (w *sftpWindow) paintPaneDetails(canvas *gfx.Canvas, s *sftpWindowScratch, side int) {
	tab := w.visibleTabOn(side)
	if tab == nil || !tab.ready() {
		w.ui.list[side] = gfx.Rect{}
		w.ui.listRows[side] = gfx.Rect{}
		w.ui.parentRow[side] = gfx.Rect{}
		return
	}
	local := tab.isLocal()
	folder := tab.folder()
	theme, m := w.owner.Theme(), w.owner.messages
	if w.ui.placesAnchor[side].Valid() {
		tab.view.places.triggers[side] = w.ui.placesAnchor[side].Rect()
	}
	if addr := s.address.Rect(); addr.Width > 0 {
		s.addressWidth = addr.Width
	}
	listBounds := s.list.Rect()
	w.ui.list[side] = listBounds
	tree := &tab.directoryTree
	if !s.treeSet {
		tree.visible = tree.visible[:0]
		tree.bounds = gfx.Rect{}
		tree.scrollOffset = 0
	} else {
		if tree.treeBox.Valid() {
			tree.bounds = tree.treeBox.Rect()
			if scroll := tree.treeBox.ScrollState(); scroll != nil {
				tree.scrollOffset = scroll.Offset
			} else {
				tree.scrollOffset = 0
			}
		} else {
			tree.bounds = s.tree.Rect()
			tree.scrollOffset = 0
		}
	}
	area := s.list.ScrollState()
	viewportHeight := listBounds.Height
	if area != nil {
		if w.ui.offset[side] != w.ui.offsetSynced[side] && tab.offset == tab.offsetSynced {
			tab.offset = w.ui.offset[side]
		}
		if tab.offset != tab.offsetSynced {
			area.ScrollTo(tab.offset)
		}
		folder.listScroll = area
		folder.scrollOffset = area.Offset
		folder.scrollX = area.OffsetX
		tab.offset = area.Offset
		tab.offsetSynced = area.Offset
		w.ui.offset[side] = area.Offset
		w.ui.offsetSynced[side] = area.Offset
		folder.first = max(0, int(area.Offset/sftpRowHeight))
		if area.Viewport > 0 {
			viewportHeight = area.Viewport
		}
		if snapSFTPScroll(area.OffsetX) != s.scrollX {
			canvas.RequestFrame()
		}
	}
	folder.visibleRows = max(1, int(viewportHeight/sftpRowHeight))
	w.ui.listRows[side] = gfx.Rect{
		X:      listBounds.X + sftpMarqueeGutter,
		Y:      listBounds.Y + s.listTopPad,
		Width:  max(listBounds.Width-catalogBarGutter-2*sftpMarqueeGutter, 0),
		Height: viewportHeight,
	}
	w.ui.parentRow[side] = gfx.Rect{}
	if s.parentRow.Valid() {
		w.ui.parentRow[side] = s.parentRow.Rect()
	}
	if len(folder.rows) == 0 {
		label := m.SFTPEmpty
		color := theme.MutedForeground
		if folder.filterInputEditor().String() != "" {
			label = fmt.Sprintf(m.Tools.FilesFilterCountFmt, 0, sftpVisibleRowCount(folder))
		}
		if local && folder.coverageEmpty != "" {
			label = folder.coverageEmpty
		}
		if !local && tab.view.busy {
			label = m.SFTPLoading
		} else if !local && tab.view.errorText != "" {
			// A folder that could not be read is not empty: show why it failed
			// instead of the empty-directory label.
			label = tab.view.errorText
			color = w.owner.pal.danger
		}
		canvas.LabelCenter(label, listBounds, gfx.TextStyle{Size: theme.Metrics.FontSizeM, Color: color})
	}
	if w.marquee.folder == folder {
		w.marquee.paintBand(canvas, listBounds, w.owner.pal.accent)
	}
}

func (w *sftpWindow) declarePane(s *sftpWindowScratch, side int, tab *sftpPaneTab) {
	local := tab.isLocal()
	view := tab.view
	if edit := view.rename; edit != nil && edit.local == local {
		blocked := w.localListBlocked() || !local && !tab.connected()
		view.reconcileSFTPRename(ui.Canvas(), blocked)
	}
	folder := tab.folder()
	view.flushDirectorySizes(folder)
	theme, m := w.owner.Theme(), w.owner.messages
	bounds := s.bounds
	compact := bounds.Height < 230
	contentWidth := max(bounds.Width, 0)
	treeWidth, showTree := directoryTreeWidth(&tab.directoryTree, contentWidth)
	showTree = showTree && tab.directoryTree.enabled
	listWidth := contentWidth
	if showTree {
		listWidth = max(listWidth-treeWidth-directoryTreeGap, 0)
	}
	viewportRowWidth := max(listWidth-catalogBarGutter-2*sftpMarqueeGutter, 0)

	columnAreaWidth := max(viewportRowWidth-16, 0)
	prefs, compactColumns := w.owner.sftpPanelColumnPreferences(columnAreaWidth, sftpColumnNameGap, local)
	s.columns, s.compactColumns = prefs, compactColumns
	columns := w.owner.sftpPanelColumnMetrics(prefs, columnAreaWidth, sftpColumnNameGap, compactColumns)
	if !prefs.resizeAvailable() {
		size, modified := float32(62), w.dateWidth(bounds.Width)
		if prefs.enabled(sftpColumnSize) {
			columns[sftpColumnName] += columns[sftpColumnSize] - size
			columns[sftpColumnSize] = size
		}
		if prefs.enabled(sftpColumnModified) {
			columns[sftpColumnName] += columns[sftpColumnModified] - modified
			columns[sftpColumnModified] = modified
		}
		if columnAreaWidth > 0 && columns[sftpColumnName] < sftpColumnMinName {
			columns[sftpColumnName] = sftpColumnMinName
		}
	}
	if w.ui.columnFitPending[side] {
		divider := w.ui.columnFitDivider[side]
		if s.columnsResizable() && divider < prefs.visibleOptional() {
			fit := w.owner.sftpColumnFitWidthFor(prefs, folder, ui.Canvas(), divider)
			columns = w.owner.applySFTPColumnResizeFor(prefs, columns, divider, fit, columnAreaWidth, sftpColumnNameGap)
		}
		w.ui.columnFitPending[side] = false
	}
	w.ui.columnWidths[side] = columns
	contentRowWidth := max(viewportRowWidth, w.owner.sftpColumnTotalWidthFor(prefs, columns, sftpColumnNameGap)+16)
	overflowX := contentRowWidth > viewportRowWidth
	maxScrollX := float32(0)
	if overflowX {
		maxScrollX = contentRowWidth - viewportRowWidth
	}
	s.scrollX = snapSFTPScroll(min(max(folder.scrollX, 0), maxScrollX))
	icon := func(id gfx.ID, glyph uint8, hint string, disabled bool, style iconButtonStyle) {
		s.recordButton(w.owner.declareIconButton(id, glyph, hint, disabled, style).Size(sftpButton, sftpButton), id)
	}
	controlBg := w.owner.sftpPaneControlBg()
	divider := w.owner.sftpPaneDivider()
	ui.Column().Fill().Children(func() {
		ui.Column().FillWidth().Shrink(0).Background(controlBg).PadSides(8, 10, 6, 10).Gap(6).Children(func() {
			ui.Row().Height(28).Gap(6).Items(ui.Center).Children(func() {
				ui.Text(tab.title()).Bold().Color(theme.Foreground).Ellipsis().Shrink(1)
				if side == 0 && bounds.Width >= 320 {
					w.declareRemoteRouteBadge()
				}
				ui.Spacer()
				if !local && sudoSFTPAvailable(&tab.session, view) {
					s.sudoMode = w.owner.declareSFTPSudoToggle(sftpPaneSudoMode[side], view.sudo)
				}
				if !local && w.containerFilesSupported(tab) {
					containerStyle := iconButtonQuiet
					if tab.container != nil {
						containerStyle = iconButtonActive
					}
					containerDisabled := !tab.connected() || tab.pendingConnect
					anchor := w.owner.declareIconButton(sftpPaneContainer[side], iconDocker, m.SFTPWindow.ContainerFiles, containerDisabled, containerStyle).Size(sftpButton, sftpButton)
					w.ui.containerAnchor[side] = anchor
					s.recordButton(anchor, sftpPaneContainer[side])
				}
				if bounds.Width >= sftpPaneTransferWidth {
					transferGlyph := uint8(iconSFTPUpload)
					if !local {
						if other := w.visibleTabOn(1 - side); other != nil && other.isLocal() {
							transferGlyph = iconDownload
						} else {
							transferGlyph = iconCopy
						}
					}
					icon(sftpPaneTransferBtn[side], transferGlyph, w.transferButtonLabel(side), !w.canTransferFrom(side), iconButtonQuiet)
				}
				treeHint := m.SFTPWindow.ShowDirectoryTree
				if tab.directoryTree.enabled {
					treeHint = m.SFTPWindow.HideDirectoryTree
				}
				treeDisabled := directoryTreeToggleDisabled(tab.directoryTree.enabled, contentWidth)
				if treeDisabled {
					treeHint = m.SFTPWindow.DirectoryTreeNeedsWidth
				}
				treeStyle := iconButtonQuiet
				if tab.directoryTree.enabled {
					treeStyle = iconButtonActive
				}
				icon(sftpWindowTreeToggle[side], iconDirectoryTree, treeHint, treeDisabled, treeStyle)
				if bounds.Width >= sftpPaneNavigationWidth {
					icon(sftpWindowRefresh[side], iconRefresh, m.SFTPRefresh, w.refreshDisabled(side), iconButtonQuiet)
				}
				hiddenStyle := iconButtonQuiet
				if folder.showHidden {
					hiddenStyle = iconButtonActive
				}
				icon(sftpWindowHidden[side], iconEye, m.Tools.FilesShowHidden, false, hiddenStyle)
				displayStyle := iconButtonQuiet
				if w.ui.displaySettingsOpen[side] {
					displayStyle = iconButtonActive
				}
				icon(sftpWindowDisplaySettings[side], iconSliders, m.Tools.FilesDisplaySettings, false, displayStyle)
				if side == 0 {
					hint := m.SFTPWindow.BrowseSync
					if w.browse.enabled {
						hint = w.browseDescription()
					}
					browseStyle := iconButtonQuiet
					if w.browse.enabled {
						browseStyle = iconButtonActive
					}
					icon(hitSFTPBrowseSync, iconSFTPBrowseSync, hint, !w.browse.enabled && !w.canEnableBrowseSync(), browseStyle)
				}
				icon(sftpWindowMore[side], iconEllipsis, m.Tools.FilesMore, false, iconButtonQuiet)
			})
			ui.Row().Height(32).Gap(2).Items(ui.Center).Children(func() {
				if folder.pathEditing && !w.owner.sftpPathInput && ui.Canvas().Focused() != sftpWindowPath[side] {
					folder.pathEditing = false
					folder.resetPathInput()
				}
				icon(sftpWindowUp[side], iconSFTPUp, m.SFTPUp, w.upDisabled(side), iconButtonQuiet)
				addressWidth := max(bounds.Width-2*10-4*sftpButton-4*2, 80)
				if s.addressWidth > 0 {
					addressWidth = s.addressWidth
				}
				s.address = w.owner.declareSFTPAddress(folder, sftpWindowPath[side], sftpWindowPathEdit[side], sftpWindowBreadcrumbs[side], addressWidth, !local && view.busy, folder.displayFilename(folder.path)).Height(32).Grow(1)
				listHint := m.SFTPWindow.DirectoryFavorites
				if local {
					listHint = m.SFTPWindow.LocalPlaces
				}
				icon(sftpPanePlacesList[side], iconChevronDown, listHint, false, iconButtonQuiet)
				star, hint := uint8(iconStar), m.SFTPWindow.FavoriteAdd
				if w.directoryFavoriteOnSide(side) {
					star, hint = iconStarSolid, m.SFTPWindow.FavoriteEdit
				}
				starDisabled := folder.path == "" || (local && tab.pendingLocal != "") || (!local && (view.busy || !tab.connected() || tab.session.host.CatalogID == ""))
				icon(sftpPanePlacesCopy[side], iconCopy, m.SFTPWindow.CopyCurrentPath, folder.path == "", iconButtonQuiet)
				icon(sftpPanePlacesStar[side], star, hint, starDisabled, iconButtonQuiet)
			})
			if folder.filterOpen {
				ui.Row().Height(32).FillWidth().Shrink(0).Gap(4).Items(ui.Center).Children(func() {
					filter := w.owner.declareSFTPFilterField(folder, sftpWindowFilter[side], func() {
						w.clickFilterControl(sftpWindowFilterClear[side])
					})
					s.filter = filter.Height(32).Grow(1)
					if filter.Changed() {
						w.applyFolderFilter(side)
					}
					w.owner.declareFilterToggle(sftpWindowFilterMatchCase[side], "Aa", m.Tools.FilesFilterMatchCase, folder.filterMatchCase)
					w.owner.declareFilterToggle(sftpWindowFilterWildcard[side], "*?", m.Tools.FilesFilterWildcard, folder.filterMode == sftpFilterWildcard)
					w.owner.declareFilterToggle(sftpWindowFilterRegexp[side], ".*", m.Tools.FilesFilterRegexp, folder.filterMode == sftpFilterRegexp)
				})
				if folder.filterError != "" {
					w.owner.declareSFTPFilterError(folder, sftpWindowFilterError[side])
				}
			}
			if local {
				w.owner.declareLocalCoverage(folder, sftpWindowCoverage[side])
			}
		})
		ui.Row().Height(24).FillWidth().Shrink(0).Background(controlBg).Items(ui.Center).Children(func() {
			s.header = ui.Row().Width(viewportRowWidth).Height(20).Clip()
			headerInset := sftpMarqueeGutter
			if showTree {
				headerInset += treeWidth + directoryTreeGap
			}
			s.header.MarginSides(0, 0, 0, headerInset)
			var columnDrag *sftpColumnHeaderDrag
			if w.windowColumnReorderAvailable(side) {
				columnDrag = w.ensureColumnDrag(side)
				s.header = s.header.
					HitWith(sftpWindowColumnHeader[side], m.Tools.FilesColumns, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
					HitOutset(24, 16, 24, 16).
					DropTarget(&columnDrag.state, columnDrag.accept, columnDrag.drop)
			}
			s.header.Children(func() {
				ui.Row().Width(contentRowWidth).Height(20).Gap(sftpColumnNameGap).PadX(8).Items(ui.Center).Absolute().Top(0).Left(-s.scrollX).Children(func() {
					for _, entry := range prefs.entries {
						if !entry.Enabled {
							continue
						}
						column, label := int(entry.Key), w.owner.sftpColumnHeaderLabel(entry.Key)
						if tab.sort.column == column {
							if tab.sort.descending {
								label += " ↓"
							} else {
								label += " ↑"
							}
						}
						id := sftpWindowSortHits[side].At(column)
						box := ui.Text(label).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Shrink(0).HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton})
						box.Width(columns[entry.Key])
						if entry.Key != sftpColumnName {
							box.TextEnd()
						}
						if columnDrag != nil && entry.Key != sftpColumnName {
							box = box.DragSource(&columnDrag.state)
							if columnDrag.state.Dragging() && columnDrag.state.Source() == id {
								box = box.Opacity(0.45)
							}
						}
					}
				})
			})
		})
		ui.Divider().Height(1).FillWidth().Background(divider)
		ui.Row().Grow(1).FillWidth().HitWith(sftpWindowList[side], m.SFTPFiles, gfx.HitOptions{Role: gfx.RoleGroup}).Children(func() {
			if showTree {
				s.tree = w.declareDirectoryTreePane(side, treeWidth)
				s.treeSet = s.tree.Valid()
				ui.Splitter(&tab.directoryTree.split).SplitterThickness(directoryTreeGap).
					Mins(directoryTreeMinWidth, directoryListMinWidth).
					Background(divider).Label(m.SFTPWindow.DirectoryTree).
					Hit(sftpWindowTreeSplit[side], m.SFTPWindow.DirectoryTree)
			}
			ui.Column().Grow(1).Children(func() {
				s.listTopPad = sftpMarqueeGutter
				if w.parentDirectory(side) != "" && !folder.searching() {
					ui.Slot().Height(s.listTopPad).Shrink(0)
					s.parentRow = w.declareParentRow(side, viewportRowWidth)
					s.listTopPad = 0
				}
				folder.prepareSFTPList()
				folder.seedSFTPListChoice()
				bottomPad := float32(0)
				if overflowX {
					bottomPad = catalogBarGutter
				}
				s.list = ui.List(&folder.list, len(folder.rows), func(row ui.ListRow) {
					w.declareListRow(row, side, tab, bounds.Width, contentRowWidth, columns)
				}).Grow(1).SmoothWheel().Sideways().MinContentWidth(contentRowWidth).PadSides(s.listTopPad, catalogBarGutter+sftpMarqueeGutter, bottomPad+sftpMarqueeGutter, sftpMarqueeGutter).Label(m.SFTPFiles).AlwaysScrollbars().ScrollbarSize(catalogBarGutter).ScrollbarLabels(m.SFTPFiles, "")
				folder.seedSFTPListCurrent()
				if folder.list.Changed() {
					folder.takeSFTPListChoice()
					w.markSideSelectionChanged(side)
				}
				if row, submitted := folder.list.Submitted(); submitted && !w.listBlockedForSide(side) {
					w.openEntry(side, row)
				}
			})
		})
		selection := w.sideSelection(side)
		count := selection.count
		format := m.SFTPItemsFmt
		if !local {
			format = w.owner.sftpItemsFormat(view.listingCountKind())
		}
		status := fmt.Sprintf(format, len(folder.rows))
		if folder.filterInputEditor().String() != "" {
			status = fmt.Sprintf(m.Tools.FilesFilterCountFmt, len(folder.rows), sftpVisibleRowCount(folder))
			if !local && view.approximate {
				status += " · " + fmt.Sprintf(w.owner.sftpItemsFormat(view.listingCountKind()), len(folder.rows))
			}
		}
		if count > 0 {
			status += " · " + fmt.Sprintf(m.SFTPWindow.SelectedFmt, count)
		}
		if !compact {
			ui.Divider().Height(1).FillWidth().Background(divider)
			ui.Row().Height(26).FillWidth().Shrink(0).PadX(10).Gap(10).Items(ui.Center).Background(controlBg).Children(func() {
				ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1).LineHeight(20)
				if count == 1 {
					ui.Text(w.owner.sftpDetailsLine(view, folder.rows[selection.index].entry)).FontSize(metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Shrink(0).LineHeight(20)
				}
			})
		}
	})
	for _, button := range s.buttons {
		switch button.id {
		case sftpWindowMore[side]:
			w.ui.headerAnchor[side] = button.box
		case sftpWindowDisplaySettings[side]:
			w.ui.displaySettingsAnchor[side] = button.box
		case sftpPanePlacesList[side]:
			w.ui.placesAnchor[side] = button.box
		}
	}
}

func (w *sftpWindow) declareParentRow(side int, width float32) ui.Box {
	id, label := sftpWindowParentRow[side], w.owner.messages.SFTPUp
	pal, canvas := w.owner.pal, ui.Canvas()
	disabled := w.upDisabled(side)
	selected := !disabled && canvas.Focused() == id && w.sideSelection(side).count == 0
	ink, background := pal.text, w.owner.sftpPaneListBg()
	switch {
	case disabled:
		ink = pal.muted
	case selected:
		background = pal.accentSoft
	case canvas.Hovered() == id:
		background = pal.surfaceSoft
	}
	box := ui.Row().Width(width).Height(sftpRowHeight).Shrink(0).MarginSides(0, 0, 0, sftpMarqueeGutter).
		Gap(8).PadX(8).Items(ui.Center).Background(background).Radius(cornerPx(4)).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Hint: label, Disabled: disabled, Selected: selected})
	if !disabled && canvas.FocusVisible() == id {
		box.Border(1, pal.focus)
	}
	box.Children(func() {
		folderIcon, _ := sftpFileIcon(sftpclient.Entry{Mode: os.ModeDir})
		ui.Icon(*folderIcon).Color(gfx.Color{Alpha: 1})
		ui.Text("..").Color(ink)
	})
	return box
}

func (w *sftpWindow) declareListRow(row ui.ListRow, side int, tab *sftpPaneTab, paneWidth, rowWidth float32, columns sftpColumnMetrics) {
	folder := tab.folder()
	if folder == nil || row.Index < 0 || row.Index >= len(folder.rows) {
		return
	}
	if folder.listRowsScope != row.ID.Scope() {
		folder.listRowsScope = row.ID.Scope()
	}
	sftpWindowListRows[side] = row.ID.Scope()
	entry := folder.rows[row.Index]

	pal := w.owner.pal
	var background gfx.Color
	if row.Selected() {
		background = pal.accentSoft
	} else if ui.Canvas().Hovered() == row.ID {
		background = pal.surfaceSoft
	}
	color := w.owner.sftpEntryNameColor(entry.entry.Mode)
	if entry.entry.LinkBroken {
		color = pal.danger
	}
	if w.owner.sftpCutRow(folder, entry.entry) {
		color = pal.muted
	}
	tint := gfx.Color{Alpha: 1}
	if entry.mono {
		tint = pal.muted
	}
	box := row.Element.Height(sftpRowHeight).Shrink(0).Width(rowWidth).Gap(8).PadX(8).Items(ui.Center).Background(background).Radius(cornerPx(4))
	if row.Focused() {
		box = box.Border(1, pal.focus)
	}
	box.Children(func() {
		w.owner.declareSFTPRowIcon(entry, tint)
		if !w.owner.declareSFTPRename(tab.view, row.ID, entry.entry, tab.isLocal()) {
			name := ui.Text(entry.filenameLabel()).Color(color).Ellipsis().Grow(1)
			available := columns[sftpColumnName] - sftpColumnIconWidth - sftpColumnNameGap
			if available > 0 && ui.Canvas().TextWidth(entry.filenameLabel(), metrics.FontSizeM) > available {
				name = name.HitWith(row.ID, entry.filenameLabel(), gfx.HitOptions{Hint: entry.filenameLabel(), SkipFocus: true})
			}
		}
		for _, column := range w.ui.panes[side].columns.entries[1:] {
			if !column.Enabled {
				continue
			}
			text := entry.columnText(column.Key)
			if column.Key == sftpColumnModified {
				full := w.owner.sftpColumnModifiedText
				switch {
				case paneWidth < sftpPaneShortDateWidth && len(text) >= 10:
					text = text[5:10]
				case full > 0 && columns[column.Key] < full && len(text) > 5:
					text = text[5:]
				}
			}
			ui.Text(text).FontSize(metrics.FontSizeS).Color(pal.muted).Width(columns[column.Key]).Ellipsis().TextEnd().Shrink(0)
		}
	})
}

func (w *sftpWindow) dateWidth(width float32) float32 {
	base, content := float32(118), w.owner.sftpColumnModifiedText
	if width < sftpPaneShortDateWidth {
		base, content = 76, w.owner.sftpColumnShortText
	}
	if content > 0 {
		base = max(base, content+sftpColumnNameGap)
	}
	return base
}

func (w *sftpWindow) windowMenuRows() menuRows {
	tab := w.activeSideTab()
	if tab == nil || tab.view == nil {
		return menuRows{}
	}
	side, _ := w.sideOfTab(tab)
	local := tab.isLocal()
	tab.view.local = local
	rows := w.owner.sftpMenuRows(&tab.session, tab.view)
	protected := tab.view.compressionProtectsSelection(local)
	for i := range rows.count {
		entry := rows.entry(i)
		if entry.separator {
			continue
		}
		item := &entry.item
		action := item.ID
		if mapped, ok := sftpMenuAction(action); ok {
			action = mapped
		}
		if !tab.supportsFileAction(action) {
			item.Disabled = true
			continue
		}
		if action == hitSFTPCopyName {
			item.ID = hitSFTPWindowMenuCopyName
			continue
		}
		if action == hitSFTPCopyPath {
			item.ID = hitSFTPWindowMenuCopy
			continue
		}
		if action == hitSFTPRefresh {
			item.ID = hitSFTPWindowMenuRefresh
			item.Disabled = w.refreshDisabled(side)
			continue
		}
		if index := sftpWindowActionIndex(action); index >= 0 {
			item.ID = sftpWindowMenuActions.At(index)
			if action == hitSFTPReveal || action == hitSFTPOpenFolder {
				item.Disabled = item.Disabled || w.browse.pending != nil || tab.pendingLocal != "" || (local && tab.view.localBusy) || w.owner.revealBusy
			} else if action != hitSFTPProperties {
				item.Disabled = tab.view.archiveBlocksAction(action, protected) || w.browse.pending != nil || tab.pendingLocal != "" || (local && tab.view.localBusy) || (!local && (!tab.connected() || tab.view.busy))
				if action == hitSFTPEditExternal && !local {
					item.Disabled = item.Disabled || !w.owner.externalEditReady()
				}
				if action == hitSFTPExecute && !local {
					item.Disabled = item.Disabled || !w.owner.canExecuteRemoteSFTP(&tab.session, tab.view)
				}
				other := w.visibleTabOn(1 - side)
				if action == hitSFTPSend || action == hitSFTPCompressedSend ||
					(action == hitSFTPCompressedDownload && other.ready() && other.isLocal()) {
					item.Disabled = item.Disabled || !w.canTransferFrom(w.activeSide)
				}
			}
		}
	}
	return rows
}

func (w *sftpWindow) declarePlacesMenu() {
	tab, side := w.openPlacesMenuTab()
	if tab == nil || side < 0 || !w.ui.placesAnchor[side].Valid() {
		return
	}
	most := placesMenuWidth(w.ui.panes[side].bounds.Width, tab.view.places.triggers[side].Right())
	w.placeBrowserForTab(tab).declareDirectoryPlaces(w.ui.placesAnchor[side], ui.End, most)
}

func (w *sftpWindow) declareWindowMenu() {
	if !w.ui.menuOpen {
		return
	}
	rows := w.windowMenuRows()
	w.owner.declareRowsMenu(&w.ui.menuOpen, w.ui.menuAt, hitSFTPWindowMenuDismiss, &rows, func(id gfx.ID) { w.clickFileMenuAction(id) })
}

func (w *sftpWindow) paintDrag(canvas *gfx.Canvas) {
	// The badge is on the tooltip layer, above the drop hint painted below, so
	// the dragged file's name stays beside the pointer while a target is shown.
	if !w.drag.outside && len(w.drag.entries) > 0 {
		paintSFTPDragBadge(canvas, w.drag.at, w.drag.entries, w.pal)
	}
	if w.drag.target.kind == sftpDragNone && w.drag.active {
		dstSide := 1 - w.drag.fromSide
		if dstTab := w.visibleTabOn(dstSide); dstTab != nil && dstTab.ready() {
			if target, row, valid := w.dropTargetSide(dstSide, w.drag.at.X, w.drag.at.Y); valid {
				bounds := w.ui.list[dstSide]
				if row >= 0 {
					bounds.Y = w.ui.listRows[dstSide].Y + float32(row)*sftpRowHeight - w.ui.offset[dstSide]
					bounds.Height = sftpRowHeight
				}
				canvas.Clip(w.ui.list[dstSide])
				defer canvas.Unclip()
				dstLocal := dstTab.isLocal()
				label, glyph := w.owner.messages.SFTPWindow.DropCopyHint, uint8(iconCopy)
				switch {
				case w.drag.fromLocal && !dstLocal:
					label, glyph = w.owner.messages.SFTPWindow.DropUploadHint, iconSFTPUpload
				case !w.drag.fromLocal && dstLocal:
					label, glyph = w.owner.messages.SFTPWindow.DropDownloadHint, iconDownload
				}
				w.owner.paintSFTPTransferDrop(canvas, bounds, label, target, glyph)
				return
			}
		}
	}
	if w.drag.target.kind == sftpDragPeer && w.drag.target.peer == w {
		side := w.drag.target.side
		if side >= 0 && side <= 1 && w.ui.list[side].Width > 0 {
			bounds := w.ui.list[side]
			if w.drag.target.row >= 0 {
				bounds.Y = w.ui.listRows[side].Y + float32(w.drag.target.row)*sftpRowHeight - w.ui.offset[side]
				bounds.Height = sftpRowHeight
			}
			canvas.Clip(w.ui.list[side])
			defer canvas.Unclip()
			dstLocal := w.drag.target.local
			label, glyph := w.owner.messages.SFTPWindow.DropCopyHint, uint8(iconCopy)
			switch {
			case w.drag.fromLocal && !dstLocal:
				label, glyph = w.owner.messages.SFTPWindow.DropUploadHint, iconSFTPUpload
			case !w.drag.fromLocal && dstLocal:
				label, glyph = w.owner.messages.SFTPWindow.DropDownloadHint, iconDownload
			}
			w.owner.paintSFTPTransferDrop(canvas, bounds, label, w.drag.target.dir, glyph)
			return
		}
	}
	if w.drag.target.kind == sftpDragMove {
		move := w.drag.target.move
		switch move.kind {
		case sftpMoveTargetRow, sftpMoveTargetTree, sftpMoveTargetParent:
			canvas.Clip(move.clip)
			w.owner.paintSFTPTransferDrop(canvas, move.rect, w.owner.messages.SFTPWindow.DropMoveHint, move.dir, iconFolderOpen)
			canvas.Unclip()
		case sftpMoveTargetCrumb:
			paintSFTPBreadcrumbDropHighlight(canvas, move.rect, w.pal)
		}
	}
}

func (w *sftpWindow) paintForeignDrag(canvas *gfx.Canvas) {
	side := w.foreign.side
	if side < 0 || side > 1 {
		return
	}
	if w.foreign.tabID != 0 {
		for _, item := range w.panes[side].subtabs {
			if item.tabID == w.foreign.tabID && item.box.Valid() {
				canvas.RoundedOutline(item.box.Rect(), radius.item, 1.5, withAlpha(w.owner.transferBlue(), 0.85))
				return
			}
		}
		return
	}
	if w.ui.list[side].Width <= 0 {
		return
	}
	dstTab := w.visibleTabOn(side)
	dstLocal := dstTab != nil && dstTab.isLocal()
	bounds := w.ui.list[side]
	if w.foreign.row >= 0 {
		bounds.Y = w.ui.listRows[side].Y + float32(w.foreign.row)*sftpRowHeight - w.ui.offset[side]
		bounds.Height = sftpRowHeight
	}
	label, glyph := w.owner.messages.SFTPWindow.DropUploadHint, uint8(iconSFTPUpload)
	switch {
	case !w.foreign.fromLocal && dstLocal:
		label, glyph = w.owner.messages.SFTPWindow.DropDownloadHint, iconDownload
	case !w.foreign.fromLocal && !dstLocal:
		label, glyph = w.owner.messages.SFTPWindow.DropCopyHint, iconCopy
	}
	canvas.Clip(w.ui.list[side])
	defer canvas.Unclip()
	w.owner.paintSFTPTransferDrop(canvas, bounds, label, w.foreign.target, glyph)
}
