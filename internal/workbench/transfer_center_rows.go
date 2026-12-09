package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/workbench/icons"
)

func (state *State) declareTransferRow(row ui.ListRow) {
	center, c := &state.transfers, row.C
	item, file := center.rowAt(row.Index)
	width := max(center.listWidth-10, 0) // leave the scrollbar clear of row actions
	row.Element.Width(width).Height(transferRowHeight).PadX(8).Gap(9).Items(ui.Center)
	if file >= 0 {
		state.declareTransferFile(row, &center.entries[item.entry], file)
		return
	}
	if item.hostHeader {
		state.declareTransferHostHeader(row, item.host)
		return
	}
	if item.entry < 0 {
		state.declareTransferGroup(row, item.group)
		return
	}
	state.declareTransferTaskRow(c, row.Element, row.ID, item.entry, width, &center.details, false)
}

func (state *State) declareTransferCompactRow(row ui.ListRow) {
	center, c := &state.transfers, row.C
	entry := &center.entries[center.compactRows[row.Index]]
	pal := state.pal
	// A row leaves the scrollbar's track clear, when the card has one.
	gutter := float32(6)
	if center.compactScrolls() {
		gutter += compactTransferScrollbar + 4
	}
	row.Element.Height(compactTransferRowHeight).FillWidth().PadSides(0, gutter, 0, 6).Items(ui.Center).
		HitWith(hitTransfersCompactRow.At(entry.id), entry.title, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, Hint: entry.outcome})
	row.Element.Children(func() {
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Row(c).Height(20).Shrink(0).FillWidth().Gap(6).Items(ui.Center).Children(func() {
				state.declareTransferDirection(c, transferDirectionOf(entry.snapshot.Operation), true)
				ui.Text(c, entry.title).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Grow(1).MinWidth(0).Ellipsis()
				if entry.percent != "—" {
					ui.Text(c, entry.percent).FontSize(metrics.FontSizeS).Weight(gfx.WeightBold).Color(pal.text).Shrink(0)
				}
			})
			ui.Row(c).Height(15).Shrink(0).FillWidth().Gap(6).Items(ui.Center).Children(func() {
				_, tint := state.transferGroupLook(transferEntryGroup(entry))
				switch entry.snapshot.State {
				case sftpclient.TransferCanceled:
					tint = pal.muted
				case sftpclient.TransferInterrupted:
					tint = pal.warning
				}
				ui.Text(c, entry.status).FontSize(metrics.FontSizeS).Color(tint).Grow(1).MinWidth(0).Ellipsis()
				ui.Text(c, entry.amount).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0).Ellipsis()
			})
			if entry.snapshot.BytesTotal > 0 || entry.snapshot.State == sftpclient.TransferCompleted {
				state.declareTransferProgress(c, transferFraction(entry.snapshot), 4, 0)
			}
		})
		ui.Slot(c).Absolute().Bottom(0).Left(6).Right(gutter).Height(1).Background(withAlpha(pal.line, 0.6))
	})
}

func (state *State) declareTransferTaskRow(c ui.C, row ui.Box, rowID gfx.ID, index int, width float32, details *transferDetails, queue bool) {
	pal, entry := state.pal, &state.transfers.entries[index]
	trigger, status := hitTransfersDetails, hitTransfersStatus
	if queue {
		trigger, status = sftpWindowQueueRows, sftpWindowQueueStatus
	}
	id, statusID := trigger.At(entry.id), status.At(entry.id)
	hovered := c.Canvas().Hovered()
	hover := hovered == rowID || hovered == id || hovered == statusID
	if hover || details.showing == entry.id || details.pinned == entry.id {
		row.Background(withAlpha(state.transferBlue(), 0.14)).Radius(radius.control)
	}
	row.Children(func() {
		if !queue && entry.snapshot.Files.Len() > 0 {
			expanded := state.transfers.expandedFolder == entry.id
			icon := uint8(iconChevronRight)
			if expanded {
				icon = iconChevronDown
			}
			state.declareIconButtonWithOptions(c, hitTransfersFolderFiles.At(entry.id), icon, state.messages.Transfers.FolderFiles, false, iconButtonQuiet, 14, gfx.HitOptions{Expandable: true, Expanded: expanded}).Size(22, 26)
		}
		name := ui.Row(c).Grow(1).MinWidth(32).Height(30).Gap(8).Items(ui.Center).Radius(radius.control).
			Focus(ui.Look{}.Ring(1.5, withAlpha(pal.focus, 0.55))).
			HitWith(id, entry.title, gfx.HitOptions{Role: gfx.RoleButton, Description: state.messages.Transfers.Details})
		name.Children(func() {
			if entry.typeIcon.ready() {
				ui.Image(c, entry.typeIcon.bitmap).Size(20, 20).Shrink(0)
			} else {
				glyph, mono := entry.fileIcon, entry.monoIcon
				if glyph == nil {
					glyph, mono = &icons.File, true
				}
				tint := pal.text
				if mono {
					tint = pal.muted
				}
				ui.Icon(c, *glyph).Size(20, 20).Color(tint).Shrink(0)
			}
			ui.Text(c, entry.title).Color(pal.text).Weight(gfx.WeightSemibold).FontSize(metrics.FontSizeM).Ellipsis().Grow(1).MinWidth(0)
		})
		ref := transferDetailRow{entry: index, id: entry.id}
		if hover {
			details.hover, details.hoverBox = ref, name
		}
		if entry.id == details.pinned || details.pinned == 0 && entry.id == details.showing {
			details.current, details.currentBox = ref, name
		}
		direction := transferDirectionOf(entry.snapshot.Operation)
		state.declareTransferDirection(c, direction, width < 630)
		if width >= 810 {
			amount := entry.size
			if entry.snapshot.State == sftpclient.TransferRunning || entry.snapshot.State == sftpclient.TransferPaused {
				amount = entry.amount
			}
			ui.Text(c, amount).FontSize(metrics.FontSizeS).Color(pal.text).Width(128).Shrink(0).Ellipsis()
		}
		state.declareTransferResult(c, entry, width, statusID, queue)
		state.declareTransferRowActions(c, entry, width >= 970 && !queue, queue)
		ui.Slot(c).Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(withAlpha(pal.line, 0.6))
	})
}

func (state *State) declareTransferGroup(row ui.ListRow, group int) {
	pal, c := state.pal, row.C
	section := &state.transfers.groups[group]
	glyph, tint := state.transferGroupLook(group)
	chevron := lucideIcons[iconChevronDown]
	if section.collapsed {
		chevron = lucideIcons[iconChevronRight]
	}
	row.Element.Radius(radius.control).Hover(ui.Look{}.Background(withAlpha(pal.surfaceHot, 0.5))).
		Focus(ui.Look{}.Ring(1.5, withAlpha(pal.focus, 0.55))).
		HitWith(hitTransfersGroup.At(group), section.label, gfx.HitOptions{Role: gfx.RoleButton, Expanded: !section.collapsed}).
		Children(func() {
			ui.Icon(c, chevron).Size(14, 14).Color(pal.muted)
			ui.Icon(c, glyph).Size(16, 16).Color(tint)
			ui.Text(c, section.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(pal.text)
		})
}

// declareTransferHostHeader names the server a run of tasks belongs to. It is a
// label rather than a control, so it never takes focus or a click of its own.
func (state *State) declareTransferHostHeader(row ui.ListRow, label string) {
	pal, c := state.pal, row.C
	row.Element.PadX(22).Radius(radius.control).
		HitWith(hitTransfersList, label, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
	row.Element.Children(func() {
		ui.Icon(c, icons.Monitor).Size(13, 13).Color(pal.muted).Shrink(0)
		ui.Text(c, label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.muted).
			Ellipsis().Grow(1).MinWidth(0)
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

func (state *State) declareTransferDirection(c ui.C, direction transferDirection, compact bool) {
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
	ui.Row(c).Width(width).Shrink(0).Items(ui.Center).Children(func() {
		label := state.transferDirectionLabel(direction)
		ui.Badge(c, label).Height(21).PadX(5).Gap(4).Items(ui.Center).Radius(radius.control).
			Background(withAlpha(ink, 0.15)).Children(func() {
			ui.Icon(c, glyph).Size(13, 13).Color(ink).Shrink(0)
			if !compact {
				ui.Text(c, label).FontSize(metrics.FontSizeS).Weight(gfx.WeightRegular).Color(ink).Ellipsis()
			}
		})
	})
}

func (state *State) declareTransferResult(c ui.C, entry *transferEntry, width float32, statusID gfx.ID, queue bool) {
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
	if width < 630 {
		rowWidth = min(140, width*0.28)
	}
	ui.Row(c).Width(rowWidth).Height(26).Gap(8).Items(ui.Center).Shrink(0).MinWidth(0).
		HitWith(statusID, outcome, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Hint: statusHint}).
		Children(func() {
			if snapshot.State == sftpclient.TransferRunning {
				state.declareTransferProgress(c, transferFraction(snapshot), 7, 12)
				ui.Text(c, entry.percent).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text).Width(32).TextEnd().Shrink(0)
				if width >= 650 {
					ui.Text(c, entry.speed).FontSize(metrics.FontSizeS).Color(pal.text).Width(88).TextEnd().Shrink(0).Ellipsis()
				}
				if width >= 970 {
					status := entry.eta
					if status == "" {
						status = entry.status
					}
					ui.Text(c, status).FontSize(metrics.FontSizeS).Color(pal.muted).Width(91).TextEnd().Shrink(0).Ellipsis()
				}
				return
			}
			glyph, tint := state.transferGroupLook(transferEntryGroup(entry))
			if snapshot.State == sftpclient.TransferCanceled {
				glyph, tint = icons.X, pal.muted
			}
			ui.Icon(c, glyph).Size(15, 15).Color(tint).Shrink(0)
			ui.Text(c, outcome).FontSize(metrics.FontSizeS).Color(pal.text).Ellipsis().Grow(1).MinWidth(0)
		})
}

func (state *State) declareTransferRowActions(c ui.C, entry *transferEntry, wide, queue bool) {
	m, snapshot := state.messages.Transfers, entry.snapshot
	// A file tab can remain visible behind the global center on the same canvas.
	var mount gfx.Scope
	if queue {
		mount = sftpWindowQueueActions
	}
	actionID := func(scope gfx.Scope) gfx.ID {
		return tree.MountID(mount, scope.At(entry.id))
	}
	ui.Row(c).Width(104).Height(28).Gap(2).Items(ui.Center).Shrink(0).Children(func() {
		ui.Spacer(c)
		if transferActive(snapshot) {
			if entry.owner != nil {
				// A server-run copy keeps going without this computer, so it
				// offers no pause; cancel ends its session on the source.
				if snapshot.Operation != sftpclient.OperationDirectCopy {
					glyph, label := uint8(iconPause), state.messages.Tools.TransferPause
					if snapshot.State == sftpclient.TransferPaused {
						glyph, label = iconPlay, state.messages.Tools.TransferResume
					}
					state.declareIconButton(c, actionID(hitTransfersPause), glyph, label, false, iconButtonQuiet).Size(24, 26)
				}
				state.declareIconButton(c, actionID(hitTransfersCancel), iconClose, state.messages.SFTPCancelTransfer, false, iconButtonQuiet).Size(24, 26)
			}
			return
		}
		if snapshot.Retryable && entry.owner != nil {
			if entry.conflict {
				state.declareIconButton(c, actionID(hitTransfersSkip), iconClose, m.Skip, false, iconButtonQuiet).Size(24, 26)
				state.declareIconButton(c, actionID(hitTransfersReplace), iconCopy, m.Replace, false, iconButtonDanger).Size(24, 26)
				state.declareIconButton(c, actionID(hitTransfersResume), iconPlay, m.Resume, false, iconButtonQuiet).Size(24, 26)
			} else if wide {
				state.declareTransferAction(c, actionID(hitTransfersRetry), iconRefresh, m.Retry, false, false, false)
			} else {
				state.declareIconButton(c, actionID(hitTransfersRetry), iconRefresh, m.Retry, false, iconButtonQuiet).Size(24, 26)
			}
		}
		if queue && snapshot.Retryable && entry.owner != nil && !entry.conflict &&
			(snapshot.Operation == sftpclient.OperationUpload || snapshot.Operation == sftpclient.OperationDownload) {
			state.declareIconButton(c, actionID(hitTransfersReplace), iconCopy, m.Replace, false, iconButtonDanger).Size(24, 26)
		}
		if transferCanReveal(snapshot) {
			state.declareIconButton(c, actionID(hitTransfersReveal), iconFolderOpen, m.ShowInFolder, state.revealBusy, iconButtonQuiet).Size(24, 26)
		}
		state.declareIconButton(c, actionID(hitTransfersRemove), iconTrash, m.Remove, false, iconButtonQuiet).Size(24, 26)
	})
}
