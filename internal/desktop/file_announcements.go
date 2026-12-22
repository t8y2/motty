package desktop

// FileAnnouncements identifies the span of announcements for a file selection.
// The last version is also the current ClipboardOfferStatus version. A zero
// first version means there is no remote announcement to continue.
type FileAnnouncements interface {
	ClipboardFileVersions() (first, last uint64)
}
