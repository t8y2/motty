package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func connectPickerVisibleEntries(state *State) []commandPaletteEntry {
	entries := make([]commandPaletteEntry, 0, len(state.commandPalette.visible))
	for _, index := range state.commandPalette.visible {
		entries = append(entries, state.commandPalette.entries[index])
	}
	return entries
}

func TestConnectPickerQuickConnectBareAddressProtocolsAndPorts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil

	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")

	got := connectPickerVisibleEntries(state)
	if len(got) != 4 {
		t.Fatalf("bare IP candidate count = %d, want 4", len(got))
	}
	want := []struct {
		detail   string
		protocol hostProtocol
		port     uint16
	}{
		{"SSH", protocolSSH, defaultPort},
		{"TELNET", protocolTelnet, defaultTelnetPort},
		{"RDP", protocolRDP, defaultRDPPort},
		{"VNC", protocolVNC, defaultVNCPort},
	}
	for i, w := range want {
		if got[i].quickConnect == nil {
			t.Fatalf("entry %d should be a quick-connect candidate", i)
		}
		if got[i].detail != w.detail {
			t.Fatalf("entry %d protocol label = %q, want %q", i, got[i].detail, w.detail)
		}
		if got[i].quickConnect.protocol != w.protocol || got[i].quickConnect.port != w.port {
			t.Fatalf("entry %d target = (%v, %d), want (%v, %d)",
				i, got[i].quickConnect.protocol, got[i].quickConnect.port, w.protocol, w.port)
		}
		if !got[i].quickConnect.explicitProtocol {
			t.Fatalf("entry %d should set explicitProtocol=true to avoid matching a saved host of another protocol", i)
		}
	}
	if state.commandPalette.selected != 0 {
		t.Fatalf("default selected index with no saved matches = %d, want 0", state.commandPalette.selected)
	}
}

func TestConnectPickerQuickConnectDefaultPortPromotesProtocol(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.openConnectPicker()

	cases := []struct {
		query     string
		wantOrder []string
		wantPort  uint16
	}{
		{"192.168.3.222:3389", []string{"RDP", "SSH", "TELNET", "VNC"}, 3389},
		{"192.168.3.222:5900", []string{"VNC", "SSH", "TELNET", "RDP"}, 5900},
		{"192.168.3.222:23", []string{"TELNET", "SSH", "RDP", "VNC"}, 23},
		{"192.168.3.222:2222", []string{"SSH", "TELNET", "RDP", "VNC"}, 2222},
	}
	for _, tc := range cases {
		setCommandPaletteQuery(state, tc.query)
		got := connectPickerVisibleEntries(state)
		if len(got) != len(tc.wantOrder) {
			t.Fatalf("query %q candidate count = %d, want %d", tc.query, len(got), len(tc.wantOrder))
		}
		for i, wantDetail := range tc.wantOrder {
			if got[i].detail != wantDetail {
				t.Fatalf("query %q entry %d protocol = %q, want %q", tc.query, i, got[i].detail, wantDetail)
			}
			if got[i].quickConnect.port != tc.wantPort {
				t.Fatalf("query %q entry %d port = %d, want %d", tc.query, i, got[i].quickConnect.port, tc.wantPort)
			}
		}
	}
}

func TestConnectPickerQuickConnectExplicitProtocolShowsSingleEntry(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.openConnectPicker()

	cases := []struct {
		query      string
		wantDetail string
		wantProto  hostProtocol
		wantPort   uint16
		wantFiles  bool
	}{
		{"telnet 192.168.3.222", "TELNET", protocolTelnet, defaultTelnetPort, false},
		{"vnc://192.168.3.222", "VNC", protocolVNC, defaultVNCPort, false},
		{"rdp://admin@192.168.3.222", "RDP", protocolRDP, defaultRDPPort, false},
		{"sftp://root@192.168.3.222:2222", "SFTP", protocolSSH, 2222, true},
	}
	for _, tc := range cases {
		setCommandPaletteQuery(state, tc.query)
		got := connectPickerVisibleEntries(state)
		if len(got) != 1 {
			t.Fatalf("explicit protocol %q candidate count = %d, want 1", tc.query, len(got))
		}
		entry := got[0]
		if entry.quickConnect == nil || entry.detail != tc.wantDetail {
			t.Fatalf("explicit protocol %q label = %q, want %q", tc.query, entry.detail, tc.wantDetail)
		}
		if entry.quickConnect.protocol != tc.wantProto || entry.quickConnect.port != tc.wantPort || entry.quickConnect.files != tc.wantFiles {
			t.Fatalf("explicit protocol %q parsed connection mismatch: %+v", tc.query, *entry.quickConnect)
		}
	}
}

func TestConnectPickerQuickConnectSmartAppendAvoidsNoise(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "prod-api", Address: "192.168.3.10", User: "root", Port: 22, Protocol: protocolSSH},
	}
	state.hosts[0].finish()
	state.hostGroups = nil
	state.openConnectPicker()

	// Plain keywords matching a saved host should not append quick-connect rows.
	setCommandPaletteQuery(state, "prod")
	got := connectPickerVisibleEntries(state)
	if len(got) != 1 || got[0].quickConnect != nil {
		t.Fatalf("searching plain word prod should only return the saved host, got %d entries", len(got))
	}

	// An address-like query matching a saved host keeps the saved host first
	// and appends the 4 quick-connect rows below it.
	setCommandPaletteQuery(state, "192.168.3.10")
	got = connectPickerVisibleEntries(state)
	if len(got) != 5 {
		t.Fatalf("searching 192.168.3.10 should return 1 saved host + 4 quick-connect entries, got %d", len(got))
	}
	if got[0].quickConnect != nil || got[0].target != hitConnectPickList.At(1) {
		t.Fatalf("first entry should be the saved host, got %+v", got[0])
	}
	for i := 1; i < 5; i++ {
		if got[i].quickConnect == nil {
			t.Fatalf("entry %d should be a quick-connect candidate", i)
		}
	}

	// A single-label hostname with no existing matches falls back to the 4
	// quick-connect rows.
	setCommandPaletteQuery(state, "nas")
	got = connectPickerVisibleEntries(state)
	if len(got) != 4 || got[0].quickConnect == nil {
		t.Fatalf("unmatched hostname nas should return 4 quick-connect entries, got %d", len(got))
	}
}

func TestConnectPickerQuickConnectKeyboardSelectAndDial(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "ssh-box", Address: "192.168.3.10", User: "root", Port: 22, Protocol: protocolSSH},
	}
	state.hosts[0].finish()
	state.hostGroups = nil
	state.openConnectPicker()

	setCommandPaletteQuery(state, "192.168.3.10")
	// Order: [0]=saved SSH host, [1]=SSH quick connect, [2]=TELNET quick connect, [3]=RDP, [4]=VNC.
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	if state.commandPalette.selected != 2 {
		t.Fatalf("selected index after two Down keys = %d, want 2 (TELNET)", state.commandPalette.selected)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})

	if state.modal != modalNone {
		t.Fatalf("confirming quick connect should close the picker, got modal=%v", state.modal)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(state.sessions))
	}
	if state.sessions[0].host.Protocol != protocolTelnet || state.sessions[0].host.Port != defaultTelnetPort {
		t.Fatalf("selecting TELNET should open Telnet:23 session, got protocol=%v port=%d",
			state.sessions[0].host.Protocol, state.sessions[0].host.Port)
	}

	// Selecting RDP on a bare address without a username should show ErrRDPUser.
	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")
	// Order: [0]=SSH, [1]=TELNET, [2]=RDP, [3]=VNC.
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if state.status != state.messages.Desktop.ErrRDPUser {
		t.Fatalf("selecting RDP without username should show ErrRDPUser, got status=%q", state.status)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("selecting RDP without username should not open a session, got %d sessions", len(state.sessions))
	}
}

func TestConnectPickerQuickConnectRecentAndWorkspacesViews(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil

	// Recent view should also offer quick-connect candidates.
	state.recentConnectSort = true
	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")
	got := connectPickerVisibleEntries(state)
	if len(got) != 4 || got[0].quickConnect == nil {
		t.Fatalf("recent view should return 4 quick-connect entries, got %d", len(got))
	}

	// Workspaces view should not show quick-connect candidates.
	state.commandPalette.workspaces = true
	state.rebuildCommandPalette()
	setCommandPaletteQuery(state, "192.168.3.222")
	got = connectPickerVisibleEntries(state)
	for _, entry := range got {
		if entry.quickConnect != nil {
			t.Fatalf("workspaces view should not show quick-connect candidates")
		}
	}
}
