package workbench

import (
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// knownHostsSectionUI is what the known-hosts page's declaration leaves for its
// paint.
type knownHostsSectionUI struct {
	refresh, retrust, remove, emptySlot     ui.Box
	refreshWidth, retrustWidth, deleteWidth float32
	refreshIcon, retrustIcon, deleteIcon    uint8
	condensed                               bool
	empty                                   bool
	emptyIcon                               uint8
	// draw is the page hook that paints the empty state. It is kept so a paint
	// does not build a closure for the hook.
	draw func(*ui.DrawContext)
}

// declareKnownHostsWorkspace declares the known-hosts page in the workbench
// page: its header, its search row, its table or empty state, and its footer.
// The table's rows are a page list; its empty state is painted by the hook.
func (state *State) declareKnownHostsWorkspace() {
	state.syncKnownHostsVisible()
	canvas := ui.Canvas()
	view, messages, pal := &state.knownHosts, state.messages, state.pal
	bounds := state.catalogSectionBounds()
	// The search box keeps the least width it works at and the buttons keep their
	// labels while the row holds both; a narrower card shows their icons alone,
	// whose tooltips name them.
	const (
		searchLeast = float32(140)
		gap         = float32(8)
	)
	labeled := searchLeast + gap + toolbarButtonWidth(canvas, messages.KnownHostsRefresh, false) +
		gap + toolbarButtonWidth(canvas, messages.KnownHostsRetrust, false) +
		gap + toolbarButtonWidth(canvas, messages.KnownHostsDelete, false)
	condensed := labeled > bounds.Width-2*knownHostsSidePad
	refreshWidth, refreshIcon := toolbarButtonLayout(canvas, messages.KnownHostsRefresh, 0, iconRefresh, condensed)
	retrustWidth, retrustIcon := toolbarButtonLayout(canvas, messages.KnownHostsRetrust, 0, iconCircleCheck, condensed)
	deleteWidth, deleteIcon := toolbarButtonLayout(canvas, messages.KnownHostsDelete, 0, iconTrash, condensed)
	statusColor := pal.muted
	if view.errorText != "" {
		statusColor = pal.danger
	}
	pageSize := state.knownHostsPageSize()
	paginated := len(view.visible) > pageSize
	emptyTitle, emptyDescription, emptyIconKind := "", "", uint8(iconKnown)
	emptyDescriptionColor := pal.muted
	empty := view.errorText != "" || len(view.rows) == 0 || len(view.visible) == 0
	switch {
	case view.errorText != "":
		emptyTitle, emptyDescription, emptyIconKind = messages.KnownHostsError, view.errorText, iconHelp
		emptyDescriptionColor = pal.danger
	case len(view.rows) == 0:
		emptyTitle, emptyDescription = messages.KnownHostsEmpty, messages.KnownHostsEmptySub
	case len(view.visible) == 0:
		emptyTitle, emptyDescription, emptyIconKind = messages.KnownHostsNoMatches, messages.KnownHostsNoMatchesSub, iconSearch
	}
	layout := &state.sectionBodies.knownHosts
	draw := layout.draw
	*layout = knownHostsSectionUI{
		refreshWidth: refreshWidth, retrustWidth: retrustWidth, deleteWidth: deleteWidth,
		refreshIcon: refreshIcon, retrustIcon: retrustIcon, deleteIcon: deleteIcon,
		condensed: condensed, empty: empty, emptyIcon: emptyIconKind,
	}
	if draw == nil {
		draw = func(d *ui.DrawContext) { state.paintKnownHostsWorkspace(d.Canvas) }
	}
	layout.draw = draw
	body := ui.Column().Fill().PadSides(12, knownHostsSidePad, 0, knownHostsSidePad)
	body.Children(func() {
		ui.Column().MarginSides(4, 0, 12, 0).Gap(3).Children(func() {
			ui.Text(messages.KnownHostsTitle).FontSize(18).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis()
			ui.Paragraph(messages.KnownHostsDescription, 2).FontSize(metrics.FontSizeS).Color(pal.muted)
		})
		ui.Row().Height(40).Gap(gap).Items(ui.Center).Children(func() {
			if !view.searchBound {
				view.searchField.Bind(&view.search)
				view.searchBound = true
			}
			ui.TextField(&view.searchField, messages.NavSearch, messages.KnownHostsSearchPlaceholder, ui.WithID(hitKnownHostsSearch)).
				Icon(lucideIcons[iconSearch]).Grow(1).MaxWidth(470).MinWidth(searchLeast).Height(40)
			ui.Spacer()
			layout.refresh = state.declareButtonSized(hitKnownHostsRefresh, messages.KnownHostsRefresh, refreshIcon, false, false, true, toolbarFont, condensed).Size(refreshWidth, toolbarHeight)
			layout.retrust = state.declareButtonSized(hitKnownHostsRetrust, messages.KnownHostsRetrust, retrustIcon, false, false, view.selected > 0, toolbarFont, condensed).Size(retrustWidth, toolbarHeight)
			layout.remove = state.declareButtonSized(hitKnownHostsDelete, messages.KnownHostsDelete, deleteIcon, false, false, view.selected > 0, toolbarFont, condensed).Size(deleteWidth, toolbarHeight)
		})
		if empty {
			layout.emptySlot = state.reserveEmptyPageWithColor(bounds, emptyTitle, emptyDescription, "", emptyDescriptionColor, gfx.ID{}, 0, false)
		} else {
			view.columns = [knownHostsColumns]components.TableColumn{
				{Width: 42}, {Width: 46, Alignment: components.TableAlignRight}, {Width: 230},
				{Width: 102}, {Width: 142}, {Width: 300}, {Width: 0},
			}
			view.headings = [knownHostsColumns]string{
				"", messages.KnownHostsColumnLine, messages.KnownHostsColumnHosts, messages.KnownHostsColumnFlags,
				messages.KnownHostsColumnType, messages.KnownHostsColumnFingerprint, messages.KnownHostsColumnComment,
			}
			components.FitTableHeadings(canvas, state.Theme(), view.columns[:], view.headings[:])
			state.fitKnownHostsColumns(bounds.Width - 2*knownHostsSidePad)
			theme := state.Theme()
			headerHeight := components.TableHeaderHeight(theme)
			headerPad := theme.Metrics.GapItem
			ui.Column().Grow(1).Shrink(1).MarginSides(14, 0, 0, 0).Children(func() {
				ui.Row().Height(headerHeight).Shrink(0).FillWidth().Gap(0).Items(ui.Center).Children(func() {
					total, selected := state.knownHostsPageSelection()
					allChecked := total > 0 && selected == total
					partial := selected > 0 && selected < total
					ui.Row().Width(view.columns[0].Width).Height(headerHeight).Shrink(0).Justify(ui.Center).Items(ui.Center).Children(func() {
						box := ui.Checkbox(state.pageFlag(allChecked), "").Hit(hitKnownHostsSelectAll, messages.MenuSelectAll)
						if partial {
							box = box.Mixed(true)
						}
						if total == 0 {
							box = box.Disabled(true)
						}
					})
					for column := 1; column < knownHostsColumns; column++ {
						width := view.columns[column].Width
						if width <= 0 {
							break
						}
						cell := ui.Text(view.headings[column]).Weight(gfx.WeightMedium).PadX(headerPad).Width(width).Shrink(0)
						if view.columns[column].Alignment == components.TableAlignRight {
							cell = cell.TextEnd()
						}
						cell.Ellipsis()
					}
					ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
				})
				start, end := state.knownHostsPageRange()
				ui.List(&view.list, end-start, view.rowDecl).Grow(1).Shrink(1).MinHeight(0).FillWidth().
					Scrollbars().Label(messages.KnownHostsTitle)
			})
		}
		ui.Divider().Background(pal.line)
		// The footer's columns narrow with the card so the status, page-size switcher and pagination keep their room.
		countWidth := min(136, (bounds.Width-2*knownHostsSidePad)*0.22)
		selectionWidth := min(116, (bounds.Width-2*knownHostsSidePad)*0.18)
		ui.Row().Height(49).Gap(10).Items(ui.Center).Children(func() {
			ui.Text(view.countText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).Width(countWidth).Ellipsis()
			ui.Text(view.selectionText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Width(selectionWidth).Ellipsis()
			ui.Text(view.status).FontSize(metrics.FontSizeS).Color(statusColor).Grow(1).Ellipsis()
			if len(view.rows) > 0 {
				ui.Row().Height(30).Gap(6).Items(ui.Center).Shrink(0).Children(func() {
					ui.Text(messages.KnownHostsPerPage).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
					view.pageSizeChoice = view.pageSize
					if ui.Choice(&view.pageSizeChoice, knownHostsPageSizes[:], knownHostsPageSizeLabel).Height(30).Shrink(0).Changed() {
						state.setKnownHostsPageSize(view.pageSizeChoice)
					}
				})
			}
			if paginated {
				pages := (len(view.visible) + pageSize - 1) / pageSize
				ui.Text(view.pageText).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
				view.paginationItems = [3]ui.PaginationItem{
					{ID: hitKnownHostsPrevious, Label: messages.KnownHostsPrevious, Kind: ui.PaginationPrevious, Disabled: view.page == 0},
					{Label: view.pageNumberText, Kind: ui.PaginationPage, Current: true},
					{ID: hitKnownHostsNext, Label: messages.KnownHostsNext, Kind: ui.PaginationNext, Disabled: view.page+1 >= pages},
				}
				ui.Pagination(view.paginationItems[:]).Height(30).Shrink(0)
			}
		})
	})
	body.Clip().DrawOver(layout.draw)
}

// paintKnownHostsWorkspace paints the known-hosts page's empty state into the
// slot its declaration left. The table and the page chooser are declared by the
// page itself.
func (state *State) paintKnownHostsWorkspace(canvas *gfx.Canvas) {
	layout := &state.sectionBodies.knownHosts
	if layout.empty {
		state.drawReservedEmptyPage(canvas, layout.emptySlot, layout.emptyIcon)
	}
}

// declareKnownHostRow declares one row of the known-hosts table: its checkbox,
// then the record's cells at the table's column widths. A press on the row or on
// its checkbox is the central click handler's under their identities.
func (state *State) declareKnownHostRow(row ui.ListRow) {
	view := &state.knownHosts
	theme := state.Theme()
	start, end := state.knownHostsPageRange()
	at := start + row.Index
	if at >= end || at >= len(view.visible) {
		return
	}
	index := view.visible[at]
	record := &view.rows[index]
	height := components.TableRowHeight(theme)
	pad := theme.Metrics.GapItem

	element := row.Element.Height(height).Shrink(0).FillWidth().Gap(0).Items(ui.Center)
	if record.selected {
		element = element.Background(theme.Muted)
	} else {
		// The table's row lightened under the pointer; the page List keeps it.
		element = element.
			Hover(ui.Look{}.Background(theme.Hover)).
			Pressed(ui.Look{}.Background(theme.Muted))
	}
	element.Children(func() {
		ui.Row().Width(view.columns[0].Width).Height(height).Shrink(0).Justify(ui.Center).Items(ui.Center).Children(func() {
			ui.Checkbox(state.pageFlag(record.selected), "").Hit(hitKnownHostCheckList.At(index), record.selectLabel)
		})
		for column := 1; column < knownHostsColumns; column++ {
			width := view.columns[column].Width
			if width <= 0 {
				break
			}
			cell := ui.Text(record.cells[column]).PadX(pad).Width(width).Shrink(0)
			if view.columns[column].Alignment == components.TableAlignRight {
				cell = cell.TextEnd()
			}
			cell.Ellipsis()
		}
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
	})
	element.Hit(hitKnownHostRowList.At(index), record.rowLabel)
}

// fitKnownHostsColumns narrows the columns to the room the table has, as the
// canvas table does: each column keeps its width while it fits, and the ones
// after it take what is left, so a narrow page ellipsizes rather than overflows.
func (state *State) fitKnownHostsColumns(width float32) {
	remaining := max(width, 0)
	for index := range state.knownHosts.columns {
		column := &state.knownHosts.columns[index]
		columnWidth := column.Width
		if columnWidth <= 0 || index == knownHostsColumns-1 && columnWidth > remaining {
			columnWidth = remaining
		}
		columnWidth = min(columnWidth, remaining)
		column.Width = columnWidth
		remaining -= columnWidth
	}
}

func (state *State) declareKnownHostsDialog() {
	view, messages := &state.knownHosts, state.messages
	if view.action == knownHostsActionNone {
		return
	}
	title, confirm := messages.KnownHostsDeleteTitle, messages.KnownHostsDeleteConfirm
	if view.action == knownHostsActionRetrust {
		title, confirm = messages.KnownHostsRetrustTitle, messages.KnownHostsRetrustConfirm
	}
	body := float32(24)
	if view.dialogError != "" {
		body = 72
	}
	viewport := dialogViewport()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 570, view.dialogDescription, body)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: view.dialogDescription,
		Width: 570, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitKnownHostsDialogDismiss, CloseID: hitKnownHostsDialogClose,
		InitialFocusID: hitKnownHostsDialogCancel,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(8).Children(func() {
			ui.Text(messages.KnownHostsVerifyWarning).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.muted).LineHeight(24)
			if view.dialogError != "" {
				ui.TextSelectionArea(&view.dialogErrorSelection).Children(func() {
					ui.Text(view.dialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).LineHeight(38)
				})
			}
		})
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitKnownHostsDialogCancel, Label: messages.Cancel, Variant: components.ButtonSecondary},
			components.ButtonAction{ID: hitKnownHostsDialogConfirm, Label: confirm, Variant: components.ButtonDanger},
		)
	})
}
