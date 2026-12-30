package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/localshell"
)

func connectPickerVisibleEntries(state *State) []commandPaletteEntry {
	entries := make([]commandPaletteEntry, 0, len(state.commandPalette.visible))
	for _, index := range state.commandPalette.visible {
		entries = append(entries, state.commandPalette.entries[index])
	}
	return entries
}

func workspacePickerWindows(t testing.TB) (*world, *State, *State) {
	t.Helper()
	world, options := newWorld(t)
	options.Group = NewGroup()
	state := newTestState(t, options)
	options.WindowID = 2
	other := newTestState(t, options)
	launchTemporaryWorkspace(t, state, 0, 1)
	return world, state, other
}

func TestConnectPickerHoverTracksHostRowsAndPencils(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitNewTab)
	state.foldConnectGroup("Servers", true)
	driver := modalEventDriver(t, state)
	advanceHover(t, driver, time.Second)
	palette := &state.commandPalette
	group, _ := connectPickerVisibleRowByFoldKey(t, state, "Servers")
	prod, production := connectPickerVisibleRowByLabel(t, state, "Production")
	stage, staging := connectPickerVisibleRowByLabel(t, state, "Staging")
	hover := func(id gfx.ID, want int) {
		t.Helper()
		moveToTabHit(t, driver, id)
		if err := driver.Pump(); err != nil {
			t.Fatal(err)
		}
		if got := palette.selected; got != want {
			t.Fatalf("hovering %v selected row %d, want %d", id, got, want)
		}
		row := paintedHit(t, driver, palette.rowID(want)).Bounds
		for _, fill := range driver.Snapshot().Primitives {
			if fill.Color == state.pal.accent && pointInRect(row.X+row.Width/2, row.Y+row.Height/2, fill.Bounds) {
				return
			}
		}
		t.Fatalf("row %d was selected but its highlight was not painted", want)
	}
	for range 8 {
		hover(palette.rowID(prod), prod)
		hover(palette.rowID(stage), stage)
		hover(palette.rowID(group), group)
	}
	for range 3 {
		hover(connectPickEdit(production.target), prod)
		hover(connectPickEdit(staging.target), stage)
	}
	if err := driver.Key(gfx.KeyUp, 0); err != nil {
		t.Fatal(err)
	}
	if palette.selected != prod {
		t.Fatal("the stationary pointer over the pencil overrode the Up key")
	}
	hover(palette.rowID(group), group)
	hover(connectPickEdit(staging.target), stage)
	if err := driver.Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if len(world.configs) != 1 || world.configs[0].Host != "staging.example.com" {
		t.Fatal("Enter did not connect to the last hovered host")
	}
}

func TestConnectPickerHoverAfterScrollingAndReopening(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	var last Host
	for i := 0; i < commandPaletteVisibleRows+4; i++ {
		last = addStreamHost(state, Host{Label: fmt.Sprintf("Fleet-%02d", i), Address: fmt.Sprintf("192.0.2.%d", i+1), User: "tester"})
	}
	state.Click(hitNewTab)
	setCommandPaletteQuery(state, "Fleet")
	driver := modalEventDriver(t, state)
	palette := &state.commandPalette
	moveToTabHit(t, driver, palette.rowID(2))
	list := palette.listRect
	if err := driver.Scroll(gfx.ScrollEvent{X: list.X + 50, Y: list.Y + 80, DeltaY: list.Height, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if palette.scroll == 0 || palette.selected != 2 {
		t.Fatal("scrolling should move the list without changing the selection")
	}
	row, _ := connectPickerVisibleRowByLabel(t, state, last.Label)
	pencil := hitConnectPickEdit.At(int(last.ID))
	moveToTabHit(t, driver, pencil)
	if palette.selected != row {
		t.Fatalf("hover after scrolling selected row %d, want %d", palette.selected, row)
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	state.Click(hitNewTab)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	moveToTabHit(t, driver, palette.rowID(row-1))
	moveToTabHit(t, driver, pencil)
	if palette.selected != row {
		t.Fatalf("hover after reopening selected row %d, want %d", palette.selected, row)
	}
	clickPaintedHit(t, driver, pencil)
	if state.modal != modalNewHost || state.hostDialogID != last.ID || len(world.configs) != 0 {
		t.Fatal("the pencil should edit the hovered host without making a connection")
	}
}

func TestConnectPickerHoverOverShellPickerArrow(t *testing.T) {
	state := newTestState(t, testOptions(t))
	setupLocalShellMenu(state, []localshell.Choice{{Name: "sh", Path: "/bin/sh", Default: true}, {Name: "bash", Path: "/bin/bash"}}, nil)
	state.Click(hitNewTab)
	driver := modalEventDriver(t, state)
	group, _ := connectPickerVisibleRowByFoldKey(t, state, "Servers")
	moveToTabHit(t, driver, state.commandPalette.rowID(group))
	moveToTabHit(t, driver, hitConnectPickShellPicker)
	if state.commandPalette.selected != commandPaletteRow(t, state, hitConnectPickLocal) {
		t.Fatal("moving over the shell picker arrow left a different row selected")
	}
	clickPaintedHit(t, driver, hitConnectPickShellPicker)
	if !state.commandPalette.localShells {
		t.Fatal("clicking the shell picker arrow did not expand the list")
	}
}

func TestConnectPickerHoverOverShellShieldAfterKeyboardNavigation(t *testing.T) {
	options := testOptions(t)
	options.StartElevated = func([]string) error {
		t.Fatal("hovering a shield started a terminal")
		return nil
	}
	state := newTestState(t, options)
	setupLocalShellMenu(state, []localshell.Choice{{Name: "sh", Path: "/bin/sh", Default: true}, {Name: "bash", Path: "/bin/bash"}}, nil)
	state.localShellsExpanded = true
	state.Click(hitNewTab)
	driver := modalEventDriver(t, state)
	palette := &state.commandPalette
	for _, target := range []gfx.ID{hitConnectPickLocal, hitConnectPickShells.At(0)} {
		row := commandPaletteRow(t, state, target)
		moveToTabHit(t, driver, palette.rowID(row))
		if err := driver.Key(gfx.KeyDown, 0); err != nil {
			t.Fatal(err)
		}
		if palette.selected == row {
			t.Fatal("the stationary pointer overrode the Down key")
		}
		moveToTabHit(t, driver, state.connectPickElevated(target))
		if palette.selected != row {
			t.Fatalf("hovering the shield selected row %d, want %d", palette.selected, row)
		}
	}
}

func TestConnectPickerRemembersSearchAndSelectionAcrossOpenings(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	host := state.hosts[1]
	state.Click(hitNewTab)
	if state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatal("clicking New Tab did not open the connect picker")
	}
	const query = "example.com"
	setCommandPaletteQuery(state, query)
	palette := &state.commandPalette
	target := hitConnectPickList.At(int(host.ID))
	row := -1
	for at, index := range palette.visible {
		if palette.entries[index].target == target {
			row = at
			break
		}
	}
	if row < 0 || row == palette.selected {
		t.Fatalf("host %s should be a non-default match for %q", host.Label, query)
	}
	palette.selected = row
	state.closeCommandPalette()

	state.openConnectPicker()
	if got := state.commandPalette.search.String(); got != query {
		t.Fatalf("reopened picker query = %q, want %q", got, query)
	}
	selection := state.commandPalette.search.Selection()
	if selection.Start != 0 || selection.End != state.commandPalette.search.RuneCount() {
		t.Fatalf("reopened picker selection = %+v, want the whole remembered query selected", selection)
	}
	if state.commandPalette.selected < 0 || state.commandPalette.selected >= len(state.commandPalette.visible) {
		t.Fatalf("reopened picker has no selection: %d visible", len(state.commandPalette.visible))
	}
	selected := state.commandPalette.entries[state.commandPalette.visible[state.commandPalette.selected]]
	if selected.target != target {
		t.Fatalf("reopened picker selected %q, want host %q", selected.label, host.Label)
	}
}

func TestConnectPickerDoesNotRestoreCredentialLinks(t *testing.T) {
	for _, tt := range []struct {
		name, query string
	}{
		{"URI password", "ssh://deploy:temporary-secret@prod.example.com"},
		{"redaction marker as password", "ssh://deploy:***@prod.example.com"},
		{"RDP shell credential", "rdp://prod.example.com?shell=one-time-credential"},
		{"unrecognized bastion payload", "jms://one-time-credential"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.Click(hitNewTab)
			setCommandPaletteQuery(state, tt.query)
			state.dismissCommandPalette()
			state.Click(hitNewTab)
			if got := state.commandPalette.search.String(); got != "" {
				t.Fatal("the new-tab picker restored a credential-bearing query")
			}
		})
	}
}

func TestConnectPickerFindsHostAddedInAnotherWindow(t *testing.T) {
	for _, view := range []string{"default", "recent", "workspaces"} {
		t.Run(view, func(t *testing.T) {
			_, state, other := workspacePickerWindows(t)
			if view == "recent" {
				other.recentConnectSort = true
				other.save()
			}
			state.Click(hitNewTab)
			if view == "workspaces" {
				state.commandPalette.workspaces = true
				state.rebuildCommandPalette()
			}
			// The ungrouped newcomer sorts before the existing Production host.
			setCommandPaletteQuery(state, "pRoD")

			other.openHostDialog()
			other.editor.label.Insert("Prod-QA")
			other.editor.address.Insert("192.0.2.87")
			other.editor.user.Insert("tester")
			other.Click(hitDialogSubmit)
			if other.modal != modalNone {
				t.Fatalf("saving host: %s", other.dialogError)
			}
			host, ok := state.hostByCatalogID(other.hosts[len(other.hosts)-1].CatalogID)
			if !ok || host.Label != "Prod-QA" {
				t.Fatal("the workspace window did not receive the new host")
			}

			// An address can also offer quick connections. Count only saved hosts.
			matches := func() []string {
				var labels []string
				for _, entry := range connectPickerVisibleEntries(state) {
					if entry.target.Scope() == hitConnectPickList {
						labels = append(labels, entry.label)
					}
				}
				return labels
			}
			state.refreshCommandPalette()
			if got := state.commandPalette.search.String(); got != "pRoD" {
				t.Fatalf("search changed to %q", got)
			}
			if view == "workspaces" {
				if got := matches(); len(got) != 0 {
					t.Fatalf("template search listed hosts %v", got)
				}
				return
			}
			if got := matches(); len(got) != 2 || !slices.Contains(got, "Production") || !slices.Contains(got, host.Label) {
				t.Errorf("name search found %v, want Production and %s", got, host.Label)
			}
			if got := connectPickerVisibleEntries(state)[state.commandPalette.selected].label; got != "Production" {
				t.Errorf("selection moved to %q, want Production", got)
			}
			setCommandPaletteQuery(state, host.Address)
			if got := matches(); len(got) != 1 || got[0] != host.Label {
				t.Errorf("address search found %v, want only %s", got, host.Label)
			}
		})
	}
}

func TestConnectPickerKeepsSelectionVisibleAcrossHostChanges(t *testing.T) {
	world, state, other := workspacePickerWindows(t)
	for i := 0; i < commandPaletteVisibleRows+5; i++ {
		addStreamHost(other, Host{Label: fmt.Sprintf("Fleet-%02d", i), Address: fmt.Sprintf("192.0.2.%d", i+1), User: "tester", Group: "Servers"})
	}
	other.save()
	state.Click(hitNewTab)
	setCommandPaletteQuery(state, "Fleet")
	paintedTexts(state)
	state.Key(gfx.KeyEvent{Key: gfx.KeyPageDown, Target: hitCommandPaletteSearch})
	palette := &state.commandPalette
	selectedHost := func() Host {
		t.Helper()
		canvas, _ := paintedTexts(state)
		if _, ok := hitByID(canvas, palette.rowID(palette.selected)); !ok {
			t.Errorf("selected row %d is off screen at scroll %v", palette.selected, palette.scroll)
		}
		entry := palette.entries[palette.visible[palette.selected]]
		host, ok := state.hostByID(uint32(item(entry.target)))
		if !ok || entry.target.Scope() != hitConnectPickList {
			t.Fatalf("selected %q instead of a saved host", entry.label)
		}
		return host
	}
	chosen := selectedHost()
	if palette.scroll == 0 {
		t.Fatal("expected the selection at the bottom of a scrolled list")
	}

	// Inserting before the bottom row pushes it below the old viewport.
	addStreamHost(other, Host{Label: "Fleet-new", Address: "192.0.2.87", User: "tester"})
	other.save()
	if got := selectedHost(); got.CatalogID != chosen.CatalogID {
		t.Fatalf("insertion moved the selection from %s to %s", chosen.Label, got.Label)
	}

	// If the old target disappears, Enter must act on a visible replacement.
	toDelete, ok := other.hostByCatalogID(chosen.CatalogID)
	if !ok {
		t.Fatal("selected host missing in the other window")
	}
	other.selectedHostID = toDelete.ID
	other.openDeleteHosts()
	other.Click(hitHostDeleteConfirm)
	replacement := selectedHost()
	if replacement.CatalogID == chosen.CatalogID {
		t.Fatal("the deleted host is still selected")
	}
	before := len(world.configs)
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if len(world.configs) != before+1 || world.configs[before].Host != replacement.Address {
		t.Fatalf("Enter did not connect to the visible selection %s", replacement.Label)
	}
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
		{"Telnet", protocolTelnet, defaultTelnetPort},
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
		{"192.168.3.222:3389", []string{"RDP", "SSH", "Telnet", "VNC"}, 3389},
		{"192.168.3.222:5900", []string{"VNC", "SSH", "Telnet", "RDP"}, 5900},
		{"192.168.3.222:23", []string{"Telnet", "SSH", "RDP", "VNC"}, 23},
		{"192.168.3.222:2222", []string{"SSH", "Telnet", "RDP", "VNC"}, 2222},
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
		{"telnet 192.168.3.222", "Telnet", protocolTelnet, defaultTelnetPort, false},
		{"vnc://192.168.3.222", "VNC", protocolVNC, defaultVNCPort, false},
		{"rdp://admin@192.168.3.222", "RDP", protocolRDP, defaultRDPPort, false},
		{"rdp+ssh://admin@192.168.3.222", "RDP + SSH", protocolRDP, defaultRDPPort, false},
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

func TestConnectPickerArrowWrap(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.Click(hitNewTab)
	setCommandPaletteQuery(state, "192.0.2.42")
	palette := &state.commandPalette
	check := func(key gfx.Key, want hostProtocol) {
		t.Helper()
		result := state.Key(gfx.KeyEvent{Key: key, Target: hitCommandPaletteSearch})
		if !result.Handled || result.Focus != hitCommandPaletteSearch {
			t.Fatalf("%v did not keep focus in the search field", key)
		}
		entry := palette.entries[palette.visible[palette.selected]]
		if entry.quickConnect == nil || entry.quickConnect.protocol != want {
			t.Fatalf("after %v selected %q, want protocol %v", key, entry.detail, want)
		}
	}
	check(gfx.KeyUp, protocolVNC)
	check(gfx.KeyPageDown, protocolVNC)
	check(gfx.KeyDown, protocolSSH)
	check(gfx.KeyPageUp, protocolSSH)
	check(gfx.KeyDown, protocolTelnet)
}

func TestConnectPickerArrowWrapSkipsRecentHeading(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	for i := 0; i < commandPaletteVisibleRows+2; i++ {
		addStreamHost(state, Host{Label: fmt.Sprintf("Fleet-%02d", i), Address: fmt.Sprintf("192.0.2.%d", i+1), User: "tester", Group: "Servers"})
	}
	state.recentConnectSort = true
	state.Click(hitNewTab)
	setCommandPaletteQuery(state, "Fleet")
	paintedTexts(state)
	palette := &state.commandPalette
	if !palette.entries[palette.visible[0]].isLabel() || palette.selected != 1 {
		t.Fatal("expected a heading before the first matching host")
	}
	last := len(palette.visible) - 1
	state.Key(gfx.KeyEvent{Key: gfx.KeyUp, Target: hitCommandPaletteSearch})
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, palette.rowID(last)); !ok || palette.selected != last {
		t.Fatal("Up did not reveal and select the last host")
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	if palette.selected != 1 {
		t.Fatalf("Down selected row %d, want the host after the heading", palette.selected)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if len(world.configs) != 1 || world.configs[0].Host != "192.0.2.1" {
		t.Fatal("Enter did not connect to the first host after wrapping")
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
	// Order: [0]=saved SSH host, [1]=SSH quick connect, [2]=Telnet quick connect, [3]=RDP, [4]=VNC.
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

	// Selecting RDP on a bare address without a username opens a temporary
	// session with the default Administrator account.
	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")
	// Order: [0]=SSH, [1]=Telnet, [2]=RDP, [3]=VNC.
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if len(state.sessions) != 2 {
		t.Fatalf("selecting RDP without username should open a session, got %d sessions", len(state.sessions))
	}
	rdp := state.sessions[1].host
	if rdp.Protocol != protocolRDP || rdp.Port != defaultRDPPort || rdp.User != "administrator" {
		t.Fatalf("selecting RDP should open RDP:3389 as administrator, got protocol=%v port=%d user=%q",
			rdp.Protocol, rdp.Port, rdp.User)
	}
}

func TestQuickConnectDefaultsAccountsAndLeavesNoHost(t *testing.T) {
	cases := []struct {
		name           string
		searchType     hostConnectionType
		query          string
		defaultSSHUser string
		wantProtocol   hostProtocol
		wantPort       uint16
		wantUser       string
		wantTerminal   hostTerminal
	}{
		{"bare address", connectionAll, "192.168.3.222", "", protocolSSH, defaultPort, "root", terminalSSH},
		{"selected SSH", connectionSSH, "192.168.3.222", "", protocolSSH, defaultPort, "root", terminalSSH},
		{"selected RDP", connectionRDP, "192.168.3.222", "", protocolRDP, defaultRDPPort, "administrator", terminalSSH},
		{"selected VNC", connectionVNC, "192.168.3.222", "", protocolVNC, defaultVNCPort, "", terminalSSH},
		{"selected Telnet", connectionTelnet, "192.168.3.222", "", protocolTelnet, defaultTelnetPort, "", terminalSSH},
		{"selected SPICE", connectionSPICE, "192.168.3.222", "", protocolSPICE, defaultSPICEPort, "", terminalSSH},
		{"selected Mosh", connectionMosh, "192.168.3.222", "", protocolSSH, defaultPort, "root", terminalMosh},
		{"explicit account wins", connectionRDP, "alice@192.168.3.222", "", protocolRDP, defaultRDPPort, "alice", terminalSSH},
		{"configured SSH account", connectionSSH, "192.168.3.222", "deploy", protocolSSH, defaultPort, "deploy", terminalSSH},
		{"configured SSH account not used for RDP", connectionRDP, "192.168.3.222", "deploy", protocolRDP, defaultRDPPort, "administrator", terminalSSH},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			state.hosts = nil
			state.hostSearchType = tc.searchType
			state.defaultSSHUsername = tc.defaultSSHUser
			typeSearch(state, tc.query)
			state.Click(hitConnect)

			if len(state.sessions) != 1 {
				t.Fatalf("sessions = %d, want 1", len(state.sessions))
			}
			host := state.sessions[0].host
			if host.Protocol != tc.wantProtocol || host.Port != tc.wantPort ||
				host.User != tc.wantUser || host.Terminal != tc.wantTerminal {
				t.Fatalf("temporary host = protocol %v port %d user %q terminal %v, want protocol %v port %d user %q terminal %v",
					host.Protocol, host.Port, host.User, host.Terminal,
					tc.wantProtocol, tc.wantPort, tc.wantUser, tc.wantTerminal)
			}
			if len(state.hosts) != 0 {
				t.Fatalf("quick connect added a saved host: %+v", state.hosts)
			}
			if host.CatalogID == "" {
				t.Fatal("temporary host has no stable catalog ID for saved credentials")
			}
		})
	}
}

func TestQuickConnectReusingSavedPasswordKeepsHostKeyStable(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.hostSearchType = connectionRDP

	typeSearch(state, "192.168.3.222")
	for range 2 {
		state.Click(hitConnect)
	}
	if len(state.sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(state.sessions))
	}
	first, second := state.sessions[0].host, state.sessions[1].host
	if first.CatalogID != second.CatalogID {
		t.Fatalf("repeat quick connect changed the credential key: %q != %q", first.CatalogID, second.CatalogID)
	}
	if len(state.hosts) != 0 {
		t.Fatalf("quick connect added a saved host: %+v", state.hosts)
	}
}

func TestQuickConnectSavesAndRecallsAccountWithPassword(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.hostSearchType = connectionRDP
	if err := state.secrets.vault.Prepare(); err != nil {
		t.Fatal(err)
	}

	typeSearch(state, "alice@192.168.3.222")
	state.Click(hitConnect)
	if len(state.sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(state.sessions))
	}
	first := &state.sessions[0]
	if !first.host.quickConnect || first.host.User != "alice" {
		t.Fatalf("first quick connect host = %+v, want quickConnect alice", first.host)
	}
	name := state.passwordName(first)
	state.secrets.canSave, state.secrets.save = true, true
	state.stageSecret(first, name, "hunter2")
	state.rememberSecret(first)
	firstHost := first.host

	if value, found, err := state.secrets.vault.Get(name); err != nil || !found || value != "hunter2" {
		t.Fatalf("saved password = %q found=%v err=%v", value, found, err)
	}
	indexName := quickConnectCredentialName(protocolRDP, "192.168.3.222")
	if value, found, err := state.secrets.vault.Get(indexName); err != nil || !found || value != encodeQuickConnectCredential("alice", defaultRDPPort) {
		t.Fatalf("saved quick-connect account = %q found=%v err=%v", value, found, err)
	}

	state.connectParsedInNewTab(connection{
		target:           target{host: "192.168.3.222", port: defaultRDPPort},
		protocol:         protocolRDP,
		explicitProtocol: true,
		quickConnect:     true,
	})
	if len(state.sessions) != 2 {
		t.Fatalf("sessions after recall = %d, want 2", len(state.sessions))
	}
	second := state.sessions[1].host
	if second.User != "alice" || second.Port != defaultRDPPort {
		t.Fatalf("recalled RDP host = user %q port %d, want alice:%d", second.User, second.Port, defaultRDPPort)
	}
	if second.CatalogID != firstHost.CatalogID {
		t.Fatalf("recalled host key %q != saved key %q", second.CatalogID, firstHost.CatalogID)
	}

	// The remembered account belongs to its protocol.
	state.connectParsedInNewTab(connection{
		target:           target{host: "192.168.3.222", port: defaultPort},
		protocol:         protocolSSH,
		explicitProtocol: true,
		quickConnect:     true,
	})
	if ssh := state.sessions[2].host; ssh.User != "root" {
		t.Fatalf("SSH quick connect to the same address used user %q, want root", ssh.User)
	}

	// A query that names another port does not borrow the saved account.
	state.connectParsedInNewTab(connection{
		target:           target{host: "192.168.3.222", port: 13389, explicitPort: true},
		protocol:         protocolRDP,
		explicitProtocol: true,
		quickConnect:     true,
	})
	if differentPort := state.sessions[3].host; differentPort.User != "administrator" || differentPort.Port != 13389 {
		t.Fatalf("RDP quick connect on another port = user %q port %d, want administrator:13389",
			differentPort.User, differentPort.Port)
	}

	// A remembered custom port is restored when the query leaves the port open.
	if err := state.secrets.vault.Set(quickConnectCredentialName(protocolRDP, "10.0.0.9"), encodeQuickConnectCredential("bob", 13389)); err != nil {
		t.Fatal(err)
	}
	state.connectParsedInNewTab(connection{
		target:           target{host: "10.0.0.9", port: defaultRDPPort},
		protocol:         protocolRDP,
		explicitProtocol: true,
		quickConnect:     true,
	})
	if custom := state.sessions[4].host; custom.User != "bob" || custom.Port != 13389 {
		t.Fatalf("RDP quick connect with remembered port = user %q port %d, want bob:13389", custom.User, custom.Port)
	}
}

func TestConnectPickerQuickConnectRedactsSecretsAndNamesProtocols(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.openConnectPicker()

	setCommandPaletteQuery(state, "ssh://alice:topsecret@192.168.3.10")
	got := connectPickerVisibleEntries(state)
	if len(got) != 1 || got[0].quickConnect == nil {
		t.Fatalf("explicit protocol with password candidate count = %d, want 1", len(got))
	}
	for _, field := range []string{got[0].label, got[0].accessibleName} {
		if strings.Contains(field, "topsecret") {
			t.Fatalf("credential leaked in quick-connect text %q", field)
		}
		if !strings.Contains(field, "***") {
			t.Fatalf("redacted marker missing from quick-connect text %q", field)
		}
	}
	if !strings.Contains(got[0].accessibleName, "SSH") {
		t.Fatalf("accessible name %q should name the protocol", got[0].accessibleName)
	}

	setCommandPaletteQuery(state, "ssh -pw topsecret alice@192.168.3.10")
	got = connectPickerVisibleEntries(state)
	if len(got) != 1 || strings.Contains(got[0].label, "topsecret") || strings.Contains(got[0].accessibleName, "topsecret") {
		t.Fatalf("PuTTY password leaked in quick-connect entry: %+v", got)
	}

	// Bare-address rows share their visible label, so their accessible names
	// must differ by protocol.
	setCommandPaletteQuery(state, "192.168.3.222")
	got = connectPickerVisibleEntries(state)
	if len(got) != 4 {
		t.Fatalf("bare address candidate count = %d, want 4", len(got))
	}
	seen := map[string]bool{}
	for _, entry := range got {
		if seen[entry.accessibleName] {
			t.Fatalf("duplicate accessible name %q across protocols", entry.accessibleName)
		}
		seen[entry.accessibleName] = true
		if !strings.Contains(entry.accessibleName, entry.detail) {
			t.Fatalf("accessible name %q does not name protocol %q", entry.accessibleName, entry.detail)
		}
	}
}

func TestConnectPickerQuickConnectInvalidAddressShowsError(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.openConnectPicker()

	for _, query := range []string{"user@", "host:99999", "ssh://"} {
		setCommandPaletteQuery(state, query)
		_, _, empty := state.commandPaletteTexts()
		if empty != state.messages.ActionFeedback.InvalidConnection {
			t.Fatalf("query %q empty text = %q, want invalid connection message", query, empty)
		}
	}
	setCommandPaletteQuery(state, "192.168.3.222")
	if _, _, empty := state.commandPaletteTexts(); empty != state.messages.NewTabPickerEmpty {
		t.Fatalf("valid address empty text = %q, want picker empty message", empty)
	}
}

func TestConnectPickerQuickConnectAlwaysOpensSeparateSessionWhenReusing(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "ssh-box", Address: "192.168.3.10", User: "root", Port: 22, Protocol: protocolSSH},
	}
	state.hosts[0].finish()
	state.hostGroups = nil
	state.startupReuse = true

	openQuick := func(query string, downs int) {
		t.Helper()
		state.openConnectPicker()
		setCommandPaletteQuery(state, query)
		for i := 0; i < downs; i++ {
			state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
		}
		state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	}

	// Two quick connects to the same bare address open two sessions.
	openQuick("192.168.3.222", 0)
	openQuick("192.168.3.222", 0)
	if len(state.sessions) != 2 {
		t.Fatalf("quick connect with reuse enabled opened %d sessions, want 2", len(state.sessions))
	}

	// The SSH quick-connect row below a saved host also opens a new session
	// rather than activating the existing one.
	openQuick("192.168.3.10", 1)
	openQuick("192.168.3.10", 1)
	if len(state.sessions) != 4 {
		t.Fatalf("quick connect matching a saved host opened %d sessions total, want 4", len(state.sessions))
	}
}

func TestConnectPickerKeepsHostColorsAcrossViews(t *testing.T) {
	state := &State{}
	state.hosts = []Host{
		{ID: 1, Label: "web-prod", Address: "192.0.2.1", Group: "web", Color: "#ef4444"},
		{ID: 2, Label: "web-dev", Address: "192.0.2.2", Group: "web"},
	}
	state.hostGroups = []hostGroup{{Name: "web"}}
	palette := &state.commandPalette
	palette.connect = true
	palette.connectExpanded = map[string]bool{"web": true}
	state.rebuildConnectPicker()
	check := func() {
		t.Helper()
		_, prod := connectPickerVisibleRowByLabel(t, state, "web-prod")
		if prod.hostColor != "#ef4444" {
			t.Fatalf("production host color = %q", prod.hostColor)
		}
		for _, entry := range connectPickerVisibleEntries(state) {
			if entry.target != prod.target && entry.hostColor != "" {
				t.Fatalf("unexpected color %q on %q", entry.hostColor, entry.label)
			}
		}
	}
	check()
	palette.search.Insert("192.0.2.1")
	state.refreshCommandPalette()
	if connectPickerVisibleLabelShown(state, "web-dev") {
		t.Fatal("search did not filter out the other host")
	}
	check()
	state.recentConnectSort = true
	state.rebuildRecentConnectPicker("")
	check()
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

func newConnectPickerTreeState(t *testing.T) *State {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "dev-box", Address: "10.0.0.1", User: "root", Port: 22, Protocol: protocolSSH, Group: "dev"},
		{ID: 2, Label: "prod-web-1", Address: "10.0.0.2", User: "root", Port: 22, Protocol: protocolSSH, Group: "prod/web"},
		{ID: 3, Label: "prod-web-2", Address: "10.0.0.3", User: "root", Port: 22, Protocol: protocolSSH, Group: "prod/web"},
		{ID: 4, Label: "prod-db", Address: "10.0.0.4", User: "root", Port: 22, Protocol: protocolSSH, Group: "prod/db"},
		{ID: 5, Label: "ops-win", Address: "10.0.0.5", User: "root", Port: 22, Protocol: protocolSSH, Group: "ops/win"},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.refreshHostGroups()
	state.openConnectPicker()
	return state
}

func connectPickerVisibleRowByFoldKey(t *testing.T, state *State, key string) (int, commandPaletteEntry) {
	t.Helper()
	for row, index := range state.commandPalette.visible {
		entry := state.commandPalette.entries[index]
		if entry.foldKey == key {
			return row, entry
		}
	}
	t.Fatalf("connect picker fold row %q is not visible", key)
	return -1, commandPaletteEntry{}
}

func connectPickerVisibleRowByLabel(t *testing.T, state *State, label string) (int, commandPaletteEntry) {
	t.Helper()
	for row, index := range state.commandPalette.visible {
		entry := state.commandPalette.entries[index]
		if !entry.header && entry.label == label {
			return row, entry
		}
	}
	t.Fatalf("connect picker host row %q is not visible", label)
	return -1, commandPaletteEntry{}
}

func connectPickerVisibleLabelShown(state *State, label string) bool {
	for _, entry := range connectPickerVisibleEntries(state) {
		if !entry.header && entry.label == label {
			return true
		}
	}
	return false
}

func TestConnectPickerTreeGroupsNested(t *testing.T) {
	state := newConnectPickerTreeState(t)
	entries := connectPickerVisibleEntries(state)
	if len(entries) == 0 || entries[0].target != hitConnectPickLocal {
		t.Fatal("the picker should still start with the Local Terminal row")
	}

	prodRow, prod := connectPickerVisibleRowByFoldKey(t, state, "prod")
	if !prod.header || !prod.folds() || prod.expanded || prod.depth != 0 || prod.label != "prod" || prod.detail != "(3)" {
		t.Fatalf("prod row = %+v, want a closed top-level fold row with count (3)", prod)
	}
	opsRow, ops := connectPickerVisibleRowByFoldKey(t, state, "ops")
	if ops.expanded || ops.depth != 0 || ops.label != "ops" {
		t.Fatalf("ops row = %+v, want a closed top-level parent row for a group holding only subgroups", ops)
	}
	for _, entry := range entries {
		if entry.foldKey == "prod/web" || entry.foldKey == "prod/db" || entry.foldKey == "ops/win" {
			t.Fatalf("subgroup %q should begin hidden inside its closed parent", entry.foldKey)
		}
		if !entry.header && entry.target != hitConnectPickLocal && entry.label != state.messages.LocalTerminal {
			t.Fatalf("host %q should begin hidden inside its closed group", entry.label)
		}
	}

	state.foldConnectGroup("prod", true)
	state.foldConnectGroup("ops", true)
	prodRow, prod = connectPickerVisibleRowByFoldKey(t, state, "prod")
	if !prod.expanded {
		t.Fatal("prod group did not open")
	}
	webRow, web := connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	if web.label != "web" || web.depth != 1 || web.detail != "(2)" || web.expanded {
		t.Fatalf("prod/web row = %+v, want an indented closed row labelled web with count (2)", web)
	}
	dbRow, db := connectPickerVisibleRowByFoldKey(t, state, "prod/db")
	if db.label != "db" || db.depth != 1 || db.detail != "(1)" || db.expanded {
		t.Fatalf("prod/db row = %+v, want an indented closed row labelled db with count (1)", db)
	}
	winRow, win := connectPickerVisibleRowByFoldKey(t, state, "ops/win")
	if win.depth != 1 || win.label != "win" || win.expanded {
		t.Fatalf("ops/win row = %+v, want an indented closed subgroup row", win)
	}
	if connectPickerVisibleLabelShown(state, "prod-web-1") {
		t.Fatal("hosts should stay hidden while their group is closed")
	}

	state.foldConnectGroup("prod/web", true)
	state.foldConnectGroup("prod/db", true)
	state.foldConnectGroup("ops/win", true)
	hostRow, host := connectPickerVisibleRowByLabel(t, state, "prod-web-1")
	if hostRow <= webRow || host.depth != 2 || host.groupFolded || host.hostGroup != "prod/web" || host.target != hitConnectPickList.At(2) {
		t.Fatalf("prod-web-1 row = %+v, want the host indented under prod/web", host)
	}
	if hostRow <= prodRow {
		t.Fatalf("host row %d should follow its parent group row %d", hostRow, prodRow)
	}
	if webRow <= prodRow || dbRow <= prodRow {
		t.Fatalf("subgroup rows should follow their parent: prod=%d web=%d db=%d", prodRow, webRow, dbRow)
	}
	dbHostRow, dbHost := connectPickerVisibleRowByLabel(t, state, "prod-db")
	if dbHostRow <= dbRow || dbHost.depth != 2 || dbHost.hostGroup != "prod/db" {
		t.Fatalf("prod-db row = %+v at %d, want depth 2 under prod/db (%d)", dbHost, dbHostRow, dbRow)
	}
	opsHostRow, opsHost := connectPickerVisibleRowByLabel(t, state, "ops-win")
	if opsHostRow <= winRow || opsHostRow <= opsRow || opsHost.depth != 2 || opsHost.hostGroup != "ops/win" {
		t.Fatalf("ops-win row = %+v at %d, want depth 2 under ops/win (%d)", opsHost, opsHostRow, winRow)
	}
}

func TestConnectPickerTreeFoldSearchAndConnect(t *testing.T) {
	state := newConnectPickerTreeState(t)

	setCommandPaletteQuery(state, "prod-web-1")
	row, found := connectPickerVisibleRowByLabel(t, state, "prod-web-1")
	if found.hostGroup != "prod/web" || found.header || row < 0 {
		t.Fatalf("search inside a closed group returned %+v", found)
	}
	if found.target != hitConnectPickList.At(2) {
		t.Fatalf("search returned target %v, want the saved host", found.target)
	}
	setCommandPaletteQuery(state, "")
	if connectPickerVisibleLabelShown(state, "prod-web-1") {
		t.Fatal("search results reopened the closed group")
	}

	prodRow, _ := connectPickerVisibleRowByFoldKey(t, state, "prod")
	state.commandPalette.selected = prodRow
	state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Target: hitCommandPaletteSearch})
	_, prod := connectPickerVisibleRowByFoldKey(t, state, "prod")
	if !prod.expanded {
		t.Fatal("Right did not open the prod group")
	}
	if connectPickerVisibleLabelShown(state, "prod-web-1") {
		t.Fatal("hosts should stay hidden until their own group opens")
	}
	_, web := connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	if web.expanded || !web.folds() {
		t.Fatalf("prod/web should appear closed under its opened parent: %+v", web)
	}

	prodRow, _ = connectPickerVisibleRowByFoldKey(t, state, "prod")
	state.commandPalette.selected = prodRow
	state.Key(gfx.KeyEvent{Key: gfx.KeyLeft, Target: hitCommandPaletteSearch})
	if state.modal != modalCommandPalette {
		t.Fatal("folding a group closed the picker")
	}
	_, prod = connectPickerVisibleRowByFoldKey(t, state, "prod")
	if prod.expanded {
		t.Fatal("Left did not close the prod group")
	}
	for _, entry := range connectPickerVisibleEntries(state) {
		if entry.foldKey == "prod/web" || entry.foldKey == "prod/db" {
			t.Fatalf("child group %q stayed visible inside a closed parent", entry.foldKey)
		}
		if entry.label == "prod-web-1" || entry.label == "prod-db" {
			t.Fatalf("host %q stayed visible inside a closed group", entry.label)
		}
	}
}

func TestConnectPickerTreeFoldPersistsAndHostConnects(t *testing.T) {
	state := newConnectPickerTreeState(t)
	prodRow, _ := connectPickerVisibleRowByFoldKey(t, state, "prod")
	state.commandPalette.selected = prodRow
	state.Key(gfx.KeyEvent{Key: gfx.KeyRight, Target: hitCommandPaletteSearch})
	_, prod := connectPickerVisibleRowByFoldKey(t, state, "prod")
	if !prod.expanded {
		t.Fatal("Right did not open the prod group")
	}

	webRow, _ := connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	state.clickCommandPalette(hitCommandPaletteItems.At(webRow))
	_, web := connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	if !web.expanded {
		t.Fatal("clicking a closed group row did not open it")
	}
	if !connectPickerVisibleLabelShown(state, "prod-web-1") {
		t.Fatal("opening prod/web did not show its hosts")
	}
	webRow, _ = connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	state.clickCommandPalette(hitCommandPaletteItems.At(webRow))
	_, web = connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	if web.expanded {
		t.Fatal("clicking an open group row did not close it")
	}
	if connectPickerVisibleLabelShown(state, "prod-web-1") {
		t.Fatal("closing prod/web left its hosts visible")
	}

	webRow, _ = connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	state.commandPalette.selected = webRow
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	_, web = connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	if !web.expanded {
		t.Fatal("Enter on a group row did not open it")
	}

	hostRow, _ := connectPickerVisibleRowByLabel(t, state, "prod-web-1")
	state.commandPalette.selected = hostRow
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if state.modal != modalNone {
		t.Fatalf("choosing a host left the picker open (modal=%v)", state.modal)
	}
	if len(state.sessions) != 1 || state.sessions[0].host.Label != "prod-web-1" {
		t.Fatalf("choosing a tree host opened sessions %+v", state.sessions)
	}

	state.openConnectPicker()
	_, prod = connectPickerVisibleRowByFoldKey(t, state, "prod")
	if !prod.expanded {
		t.Fatal("reopening the picker during the run should keep the user's opened groups")
	}
	_, web = connectPickerVisibleRowByFoldKey(t, state, "prod/web")
	if !web.expanded || !connectPickerVisibleLabelShown(state, "prod-web-1") {
		t.Fatal("reopening the picker during the run should keep prod/web and its hosts open")
	}
}

func TestConnectPickerTreeRemembersFoldsAfterRestart(t *testing.T) {
	state := newConnectPickerTreeState(t)
	group := state.hostGroupIndex("prod")
	if group < 0 {
		t.Fatal("missing prod group")
	}
	state.hostGroups[group].Expanded = false
	state.save()
	state.foldConnectGroup("prod", true)
	state.foldConnectGroup("prod/web", true)

	reopened := newTestState(t, state.options)
	reopened.openConnectPicker()
	if !connectPickerVisibleLabelShown(reopened, "prod-web-1") {
		t.Fatal("restarting did not restore the open prod/web folder")
	}
	if connectPickerVisibleLabelShown(reopened, "prod-db") {
		t.Fatal("restarting opened a folder that was closed")
	}
	if index := reopened.hostGroupIndex("prod"); index < 0 || reopened.hostGroups[index].Expanded {
		t.Fatal("opening a picker folder changed the hosts page")
	}

	reopened.foldConnectGroup("prod/web", false)
	again := newTestState(t, state.options)
	again.openConnectPicker()
	_, web := connectPickerVisibleRowByFoldKey(t, again, "prod/web")
	if web.expanded || connectPickerVisibleLabelShown(again, "prod-web-1") {
		t.Fatal("restarting reopened a folder the user had closed")
	}
}

func TestConnectPickerTreeKeepsUngroupedFoldThroughStartupSave(t *testing.T) {
	_, options := newWorld(t)
	saved := savedState{
		Theme: "terminal", // Triggers a migration save before the host tree is rebuilt.
		Hosts: []savedHost{
			{Label: "grouped", Group: "team", Address: "grouped.example.com", User: "root", Port: 22},
			{Label: "loose", Address: "loose.example.com", User: "root", Port: 22},
		},
		ConnectExpandedGroups: []string{""},
	}
	if err := saveState(options.StatePath, saved); err != nil {
		t.Fatal(err)
	}

	newTestState(t, options)
	reopened := newTestState(t, options)
	reopened.openConnectPicker()
	if !connectPickerVisibleLabelShown(reopened, "loose") {
		t.Fatal("saving during startup lost the expanded unnamed bucket")
	}
}

func TestConnectPickerTreeUngroupedBucketAndRecentFlat(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "grouped", Address: "10.0.0.1", User: "root", Port: 22, Protocol: protocolSSH, Group: "team"},
		{ID: 2, Label: "loose", Address: "10.0.0.2", User: "root", Port: 22, Protocol: protocolSSH},
	}
	for index := range state.hosts {
		state.hosts[index].finish()
	}
	state.refreshHostGroups()
	state.openConnectPicker()
	_, bucket := connectPickerVisibleRowByFoldKey(t, state, connectPickerUngroupedGroupKey)
	if !bucket.folds() || bucket.expanded || bucket.label != state.messages.HostGroupDefault || bucket.depth != 0 {
		t.Fatalf("unnamed bucket row = %+v, want a closed root row", bucket)
	}
	if connectPickerVisibleLabelShown(state, "loose") {
		t.Fatal("the unnamed bucket should begin closed")
	}
	state.foldConnectGroup(connectPickerUngroupedGroupKey, true)
	_, loose := connectPickerVisibleRowByLabel(t, state, "loose")
	if loose.depth != 1 || loose.hostGroup != state.messages.HostGroupDefault {
		t.Fatalf("loose host row = %+v", loose)
	}
	reopened := newTestState(t, options)
	reopened.openConnectPicker()
	if !connectPickerVisibleLabelShown(reopened, "loose") {
		t.Fatal("restarting did not restore the open unnamed bucket")
	}
	state.foldConnectGroup(connectPickerUngroupedGroupKey, false)
	if connectPickerVisibleLabelShown(state, "loose") {
		t.Fatal("folding the unnamed bucket left its host visible")
	}

	state.recentConnectSort = true
	state.rebuildCommandPalette()
	for _, entry := range connectPickerVisibleEntries(state) {
		if entry.folds() {
			t.Fatalf("the recent view should stay flat, found fold row %q", entry.label)
		}
	}
}

func connectPickerHasAddHostButton(state *State) bool {
	canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 900})
	for _, hit := range canvas.Hits() {
		if hit.ID == hitConnectPickAdd {
			return true
		}
	}
	return false
}

func TestConnectPickerAddHostButtonVisibility(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)

	// Default view shows the button.
	state.openConnectPicker()
	if !connectPickerHasAddHostButton(state) {
		t.Fatal("default new-tab picker should show the Add Host button")
	}

	// Recent view also shows the button.
	state.recentConnectSort = true
	state.rebuildCommandPalette()
	if !connectPickerHasAddHostButton(state) {
		t.Fatal("recent new-tab picker should show the Add Host button")
	}

	// Workspaces view hides the button.
	state.commandPalette.workspaces = true
	state.rebuildCommandPalette()
	if connectPickerHasAddHostButton(state) {
		t.Fatal("workspaces view should hide the Add Host button")
	}

	// Switch-connection mode hides the button.
	state.closeCommandPalette()
	state.recentConnectSort = false
	state.openConnectPickerFor(42)
	if connectPickerHasAddHostButton(state) {
		t.Fatal("switch-connection picker should hide the Add Host button")
	}

	// Terminal-only mode hides the button.
	state.closeCommandPalette()
	state.terminalOnly = true
	state.openConnectPicker()
	if connectPickerHasAddHostButton(state) {
		t.Fatal("terminal-only new-tab picker should hide the Add Host button")
	}
}

func TestConnectPickerAddHostOpensBlankOrPrefilledForm(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)

	// Empty search opens a blank New Host dialog.
	state.openConnectPicker()
	state.Click(hitConnectPickAdd)
	if state.modal != modalNewHost || state.hostDialogMode != hostDialogAdd {
		t.Fatalf("empty search: modal=%v mode=%v, want modalNewHost/hostDialogAdd", state.modal, state.hostDialogMode)
	}
	if state.editor.address.String() != "" || state.editor.user.String() != "" {
		t.Fatalf("empty search should leave fields blank, got addr=%q user=%q", state.editor.address.String(), state.editor.user.String())
	}

	// Plain search keyword opens a blank New Host dialog without prefilling.
	state.Click(hitDialogCancel)
	setCommandPaletteQuery(state, "prod")
	state.Click(hitConnectPickAdd)
	if state.modal != modalNewHost {
		t.Fatalf("plain keyword: modal=%v, want modalNewHost", state.modal)
	}
	if state.editor.address.String() != "" || state.editor.user.String() != "" {
		t.Fatalf("plain keyword should not prefill fields, got addr=%q user=%q", state.editor.address.String(), state.editor.user.String())
	}

	// SSH target prefills address, user, and port.
	state.Click(hitDialogCancel)
	setCommandPaletteQuery(state, "root@10.0.0.8:2222")
	state.Click(hitConnectPickAdd)
	if state.modal != modalNewHost {
		t.Fatalf("ssh target: modal=%v, want modalNewHost", state.modal)
	}
	if state.editor.protocol != protocolSSH || state.editor.address.String() != "10.0.0.8" ||
		state.editor.user.String() != "root" || state.editor.port.String() != "2222" {
		t.Fatalf("ssh prefill got proto=%v addr=%q user=%q port=%q",
			state.editor.protocol, state.editor.address.String(), state.editor.user.String(), state.editor.port.String())
	}

	// Explicit protocol target prefills protocol, address, user, and port.
	state.Click(hitDialogCancel)
	setCommandPaletteQuery(state, "rdp://alice@win.local:3390")
	state.Click(hitConnectPickAdd)
	if state.modal != modalNewHost {
		t.Fatalf("rdp target: modal=%v, want modalNewHost", state.modal)
	}
	if state.editor.protocol != protocolRDP || state.editor.address.String() != "win.local" ||
		state.editor.user.String() != "alice" || state.editor.port.String() != "3390" {
		t.Fatalf("rdp prefill got proto=%v addr=%q user=%q port=%q",
			state.editor.protocol, state.editor.address.String(), state.editor.user.String(), state.editor.port.String())
	}
}

func TestConnectPickerAddHostReturnsAndRefreshesOnCancelAndSave(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.refreshHostGroups()

	state.openConnectPicker()
	state.Click(hitConnectPickAdd)
	if state.modal != modalNewHost {
		t.Fatalf("expected modalNewHost, got %v", state.modal)
	}

	// Cancelling returns to the new-tab connect picker.
	state.Click(hitDialogCancel)
	if state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatalf("cancel should return to connect picker, got modal=%v connect=%v", state.modal, state.commandPalette.connect)
	}

	// Saving returns to the new-tab connect picker and shows the newly added host.
	setCommandPaletteQuery(state, "ops@10.1.2.3")
	state.Click(hitConnectPickAdd)
	state.editor.label.Insert("Edge Box")
	state.Click(hitDialogSubmit)
	if state.modal != modalCommandPalette || !state.commandPalette.connect {
		t.Fatalf("save should return to connect picker, got modal=%v connect=%v err=%q", state.modal, state.commandPalette.connect, state.dialogError)
	}
	if !connectPickerVisibleLabelShown(state, "Edge Box") {
		t.Fatalf("newly saved host should appear in refreshed connect picker, visible=%+v", connectPickerVisibleEntries(state))
	}
}
