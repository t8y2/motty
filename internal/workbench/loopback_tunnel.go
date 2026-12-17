package workbench

import (
	"motty/internal/sshconn"
)

// loopbackTunnel reports the ephemeral host opened from a local bastion tunnel
// file. A saved host on 127.0.0.1 keeps the ordinary connection policy: the
// tunnel rules are for the one-shot file, not for every local password host.
func loopbackTunnel(host Host) bool {
	return host.isSSH() && host.tunnel
}

// disableKeepAliveForTunnel clears keepalive on a loopback tunnel connection.
func disableKeepAliveForTunnel(host Host, config *sshconn.Config) {
	if loopbackTunnel(host) {
		config.KeepAlive = sshconn.KeepAliveConfig{}
	}
}
