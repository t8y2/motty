package workbench

import (
	"bytes"
	"net"
	"sort"
	"strings"

	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/remotestats"
)

// The network interface sorts. Default keeps the order the host reported;
// Activity puts the interfaces carrying traffic first. The rest order the
// columns the network tables show.
const (
	networkSortDefault = iota
	networkSortActivity
	networkSortName
	networkSortAddress
	networkSortIPv4
	networkSortIPv6
	networkSortMAC
	networkSortGateway
	networkSortNetmask
	networkSortReceive
	networkSortSend
	networkSortReceivedTotal
	networkSortSentTotal
)

func networkRXActive(n remotestats.Network) bool { return n.HasRate && n.ReceivePerSecond > 0 }
func networkTXActive(n remotestats.Network) bool { return n.HasRate && n.SendPerSecond > 0 }

// networkActive reports whether the interface carried traffic in the latest
// details reading.
func networkActive(n remotestats.Network) bool { return networkRXActive(n) || networkTXActive(n) }

func networkRateText(n remotestats.Network) (down, up string) {
	if !n.HasRate {
		return "—", "—"
	}
	return dashboardRate(n.ReceivePerSecond), dashboardRate(n.SendPerSecond)
}

func networkTotalsText(n remotestats.Network) (rx, tx string) {
	if n.TotalsUnavailable {
		return "—", "—"
	}
	return monitorBytes(n.Received), monitorBytes(n.Sent)
}

// networkIPv4s and networkIPv6s split the collector's addresses by family; the
// collector keeps IPv4 first but never depends on order.
func networkIPv4s(addresses []string) []string {
	var out []string
	for _, address := range addresses {
		if !strings.Contains(address, ":") {
			out = append(out, address)
		}
	}
	return out
}

func networkIPv6s(addresses []string) []string {
	var out []string
	for _, address := range addresses {
		if strings.Contains(address, ":") {
			out = append(out, address)
		}
	}
	return out
}

func networkFirstAddress(addresses []string, ipv6 bool) string {
	list := networkIPv4s(addresses)
	if ipv6 {
		list = networkIPv6s(addresses)
	}
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

// networkAddressLine is the compact sidebar line: the interface's first IPv4
// and first IPv6, so an interface with several addresses of one family stays
// one line; the full list is in the row's hint.
func networkAddressLine(addresses []string) string {
	var parts []string
	if value := networkFirstAddress(addresses, false); value != "" {
		parts = append(parts, value)
	}
	if value := networkFirstAddress(addresses, true); value != "" {
		parts = append(parts, value)
	}
	return strings.Join(parts, " · ")
}

func networkAddressFull(addresses []string) string {
	if len(addresses) == 0 {
		return "—"
	}
	return strings.Join(addresses, " · ")
}

type networkHintLabels struct {
	IPv4, IPv6, MAC, Gateway, Netmask string
}

// networkFullHint describes the interface's long fields, whichever table
// columns are currently shown, one field per line. Transfer rates and totals
// stay out of the hint: the list already shows them.
func networkFullHint(n remotestats.Network, labels networkHintLabels) string {
	lines := []string{n.Name}
	if v4 := networkIPv4s(n.Addresses); len(v4) > 0 {
		lines = append(lines, labels.IPv4+": "+strings.Join(v4, ", "))
	}
	if v6 := networkIPv6s(n.Addresses); len(v6) > 0 {
		lines = append(lines, labels.IPv6+": "+strings.Join(v6, ", "))
	}
	if n.MAC != "" {
		lines = append(lines, labels.MAC+": "+n.MAC)
	}
	if n.Gateway != "" {
		lines = append(lines, labels.Gateway+": "+n.Gateway)
	}
	if n.Netmask != "" {
		lines = append(lines, labels.Netmask+": "+n.Netmask)
	}
	return strings.Join(lines, "\n")
}

func (s *State) networkRowHint(n remotestats.Network) string {
	m := s.messages.Dashboard
	return networkFullHint(n, networkHintLabels{
		IPv4: m.IPv4, IPv6: m.IPv6, MAC: m.MAC, Gateway: m.Gateway, Netmask: m.Netmask,
	})
}

// paintNetworkLEDs draws the interface's RX and TX activity lamps: green when
// receiving, amber when sending, dimmed when the latest reading was idle or
// the interface's rate is not known yet.
func paintNetworkLEDs(c *gfx.Canvas, x, y float32, n remotestats.Network, rx, tx gfx.Color) {
	rxColor, txColor := withAlpha(rx, .22), withAlpha(tx, .22)
	if networkRXActive(n) {
		rxColor = rx
	}
	if networkTXActive(n) {
		txColor = tx
	}
	c.Rounded(gfx.Rect{X: x, Y: y, Width: 6, Height: 6}, 3, rxColor)
	c.Rounded(gfx.Rect{X: x + 10, Y: y, Width: 6, Height: 6}, 3, txColor)
}

func filterNetworks(rows []remotestats.Network, query string) []remotestats.Network {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return append([]remotestats.Network(nil), rows...)
	}
	out := make([]remotestats.Network, 0, len(rows))
	for _, n := range rows {
		if strings.Contains(strings.ToLower(n.Name), q) ||
			strings.Contains(strings.ToLower(n.MAC), q) ||
			strings.Contains(strings.ToLower(n.Gateway), q) ||
			strings.Contains(strings.ToLower(n.Netmask), q) {
			out = append(out, n)
			continue
		}
		matched := false
		for _, address := range n.Addresses {
			if strings.Contains(strings.ToLower(address), q) {
				matched = true
				break
			}
		}
		if matched {
			out = append(out, n)
		}
	}
	return out
}

// sortNetworks returns a sorted copy of rows. Default returns the rows in the
// host's own order. Ties fall back to the interface name so a live activity
// sort does not reshuffle rows that did not change.
func sortNetworks(rows []remotestats.Network, key, dir int) []remotestats.Network {
	out := append([]remotestats.Network(nil), rows...)
	if key == networkSortDefault {
		return out
	}
	if dir == 0 {
		dir = 1
	}
	sort.SliceStable(out, func(i, j int) bool {
		return compareNetworks(out[i], out[j], key, dir) < 0
	})
	return out
}

func compareNetworks(a, b remotestats.Network, key, dir int) int {
	if networkSortMissing(a, key) != networkSortMissing(b, key) {
		// Unknown or unavailable values always sort last, whichever direction
		// the column runs in.
		if networkSortMissing(a, key) {
			return 1
		}
		return -1
	}
	if networkSortMissing(a, key) {
		return compareNetworkName(a, b, 1)
	}
	var cmp int
	switch key {
	case networkSortActivity:
		if networkActive(a) != networkActive(b) {
			if networkActive(a) {
				cmp = -1
			} else {
				cmp = 1
			}
			if dir < 0 {
				cmp = -cmp
			}
		} else {
			cmp = compareNetworkUint(a.ReceivePerSecond+a.SendPerSecond, b.ReceivePerSecond+b.SendPerSecond, dir)
		}
	case networkSortReceive:
		cmp = compareNetworkUint(a.ReceivePerSecond, b.ReceivePerSecond, dir)
	case networkSortSend:
		cmp = compareNetworkUint(a.SendPerSecond, b.SendPerSecond, dir)
	case networkSortReceivedTotal:
		cmp = compareNetworkUint(a.Received, b.Received, dir)
	case networkSortSentTotal:
		cmp = compareNetworkUint(a.Sent, b.Sent, dir)
	case networkSortAddress:
		cmp = compareNetworkIPLists(a.Addresses, b.Addresses, dir)
	case networkSortIPv4:
		cmp = compareNetworkIPLists(networkIPv4s(a.Addresses), networkIPv4s(b.Addresses), dir)
	case networkSortIPv6:
		cmp = compareNetworkIPLists(networkIPv6s(a.Addresses), networkIPv6s(b.Addresses), dir)
	case networkSortMAC:
		cmp = compareNetworkText(a.MAC, b.MAC, dir)
	case networkSortGateway:
		cmp = compareNetworkIPLists([]string{a.Gateway}, []string{b.Gateway}, dir)
	case networkSortNetmask:
		cmp = compareNetworkText(a.Netmask, b.Netmask, dir)
	default:
		cmp = compareNetworkName(a, b, dir)
	}
	if cmp != 0 {
		return cmp
	}
	return compareNetworkName(a, b, 1)
}

func networkSortMissing(n remotestats.Network, key int) bool {
	switch key {
	case networkSortReceive, networkSortSend, networkSortActivity:
		return !n.HasRate
	case networkSortReceivedTotal, networkSortSentTotal:
		return n.TotalsUnavailable
	case networkSortAddress:
		return len(n.Addresses) == 0
	case networkSortIPv4:
		return networkFirstAddress(n.Addresses, false) == ""
	case networkSortIPv6:
		return networkFirstAddress(n.Addresses, true) == ""
	case networkSortMAC:
		return n.MAC == ""
	case networkSortGateway:
		return n.Gateway == ""
	case networkSortNetmask:
		return n.Netmask == ""
	}
	return false
}

func compareNetworkUint(a, b uint64, dir int) int {
	if a == b {
		return 0
	}
	if (a > b) == (dir >= 0) {
		return -1
	}
	return 1
}

func compareNetworkName(a, b remotestats.Network, dir int) int {
	return compareNetworkText(a.Name, b.Name, dir)
}

func compareNetworkText(a, b string, dir int) int {
	first, second := strings.ToLower(a), strings.ToLower(b)
	if first == second {
		return 0
	}
	cmp := 1
	if first < second {
		cmp = -1
	}
	if dir < 0 {
		cmp = -cmp
	}
	return cmp
}

// compareNetworkIPLists compares the first address of two non-empty lists as
// IP values, so 10.0.0.2 sorts before 10.0.0.20.
func compareNetworkIPLists(a, b []string, dir int) int {
	first, second := "", ""
	if len(a) > 0 {
		first = a[0]
	}
	if len(b) > 0 {
		second = b[0]
	}
	ipA, ipB := net.ParseIP(first), net.ParseIP(second)
	var cmp int
	switch {
	case ipA != nil && ipB != nil:
		a4, b4 := ipA.To4(), ipB.To4()
		switch {
		case a4 != nil && b4 != nil:
			cmp = bytes.Compare(a4, b4)
		case a4 != nil:
			cmp = -1
		case b4 != nil:
			cmp = 1
		default:
			cmp = bytes.Compare(ipA.To16(), ipB.To16())
		}
	default:
		cmp = strings.Compare(strings.ToLower(first), strings.ToLower(second))
	}
	if dir < 0 {
		cmp = -cmp
	}
	return cmp
}

// The network table columns. Interface is always shown; every other column is
// chosen from the column menu. The metadata columns (MAC, gateway and netmask)
// start hidden.
const (
	networkColInterface = iota
	networkColIPv4
	networkColIPv6
	networkColMAC
	networkColGateway
	networkColNetmask
	networkColReceive
	networkColSend
	networkColReceivedTotal
	networkColSentTotal
	networkColumnCount
)

type networkColumn struct {
	id      int
	sortKey int
	weight  float32
	numeric bool
}

var networkTableColumns = [networkColumnCount]networkColumn{
	{id: networkColInterface, sortKey: networkSortName, weight: 1.25},
	{id: networkColIPv4, sortKey: networkSortIPv4, weight: 1.1},
	{id: networkColIPv6, sortKey: networkSortIPv6, weight: 1.45},
	{id: networkColMAC, sortKey: networkSortMAC, weight: 1.15},
	{id: networkColGateway, sortKey: networkSortGateway, weight: 1.05},
	{id: networkColNetmask, sortKey: networkSortNetmask, weight: .95},
	{id: networkColReceive, sortKey: networkSortReceive, weight: .75, numeric: true},
	{id: networkColSend, sortKey: networkSortSend, weight: .75, numeric: true},
	{id: networkColReceivedTotal, sortKey: networkSortReceivedTotal, weight: .85, numeric: true},
	{id: networkColSentTotal, sortKey: networkSortSentTotal, weight: .85, numeric: true},
}

func networkColumnBit(id int) uint16 { return 1 << uint(id) }

var networkColumnsDefault = networkColumnBit(networkColInterface) |
	networkColumnBit(networkColIPv4) |
	networkColumnBit(networkColIPv6) |
	networkColumnBit(networkColReceive) |
	networkColumnBit(networkColSend) |
	networkColumnBit(networkColReceivedTotal) |
	networkColumnBit(networkColSentTotal)

// networkColumnsMask resolves the stored mask: zero means the default set, and
// the interface column can never be turned off.
func networkColumnsMask(mask uint16) uint16 {
	if mask == 0 {
		return networkColumnsDefault
	}
	return mask | networkColumnBit(networkColInterface)
}

func networkColumnsToggle(mask uint16, id int) uint16 {
	if id == networkColInterface {
		return networkColumnsMask(mask)
	}
	return networkColumnsMask(mask) ^ networkColumnBit(id)
}

func networkVisibleColumns(mask uint16) []networkColumn {
	mask = networkColumnsMask(mask)
	columns := make([]networkColumn, 0, networkColumnCount)
	for _, column := range networkTableColumns {
		if mask&networkColumnBit(column.id) != 0 {
			columns = append(columns, column)
		}
	}
	return columns
}

func networkColumnSortKey(id int) int {
	if id >= 0 && id < len(networkTableColumns) {
		return networkTableColumns[id].sortKey
	}
	return networkSortDefault
}

func networkColumnLabel(m i18n.DashboardMessages, id int) string {
	switch id {
	case networkColInterface:
		return m.Interface
	case networkColIPv4:
		return m.IPv4
	case networkColIPv6:
		return m.IPv6
	case networkColMAC:
		return m.MAC
	case networkColGateway:
		return m.Gateway
	case networkColNetmask:
		return m.Netmask
	case networkColReceive:
		return m.Receive
	case networkColSend:
		return m.Send
	case networkColReceivedTotal:
		return m.ReceivedTotal
	case networkColSentTotal:
		return m.SentTotal
	}
	return ""
}

// networkCellText is one cell's displayed value and whether the reading does
// not provide it (shown as a dash in the muted ink).
func networkCellText(n remotestats.Network, id int) (string, bool) {
	switch id {
	case networkColInterface:
		return n.Name, n.Name == ""
	case networkColIPv4:
		if value := networkFirstAddress(n.Addresses, false); value != "" {
			return value, false
		}
		return "—", true
	case networkColIPv6:
		if value := networkFirstAddress(n.Addresses, true); value != "" {
			return value, false
		}
		return "—", true
	case networkColMAC:
		if n.MAC != "" {
			return n.MAC, false
		}
		return "—", true
	case networkColGateway:
		if n.Gateway != "" {
			return n.Gateway, false
		}
		return "—", true
	case networkColNetmask:
		if n.Netmask != "" {
			return n.Netmask, false
		}
		return "—", true
	case networkColReceive:
		down, _ := networkRateText(n)
		return down, !n.HasRate
	case networkColSend:
		_, up := networkRateText(n)
		return up, !n.HasRate
	case networkColReceivedTotal:
		rx, _ := networkTotalsText(n)
		return rx, n.TotalsUnavailable
	case networkColSentTotal:
		_, tx := networkTotalsText(n)
		return tx, n.TotalsUnavailable
	}
	return "—", true
}

// networkColumnRects divides the row width by the visible columns' weights.
// The returned rectangles carry only X and Width; the caller sets Y and Height.
func networkColumnRects(x, width float32, columns []networkColumn, inset, gap float32) []gfx.Rect {
	if len(columns) == 0 {
		return nil
	}
	total := float32(0)
	for _, column := range columns {
		total += column.weight
	}
	usable := max(0, width-2*inset)
	rects := make([]gfx.Rect, len(columns))
	cursor := x + inset
	for index, column := range columns {
		columnWidth := usable * column.weight / total
		rects[index] = gfx.Rect{X: cursor, Width: max(0, columnWidth-gap)}
		cursor += columnWidth
	}
	return rects
}

// networkSortIndicator is the arrow a sortable header shows: inactive columns
// show the neutral double arrow, the active column shows the direction of its
// first comparison (numeric columns start high to low, text columns A to Z).
func networkSortIndicator(key, active int, dir int) string {
	if key != active {
		return " ↕"
	}
	numeric := key == networkSortActivity || key == networkSortReceive || key == networkSortSend ||
		key == networkSortReceivedTotal || key == networkSortSentTotal
	ascending := dir < 0
	if !numeric {
		ascending = dir >= 0
	}
	if ascending {
		return " ↑"
	}
	return " ↓"
}

// paintDashboardNetworkRates draws the overview card's down/up values in the
// network pair's colors instead of one neutral string.
func paintDashboardNetworkRates(c *gfx.Canvas, down, up string, b gfx.Rect, size, weight float32, rx, tx gfx.Color) {
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	downText, upText := "↓ "+down, "↑ "+up
	downW := c.TextWidthWeight(downText, size, weight)
	upW := c.TextWidthWeight(upText, size, weight)
	gap := float32(8)
	if downW+gap+upW <= b.Width {
		monitorRight(c, upText, b, size, tx, weight)
		monitorRight(c, downText, gfx.Rect{X: b.X, Y: b.Y, Width: b.Width - upW - gap, Height: b.Height}, size, rx, weight)
		return
	}
	half := max(0, (b.Width-gap)/2)
	monitorRight(c, downText, gfx.Rect{X: b.X, Y: b.Y, Width: half, Height: b.Height}, size, rx, weight)
	monitorRight(c, upText, gfx.Rect{X: b.X + half + gap, Y: b.Y, Width: max(0, b.Width-half-gap), Height: b.Height}, size, tx, weight)
}
