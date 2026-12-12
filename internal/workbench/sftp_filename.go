package workbench

import (
	"fmt"
	"unicode/utf8"

	"motty/internal/charset"
	"motty/internal/sftpclient"
)

// A server's file names are bytes, in the encoding its host is set to. The
// panel keeps those bytes in paths and entries, so a row addresses exactly the
// file the server listed, and turns them into text only where people read or
// type them: displayFilename for what is shown, remoteFilename for what is
// typed or comes from this computer. A name that is not in the host's encoding
// (a UTF-8 name on a GBK host) is shown and written as it is.
func (folder *sftpFolder) displayFilename(raw string) string {
	return charset.DecodeFilename(raw, folder.filenameEncoding)
}

// remoteFilename is the server's bytes for a name or path typed here or taken
// from this computer.
func (folder *sftpFolder) remoteFilename(text string) (string, error) {
	return charset.EncodeFilename(text, folder.filenameEncoding)
}

// remotePathFromInput is the server path for the path field's text. The text
// the field was given unchanged is the folder's own path, kept byte for byte.
func (folder *sftpFolder) remotePathFromInput(display string) (string, error) {
	return folder.remoteFilenameFromInput(display, folder.path)
}

func (folder *sftpFolder) remoteFilenameFromInput(display, original string) (string, error) {
	initial := folder.displayFilename(original)
	// The editor shows each undecodable byte as U+FFFD. Preserve the
	// original bytes when the user leaves that displayed text alone.
	if display == initial || (!utf8.ValidString(initial) && display == string([]rune(initial))) {
		return original, nil
	}
	return folder.remoteFilename(display)
}

// sftpNameEncodingError is the message for a typed name the server's encoding
// cannot hold.
func (state *State) sftpNameEncodingError(view *sftpView, name string) string {
	return fmt.Sprintf(state.messages.SFTPErrNameEncodingFmt, name, view.filenameEncoding)
}

// adoptSFTPFilenameEncoding follows the host's encoding setting: the rows read
// next and the folder transfers started next use it.
func (view *sftpView) adoptSFTPFilenameEncoding(encoding string) {
	if encoding == charset.UTF8 {
		encoding = ""
	}
	view.filenameEncoding = encoding
	if view.worker != nil {
		view.worker.SetFilenameEncoding(encoding)
	}
}

func prepareRemoteSFTPRows(rows []sftpRow, entries []sftpclient.Entry, encoding string) []sftpRow {
	rows = prepareSFTPRows(rows, entries)
	if encoding != "" {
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
