package workbench

import (
	"path/filepath"
	"testing"

	"motty/internal/portforward"
	"motty/internal/sshconn"
)

// Two hosts may share a destination and differ only in how they reach it: a
// forward saved with the jump-routed one must not dial through the other.
func TestForwardTunnelKeepsTheJumpRouteOfItsHost(t *testing.T) {
	plain := savedHost{ID: "plain", Label: "label-plain", Address: "10.0.0.10", User: "root", Port: 22}
	routed := savedHost{ID: "routed", Label: "target-via-jump", Address: "10.0.0.10", User: "root", Port: 22}
	jump := savedHost{ID: "jump", Label: "jump-20", Address: "192.168.1.20", User: "admin", Port: 22}
	route := savedProxy{TargetID: "routed", JumpID: "jump", TargetAddress: "10.0.0.10", TargetUser: "root", TargetPort: 22,
		JumpAddress: "192.168.1.20", JumpUser: "admin", JumpPort: 22}

	for name, hosts := range map[string][]savedHost{
		"routed host first": {routed, plain, jump},
		"plain host first":  {plain, routed, jump},
	} {
		t.Run(name, func(t *testing.T) {
			_, options := newWorld(t)
			options.StatePath = filepath.Join(t.TempDir(), "state.json")
			if err := saveState(options.StatePath, savedState{Hosts: hosts, Proxies: []savedProxy{route}}); err != nil {
				t.Fatal(err)
			}
			var dialed []sshconn.Config
			options.Dial = func(config sshconn.Config) Connection {
				dialed = append(dialed, config)
				return &fakeConn{}
			}
			state := newTestState(t, options)
			defer state.Close()
			record := &forwardRecord{ID: 1, Label: "web", Mode: portforward.ModeLocal, HostLabel: routed.Label, HostAddress: "10.0.0.10",
				HostUser: "root", HostPort: 22, DestinationHost: "127.0.0.1", DestinationPort: 18080}
			state.forwards = append(state.forwards, *record)
			state.beginForwardStart(record)
			if len(dialed) != 1 {
				t.Fatalf("dialed %d connections, want 1", len(dialed))
			}
			if len(dialed[0].ProxyJumps) != 1 || dialed[0].ProxyJumps[0].Host != jump.Address {
				t.Fatalf("forward dialed %s with jumps %v, want one jump through %s", dialed[0].Host, dialed[0].ProxyJumps, jump.Address)
			}
			state.closeForwardTunnels()
		})
	}
}
