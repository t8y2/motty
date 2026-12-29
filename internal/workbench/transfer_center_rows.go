package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/workbench/icons"
)

func (state *State) declareTransferRow(row ui.ListRow) {
	state.declareTransferRowFor(&state.transfers.transferCenterView, row)
}

func (state *State) declareTransferRowFor(view *transferCenterView, row ui.ListRow) {
	item, file := view.rowAt(row.Index)
	width := max(view.listWidth-10, 0) // leave the scrollbar clear of row actions
	row.Element.Width(width).Height(transferRowHeight).PadX(8).Gap(9).Items(ui.Center)
	if file >= 0 {
		state.declareTransferFile(row, &state.transfers.entries[item.entry], file)
		return
	}
	if item.entry < 0 {
		state.declareTransferGroupFor(view, row, item.group)
		return
	}
	state.declareTransferTaskRowFor(view, row.Element, row.ID, item.entry, width, &view.details, false)
}

func (state *State) declareTransferCompactRow(row ui.ListRow) {
	state.declareTransferCompactRowFor(&state.transfers.transferCenterView, row)
}

func (state *State) declareTransferCompactRowFor(view *transferCenterView, row ui.ListRow) {
	entry := &state.transfers.entries[view.compactRows[row.Index]]
	pal := state.pal
	canvas := ui.Canvas()
	removeID := hitTransfersRemove.At(entry.id)
	hovered := canvas.Hovered()
	// A row leaves the scrollbar's track clear, when the card has one.
	gutter := float32(6)
	if view.compactScrolls() {
		gutter += compactTransferScrollbar + 4
	}
	row.Element.Height(compactTransferRowHeight).FillWidth().PadSides(0, gutter, 0, 6).Gap(6).Items(ui.Center).
		Radius(radius.control).Focus(ui.Look{}.Ring(1.5, pal.focus)).Tooltip(entry.outcome)
	row.Element.Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row().Height(20).Shrink(0).FillWidth().Gap(6).Items(ui.Center).Children(func() {
				state.declareTransferDirection(transferDirectionOf(entry.snapshot.Operation), true)
				ui.Text(entry.title).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Grow(1).MinWidth(0).Ellipsis()
				if entry.container {
					state.declareTransferContainer()
				}
				if entry.percent != "—" {
					ui.Text(entry.percent).FontSize(metrics.FontSizeS).Weight(gfx.WeightBold).Color(pal.text).Shrink(0)
				}
			})
			ui.Row().Height(15).Shrink(0).FillWidth().Gap(6).Items(ui.Center).Children(func() {
				_, tint := state.transferGroupLook(transferEntryGroup(entry))
				switch entry.snapshot.State {
				case sftpclient.TransferCanceled:
					tint = pal.muted
				case sftpclient.TransferInterrupted:
					tint = pal.warning
				}
				ui.Text(entry.status).FontSize(metrics.FontSizeS).Color(tint).Grow(1).MinWidth(0).Ellipsis()
				ui.Row().Gap(12).Items(ui.Center).Shrink(0).Children(func() {
					ui.Text(entry.amount).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0).Ellipsis()
					if entry.snapshot.State == sftpclient.TransferRunning &&
						(entry.snapshot.BytesTotal <= 0 || entry.snapshot.BytesDone < entry.snapshot.BytesTotal) {
						ui.Text(entry.speed).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
					}
				})
			})
			if entry.snapshot.BytesTotal > 0 || entry.snapshot.State == sftpclient.TransferCompleted {
				state.declareTransferProgress(entry.progressMotion.value(ui.Canvas(), removeID, transferFraction(entry.snapshot), entry.snapshot.State == sftpclient.TransferRunning), 4, 0)
			}
		})
		if transferCanReveal(entry.snapshot) {
			state.declareIconButton(hitTransfersReveal.At(entry.id), iconFolderOpen, state.messages.Transfers.ShowInFolder, state.revealBusy, iconButtonQuiet).Size(24, 26)
		}
		if transferActive(entry.snapshot) && entry.owner != nil {
			// The corner notice is where a drop's transfers first show, so a
			// running one can be paused or stopped from it, as in the center.
			if entry.snapshot.Operation != sftpclient.OperationDirectCopy {
				glyph, label := uint8(iconPause), state.messages.Tools.TransferPause
				if entry.snapshot.State == sftpclient.TransferPaused {
					glyph, label = iconPlay, state.messages.Tools.TransferResume
				}
				state.declareIconButton(hitTransfersPause.At(entry.id), glyph, label, false, iconButtonQuiet).Size(24, 26)
			}
			state.declareIconButton(hitTransfersCancel.At(entry.id), iconClose, state.messages.SFTPCancelTransfer, false, iconButtonQuiet).Size(24, 26)
		} else if entry.canRemoveFromCompact() {
			if hovered == row.ID || hovered == removeID || row.Focused() || canvas.FocusVisible() == removeID || canvas.Pressed() == removeID {
				state.declareIconButton(removeID, iconTrash, state.messages.Transfers.Remove, false, iconButtonQuiet).Size(24, 26)
			} else {
				ui.Slot().Width(24).Shrink(0)
			}
		}
		ui.Slot().Absolute().Bottom(0).Left(6).Right(gutter).Height(1).Background(withAlpha(pal.line, 0.6))
	})
}

func (state *State) declareTransferTaskRowFor(view *transferCenterView, row ui.Box, rowID gfx.ID, index int, width float32, details *transferDetails, queue bool) {
	pal, entry := state.pal, &state.transfers.entries[index]
	trigger, status := hitTransfersDetails, hitTransfersStatus
	id, statusID := trigger.At(entry.id), status.At(entry.id)
	hovered := ui.Canvas().Hovered()
	hover := hovered == rowID || hovered == id || hovered == statusID
	if hover || details.showing == entry.id || details.pinned == entry.id {
		row.Background(withAlpha(state.transferBlue(), 0.14)).Radius(radius.control)
	}
	row.Children(func() {
		if !queue && entry.snapshot.Files.Len() > 0 {
			expanded := view.expandedFolder == entry.id
			icon := uint8(iconChevronRight)
			if expanded {
				icon = iconChevronDown
			}
			state.declareIconButtonWithOptions(hitTransfersFolderFiles.At(entry.id), icon, state.messages.Transfers.FolderFiles, false, iconButtonQuiet, 14, gfx.HitOptions{Expandable: true, Expanded: expanded}).Size(22, 26)
		}
		name := ui.Row().Grow(1).MinWidth(32).Height(34).Gap(8).Items(ui.Center).Radius(radius.control).
			Focus(ui.Look{}.Ring(1.5, withAlpha(pal.focus, 0.55))).
			HitWith(id, entry.rowName, gfx.HitOptions{Role: gfx.RoleButton, Description: state.messages.Transfers.Details})
		name.Children(func() {
			if entry.typeIcon.ready() {
				ui.Image(entry.typeIcon.bitmap).Size(20, 20).Shrink(0)
			} else {
				glyph, mono := entry.fileIcon, entry.monoIcon
				if glyph == nil {
					glyph, mono = &icons.File, true
				}
				tint := pal.text
				if mono {
					tint = pal.muted
				}
				ui.Icon(*glyph).Size(20, 20).Color(tint).Shrink(0)
			}
			ui.Column().Grow(1).MinWidth(0).Children(func() {
				ui.Row().Height(18).Shrink(0).FillWidth().Gap(6).Items(ui.Center).Children(func() {
					ui.Text(entry.title).Color(pal.text).Weight(gfx.WeightSemibold).FontSize(metrics.FontSizeM).LineHeight(18).Grow(1).MinWidth(0).Ellipsis()
					if entry.container {
						state.declareTransferContainer()
					}
				})
				if entry.rowHost != "" {
					ui.Text(entry.rowHost).Color(pal.muted).FontSize(metrics.FontSizeS).LineHeight(15).Ellipsis()
				}
			})
		})
		ref := transferDetailRow{entry: index, id: entry.id}
		if hover {
			details.hover, details.hoverBox = ref, name
		}
		if entry.id == details.pinned || details.pinned == 0 && entry.id == details.showing {
			details.current, details.currentBox = ref, name
		}
		direction := transferDirectionOf(entry.snapshot.Operation)
		state.declareTransferDirection(direction, width < 630)
		if width >= 810 {
			amount := entry.size
			if entry.snapshot.State == sftpclient.TransferRunning || entry.snapshot.State == sftpclient.TransferPaused {
				amount = entry.amount
			}
			ui.Text(amount).FontSize(metrics.FontSizeS).Color(pal.text).Width(128).Shrink(0).Ellipsis()
		}
		state.declareTransferResult(entry, width, statusID, queue)
		state.declareTransferRowActions(entry, width >= 970 && !queue, queue)
		ui.Slot().Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(withAlpha(pal.line, 0.6))
	})
}

func (state *State) declareTransferGroupFor(view *transferCenterView, row ui.ListRow, group int) {
	pal := state.pal
	section := &view.groups[group]
	glyph, tint := state.transferGroupLook(group)
	chevron := lucideIcons[iconChevronDown]
	if section.collapsed {
		chevron = lucideIcons[iconChevronRight]
	}
	row.Element.Radius(radius.control).Hover(ui.Look{}.Background(withAlpha(pal.surfaceHot, 0.5))).
		Focus(ui.Look{}.Ring(1.5, withAlpha(pal.focus, 0.55))).
		HitWith(hitTransfersGroup.At(group), section.label, gfx.HitOptions{Role: gfx.RoleButton, Expanded: !section.collapsed}).
		Children(func() {
			ui.Icon(chevron).Size(14, 14).Color(pal.muted)
			ui.Icon(glyph).Size(16, 16).Color(tint)
			ui.Text(section.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text)
		})
}

func (state *State) transferGroupLook(group int) (gfx.Icon, gfx.Color) {
	pal := state.pal
	switch group {
	case transferFilterRunning:
		return lucideIcons[iconActivity], state.transferBlue()
	case transferFilterEnded:
		return icons.CircleCheck, pal.success
	case transferFilterFailed:
		return icons.CircleAlert, pal.danger
	case transferFilterPending:
		return icons.CircleAlert, pal.warning
	default:
		return lucideIcons[iconClock], pal.muted
	}
}

// declareTransferContainer marks a transfer that works on a container's files,
// so a row is never mistaken for work on the host's own filesystem.
func (state *State) declareTransferContainer() {
	label := state.messages.SFTPWindow.ContainerTransferBadge
	ink := state.pal.warning
	ui.Badge(label).Height(17).PadX(5).Items(ui.Center).Radius(radius.control).Shrink(0).
		Background(withAlpha(ink, 0.16)).Children(func() {
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(ink).Ellipsis()
	})
}

func (state *State) declareTransferDirection(direction transferDirection, compact bool) {
	pal := state.pal
	glyph, ink := icons.ArrowUp, state.transferBlue()
	switch direction {
	case transferDownload:
		glyph, ink = icons.ArrowDown, pal.success
	case transferRemoteCopy:
		glyph, ink = icons.Copy, pal.muted
	}
	width := float32(90)
	if compact {
		width = 25
	}
	ui.Row().Width(width).Shrink(0).Items(ui.Center).Children(func() {
		label := state.transferDirectionLabel(direction)
		ui.Badge(label).Height(21).PadX(5).Gap(4).Items(ui.Center).Radius(radius.control).
			Background(withAlpha(ink, 0.15)).Children(func() {
			ui.Icon(glyph).Size(13, 13).Color(ink).Shrink(0)
			if !compact {
				ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightRegular).Color(ink).Ellipsis()
			}
		})
	})
}

func (state *State) declareTransferResult(entry *transferEntry, width float32, statusID gfx.ID, queue bool) {
	pal := state.pal
	snapshot := entry.snapshot
	outcome, statusHint := entry.outcome, snapshot.Error
	if queue && snapshot.State == sftpclient.TransferFailed && !entry.conflict {
		outcome = entry.status
	}
	if snapshot.State == sftpclient.TransferInterrupted {
		statusHint = state.messages.Transfers.InterruptedHint
	}
	rowWidth := min(375, width*0.35)
	if width >= 650 && width < 970 {
		rowWidth = min(375, width*0.42)
	} else if width < 630 {
		rowWidth = min(140, width*0.28)
	}
	ui.Row().Width(rowWidth).Height(34).Gap(8).Items(ui.Center).Shrink(0).MinWidth(0).
		HitWith(statusID, outcome, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: statusHint, Description: entry.finishedText}).
		Children(func() {
			if snapshot.State == sftpclient.TransferRunning {
				state.declareTransferProgress(entry.progressMotion.value(ui.Canvas(), statusID, transferFraction(snapshot), true), 7, 12)
				ui.Text(entry.percent).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Width(32).TextEnd().Shrink(0)
				if width >= 650 {
					ui.Text(entry.speed).FontSize(metrics.FontSizeS).Color(pal.text).Width(88).TextEnd().Shrink(0).Ellipsis()
					status := entry.eta
					if status == "" && width >= 970 {
						status = entry.status
					}
					if status != "" {
						ui.Text(status).FontSize(metrics.FontSizeS).Color(pal.muted).Width(91).TextEnd().Shrink(0).Ellipsis()
					}
				}
				return
			}
			glyph, tint := state.transferGroupLook(transferEntryGroup(entry))
			if snapshot.State == sftpclient.TransferCanceled {
				glyph, tint = icons.X, pal.muted
			}
			ui.Icon(glyph).Size(15, 15).Color(tint).Shrink(0)
			ui.Column().Grow(1).MinWidth(0).Children(func() {
				ui.Text(outcome).FontSize(metrics.FontSizeS).Color(pal.text).LineHeight(18).Ellipsis()
				if entry.finishedText != "" {
					ui.Text(entry.finishedText).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(15).Ellipsis()
				}
			})
		})
}

func (state *State) declareTransferRowActions(entry *transferEntry, wide, queue bool) {
	m, snapshot := state.messages.Transfers, entry.snapshot
	// A file tab can remain visible behind the global center on the same canvas.
	var mount gfx.Scope
	actionID := func(scope gfx.Scope) gfx.ID {
		return tree.MountID(mount, scope.At(entry.id))
	}
	ui.Row().Width(104).Height(28).Gap(2).Items(ui.Center).Shrink(0).Children(func() {
		ui.Spacer()
		if transferActive(snapshot) {
			if entry.owner != nil {
				// A server-run copy keeps going without this computer, so it
				// offers no pause; cancel ends its session on the source.
				if snapshot.Operation != sftpclient.OperationDirectCopy {
					glyph, label := uint8(iconPause), state.messages.Tools.TransferPause
					if snapshot.State == sftpclient.TransferPaused {
						glyph, label = iconPlay, state.messages.Tools.TransferResume
					}
					state.declareIconButton(actionID(hitTransfersPause), glyph, label, false, iconButtonQuiet).Size(24, 26)
				}
				state.declareIconButton(actionID(hitTransfersCancel), iconClose, state.messages.SFTPCancelTransfer, false, iconButtonQuiet).Size(24, 26)
			}
			return
		}
		if snapshot.Retryable && entry.owner != nil {
			if entry.conflict {
				action := m.Replace
				if snapshot.Conflict == sftpclient.DestinationRemoved {
					action = m.Recreate
				}
				state.declareIconButton(actionID(hitTransfersSkip), iconClose, m.Skip, false, iconButtonQuiet).Size(24, 26)
				state.declareIconButton(actionID(hitTransfersReplace), iconCopy, action, false, iconButtonDanger).Size(24, 26)
				state.declareIconButton(actionID(hitTransfersResume), iconPlay, m.Resume, false, iconButtonQuiet).Size(24, 26)
			} else if wide {
				state.declareTransferAction(actionID(hitTransfersRetry), iconRefresh, m.Retry, false, false, false)
			} else {
				state.declareIconButton(actionID(hitTransfersRetry), iconRefresh, m.Retry, false, iconButtonQuiet).Size(24, 26)
			}
		}
		if queue && snapshot.Retryable && entry.owner != nil && !entry.conflict &&
			(snapshot.Operation == sftpclient.OperationUpload || snapshot.Operation == sftpclient.OperationDownload) {
			state.declareIconButton(actionID(hitTransfersReplace), iconCopy, m.Replace, false, iconButtonDanger).Size(24, 26)
		}
		if transferCanReveal(snapshot) {
			state.declareIconButton(actionID(hitTransfersReveal), iconFolderOpen, m.ShowInFolder, state.revealBusy, iconButtonQuiet).Size(24, 26)
		}
		state.declareIconButton(actionID(hitTransfersRemove), iconTrash, m.Remove, false, iconButtonQuiet).Size(24, 26)
	})
}
