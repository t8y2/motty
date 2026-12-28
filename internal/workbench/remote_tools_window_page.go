package workbench

import (
	"fmt"
	"sync/atomic"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/i18n"
	"motty/internal/sshconn"
)

// remoteToolsWindowPageSeq names each tools window's page root: every window
// declares its controls in the one identity tree, so two windows may never name
// their controls alike.
var remoteToolsWindowPageSeq atomic.Uint32

const (
	remoteToolsContentPad   = float32(16)
	remoteToolsActionGap    = float32(8)
	remoteToolsStatusHeight = float32(30)
	remoteToolsFooterMargin = float32(12)
	remoteToolsToolbarGap   = float32(12)
	remoteToolsTableMargin  = float32(4)
)

func (w *remoteToolsWindow) pageRoot() string {
	if w.root == "" {
		w.root = fmt.Sprintf("remote-tools-window-%d", remoteToolsWindowPageSeq.Add(1))
	}
	return w.root
}

// ensurePresentationCallbacks binds the stable UI callbacks shared between
// standalone window rendering and main-window tab rendering.
func (w *remoteToolsWindow) ensurePresentationCallbacks() {
	if w.refreshDraw != nil {
		return
	}
	w.refreshHandlers = ui.Handlers{Role: gfx.RoleButton, Key: w.ui.remoteRefreshControlKey, Pointer: w.ui.remoteRefreshControlPointer}
	w.autoHandlers = ui.Handlers{Role: gfx.RoleButton, Key: w.ui.remoteAutoControlKey, Pointer: w.ui.remoteAutoControlPointer}
	w.ui.remote.processMenu = w.declareProcessMenu
	w.ui.remote.containerMenu = w.declareContainerMenu
	w.footerFlow.gap = remoteToolsActionGap
	w.refreshDraw = w.ui.drawRemoteRefreshControl
	w.autoDraw = w.ui.drawRemoteAutoControl
}

// windowPage is the page the tools window declares its chrome and dialogs in.
func (w *remoteToolsWindow) windowPage() *ui.Page {
	w.ensurePresentationCallbacks()
	if w.page == nil {
		w.page = ui.NewPage(ui.PageConfig{
			Tree: &tree, Root: w.pageRoot(), Theme: &w.ui.theme, EditMenu: &w.owner.editMenu, View: w.declareWindow,
		})
	}
	return w.page
}

// syncWindow takes the owning workbench's presenters, since a tool window is a
// presentation of the same source and follows its language and appearance.
func (w *remoteToolsWindow) syncWindow() {
	w.ui.language, w.ui.messages = w.owner.language, w.owner.messages
	w.ui.appearance, w.ui.pal, w.ui.theme = w.owner.appearance, w.owner.pal, w.owner.theme
	w.ui.shortcuts = w.owner.shortcuts
}

// paint draws the window through its page.
func (w *remoteToolsWindow) paint(canvas *gfx.Canvas, size gfx.Size) {
	if w.closed {
		return
	}
	defer pushDialogPaintState(w.owner)()
	defer canvas.SetReduceMotion(w.owner.beginInterfacePaint(canvas))
	w.syncWindow()
	w.ui.viewport = gfx.Size{Width: size.Width, Height: size.Height}
	w.windowPage().Draw(canvas, gfx.Rect{Width: size.Width, Height: size.Height}, w.declareWindow)
}

// declareWindow is the window's page: its 1:1 prototype titlebar, primary tab
// bar, secondary search/filter strip, rich table, context-aware footer/batch
// bar, and modal overlays.
func (w *remoteToolsWindow) declareWindow() {
	m, pal := w.ui.messages.Tools, w.ui.pal
	bounds := ui.PageBounds()
	size := gfx.Size{Width: bounds.Width, Height: bounds.Height}
	w.ui.viewport = gfx.Size{Width: size.Width, Height: size.Height}
	ui.Column().Fill().Children(func() {
		// The titlebar paints rp.shell itself; body ground starts below it.
		w.declarePrototypeTitlebar()
		// One body ground below the titlebar; full-width bars and table surfaces
		// pass it through rather than painting another layer over it.
		ui.Column().Grow(1).FillWidth().Background(pal.workspace).Children(func() {
			tab := w.declarePrototypePrimaryToolbar()
			w.declarePrototypeSecondaryBar(tab)
			w.declareTable(tab)
			w.declarePrototypeFooterBar(tab)
			// Dialogs are overlays of this page: they take no room in the column.
			w.declareProcessDetails(m)
			w.declareContainerDetails(m)
			w.ui.declareRemoteDiskUsageDialog()
			w.ui.declareRemoteComposeConfigDialog()
			w.ui.declareRemoteImageHistoryDialog()
			w.declareFormDialog()
			w.declareSudoDialog()
		})
	})
}

func (w *remoteToolsWindow) declareBodyContent() {
	tab := w.declarePrototypePrimaryToolbar()
	w.declarePrototypeSecondaryBar(tab)
	w.declareTable(tab)
	w.declarePrototypeFooterBar(tab)
}

func (w *remoteToolsWindow) declareBodyOverlays() {
	m := w.ui.messages.Tools
	// Dialogs are overlays of the current page: they take no room in the column.
	w.declareProcessDetails(m)
	w.declareContainerDetails(m)
	w.ui.declareRemoteDiskUsageDialog()
	w.ui.declareRemoteComposeConfigDialog()
	w.ui.declareRemoteImageHistoryDialog()
	w.declareFormDialog()
	w.declareSudoDialog()
}

func (w *remoteToolsWindow) declareTitlebar() {
	declareWindowTitlebar(w.ui.pal, w.windowTitle(), w.session.Title+" · "+w.session.Address)
}

// declareToolbar declares the mode's primary navigation (pure container tabs in
// Containers mode; host/container process scope switch in Processes mode),
// alongside disk cleanup, refresh, auto-refresh, and sudo.
func (w *remoteToolsWindow) declareToolbar() remoteTab {
	view := &w.ui.remote
	m := w.ui.messages.Tools
	tab := view.tab
	ui.Column().Shrink(0).Gap(8).From(ui.Width(remoteToolsInlineToolbarWidth), func(b ui.Box) { b.Row().Gap(remoteToolsToolbarGap) }).Children(func() {
		ui.Row().Height(remoteToolbarHeight).Grow(1).Shrink(1).Items(ui.Center).Gap(8).Children(func() {
			if w.mode == remoteModeProcesses {
				if view.hasContainerEngine {
					if ui.Choice(&view.processScope, remoteProcessScopeChoices[:], w.ui.remoteProcessScopeLabel).Width(360).Shrink(1).FillHeight().Changed() {
						view.resetScroll = true
						w.ui.rebuildRemoteRows()
					}
				} else {
					ui.Text(m.RemoteProcessesTitle).FontSize(w.ui.Theme().Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(w.ui.pal.text)
				}
			} else {
				if ui.Choice(&view.tab, w.ui.containerTabs(), w.ui.remoteTabLabel).Width(520).Shrink(1).FillHeight().Changed() {
					w.ui.applyRemoteTab()
				}
			}
		})
		ui.Row().Height(remoteToolbarHeight).Shrink(0).Items(ui.Center).Gap(6).Children(func() {
			ui.Spacer()
			if w.mode == remoteModeContainers && !w.ui.remoteCRI() {
				if ui.Button(m.RemoteDiskUsage).Icon(lucideIcons[iconHardDrive]).Outline().Small().Shrink(0).
					Disabled(view.noDocker && view.collectedAt.IsZero()).Clicked() {
					ui.After(func() { w.act(hitRemoteDiskUsage) })
				}
			}
			w.declareRefreshControls()
			w.declareSudo()
		})
	})
	return tab
}

func (w *remoteToolsWindow) declareFilterBar(tab remoteTab) {
	w.ui.declareRemoteFilterBar(tab, w.act)
}

func (w *remoteToolsWindow) declareRefreshControls() {
	ui.Control(w.ui.messages.Tools.RemoteRefresh, &w.refreshHandlers).
		Size(36, 30).Shrink(0).Tooltip(w.ui.messages.Tools.RemoteRefresh).Draw(w.refreshDraw)
	autoLabel := w.ui.remoteAutoAccessibleLabel()
	auto := ui.Control(autoLabel, &w.autoHandlers).
		Size(max(130, w.ui.remoteAutoWidth()), 30).Shrink(0).MarginLeft(4).Draw(w.autoDraw)
	if !w.ui.remote.auto.open {
		auto.Tooltip(autoLabel)
	}
	ui.Menu(auto, &w.ui.remote.auto.open, w.ui.declareRemoteAutoMenu)
}

func (w *remoteToolsWindow) declareSudo() {
	session := &w.session
	if commandSystem(session) == sshconn.SystemWindows || session.isLocal() {
		return
	}
	label := w.ui.messages.SudoCommandsEnable
	if session.sudoCommands {
		label = w.ui.messages.SudoCommandsDisable
	}
	if ui.Button(label).Icon(lucideIcons[iconLock]).IconOnly().Ghost().Shrink(0).Clicked() {
		ui.After(func() { w.act(hitRemoteSudo) })
	}
}

// declareTable declares the table the current tab lists. The header is a page
// row of sortable cells and the rows are a page List: the list takes the row
// selection, the wheel and the row's context menu, and paints only the rows on
// screen.
func (w *remoteToolsWindow) declareTable(tab remoteTab) {

	w.ui.declareRemoteToolsTable(tab, max(w.ui.viewport.Width-26, 1))
}

// declareActions declares the footer's action buttons, wrapped into as many rows
// as their labels need.
func (w *remoteToolsWindow) declareActions() {
	actions, count := w.ui.remoteToolActions()
	ui.CustomLayout(&w.footerFlow).FillWidth().MarginTop(remoteToolsFooterMargin).Children(func() {
		for i := 0; i < count; i++ {
			action := actions[i]
			button := ui.Button(action.Label).Small().Shrink(0)
			button = remoteToolsButton(button, action.Variant)
			if action.Disabled {
				button = button.Disabled(true)
			}
			if button.Clicked() {
				ui.After(func() { w.act(action.ID) })
			}
		}
	})
}

// remoteToolsButtonFlow wraps the footer's buttons into lines, each as tall as
// its tallest button.
type remoteToolsButtonFlow struct {
	gap        float32
	line       []int
	lineHeight []float32
}

func (f *remoteToolsButtonFlow) MeasureWidth(*ui.LayoutContext) float32 { return 0 }

func (f *remoteToolsButtonFlow) PlaceWidth(ctx *ui.LayoutContext, bounds ui.Rect) {
	f.line = f.line[:0]
	line := 0
	x := bounds.X
	right := bounds.X + bounds.Width
	for i := 0; i < ctx.Count(); i++ {
		width := min(ctx.Width(i), bounds.Width)
		if x > bounds.X && x+width > right {
			x, line = bounds.X, line+1
		}
		f.line = append(f.line, line)
		ctx.SetWidth(i, width)
		ctx.SetX(i, x)
		x += width + f.gap
	}
}

func (f *remoteToolsButtonFlow) MeasureHeight(ctx *ui.LayoutContext) float32 {
	f.lineHeight = f.lineHeight[:0]
	for i := 0; i < ctx.Count(); i++ {
		line := f.lineAt(i)
		for len(f.lineHeight) <= line {
			f.lineHeight = append(f.lineHeight, 0)
		}
		f.lineHeight[line] = max(f.lineHeight[line], ctx.Height(i))
	}
	total := float32(0)
	for i, height := range f.lineHeight {
		if i > 0 {
			total += f.gap
		}
		total += height
	}
	return total
}

func (f *remoteToolsButtonFlow) PlaceHeight(ctx *ui.LayoutContext, bounds ui.Rect) {
	y := bounds.Y
	for line, height := range f.lineHeight {
		if line > 0 {
			y += f.gap
		}
		for i := 0; i < ctx.Count(); i++ {
			if f.lineAt(i) != line {
				continue
			}
			ctx.SetHeight(i, ctx.Height(i))
			ctx.SetY(i, y)
		}
		y += height
	}
}

func (f *remoteToolsButtonFlow) lineAt(i int) int {
	if i < 0 || i >= len(f.line) {
		return 0
	}
	return f.line[i]
}

// declareProcessMenu declares the process context menu: the row the table's
// control last selected, and the same actions the process buttons offer.
func (w *remoteToolsWindow) declareProcessMenu(menu *ui.MenuItems) {
	w.ui.declareRemoteProcessMenuItems(menu, ui.After, w.actRow)
}

func (w *remoteToolsWindow) declareContainerMenu(menu *ui.MenuItems) {
	w.ui.declareRemoteContainerMenuItems(menu, ui.After, w.actRow)
}

// declareProcessDetails declares the open process details as a dialog of the
// window's page.
func (w *remoteToolsWindow) declareProcessDetails(m i18n.ToolsMessages) {
	w.ui.declareRemoteProcessDetailsDialog(w.act)
}

// declareContainerDetails declares the open container details as a dialog of
// the window's page.
func (w *remoteToolsWindow) declareContainerDetails(m i18n.ToolsMessages) {
	w.ui.declareRemoteContainerDetailsDialog()
}

// declareFormDialog declares the open form dialog. Its fields and buttons are
// page controls; the editors they bind are the form's, which its action reads.
func (w *remoteToolsWindow) declareFormDialog() {
	if w.ui.modal != modalForm {
		return
	}
	form := &w.ui.form
	bodyHeight := form.bodyHeight(ui.PageTheme()) + w.ui.formProblemHeight(ui.Canvas(), form.formProblem())
	initial := hitFormSubmit
	if form.count > 0 {
		initial = hitFormFieldList.At(0)
	}
	// The form stands above a container or process details dialog it was opened
	// from, which takes dialogLayer + 2. Its own focus scope keeps clicks and
	// Tab from reaching the details dialog or the window controls beneath it.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: form.title, Description: form.description, Width: formWidth,
		Layer: dialogLayer + 4, Scope: formDialogScope, CloseID: hitFormClose, InitialFocusID: initial,
	})
	dialog.Body(func() {
		ui.Column().Height(bodyHeight).PadSides(4, 4, 0, 4).Children(func() {
			w.ui.declareFormFields()
			if form.dialogError != "" {
				ui.TextSelectionArea(&form.dialogErrorSelection).Children(func() {
					ui.Paragraph(form.dialogError, 0).FontSize(w.ui.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).
						Color(w.ui.pal.danger).LineHeight(formProblemLine).MarginSides(formProblemGap, 0, 0, 0)
				})
			} else if form.testNote != "" {
				ui.Paragraph(form.testNote, 0).FontSize(w.ui.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).
					Color(w.ui.pal.success).LineHeight(formProblemLine).MarginSides(formProblemGap, 0, 0, 0)
			}
		})
	})
	dialog.Footer(func() {
		if ui.Button(w.ui.messages.Cancel).Secondary().Small().Shrink(0).Clicked() {
			ui.After(func() { w.ui.clickForm(hitFormCancel) })
		}
		if form.test != nil {
			if ui.Button(w.ui.messages.Tools.SyncTest).Outline().Small().Shrink(0).
				Disabled(form.testRunning).Clicked() {
				ui.After(func() {
					if message := w.ui.startFormTest(); message != "" {
						w.ui.form.dialogError = message
					}
				})
			}
		}
		submit := ui.Button(form.submit).Primary().Small().Shrink(0)
		if form.danger {
			submit = submit.Danger()
		}
		if form.count == 0 {
			submit = submit.AutoFocus()
		}
		if submit.Clicked() {
			ui.After(w.ui.submitForm)
		}
	})
	if dialog.Dismissed() {
		ui.After(func() { w.ui.clickForm(hitFormCancel) })
	}
}

// declareSudoDialog declares the open sudo password dialog. Its field and
// buttons are page controls; the editor they bind is the one submit reads.
func (w *remoteToolsWindow) declareSudoDialog() {
	if w.ui.modal != modalSudoSFTP {
		return
	}
	w.ui.declareStyledSudoDialog(&w.ui.sudoSFTP)
}
