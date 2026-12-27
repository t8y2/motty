//go:build !linux

package selfupdate

import "errors"

const RPMCommand = "install-rpm"

func rpmInstalled(string) bool  { return false }
func (job Job) applyRPM() error { return errors.New("RPM installation is only supported on Linux") }
func RunPrivilegedRPM(string, string, string) error {
	return errors.New("RPM installation is only supported on Linux")
}
