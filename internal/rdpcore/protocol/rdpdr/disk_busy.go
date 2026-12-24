//go:build !js

package rdpdr

import (
	"errors"
	"syscall"
)

// isExecutableBusy reports whether opening the file failed because it is a
// running executable, which the directory then decides about.
func isExecutableBusy(err error) bool {
	return errors.Is(err, syscall.ETXTBSY)
}
