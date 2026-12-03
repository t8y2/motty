package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/workbench/icons"
)

// Keep only parent tasks in rows. A folder can contain many more files than
// the transfer history and only the visible children need to be read.
func (center *transferCenter) locateFolder() {
	center.firstFileRow, center.fileRows = 0, 0
	if center.expandedFolder == 0 {
		return
	}
	for index, row := range center.rows {
		if row.entry >= 0 && center.entries[row.entry].id == center.expandedFolder {
			center.firstFileRow = index + 1
			center.countFolderFiles()
			return
		}
	}
}

func (center *transferCenter) countFolderFiles() {
	if center.firstFileRow > 0 {
		parent := center.rows[center.firstFileRow-1]
		center.fileRows = center.entries[parent.entry].snapshot.Files.Len()
	}
}

func (center *transferCenter) rowAt(index int) (transferRow, int) {
	if center.fileRows > 0 && index >= center.firstFileRow {
		if file := index - center.firstFileRow; file < center.fileRows {
			return center.rows[center.firstFileRow-1], file
		}
		index -= center.fileRows
	}
	return center.rows[index], -1
}

func (state *State) transferStateLabel(phase sftpclient.TransferState) string {
	m := &state.messages.Transfers
	switch phase {
	case sftpclient.TransferRunning:
		return m.Running
	case sftpclient.TransferPaused:
		return m.Paused
	case sftpclient.TransferCompleted:
		return m.Completed
	case sftpclient.TransferFailed:
		return m.Failed
	case sftpclient.TransferCanceled:
		return m.Canceled
	case sftpclient.TransferInterrupted:
		return m.Interrupted
	default:
		return m.Queued
	}
}

func (state *State) declareTransferFile(row ui.ListRow, parent *transferEntry, index int) {
	file, ok := parent.snapshot.Files.At(index)
	if !ok {
		return
	}
	label := state.transferStateLabel(file.State)
	if file.State == sftpclient.TransferQueued || file.State == sftpclient.TransferRunning {
		switch parent.snapshot.State {
		case sftpclient.TransferCanceled, sftpclient.TransferPaused, sftpclient.TransferInterrupted:
			label = state.transferStateLabel(parent.snapshot.State)
		case sftpclient.TransferFailed, sftpclient.TransferCompleted:
			label = state.messages.Transfers.NotTransferred
		}
	}
	pal := state.pal
	hint := file.Path
	if file.Error != "" {
		hint = file.Error
	}
	row.Element.PadX(32).HitWith(row.ID, file.Path, gfx.HitOptions{Role: gfx.RoleStatus, SkipFocus: true, Description: label, Hint: hint}).Children(func() {
		ui.Icon(row.C, icons.File).Size(15, 15).Color(pal.muted).Shrink(0)
		ui.Text(row.C, file.Path).Color(pal.text).FontSize(metrics.FontSizeS).Grow(1).MinWidth(0).Ellipsis()
		if file.Error != "" {
			ui.Text(row.C, file.Error).Color(pal.danger).FontSize(metrics.FontSizeS).Grow(1).MinWidth(0).Ellipsis()
		}
		ui.Text(row.C, label).Color(pal.muted).FontSize(metrics.FontSizeS).Shrink(0)
	})
}
