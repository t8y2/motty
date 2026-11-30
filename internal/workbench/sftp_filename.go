package workbench

import (
	"motty/internal/charset"
	"motty/internal/sftpclient"
)

// The panel keeps server paths and entry names as bytes. A decoded label is
// only used for display and Unicode input; selecting a row still addresses
// exactly the bytes returned by the server.
func (folder *sftpFolder) displayFilename(raw string) string {
	return charset.DecodeFilename(raw, folder.filenameEncoding)
}

func (folder *sftpFolder) remotePathFromInput(display string) (string, error) {
	if display == folder.displayFilename(folder.path) {
		return folder.path, nil
	}
	return charset.EncodeFilename(display, folder.filenameEncoding)
}

func prepareRemoteSFTPRows(rows []sftpRow, entries []sftpclient.Entry, encoding string) []sftpRow {
	rows = prepareSFTPRows(rows, entries)
	if encoding != "" && encoding != charset.UTF8 {
		for index := range rows {
			rows[index].cells[1] = charset.DecodeFilename(rows[index].entry.Name, encoding)
		}
	}
	return rows
}

func (row *sftpRow) filenameLabel() string {
	if row.cells[1] != "" {
		return row.cells[1]
	}
	return row.entry.Name
}
