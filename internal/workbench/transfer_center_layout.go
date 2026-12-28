package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	transferRowHeight   = float32(38)
	transferCenterGap   = float32(8)
	transferCenterInset = float32(12)

	compactHeaderHeight = float32(28)
	compactFooterHeight = float32(26)
	compactSpacing      = float32(8)
	// Two gaps around the list and two insets inside it.
	compactFrameHeight = compactHeaderHeight + compactFooterHeight + 4*compactSpacing
)

// transferCenterMount describes the window that currently owns the transfer
// center's one presentation. Tasks and history are application data; this is
// only the place the existing center is declared and anchored.
type transferCenterMount struct {
	area        gfx.Rect
	anchor      gfx.Rect
	fullArea    gfx.Rect
	updateHover bool
}

func (state *State) declareTransferCenter() {
	if state.sftpWorkspaceDetached() {
		state.transfers.closeHover()
		return
	}
	viewport := ui.PageBounds()
	state.declareTransferCenterIn(transferCenterMount{
		area:        state.transferCenterArea(),
		anchor:      state.transfers.anchor,
		fullArea:    viewport,
		updateHover: true,
	})
}

// declareDetachedTransferCenter mounts the same transfer center in the
// dual-pane files window while that workspace is detached. The main window
// deliberately stops declaring it in the same frame so no state, focus ring or
// hit identity is painted twice.
func (state *State) declareDetachedTransferCenter(w *sftpWindow, area gfx.Rect) {
	if state == nil || w == nil || !state.sftpWorkspaceDetached() || state.sftpWorkspace != w || area.Width <= 0 || area.Height <= 0 {
		return
	}
	anchor := gfx.Rect{
		X:      max(area.Width-transferCenterInset, 0),
		Y:      standaloneTitlebarHeight,
		Width:  1,
		Height: 1,
	}
	state.declareTransferCenterIn(transferCenterMount{
		area:     area,
		anchor:   anchor,
		fullArea: area,
	})
}

func (state *State) declareTransferCenterIn(mount transferCenterMount) {
	center := &state.transfers
	center.details.beginPaint()
	if mount.updateHover {
		state.updateTransferHover(ui.Canvas())
		if center.hoverOpen {
			state.declareTransferHover()
		}
	} else {
		center.closeHover()
	}
	if view := state.transferConflictView(); view != nil && view.detached == nil {
		defer state.declareTransferConflict(view)
	}
	if !center.open || !state.transferCenterAvailable() {
		return
	}
	center.handlers(state)
	center.countFolderFiles()
	viewport := ui.PageBounds()
	anchor := center.anchor
	if !mount.updateHover {
		anchor = mount.anchor
	}
	if anchor.Width <= 0 {
		top := windowBarHeight
		if !mount.updateHover {
			top = standaloneTitlebarHeight
		}
		anchor = gfx.Rect{X: max(viewport.Width-16, 0), Y: top, Width: 1, Height: 1}
	}
	width, preferredHeight := max(0, min(760, viewport.Width-24)), center.preferredHeight()
	roomArea, margin := mount.fullArea, transferCenterGap
	if center.compact {
		area := mount.area
		anchor.X, anchor.Width = area.X+area.Width-transferCenterInset-1, 1
		width, preferredHeight = max(0, min(360, area.Width-2*transferCenterInset)), center.compactPreferredHeight()
		roomArea, margin = area, transferCenterInset
	}
	padding := ui.PageTheme().Metrics.PadSurface
	// Both sizes use the toolbar's vertical anchor and gap. The compact card
	// keeps its right edge and available height within the workspace.
	room := roomArea.Y + roomArea.Height - margin - anchor.Y - anchor.Height - transferCenterGap
	side := components.PopoverBottom
	if above := anchor.Y - transferCenterGap - (roomArea.Y + margin); room < preferredHeight+2*padding && above > room {
		room, side = above, components.PopoverTop
	}
	height := max(0, min(preferredHeight, room-2*padding))
	center.listWidth = max(0, width-2*padding)
	origin := ui.Slot().Absolute().Left(anchor.X).Top(anchor.Y).Width(max(anchor.Width, 1)).Height(max(anchor.Height, 1))
	spec := ui.PopoverSpec{
		Scope: hitTransfersScope, DismissID: hitTransfersDismiss,
		Side: side, Align: ui.End, Offset: transferCenterGap, Width: width,
	}
	body := func() { state.declareTransferBody(height) }
	if center.compact {
		body = func() { state.declareTransferCompact(center.listWidth, height) }
	} else {
		spec.InitialFocusID = hitTransfersList
	}
	if ui.Popover(origin, &center.open, spec, body) {
		center.close()
		return
	}
	if len(center.batch.targets) > 0 {
		state.declareTransferBatchDialog(&center.batch, hitTransfersBulkCancel, hitTransfersBulkConfirm)
	}
}

// Size the history to its visible rows, reserving room for filters and recovery.
// A long history scrolls within the capped popover.
func (center *transferCenter) preferredHeight() float32 {
	if center.downloads.reviewing {
		return 480
	}
	height := float32(30 + 58 + 34 + 30 + 5*10)
	if center.active > 0 && center.downloads.selected != nil {
		height += 58 + 10
	}
	if center.downloads.selected != nil || center.historyTrimmed {
		height += 19 + 10
	}
	if center.retryCount > 0 || center.conflictCount > 0 {
		height += 29 + 10
	}
	return min(540, height+max(76, float32(len(center.rows)+center.fileRows)*transferRowHeight))
}

// compactPreferredHeight shows at most three tasks. The list keeps every record
// and scrolls when there are more, so the notice never grows with the history.
func (center *transferCenter) compactPreferredHeight() float32 {
	visible := min(len(center.compactRows), compactTransferVisibleRows)
	if visible == 0 {
		return 108
	}
	return compactFrameHeight + float32(visible)*compactTransferRowHeight
}

// transferCenterArea bounds the progress notice's width, right edge and bottom.
// On the terminal page it excludes the pane header, side panels and assistant;
// file-manager tabs and section pages use their own visible content instead.
func (state *State) transferCenterArea() gfx.Rect {
	switch {
	case state.terminalPage():
		return state.workspacePixelBounds(state.viewport)
	case state.hasHostedTab():
		return state.fileManagerPixelBounds(state.viewport)
	default:
		if area := state.chrome.workspaceSlot.Rect(); area.Width > 0 && area.Height > 0 {
			return area
		}
	}
	area := state.windowRect()
	area.Y += windowBarHeight
	area.Height = max(0, area.Height-windowBarHeight)
	return area
}

// declareTransferHover reuses the compact card's rows and scrolling, but keeps
// its own open state and dismissal policy. A rect-backed Slot lets the preview
// follow the hand-painted side and bottom tools as well as the top bar's boxes.
func (state *State) declareTransferHover() {
	center, m := &state.transfers, state.messages.Transfers
	area := state.transferCenterArea()
	anchor := center.anchor
	if area.Width <= 0 || area.Height <= 0 || anchor.Width <= 0 || anchor.Height <= 0 {
		center.closeHover()
		return
	}
	padding := ui.PageTheme().Metrics.PadSurface
	width := max(0, min(360, area.Width-2*transferCenterInset))
	height := center.compactPreferredHeight()
	side, align := components.PopoverBottom, ui.End
	room := area.Y + area.Height - transferCenterInset - anchor.Y - anchor.Height - transferCenterGap
	switch {
	case toolbarDockVertical(center.anchorZone):
		align = ui.Center
		room = area.Height - 2*transferCenterInset
		if toolbarDockLeft(center.anchorZone) {
			side = components.PopoverRight
			width = min(width, max(0, area.X+area.Width-transferCenterInset-anchor.X-anchor.Width-transferCenterGap))
		} else {
			side = components.PopoverLeft
			width = min(width, max(0, anchor.X-transferCenterGap-area.X-transferCenterInset))
		}
	case toolbarDockAtBottom(center.anchorZone):
		side = components.PopoverTop
		room = anchor.Y - transferCenterGap - area.Y - transferCenterInset
		if center.anchorZone == toolbarDockBottom {
			align = ui.Start
		}
	}
	height = max(0, min(height, room-2*padding))
	if width <= 0 || height <= 0 {
		center.closeHover()
		return
	}
	origin := ui.Slot().Absolute().Left(anchor.X).Top(anchor.Y).Width(anchor.Width).Height(anchor.Height)
	// Viva keeps popovers inside the window; this preview belongs to the visible
	// workspace instead. Shift its cross-axis before Viva's final window clamp so
	// a side or bottom toolbar cannot pull it over a panel or the pane header.
	outerHeight := height + 2*padding
	cross, natural, roomForCross, crossOrigin := anchor.X, anchor.X, area.Width-2*transferCenterInset-width, area.X+transferCenterInset
	switch align {
	case ui.End:
		natural = anchor.X + anchor.Width - width
	case ui.Center:
		natural = anchor.X + (anchor.Width-width)/2
	}
	cross = natural
	if toolbarDockVertical(center.anchorZone) {
		natural = anchor.Y + (anchor.Height-outerHeight)/2
		cross, crossOrigin = natural, area.Y+transferCenterInset
		roomForCross = area.Height - 2*transferCenterInset - outerHeight
	}
	cross = min(max(cross, crossOrigin), crossOrigin+max(roomForCross, 0))
	shift := cross - natural
	spec := ui.PopoverSpec{
		Scope: hitTransfersScope, Side: side, Align: align, Offset: transferCenterGap,
		Width: width, Margin: transferCenterInset, NoDismiss: true, AlignOffset: shift,
	}
	if ui.Popover(origin, &center.hoverOpen, spec, func() {
		ui.Column().FillWidth().Height(height).
			HitWith(hitTransfersHoverCard, m.Title, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
			HitOutset(padding, padding, padding, padding).Children(func() {
			state.declareTransferCompact(max(0, width-2*padding), height)
		})
	}) {
		center.closeHover()
	}
}

// declareTransferCompact keeps transfers visible without opening the full
// history. Three rows fit in the notice; the list scrolls through every record.
func (state *State) declareTransferCompact(width, height float32) {
	center, m, pal := &state.transfers, state.messages.Transfers, state.pal
	center.handlers(state)
	padding := ui.PageTheme().Metrics.PadSurface
	center.list = gfx.Rect{}
	// Bottom panels can leave room for just one task. Move Details into the
	// header and share the space left by that task among the gap and insets.
	short := len(center.compactRows) > 0 && height < compactFrameHeight+compactTransferRowHeight
	spacing := compactSpacing
	if short {
		spacing = min(spacing, max(0, (height-compactHeaderHeight-compactTransferRowHeight)/3))
	}
	ui.Column().FillWidth().Height(height).Gap(spacing).Children(func() {
		ui.Row().Height(compactHeaderHeight).Shrink(0).Gap(8).Items(ui.Center).Children(func() {
			ui.Icon(lucideIcons[iconTransfer]).Size(16, 16).Color(state.transferBlue()).Shrink(0)
			ui.Text(m.Title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Grow(1).MinWidth(0).Ellipsis()
			if width < 240 || short {
				state.declareIconButton(hitTransfersCompactClear, iconTrash, m.Clear, center.ended == 0, iconButtonQuiet).Size(26, 26)
			} else {
				state.declareTransferAction(hitTransfersCompactClear, iconTrash, m.Clear, center.ended == 0, false, false)
			}
			if short {
				state.declareIconButton(hitTransfersExpand, iconChevronRight, m.Details, false, iconButtonQuiet).Size(26, 26)
			}
			state.declareIconButton(hitTransfersClose, iconClose, m.Close, false, iconButtonQuiet).Size(26, 26)
		})
		ui.Column().FillWidth().Grow(1).MinHeight(0).PadX(compactSpacing).PadY(spacing).Gap(4).Radius(radius.surface).
			Border(1, pal.line).Background(withAlpha(pal.surfaceHot, 0.28)).Children(func() {
			if len(center.compactRows) == 0 {
				empty := m.Empty
				if center.downloads.selected != nil {
					empty = m.NoHistory
				}
				ui.Text(empty).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().FillWidth()
				return
			}
			list := ui.List(&center.compactListState, len(center.compactRows), state.declareTransferCompactRow).
				Grow(1).MinHeight(0).FillWidth().Label(m.Title).ScrollbarSize(compactTransferScrollbar).
				HitWith(hitTransfersCompactList, m.Title, gfx.HitOptions{Role: gfx.RoleGroup})
			// The track shows only when there is more to scroll to.
			if center.compactScrolls() {
				_ = list.AlwaysScrollbars()
			}
		})
		if short {
			return
		}
		ui.Row().Height(compactFooterHeight).Shrink(0).FillWidth().Gap(4).Items(ui.Center).
			Radius(radius.control).Focus(ui.Look{}.Ring(1.5, pal.focus)).
			HitWith(hitTransfersExpand, m.Details, gfx.HitOptions{Role: gfx.RoleButton, Hint: m.Details}).Children(func() {
			ui.Text(m.Details).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Grow(1)
			ui.Icon(lucideIcons[iconChevronRight]).Size(14, 14).Color(pal.muted).Shrink(0)
		})
	}).DrawOver(func(d *ui.DrawContext) {
		center.surface = gfx.Rect{X: d.Rect.X - padding, Y: d.Rect.Y - padding, Width: d.Rect.Width + 2*padding, Height: d.Rect.Height + 2*padding}
	})
}

func (state *State) declareTransferBody(height float32) {
	center, m, pal := &state.transfers, state.messages.Transfers, state.pal
	width := center.listWidth
	ui.Column().FillWidth().Height(height).Gap(10).Children(func() {
		ui.Row().Height(30).Shrink(0).Gap(10).Items(ui.Center).Children(func() {
			ui.Icon(lucideIcons[iconTransfer]).Size(18, 18).Color(state.transferBlue()).Shrink(0)
			ui.Text(m.Title).FontSize(metrics.FontSizeM + 4).Weight(gfx.WeightBold).Color(pal.text).Shrink(0)
			if width >= 530 {
				ui.Text(m.Description).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().Grow(1)
			} else {
				ui.Spacer()
			}
			state.declareIconButton(hitTransfersClose, iconClose, m.Close, false, iconButtonQuiet).Size(28, 28)
		})
		if center.downloads.reviewing {
			state.declareDownloadResult(width)
			state.declareDownloadFailures()
			return
		}
		if center.active > 0 || center.downloads.selected == nil {
			state.declareTransferOverview(width)
		}
		if center.downloads.selected != nil {
			state.declareDownloadResult(width)
		}
		if center.downloads.selected != nil || center.historyTrimmed {
			ui.Text(fmt.Sprintf(m.HistoryLimitFmt, maxTransferHistory)).FontSize(metrics.FontSizeS).
				Color(pal.muted).Height(19).Shrink(0).Ellipsis().FillWidth()
		}
		ui.Column().FillWidth().Shrink(0).Gap(4).Children(func() {
			ui.Row().Height(29).FillWidth().Gap(4).Items(ui.Center).Children(func() {
				labels := state.transferFilterLabels()
				state.declareTransferTab(transferFilterAll, labels[transferFilterAll])
				for _, group := range transferGroups {
					state.declareTransferTab(group, labels[group])
				}
			})
			ui.Divider().Height(1).FillWidth()
		})
		state.declareTransferFilters(width)
		state.declareTransferRecovery()

		center.listBox = ui.List(&center.listState, len(center.rows)+center.fileRows, center.rowDecl).Grow(1).MinHeight(0).FillWidth().
			Label(m.Title).AlwaysScrollbars().ScrollbarSize(10).HitWith(hitTransfersList, m.Title, gfx.HitOptions{Role: gfx.RoleGroup})
		center.body.list = center.listBox
		if scroll := center.listBox.ScrollState(); scroll != nil && center.scroll != center.scrollSynced {
			scroll.ScrollTo(center.scroll)
			center.scrollSynced = center.scroll
			// The List declared its visible rows at its previous offset.
			ui.Canvas().RequestFrame()
		}
		state.declareTransferCenterPreview()
	}).DrawOver(center.bodyDraw)
}

func (state *State) declareTransferOverview(width float32) {
	center, pal := &state.transfers, state.pal
	overview := center.overview
	ui.Row().Height(58).Shrink(0).FillWidth().PadX(12).Gap(12).Items(ui.Center).
		Radius(radius.surface).Border(1, pal.line).Background(withAlpha(pal.surfaceHot, 0.28)).Children(func() {
		label := ui.Column().MinWidth(0).Gap(1)
		if overview.amount != "" {
			label.Width(min(width*0.36, 164))
		} else {
			label.Grow(1)
		}
		label.Children(func() {
			ui.Text(overview.title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis().FillWidth()
			if overview.amount != "" {
				ui.Text(overview.amount).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().FillWidth()
			}
		})
		if overview.amount != "" {
			state.declareTransferProgress(center.progressMotion.value(ui.Canvas(), hitTransfersScope, overview.fraction, center.active > 0), 8, 22)
			ui.Text(overview.percent).FontSize(metrics.FontSizeM).Color(pal.text).Weight(gfx.WeightBold).Width(36).TextEnd().Shrink(0)
		}
		if width >= 725 && overview.rate != "" {
			ui.Slot().Size(1, 26).Background(pal.line).Shrink(0)
			ui.Text(overview.rate).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).
				Width(98).Shrink(0).Ellipsis()
		}
		pause := uint8(iconPause)
		if center.pausable == 0 && center.paused > 0 {
			pause = iconPlay
		}
		// Only server-run copies can be active, and neither pausing nor
		// resuming applies to them: the control has nothing to do.
		pauseDisabled := center.pausable == 0 && center.paused == 0
		if width < 510 {
			state.declareIconButton(hitTransfersPauseAll, pause, center.pauseLabel, pauseDisabled, iconButtonQuiet).Size(28, 28)
			state.declareIconButton(hitTransfersCancelAll, iconStop, center.cancelLabel, center.visibleActive == 0, iconButtonDanger).Size(28, 28)
		} else {
			state.declareTransferAction(hitTransfersPauseAll, pause, center.pauseLabel, pauseDisabled, false, true)
			state.declareTransferAction(hitTransfersCancelAll, iconStop, center.cancelLabel, center.visibleActive == 0, true, true)
		}
	})
}

func (state *State) declareTransferTab(index int, label string) {
	center, pal := &state.transfers, state.pal
	selected := center.filter == index
	ink, background := pal.muted, gfx.Color{}
	if selected {
		ink, background = gfx.RGB(255, 255, 255), gfx.RGB(26, 89, 178)
	}
	ui.Row().MinWidth(0).MaxWidth(126).Grow(1).Height(28).PadX(8).Gap(6).Center().
		Radius(radius.control).Background(background).
		Hover(ui.Look{}.Background(withAlpha(pal.surfaceHot, 0.22).Over(background))).
		Focus(ui.Look{}.Ring(1.5, pal.focus)).
		HitWith(hitTransfersFilter.At(index), label, gfx.HitOptions{
			Role: gfx.RoleTab, Selected: selected, Value: center.groups[index].count,
		}).Children(func() {
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(ink).MinWidth(0).Ellipsis()
		ui.Badge(center.groups[index].count).Height(17).PadX(5).PadY(0).Items(ui.Center).Shrink(0).Radius(8.5).
			Background(withAlpha(ink, 0.13)).Children(func() {
			ui.Text(center.groups[index].count).FontSize(metrics.FontSizeS - 1).Weight(gfx.WeightRegular).Color(ink)
		})
	})
}

// Reuse the palette's selection blue to distinguish work in progress from
// waiting, completion and failure on both themes.
func (state *State) transferBlue() gfx.Color {
	blue := state.pal.ansi[4]
	return gfx.RGB(blue[0], blue[1], blue[2])
}

func (state *State) declareTransferProgress(fraction, height, minWidth float32) {
	ui.Row().Height(height).MinWidth(minWidth).Grow(1).Basis(0).Radius(height / 2).Background(state.pal.line).Children(func() {
		if fraction > 0 {
			ui.Slot().WidthPercent(100 * fraction).Height(height).Radius(height / 2).Background(state.transferBlue())
		}
	})
}

func (state *State) declareTransferFilters(width float32) {
	center, m := &state.transfers, state.messages.Transfers
	ui.Row().Height(30).Shrink(0).FillWidth().Gap(8).Items(ui.Center).
		HitWith(hitTransfersScopeLabel, center.scopeLabel, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: center.scopeLabel}).
		Children(func() {
			host := ui.Select(&center.host, center.hostChoices, func(host *transferHost) string {
				if host == nil {
					return m.AllHosts
				}
				return host.label
			}).Small().Width(min(172, width*0.23)).Height(30).Label(m.Hosts).Hint(center.hostLabel).
				Placeholder(center.hostLabel)
			if host.Changed() {
				center.scroll = 0
				center.details.dismiss()
				state.describeTransferScope()
			}
			direction := ui.Select(&center.direction, transferDirections[:], state.transferDirectionLabel).
				Small().Width(min(134, width*0.23)).Height(30).Label(m.Direction).
				Hint(state.transferDirectionLabel(center.direction))
			if direction.Changed() {
				center.scroll = 0
				center.details.dismiss()
				state.describeTransferScope()
			}
			input := ui.TextField(&center.search, m.Search, m.Search, ui.WithID(hitTransfersSearch)).
				Icon(lucideIcons[iconSearch]).FontSize(metrics.FontSizeS).Height(30).MinWidth(52).MaxWidth(340).Grow(5)
			if input.Changed() {
				state.updateTransferSearch()
			}
			if input.Submitted() {
				ui.Canvas().RequestFocus(hitTransfersList)
			}
			ui.Spacer()
			if width < 510 {
				state.declareIconButton(hitTransfersClear, iconTrash, center.clearLabel, !center.canClear(), iconButtonQuiet).Size(28, 28)
			} else {
				state.declareTransferAction(hitTransfersClear, iconTrash, center.clearLabel, !center.canClear(), false, false)
			}
		})
}

func (state *State) declareTransferRecovery() {
	center, m, pal := &state.transfers, state.messages.Transfers, state.pal
	if center.retryCount == 0 && center.conflictCount == 0 {
		return
	}
	ui.Row().Height(29).Shrink(0).FillWidth().Gap(4).Items(ui.Center).Children(func() {
		if center.retryCount > 0 {
			state.declareTransferAction(hitTransfersRetryFailed, iconRefresh, center.retryLabel, false, false, false)
		}
		if center.conflictCount > 0 {
			ui.Spacer()
			ui.Text(center.conflictLabel).Color(pal.muted).FontSize(metrics.FontSizeS).Ellipsis().MinWidth(0)
			state.declareTransferAction(hitTransfersSkipVisible, iconClose, m.Skip, false, false, false)
			state.declareTransferAction(hitTransfersReplaceVisible, iconCopy, m.Replace, false, true, true)
			state.declareTransferAction(hitTransfersResumeVisible, iconPlay, m.Resume, false, false, false)
		}
	})
}

func (state *State) declareTransferAction(id gfx.ID, icon uint8, label string, disabled, danger, boxed bool) {
	pal := state.pal
	ink, fill, edge := pal.text, gfx.Color{}, gfx.Color{}
	if boxed {
		fill, edge = pal.surfaceHot, pal.line
	}
	if danger {
		ink, fill, edge = pal.danger, withAlpha(pal.danger, 0.12), withAlpha(pal.danger, 0.6)
	}
	if disabled {
		ink, fill, edge = pal.faint, withAlpha(fill, fill.Alpha*0.45), withAlpha(edge, edge.Alpha*0.45)
	}
	ui.ButtonBase(label).Height(29).Shrink(0).PadX(8).Gap(6).Radius(radius.control).Background(fill).Border(1, edge).
		Hover(ui.Look{}.Background(withAlpha(pal.surfaceHot, 0.4).Over(fill))).Focus(ui.Look{}.Ring(1.5, pal.focus)).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Hint: label, Disabled: disabled}).Children(func() {
		ui.Icon(lucideIcons[icon]).Size(14, 14).Color(ink)
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(ink)
	})
}

func (state *State) paintTransferCenterBody(d *ui.DrawContext) {
	center, theme := &state.transfers, *d.Theme
	pad := theme.Metrics.PadSurface
	center.surface = gfx.Rect{X: d.Rect.X - pad, Y: d.Rect.Y - pad, Width: d.Rect.Width + 2*pad, Height: d.Rect.Height + 2*pad}
	if center.downloads.reviewing {
		center.list = gfx.Rect{}
		return
	}
	center.list = center.body.list.Rect()
	if scroll := center.listBox.ScrollState(); scroll != nil {
		// The List owns its offset while the user moves it; adopt that offset so
		// the next paint does not scroll back to where the application last put
		// it. A reset (a filter change or a new upload) still goes through
		// center.scroll.
		center.scroll, center.scrollSynced = scroll.Offset, scroll.Offset
	}
	if center.count == 0 && center.list.Height >= 30 {
		state.paintTransferEmpty(d.Canvas, center.list, theme)
	}
}
