//go:build js && wasm

package configstore

// isBusyError is always false on the browser target: it has no SQLite driver,
// so a store there fails to open rather than contending on a lock.
func isBusyError(error) bool { return false }
