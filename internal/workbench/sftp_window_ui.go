package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"

	layoutcore "motty/internal/workspace"
)

var sftpWindowHits = tree.Feature("sftp-window")
var (
	hitSFTPDetach    = tree.ID(sftpHits, "detach")
	sftpWindowSides  = tree.Sub(sftpWindowHits, tree.Name("sides"))
	sftpWindowLocal  = tree.Sub(sftpWindowSides, tree.Name("local"))
	sftpWindowRemote = tree.Sub(sftpWindowSides, tree.Name("remote"))
	sftpWindowRows   = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("rows")), tree.Sub(sftpWindowRemote, tree.Name("rows"))}
	// sftpWindowListRows records the scopes the two Lists name their rows in as
	// they declare them. The window addresses rows through them, and the test
	// helpers that still speak in sftpWindowRows resolve through them too.
	sftpWindowListRows           = [2]gfx.Scope{}
	sftpWindowFilter             = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter"), tree.ID(sftpWindowRemote, "filter")}
	sftpWindowFilterClear        = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-clear"), tree.ID(sftpWindowRemote, "filter-clear")}
	sftpWindowTreeToggle         = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree-toggle"), tree.ID(sftpWindowRemote, "tree-toggle")}
	sftpWindowTreeRows           = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("tree-rows")), tree.Sub(sftpWindowRemote, tree.Name("tree-rows"))}
	sftpWindowTreeDisclosures    = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("tree-disclosures")), tree.Sub(sftpWindowRemote, tree.Name("tree-disclosures"))}
	sftpWindowTreeViewport       = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree"), tree.ID(sftpWindowRemote, "tree")}
	sftpWindowTreeBar            = [2]gfx.ID{tree.ID(sftpWindowLocal, "tree-scroll"), tree.ID(sftpWindowRemote, "tree-scroll")}
	hitSFTPWindowCoverage        = tree.ID(sftpWindowLocal, "coverage")
	sftpWindowHeaderEditor       = [2]gfx.ID{tree.ID(sftpWindowLocal, "header-editor"), tree.ID(sftpWindowRemote, "header-editor")}
	sftpWindowHidden             = [2]gfx.ID{tree.ID(sftpWindowLocal, "hidden"), tree.ID(sftpWindowRemote, "hidden")}
	sftpWindowMore               = [2]gfx.ID{tree.ID(sftpWindowLocal, "more"), tree.ID(sftpWindowRemote, "more")}
	sftpWindowFilterToggle       = [2]gfx.ID{tree.ID(sftpWindowLocal, "filter-toggle"), tree.ID(sftpWindowRemote, "filter-toggle")}
	hitSFTPWindowSudoMode        = tree.ID(sftpWindowRemote, "sudo-mode")
	hitSFTPWindowNewTab          = [2]gfx.ID{tree.ID(sftpWindowLocal, "new-tab"), tree.ID(sftpWindowRemote, "new-tab")}
	hitSFTPWindowLocalTab        = [2]gfx.ID{tree.ID(sftpWindowLocal, "local-tab"), tree.ID(sftpWindowRemote, "local-tab")}
	sftpWindowWorkspaceTabs      = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("workspace-tabs")), tree.Sub(sftpWindowRemote, tree.Name("workspace-tabs"))}
	hitSFTPWindowHeaderDismiss   = tree.ID(sftpWindowHits, "header-dismiss")
	sftpWindowPath               = [2]gfx.ID{tree.ID(sftpWindowLocal, "path"), tree.ID(sftpWindowRemote, "path")}
	sftpWindowPathEdit           = [2]gfx.ID{tree.ID(sftpWindowLocal, "path-edit"), tree.ID(sftpWindowRemote, "path-edit")}
	sftpWindowBreadcrumbs        = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("breadcrumbs")), tree.Sub(sftpWindowRemote, tree.Name("breadcrumbs"))}
	sftpWindowList               = [2]gfx.ID{tree.ID(sftpWindowLocal, "list"), tree.ID(sftpWindowRemote, "list")}
	sftpWindowSortHits           = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("sort")), tree.Sub(sftpWindowRemote, tree.Name("sort"))}
	sftpWindowActions            = [2]gfx.Scope{tree.Sub(sftpWindowLocal, tree.Name("actions")), tree.Sub(sftpWindowRemote, tree.Name("actions"))}
	sftpWindowMenuActions        = tree.Sub(sftpWindowHits, tree.Name("menu-actions"))
	sftpWindowUp                 = [2]gfx.ID{tree.ID(sftpWindowLocal, "up"), tree.ID(sftpWindowRemote, "up")}
	sftpWindowRefresh            = [2]gfx.ID{tree.ID(sftpWindowLocal, "refresh"), tree.ID(sftpWindowRemote, "refresh")}
	sftpWindowNewFile            = [2]gfx.ID{tree.ID(sftpWindowLocal, "new-file"), tree.ID(sftpWindowRemote, "new-file")}
	sftpWindowNewFolder          = [2]gfx.ID{tree.ID(sftpWindowLocal, "new-folder"), tree.ID(sftpWindowRemote, "new-folder")}
	hitSFTPWindowSplit           = tree.ID(sftpWindowHits, "split")
	hitSFTPWindowUpload          = tree.ID(sftpWindowHits, "upload")
	hitSFTPWindowDownload        = tree.ID(sftpWindowHits, "download")
	hitSFTPWindowCloseCancel     = tree.ID(sftpWindowHits, "close-cancel")
	hitSFTPWindowCloseConfirm    = tree.ID(sftpWindowHits, "close-confirm")
	hitSFTPWindowExternalReplace = tree.ID(sftpWindowHits, "external-replace")
	hitSFTPWindowExternalKeep    = tree.ID(sftpWindowHits, "external-keep")
	hitSFTPWindowMenuDismiss     = tree.ID(sftpWindowHits, "menu-dismiss")
	hitSFTPWindowMenuCopy        = tree.ID(sftpWindowHits, "menu-copy")
	hitSFTPWindowMenuCopyName    = tree.ID(sftpWindowHits, "menu-copy-name")
	sftpWindowQueueActions       = tree.Sub(sftpWindowHits, tree.Name("queue-actions"))
	sftpWindowQueueRows          = tree.Sub(sftpWindowHits, tree.Name("queue-rows"))
	sftpWindowQueueStatus        = tree.Sub(sftpWindowHits, tree.Name("queue-status"))
	hitSFTPQueueDetails          = tree.ID(sftpWindowHits, "queue-details")
	hitSFTPQueueDetailsDismiss   = tree.ID(sftpWindowHits, "queue-details-dismiss")
	hitSFTPQueueReplaceAll       = tree.ID(sftpWindowHits, "queue-replace-all")
	hitSFTPQueueSkipAll          = tree.ID(sftpWindowHits, "queue-skip-all")
	hitSFTPQueueReplaceConfirm   = tree.ID(sftpWindowHits, "queue-replace-confirm")
	hitSFTPQueueReplaceCancel    = tree.ID(sftpWindowHits, "queue-replace-cancel")
)

type sftpWindowUI struct {
	// root names this window's page in the identity tree: every window is a
	// page of its own, and no two windows may name their controls alike.
	root       string
	windowPage *ui.Page
	// panes keeps what each pane's declaration leaves for the details painted
	// after the page: the panes are keyed containers of the window page now, not
	// pages of their own. body and queue are the rectangles the page laid out
	// for the split and the transfer queue.
	panes   [2]sftpWindowScratch
	body    gfx.Rect
	queue   gfx.Rect
	connect sftpWindowConnectScratch
	size    gfx.Size
	// bounds is the rectangle the view occupies in its canvas: the whole window
	// for a native one, the tab's rectangle when hosted in the main window.
	bounds gfx.Rect
	list   [2]gfx.Rect
	// listRows is where each pane's rows show: the list without the gutters it
	// keeps clear, so a press in a gutter maps to the row on its line.
	listRows     [2]gfx.Rect
	offset       [2]float32
	offsetSynced [2]float32
	typeahead    [2]components.MenuTypeahead
	treeBarDrag  int // 1: local tree, 2: remote tree; zero when idle
	treeBarGrab  float32
	// columnDragging, columnDrag and the fit fields are the file lists' column
	// dividers. The area and widths the panes last painted are kept for the
	// pointer, which has no canvas of its own.
	columnDragging   [2]bool
	columnDrag       [2]int
	columnFitPending [2]bool
	columnFitDivider [2]int
	columnArea       [2]gfx.Rect
	columnWidths     [2]sftpColumnMetrics
	columnReorder    [2]sftpColumnHeaderDrag
	// split is the divider between the panes. It holds the position in pixels and
	// keeps the share across a window resize; the page declares it as ui.Splitter.
	split          ui.SplitterState
	tooltip        components.HoverTooltip
	menuOpen       bool
	menuAt         gfx.Point
	queueBounds    gfx.Rect
	queueScroll    *ui.ScrollState
	queueEntries   []int
	queueRevision  uint64
	queueConflicts int
	queueBatch     transferBatch
	queueDetails   transferDetails
	sort           [2]sftpWindowSort
	headerAnchor   [2]ui.Box
	placesAnchor   [2]ui.Box
	selection      [2]sftpWindowSelection
	tabStrip       [2]ui.Box
	workspaceTabs  [2][]barTab
	tabScroll      [2]tabStrip
	tabViewport    [2]ui.Box
}

// sftpWindowScratch is the room one pane's declaration leaves for what is
// painted by hand after the page has been laid out. Every pane keeps its own, so
// the details painted after the page read the slots of the side they belong to.
type sftpWindowScratch struct {
	// bounds is the pane's rectangle as the page sees it: a pane declared in a
	// page is not drawn in a page of its own, so it reads its size from here.
	bounds  gfx.Rect
	local   bool
	scrollX float32
	header  ui.Box
	address ui.Box
	// addressWidth is the width the path got in the last paint: the path folds
	// against the room it actually has, as the painted slot was measured.
	addressWidth float32
	list         ui.Box
	tree         ui.Box
	treeSet      bool
	filter       ui.Box
	sudoMode     ui.Box
	buttons      [20]sftpIconButton
	buttonCount  int
}

// sftpWindowConnectScratch is the room the connecting page leaves for its icon.
type sftpWindowConnectScratch struct{ badge ui.Box }

// pageRoot is this window's page root: unique per window, since every window
// names its controls in the window's one identity tree.
func (w *sftpWindow) pageRoot() string {
	if w.ui.root == "" {
		w.ui.root = fmt.Sprintf("sftp-window-%d", w.session.ID)
	}
	return w.ui.root
}

// windowPage is the page that declares the window's own chrome, its connecting
// state and its two panes. Config takes it as the standalone window's page.
func (w *sftpWindow) windowPage() *ui.Page {
	if w.ui.windowPage == nil {
		w.ui.windowPage = ui.NewPage(ui.PageConfig{Tree: &tree, Root: w.pageRoot(), Theme: &w.owner.theme, EditMenu: &w.owner.editMenu, View: w.declareWindow})
	}
	return w.ui.windowPage
}

func sideIndex(local bool) int {
	if local {
		return 0
	}
	return 1
}

func (w *sftpWindow) paint(canvas *gfx.Canvas, size gfx.Size) {
	defer canvas.SetReduceMotion(w.owner.beginInterfacePaint(canvas))
	canvas.SetTree(&tree)
	if id, ok := canvas.ClickTarget(); ok {
		canvas.AfterPaint(func() { w.click(id) })
	}
	w.ui.size = size
	w.ui.bounds = w.windowBodyBounds()
	theme := w.owner.Theme()
	canvas.Fill(gfx.Rect{Width: size.Width, Height: size.Height}, theme.Background)
	// The event pass a connecting control delivers may start the browser while
	// the page declares; this paint still shows what it declared.
	connecting := w.view.worker == nil
	// The page declares the panes and keeps their slots here; the details painted
	// after it read the side they belong to.
	w.ui.panes = [2]sftpWindowScratch{}
	w.ui.body, w.ui.queue = gfx.Rect{}, gfx.Rect{}
	w.windowPage().Draw(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, w.declareWindow)
	if connecting {
		w.paintConnectingDetails(canvas)
		return
	}
	w.paintWindowTabStrip(canvas)
	firstLocal := w.owner.sftpWindowOrder == sftpLocalLeft
	if s := &w.ui.panes[sideIndex(firstLocal)]; s.list.Valid() {
		w.paintPaneDetails(canvas, s, firstLocal)
	}
	if s := &w.ui.panes[sideIndex(!firstLocal)]; s.list.Valid() {
		w.paintPaneDetails(canvas, s, !firstLocal)
	}
	w.paintPaneHeaderOverlays(canvas, true)
	w.paintQueue(canvas, w.ui.queue, w.ui.bounds)
	if w.drag.active {
		w.paintDrag(canvas)
	} else if w.foreign.active {
		w.paintForeignDrag(canvas)
	}
	w.notices.paintAt(canvas, theme, gfx.Rect{Width: size.Width, Height: size.Height}, w.owner.toastPlacement.position())
	w.ui.tooltip.Paint(canvas, theme, gfx.Rect{Width: size.Width, Height: size.Height}, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
	if !w.pendingFocus.IsZero() {
		canvas.RequestFocus(w.pendingFocus)
		w.pendingFocus = gfx.ID{}
	}
}

// paintPaneHeaderOverlays refreshes each pane's column header geometry and
// paints column resize dividers (when dividers is true) and reorder feedback.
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
		if dividers && w.owner.sftpColumnResizeAvailable() {
			w.paintColumnDividers(canvas, side, rect)
		}
		w.paintColumnReorder(canvas, side)
	}
}

// The window's body is a padded column: the panes take what is left, the transfer
// queue keeps a share at the bottom when it has entries, and the status line
// closes it. The main-window tab lays the same parts out at absolute rectangles,
// so both read the same metrics.
const (
	sftpWindowPad          = float32(12)
	sftpWindowGap          = float32(8)
	sftpWindowStatusHeight = float32(20)
)

// windowBodyBounds is the room below the window's titlebar strip: the bar takes
// standaloneTitlebarHeight, and everything the window shows is laid out inside it.
func (w *sftpWindow) windowBodyBounds() gfx.Rect {
	size := w.ui.size
	return gfx.Rect{Y: standaloneTitlebarHeight, Width: size.Width, Height: max(size.Height-standaloneTitlebarHeight, 0)}
}

// declareWindow declares the window's own chrome: its titlebar and, under it,
// the connecting state while there is no browser or else the two panes, the
// transfer queue and the status line.
func (w *sftpWindow) declareWindow() {
	ui.Column().Fill().Children(func() {
		declareWindowTitlebar(w.owner.pal, w.owner.messages.SFTPWindow.Title, w.session.Title+" · "+w.session.Address)
		w.declareWindowBody()
	})
}

// declareWindowBody declares what the window shows under its bar. The panes are
// keyed containers of this page, laid out at the split's panel rectangles below
// the bar exactly as the main-window tab lays them out in its own rectangle.
func (w *sftpWindow) declareWindowBody() {
	if w.view.worker == nil {
		w.ui.connect = sftpWindowConnectScratch{}
		w.declareConnecting()
		return
	}
	size := w.ui.size
	bounds := w.windowBodyBounds()
	queue := w.queueCount()
	body, queueRect, status := sftpTabPaneRects(bounds, queue, w.ui.queueConflicts)
	w.ui.body, w.ui.queue = body, queueRect
	firstLocal := w.owner.sftpWindowOrder == sftpLocalLeft
	ui.Column().Grow(1).Shrink(1).Children(func() {
		w.declarePanes(body, firstLocal, false)
		ui.Column().Absolute().
			Left(status.X - bounds.X).Top(status.Y - bounds.Y).Width(status.Width).Height(status.Height).
			Children(func() { w.declareStatusLine() })
	})
	if queue > 0 {
		w.declareQueue(queueRect, gfx.Rect{})
	}
	view := w.dialogView()
	if view.bookmark.open {
		w.placeBrowserFor(view).declareBookmarkDialog()
	}
	if view.dialog != sftpDialogNone {
		w.owner.declareSFTPDialog(gfx.Rect{Width: size.Width, Height: size.Height}, view)
	}
	w.owner.declareSFTPFileProperties(gfx.Rect{Width: size.Width, Height: size.Height}, &w.fileProperties)
	w.declareConfirmations()
	w.declarePlacesMenu()
	w.declareWindowMenu()
	w.declareHeaderMenus(&w.ui.headerAnchor)
}

// sftpWindowSplitExtent is the room ui.Splitter's divider takes between the panes.
// The page declares it one pixel thick, as the painted separator was; the panes
// are worked out before the layout so a first paint knows the room it has.
const sftpWindowSplitExtent = float32(1)

// paneSplitWidth is the width the first pane takes in a body of the given width.
// The share the divider keeps is used while it has one, so a window resize keeps
// the proportion; otherwise the position in pixels is kept inside the limits.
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

// declarePanes declares the two panes and the splitter between them as a row.
func (w *sftpWindow) declarePanes(body gfx.Rect, firstLocal bool, parts bool) {
	w.owner.measureSFTPColumnText(ui.Canvas())
	width := w.paneSplitWidth(body.Width)
	w.ui.split.Pos = width
	secondWidth := max(body.Width-width-sftpWindowSplitExtent, 0)
	ui.Column().Height(body.Height + 2*sftpWindowPad).Shrink(0).Pad(sftpWindowPad).Children(func() {
		ui.Row().Grow(1).Shrink(1).Children(func() {
			w.declarePaneSide(gfx.Rect{Width: width, Height: body.Height}, firstLocal, parts)
			ui.Splitter(&w.ui.split).SplitterThickness(sftpWindowSplitExtent).Mins(220, 220).Label(w.owner.messages.SFTPWindow.Title).
				Hit(hitSFTPWindowSplit, w.owner.messages.SFTPWindow.Title)
			w.declarePaneSide(gfx.Rect{Width: secondWidth, Height: body.Height}, !firstLocal, parts)
		})
	})
}

// declareConfirmations declares the window's alert dialogs: the question before a
// close with transfers running, and the choice an external edit of an open file
// raises. They are page dialogs, so their buttons are the application's identities.
func (w *sftpWindow) declareConfirmations() {
	m := w.owner.messages
	if view := w.conflictView(); view != nil {
		w.owner.declareTransferConflict(view)
	}
	if w.closeConfirm {
		dialog := ui.Dialog(ui.DialogSpec{
			Title: m.SFTPWindow.CloseTitle, Description: w.closeDescription(), Width: 512,
			Layer: dialogLayer + 1, Scope: dialogScope, CloseID: hitSFTPWindowCloseCancel,
			InitialFocusID: hitSFTPWindowCloseCancel, NoClose: true,
		})
		dialog.Footer(func() {
			w.owner.dialogActionFooter(components.ButtonAction{ID: hitSFTPWindowCloseCancel, Label: m.Cancel, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitSFTPWindowCloseConfirm, Label: m.SFTPWindow.CloseTransfers, Variant: components.ButtonDanger},
			)
		})
	}
	if w.sudoSFTPOpen && !w.closeConfirm {
		w.owner.declareStyledSudoDialogActions(&w.sudoSFTP, w.submitSudoSFTP, w.cancelSudoSFTP)
	}
	if w.externalConflict != 0 && !w.closeConfirm && !w.sudoSFTPOpen && !w.anyDialog() {
		if edit := w.owner.editByID(w.externalConflict); edit != nil {
			tools := m.Tools
			dialog := ui.Dialog(ui.DialogSpec{
				Title: tools.ExtEditConflictTitle, Description: fmt.Sprintf(tools.ExtEditConflictDescriptionFmt, edit.name), Width: 512,
				Layer: dialogLayer + 1, Scope: dialogScope, CloseID: hitSFTPWindowExternalKeep,
				InitialFocusID: hitSFTPWindowExternalKeep, NoClose: true,
			})
			dialog.Footer(func() {
				w.owner.dialogActionFooter(components.ButtonAction{ID: hitSFTPWindowExternalKeep, Label: m.Cancel, Variant: components.ButtonDefault},
					components.ButtonAction{ID: hitSFTPWindowExternalReplace, Label: tools.ExtEditReplace, Variant: components.ButtonDanger},
				)
			})
		}
	}
}

// declarePaneSide declares one pane as a keyed container of the window page and
// keeps the room its declaration leaves for the details the page does not paint.
// The pane is laid out by the row at the width it was given, so its declaration
// reads the room from there.
func (w *sftpWindow) declarePaneSide(bounds gfx.Rect, local bool, part bool) {
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	side := sideIndex(local)
	s := &w.ui.panes[side]
	*s = sftpWindowScratch{local: local, bounds: bounds}
	if part {
		name := fileTabRemotePart
		if local {
			name = fileTabLocalPart
		}
		ui.Part(name)
	}
	ui.KeyInt(side)
	ui.Column().Width(bounds.Width).Height(bounds.Height).Shrink(0).
		Children(func() {
			content := w.declareSideTabStrip(local, bounds)
			s.bounds = content
			w.declarePane(s)
		})
}

// declareStatusLine declares what the window says under the panes: the roots a
// browse-synchronized pair shows, else its status, error or hint.
func (w *sftpWindow) declareStatusLine() {
	m := w.owner.messages
	theme := w.owner.Theme()
	view := w.statusView()
	if view == nil {
		// A window being torn down may already be without a view; there is
		// then no status left to report.
		view = w.view
	}
	if view == nil {
		return
	}
	status := view.status
	// A remote deletion runs beside the window's other work; while nothing
	// else holds the remote side, the status line is the deletion's.
	deleting := view.deletingRemote() && !view.busy
	if deleting {
		status = w.owner.sftpDeleteStatus(view)
	}
	if view.errorText != "" {
		status = view.errorText
	}
	if !w.connected() {
		if w.ownsConnection && w.session.reconnectPending {
			status = w.owner.reconnectStatusText(ui.Canvas(), &w.session)
		} else if w.connecting() {
			status = fmt.Sprintf(m.SFTPWindow.ConnectingFmt, w.session.Title)
		} else {
			status = m.SFTPWindow.Disconnected
		}
	}
	if status == "" {
		if w.browse.enabled {
			status = w.browseDescription()
		} else {
			status = m.SFTPWindow.DragHint
		}
	}
	// The deletion's own cancel: it stops the deletion and leaves the
	// transfers and listings on the connection alone.
	cancelDelete := func() {
		if !view.deletingRemote() {
			return
		}
		if ui.Button(m.SFTPCancelTransfer).XSmall().Ghost().Shrink(0).Clicked() {
			w.owner.cancelSFTPDelete(view)
			w.invalidate()
		}
	}
	if w.browse.enabled {
		ui.Row().Height(sftpWindowStatusHeight).Gap(6).Items(ui.Center).Children(func() {
			if w.view.busy || w.view.localBusy || view.busy || deleting {
				ui.Spinner().Size(16, 16).Shrink(0)
			}
			ui.Icon(lucideIcons[iconSFTPBrowseSync]).Size(14, 14).Color(w.owner.pal.success)
			ui.Text(m.SFTPWindow.BrowseRootLabel).FontSize(theme.Metrics.FontSizeS).Color(theme.Foreground)
			ui.Text(w.browse.roots[0]).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
			ui.Icon(lucideIcons[iconForward]).Size(12, 12).Color(theme.MutedForeground)
			ui.Text(w.browse.roots[1]).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
			if status != "" && status != w.browseDescription() {
				ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1)
			}
			cancelDelete()
			w.owner.declareSFTPCompression(view)
		})
		return
	}
	ui.Row().Height(sftpWindowStatusHeight).Gap(6).Items(ui.Center).Children(func() {
		if w.view.busy || w.view.localBusy || view.busy || deleting {
			ui.Spinner().Size(16, 16).Shrink(0)
		}
		ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Grow(1).LineHeight(sftpWindowStatusHeight)
		cancelDelete()
		w.owner.declareSFTPCompression(view)
	})
}

func (w *sftpWindow) canTransfer(local bool) bool {
	remote, view := w.paneRemote(local), w.paneView(local)
	if w.view.worker == nil && w.left.view == nil && w.right.view == nil ||
		w.navigationBusy() || w.anyBookmarkOpen() || w.fileProperties.open || view.dialog != sftpDialogNone || w.closeConfirm || w.sudoSFTPOpen || w.externalConflict != 0 || view.path == "" {
		return false
	}
	// The local disk's folder matters only while that pane is the local side;
	// a remote left pane never shows it.
	if !remote && w.view.lfolder.path == "" {
		return false
	}
	if remote && (view.worker == nil || !w.paneConnected(local)) {
		return false
	}
	return w.selection(local).count > 0
}

// paintPaneDetails paints what a pane's view lays out but does not paint itself:
// the icon buttons, the path and filter, the directory tree, the list's scroll
// bar and the empty message. It runs after the view's elements, with the room the
// declaration kept in s.
func (w *sftpWindow) paintPaneDetails(canvas *gfx.Canvas, s *sftpWindowScratch, local bool) {
	side := sideIndex(local)
	remote, view := w.paneRemote(local), w.paneView(local)
	folder := w.folder(local)
	theme, m := w.owner.Theme(), w.owner.messages
	view.places.anchors[side] = s.address.Rect()
	if path := s.address.Rect(); path.Width > 0 {
		s.addressWidth = path.Width
	}
	listBounds := s.list.Rect()
	w.ui.list[side] = listBounds
	if !s.treeSet {
		w.directoryTree[side].visible = w.directoryTree[side].visible[:0]
		w.directoryTree[side].bounds = gfx.Rect{}
		w.directoryTree[side].scrollOffset = 0
	} else {
		tree := &w.directoryTree[side]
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
		if w.ui.offset[side] != w.ui.offsetSynced[side] {
			// The model (history restore, a filter, a sort, a test) asked for an
			// offset by writing it; hand it to the List.
			area.ScrollTo(w.ui.offset[side])
		}
		folder.listScroll = area
		folder.scrollOffset = area.Offset
		folder.scrollX = area.OffsetX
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
		Y:      listBounds.Y + sftpMarqueeGutter,
		Width:  max(listBounds.Width-catalogBarGutter-2*sftpMarqueeGutter, 0),
		Height: viewportHeight,
	}
	if len(folder.rows) == 0 {
		label := m.SFTPEmpty
		if folder.filterInputEditor().String() != "" {
			label = fmt.Sprintf(m.Tools.FilesFilterCountFmt, 0, sftpVisibleRowCount(folder))
		}
		if !remote && folder.coverageEmpty != "" {
			label = folder.coverageEmpty
		}
		if remote && view.busy {
			label = m.SFTPLoading
		}
		canvas.LabelCenter(label, listBounds, gfx.TextStyle{Size: theme.Metrics.FontSizeM, Color: theme.MutedForeground})
	}
	if w.marquee.folder == folder {
		w.marquee.paintBand(canvas, listBounds, w.owner.pal.accent)
	}
}

// declareSudoToggle declares the remote pane's sudo toggle as a page control. It is
// a two-state button: the window's click handler flips the browser's sudo mode under
// the identity it has always had.
func (w *sftpWindow) declareSudoToggle() ui.Box {
	theme, m := w.owner.Theme(), w.owner.messages
	label := m.SFTPModeToggle
	toggle := ui.ToggleBase(w.owner.pageFlag(w.view.sudo), label).
		Hit(hitSFTPWindowSudoMode, label).Width(64).Height(28).Shrink(0).
		PadX(8).Gap(4).Items(ui.Center).Radius(theme.Metrics.RadiusControl).Border(1, theme.Input)
	if w.view.sudo {
		toggle = toggle.Background(theme.Accent).Border(1, theme.Primary)
	}
	toggle.Children(func() {
		ui.Text(label).FontSize(theme.Metrics.FontSizeS).Color(theme.Foreground).Ellipsis()
	})
	return toggle
}

// sftpWindowTabStripHeight is the row above the two panes that holds the local
// tab chips and the new-tab button. The window and the main-window tab both lay
// it out, so they share the room it takes from the body.
const sftpWindowTabStripHeight = float32(32)

// declareSideTabStrip lays a pane's reserved 本机 chip, the synced workspace
// chips and the new-tab button above that pane. It returns the rectangle left
// for the pane's own content.
func (w *sftpWindow) declareSideTabStrip(local bool, bounds gfx.Rect) gfx.Rect {
	state := w.owner
	side := sideIndex(local)
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	if local && w.left.view == nil {
		w.syncLocalWorkspaceTabs(state.workspaceTabs)
	}
	w.syncPaneWorkspaceTabs(local, state.workspaceTabs)
	w.ui.workspaceTabs[side] = w.ui.workspaceTabs[side][:0]
	canvas := ui.Canvas()
	widths := make([]float32, len(state.workspaceTabs))
	content, activeIndex := float32(0), -1
	for index, workspace := range state.workspaceTabs {
		widths[index] = horizontalTabContentWidth(canvas, state.tabLabel(workspace), "", workspace.Locked, true, barTabMax)
		content += widths[index] + barGap
		if w.paneTabActive(local, workspace.ID) {
			activeIndex = index
		}
	}
	localWidth := horizontalTabContentWidth(canvas, state.messages.SFTPWindow.Local, "", false, true, barTabMax)
	inner := max(bounds.Width-2*sftpWindowPad, 0)
	available := max(inner-localWidth-28-2*barGap, 1)
	scroll := w.ui.tabScroll[side].layoutIndex(gfx.Rect{Width: available}, content, len(state.workspaceTabs), activeIndex, barTabMax, barTabMax, widths)
	strip := ui.Row().Height(sftpWindowTabStripHeight).PadX(sftpWindowPad).Items(ui.Center).Gap(barGap)
	w.ui.tabStrip[side] = strip
	strip.Children(func() {
		w.declareTabChip(local, layoutcore.WorkspaceInfo{}, true, 0, 0)
		viewport := ui.Row().Grow(1).Basis(0).Shrink(1).Clip().Items(ui.Center)
		w.ui.tabViewport[side] = viewport
		viewport.Children(func() {
			for index, workspace := range state.workspaceTabs {
				left := float32(0)
				if index == 0 {
					left = -scroll
				}
				w.declareTabChip(local, workspace, false, left, barGap)
			}
		})
		w.owner.declareIconButton(hitSFTPWindowNewTab[side], iconPlus, state.messages.LabelNewTab, false, iconButtonQuiet).Size(28, 28)
	})
	return gfx.Rect{
		X:      bounds.X,
		Y:      bounds.Y + sftpWindowTabStripHeight + sftpWindowGap,
		Width:  bounds.Width,
		Height: max(bounds.Height-sftpWindowTabStripHeight-sftpWindowGap, 0),
	}
}

// paneTabActive reports whether a pane's strip shows a workspace chip as chosen.
func (w *sftpWindow) paneTabActive(local bool, id layoutcore.WorkspaceID) bool {
	pane := w.paneState(local)
	if pane.view != nil {
		return pane.remoteTab == id
	}
	return !local && pane.own && w.ownWorkspace != 0 && w.ownWorkspace == id
}

// declareTabChip declares one chip in a pane's strip. reserved is the 本机 chip:
// it has no host badge or status light and selects that pane's local state.
func (w *sftpWindow) declareTabChip(local bool, workspace layoutcore.WorkspaceInfo, reserved bool, left, right float32) {
	state := w.owner
	side := sideIndex(local)
	var (
		id     gfx.ID
		label  string
		active bool
	)
	if reserved {
		id, label, active = hitSFTPWindowLocalTab[side], state.messages.SFTPWindow.Local, !w.paneRemote(local)
	} else {
		id = sftpWindowWorkspaceTabs[side].At(int(workspace.ID))
		label = state.tabLabel(workspace)
		active = w.paneTabActive(local, workspace.ID)
	}
	disabled := reserved && w.paneTabDisabled(local)
	hovered := ui.Canvas().Hovered() == id && !disabled
	foreground, fill := state.pal.muted, state.pal.tab
	switch {
	case disabled:
		foreground = state.pal.faint
	case active:
		fill, foreground = state.pal.tabActive, state.pal.text
	case hovered:
		fill, foreground = state.pal.tabHover, state.pal.text
	}
	color := ""
	if !reserved {
		color = state.tabColor(workspace)
	}
	base := fill
	fill = tabFill(state.pal, fill, color, active)
	edge := tabBorderColor(state.pal, color, active)
	entry := barTab{
		workspace: workspace, id: id, label: label, foreground: foreground,
		base: base, tint: color, background: fill,
	}
	width := horizontalTabContentWidth(ui.Canvas(), label, "", workspace.Locked, true, barTabMax)
	hint := label
	if !reserved {
		hint = state.workspaceTabHint(workspace, label)
	}
	entry.box = ui.Row().Size(width, barTabHeight).Shrink(0).
		MarginSides(0, right, 0, left).
		PadSides(0, 8, 0, 4).Items(ui.Center).Radius(radius.item).Border(1, edge).Background(fill)
	if !disabled {
		entry.box = entry.box.HitWith(id, label, gfx.HitOptions{Role: gfx.RoleTab, Selected: active, Hint: hint})
	}
	entry.box.Children(func() {
		if !reserved {
			entry.badge = ui.Slot().Size(20, 20).MarginSides(0, 7, 0, 0)
		}
		entry.title = ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(20).Ellipsis().Grow(1).Basis(0)
		if workspace.Locked {
			ui.Icon(lucideIcons[iconLock]).Size(13, 13).Shrink(0).MarginSides(0, 0, 0, 5).Color(foreground)
		}
		if !reserved {
			entry.light = ui.Slot().Size(9, 20).MarginSides(0, 0, 0, 7)
		}
	})
	w.ui.workspaceTabs[side] = append(w.ui.workspaceTabs[side], entry)
}

// paintWindowTabStrip fills the badge and light slots the page left empty. It
// clips to the scrolling viewport so off-screen chips stay hidden.
func (w *sftpWindow) paintWindowTabStrip(canvas *gfx.Canvas) {
	for side := range w.ui.tabStrip {
		strip := &w.ui.tabStrip[side]
		if !strip.Valid() {
			continue
		}
		clip := w.ui.tabViewport[side].Rect()
		if clip.Width <= 0 || clip.Height <= 0 {
			clip = strip.Rect()
		}
		w.ui.tabScroll[side].area = clip
		canvas.Clip(clip)
		for index := range w.ui.workspaceTabs[side] {
			tab := &w.ui.workspaceTabs[side][index]
			session := w.owner.tabSession(tab.workspace)
			if session == nil {
				continue
			}
			w.owner.paintTabBadge(canvas, session, tab.badge.Rect(), tab.background)
			kind, dot := w.owner.sessionLight(session)
			light := tab.light.Rect()
			paintLight(canvas, light.X+light.Width/2, light.Y+light.Height/2, kind, dot, tab.background)
		}
		canvas.Unclip()
	}
}

// declarePane declares one side of the window: its title and actions, the path,
// the filter, the column headers and the room the list takes. Its slots go into
// the side's own scratch, so the details painted after the page read the right
// side even when the panes swap places.
func (w *sftpWindow) declarePane(s *sftpWindowScratch) {
	local := s.local
	remote, view := w.paneRemote(local), w.paneView(local)
	// Only the owning pane checks focus. The other pane may be declared
	// after the editor requested focus but before the frame applies it.
	if edit := view.rename; edit != nil && edit.local == local {
		blocked := w.localListBlocked() || remote && !w.paneConnected(local)
		view.reconcileSFTPRename(ui.Canvas(), blocked)
	}
	side := sideIndex(local)
	folder := w.folder(local)
	theme, m := w.owner.Theme(), w.owner.messages
	bounds := s.bounds
	compact := bounds.Height < 230
	contentWidth := max(bounds.Width-16, 0)
	treeWidth, showTree := directoryTreePaneWidths(contentWidth)
	showTree = showTree && w.directoryTree[sideIndex(local)].enabled
	listWidth := contentWidth - 4
	if showTree {
		listWidth = max(listWidth-treeWidth-directoryTreeGap, 0)
	}
	viewportRowWidth := max(listWidth-catalogBarGutter-2*sftpMarqueeGutter, 0)

	columnAreaWidth := max(viewportRowWidth-16, 0)
	columns := w.owner.sftpColumnMetrics(columnAreaWidth, sftpColumnNameGap)
	if !w.owner.sftpColumnResizeAvailable() {
		size, modified := float32(62), w.dateWidth(bounds.Width)
		if w.owner.sftpColumns.enabled(sftpColumnSize) {
			columns[sftpColumnName] += columns[sftpColumnSize] - size
			columns[sftpColumnSize] = size
		}
		if w.owner.sftpColumns.enabled(sftpColumnModified) {
			columns[sftpColumnName] += columns[sftpColumnModified] - modified
			columns[sftpColumnModified] = modified
		}
		if columnAreaWidth > 0 && columns[sftpColumnName] < sftpColumnMinName {
			columns[sftpColumnName] = sftpColumnMinName
		}
	}
	if w.ui.columnFitPending[side] {
		fit := w.owner.sftpColumnFitWidth(folder, ui.Canvas(), w.ui.columnFitDivider[side])
		columns = w.owner.applySFTPColumnFit(columns, w.ui.columnFitDivider[side], fit)
		w.ui.columnFitPending[side] = false
	}
	w.ui.columnWidths[side] = columns
	contentRowWidth := max(viewportRowWidth, w.owner.sftpColumnTotalWidth(columns, sftpColumnNameGap)+16)
	overflowX := contentRowWidth > viewportRowWidth
	maxScrollX := float32(0)
	if overflowX {
		maxScrollX = contentRowWidth - viewportRowWidth
	}
	s.scrollX = snapSFTPScroll(min(max(folder.scrollX, 0), maxScrollX))
	icon := func(id gfx.ID, glyph uint8, hint string, disabled bool, style iconButtonStyle) {
		s.buttons[s.buttonCount] = sftpIconButton{box: w.owner.declareIconButton(id, glyph, hint, disabled, style).Size(28, 28), id: id}
		s.buttonCount++
	}
	ui.Column().Fill().Pad(8).Gap(6).Children(func() {
		ui.Row().Height(28).Gap(4).Items(ui.Center).Children(func() {
			title := m.SFTPWindow.Remote
			if !remote {
				title = m.SFTPWindow.Local
			}
			ui.Text(title).Bold().Color(theme.Foreground).Ellipsis().Grow(1)

			if !local && w.right.view == nil && sudoSFTPAvailable(&w.session, w.view) {
				s.sudoMode = w.declareSudoToggle()
			}
			treeHint := m.SFTPWindow.ShowDirectoryTree
			if w.directoryTree[sideIndex(local)].enabled {
				treeHint = m.SFTPWindow.HideDirectoryTree
			}
			treeDisabled := directoryTreeToggleDisabled(w.directoryTree[sideIndex(local)].enabled, max(bounds.Width-16, 0))
			if treeDisabled {
				treeHint = m.SFTPWindow.DirectoryTreeNeedsWidth
			}
			treeStyle := iconButtonQuiet
			if w.directoryTree[sideIndex(local)].enabled {
				treeStyle = iconButtonActive
			}
			icon(sftpWindowTreeToggle[sideIndex(local)], iconDirectoryTree, treeHint, treeDisabled, treeStyle)
			if !local && remote && bounds.Width >= sftpPaneTransferWidth {
				icon(hitSFTPWindowUpload, iconSFTPUpload, m.SFTPWindow.Upload, !w.canTransfer(true), iconButtonQuiet)
				icon(hitSFTPWindowDownload, iconDownload, m.SFTPWindow.Download, !w.canTransfer(false), iconButtonQuiet)
			}
			if !remote || bounds.Width >= sftpPaneNavigationWidth {
				icon(sftpWindowUp[sideIndex(local)], iconSFTPUp, m.SFTPUp, w.upDisabled(local), iconButtonQuiet)
				icon(sftpWindowRefresh[sideIndex(local)], iconRefresh, m.SFTPRefresh, w.refreshDisabled(local), iconButtonQuiet)
			}
			hiddenStyle := iconButtonQuiet
			if folder.showHidden {
				hiddenStyle = iconButtonActive
			}
			icon(sftpWindowHidden[sideIndex(local)], iconEye, m.Tools.FilesShowHidden, false, hiddenStyle)
			if local {
				hint := m.SFTPWindow.BrowseSync
				if w.browse.enabled {
					hint = w.browseDescription()
				}
				browseStyle := iconButtonQuiet
				if w.browse.enabled {
					browseStyle = iconButtonActive
				}
				icon(hitSFTPBrowseSync, iconSFTPBrowseSync, hint, !w.browse.enabled && (w.navigationBusy() || !w.connected()), browseStyle)
			}
			icon(sftpWindowMore[sideIndex(local)], iconEllipsis, m.Tools.FilesMore, false, iconButtonQuiet)
		})
		ui.Row().Height(32).Gap(2).Items(ui.Center).Children(func() {
			if folder.pathEditing && !w.owner.sftpPathInput && ui.Canvas().Focused() != sftpWindowPath[side] {
				folder.pathEditing = false
				folder.resetPathInput()
			}
			// The path collapses against the room the crumbs actually get: the
			// pane's padding, the two side buttons and the row's gaps, as the
			// painted slot was measured.
			addressWidth := max(bounds.Width-2*8-2*sftpButton-2*2, 80)
			if s.addressWidth > 0 {
				addressWidth = s.addressWidth
			}
			s.address = w.owner.declareSFTPAddress(folder, sftpWindowPath[side], sftpWindowPathEdit[side], sftpWindowBreadcrumbs[side], addressWidth, remote && view.busy, folder.displayFilename(folder.path)).Height(32).Grow(1)
			// The places menu and the favorite star belong to one pane each: the
			// right pane's server and the left pane's local side. Two panes on the
			// same kind must not name their controls alike.
			if remote && !local {
				star, hint := uint8(iconStar), m.SFTPWindow.FavoriteAdd
				if w.directoryFavorite(local) {
					star, hint = iconStarSolid, m.SFTPWindow.FavoriteEdit
				}
				icon(hitSFTPBookmarkList, iconChevronDown, m.SFTPWindow.DirectoryFavorites, false, iconButtonQuiet)
				// A favorite with a server folder is kept for its connection, which a
				// host that was never saved cannot be identified by. A pane borrowing
				// another server keeps it for that server's connection.
				session := w.paneSession(local)
				icon(hitSFTPBookmarkToggle, star, hint, folder.path == "" || view.busy || !w.paneConnected(local) || session == nil || session.host.CatalogID == "", iconButtonQuiet)
			}
			if !remote && local {
				star, hint := uint8(iconStar), m.SFTPWindow.FavoriteAdd
				if w.directoryFavorite(local) {
					star, hint = iconStarSolid, m.SFTPWindow.FavoriteRemove
				}
				icon(hitSFTPLocalPlaces, iconChevronDown, m.SFTPWindow.LocalPlaces, false, iconButtonQuiet)
				icon(hitSFTPLocalStar, star, hint, folder.path == "" || w.pendingLocal != "", iconButtonQuiet)
			}
		})
		if folder.filterOpen {
			filter := w.owner.declareSFTPFilterField(folder, sftpWindowFilter[side], func() {
				w.clickFilterControl(sftpWindowFilterClear[side])
			})
			s.filter = filter.Height(32).Shrink(0)
			if filter.Changed() {
				w.applyFolderFilter(local)
			}
		}
		if !remote {
			w.owner.declareLocalCoverage(folder, hitSFTPWindowCoverage)
		}
		s.header = ui.Row().Width(viewportRowWidth).Height(20).Clip()
		headerInset := sftpMarqueeGutter
		if showTree {
			headerInset += treeWidth + directoryTreeGap
		}
		s.header.MarginSides(0, 0, 0, headerInset)
		var columnDrag *sftpColumnHeaderDrag
		if w.owner.sftpColumnReorderAvailable() {
			columnDrag = w.ensureColumnDrag(side)
			s.header = s.header.
				HitWith(sftpWindowColumnHeader[side], m.Tools.FilesColumns, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
				HitOutset(24, 16, 24, 16).
				DropTarget(&columnDrag.state, columnDrag.accept, columnDrag.drop)
		}
		s.header.Children(func() {
			ui.Row().Width(contentRowWidth).Height(20).Gap(sftpColumnNameGap).PadX(8).Items(ui.Center).Absolute().Top(0).Left(-s.scrollX).Children(func() {
				for _, entry := range w.owner.sftpColumns.entries {
					if !entry.Enabled {
						continue
					}
					column, label := int(entry.Key), w.owner.sftpColumnHeaderLabel(entry.Key)
					if w.ui.sort[side].column == column {
						if w.ui.sort[side].descending {
							label += " ↓"
						} else {
							label += " ↑"
						}
					}
					id := sftpWindowSortHits[side].At(column)
					box := ui.Text(label).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().Shrink(0).HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton})
					box.Width(columns[entry.Key])
					if entry.Key != sftpColumnName && entry.Key != sftpColumnModified {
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
		ui.Row().Grow(1).HitWith(sftpWindowList[sideIndex(local)], m.SFTPFiles, gfx.HitOptions{Role: gfx.RoleGroup}).Children(func() {
			if showTree {
				s.tree = w.declareDirectoryTreePane(side, treeWidth)
				s.treeSet = s.tree.Valid()
				ui.Slot().Width(directoryTreeGap)
			}
			// The frame around the rows, as the panel has always drawn it: the
			// List sits two pixels in so its rows and scrollbar stay clear of
			// the rounded edge.
			frame := ui.Column().Grow(1).Pad(1).Background(theme.Background).Radius(cornerPx(6)).Border(1, theme.Border.Mix(theme.MutedForeground, .4))
			frame.Children(func() {
				folder.prepareSFTPList()
				folder.seedSFTPListChoice()
				bottomPad := float32(0)
				if overflowX {
					bottomPad = catalogBarGutter
				}
				s.list = ui.List(&folder.list, len(folder.rows), func(row ui.ListRow) {
					w.declareListRow(row, side, bounds.Width, contentRowWidth, columns)
				}).Grow(1).Sideways().MinContentWidth(contentRowWidth).PadSides(sftpMarqueeGutter, catalogBarGutter+sftpMarqueeGutter, bottomPad+sftpMarqueeGutter, sftpMarqueeGutter).Label(m.SFTPFiles).AlwaysScrollbars().ScrollbarSize(catalogBarGutter).ScrollbarLabels(m.SFTPFiles, "")
				folder.seedSFTPListCurrent()
				if folder.list.Changed() {
					folder.takeSFTPListChoice()
					w.selectionChanged(local)
				}
				// Enter on a row opens it. The window page's List owns the
				// key now, so the submit is where the window learns of it; the
				// window's own key handler still takes Enter first only when
				// the List has not been painted yet.
				if row, submitted := folder.list.Submitted(); submitted && !w.listBlocked() {
					w.openEntry(local, row)
				}
			})
		})
		selection := w.selection(local)
		count := selection.count
		// An `ls`-derived listing counts approximately, so it says so.
		format := m.SFTPItemsFmt
		if remote && view.approximate {
			format = m.SCPItemsFmt
		}
		status := fmt.Sprintf(format, len(folder.rows))
		if folder.filterInputEditor().String() != "" {
			status = fmt.Sprintf(m.Tools.FilesFilterCountFmt, len(folder.rows), sftpVisibleRowCount(folder))
			if remote && view.approximate {
				status += " · " + fmt.Sprintf(m.SCPItemsFmt, len(folder.rows))
			}
		}
		if count > 0 {
			status += " · " + fmt.Sprintf(m.SFTPWindow.SelectedFmt, count)
		}
		if !compact {
			ui.Text(status).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().LineHeight(20)
		}
		if !compact {
			ui.Row().Height(28).Gap(2).Items(ui.Center).Children(func() {
				if count == 0 {
					return
				}
				protected := view.compressionProtectsSelection(local)
				for _, action := range w.selectionActions(local) {
					style := iconButtonQuiet
					// One remote deletion at a time: the next waits for it.
					deleteWaits := false
					if sftpWindowActionIDs[action.index] == hitSFTPDelete {
						style = iconButtonDanger
						deleteWaits = remote && view.deletingRemote()
					}
					blocked := view.archiveBlocksAction(sftpWindowActionIDs[action.index], protected)
					if remote && sftpWindowActionIDs[action.index] == hitSFTPEditExternal {
						blocked = blocked || !w.owner.externalEditReady()
					}
					icon(sftpWindowActions[sideIndex(local)].At(action.index), action.glyph, action.label, w.browse.pending != nil || remote && view.busy || !remote && view.localBusy || remote && !w.paneConnected(local) || deleteWaits || blocked, style)
				}
			})
			if bounds.Height >= 320 {
				if count == 1 {
					ui.Text(w.owner.sftpDetailsLine(view, folder.rows[selection.index].entry)).FontSize(metrics.FontSizeS).Color(theme.MutedForeground).Ellipsis().LineHeight(18)
				} else {
					ui.Slot().Height(18)
				}
			}
		}
	})
	// The page needs the popup anchors before it paints, so they are taken here
	// rather than after the page has been laid out.
	for _, button := range s.buttons[:s.buttonCount] {
		switch button.id {
		case sftpWindowMore[side]:
			w.ui.headerAnchor[side] = button.box
		case hitSFTPBookmarkList, hitSFTPLocalPlaces:
			w.ui.placesAnchor[side] = button.box
		}
	}
}

// declareListRow declares one entry as a List row: its type icon, its name,
// and, when the columns are on, its size and modification time. A selected row
// is tinted, the pointer lightens one, and the keyboard's row is ringed. The
// List owns the choice and the hover identity; the window only reads them.
func (w *sftpWindow) declareListRow(row ui.ListRow, side int, paneWidth, rowWidth float32, columns sftpColumnMetrics) {
	folder := w.folder(side == 0)
	if row.Index < 0 || row.Index >= len(folder.rows) {
		return
	}
	if folder.listRowsScope != row.ID.Scope() {
		folder.listRowsScope = row.ID.Scope()
	}
	sftpWindowListRows[side] = row.ID.Scope()
	entry := &folder.rows[row.Index]

	pal := w.owner.pal
	background := pal.workspace
	if row.Selected() {
		background = pal.accentSoft
	} else if ui.Canvas().Hovered() == row.ID {
		background = pal.surfaceHot
	}
	// The name says what the mode says about the file; a broken link says
	// something more urgent than either tone.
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
		if !w.owner.declareSFTPRename(w.paneView(side == 0), row.ID, entry.entry, side == 0) {
			name := ui.Text(entry.filenameLabel()).Color(color).Ellipsis().Grow(1)
			// The row spends its padding, the icon and the gaps before the name text;
			// a name wider than what is left is the one the tooltip is for.
			available := columns[sftpColumnName] - sftpColumnIconWidth - sftpColumnNameGap
			if available > 0 && ui.Canvas().TextWidth(entry.filenameLabel(), metrics.FontSizeM) > available {
				name = name.HitWith(row.ID, entry.filenameLabel(), gfx.HitOptions{Hint: entry.filenameLabel(), SkipFocus: true})
			}
		}
		for _, column := range w.owner.sftpColumns.entries[1:] {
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
			cell := ui.Text(text).FontSize(metrics.FontSizeS).Color(pal.muted).Width(columns[column.Key]).Ellipsis().Shrink(0)
			if column.Key != sftpColumnModified {
				cell.TextEnd()
			}
		}
	})
}

// dateWidth is the modification-time column for a list that has only one fixed
// column. It keeps the room-based default as a floor and follows the measured
// date, so a larger interface text size cannot cut the time off.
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

// windowMenuRows is the file list's right-click menu as page menu rows. The
// actions keep the identities the window's click handler dispatches.
func (w *sftpWindow) windowMenuRows() menuRows {
	local := w.activeLocal
	session := w.paneSession(local)
	if session == nil {
		session = &w.session
	}
	remote, view := w.paneRemote(local), w.paneView(local)
	rows := w.owner.sftpMenuRows(session, view)
	if view != w.view || !remote {
		// Sudo switches the window's own connection, so only the window's own
		// server pane offers it: a borrowed pane and this computer's folder
		// share the window's view, and the toolbar shows the switch on the
		// window's own right pane only.
		rows.drop(hitSFTPMenuSudo)
	}
	protected := view.compressionProtectsSelection(local)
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
		if action == hitSFTPCopyName {
			item.ID = hitSFTPWindowMenuCopyName
			continue
		}
		if action == hitSFTPCopyPath {
			item.ID = hitSFTPWindowMenuCopy
			continue
		}
		if index := sftpWindowActionIndex(action); index >= 0 {
			item.ID = sftpWindowMenuActions.At(index)
			busy := w.browse.pending != nil || !remote && w.pendingLocal != "" || !remote && w.view.localBusy || remote && (view.busy || !w.paneConnected(local))
			if action == hitSFTPReveal || action == hitSFTPOpenFolder {
				item.Disabled = item.Disabled || busy || w.owner.revealBusy
			} else if action != hitSFTPProperties {
				item.Disabled = busy || view.archiveBlocksAction(action, protected)
				if action == hitSFTPEditExternal && remote {
					item.Disabled = item.Disabled || !w.owner.externalEditReady()
				}
			}
		}
	}
	return rows
}

// declarePlacesMenu declares the places menu under the trigger that opened it,
// on the side that did.
func (w *sftpWindow) declarePlacesMenu() {
	view := w.placesView()
	if view == nil {
		return
	}
	side := sideIndex(view.places.local)
	if !w.ui.placesAnchor[side].Valid() {
		return
	}
	// The menu hangs off the chevron at the pane's right end and never grows
	// wider than its pane, so it stays over the side whose favorites it lists.
	most := min(sftpPlacesMenuWidth, w.ui.panes[side].bounds.Width)
	w.placeBrowserFor(view).declareDirectoryPlaces(w.ui.placesAnchor[side], ui.End, most)
}

// declareWindowMenu declares the file list's right-click menu, open at the point
// the press named.
func (w *sftpWindow) declareWindowMenu() {
	if !w.ui.menuOpen {
		return
	}
	rows := w.windowMenuRows()
	w.owner.declareRowsMenu(&w.ui.menuOpen, w.ui.menuAt, hitSFTPWindowMenuDismiss, &rows, func(id gfx.ID) { w.clickFileMenuAction(id) })
}

func (w *sftpWindow) paintDrag(canvas *gfx.Canvas) {
	local, target, row, valid := w.dropTarget(w.drag.at.X, w.drag.at.Y, w.drag.fromLeft)
	if valid {
		bounds := w.ui.list[sideIndex(local)]
		if row >= 0 {
			bounds.Y = w.ui.listRows[sideIndex(local)].Y + float32(row)*sftpRowHeight - w.ui.offset[sideIndex(local)]
			bounds.Height = sftpRowHeight
		}
		canvas.Clip(w.ui.list[sideIndex(local)])
		defer canvas.Unclip()
		// The hint follows the two folders' kinds, not the panes' sides: a
		// borrowed pane can put a server on the left and this computer on the
		// right, and a drop between two servers is a copy.
		label, glyph := w.owner.messages.SFTPWindow.DropDownloadHint, uint8(iconDownload)
		switch {
		case !w.paneRemote(w.drag.fromLeft):
			label, glyph = w.owner.messages.SFTPWindow.DropUploadHint, iconSFTPUpload
		case w.paneRemote(local):
			label, glyph = w.owner.messages.SFTPWindow.DropCopyHint, iconCopy
		}
		w.owner.paintSFTPTransferDrop(canvas, bounds, label, target, glyph)
		return
	}
	move := w.sameSideMoveTarget(w.drag.at.X, w.drag.at.Y)
	switch move.kind {
	case sftpMoveTargetRow, sftpMoveTargetTree:
		canvas.Clip(move.clip)
		w.owner.paintSFTPTransferDrop(canvas, move.rect, w.owner.messages.SFTPWindow.DropMoveHint, move.dir, iconFolderOpen)
		canvas.Unclip()
	case sftpMoveTargetCrumb:
		paintSFTPBreadcrumbDropHighlight(canvas, move.rect, w.pal)
	}
	if !w.drag.outside && len(w.drag.entries) > 0 {
		paintSFTPDragBadge(canvas, w.drag.at, w.drag.entries, w.pal)
	}
}

// paintForeignDrag paints the pane another window's file drag would land in.
func (w *sftpWindow) paintForeignDrag(canvas *gfx.Canvas) {
	side := sideIndex(w.foreign.left)
	if w.ui.list[side].Width <= 0 {
		return
	}
	bounds := w.ui.list[side]
	if w.foreign.row >= 0 {
		bounds.Y = w.ui.listRows[side].Y + float32(w.foreign.row)*sftpRowHeight - w.ui.offset[side]
		bounds.Height = sftpRowHeight
	}
	label, glyph := w.owner.messages.SFTPWindow.DropUploadHint, uint8(iconSFTPUpload)
	switch {
	case !w.foreign.fromLocal && !w.paneRemote(w.foreign.left):
		label, glyph = w.owner.messages.SFTPWindow.DropDownloadHint, iconDownload
	case !w.foreign.fromLocal && w.paneRemote(w.foreign.left):
		label, glyph = w.owner.messages.SFTPWindow.DropCopyHint, iconCopy
	}
	canvas.Clip(w.ui.list[side])
	defer canvas.Unclip()
	w.owner.paintSFTPTransferDrop(canvas, bounds, label, w.foreign.target, glyph)
}
