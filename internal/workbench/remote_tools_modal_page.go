package workbench

import (
	"fmt"

	"motty/internal/sshconn"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	remoteToolsModalWidth = float32(1060)
	remoteSearchHeight    = float32(40)
)

// smallDialogFooterAdjust is how much shorter a dialog's footer is when its
// buttons are Small: components.Dialog's FitBody then fits a body four pixels
// lower than its default footer does. The detail dialogs sized their old
// bodies with ButtonSizeSmall, so the page's fixed height keeps it.
func smallDialogFooterAdjust(theme gfx.Theme) float32 {
	height := theme.Metrics.ControlHeight
	return max(height, 20) - max(height-4, 20)
}

// remoteSurfaceBehindForm reports whether a details window the tools own is open
// under the form: the tools surface keeps those dialogs, so it is drawn as the
// backdrop of a form opened from one of them.
func (state *State) remoteSurfaceBehindForm() bool {
	if state.remoteWindow != nil {
		return false
	}
	details := &state.remote
	return details.containerDetails.open || details.processDetails.open && !details.processDetails.fromMonitor
}

// declareRemoteToolsOverDialog draws the tools surface below the open form, so a
// form that changes a container or a process is read against it.
func (state *State) declareRemoteToolsOverDialog() {
	if state.remoteSurfaceBehindForm() {
		state.declareRemoteToolsModal()
	}
}

// declareRemoteToolsModal declares the in-window remote tools surface as a
// dialog of the workbench page: its tabs, search, refresh controls, tables,
// status and actions are page elements, and its menus and details dialogs are
// overlays of the same page.
func (state *State) declareRemoteToolsModal() {
	if state.modal != modalRemoteTools && !(state.modal == modalForm && state.remoteSurfaceBehindForm()) {
		return
	}
	if _, ok := state.remoteSession(); !ok {
		state.closeRemoteToolsSurface()
		return
	}
	state.ensureRemoteToolsModalControls()

	m, theme := state.messages.Tools, state.Theme()
	tableHeight := components.TableHeaderHeight(theme) + float32(remoteDefaultVisibleRows)*components.TableRowHeight(theme)
	// The toolbar, the table with its margin, and the status line: the table
	// then shows whole rows and no sliver of the next.
	bodyHeight := remoteToolbarHeight + remoteToolsTableMargin + tableHeight + remoteToolsStatusHeight
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), theme, viewport, remoteToolsModalWidth, "", bodyHeight)
	title := m.RemoteContainersTitle
	if state.remote.mode == remoteModeProcesses {
		title = m.RemoteProcessesTitle
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: remoteToolsModalWidth, Height: height,
		Layer: dialogLayer, Scope: dialogScope,
		DismissID: hitRemoteDismiss, CloseID: hitRemoteClose,
		InitialFocusID: hitRemoteSearch,
	})
	dialog.Body(state.remote.body)
	dialog.Footer(state.remote.footer)
	if dialog.Dismissed() {
		ui.After(func() { state.closeRemoteToolsSurface() })
	}
	// The details are dialogs of the same page, above the tools surface.
	state.declareRemoteProcessDetailsDialog(state.remote.detailsAct)
	state.declareRemoteContainerDetailsDialog()
	state.declareRemoteDiskUsageDialog()
	state.declareRemoteComposeConfigDialog()
	state.declareRemoteImageHistoryDialog()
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
	view.processScopeLabel = state.remoteProcessScopeLabel
	view.containerFilterLbl = state.remoteContainerFilterLabel
	view.imageFilterLbl = state.remoteImageFilterLabel
	view.autoMenu = state.declareRemoteAutoMenu
	view.autoDraw = state.drawRemoteAutoControl
	// Viva's dialog footer has room for one line. Keep its final line in the
	// footer and let earlier lines take space from the flexible table above it.
	var actions [10]components.ButtonAction
	var first, count int
	view.body = func() {
		state.declareRemoteToolsBody()
		actions, count = state.remoteToolActions()
		first = state.declareRemoteActionOverflow(actions[:count])
	}
	view.footer = func() { state.declareRemoteToolActions(actions[first:count]) }
	view.detailsAct = state.clickRemoteTools
	view.processMenu = func(menu *ui.MenuItems) {
		after := func(fn func()) { ui.After(fn) }
		state.declareRemoteProcessMenuItems(menu, after, state.clickRemoteRowAction)
	}
	view.containerMenu = func(menu *ui.MenuItems) {
		after := func(fn func()) { ui.After(fn) }
		state.declareRemoteContainerMenuItems(menu, after, state.clickRemoteRowAction)
	}
}

func remoteChoiceWidth[T comparable](theme gfx.Theme, choices []T, label func(T) string, minimum float32) float32 {
	var options [len(containerTabChoices)]components.SegmentOption
	for i, choice := range choices {
		options[i].Label = label(choice)
	}
	return max(minimum, components.SegmentedControlWidth(ui.Canvas(), theme, options[:len(choices)]))
}

// declareRemoteToolsBody declares the tools dialog's body: the toolbar, the
// table of the tab the paint started with, and the status line under it.
func (state *State) declareRemoteToolsBody() {
	view := &state.remote
	m := state.messages.Tools
	tab := view.tab
	theme := state.Theme()
	ui.Container().Grow(1).Shrink(1).Children(func() {
		// The tabs and the refresh controls share a line once the dialog's body
		// is wide enough for both; a narrower body puts the controls on a line
		// of their own under the tabs.
		ui.Flow().Shrink(0).Gap(remoteToolsToolbarGap).LineGap(8).Children(func() {
			ui.Row().Height(remoteToolbarHeight).Shrink(1).Items(ui.Center).Children(func() {
				if view.mode == remoteModeProcesses {
					if view.hasContainerEngine {
						if ui.Choice(&view.processScope, remoteProcessScopeChoices[:], view.processScopeLabel).Width(360).Shrink(1).FillHeight().Changed() {
							view.resetScroll = true
							state.rebuildRemoteRows()
						}
					} else {
						ui.Text(m.RemoteProcessesTitle).FontSize(state.Theme().Metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text)
					}
				} else {
					tabs := state.containerTabs()
					width := remoteChoiceWidth(theme, tabs, view.tabLabel, 520)
					if ui.Choice(&view.tab, tabs, view.tabLabel).Width(width).Shrink(1).FillHeight().Changed() {
						state.applyRemoteTab()
					}
				}
			})
			ui.Flow().Grow(1).Justify(ui.End).Items(ui.Center).Gap(6).Children(func() {
				if view.mode == remoteModeContainers {
					state.declareRemoteContainerToolSelect()
				}
				if view.mode == remoteModeContainers && len(view.dockerContexts) > 1 {
					activeCtx := state.activeDockerContext()
					ctxTip := fmt.Sprintf(m.RemoteDockerContextFmt, activeCtx)
					ctxBtn := ui.Button(activeCtx).Icon(lucideIcons[iconHosts]).Outline().Small().Shrink(0).
						Disabled(view.loading).Tooltip(ctxTip).Hit(hitRemoteDockerContext, ctxTip)
					if ctxBtn.Clicked() {
						view.dockerContextMenuOpen = !view.dockerContextMenuOpen
					}
					ui.Menu(ctxBtn, &view.dockerContextMenuOpen, state.declareRemoteDockerContextMenu)
				}
				if view.mode == remoteModeContainers && !state.remoteCRI() {
					if ui.Button(m.RemoteDiskUsage).Icon(lucideIcons[iconHardDrive]).Outline().Small().Shrink(0).
						Disabled(view.noDocker && view.collectedAt.IsZero()).Clicked() {
						ui.After(func() { state.clickRemoteTools(hitRemoteDiskUsage) })
					}
				}
				state.declareRemoteRefreshControls()
			})
		})
		state.declareRemoteToolsSearch()
		state.declareRemoteFilterBar(tab, view.detailsAct)
		state.declareRemoteTable()
		state.declareRemoteToolsStatus(tab)
	})
}

// declareRemoteContainerToolSelect draws the toolbar's session runtime picker.
func (state *State) declareRemoteContainerToolSelect() {
	session, ok := state.remoteSession()
	if !ok {
		return
	}
	tool := containerToolForSession(session)
	label := func(tool string) string { return containerToolLabel(tool, state.messages.IconAuto) }
	selector := ui.Select(&tool, hostContainerTools(commandSystem(session)), label).
		Label(state.messages.Tools.RemoteContainerRuntime).Width(128).Height(remoteToolbarHeight).Shrink(0)
	if selector.Changed() {
		next := tool
		ui.After(func() { state.selectRemoteContainerTool(next) })
	}
}

func (state *State) remoteProcessScopeLabel(scope remoteProcessScope) string {
	m := state.messages.Tools
	switch scope {
	case processScopeHost:
		return m.RemoteProcessScopeHost
	case processScopeContainer:
		return m.RemoteProcessScopeContainer
	}
	return m.RemoteProcessScopeAll
}

func (state *State) remoteContainerFilterLabel(filter remoteContainerFilter) string {
	m := state.messages.Tools
	switch filter {
	case containerFilterRunning:
		return m.RemoteFilterRunning
	case containerFilterStopped:
		return m.RemoteFilterStopped
	}
	return m.RemoteFilterAll
}

func (state *State) remoteImageFilterLabel(filter remoteImageFilter) string {
	m := state.messages.Tools
	if filter == imageFilterDangling {
		return m.RemoteFilterDangling
	}
	return m.RemoteFilterAll
}

// declareRemoteFilterBar renders compact contextual filter pills and view
// toggles beneath the search box for Containers, Compose, and Images tabs.
func (state *State) declareRemoteFilterBar(tab remoteTab, act func(gfx.ID)) {
	view, m := &state.remote, state.messages.Tools
	switch tab {
	case remoteContainers:
		ui.Flow().MinHeight(30).Shrink(0).FillWidth().Items(ui.Center).Gap(8).MarginSides(4, 0, 2, 0).Children(func() {
			labelFn := view.containerFilterLbl
			if labelFn == nil {
				labelFn = state.remoteContainerFilterLabel
			}
			width := remoteChoiceWidth(state.Theme(), remoteContainerFilterChoices[:], labelFn, 240)
			if ui.Choice(&view.containerFilter, remoteContainerFilterChoices[:], labelFn).Width(width).Height(28).Shrink(1).Changed() {
				view.resetScroll = true
				state.rebuildRemoteRows()
			}
			ui.Spacer()
			if state.remoteCRI() {
				return
			}
			groupLabel := m.RemoteGroupByCompose
			if view.containerGroupMode {
				groupLabel = m.RemoteFlatList
			}
			if ui.Button(groupLabel).Outline().Small().Shrink(0).Clicked() {
				ui.After(func() {
					view.containerGroupMode = !view.containerGroupMode
					view.resetScroll = true
					state.rebuildRemoteRows()
				})
			}
		})
	case remoteCompose:
		ui.Row().Height(30).Shrink(0).FillWidth().Items(ui.Center).Gap(6).MarginSides(4, 0, 2, 0).Children(func() {
			ui.Spacer()
			if ui.Button(m.RemoteComposeExpandAll).Icon(lucideIcons[iconChevronsExpand]).IconOnly().Outline().Size(28, 28).Shrink(0).
				Tooltip(m.RemoteComposeExpandAll).Hit(hitRemoteComposeExpandAll, m.RemoteComposeExpandAll).Clicked() {
				ui.After(func() { act(hitRemoteComposeExpandAll) })
			}
			if ui.Button(m.RemoteComposeCollapseAll).Icon(lucideIcons[iconChevronsCollapse]).IconOnly().Outline().Size(28, 28).Shrink(0).
				Tooltip(m.RemoteComposeCollapseAll).Hit(hitRemoteComposeCollapseAll, m.RemoteComposeCollapseAll).Clicked() {
				ui.After(func() { act(hitRemoteComposeCollapseAll) })
			}
		})
	case remoteNetworks:
		ui.Row().Height(30).Shrink(0).FillWidth().Items(ui.Center).Gap(6).MarginSides(4, 0, 2, 0).Children(func() {
			ui.Spacer()
			state.declareRemoteGroupFoldButtons(hitRemoteGroupExpandAll, hitRemoteGroupCollapseAll, 28, act)
		})
	case remoteImages:
		ui.Flow().MinHeight(30).Shrink(0).FillWidth().Items(ui.Center).Gap(8).MarginSides(4, 0, 2, 0).Children(func() {
			labelFn := view.imageFilterLbl
			if labelFn == nil {
				labelFn = state.remoteImageFilterLabel
			}
			width := remoteChoiceWidth(state.Theme(), remoteImageFilterChoices[:], labelFn, 220)
			if ui.Choice(&view.imageFilter, remoteImageFilterChoices[:], labelFn).Width(width).Height(28).Shrink(1).Changed() {
				view.resetScroll = true
				state.rebuildRemoteRows()
			}
			ui.Spacer()
			state.declareRemoteGroupFoldButtons(hitRemoteGroupExpandAll, hitRemoteGroupCollapseAll, 28, act)
		})
	}
}

// declareRemoteGroupFoldButtons declares the two buttons that fold every
// resource on the tab open or shut, shared by the networks and images tabs.
func (state *State) declareRemoteGroupFoldButtons(expand, collapse gfx.ID, size float32, act func(gfx.ID)) {
	m := state.messages.Tools
	expandLabel, collapseLabel := m.RemoteNetworkExpandAll, m.RemoteNetworkCollapseAll
	if state.remote.tab == remoteImages {
		expandLabel, collapseLabel = m.RemoteImageExpandAll, m.RemoteImageCollapseAll
	}
	if ui.Button(expandLabel).Icon(lucideIcons[iconChevronsExpand]).IconOnly().Outline().Size(size, size).Shrink(0).
		Tooltip(expandLabel).Hit(expand, expandLabel).Clicked() {
		ui.After(func() { act(expand) })
	}
	if ui.Button(collapseLabel).Icon(lucideIcons[iconChevronsCollapse]).IconOnly().Outline().Size(size, size).Shrink(0).
		Tooltip(collapseLabel).Hit(collapse, collapseLabel).Clicked() {
		ui.After(func() { act(collapse) })
	}
}

// declareRemoteRefreshControls declares the manual refresh button, its
// auto-refresh menu and the sudo command switch.
func (state *State) declareRemoteRefreshControls() {
	m, view := state.messages.Tools, &state.remote
	refresh := ui.Button(m.RemoteRefresh).Icon(lucideIcons[iconRefresh]).IconOnly().Ghost().
		Size(40, remoteToolbarHeight).Shrink(0).Disabled(view.loading).Tooltip(m.RemoteRefresh)
	if refresh.Clicked() {
		ui.After(state.refreshRemoteToolsExplicit)
	}
	auto := ui.Control(state.remoteAutoAccessibleLabel(), &view.autoHandlers).
		Size(max(134, state.remoteAutoWidth()), remoteToolbarHeight).Shrink(0).MarginLeft(8).Draw(view.autoDraw)
	ui.Menu(auto, &view.auto.open, view.autoMenu)
	if session, ok := state.remoteSession(); ok && commandSystem(session) != sshconn.SystemWindows && !session.isLocal() {
		label := state.messages.SudoCommandsEnable
		if session.sudoCommands {
			label = state.messages.SudoCommandsDisable
		}
		if ui.Button(label).Icon(lucideIcons[iconLock]).IconOnly().Ghost().
			Size(28, remoteToolbarHeight).Shrink(0).Tooltip(label).Clicked() {
			ui.After(func() { state.toggleSudoCommands(session, true) })
		}
	}
}

// declareRemoteToolsSearch declares the search field of the active tab. The
// field keeps its own draft per tab, and the summary under it names the number
// of rows the query keeps.
func (state *State) declareRemoteToolsSearch() {
	m, view := state.messages.Tools, &state.remote
	search := &view.searches[view.tab]
	if !search.fieldBound {
		search.field.Bind(search.queryEditor())
		search.fieldBound = true
	}
	query := search.queryEditor().String()
	ui.Column().Height(remoteSearchHeight).Shrink(0).MarginSides(8, 0, 0, 0).Children(func() {
		field := ui.TextField(&search.field, m.RemoteSearch, m.RemoteSearchPlaceholder, ui.WithID(hitRemoteSearch)).
			Height(32).FillWidth().Shrink(0).Icon(lucideIcons[iconSearch]).NavigationKeys()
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
	})
}

// declareRemoteTable declares the selected snapshot as the page's sortable
// header and List. The list takes the row selection, the wheel and the row's
// context menu, and paints only the rows on screen.
func (state *State) declareRemoteTable() {
	view, theme := &state.remote, state.Theme()
	padding := theme.Metrics.PadSurface + theme.Metrics.GapItem
	width := max(min(remoteToolsModalWidth, dialogViewport().Width-32), 0)
	fallback := width - 2*padding - remoteToolsTableMargin - 2

	state.declareRemoteToolsTable(view.tab, fallback)
}

// declareRemoteToolsStatus declares the line under the table: what the last
// read or action did on the left, and on the right how many entries the
// snapshot holds, or how many of them the query keeps, and when it was read.
func (state *State) declareRemoteToolsStatus(tab remoteTab) {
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
	ui.Row().Height(remoteToolsStatusHeight).Shrink(0).Items(ui.Center).Gap(12).MarginSides(6, 0, 0, 0).Children(func() {
		ui.Text(status).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).
			Height(24).Ellipsis().Grow(1)
		ui.Text(summary).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).
			Height(24).Shrink(0).Ellipsis().
			HitWith(hitRemoteSearchScope, summary, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: summary})
		if view.snapshotStatus != "" {
			ui.Text(view.snapshotStatus).FontSize(state.Theme().Metrics.FontSizeS).Weight(gfx.WeightMedium).
				Color(pal.muted).Height(24).Shrink(1).Ellipsis().
				HitWith(hitRemoteSnapshotStatus, view.snapshotStatus, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: view.searchSummary})
		}
	})
}

func (state *State) declareRemoteActionOverflow(actions []components.ButtonAction) int {
	theme := state.Theme()
	gap := theme.Metrics.GapItem
	width := min(remoteToolsModalWidth, dialogViewport().Width-32) - 2*(theme.Metrics.PadSurface+gap)
	button := components.BeginButton(ui.Canvas(), theme, gfx.ID{}, gfx.Rect{})
	first, used := 0, float32(0)
	for i, action := range actions {
		w := max(button.SizeToFit(action.Label).BoundsWidth(), remoteActionMinWidth)
		if i > first && used+w > width {
			ui.Row().FillWidth().Shrink(0).MarginTop(gap).Gap(gap).Justify(ui.End).Children(func() {
				state.declareRemoteToolActions(actions[first:i])
			})
			first, used = i, 0
		}
		used += w + gap
	}
	return first
}

const remoteActionMinWidth = 64

func (state *State) declareRemoteToolActions(actions []components.ButtonAction) {
	for _, action := range actions {
		button := ui.Button(action.Label).MinWidth(remoteActionMinWidth).Shrink(0)
		button = remoteToolsButton(button, action.Variant)
		if action.Disabled {
			button = button.Disabled(true)
		}
		if button.Clicked() {
			id := action.ID
			ui.After(func() { state.clickRemoteTools(id) })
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
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 270}, {Width: 230}, {Width: 0}}
		return view.processColumns[:3], view.columns[:3]
	case remoteImages:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColID, m.RemoteColSize, m.RemoteColCreated, m.RemoteColUsage}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true, mono: true}, {}, {muted: true}, {}}
		// The age takes the room a wide table leaves; the usage badge fills the
		// remaining flexible column at the end, with enough for its count.
		created := max(width-360-145-100-120, 120)
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 360}, {Width: 145}, {Width: 100, Alignment: components.TableAlignRight}, {Width: created}, {Width: 0}}
		return view.processColumns[:5], view.columns[:5]
	case remoteVolumes:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColDriver, m.RemoteColScope, m.RemoteColContainers}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true}, {muted: true}, {}}
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 380}, {Width: 120}, {Width: 120}, {Width: 0}}
		return view.processColumns[:4], view.columns[:4]
	case remoteNetworks:
		view.columns = [remoteMaxColumns]string{m.RemoteColName, m.RemoteColSubnet, m.RemoteColUsage, m.RemoteColID, m.RemoteColDriver, m.RemoteColScope}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{{}, {muted: true}, {}, {muted: true, mono: true}, {muted: true}, {muted: true}}
		view.processColumns = [remoteMaxColumns]components.TableColumn{{Width: 210}, {Width: 160}, {Width: 176}, {Width: 140}, {Width: 100}, {Width: 0}}
		return view.processColumns[:6], view.columns[:6]
	default:
		// Docker's CPU and memory figures sit beside the image, as they do in
		// docker stats. The status line takes the room a wide window leaves:
		// it is the only value whose length varies a lot, while the ID is
		// always twelve characters.
		portsCol := m.RemoteColID
		if state.remoteWindow != nil {
			portsCol = state.remoteText("Ports / ID", "端口 / ID", "Порты / ID")
		}
		view.columns = [remoteMaxColumns]string{
			m.RemoteColName, m.RemoteColImage, m.RemoteColCPU, m.RemoteColContainerMemory,
			m.RemoteColState, portsCol, m.RemoteColNetwork, m.RemoteColHealth, m.RemoteColStatus,
		}
		view.processColumns = [remoteMaxColumns]components.TableColumn{
			{Width: 150}, {Width: 110}, {Width: 56, Alignment: components.TableAlignRight},
			{Width: 128, Alignment: components.TableAlignRight}, {Width: 80}, {Width: 100},
			{Width: 92, Alignment: components.TableAlignRight}, {Width: 88}, {Width: 0},
		}
		view.tableCellStyles = [remoteMaxColumns]remoteCellStyle{
			{},
			{muted: true},
			{mono: true},
			{kind: remoteCellMemory},
			{kind: remoteCellState},
			{muted: true, mono: true},
			{mono: true},
			{},
			{muted: true},
		}
		const fixed = 150 + 110 + 56 + 128 + 80 + 100 + 92 + 88
		if width < fixed+remoteContainerStatusWidth {
			scale := min(max(width-remoteContainerStatusWidth, 1)/fixed, 1)
			// The status column (the last one) stays flexible: it takes the
			// remainder rather than being scaled with the fixed columns.
			for index := 0; index < 8; index++ {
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
		return view.processColumns[:9], view.columns[:9]
	}
}

// stretchRemoteTableColumn gives a column as much of the room a wide table
// has to spare as it can use, and returns what is left for the next one.
func stretchRemoteTableColumn(column *components.TableColumn, spare, most float32) float32 {
	gain := min(spare, most)
	column.Width += gain
	return spare - gain
}

// remoteToolsButton applies a remote tool action's look: a danger action is an
// outline in the danger ink rather than a filled button, and every other keeps
// its own, so the tool's actions read as one quiet row.
func remoteToolsButton(button ui.Box, variant components.ButtonVariant) ui.Box {
	if variant == components.ButtonDanger {
		return button.DangerOutline()
	}
	return button.Variant(variant)
}
