//go:build js && wasm

package rdpdr

// isExecutableBusy reports whether opening the file failed because it is a
// running executable. A browser page serves no local drives, so the case does
// not arise there.
func isExecutableBusy(error) bool { return false }
