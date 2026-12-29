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

type transferCenterMount struct {
	view         *transferCenterView
	area         gfx.Rect
	fullArea     gfx.Rect
	trigger      gfx.ID
	triggerShown bool
	defaultTop   float32
}

func (state *State) declareTransferCenter() {
	viewport := ui.PageBounds()
	state.declareTransferCenterIn(transferCenterMount{
		view:         &state.transfers.transferCenterView,
		area:         state.transferCenterArea(),
		fullArea:     viewport,
		trigger:      hitTransferCenter,
		triggerShown: state.toolbarVisible(toolbarWindow, hitTransferCenter),
		defaultTop:   windowBarHeight,
	})
}

// declareDetachedTransferCenter mounts the detached files window's own transfer
// center view over that window's page, backed by the shared transfer store.
func (state *State) declareDetachedTransferCenter(w *sftpWindow, area gfx.Rect) {
	if state == nil || w == nil || !state.sftpWorkspaceDetached() || state.sftpWorkspace != w || area.Width <= 0 || area.Height <= 0 {
		return
	}
	w.transfers.detached = w
	// A modal conflict owns Escape and outside clicks. Keep the panel's
	// state but suspend its popover until the prompt is resolved.
	if w.presentedTransferConflict() != nil {
		w.transfers.closeHover()
		return
	}
	state.declareTransferCenterIn(transferCenterMount{
		view:         &w.transfers,
		area:         area,
		fullArea:     area,
		trigger:      hitSFTPDetachedTransfers,
		triggerShown: true,
		defaultTop:   standaloneTitlebarHeight,
	})
}

func (state *State) declareTransferCenterIn(mount transferCenterMount) {
	view := mount.view
	if view == nil {
		return
	}
	view.details.beginPaint()
	state.updateTransferHoverFor(view, ui.Canvas(), mount.trigger, mount.triggerShown)
	if view.hoverOpen {
		state.declareTransferHoverFor(view, mount.area)
	}
	if view.detached == nil {
		state.publishTransferConflict(&state.transfers.presentedConflict, state.transferConflictView)
		if conflict := state.presentedTransferConflict(); conflict != nil {
			defer state.declareTransferConflict(conflict)
		}
	}
	if !view.open || !state.transferCenterAvailableFor(view) {
		return
	}
	view.handlers(state)
	view.countFolderFiles(state.transfers.entries)
	viewport := ui.PageBounds()
	anchor := view.anchor
	if anchor.Width <= 0 {
		anchor = gfx.Rect{X: max(viewport.Width-16, 0), Y: mount.defaultTop, Width: 1, Height: 1}
	}
	width, preferredHeight := max(0, min(760, viewport.Width-24)), state.transferPreferredHeight(view)
	roomArea, margin := mount.fullArea, transferCenterGap
	if view.compact {
		area := mount.area
		if view.detached == nil || anchor.Width <= 1 {
			anchor.X, anchor.Width = area.X+area.Width-transferCenterInset-1, 1
		}
		width, preferredHeight = max(0, min(360, area.Width-2*transferCenterInset)), view.compactPreferredHeight()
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
	view.listWidth = max(0, width-2*padding)
	origin := view.triggerBox
	if view.detached == nil || !origin.Valid() {
		origin = ui.Slot().Absolute().Left(anchor.X).Top(anchor.Y).Width(max(anchor.Width, 1)).Height(max(anchor.Height, 1))
	}
	spec := ui.PopoverSpec{
		Scope: hitTransfersScope, DismissID: hitTransfersDismiss,
		Side: side, Align: ui.End, Offset: transferCenterGap, Width: width,
	}
	body := func() { state.declareTransferBodyFor(view, height) }
	if view.compact {
		body = func() { state.declareTransferCompactFor(view, view.listWidth, height) }
	} else {
		spec.InitialFocusID = hitTransfersList
	}
	if ui.Popover(origin, &view.open, spec, body) {
		state.closeTransferView(view)
		return
	}
	if len(view.batch.targets) > 0 {
		state.declareTransferBatchDialog(&view.batch, hitTransfersBulkCancel, hitTransfersBulkConfirm)
	}
}

// Size the history to its visible rows, reserving room for filters and recovery.
// A long history scrolls within the capped popover.
func (state *State) transferPreferredHeight(view *transferCenterView) float32 {
	if state.transferDownloadReviewing(view) {
		return 480
	}
	selected := state.transferDownloadSelected(view)
	height := float32(30 + 58 + 34 + 30 + 5*10)
	if view.scopeActive > 0 && selected != nil {
		height += 58 + 10
	}
	if selected != nil || (state.transfers.historyTrimmed && (view.detached == nil || view.windowScope == transferScopeAll)) {
		height += 19 + 10
	}
	if view.retryCount > 0 || view.conflictCount > 0 {
		height += 29 + 10
	}
	return min(540, height+max(76, float32(len(view.rows)+view.fileRows)*transferRowHeight))
}

// compactPreferredHeight shows at most three tasks. The list keeps every record
// and scrolls when there are more, so the notice never grows with the history.
func (view *transferCenterView) compactPreferredHeight() float32 {
	visible := min(len(view.compactRows), compactTransferVisibleRows)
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

// declareTransferHoverFor reuses the compact card's rows and scrolling, but keeps
// its own open state and dismissal policy. A rect-backed Slot lets the preview
// follow the hand-painted side and bottom tools as well as the top bar's boxes.
func (state *State) declareTransferHoverFor(view *transferCenterView, area gfx.Rect) {
	m := state.messages.Transfers
	anchor := view.anchor
	if area.Width <= 0 || area.Height <= 0 || anchor.Width <= 0 || anchor.Height <= 0 {
		view.closeHover()
		return
	}
	padding := ui.PageTheme().Metrics.PadSurface
	width := max(0, min(360, area.Width-2*transferCenterInset))
	height := view.compactPreferredHeight()
	side, align := components.PopoverBottom, ui.End
	room := area.Y + area.Height - transferCenterInset - anchor.Y - anchor.Height - transferCenterGap
	switch {
	case toolbarDockVertical(view.anchorZone):
		align = ui.Center
		room = area.Height - 2*transferCenterInset
		if toolbarDockLeft(view.anchorZone) {
			side = components.PopoverRight
			width = min(width, max(0, area.X+area.Width-transferCenterInset-anchor.X-anchor.Width-transferCenterGap))
		} else {
			side = components.PopoverLeft
			width = min(width, max(0, anchor.X-transferCenterGap-area.X-transferCenterInset))
		}
	case toolbarDockAtBottom(view.anchorZone):
		side = components.PopoverTop
		room = anchor.Y - transferCenterGap - area.Y - transferCenterInset
		if view.anchorZone == toolbarDockBottom {
			align = ui.Start
		}
	}
	height = max(0, min(height, room-2*padding))
	if width <= 0 || height <= 0 {
		view.closeHover()
		return
	}
	origin := view.triggerBox
	if view.detached == nil || !origin.Valid() {
		origin = ui.Slot().Absolute().Left(anchor.X).Top(anchor.Y).Width(anchor.Width).Height(anchor.Height)
	}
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
	if toolbarDockVertical(view.anchorZone) {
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
	if ui.Popover(origin, &view.hoverOpen, spec, func() {
		ui.Column().FillWidth().Height(height).
			HitWith(hitTransfersHoverCard, m.Title, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
			HitOutset(padding, padding, padding, padding).Children(func() {
			state.declareTransferCompactFor(view, max(0, width-2*padding), height)
		})
	}) {
		view.closeHover()
	}
}

// declareTransferCompactFor keeps transfers visible without opening the full
// history. Three rows fit in the notice; the list scrolls through every record.
func (state *State) declareTransferCompactFor(view *transferCenterView, width, height float32) {
	m, pal := state.messages.Transfers, state.pal
	view.handlers(state)
	padding := ui.PageTheme().Metrics.PadSurface
	view.list = gfx.Rect{}
	// Bottom panels can leave room for just one task. Move Details into the
	// header and share the space left by that task among the gap and insets.
	short := len(view.compactRows) > 0 && height < compactFrameHeight+compactTransferRowHeight
	spacing := compactSpacing
	if short {
		spacing = min(spacing, max(0, (height-compactHeaderHeight-compactTransferRowHeight)/3))
	}
	ui.Column().FillWidth().Height(height).Gap(spacing).Children(func() {
		ui.Row().Height(compactHeaderHeight).Shrink(0).Gap(8).Items(ui.Center).Children(func() {
			ui.Icon(lucideIcons[iconTransfer]).Size(16, 16).Color(state.transferBlue()).Shrink(0)
			ui.Text(m.Title).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).Grow(1).MinWidth(0).Ellipsis()
			if width < 240 || short {
				state.declareIconButton(hitTransfersCompactClear, iconTrash, m.Clear, view.scopeEnded == 0, iconButtonQuiet).Size(26, 26)
			} else {
				state.declareTransferAction(hitTransfersCompactClear, iconTrash, m.Clear, view.scopeEnded == 0, false, false)
			}
			if short {
				state.declareIconButton(hitTransfersExpand, iconChevronRight, m.Details, false, iconButtonQuiet).Size(26, 26)
			}
			state.declareIconButton(hitTransfersClose, iconClose, m.Close, false, iconButtonQuiet).Size(26, 26)
		})
		ui.Column().FillWidth().Grow(1).MinHeight(0).PadX(compactSpacing).PadY(spacing).Gap(4).Radius(radius.surface).
			Border(1, pal.line).Background(withAlpha(pal.surfaceHot, 0.28)).Children(func() {
			if len(view.compactRows) == 0 {
				empty := m.Empty
				if state.transferDownloadSelected(view) != nil {
					empty = m.NoHistory
				}
				ui.Text(empty).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().FillWidth()
				return
			}
			list := ui.List(&view.compactListState, len(view.compactRows), view.compactRowDecl).
				Grow(1).MinHeight(0).FillWidth().Label(m.Title).ScrollbarSize(compactTransferScrollbar).
				HitWith(hitTransfersCompactList, m.Title, gfx.HitOptions{Role: gfx.RoleGroup})
			// The track shows only when there is more to scroll to.
			if view.compactScrolls() {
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
		view.surface = gfx.Rect{X: d.Rect.X - padding, Y: d.Rect.Y - padding, Width: d.Rect.Width + 2*padding, Height: d.Rect.Height + 2*padding}
	})
}

func (state *State) declareTransferBodyFor(view *transferCenterView, height float32) {
	m, pal := state.messages.Transfers, state.pal
	width := view.listWidth
	selected := state.transferDownloadSelected(view)
	reviewing := state.transferDownloadReviewing(view)
	// Reserve a section header and at least one task on a short workspace.
	short := view.detached != nil && height < 415
	gap := float32(10)
	if short {
		gap = 4
	}
	ui.Column().FillWidth().Height(height).Gap(gap).Children(func() {
		ui.Row().Height(30).Shrink(0).Gap(10).Items(ui.Center).Children(func() {
			ui.Icon(lucideIcons[iconTransfer]).Size(18, 18).Color(state.transferBlue()).Shrink(0)
			ui.Text(m.Title).FontSize(metrics.FontSizeM + 4).Weight(gfx.WeightBold).Color(pal.text).Shrink(0)
			if view.detached != nil {
				if width >= 680 {
					ui.Text(m.Description).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().Grow(1)
				} else {
					ui.Spacer()
				}
				state.declareTransferWindowScope(view)
			} else if width >= 530 {
				ui.Text(m.Description).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().Grow(1)
			} else {
				ui.Spacer()
			}
			state.declareIconButton(hitTransfersClose, iconClose, m.Close, false, iconButtonQuiet).Size(28, 28)
		})
		if reviewing {
			state.declareDownloadResultFor(view, width)
			state.declareDownloadFailuresFor(view)
			return
		}
		if view.scopeActive > 0 || selected == nil {
			state.declareTransferOverviewFor(view, width)
		}
		if selected != nil {
			state.declareDownloadResultFor(view, width)
		}
		if !short && (selected != nil || state.transfers.historyTrimmed && (view.detached == nil || view.windowScope == transferScopeAll)) {
			ui.Text(fmt.Sprintf(m.HistoryLimitFmt, maxTransferHistory)).FontSize(metrics.FontSizeS).
				Color(pal.muted).Height(19).Shrink(0).Ellipsis().FillWidth()
		}
		ui.Column().FillWidth().Shrink(0).Gap(4).Children(func() {
			ui.Row().Height(29).FillWidth().Gap(4).Items(ui.Center).Children(func() {
				labels := state.transferFilterLabels()
				state.declareTransferTabFor(view, transferFilterAll, labels[transferFilterAll])
				for _, group := range transferGroups {
					state.declareTransferTabFor(view, group, labels[group])
				}
			})
			ui.Divider().Height(1).FillWidth()
		})
		state.declareTransferFiltersFor(view, width)
		state.declareTransferRecoveryFor(view)

		view.listBox = ui.List(&view.listState, len(view.rows)+view.fileRows, view.rowDecl).Grow(1).MinHeight(0).FillWidth().
			Label(m.Title).AlwaysScrollbars().ScrollbarSize(10).HitWith(hitTransfersList, m.Title, gfx.HitOptions{Role: gfx.RoleGroup})
		view.body.list = view.listBox
		if scroll := view.listBox.ScrollState(); scroll != nil && view.scroll != view.scrollSynced {
			scroll.ScrollTo(view.scroll)
			view.scrollSynced = view.scroll
			// The List declared its visible rows at its previous offset.
			ui.Canvas().RequestFrame()
		}
		state.declareTransferCenterPreviewFor(view)
	}).DrawOver(view.bodyDraw)
}

func (state *State) declareTransferWindowScope(view *transferCenterView) {
	pal := state.pal
	ui.Row().Height(26).Shrink(0).Pad(2).Gap(2).Items(ui.Center).
		Radius(radius.control).Border(1, pal.line).Background(withAlpha(pal.surfaceHot, 0.35)).
		HitWith(gfx.ID{}, state.messages.Transfers.WindowScope, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
		Children(func() {
			for _, scope := range transferWindowScopes {
				selected := view.windowScope == scope
				label := state.transferWindowScopeShortLabel(scope)
				hint := state.transferWindowScopeLabel(scope)
				ink, background, weight := pal.muted, gfx.Color{}, gfx.WeightMedium
				if selected {
					ink, background, weight = pal.text, pal.surface, gfx.WeightSemibold
				}
				ui.Row().Height(20).Shrink(0).PadX(8).Center().
					Radius(radius.control-1).Background(background).
					Hover(ui.Look{}.Background(withAlpha(pal.surfaceHot, 0.45).Over(background))).
					Focus(ui.Look{}.Ring(1.5, pal.focus)).
					HitWith(hitTransfersWindowScope.At(int(scope)), label, gfx.HitOptions{
						Role: gfx.RoleTab, Selected: selected, Hint: hint,
					}).Children(func() {
					ui.Text(label).FontSize(metrics.FontSizeS).Weight(weight).Color(ink)
				})
			}
		})
}

func (state *State) declareTransferOverviewFor(view *transferCenterView, width float32) {
	pal := state.pal
	overview := view.overview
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
			state.declareTransferProgress(view.progressMotion.value(ui.Canvas(), hitTransfersScope, overview.fraction, view.scopeActive > 0), 8, 22)
			ui.Text(overview.percent).FontSize(metrics.FontSizeM).Color(pal.text).Weight(gfx.WeightBold).Width(36).TextEnd().Shrink(0)
		}
		if width >= 725 && overview.rate != "" {
			ui.Slot().Size(1, 26).Background(pal.line).Shrink(0)
			ui.Text(overview.rate).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text).
				Width(98).Shrink(0).Ellipsis()
		}
		pause := uint8(iconPause)
		if view.pausable == 0 && view.paused > 0 {
			pause = iconPlay
		}
		// Only server-run copies can be active, and neither pausing nor
		// resuming applies to them: the control has nothing to do.
		pauseDisabled := view.pausable == 0 && view.paused == 0
		buttonText := ui.Canvas().TextWidthWeight(view.pauseLabel, metrics.FontSizeS, gfx.WeightMedium) + ui.Canvas().TextWidthWeight(view.cancelLabel, metrics.FontSizeS, gfx.WeightMedium)
		if width < 510 || buttonText+2*38+12 > width*0.55 {
			state.declareIconButton(hitTransfersPauseAll, pause, view.pauseLabel, pauseDisabled, iconButtonQuiet).Size(28, 28)
			state.declareIconButton(hitTransfersCancelAll, iconStop, view.cancelLabel, view.visibleActive == 0, iconButtonDanger).Size(28, 28)
		} else {
			state.declareTransferAction(hitTransfersPauseAll, pause, view.pauseLabel, pauseDisabled, false, true)
			state.declareTransferAction(hitTransfersCancelAll, iconStop, view.cancelLabel, view.visibleActive == 0, true, true)
		}
	})
}

func (state *State) declareTransferTabFor(view *transferCenterView, index int, label string) {
	pal := state.pal
	selected := view.filter == index
	ink, background := pal.muted, gfx.Color{}
	if selected {
		ink, background = gfx.RGB(255, 255, 255), gfx.RGB(26, 89, 178)
	}
	ui.Row().MinWidth(0).MaxWidth(126).Grow(1).Height(28).PadX(8).Gap(6).Center().
		Radius(radius.control).Background(background).
		Hover(ui.Look{}.Background(withAlpha(pal.surfaceHot, 0.22).Over(background))).
		Focus(ui.Look{}.Ring(1.5, pal.focus)).
		HitWith(hitTransfersFilter.At(index), label, gfx.HitOptions{
			Role: gfx.RoleTab, Selected: selected, Value: view.groups[index].count,
		}).Children(func() {
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(ink).MinWidth(0).Ellipsis()
		ui.Badge(view.groups[index].count).Height(17).PadX(5).PadY(0).Items(ui.Center).Shrink(0).Radius(8.5).
			Background(withAlpha(ink, 0.13)).Children(func() {
			ui.Text(view.groups[index].count).FontSize(metrics.FontSizeS - 1).Weight(gfx.WeightRegular).Color(ink)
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

func (state *State) declareTransferFiltersFor(view *transferCenterView, width float32) {
	m := state.messages.Transfers
	ui.Row().Height(30).Shrink(0).FillWidth().Gap(8).Items(ui.Center).
		HitWith(hitTransfersScopeLabel, view.scopeLabel, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: view.scopeLabel}).
		Children(func() {
			host := ui.Select(&view.host, view.hostChoices, state.transferHostLabel).Small().Width(min(172, width*0.23)).Height(30).Label(m.Hosts).Hint(view.hostLabel).
				Placeholder(view.hostLabel)
			if host.Changed() {
				view.scroll = 0
				view.details.dismiss()
				state.describeTransferView(view)
			}
			direction := ui.Select(&view.direction, transferDirections[:], state.transferDirectionLabel).
				Small().Width(min(134, width*0.23)).Height(30).Label(m.Direction).
				Hint(state.transferDirectionLabel(view.direction))
			if direction.Changed() {
				view.scroll = 0
				view.details.dismiss()
				state.describeTransferView(view)
			}
			input := ui.TextField(&view.search, m.Search, m.Search, ui.WithID(hitTransfersSearch)).
				Icon(lucideIcons[iconSearch]).FontSize(metrics.FontSizeS).Height(30).MinWidth(52).MaxWidth(340).Grow(5)
			if input.Changed() {
				state.updateTransferSearchFor(view)
			}
			if input.Submitted() {
				ui.Canvas().RequestFocus(hitTransfersList)
			}
			ui.Spacer()
			clearDisabled := !state.transferViewCanClear(view)
			if width < 510 {
				state.declareIconButton(hitTransfersClear, iconTrash, view.clearLabel, clearDisabled, iconButtonQuiet).Size(28, 28)
			} else {
				state.declareTransferAction(hitTransfersClear, iconTrash, view.clearLabel, clearDisabled, false, false)
			}
		})
}

func (state *State) declareTransferRecoveryFor(view *transferCenterView) {
	m, pal := state.messages.Transfers, state.pal
	if view.retryCount == 0 && view.conflictCount == 0 {
		return
	}
	ui.Row().Height(29).Shrink(0).FillWidth().Gap(4).Items(ui.Center).Children(func() {
		if view.retryCount > 0 {
			state.declareTransferAction(hitTransfersRetryFailed, iconRefresh, view.retryLabel, false, false, false)
		}
		if view.conflictCount > 0 {
			ui.Spacer()
			ui.Text(view.conflictLabel).Color(pal.muted).FontSize(metrics.FontSizeS).Ellipsis().MinWidth(0)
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

func (state *State) paintTransferCenterBodyFor(view *transferCenterView, d *ui.DrawContext) {
	theme := *d.Theme
	pad := theme.Metrics.PadSurface
	view.surface = gfx.Rect{X: d.Rect.X - pad, Y: d.Rect.Y - pad, Width: d.Rect.Width + 2*pad, Height: d.Rect.Height + 2*pad}
	if state.transferDownloadReviewing(view) {
		view.list = gfx.Rect{}
		return
	}
	view.list = view.body.list.Rect()
	if scroll := view.listBox.ScrollState(); scroll != nil {
		// The List owns its offset while the user moves it; adopt that offset so
		// the next paint does not scroll back to where the application last put
		// it. A reset (a filter change or a new upload) still goes through
		// view.scroll.
		view.scroll, view.scrollSynced = scroll.Offset, scroll.Offset
	}
	if view.count == 0 && view.list.Height >= 30 {
		state.paintTransferEmptyFor(view, d.Canvas, view.list, theme)
	}
}
