package rdp

// ClipboardFileVersions returns both ends from the same protocol snapshot.
func (session *Session) ClipboardFileVersions() (first, last uint64) {
	status := session.client.ClipboardOfferStatus()
	return status.FileOfferStart, status.Version
}
