package workbench

import (
	"fmt"
	"path"
	"path/filepath"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hitDownloadFailures = tree.ID(transferCenterHits, "download-failures")
	hitDownloadBack     = tree.ID(transferCenterHits, "download-back")
	hitDownloadList     = tree.ID(transferCenterHits, "download-list")
	hitDownloadSummary  = tree.ID(transferCenterHits, "download-summary")
	hitDownloadFailure  = tree.Sub(transferCenterHits, tree.Name("download-failure"))
)

func (state *State) downloadSummary(r *downloadReport) string {
	m := state.messages.Transfers
	text := fmt.Sprintf(m.DownloadResultFmt, r.total, r.completed, r.failed)
	if r.rejected > 0 {
		text += fmt.Sprintf(m.NotQueuedFmt, r.rejected)
	}
	if r.canceled > 0 {
		text += fmt.Sprintf(" · %s %d", m.Canceled, r.canceled)
	}
	if r.interrupted > 0 {
		text += fmt.Sprintf(" · %s %d", m.Interrupted, r.interrupted)
	}
	if pending := r.unfinished(); pending > 0 {
		text += fmt.Sprintf(m.UnfinishedFmt, pending)
	}
	return text
}

// Keep reports reachable while an unrelated transfer is running or paused.
// History filters continue to describe exactly the rows below.
func (state *State) declareDownloadResult(width float32) {
	state.declareDownloadResultFor(&state.transfers.transferCenterView, width)
}

func (state *State) declareDownloadResultFor(view *transferCenterView, width float32) {
	m, pal := state.messages.Transfers, state.pal
	dv := state.downloadViewFor(view)
	reports, selected, reviewing := dv.reports, &dv.selected, dv.reviewing
	if *selected == nil {
		return
	}
	ui.Row().Height(58).Shrink(0).FillWidth().PadX(10).Gap(8).Items(ui.Center).
		Radius(radius.surface).Border(1, pal.line).Background(withAlpha(pal.surfaceHot, 0.28)).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(2).Children(func() {
			title := func(r *downloadReport) string {
				label := m.DownloadBatch + " " + r.label
				host := state.transferRowHost(&transferEntry{server: r.server, address: r.address})
				if host != "" {
					label += " · " + host
				}
				if len(reports) > 1 && r.failed > 0 {
					label += fmt.Sprintf(" · %s %d", m.Failed, r.failed)
				}
				return label
			}
			if len(reports) > 1 && !reviewing {
				ui.Select(selected, reports, title).Small().Height(25).FillWidth().Label(m.DownloadResults)
			} else {
				ui.Text(title(*selected)).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().FillWidth()
			}
			summary := state.downloadSummary(*selected)
			ui.Text(summary).FontSize(metrics.FontSizeM).Weight(gfx.WeightBold).Color(pal.text).Ellipsis().FillWidth().
				HitWith(hitDownloadSummary, summary, gfx.HitOptions{Role: gfx.RoleStatus, Hint: summary, SkipFocus: true})
		})
		if reviewing {
			state.declareTransferAction(hitDownloadBack, iconChevronLeft, state.messages.SFTPWindow.Back, false, false, false)
		} else if (*selected).failed+(*selected).rejected > 0 {
			if width < 420 {
				state.declareIconButton(hitDownloadFailures, iconChevronRight, m.ViewFailures, false, iconButtonDanger).Size(28, 28)
			} else {
				state.declareTransferAction(hitDownloadFailures, iconChevronRight, m.ViewFailures, false, true, false)
			}
		}
	})
}

func (state *State) declareDownloadFailures() {
	state.declareDownloadFailuresFor(&state.transfers.transferCenterView)
}

func (state *State) declareDownloadFailuresFor(view *transferCenterView) {
	m := state.messages.Transfers
	dv := state.downloadViewFor(view)
	r := dv.selected
	if r != nil && (dv.rowsRevision != r.failuresRevision || len(dv.rows) != len(r.failures)) {
		dv.refreshRows()
	}
	if r == nil {
		return
	}
	if missing := r.failed + r.rejected - len(dv.rows); missing > 0 {
		ui.Text(fmt.Sprintf(m.MissingFailuresFmt, missing)).Color(state.pal.warning).FontSize(metrics.FontSizeS).FillWidth()
	}
	if len(dv.rows) == 0 {
		if r.failed+r.rejected == 0 && r.unfinished() == 0 {
			ui.Text(m.NoFailures).FontSize(metrics.FontSizeS).Color(state.pal.muted)
		}
		return
	}
	ui.List(&dv.list, len(dv.rows), func(row ui.ListRow) {
		state.declareDownloadFailureFor(r, dv.rows, row)
	}).Grow(1).MinHeight(0).FillWidth().
		Label(m.ViewFailures).AlwaysScrollbars().ScrollbarSize(10).
		HitWith(hitDownloadList, m.ViewFailures, gfx.HitOptions{Role: gfx.RoleGroup})
}

func (state *State) declareDownloadFailureFor(r *downloadReport, rows []int, row ui.ListRow) {
	center, pal := &state.transfers, state.pal
	index := rows[row.Index]
	f, ok := r.failures[index]
	if !ok {
		return
	}
	detail := f.source + " → " + f.destination + "\n" + f.reason
	m := state.messages.Transfers
	name, target := path.Base(f.source), f.destination
	// The filename above the paths applies to both directories unless the
	// local copy was renamed (for example, by Keep Both).
	if filepath.Base(target) == name {
		target = filepath.Dir(target)
	}
	row.Element.Height(96).FillWidth().PadX(8).Gap(8).Items(ui.Center).Children(func() {
		ui.Column().Grow(1).MinWidth(0).Gap(2).
			HitWith(hitDownloadFailure.At(index), detail, gfx.HitOptions{Role: gfx.RoleGroup, Hint: detail, SkipFocus: true}).
			Children(func() {
				ui.Text(name).FontSize(metrics.FontSizeM).Weight(gfx.WeightBold).Color(pal.text).Ellipsis().FillWidth()
				ui.Text(m.RemotePath + "  " + path.Dir(f.source)).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().FillWidth()
				ui.Text(m.LocalPath + "  " + target).FontSize(metrics.FontSizeS).Color(pal.muted).Ellipsis().FillWidth()
				ui.Text(state.sftpErrorText(f.reason)).FontSize(metrics.FontSizeS).Color(pal.danger).Ellipsis().FillWidth()
			})
		for i := range center.entries {
			e := &center.entries[i]
			if e.download.report == r && e.download.index == index && transferRetryEligible(e, false) {
				state.declareTransferAction(hitTransfersRetry.At(e.id), iconRefresh, state.messages.Transfers.Retry, false, false, false)
				break
			}
		}
	})
}
