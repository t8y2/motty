//go:build !linux && !darwin && !windows

package rdpdr

// diskSpace is unknown here; the drive reports a large volume instead.
func diskSpace(string) (total, free uint64, ok bool) { return 0, 0, false }

// canUnlink is left to the delete itself here.
func canUnlink(string, string) bool { return true }
