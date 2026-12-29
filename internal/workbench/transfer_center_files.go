package workbench

import (
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/workbench/icons"
)

// Keep only parent tasks in rows. A folder can contain many more files than
// the transfer history and only the visible children need to be read.
func (view *transferCenterView) locateFolder(entries []transferEntry) {
	view.firstFileRow, view.fileRows = 0, 0
	if view.expandedFolder == 0 {
		return
	}
	for index, row := range view.rows {
		if row.entry >= 0 && entries[row.entry].id == view.expandedFolder {
			view.firstFileRow = index + 1
			view.countFolderFiles(entries)
			return
		}
	}
}

func (view *transferCenterView) countFolderFiles(entries []transferEntry) {
	if view.firstFileRow > 0 {
		parent := view.rows[view.firstFileRow-1]
		view.fileRows = entries[parent.entry].snapshot.Files.Len()
	}
}

func (view *transferCenterView) rowAt(index int) (transferRow, int) {
	if view.fileRows > 0 && index >= view.firstFileRow {
		if file := index - view.firstFileRow; file < view.fileRows {
			return view.rows[view.firstFileRow-1], file
		}
		index -= view.fileRows
	}
	return view.rows[index], -1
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
	case sftpclient.TransferSkipped:
		return m.Skipped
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
	label := state.transferFileLabel(parent, file)
	pal := state.pal
	row.Element.PadX(32)
	if row.Focused() {
		row.Element.Radius(radius.control).Border(1.5, pal.focus)
	}
	row.Element.Children(func() {
		ui.Icon(icons.File).Size(15, 15).Color(pal.muted).Shrink(0)
		ui.Text(file.Path).Color(pal.text).FontSize(metrics.FontSizeS).Grow(1).MinWidth(0).Ellipsis()
		if file.Error != "" {
			ui.Text(file.Error).Color(pal.danger).FontSize(metrics.FontSizeS).Grow(1).MinWidth(0).Ellipsis()
		}
		ui.Text(label).Color(pal.muted).FontSize(metrics.FontSizeS).Shrink(0)
	})
}

func (state *State) transferFileLabel(parent *transferEntry, file sftpclient.TransferFileDetail) string {
	label := state.transferStateLabel(file.State)
	if file.State == sftpclient.TransferQueued || file.State == sftpclient.TransferRunning {
		switch parent.snapshot.State {
		case sftpclient.TransferCanceled, sftpclient.TransferPaused, sftpclient.TransferInterrupted:
			label = state.transferStateLabel(parent.snapshot.State)
		case sftpclient.TransferFailed, sftpclient.TransferCompleted:
			label = state.messages.Transfers.NotTransferred
		}
	}
	return label
}

func (state *State) transferRowName(index int) string {
	return state.transferRowNameFor(&state.transfers.transferCenterView, index)
}

func (state *State) transferRowNameFor(view *transferCenterView, index int) string {
	entries := state.transfers.entries
	row, fileIndex := view.rowAt(index)
	if fileIndex < 0 {
		if row.entry < 0 {
			return view.groups[row.group].label
		}
		return entries[row.entry].rowName
	}
	parent := &entries[row.entry]
	file, ok := parent.snapshot.Files.At(fileIndex)
	if !ok {
		return ""
	}
	name := file.Path + ", " + state.transferFileLabel(parent, file)
	if file.Error != "" {
		name += ", " + file.Error
	}
	return name
}
