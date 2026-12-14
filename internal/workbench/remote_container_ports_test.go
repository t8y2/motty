package workbench

import (
	"strings"
	"testing"
)

// The tip of a container's ports cell lists every published port, which the
// cell's pills cannot all show: one published on every address once for IPv4
// and IPv6 together, one bound to 127.0.0.1 alone with its address. The
// networks follow.
func TestAContainerPortsTipListsEveryPublishedPort(t *testing.T) {
	state := newTestState(t, Options{})
	record := &remoteRow{
		containerID: "9a4f1b2c8e01",
		ports:       "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp, 127.0.0.1:8443->443/tcp, 0.0.0.0:8443->443/tcp, 9000/tcp",
		networks:    "shop_default,metrics",
	}
	tip := state.remoteContainerPortsTip(record)
	lines := strings.Split(tip, "\n")
	m := state.messages.Tools
	if lines[0] != m.RemoteContainerPortsTitle {
		t.Fatalf("tip does not open with the ports title:\n%s", tip)
	}
	for _, port := range []string{"8080 → 80/tcp", "127.0.0.1:8443 → 443/tcp", "8443 → 443/tcp", "9000/tcp"} {
		count := 0
		for _, line := range lines {
			if strings.TrimSpace(line) == port {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("port %q is on %d lines of the tip, want 1:\n%s", port, count, tip)
		}
	}
	if strings.Contains(tip, "0.0.0.0") || strings.Contains(tip, "[::]") {
		t.Fatalf("tip keeps the every-address prefix:\n%s", tip)
	}
	if !strings.Contains(tip, "shop_default, metrics") {
		t.Fatalf("tip leaves out the networks:\n%s", tip)
	}
}

// The ports cell's pills come from the same list: a port bound to 127.0.0.1
// alone is not folded into the one published on every address.
func TestAContainerPortListKeepsALocalOnlyBinding(t *testing.T) {
	got := remoteContainerPortList("0.0.0.0:7000->7000/tcp, [::]:7000->7000/tcp, 127.0.0.1:7000->7000/udp, 127.0.0.1:7001->7001/tcp")
	want := []string{"7000->7000/tcp", "127.0.0.1:7000->7000/udp", "127.0.0.1:7001->7001/tcp"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("port list = %q, want %q", got, want)
	}
}

// A container on the host network publishes nothing: its tip says the ports it
// listens on are the host's, and one on no network says it publishes none.
func TestAContainerPortsTipExplainsTheHostNetwork(t *testing.T) {
	state := newTestState(t, Options{})
	m := state.messages.Tools
	host := state.remoteContainerPortsTip(&remoteRow{containerID: "3c8e7a1f4b02", networks: "host"})
	if !strings.HasPrefix(host, m.RemoteContainerHostNetworkTip+"\n") {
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
