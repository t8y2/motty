package workbench

import (
	"strings"
	"testing"
)

// The tip of a container's ports cell lists every published port, which the
// cell's pills cannot all show, once for IPv4 and IPv6 together, then the
// networks and the ID.
func TestAContainerPortsTipListsEveryPublishedPort(t *testing.T) {
	state := newTestState(t, Options{})
	record := &remoteRow{
		containerID: "9a4f1b2c8e01",
		ports:       "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp, 127.0.0.1:8443->443/tcp, 9000/tcp",
		networks:    "shop_default,metrics",
	}
	m := state.messages.Tools
	want := strings.Join([]string{
		m.RemoteContainerPortsTitle,
		"  8080 → 80/tcp",
		"  127.0.0.1:8443 → 443/tcp",
		"  9000/tcp",
		strings.Replace(m.RemoteContainerNetworksFmt, "%s", "shop_default, metrics", 1),
		"ID: 9a4f1b2c8e01",
	}, "\n")
	if got := state.remoteContainerPortsTip(record); got != want {
		t.Fatalf("tip:\n%s\nwant:\n%s", got, want)
	}
}

// A container on the host network publishes nothing: its tip says the ports it
// listens on are the host's, and one on no network says it publishes none.
func TestAContainerPortsTipExplainsTheHostNetwork(t *testing.T) {
	state := newTestState(t, Options{})
	m := state.messages.Tools
	host := state.remoteContainerPortsTip(&remoteRow{containerID: "3c8e7a1f4b02", networks: "host"})
	if !strings.HasPrefix(host, m.RemoteContainerHostNetworkTip+"\n") || !strings.HasSuffix(host, "ID: 3c8e7a1f4b02") {
		t.Fatalf("host network tip: %q", host)
	}
	if !remoteHostNetwork("host") || !remoteHostNetwork("bridge, host") || remoteHostNetwork("hostnet") || remoteHostNetwork("") {
		t.Fatal("remoteHostNetwork misreads the networks")
	}
	none := state.remoteContainerPortsTip(&remoteRow{containerID: "7d2b5c9e1a03", networks: "bridge"})
	if !strings.HasPrefix(none, m.RemoteContainerNoPorts+"\n") {
		t.Fatalf("no ports tip: %q", none)
	}
}
