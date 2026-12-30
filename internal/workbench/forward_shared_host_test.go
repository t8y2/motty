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
			state.beginForwardStart(record, nil)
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

// An AutoStart forward saved with the jump-routed host must not borrow a tab
// (or start a forward) for the plain host at the same destination.
func TestAutoStartForwardUsesTheHostItWasSavedWith(t *testing.T) {
	plain := savedHost{ID: "plain", Label: "label-plain", Address: "10.0.0.10", User: "root", Port: 22}
	routed := savedHost{ID: "routed", Label: "target-via-jump", Address: "10.0.0.10", User: "root", Port: 22}
	jump := savedHost{ID: "jump", Label: "jump-20", Address: "192.168.1.20", User: "admin", Port: 22}
	route := savedProxy{TargetID: "routed", JumpID: "jump", TargetAddress: "10.0.0.10", TargetUser: "root", TargetPort: 22,
		JumpAddress: "192.168.1.20", JumpUser: "admin", JumpPort: 22}

	newState := func(t *testing.T, dialed *[]sshconn.Config) (*State, Host, Host) {
		t.Helper()
		_, options := newWorld(t)
		options.StatePath = filepath.Join(t.TempDir(), "state.json")
		if err := saveState(options.StatePath, savedState{Hosts: []savedHost{plain, routed, jump}, Proxies: []savedProxy{route}}); err != nil {
			t.Fatal(err)
		}
		options.Dial = func(config sshconn.Config) Connection {
			*dialed = append(*dialed, config)
			return &fakeConn{}
		}
		state := newTestState(t, options)
		record := &forwardRecord{ID: 1, Label: "web", Mode: portforward.ModeLocal, AutoStart: true, HostLabel: routed.Label,
			HostAddress: "10.0.0.10", HostUser: "root", HostPort: 22,
			DestinationHost: "127.0.0.1", DestinationPort: 18080, LocalPort: freePort(t)}
		state.forwards = append(state.forwards, *record)
		hostByLabel := func(label string) Host {
			for _, host := range state.hosts {
				if host.Label == label {
					return host
				}
			}
			t.Fatalf("host %q was not restored", label)
			return Host{}
		}
		return state, hostByLabel(plain.Label), hostByLabel(routed.Label)
	}

	t.Run("chosen host has a tab", func(t *testing.T) {
		var dialed []sshconn.Config
		state, plainHost, routedHost := newState(t, &dialed)
		defer state.Close()
		routedSession := Session{ID: 10, host: routedHost, phase: sshconn.PhaseConnected, conn: &fakeConn{}}
		state.sessions = append(state.sessions, routedSession)
		plainSession := &Session{ID: 11, host: plainHost, phase: sshconn.PhaseConnected, conn: &fakeConn{}}
		state.startPendingForwards(plainSession)
		if got := state.forwards[0]; got.runner == nil || got.sessionID != routedSession.ID {
			t.Fatalf("auto-start forward = %+v, want started over routed session %d", got, routedSession.ID)
		}
		if len(dialed) != 0 {
			t.Fatalf("auto-start forward dialed %d extra connections, want 0", len(dialed))
		}
	})

	t.Run("chosen host has no tab", func(t *testing.T) {
		var dialed []sshconn.Config
		state, plainHost, _ := newState(t, &dialed)
		defer state.Close()
		plainSession := &Session{ID: 11, host: plainHost, phase: sshconn.PhaseConnected, conn: &fakeConn{}}
		state.startPendingForwards(plainSession)
		if got := state.forwards[0]; got.runner != nil || got.sessionID == plainSession.ID {
			t.Fatalf("auto-start forward used the plain host's tab: %+v", got)
		}
		if len(dialed) != 1 || len(dialed[0].ProxyJumps) != 1 || dialed[0].ProxyJumps[0].Host != jump.Address {
			t.Fatalf("dialed %+v, want one connection through jump %s", dialed, jump.Address)
		}
	})
}

// Agents are authorized for the host a forward actually dials, and refused when
// the saved destination could also mean a host that is closed to them.
func TestForwardAgentAccessFollowsTheDialedHost(t *testing.T) {
	host := func(id, label string) Host {
		return Host{CatalogID: id, Label: label, Address: "10.0.0.10", User: "root", Port: 22, Protocol: protocolSSH}
	}
	forward := forwardRecord{HostLabel: "routed", HostAddress: "10.0.0.10", HostUser: "root", HostPort: 22}
	for name, test := range map[string]struct {
		hosts []Host
		open  []string
		want  string
	}{
		"only the other host is open":   {[]Host{host("a", "plain"), host("b", "routed")}, []string{"a"}, ""},
		"the dialed host is open":       {[]Host{host("a", "plain"), host("b", "routed")}, []string{"b"}, "b"},
		"same label, one closed":        {[]Host{host("a", "routed"), host("b", "routed")}, []string{"a"}, ""},
		"same label, the first closed":  {[]Host{host("a", "routed"), host("b", "routed")}, []string{"b"}, ""},
		"same label, both open":         {[]Host{host("a", "routed"), host("b", "routed")}, []string{"a", "b"}, "a"},
		"no label match, one closed":    {[]Host{host("a", "one"), host("b", "two")}, []string{"a"}, ""},
		"no label match, both are open": {[]Host{host("a", "one"), host("b", "two")}, []string{"a", "b"}, "a"},
	} {
		t.Run(name, func(t *testing.T) {
			state := &State{}
			state.hosts, state.agentHosts = test.hosts, map[string]bool{}
			for _, id := range test.open {
				state.agentHosts[id] = true
			}
			got, err := state.desktopMCPForwardHost(forward)
			if got.CatalogID != test.want || (err == nil) != (test.want != "") {
				t.Fatalf("authorized %q (%v), want %q", got.CatalogID, err, test.want)
			}
			if dialed, _ := state.forwardHost(forward); err == nil && dialed.CatalogID != got.CatalogID {
				t.Fatalf("authorized %q but dials %q", got.CatalogID, dialed.CatalogID)
			}
		})
	}
}

func TestRenameKeepsTheForwardLabelAnotherHostStillCarries(t *testing.T) {
	previous := Host{ID: 1, Label: "web", Address: "10.0.0.10", User: "root", Port: 22, Protocol: protocolSSH}
	twin := previous
	twin.ID = 2
	renamed := previous
	renamed.Label = "web-new"
	state := &State{}
	state.hosts = []Host{previous, twin}
	state.forwards = []forwardRecord{{HostLabel: "web", HostAddress: "10.0.0.10", HostUser: "root", HostPort: 22}}
	state.replaceHost(0, previous, renamed)
	if got := state.forwards[0].HostLabel; got != "web" {
		t.Fatalf("forward label = %q, want web", got)
	}
}
