//go:build js

package workbench

import "motty/internal/sshconn"

// defaultDial has no transport in the browser: the page's Options always sets
// Dial to the relay session adapter.
func defaultDial(sshconn.Config) Connection { return nil }
