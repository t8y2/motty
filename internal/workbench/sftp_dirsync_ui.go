package workbench

import (
	"fmt"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
)

var (
	hitSFTPDirSync              = tree.ID(sftpWindowHits, "dir-sync")
	sftpDirSyncScope            = tree.Sub(sftpWindowHits, tree.Name("dir-sync-dialog"))
	hitSFTPDirSyncDialog        = tree.ID(sftpDirSyncScope, "dialog")
	hitSFTPDirSyncDismiss       = tree.ID(sftpDirSyncScope, "dismiss")
	hitSFTPDirSyncClose         = tree.ID(sftpDirSyncScope, "close")
	hitSFTPDirSyncDirAB         = tree.ID(sftpDirSyncScope, "dir-a-to-b")
	hitSFTPDirSyncDirBA         = tree.ID(sftpDirSyncScope, "dir-b-to-a")
	hitSFTPDirSyncDeleteExtra   = tree.ID(sftpDirSyncScope, "delete-extra")
	hitSFTPDirSyncDirect        = tree.ID(sftpDirSyncScope, "direct-transfer")
	hitSFTPDirSyncExclude       = tree.ID(sftpDirSyncScope, "exclude")
	hitSFTPDirSyncCompare       = tree.ID(sftpDirSyncScope, "compare")
	hitSFTPDirSyncFilterAll     = tree.ID(sftpDirSyncScope, "filter-all")
	hitSFTPDirSyncFilterNew     = tree.ID(sftpDirSyncScope, "filter-new")
	hitSFTPDirSyncFilterChanged = tree.ID(sftpDirSyncScope, "filter-changed")
	hitSFTPDirSyncFilterMissing = tree.ID(sftpDirSyncScope, "filter-missing")
	hitSFTPDirSyncFilterFailed  = tree.ID(sftpDirSyncScope, "filter-failed")
	hitSFTPDirSyncSelectAll     = tree.ID(sftpDirSyncScope, "select-all")
	hitSFTPDirSyncSelectNone    = tree.ID(sftpDirSyncScope, "select-none")
	hitSFTPDirSyncStart         = tree.ID(sftpDirSyncScope, "start")
	hitSFTPDirSyncRetry         = tree.ID(sftpDirSyncScope, "retry")
	hitSFTPDirSyncCancelSync    = tree.ID(sftpDirSyncScope, "cancel-sync")
	hitSFTPDirSyncRowChecks     = tree.Sub(sftpDirSyncScope, tree.Name("row-check"))
)

const dirSyncRowHeight float32 = 32

func (w *sftpWindow) declareDirSyncDialog(viewport gfx.Rect) {
	d := &w.dirSync
	if !d.open || w.owner == nil {
		return
	}
	d.syncInputInvalidation()
	m := w.owner.messages.SFTPWindow
	theme := w.owner.Theme()
	pal := w.owner.pal
	counts := d.counts()

	width := min(float32(840), max(viewport.Width-32, 520))
	height := min(float32(640), max(viewport.Height-40, 380))
	closeID := hitSFTPDirSyncClose
	dismissID := hitSFTPDirSyncDismiss
	if d.syncing {
		dismissID = gfx.ID{}
	}

	dialog := ui.Dialog(ui.DialogSpec{
		Title:          m.DirSyncTitle,
		Width:          width,
		Height:         height,
		Layer:          dialogLayer,
		Scope:          hitSFTPDirSyncDialog,
		DismissID:      dismissID,
		CloseID:        closeID,
		NoClose:        d.syncing,
		InitialFocusID: hitSFTPDirSyncExclude,
	})
	dialog.Body(func() {
		ui.Column().Fill().Gap(8).Children(func() {
			w.declareDirSyncEndpoints(pal, theme)
			w.declareDirSyncControls(pal, theme)
			w.declareDirSyncExcludeRow(theme)
			w.declareDirSyncFilterBar(pal, theme, counts)
			w.declareDirSyncProgressBar(pal, theme)
			w.declareDirSyncList(pal, theme)
		})
	})
	dialog.Footer(func() {
		w.declareDirSyncFooter(pal, theme, counts)
	})
}

func (w *sftpWindow) declareDirSyncEndpoints(pal *palette, theme gfx.Theme) {
	d := &w.dirSync
	arrow := "→"
	if d.direction == sftpclient.SyncBToA {
		arrow = "←"
	}
	ui.Row().FillWidth().Shrink(0).PadSides(6, 10, 6, 10).Gap(8).Items(ui.Center).
		Background(pal.surfaceSoft).Radius(cornerPx(6)).Border(1, pal.line).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text("A · " + d.sideA.title).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).Ellipsis()
			ui.Text(d.sideA.root).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Ellipsis()
		})
		ui.Text(arrow).FontSize(theme.Metrics.FontSizeL).Weight(gfx.WeightBold).Color(pal.accent).Shrink(0)
		ui.Column().Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text("B · " + d.sideB.title).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).Ellipsis()
			ui.Text(d.sideB.root).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Ellipsis()
		})
	})
}

func (w *sftpWindow) declareDirSyncControls(pal *palette, theme gfx.Theme) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow
	locked := d.syncing
	ui.Column().FillWidth().Shrink(0).Gap(6).Children(func() {
		ui.Row().FillWidth().Shrink(0).Gap(8).Items(ui.Center).Children(func() {
			btnAB := ui.Button(m.DirSyncDirectionAToB).Small().Hit(hitSFTPDirSyncDirAB, m.DirSyncDirectionAToB).Disabled(locked).Shrink(0)
			if d.direction == sftpclient.SyncAToB {
				btnAB.Primary()
			} else {
				btnAB.Outline()
			}
			btnBA := ui.Button(m.DirSyncDirectionBToA).Small().Hit(hitSFTPDirSyncDirBA, m.DirSyncDirectionBToA).Disabled(locked).Shrink(0)
			if d.direction == sftpclient.SyncBToA {
				btnBA.Primary()
			} else {
				btnBA.Outline()
			}
			ui.Spacer().Grow(1)
			ui.Checkbox(w.owner.pageFlag(d.deleteExtra), m.DirSyncDeleteExtra).
				Hit(hitSFTPDirSyncDeleteExtra, m.DirSyncDeleteExtra).
				Disabled(locked || d.comparing || d.deleteExtraBlocked()).Shrink(0)
		})
		if d.sourceIncomplete() {
			warn := m.DirSyncIncompleteSourceWarn
			if !d.compareResult.SourceIncomplete(d.direction) && !d.compareResult.RootIdentityVerified {
				warn = m.DirSyncUnverifiedRootsWarn
			}
			ui.Row().FillWidth().Shrink(0).Gap(6).Items(ui.Center).Children(func() {
				ui.Icon(lucideIcons[iconAlert]).Size(13, 13).Color(pal.warning).Shrink(0)
				ui.Text(warn).FontSize(theme.Metrics.FontSizeS).Color(pal.warning).Ellipsis().Grow(1)
			})
		} else if d.inventoryStale && !d.syncing {
			ui.Row().FillWidth().Shrink(0).Gap(6).Items(ui.Center).Children(func() {
				ui.Icon(lucideIcons[iconInfo]).Size(13, 13).Color(pal.warning).Shrink(0)
				ui.Text(m.DirSyncStaleWarn).FontSize(theme.Metrics.FontSizeS).Color(pal.warning).Ellipsis().Grow(1)
			})
		}
		if !d.sideA.local && !d.sideB.local {
			ui.Row().FillWidth().Shrink(0).Gap(8).Items(ui.Center).Children(func() {
				ui.Checkbox(w.owner.pageFlag(d.useDirect), m.DirSyncDirectTransfer).
					Hit(hitSFTPDirSyncDirect, m.DirSyncDirectTransfer).
					Disabled(locked || !d.directAvail).Shrink(0)
				routeLabel, routeColor := m.RelayRoute, pal.muted
				if d.directAvail {
					routeLabel, routeColor = m.DirectAvailable, pal.success
				}
				ui.Row().Height(20).Shrink(0).PadSides(0, 7, 0, 7).Items(ui.Center).Radius(cornerPx(10)).
					Background(withAlpha(routeColor, 0.13)).Border(1, withAlpha(routeColor, 0.28)).Children(func() {
					ui.Text(routeLabel).FontSize(11).Weight(gfx.WeightMedium).Color(routeColor).LineHeight(16)
				})
			})
		}
	})
}

func (w *sftpWindow) declareDirSyncExcludeRow(theme gfx.Theme) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow
	if !d.excludeBound {
		d.excludeField.Bind(&d.excludeEditor)
		d.excludeBound = true
	}
	ui.Row().Height(32).FillWidth().Shrink(0).Gap(8).Items(ui.Center).Children(func() {
		ui.Text(m.DirSyncExcludeLabel).FontSize(theme.Metrics.FontSizeS).Color(theme.MutedForeground).Shrink(0)
		ui.TextField(&d.excludeField, m.DirSyncExcludeLabel, m.DirSyncExcludePlaceholder, ui.WithID(hitSFTPDirSyncExclude)).
			Disabled(d.syncing).Grow(1)
		compareLabel := m.DirSyncCompare
		if d.comparing {
			compareLabel = m.DirSyncStopCompare
		}
		btn := ui.Button(compareLabel).Small().Hit(hitSFTPDirSyncCompare, compareLabel).Disabled(d.syncing).Shrink(0)
		if d.comparing {
			btn.Danger()
		} else {
			btn.Secondary()
		}
	})
}

func (w *sftpWindow) declareDirSyncFilterBar(pal *palette, theme gfx.Theme, counts dirSyncCounts) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow
	filterBtn := func(id gfx.ID, label string, active bool) {
		btn := ui.Button(label).XSmall().Hit(id, label).Shrink(0)
		if active {
			btn.Primary()
		} else {
			btn.Ghost()
		}
	}
	ui.Row().Height(28).FillWidth().Shrink(0).Gap(4).Items(ui.Center).Children(func() {
		filterBtn(hitSFTPDirSyncFilterAll, fmt.Sprintf(m.DirSyncFilterAllFmt, counts.total), d.filter == dirSyncFilterAll)
		filterBtn(hitSFTPDirSyncFilterNew, fmt.Sprintf(m.DirSyncFilterNewFmt, counts.newCount), d.filter == dirSyncFilterNew)
		filterBtn(hitSFTPDirSyncFilterChanged, fmt.Sprintf(m.DirSyncFilterChangedFmt, counts.changedCount), d.filter == dirSyncFilterChanged)
		filterBtn(hitSFTPDirSyncFilterMissing, fmt.Sprintf(m.DirSyncFilterMissingFmt, counts.missingCount), d.filter == dirSyncFilterMissing)
		if counts.failedCount > 0 || d.filter == dirSyncFilterFailed {
			filterBtn(hitSFTPDirSyncFilterFailed, fmt.Sprintf(m.DirSyncFilterFailedFmt, counts.failedCount), d.filter == dirSyncFilterFailed)
		}
		if d.hasCompare {
			identical := d.compareResult.IdenticalFiles + d.compareResult.IdenticalDirs
			ui.Text(fmt.Sprintf(m.DirSyncSummaryIdenticalFmt, identical)).
				FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Shrink(0).MarginSides(0, 0, 0, 6)
		}
		ui.Spacer().Grow(1)
		disableSelect := d.comparing || d.syncing || len(d.visible) == 0
		ui.Button(m.DirSyncSelectAll).XSmall().Ghost().Hit(hitSFTPDirSyncSelectAll, m.DirSyncSelectAll).Disabled(disableSelect).Shrink(0)
		ui.Button(m.DirSyncDeselectAll).XSmall().Ghost().Hit(hitSFTPDirSyncSelectNone, m.DirSyncDeselectAll).Disabled(disableSelect).Shrink(0)
	})
}

func (w *sftpWindow) declareDirSyncProgressBar(pal *palette, theme gfx.Theme) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow
	if !d.syncing && !d.syncFinished {
		return
	}
	ui.Column().FillWidth().Shrink(0).Gap(4).PadSides(6, 10, 6, 10).
		Background(pal.surfaceSoft).Radius(cornerPx(6)).Border(1, pal.line).Children(func() {
		var statusText string
		statusColor := pal.text
		switch {
		case d.syncing:
			done := d.syncDone + d.syncFailed
			statusText = fmt.Sprintf(m.DirSyncProgressFmt, done, d.syncTotal, formatBytes(d.syncBytesDone), formatBytes(d.syncBytesTotal))
		case d.syncCanceled:
			statusText = fmt.Sprintf(m.DirSyncCanceledFmt, d.syncDone)
			statusColor = pal.warning
		case d.syncFailed > 0:
			statusText = fmt.Sprintf(m.DirSyncCompletedWithErrorsFmt, d.syncDone, d.syncFailed)
			statusColor = pal.danger
		default:
			statusText = fmt.Sprintf(m.DirSyncCompletedFmt, d.syncDone)
			statusColor = pal.success
		}
		ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
			if d.syncing {
				ui.Spinner().Size(14, 14).Shrink(0)
			}
			ui.Text(statusText).FontSize(theme.Metrics.FontSizeS).Weight(gfx.WeightMedium).Color(statusColor).Ellipsis().Grow(1)
			if d.syncCurrent != "" && d.syncing {
				ui.Text(d.syncCurrent).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Ellipsis().Shrink(1)
			}
		})
		if d.directFallback {
			ui.Text(m.DirSyncDirectFallbackNote).FontSize(theme.Metrics.FontSizeS).Color(pal.warning).Ellipsis()
		}
		if d.syncing && d.syncTotal > 0 {
			ratio := float32(d.syncDone+d.syncFailed) / float32(d.syncTotal)
			if d.syncBytesTotal > 0 {
				byteRatio := float32(d.syncBytesDone) / float32(d.syncBytesTotal)
				if byteRatio > ratio {
					ratio = byteRatio
				}
			}
			if ratio < 0 {
				ratio = 0
			}
			if ratio > 1 {
				ratio = 1
			}
			ui.Row().Height(4).FillWidth().Background(pal.line).Radius(2).Clip().Children(func() {
				if ratio > 0 {
					ui.Slot().FillHeight().Grow(ratio).Background(pal.accent)
				}
				if ratio < 1 {
					ui.Slot().FillHeight().Grow(1 - ratio)
				}
			})
		}
	})
}

func (w *sftpWindow) declareDirSyncList(pal *palette, theme gfx.Theme) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow

	ui.Column().Grow(1).MinHeight(120).FillWidth().Clip().
		Background(w.owner.sftpPaneListBg()).Radius(cornerPx(6)).Border(1, pal.line).Children(func() {
		if d.comparing {
			ui.Column().Fill().Items(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
				ui.Spinner().Size(20, 20)
				ui.Text(fmt.Sprintf(m.DirSyncComparingFmt, d.compareProgress.EntriesA, d.compareProgress.EntriesB)).
					FontSize(theme.Metrics.FontSizeM).Color(pal.muted)
			})
			return
		}
		if d.compareErr != "" {
			ui.Column().Fill().Pad(16).Items(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
				ui.Icon(lucideIcons[iconAlert]).Size(20, 20).Color(pal.danger)
				ui.Text(d.compareErr).FontSize(theme.Metrics.FontSizeM).Color(pal.danger)
			})
			return
		}
		if d.hasCompare && len(d.plan) == 0 {
			ui.Column().Fill().Pad(16).Items(ui.Center).Justify(ui.Center).Gap(6).Children(func() {
				if d.compareResult.Incomplete() {
					ui.Icon(lucideIcons[iconAlert]).Size(20, 20).Color(pal.warning)
					ui.Text(m.DirSyncIncompleteIdenticalWarn).FontSize(theme.Metrics.FontSizeM).Color(pal.warning)
					return
				}
				ui.Icon(lucideIcons[iconCircleCheck]).Size(20, 20).Color(pal.success)
				ui.Text(fmt.Sprintf(m.DirSyncIdenticalFmt, d.compareResult.IdenticalFiles, d.compareResult.IdenticalDirs)).
					FontSize(theme.Metrics.FontSizeM).Color(pal.muted)
			})
			return
		}
		if len(d.visible) == 0 {
			ui.Column().Fill().Pad(16).Items(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(m.DirSyncNoMatchingFilter).FontSize(theme.Metrics.FontSizeM).Color(pal.muted)
			})
			return
		}
		ui.List(&d.list, len(d.visible), func(row ui.ListRow) {
			if row.Index < 0 || row.Index >= len(d.visible) {
				return
			}
			planIdx := d.visible[row.Index]
			if planIdx < 0 || planIdx >= len(d.plan) {
				return
			}
			w.declareDirSyncRow(row, planIdx, &d.plan[planIdx], pal, theme)
		}).Grow(1).FillWidth().PadSides(4, catalogBarGutter+4, 4, 4).
			AlwaysScrollbars().ScrollbarSize(catalogBarGutter).Label(m.DirSyncTitle)
	})
}

func (w *sftpWindow) declareDirSyncRow(row ui.ListRow, planIdx int, item *sftpclient.SyncPlanItem, pal *palette, theme gfx.Theme) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow

	badgeLabel, badgeColor := m.DirSyncBadgeKept, pal.muted
	switch item.Action {
	case sftpclient.SyncActionCopy:
		badgeLabel, badgeColor = m.DirSyncBadgeCopy, pal.success
	case sftpclient.SyncActionUpdate:
		badgeLabel, badgeColor = m.DirSyncBadgeUpdate, pal.accent
	case sftpclient.SyncActionDelete:
		badgeLabel, badgeColor = m.DirSyncBadgeDelete, pal.danger
	}

	var bg gfx.Color
	if ui.Canvas().Hovered() == row.ID {
		bg = pal.surfaceSoft
	}
	checkDisabled := d.syncing || d.comparing || item.Action == sftpclient.SyncActionNone
	displayPath := item.RelPath
	if item.IsDir {
		displayPath += "/"
	}
	pathColor := pal.text
	if item.Action == sftpclient.SyncActionNone {
		pathColor = pal.muted
	}

	row.Element.Height(dirSyncRowHeight).FillWidth().Shrink(0).PadX(8).Gap(8).
		Items(ui.Center).Background(bg).Radius(cornerPx(4)).Children(func() {
		ui.Checkbox(w.owner.pageFlag(item.Selected), "").
			Hit(hitSFTPDirSyncRowChecks.At(planIdx), displayPath).
			Disabled(checkDisabled).Shrink(0)
		ui.Row().Height(20).Shrink(0).PadSides(0, 6, 0, 6).Items(ui.Center).Radius(cornerPx(4)).
			Background(withAlpha(badgeColor, 0.14)).Children(func() {
			ui.Text(badgeLabel).FontSize(11).Weight(gfx.WeightMedium).Color(badgeColor).LineHeight(16)
		})
		ui.Text(displayPath).FontSize(theme.Metrics.FontSizeS).Color(pathColor).Ellipsis().Grow(1)
		switch item.State {
		case sftpclient.SyncItemRunning:
			label := m.DirSyncStatusRunning
			if item.BytesTotal > 0 {
				pct := int(item.BytesDone * 100 / item.BytesTotal)
				label = fmt.Sprintf("%s %d%%", m.DirSyncStatusRunning, pct)
			}
			ui.Text(label).FontSize(theme.Metrics.FontSizeS).Color(pal.accent).Shrink(0)
		case sftpclient.SyncItemDone:
			ui.Icon(lucideIcons[iconCheck]).Size(13, 13).Color(pal.success).Shrink(0)
			ui.Text(m.DirSyncStatusDone).FontSize(theme.Metrics.FontSizeS).Color(pal.success).Shrink(0)
		case sftpclient.SyncItemFailed:
			errText := m.DirSyncStatusFailed
			if item.Err != "" {
				errText = item.Err
			}
			ui.Text(errText).FontSize(theme.Metrics.FontSizeS).Color(pal.danger).
				MaxWidth(240).Ellipsis().Shrink(0).
				HitWith(gfx.ID{}, errText, gfx.HitOptions{Hint: errText, SkipFocus: true})
		default:
			if meta := formatSyncDiffMeta(item); meta != "" {
				ui.Text(meta).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Shrink(0)
			}
		}
	})
}

func (w *sftpWindow) declareDirSyncFooter(pal *palette, theme gfx.Theme, counts dirSyncCounts) {
	d := &w.dirSync
	m := w.owner.messages.SFTPWindow

	ui.Row().Fill().Gap(8).Items(ui.Center).Children(func() {
		if d.hasCompare && len(d.plan) > 0 {
			summary := fmt.Sprintf(m.DirSyncPlannedSummaryFmt, counts.selectedCopy, counts.selectedUpd, counts.selectedDel, formatBytes(counts.selectedBytes))
			ui.Text(summary).FontSize(theme.Metrics.FontSizeS).Color(pal.muted).Ellipsis().Grow(1)
		} else {
			ui.Spacer().Grow(1)
		}
		if d.syncing {
			ui.Button(m.DirSyncCancelSync).Danger().Hit(hitSFTPDirSyncCancelSync, m.DirSyncCancelSync).Shrink(0)
			return
		}
		if counts.retryableFailCnt > 0 {
			retryLabel := fmt.Sprintf(m.DirSyncRetryFailedFmt, counts.retryableFailCnt)
			ui.Button(retryLabel).Primary().Hit(hitSFTPDirSyncRetry, retryLabel).Shrink(0)
		}
		ui.Button(w.owner.messages.LabelWindowClose).Secondary().Hit(hitSFTPDirSyncClose, w.owner.messages.LabelWindowClose).Shrink(0)
		syncLabel := fmt.Sprintf(m.DirSyncStartBtnFmt, counts.selectedTotal)
		btn := ui.Button(syncLabel).Hit(hitSFTPDirSyncStart, syncLabel).
			Disabled(d.comparing || !d.hasCompare || d.inventoryStale || counts.selectedTotal == 0).Shrink(0)
		if counts.selectedDel > 0 {
			btn.Danger()
		} else {
			btn.Primary()
		}
	})
}

func (w *sftpWindow) clickDirSync(id gfx.ID) bool {
	d := &w.dirSync
	if !d.open {
		return false
	}
	d.syncInputInvalidation()
	if planIdx, ok := id.In(hitSFTPDirSyncRowChecks); ok {
		d.toggleItemSelected(planIdx)
		return true
	}
	switch id {
	case hitSFTPDirSyncClose, hitSFTPDirSyncDismiss:
		if !d.syncing {
			w.closeDirSync()
		}
		return true
	case hitSFTPDirSyncDirAB:
		w.setDirSyncDirection(sftpclient.SyncAToB)
		return true
	case hitSFTPDirSyncDirBA:
		w.setDirSyncDirection(sftpclient.SyncBToA)
		return true
	case hitSFTPDirSyncDeleteExtra:
		d.setDeleteExtra(!d.deleteExtra)
		return true
	case hitSFTPDirSyncDirect:
		if !d.syncing && d.directAvail {
			d.useDirect = !d.useDirect
		}
		return true
	case hitSFTPDirSyncCompare:
		if d.comparing {
			if d.compareCancel != nil {
				d.compareCancel()
				d.compareCancel = nil
			}
			d.comparing = false
		} else {
			w.startDirSyncCompare()
		}
		return true
	case hitSFTPDirSyncFilterAll:
		d.filter = dirSyncFilterAll
		d.rebuildVisible()
		return true
	case hitSFTPDirSyncFilterNew:
		d.filter = dirSyncFilterNew
		d.rebuildVisible()
		return true
	case hitSFTPDirSyncFilterChanged:
		d.filter = dirSyncFilterChanged
		d.rebuildVisible()
		return true
	case hitSFTPDirSyncFilterMissing:
		d.filter = dirSyncFilterMissing
		d.rebuildVisible()
		return true
	case hitSFTPDirSyncFilterFailed:
		d.filter = dirSyncFilterFailed
		d.rebuildVisible()
		return true
	case hitSFTPDirSyncSelectAll:
		d.selectAllVisible(true)
		return true
	case hitSFTPDirSyncSelectNone:
		d.selectAllVisible(false)
		return true
	case hitSFTPDirSyncStart:
		w.startDirSync(false)
		return true
	case hitSFTPDirSyncRetry:
		w.startDirSync(true)
		return true
	case hitSFTPDirSyncCancelSync:
		if d.syncing && d.syncCancel != nil {
			d.syncCancel()
		}
		return true
	}
	return true
}

func (w *sftpWindow) dirSyncKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	d := &w.dirSync
	if !d.open {
		return gfx.EventResult{}, false
	}
	handled := gfx.EventResult{Handled: true, Repaint: true}
	if event.Key == gfx.KeyEscape && !event.Repeat {
		if d.syncing {
			return handled, true
		}
		if d.comparing {
			if d.compareCancel != nil {
				d.compareCancel()
				d.compareCancel = nil
			}
			d.comparing = false
			return handled, true
		}
		w.closeDirSync()
		return handled, true
	}
	if event.Key == gfx.KeyEnter && !event.Repeat && event.Target == hitSFTPDirSyncExclude {
		if _, composing := d.excludeEditor.Composition(); !composing && !d.syncing {
			w.startDirSyncCompare()
		}
		return handled, true
	}
	if event.Target == hitSFTPDirSyncExclude {
		return gfx.EventResult{}, true
	}
	return gfx.EventResult{}, true
}

func (w *sftpWindow) dirSyncTextInput(ctx app.TextInputContext) *app.TextInput {
	d := &w.dirSync
	if !d.open || d.syncing || ctx.ID != hitSFTPDirSyncExclude {
		return nil
	}
	d.excludeInput = app.TextInput{Editor: &d.excludeEditor}
	return &d.excludeInput
}
