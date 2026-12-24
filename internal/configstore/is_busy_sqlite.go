//go:build !js

package configstore

import (
	"errors"

	"motty/internal/sqlitefile"
)

// IsCorrupt includes damage SQLite discovers after the store has opened.
func IsCorrupt(err error) bool {
	return errors.Is(err, ErrCorrupt) || sqlitefile.IsCorrupt(err)
}

func isBusyError(err error) bool { return sqlitefile.IsBusy(err) }
