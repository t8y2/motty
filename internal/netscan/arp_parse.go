package netscan

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// parseProcNetARP parses Linux /proc/net/arp content into an IP -> MAC map.
func parseProcNetARP(content string) map[netip.Addr]string {
	out := make(map[netip.Addr]string)
	scanner := bufio.NewScanner(strings.NewReader(content))
	first := true
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if first {
			first = false
			continue
		}
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		addr, err := netip.ParseAddr(fields[0])
		if err != nil {
			continue
		}
		mac, ok := normalizeMAC(fields[3])
		if !ok {
			continue
		}
		out[addr.Unmap()] = mac
	}
	return out
}

// parseARPOutput parses the output of `arp -an` (macOS / BSD / Linux) or
// `arp -a` (Windows) into an IP -> MAC map.
func parseARPOutput(output string) map[netip.Addr]string {
	out := make(map[netip.Addr]string)
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ipStr, macStr string
		// Unix `arp -an`: "? (192.168.1.1) at aa:bb:cc:dd:ee:ff on en0 ..."
		if open := strings.IndexByte(line, '('); open >= 0 {
			if close := strings.IndexByte(line[open+1:], ')'); close > 0 {
				ipStr = line[open+1 : open+1+close]
				rest := line[open+1+close+1:]
				for _, field := range strings.Fields(rest) {
					if m, ok := normalizeMAC(field); ok {
						macStr = m
						break
					}
				}
			}
		} else {
			// Windows `arp -a`: "  192.168.1.1           aa-bb-cc-dd-ee-ff     dynamic"
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				ipStr = fields[0]
				if m, ok := normalizeMAC(fields[1]); ok {
					macStr = m
				}
			}
		}
		if ipStr == "" || macStr == "" {
			continue
		}
		addr, err := netip.ParseAddr(ipStr)
		if err != nil {
			continue
		}
		out[addr.Unmap()] = macStr
	}
	return out
}

// normalizeMAC validates and normalizes a 6-byte Ethernet MAC address to
// uppercase colon-separated form (AA:BB:CC:DD:EE:FF). It rejects incomplete,
// all-zero, and broadcast addresses.
func normalizeMAC(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "(incomplete)") {
		return "", false
	}
	sep := ":"
	if strings.Contains(raw, "-") && !strings.Contains(raw, ":") {
		sep = "-"
	}
	parts := strings.Split(raw, sep)
	if len(parts) != 6 {
		return "", false
	}
	var octets [6]byte
	allZero, allFF := true, true
	for i, p := range parts {
		if len(p) == 0 || len(p) > 2 {
			return "", false
		}
		v, err := strconv.ParseUint(p, 16, 8)
		if err != nil {
			return "", false
		}
		b := byte(v)
		octets[i] = b
		if b != 0 {
			allZero = false
		}
		if b != 0xff {
			allFF = false
		}
	}
	if allZero || allFF {
		return "", false
	}
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
		octets[0], octets[1], octets[2], octets[3], octets[4], octets[5]), true
}

// localInterfaceInfo returns local IP -> MAC mappings and local directly
// connected IPv4 prefixes without touching the network.
func localInterfaceInfo() (map[netip.Addr]string, []netip.Prefix) {
	macs := make(map[netip.Addr]string)
	var prefixes []netip.Prefix
	ifaces, err := net.Interfaces()
	if err != nil {
		return macs, prefixes
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		mac, hasMAC := normalizeMAC(iface.HardwareAddr.String())
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			ipNet, ok := raw.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipNet.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if hasMAC {
				macs[addr] = mac
			}
			if addr.Is4() && iface.Flags&net.FlagLoopback == 0 {
				ones, bits := ipNet.Mask.Size()
				if bits == 32 && ones > 0 {
					prefixes = append(prefixes, netip.PrefixFrom(addr, ones).Masked())
				}
			}
		}
	}
	return macs, prefixes
}
