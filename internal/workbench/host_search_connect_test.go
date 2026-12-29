package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func hostsSearchConnectState(t *testing.T, hosts []Host) (*State, *world) {
	t.Helper()
	w, options := newWorld(t)
	state := newTestState(t, options)
	state.activeSection = sectionHosts
	state.hosts = make([]Host, len(hosts))
	for i, h := range hosts {
		if h.target == "" {
			h.target = h.Address
		}
		state.hosts[i] = h
	}
	state.selectedHostID = 0
	state.indexHosts()
	state.refreshHostGroups()
	state.syncVisible()
	return state, w
}

func pressSearchEnter(state *State) gfx.EventResult {
	return state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitSearch})
}

func TestHostsSearchEnterConnectsSingleFilteredHost(t *testing.T) {
	hosts := []Host{
		{ID: 1, Label: "Alpha", Group: "West", Address: "10.0.0.187", User: "ops", Port: 2222},
		{ID: 2, Label: "Beta", Group: "East", Address: "10.0.0.12", User: "root", Port: 22},
	}
	for _, tc := range []struct {
		name     string
		query    string
		selected uint32
		useClick bool
	}{
		{name: "partial IP digits", query: "187"},
		{name: "partial IP with dots", query: "10.0.0.18"},
		{name: "partial label", query: "alp"},
		{name: "multi-word query", query: "west 187"},
		{name: "ignores unrelated prior selection", query: "187", selected: 2},
		{name: "connect button matches enter", query: "187", useClick: true},
		{name: "dotted partial IP connect button", query: "10.0.0.18", useClick: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, w := hostsSearchConnectState(t, hosts)
			state.selectedHostID = tc.selected
			typeSearch(state, tc.query)
			preview := state.hostsPageQuickConnectPreview()
			if !preview.canConnect || preview.isTemporary {
				t.Fatalf("preview=%+v, want non-temporary connectable saved host", preview)
			}
			if label := state.hostsConnectButtonLabel(preview); label != state.messages.Connect {
				t.Fatalf("button label=%q, want %q", label, state.messages.Connect)
			}
			if tc.useClick {
				state.Click(hitConnect)
			} else {
				pressSearchEnter(state)
			}
			if len(w.configs) != 1 || len(state.sessions) != 1 {
				t.Fatalf("dialed=%d sessions=%d, want 1", len(w.configs), len(state.sessions))
			}
			got := w.configs[0]
			if got.Host != "10.0.0.187" || got.Port != 2222 || got.User != "ops" {
				t.Fatalf("dialed %+v, want ops@10.0.0.187:2222", got)
			}
			if state.selectedHostID != 1 || state.sessions[0].HostID != 1 {
				t.Fatalf("selected=%d sessionHost=%d, want 1", state.selectedHostID, state.sessions[0].HostID)
			}
		})
	}
}

func TestHostsSearchEnterMultipleMatchesUsesSelectedHost(t *testing.T) {
	hosts := []Host{
		{ID: 1, Label: "Node A", Address: "10.0.0.187", User: "alice", Port: 22},
		{ID: 2, Label: "Node B", Address: "10.0.1.187", User: "bob", Port: 2222},
		{ID: 3, Label: "Other", Address: "192.0.2.5", User: "root", Port: 22},
	}
	for _, query := range []string{"187", "10.0."} {
		t.Run("no selection does not dial "+query, func(t *testing.T) {
			state, w := hostsSearchConnectState(t, hosts)
			typeSearch(state, query)
			if preview := state.hostsPageQuickConnectPreview(); preview.canConnect || preview.isTemporary {
				t.Fatalf("preview=%+v, want not connectable for multiple unselected matches", preview)
			}
			pressSearchEnter(state)
			state.Click(hitConnect)
			if len(w.configs) != 0 || len(state.sessions) != 0 {
				t.Fatalf("dialed=%+v sessions=%d, want none", w.configs, len(state.sessions))
			}
		})
		t.Run("selection outside matches does not dial "+query, func(t *testing.T) {
			state, w := hostsSearchConnectState(t, hosts)
			state.selectedHostID = 3
			typeSearch(state, query)
			if preview := state.hostsPageQuickConnectPreview(); preview.canConnect || preview.isTemporary {
				t.Fatalf("preview=%+v, want not connectable when selection is outside matches", preview)
			}
			pressSearchEnter(state)
			if len(w.configs) != 0 || len(state.sessions) != 0 {
				t.Fatalf("dialed=%+v sessions=%d, want none", w.configs, len(state.sessions))
			}
		})
		t.Run("highlighted match connects saved config "+query, func(t *testing.T) {
			state, w := hostsSearchConnectState(t, hosts)
			state.selectedHostID = 2
			typeSearch(state, query)
			if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || preview.isTemporary {
				t.Fatalf("preview=%+v, want non-temporary connectable highlighted host", preview)
			}
			pressSearchEnter(state)
			if len(w.configs) != 1 || len(state.sessions) != 1 {
				t.Fatalf("dialed=%d sessions=%d, want 1", len(w.configs), len(state.sessions))
			}
			got := w.configs[0]
			if got.Host != "10.0.1.187" || got.Port != 2222 || got.User != "bob" || state.sessions[0].HostID != 2 {
				t.Fatalf("dialed=%+v sessionHost=%d, want bob@10.0.1.187:2222 (id 2)", got, state.sessions[0].HostID)
			}
		})
	}
}

func TestHostsSearchEnterPrefersExactLabelOrAddressMatch(t *testing.T) {
	hosts := []Host{
		{ID: 1, Label: "Gateway", Address: "192.0.2.1", User: "edge", Port: 22},
		{ID: 2, Label: "Gateway 2", Address: "192.0.2.10", User: "ops", Port: 22},
	}
	for _, query := range []string{"gateway", "192.0.2.1"} {
		t.Run(query, func(t *testing.T) {
			state, w := hostsSearchConnectState(t, hosts)
			state.selectedHostID = 2
			typeSearch(state, query)
			pressSearchEnter(state)
			if len(w.configs) != 1 || w.configs[0].Host != "192.0.2.1" || w.configs[0].Port != 22 || state.sessions[0].HostID != 1 {
				t.Fatalf("query %q dialed=%+v sessions=%+v, want Gateway (192.0.2.1)", query, w.configs, state.sessions)
			}
		})
	}
}

func TestHostsSearchEnterRespectsFilters(t *testing.T) {
	t.Run("tag filter narrows to single host", func(t *testing.T) {
		hosts := []Host{
			{ID: 1, Label: "Prod", Group: "West", Tags: "prod", Address: "10.0.0.187", User: "ops", Port: 22},
			{ID: 2, Label: "Stage", Group: "West", Tags: "stage", Address: "10.0.1.187", User: "dev", Port: 22},
		}
		state, w := hostsSearchConnectState(t, hosts)
		state.hostSearchTag = "prod"
		typeSearch(state, "187")
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || preview.isTemporary {
			t.Fatalf("preview=%+v, want connectable saved host", preview)
		}
		pressSearchEnter(state)
		if len(w.configs) != 1 || w.configs[0].Host != "10.0.0.187" || w.configs[0].Port != 22 || state.sessions[0].HostID != 1 {
			t.Fatalf("dialed=%+v, want Prod (10.0.0.187)", w.configs)
		}
	})
	t.Run("group filter narrows to single host", func(t *testing.T) {
		hosts := []Host{
			{ID: 1, Label: "West 187", Group: "West", Address: "10.0.0.187", User: "ops", Port: 22},
			{ID: 2, Label: "East 187", Group: "East", Address: "10.0.1.187", User: "dev", Port: 22},
		}
		state, w := hostsSearchConnectState(t, hosts)
		state.setHostFilter(true, "West")
		typeSearch(state, "187")
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || preview.isTemporary {
			t.Fatalf("preview=%+v, want connectable saved host", preview)
		}
		pressSearchEnter(state)
		if len(w.configs) != 1 || w.configs[0].Host != "10.0.0.187" || w.configs[0].Port != 22 || state.sessions[0].HostID != 1 {
			t.Fatalf("dialed=%+v, want West 187 (10.0.0.187)", w.configs)
		}
	})
	t.Run("protocol filter narrows to single host", func(t *testing.T) {
		hosts := []Host{
			{ID: 1, Label: "SSH 187", Address: "10.0.0.187", Port: 22, Protocol: protocolSSH},
			{ID: 2, Label: "Telnet 187", Address: "10.0.1.187", Port: 23, Protocol: protocolTelnet},
		}
		state, w := hostsSearchConnectState(t, hosts)
		state.hostSearchType = connectionSSH
		typeSearch(state, "187")
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || preview.isTemporary {
			t.Fatalf("preview=%+v, want connectable saved host", preview)
		}
		pressSearchEnter(state)
		if len(w.configs) != 1 || w.configs[0].Host != "10.0.0.187" || w.configs[0].Port != 22 || state.sessions[0].HostID != 1 {
			t.Fatalf("dialed=%+v, want SSH 187 (10.0.0.187)", w.configs)
		}
	})
	t.Run("hidden exact match beats notes substring even when selected", func(t *testing.T) {
		hosts := []Host{
			{ID: 1, Label: "Gateway", Tags: "Prod", Address: "192.0.2.1", Notes: "replaces 192.0.2.2", Port: 22},
			{ID: 2, Label: "Staging", Tags: "preprod", Address: "192.0.2.2", Port: 22},
		}
		state, w := hostsSearchConnectState(t, hosts)
		state.hostSearchTag = "Prod"
		state.selectedHostID = 1
		typeSearch(state, "192.0.2.2")
		if preview := state.hostsPageQuickConnectPreview(); preview.canConnect || preview.isTemporary {
			t.Fatalf("preview=%+v, want not connectable for hidden exact match", preview)
		}
		pressSearchEnter(state)
		if len(w.configs) != 0 || state.status != state.messages.NoMatches {
			t.Fatalf("dialed=%+v status=%q, want no dial and NoMatches", w.configs, state.status)
		}
	})
}

func TestHostsSearchEnterPreservesExplicitAndNonMatchingTargets(t *testing.T) {
	hosts := []Host{
		{ID: 1, Label: "Telnet box", Address: "10.0.0.187", Port: 23, Protocol: protocolTelnet, Notes: "ssh bastion"},
	}
	t.Run("non-matching target quick-connects", func(t *testing.T) {
		state, w := hostsSearchConnectState(t, hosts)
		typeSearch(state, "192.168.3.222")
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || !preview.isTemporary {
			t.Fatalf("preview=%+v, want temporary quick-connect target", preview)
		}
		pressSearchEnter(state)
		if len(w.configs) != 1 || w.configs[0].Host != "192.168.3.222" || w.configs[0].Port != 22 {
			t.Fatalf("dialed=%+v, want 192.168.3.222:22", w.configs)
		}
	})
	t.Run("explicit protocol bypasses substring match", func(t *testing.T) {
		state, w := hostsSearchConnectState(t, hosts)
		typeSearch(state, "ssh 10.0.0.187")
		if preview := state.hostsPageQuickConnectPreview(); !preview.canConnect || !preview.isTemporary {
			t.Fatalf("preview=%+v, want temporary SSH target", preview)
		}
		pressSearchEnter(state)
		if len(w.configs) != 1 || len(state.sessions) != 1 {
			t.Fatalf("dialed=%d sessions=%d, want 1", len(w.configs), len(state.sessions))
		}
		if state.sessions[0].host.Protocol != protocolSSH || state.sessions[0].HostID != 0 {
			t.Fatalf("session host=%+v (id %d), want temporary SSH target", state.sessions[0].host, state.sessions[0].HostID)
		}
	})
	t.Run("explicit user bypasses substring match", func(t *testing.T) {
		state, w := hostsSearchConnectState(t, hosts)
		typeSearch(state, "alice@10.0.0.187")
		pressSearchEnter(state)
		if len(w.configs) != 1 || w.configs[0].User != "alice" || w.configs[0].Host != "10.0.0.187" || w.configs[0].Port != 22 {
			t.Fatalf("dialed=%+v, want alice@10.0.0.187:22", w.configs)
		}
	})
	t.Run("explicit port bypasses substring match", func(t *testing.T) {
		state, w := hostsSearchConnectState(t, hosts)
		typeSearch(state, "10.0.0.187:2222")
		pressSearchEnter(state)
		if len(w.configs) != 1 || w.configs[0].Host != "10.0.0.187" || w.configs[0].Port != 2222 {
			t.Fatalf("dialed=%+v, want 10.0.0.187:2222", w.configs)
		}
	})
}

func TestHostsSearchBracketedAddressBeatsNotes(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		for _, button := range []bool{false, true} {
			state, w := hostsSearchConnectState(t, []Host{
				{ID: 1, Label: "IPv6", Address: "2001:db8::1", Port: 22, User: "ops", Group: "East"},
				{ID: 2, Label: "Other", Address: "other.example", Notes: "[2001:db8::1]", Port: 22, Group: "West"},
			})
			if hidden {
				state.setHostFilter(true, "West")
			}
			state.selectedHostID = 2
			typeSearch(state, "[2001:db8::1]")
			if preview := state.hostsPageQuickConnectPreview(); preview.canConnect == hidden || preview.isTemporary {
				t.Fatalf("hidden=%v: preview=%+v", hidden, preview)
			}
			if button {
				state.Click(hitConnect)
			} else {
				pressSearchEnter(state)
			}
			if hidden {
				if len(w.configs) != 0 {
					t.Fatalf("button=%v: hidden endpoint dialed %+v", button, w.configs)
				}
			} else if len(w.configs) != 1 || w.configs[0].Host != "2001:db8::1" || len(state.sessions) != 1 || state.sessions[0].HostID != 1 {
				t.Fatalf("button=%v: expected saved IPv6 host, got %+v", button, w.configs)
			}
		}
	}
}
