//go:build !js

package workbench

import "motty/internal/sshconn"

// defaultDial opens a direct SSH transport for hosts that do not provide one.
func defaultDial(config sshconn.Config) Connection { return realConn{sshconn.Dial(config)} }
