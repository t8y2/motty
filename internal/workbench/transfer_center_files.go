package workbench

import (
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
		if note := state.transferFileNoteText(file); note != "" {
			color := pal.danger
			if file.State == sftpclient.TransferSkipped {
				color = pal.muted
			}
			ui.Text(note).Color(color).FontSize(metrics.FontSizeS).Grow(1).MinWidth(0).Ellipsis()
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
	center := &state.transfers
	row, index := center.rowAt(index)
	if index < 0 {
		if row.entry < 0 {
			return center.groups[row.group].label
		}
		return center.entries[row.entry].rowName
	}
	parent := &center.entries[row.entry]
	file, ok := parent.snapshot.Files.At(index)
	if !ok {
		return ""
	}
	name := file.Path + ", " + state.transferFileLabel(parent, file)
	if note := state.transferFileNoteText(file); note != "" {
		name += ", " + note
	}
	return name
}
