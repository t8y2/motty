//go:build js && wasm

package configstore

import "errors"

// isBusyError is always false on the browser target: it has no SQLite driver,
// so a store there fails to open rather than contending on a lock.
func isBusyError(error) bool { return false }

// IsCorrupt reports a damaged store on the browser target without a SQLite driver.
func IsCorrupt(err error) bool { return errors.Is(err, ErrCorrupt) }
