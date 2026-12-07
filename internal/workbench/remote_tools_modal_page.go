package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
)

const remoteToolsModalWidth = float32(940)

// smallDialogFooterAdjust is how much shorter a dialog's footer is when its
// buttons are Small: components.Dialog's FitBody then fits a body four pixels
// lower than its default footer does. The detail dialogs sized their old
// bodies with ButtonSizeSmall, so the page's fixed height keeps it.
func smallDialogFooterAdjust(theme gfx.Theme) float32 {
	height := theme.Metrics.ControlHeight
	return max(height, 20) - max(height-4, 20)
}

// declareRemoteToolsModal declares the in-window remote tools surface as a
// dialog of the workbench page: its tabs, search, refresh controls, tables,
// status and actions are page elements, and its menus and details dialogs are
// overlays of the same page.
func (state *State) declareRemoteToolsModal(c ui.C) {
	if state.modal != modalRemoteTools {
		return
	}
	if _, ok := state.remoteSession(); !ok {
		state.closeRemoteToolsSurface()
		return
	}
	state.ensureRemoteToolsModalControls()
	state.remote.ctx = c
	m, theme := state.messages.Tools, state.Theme()
	tableHeight := components.TableHeaderHeight(theme) + float32(remoteDefaultVisibleRows)*components.TableRowHeight(theme)
	// The toolbar, the table with its margin, and the status line: the table
	// then shows whole rows and no sliver of the next.
	bodyHeight := remoteToolbarHeight + remoteToolsTableMargin + tableHeight + remoteToolsStatusHeight
	viewport := dialogViewport(c)
	height := dialogContentHeight(c.Canvas(), theme, viewport, remoteToolsModalWidth, "", bodyHeight)
	// The header's title keeps the dialog named for assistive technology; the
	// tools window names itself in the native titlebar instead.
	dialog := ui.Dialog(c, ui.DialogSpec{
		Title: m.RemoteTitle, Width: remoteToolsModalWidth, Height: height,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitRemoteDismiss, CloseID: hitRemoteClose,
		InitialFocusID: hitRemoteSearch,
	})
	dialog.Body(state.remote.body)
	dialog.Footer(state.remote.footer)
	if dialog.Dismissed() {
		c.After(func() { state.closeRemoteToolsSurface() })
	}
	// The details are dialogs of the same page, above the tools surface.
	state.declareRemoteProcessDetailsDialog(c, state.remote.detailsAct)
	state.declareRemoteContainerDetailsDialog(c)
}

// ensureRemoteToolsModalControls makes the controls' handlers once, not in each
// paint: a method value made in a paint allocates.
func (state *State) ensureRemoteToolsModalControls() {
	view := &state.remote
	if view.refreshHandlers.Pointer != nil {
		return
	}
	state.ensureRemoteTableHooks()
	view.refreshHandlers = ui.Handlers{
		Role: gfx.RoleButton, Key: state.remoteRefreshControlKey, Pointer: state.remoteRefreshControlPointer,
	}
	view.autoHandlers = ui.Handlers{
		Role: gfx.RoleButton, Key: state.remoteAutoControlKey, Pointer: state.remoteAutoControlPointer,
	}
	view.tabLabel = state.remoteTabLabel
	view.autoMenu = state.declareRemoteAutoMenu
	view.autoDraw = state.drawRemoteAutoControl
	view.body = func() { state.declareRemoteToolsBody(view.ctx) }
	view.footer = func() { state.declareRemoteToolActions(view.ctx) }
	view.detailsAct = state.clickRemoteTools
	view.processMenu = func(menu *ui.MenuItems) {
		after := func(fn func()) { view.ctx.After(fn) }
		state.declareRemoteProcessMenuItems(menu, after, state.clickRemoteTools)
	}
	view.containerMenu = func(menu *ui.MenuItems) {
		after := func(fn func()) { view.ctx.After(fn) }
		state.declareRemoteContainerMenuItems(menu, after, state.clickRemoteTools)
	}
}

// declareRemoteToolsBody declares the tools dialog's body: the toolbar, the
// table of the tab the paint started with, and the status line under it.
func (state *State) declareRemoteToolsBody(c ui.C) {
	view := &state.remote
	tab := view.tab
	ui.Container(c).Fill().Children(func() {
		state.declareRemoteToolsToolbar(c)
		state.declareRemoteTable(c)
		state.declareRemoteToolsStatus(c, tab)
	})
}

// declareRemoteToolsToolbar declares the line every tab shares: the tab strip,
// the search field and the refresh controls. A body too narrow for all three
// puts the search field and the refresh controls on a line under the tabs.
func (state *State) declareRemoteToolsToolbar(c ui.C) {
	view := &state.remote
	tab := view.tab
	ui.Column(c).Shrink(0).Gap(8).From(ui.Width(remoteToolsInlineToolbarWidth), func(b ui.Box) { b.Row().Gap(remoteToolsToolbarGap) }).Children(func() {
		ui.Row(c).Height(remoteToolbarHeight).Grow(1).Shrink(1).Children(func() {
			state.declareRemoteTabStrip(c, tab, view.tabLabel)
		})
		ui.Row(c).Height(remoteToolbarHeight).Shrink(0).Items(ui.Center).Gap(remoteToolsToolbarGap).Children(func() {
			state.declareRemoteToolsSearch(c)
			ui.Spacer(c)
			state.declareRemoteRefreshControls(c)
		})
	})
}

// declareRemoteTabStrip declares the tab strip. A click on another tab writes
// it while the strip is declared, so the body laid out from the old one is what
// the rest of this paint shows.
func (state *State) declareRemoteTabStrip(c ui.C, tab remoteTab, label func(remoteTab) string) {
	view := &state.remote
	strip := ui.Tabs(c, &view.tab, remoteTabChoices[:], label).Line().
		Width(remoteTabStripWidth).Height(remoteToolbarHeight).Shrink(0)
	if index, clicked := strip.TabClicked(); clicked && remoteTabChoices[index] != tab {
		state.applyRemoteTab()
	}
}

// declareRemoteToolsSearch declares the search field of the active tab. The
// field keeps its own draft per tab, and the count beside the snapshot's time
// says how many of its entries the query keeps.
func (state *State) declareRemoteToolsSearch(c ui.C) {
	m, view := state.messages.Tools, &state.remote
	search := &view.searches[view.tab]
	if !search.fieldBound {
		search.field.Bind(search.queryEditor())
		search.fieldBound = true
	}
	query := search.queryEditor().String()
	field := ui.TextField(c, &search.field, m.RemoteSearch, m.RemoteSearchPlaceholder, ui.WithID(hitRemoteSearch)).
		Height(32).Width(remoteSearchWidth).Grow(1).Shrink(1).Icon(lucideIcons[iconSearch]).NavigationKeys()
	if query != "" {
		field = field.Action(lucideIcons[iconClose], m.RemoteSearchClear)
	}
	if field.Changed() {
		view.resetScroll = true
		state.rebuildRemoteRows()
	}
	if field.ActionClicked() {
		state.clearRemoteSearch()
	}
}

// declareRemoteRefreshControls declares the manual refresh button, its
// auto-refresh menu and the sudo command switch.
func (state *State) declareRemoteRefreshControls(c ui.C) {
	m, view := state.messages.Tools, &state.remote
	refresh := ui.Button(c, m.RemoteRefresh).Icon(lucideIcons[iconRefresh]).IconOnly().Ghost().
		Size(40, remoteToolbarHeight).Shrink(0).Disabled(view.loading)
	if refresh.Clicked() {
		c.After(state.refreshRemoteToolsExplicit)
	}
	auto := ui.Control(c, state.remoteAutoAccessibleLabel(), &view.autoHandlers).
		Size(134, remoteToolbarHeight).Shrink(0).MarginLeft(8).Draw(view.autoDraw)
	ui.Menu(c, auto, &view.auto.open, view.autoMenu)
	if session, ok := state.remoteSession(); ok && commandSystem(session) != sshconn.SystemWindows && !session.isLocal() {
		label := state.messages.SudoCommandsEnable
		if session.sudoCommands {
			label = state.messages.SudoCommandsDisable
		}
		if ui.Button(c, label).Icon(lucideIcons[iconLock]).IconOnly().Ghost().
			Size(28, remoteToolbarHeight).Shrink(0).Clicked() {
			c.After(func() { state.toggleSudoCommands(session, true) })
		}
	}
}

// declareRemoteTable declares the selected snapshot as the page's sortable
// header and List. The list takes the row selection, the wheel and the row's
// context menu, and paints only the rows on screen.
func (state *State) declareRemoteTable(c ui.C) {
	view, theme := &state.remote, state.Theme()
	padding := theme.Metrics.PadSurface + theme.Metrics.GapItem
	width := max(min(remoteToolsModalWidth, dialogViewport(c).Width-32), 0)
	fallback := width - 2*padding - remoteToolsTableMargin - 2
	view.ctx = c
	state.declareRemoteToolsTable(c, view.tab, fallback)
}

// declareRemoteToolsStatus declares the line under the table: what the last
// read or action did on the left, and on the right how many entries the
// snapshot holds, or how many of them the query keeps, and when it was read.
func (state *State) declareRemoteToolsStatus(c ui.C, tab remoteTab) {
	pal, view := state.pal, &state.remote
	status := view.status
	missingDocker := view.noDocker && tab != remoteProcesses && view.collectedAt.IsZero()
	if view.loading && len(view.rows) == 0 && !missingDocker {
		status = ""
	}
	if missingDocker && !view.loading || state.remoteStatusInPlaceholder(tab) {
		status = ""
	}
	color := pal.muted
	if view.failed {
		color = pal.danger
	}
	summary := view.searchSummary
	ui.Row(c).Height(remoteToolsStatusHeight).Shrink(0).Items(ui.Center).Gap(12).MarginSides(6, 0, 0, 0).Children(func() {
		ui.Text(c, status).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).
			Height(24).Ellipsis().Grow(1)
		ui.Text(c, summary).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).
			Height(24).Shrink(0).Ellipsis().
			HitWith(hitRemoteSearchScope, summary, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: summary})
		if view.snapshotStatus != "" {
			ui.Text(c, view.snapshotStatus).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).
				Color(pal.muted).Height(24).Shrink(1).Ellipsis().
				HitWith(hitRemoteSnapshotStatus, view.snapshotStatus, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: view.searchSummary})
		}
	})
}

// declareRemoteToolActions declares the footer's action buttons.
func (state *State) declareRemoteToolActions(c ui.C) {
	actions, count := state.remoteToolActions()
	for index := 0; index < count; index++ {
		action := actions[index]
		button := ui.Button(c, action.Label).Shrink(0)
		button = button.Variant(remoteToolsVariant(action.Variant))
		if action.Disabled {
			button = button.Disabled(true)
		}
		if button.Clicked() {
			id := action.ID
			c.After(func() { state.clickRemoteTools(id) })
		}
	}
}

// objectTableSchema is the Docker table's columns and headings by tab. It
// fills the view's own column storage, so a paint neither allocates the schema
// nor loses it before the rows are declared.
func (state *State) objectTableSchema(tab remoteTab, width float32) ([]components.TableColumn, []string) {
	m, view := state.messages.Tools, &state.remote
	switch tab {
	case remoteCompose:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColStatus, m.RemoteColConfig}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true}, {muted: true}}
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 220}, {Width: 200}, {Width: 0}}
		return view.processColumns[:3], view.columns[:3]
	case remoteImages:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColID, m.RemoteColSize, m.RemoteColCreated}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true, mono: true}, {}, {muted: true}}
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 470}, {Width: 150}, {Width: 100, Alignment: components.TableAlignRight}, {Width: 0}}
		return view.processColumns[:4], view.columns[:4]
	case remoteVolumes:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColDriver, m.RemoteColScope}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true}, {muted: true}}
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 470}, {Width: 150}, {Width: 0}}
		return view.processColumns[:3], view.columns[:3]
	case remoteNetworks:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColSubnet, m.RemoteColID, m.RemoteColDriver, m.RemoteColScope}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true}, {muted: true, mono: true}, {muted: true}, {muted: true}}
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 260}, {Width: 200}, {Width: 150}, {Width: 120}, {Width: 0}}
		return view.processColumns[:5], view.columns[:5]
	default:
		// Docker's CPU and memory figures sit beside the image, as they do in
		// docker stats. The name and the image are the values long enough to
		// want the room a wide table leaves over; the status column keeps a
		// width of its own, as its localized values are short.
		view.columns = [remoteMaxColumns]string{
			m.RemoteColName, m.RemoteColImage, m.RemoteColCPU, m.RemoteColContainerMemory,
			m.RemoteColState, m.RemoteColID, m.RemoteColStatus,
		}
		view.processColumns = [remoteMaxColumns]components.TableColumn{
			{Width: remoteContainerNameWidth}, {Width: remoteContainerImageWidth},
			{Width: remoteContainerCPUWidth, Alignment: components.TableAlignRight},
			{Width: remoteContainerMemoryWidth, Alignment: components.TableAlignRight},
			{Width: remoteContainerStateWidth}, {Width: remoteContainerIDWidth}, {Width: 0},
		}
		// The CPU figure is set in the fixed-pitch face, so the decimal points
		// of a column of them line up.
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{
			{},
			{muted: true},
			{mono: true},
			{kind: remoteCellMemory},
			{kind: remoteCellState},
			{muted: true, mono: true},
			{muted: true},
		}
		fixed := remoteContainerNameWidth + remoteContainerImageWidth + remoteContainerCPUWidth +
			remoteContainerMemoryWidth + remoteContainerStateWidth + remoteContainerIDWidth
		if width < fixed+remoteContainerStatusWidth {
			scale := min(max(width-remoteContainerStatusWidth, 1)/fixed, 1)
			for index := range view.processColumns[:6] {
				view.processColumns[index].Width *= scale
			}
		} else {
			spare := width - fixed - remoteContainerStatusWidth
			// The name comes first for enough to hold a long one, then the
			// image takes what it can use, and the name what is left.
			spare = stretchRemoteTableColumn(&view.processColumns[0], spare, remoteContainerNameWidth)
			spare = stretchRemoteTableColumn(&view.processColumns[1], spare, remoteContainerImageStretch)
			stretchRemoteTableColumn(&view.processColumns[0], spare, remoteContainerNameStretch)
		}
		return view.processColumns[:7], view.columns[:7]
	}
}

// stretchRemoteTableColumn gives a column as much of the room a wide table
// has to spare as it can use, and returns what is left for the next one.
func stretchRemoteTableColumn(column *components.TableColumn, spare, most float32) float32 {
	gain := min(spare, most)
	column.Width += gain
	return spare - gain
}

// remoteToolsVariant is the look of a remote tool's action: a destructive one
// is an outline in the danger ink rather than a filled button, and every other
// keeps its own, so the tool's actions read as one quiet row.
func remoteToolsVariant(variant components.ButtonVariant) components.ButtonVariant {
	if variant == components.ButtonDestructive {
		return components.ButtonDestructiveOutline
	}
	return variant
}
