package workbench

import (
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/monitoring"
	"motty/internal/remotestats"
	"motty/internal/systemid"
)

func TestNetworkAddressFormatting(t *testing.T) {
	addresses := []string{"10.0.0.2", "fe80::1", "10.0.0.3", "2001:db8::5"}
	if got := networkFirstAddress(addresses, false); got != "10.0.0.2" {
		t.Fatalf("first IPv4 = %q", got)
	}
	if got := networkFirstAddress(addresses, true); got != "fe80::1" {
		t.Fatalf("first IPv6 = %q", got)
	}
	if got := networkFirstAddress([]string{"fe80::1"}, false); got != "" {
		t.Fatalf("missing IPv4 = %q", got)
	}
	if got := networkAddressLine(addresses); got != "10.0.0.2 · fe80::1" {
		t.Fatalf("line = %q", got)
	}
	if got := networkAddressFull(addresses); got != "10.0.0.2 · fe80::1 · 10.0.0.3 · 2001:db8::5" {
		t.Fatalf("full = %q", got)
	}
}

func TestNetworkColumnsDefaultAndToggle(t *testing.T) {
	if got := networkColumnsMask(0); got != networkColumnsDefault {
		t.Fatalf("zero mask = %#x, want default %#x", got, networkColumnsDefault)
	}
	for _, column := range []int{networkColInterface, networkColIPv4, networkColIPv6, networkColReceive, networkColSend, networkColReceivedTotal, networkColSentTotal} {
		if networkColumnsDefault&networkColumnBit(column) == 0 {
			t.Errorf("column %d must be shown by default", column)
		}
	}
	for _, column := range []int{networkColMAC, networkColGateway, networkColNetmask} {
		if networkColumnsDefault&networkColumnBit(column) != 0 {
			t.Errorf("column %d must start hidden", column)
		}
	}
	if got := networkColumnsToggle(0, networkColInterface); got != networkColumnsDefault {
		t.Fatalf("interface column must stay shown: %#x", got)
	}
	mask := networkColumnsToggle(0, networkColMAC)
	if mask&networkColumnBit(networkColMAC) == 0 || mask&networkColumnBit(networkColInterface) == 0 {
		t.Fatalf("MAC toggle = %#x", mask)
	}
	mask = networkColumnsToggle(mask, networkColIPv6)
	if mask&networkColumnBit(networkColIPv6) != 0 {
		t.Fatalf("IPv6 toggle off = %#x", mask)
	}
	visible := networkVisibleColumns(mask)
	foundMAC := false
	for _, column := range visible {
		if column.id == networkColMAC {
			foundMAC = true
		}
	}
	if !foundMAC {
		t.Fatal("MAC column must appear after enabling it")
	}
	if len(visible) == 0 || visible[0].id != networkColInterface {
		t.Fatalf("interface must remain the first column: %+v", visible)
	}
}

func TestNetworkColumnRectsStayInsideWidth(t *testing.T) {
	mask := networkColumnsDefault
	for _, column := range []int{networkColMAC, networkColGateway, networkColNetmask} {
		mask |= networkColumnBit(column)
	}
	columns := networkVisibleColumns(mask)
	for _, width := range []float32{420, 800, 1200} {
		rects := networkColumnRects(10, width, columns, 8, 8)
		if len(rects) != len(columns) {
			t.Fatalf("width %v: got %d rects, want %d", width, len(rects), len(columns))
		}
		previousRight := float32(0)
		for index, rect := range rects {
			if rect.Width <= 0 {
				t.Errorf("width %v: column %d width %v", width, columns[index].id, rect.Width)
			}
			if index > 0 && rect.X < previousRight {
				t.Errorf("width %v: column %d overlaps previous (x %v < %v)", width, columns[index].id, rect.X, previousRight)
			}
			previousRight = rect.X + rect.Width
			if index == len(rects)-1 && previousRight > 10+width {
				t.Errorf("width %v: last column ends at %v past %v", width, previousRight, 10+width)
			}
		}
	}
}

func TestNetworkFullHintKeepsHiddenFields(t *testing.T) {
	labels := networkHintLabels{IPv4: "IPv4", IPv6: "IPv6", MAC: "MAC", Gateway: "Gateway", Netmask: "Netmask"}
	n := remotestats.Network{
		Name: "eth0", HasRate: true, ReceivePerSecond: 10, SendPerSecond: 20, Received: 100, Sent: 200,
		Addresses: []string{"10.0.0.2", "10.0.0.3", "fe80::1", "2001:db8::5"},
		MAC:       "aa:bb:cc:dd:ee:ff", Gateway: "10.0.0.1", Netmask: "255.255.255.0",
	}
	hint := networkFullHint(n, labels)
	want := "eth0\nIPv4: 10.0.0.2, 10.0.0.3\nIPv6: fe80::1, 2001:db8::5\nMAC: aa:bb:cc:dd:ee:ff\nGateway: 10.0.0.1\nNetmask: 255.255.255.0"
	if hint != want {
		t.Fatalf("hint = %q, want %q", hint, want)
	}
	for _, unwanted := range []string{"RX", "TX", "Total received", "Total sent"} {
		if strings.Contains(hint, unwanted) {
			t.Errorf("hint %q must not list transfer numbers (%q)", hint, unwanted)
		}
	}
}

func TestNetworkCellTextSplitsAddressFamilies(t *testing.T) {
	n := remotestats.Network{Name: "eth0", HasRate: true, ReceivePerSecond: 10, SendPerSecond: 20,
		Addresses: []string{"10.0.0.2", "10.0.0.3", "fe80::1", "2001:db8::5"},
		MAC:       "aa:bb:cc:dd:ee:ff", Gateway: "10.0.0.1", Netmask: "255.255.255.0"}
	cases := map[int]string{
		networkColInterface: "eth0", networkColIPv4: "10.0.0.2", networkColIPv6: "fe80::1",
		networkColMAC: "aa:bb:cc:dd:ee:ff", networkColGateway: "10.0.0.1", networkColNetmask: "255.255.255.0",
		networkColReceive: "10 B/s", networkColSend: "20 B/s", networkColReceivedTotal: "0 B", networkColSentTotal: "0 B",
	}
	for column, want := range cases {
		if got, missing := networkCellText(n, column); got != want || missing {
			t.Errorf("column %d = %q, missing %v; want %q", column, got, missing, want)
		}
	}
	if got, missing := networkCellText(remotestats.Network{Name: "eth1"}, networkColIPv4); got != "—" || !missing {
		t.Fatalf("missing IPv4 = %q, %v", got, missing)
	}
	if got, missing := networkCellText(remotestats.Network{Name: "eth1"}, networkColMAC); got != "—" || !missing {
		t.Fatalf("missing MAC = %q, %v", got, missing)
	}
}

func TestNetworkActivityLamps(t *testing.T) {
	if networkRXActive(remotestats.Network{ReceivePerSecond: 1}) || networkTXActive(remotestats.Network{SendPerSecond: 1}) {
		t.Fatal("interface without a rate must not look active")
	}
	idle := remotestats.Network{HasRate: true}
	if networkRXActive(idle) || networkTXActive(idle) || networkActive(idle) {
		t.Fatal("zero rates are idle")
	}
	rxOnly := remotestats.Network{HasRate: true, ReceivePerSecond: 10}
	if !networkRXActive(rxOnly) || networkTXActive(rxOnly) || !networkActive(rxOnly) {
		t.Fatal("rx-only activity")
	}
	txOnly := remotestats.Network{HasRate: true, SendPerSecond: 10}
	if networkRXActive(txOnly) || !networkTXActive(txOnly) || !networkActive(txOnly) {
		t.Fatal("tx-only activity")
	}
	if down, up := networkRateText(rxOnly); down == "—" || up != "0 B/s" {
		t.Fatalf("rates = %q / %q", down, up)
	}
	if down, up := networkRateText(remotestats.Network{}); down != "—" || up != "—" {
		t.Fatalf("unknown rates = %q / %q", down, up)
	}
}

func TestFilterNetworksMatchesNameAndAddresses(t *testing.T) {
	rows := []remotestats.Network{
		{Name: "eth0", Addresses: []string{"192.168.1.10", "fe80::1"}},
		{Name: "eth1", Addresses: []string{"10.0.8.21"}},
		{Name: "docker0", Addresses: []string{"172.17.0.1"}},
	}
	if got := filterNetworks(rows, "  192.168. "); len(got) != 1 || got[0].Name != "eth0" {
		t.Fatalf("address filter = %+v", got)
	}
	if got := filterNetworks(rows, "FE80"); len(got) != 1 || got[0].Name != "eth0" {
		t.Fatalf("ipv6 filter = %+v", got)
	}
	if got := filterNetworks(rows, "eth"); len(got) != 2 || got[0].Name != "eth0" || got[1].Name != "eth1" {
		t.Fatalf("name filter = %+v", got)
	}
	if got := filterNetworks(rows, "missing"); len(got) != 0 {
		t.Fatalf("no match = %+v", got)
	}
	if got := filterNetworks(rows, ""); len(got) != len(rows) {
		t.Fatalf("empty query = %+v", got)
	}
}

func TestSortNetworksActivityAndColumns(t *testing.T) {
	rows := []remotestats.Network{
		{Name: "eth0", HasRate: true, ReceivePerSecond: 100, SendPerSecond: 10, Received: 500, Sent: 20, Addresses: []string{"10.0.0.20"}},
		{Name: "eth1", HasRate: true, ReceivePerSecond: 10, SendPerSecond: 300, Received: 1000, Sent: 5, Addresses: []string{"10.0.0.2"}},
		{Name: "docker0", HasRate: true, Addresses: []string{"172.17.0.1"}},
		{Name: "eth2", HasRate: false, Addresses: []string{"192.168.1.2"}},
	}
	if got := sortNetworks(rows, networkSortDefault, 1); got[0].Name != "eth0" || got[3].Name != "eth2" {
		t.Fatalf("default order changed: %+v", got)
	}
	// eth1 carries 310 B/s, eth0 110 B/s; docker0 is idle; eth2 has no reading.
	got := sortNetworks(rows, networkSortActivity, 1)
	if got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "docker0" || got[3].Name != "eth2" {
		t.Fatalf("activity order = %+v", got)
	}
	if got := sortNetworks(rows, networkSortReceive, 1); got[0].Name != "eth0" {
		t.Fatalf("receive desc = %+v", got)
	}
	if got := sortNetworks(rows, networkSortReceive, -1); got[0].Name != "docker0" || got[1].Name != "eth1" || got[2].Name != "eth0" || got[3].Name != "eth2" {
		t.Fatalf("receive asc must put unknown last, got %+v", got)
	}
	if got := sortNetworks(rows, networkSortReceivedTotal, 1); got[0].Name != "eth1" {
		t.Fatalf("received total = %+v", got)
	}
	if got := sortNetworks(rows, networkSortSentTotal, 1); got[0].Name != "eth0" {
		t.Fatalf("sent total = %+v", got)
	}
	if got := sortNetworks(rows, networkSortName, 1); got[0].Name != "docker0" {
		t.Fatalf("name order = %+v", got)
	}
	// Numeric IP order: .2 before .20, IPv4 before IPv6, missing last.
	if got := sortNetworks(rows, networkSortAddress, 1); got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "docker0" || got[3].Name != "eth2" {
		t.Fatalf("address order = %+v", got)
	}
}

func TestSortNetworksFamilyAddressesAndMetadata(t *testing.T) {
	rows := []remotestats.Network{
		{Name: "eth0", Addresses: []string{"192.168.1.20", "2001:db8::20"}, MAC: "bb:bb:bb:bb:bb:bb", Gateway: "192.168.1.10", Netmask: "255.255.255.0"},
		{Name: "eth1", Addresses: []string{"192.168.1.3", "2001:db8::3"}, MAC: "aa:aa:aa:aa:aa:aa", Gateway: "192.168.1.2", Netmask: "255.255.0.0"},
		{Name: "eth2"},
	}
	if got := sortNetworks(rows, networkSortIPv4, 1); got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "eth2" {
		t.Fatalf("IPv4 sort = %+v", got)
	}
	if got := sortNetworks(rows, networkSortIPv6, 1); got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "eth2" {
		t.Fatalf("IPv6 sort = %+v", got)
	}
	if got := sortNetworks(rows, networkSortMAC, 1); got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "eth2" {
		t.Fatalf("MAC sort = %+v", got)
	}
	if got := sortNetworks(rows, networkSortGateway, 1); got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "eth2" {
		t.Fatalf("gateway sort = %+v", got)
	}
	if got := sortNetworks(rows, networkSortNetmask, 1); got[0].Name != "eth1" || got[1].Name != "eth0" || got[2].Name != "eth2" {
		t.Fatalf("netmask sort = %+v", got)
	}
	if got := filterNetworks(rows, "aa:aa"); len(got) != 1 || got[0].Name != "eth1" {
		t.Fatalf("MAC filter = %+v", got)
	}
	if got := filterNetworks(rows, "255.255.0.0"); len(got) != 1 || got[0].Name != "eth1" {
		t.Fatalf("netmask filter = %+v", got)
	}
}

func TestSortNetworksTotalsUnavailableLast(t *testing.T) {
	rows := []remotestats.Network{
		{Name: "win-a", TotalsUnavailable: true, Received: 9},
		{Name: "win-b", Received: 4},
	}
	got := sortNetworks(rows, networkSortReceivedTotal, 1)
	if got[0].Name != "win-b" || got[1].Name != "win-a" {
		t.Fatalf("missing totals must sort last, got %+v", got)
	}
}

func TestDashboardNetworkRowsFilterAndSort(t *testing.T) {
	row := &dashboardRow{snapshot: monitoring.Snapshot{Details: remotestats.Details{Networks: []remotestats.Network{
		{Name: "eth0", HasRate: true, ReceivePerSecond: 10, Addresses: []string{"10.0.0.20"}},
		{Name: "eth1", HasRate: true, ReceivePerSecond: 90, Addresses: []string{"10.0.0.2"}},
	}}}}
	if got := row.dashboardNetworkRows(""); got[0].Name != "eth0" || got[1].Name != "eth1" {
		t.Fatalf("default detail rows = %+v", got)
	}
	if got := row.dashboardNetworkRows("10.0.0.2 "); len(got) != 2 {
		// 10.0.0.20 also contains 10.0.0.2; narrow with the exact host suffix.
		t.Fatalf("prefix filter = %+v", got)
	}
	if got := row.dashboardNetworkRows("0.20"); len(got) != 1 || got[0].Name != "eth0" {
		t.Fatalf("address filter = %+v", got)
	}
	row.networkSort, row.networkSortDir = networkSortReceive, 1
	if got := row.dashboardNetworkRows(""); got[0].Name != "eth1" {
		t.Fatalf("receive sort = %+v", got)
	}
}

func TestDashboardNetworkHeightReservesSearchRow(t *testing.T) {
	row := &dashboardRow{page: 2, snapshot: monitoring.Snapshot{Details: remotestats.Details{Networks: []remotestats.Network{{Name: "eth0"}}}}}
	w := float32(800)
	got := dashboardHostHeight(row, w)
	want := dashboardHeadingHeight(w) + 178 + dashboardNetworkSearchRow + 38 + 44
	if got != want {
		t.Fatalf("network card height = %v, want %v", got, want)
	}
}

func TestDashboardNetworkSortHeaderFocusAndKeyboard(t *testing.T) {
	for _, simple := range []bool{false, true} {
		name := "detailed"
		if simple {
			name = "simple"
		}
		t.Run(name, func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.activeSection = sectionDashboard
			host := Host{ID: 1, CatalogID: "h1", Label: "prod", Address: "10.0.0.2", User: "u", Port: 22, Protocol: protocolSSH, System: systemid.Linux}
			state.hosts = []Host{host}
			panel := monitoring.Panel{ID: "panel-net", Name: "net", Hosts: []string{host.CatalogID}, Interval: 5, Retention: 60, Simple: simple}
			panel.Normalize()
			state.dashboard.panels = []monitoring.Panel{panel}
			state.dashboard.active = panel.ID
			state.dashboard.running = map[string]bool{panel.ID: true}
			state.dashboard.engine.Set(panel, true)
			state.dashboard.engine.Details(host.CatalogID, remotestats.Details{Networks: []remotestats.Network{
				{Name: "eth0", HasRate: true, ReceivePerSecond: 10, Addresses: []string{"10.0.0.20"}},
				{Name: "eth1", HasRate: true, ReceivePerSecond: 90, Addresses: []string{"10.0.0.2"}},
			}}, false)
			state.dashboard.engine.SetStatus(host.CatalogID, monitoring.Live)
			row := state.dashboardSummary(&state.dashboard.panels[0], host.CatalogID)
			row.page, row.simplePage = 2, 2
			view := openWorkbenchHeadless(t, state)
			headerID := hitDashboardNetworkSort.At(int(host.ID)*16 + networkColInterface)
			hit, ok := hitByIDSnapshot(view.Snapshot().Hits, headerID)
			if !ok || hit.Role != gfx.RoleButton || !hit.Focusable {
				t.Fatalf("network sort header hit = %+v, ok %v; want a focusable button", hit, ok)
			}
			driver := view.Driver()
			reached := false
			for range 160 {
				if err := driver.Key(gfx.KeyTab, 0); err != nil {
					t.Fatal(err)
				}
				if view.Snapshot().Focused == headerID {
					reached = true
					break
				}
			}
			if !reached {
				t.Fatalf("Tab never focused the network sort header (last focus %v)", view.Snapshot().Focused)
			}
			if err := driver.Key(gfx.KeyEnter, 0); err != nil {
				t.Fatal(err)
			}
			row = state.dashboardSummary(&state.dashboard.panels[0], host.CatalogID)
			if row.networkSort != networkSortName || row.networkSortDir != 1 {
				t.Fatalf("Enter sort = %d/%d, want interface ascending", row.networkSort, row.networkSortDir)
			}
			if err := driver.Key(gfx.KeySpace, 0); err != nil {
				t.Fatal(err)
			}
			if row.networkSort != networkSortName || row.networkSortDir != -1 {
				t.Fatalf("Space sort = %d/%d, want interface descending", row.networkSort, row.networkSortDir)
			}
		})
	}
}

func TestMonitorRefilterNetworks(t *testing.T) {
	p := &monitorView{networks: []remotestats.Network{
		{Name: "eth0", Addresses: []string{"10.0.0.20"}},
		{Name: "eth1", Addresses: []string{"10.0.0.2"}},
	}}
	p.refilterNetworks()
	if len(p.networkShown) != 2 || p.networkShown[0].Name != "eth0" {
		t.Fatalf("default shown = %+v", p.networkShown)
	}
	p.networkSort, p.networkSortDir = networkSortAddress, 1
	p.refilterNetworks()
	if len(p.networkShown) != 2 || p.networkShown[0].Name != "eth1" {
		t.Fatalf("address sort = %+v", p.networkShown)
	}
	p.networks = p.networks[:1]
	p.refilterNetworks()
	if len(p.networkShown) != 1 {
		t.Fatalf("filtered shown = %+v", p.networkShown)
	}
}
