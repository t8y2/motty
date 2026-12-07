//go:build darwin || windows || linux

package workbench

import (
	"testing"

	"motty/internal/sshconn"
)

// A target typed into the search has no saved host, and the panel must still
// be offered for it (#2186); the hosts it cannot list sessions on stay out.
func TestMuxHostOffersTypedSSHTargets(t *testing.T) {
	typed := Host{Address: "10.0.0.5", User: "root", Port: 22}
	cases := []struct {
		name string
		host Host
		want bool
	}{
		{"typed target", typed, true},
		{"interactive only", Host{Address: "10.0.0.5", User: "root", Port: 22, InteractiveOnly: true}, false},
		{"device console", Host{Address: "10.0.0.5", User: "root", Port: 22, DeviceConsole: true}, false},
		{"windows server", Host{Address: "10.0.0.5", User: "root", Port: 22, System: sshconn.SystemWindows}, false},
		{"mosh", Host{Address: "10.0.0.5", User: "root", Port: 22, Terminal: terminalMosh}, false},
	}
	for _, tc := range cases {
		for _, hostID := range []uint32{0, 7} {
			session := &Session{HostID: hostID, host: tc.host}
			if got := muxHost(session); got != tc.want {
				t.Errorf("%s (host id %d): muxHost = %v, want %v", tc.name, hostID, got, tc.want)
			}
		}
	}
}

// Every typed target has host ID 0, so the lists the panel keeps must still
// tell those servers apart, while two tabs of one target share theirs.
func TestMuxListsKeepTypedTargetsApart(t *testing.T) {
	tab := func(hostID uint32, user, address string) *Session {
		return &Session{HostID: hostID, host: Host{Address: address, User: user, Port: 22}}
	}
	if muxKeyOf(tab(0, "root", "10.0.0.5")) != muxKeyOf(tab(0, "root", "10.0.0.5")) {
		t.Fatal("two tabs of one typed target must share their list")
	}
	for _, other := range []*Session{tab(0, "root", "10.0.0.6"), tab(0, "deploy", "10.0.0.5"), tab(3, "root", "10.0.0.5")} {
		if muxKeyOf(tab(0, "root", "10.0.0.5")) == muxKeyOf(other) {
			t.Fatalf("typed target shares its list with %+v", other.host)
		}
	}
}
