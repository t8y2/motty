package workbench

import "fmt"

// autoHostLabel names a host whose form left the name empty: the destination it
// connects to, with the port when that is not the protocol's own. The host list,
// copy actions, autofill rules and agent hand-offs all read the name, and a
// saved host without one is dropped on the next start (see decodeHosts), so a
// host left unnamed is named after where it goes rather than refused.
func autoHostLabel(host Host) string {
	if host.Protocol == protocolLocal {
		if name := localShellBaseName(host.Address); name != "" {
			return name
		}
		if name, _ := localMachineName(); name != "" {
			return name
		}
		return "Local"
	}
	if host.Port == 0 || host.Port == host.defaultPort() {
		return host.Address
	}
	return fmt.Sprintf("%s:%d", host.Address, host.Port)
}
