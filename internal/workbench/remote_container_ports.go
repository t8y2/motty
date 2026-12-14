package workbench

import (
	"fmt"
	"slices"
	"strings"
)

// remoteContainerPortsColumn is the containers table's column that shows the
// published ports, or the short ID of a container that publishes none.
const remoteContainerPortsColumn = 5

// remoteHostNetwork reports whether docker ps' networks put the container on
// the host network, where it publishes nothing and listens on the host's ports.
func remoteHostNetwork(networks string) bool {
	for _, network := range strings.Split(networks, ",") {
		if strings.TrimSpace(network) == "host" {
			return true
		}
	}
	return false
}

// remoteContainerPortsTip is the tip of a container's ports cell: every
// published port on its own line, which the cell's few pills cannot all show;
// or that the container is on the host network; or that it publishes nothing,
// with its whole ID. The networks it is on follow.
func (state *State) remoteContainerPortsTip(record *remoteRow) string {
	m := state.messages.Tools
	var lines []string
	ports := strings.TrimSpace(record.ports)
	switch {
	case ports != "":
		lines = append(lines, m.RemoteContainerPortsTitle)
		for _, port := range remoteContainerPortList(ports) {
			lines = append(lines, "  "+strings.ReplaceAll(port, "->", " → "))
		}
	case remoteHostNetwork(record.networks):
		lines = append(lines, m.RemoteContainerHostNetworkTip)
	default:
		lines = append(lines, m.RemoteContainerNoPorts)
	}
	if networks := strings.TrimSpace(record.networks); networks != "" {
		lines = append(lines, fmt.Sprintf(m.RemoteContainerNetworksFmt, strings.ReplaceAll(networks, ",", ", ")))
	}
	if record.containerID != "" {
		lines = append(lines, "ID: "+record.containerID)
	}
	return strings.Join(lines, "\n")
}

// remoteContainerPortList splits docker ps' ports into one entry each. A port
// published on every address, which docker lists once as 0.0.0.0 and once as
// [::], is one entry without the address; one bound to a single address keeps
// it.
func remoteContainerPortList(ports string) []string {
	var list []string
	for _, port := range strings.Split(ports, ",") {
		port = strings.TrimSpace(port)
		for _, address := range [...]string{"0.0.0.0:", "[::]:", ":::"} {
			port = strings.TrimPrefix(port, address)
		}
		if port != "" && !slices.Contains(list, port) {
			list = append(list, port)
		}
	}
	return list
}
