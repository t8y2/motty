package netscan

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

const (
	// MaxHosts bounds a single network scan so accidentally wide CIDRs such as
	// /8 fail fast with a clear error instead of exhausting memory or time.
	MaxHosts = 4096
	// MaxPorts is the full TCP port space (1..65535).
	MaxPorts = 65535
)

const (
	// PresetCommonPorts covers common operations, remote-access, web, and
	// database ports.
	PresetCommonPorts = "21-23,25,53,80,110,135,139,143,443,445,993,995,1433,1521,2222,3306,3389,5432,5900-5905,6379,8080,8443,9090,27017"
	// PresetRemotePorts covers standard remote-access ports (SSH, RDP, VNC,
	// Telnet, FTP).
	PresetRemotePorts = "21,22,23,2222,3389,5900-5905"
	// PresetWellKnownPorts scans all well-known ports (1-1024).
	PresetWellKnownPorts = "1-1024"
)

var (
	ErrEmptyTarget   = errors.New("empty target range")
	ErrInvalidTarget = errors.New("invalid IP, CIDR, or range")
	ErrTooManyHosts  = errors.New("target range exceeds maximum host limit")
	ErrEmptyPorts    = errors.New("empty port specification")
	ErrInvalidPort   = errors.New("invalid port or port range")
)

// ParseTargets parses a network-scanner target expression into a sorted,
// deduplicated list of IP addresses. Supported forms (comma/semicolon/space
// separated):
//   - Single IP:            192.168.1.10 or ::1
//   - Last-octet range:     192.168.1.1-254
//   - Full IPv4 range:      192.168.1.10-192.168.2.20
//   - IPv4 CIDR:            192.168.1.0/24 (skips network & broadcast for <=/30)
func ParseTargets(input string) ([]netip.Addr, error) {
	tokens := splitTokens(input)
	if len(tokens) == 0 {
		return nil, ErrEmptyTarget
	}

	seen := make(map[netip.Addr]struct{})
	var out []netip.Addr
	add := func(addr netip.Addr) error {
		addr = addr.Unmap()
		if _, ok := seen[addr]; ok {
			return nil
		}
		if len(out) >= MaxHosts {
			return fmt.Errorf("%w (max %d)", ErrTooManyHosts, MaxHosts)
		}
		seen[addr] = struct{}{}
		out = append(out, addr)
		return nil
	}

	for _, tok := range tokens {
		switch {
		case strings.Contains(tok, "/"):
			prefix, err := netip.ParsePrefix(tok)
			if err != nil {
				return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
			}
			prefix = prefix.Masked()
			rawAddr := prefix.Addr()
			if !rawAddr.Is4() {
				if prefix.Bits() == 128 {
					if err := add(rawAddr); err != nil {
						return nil, err
					}
					continue
				}
				return nil, fmt.Errorf("%w: IPv6 CIDR scan not supported: %q", ErrInvalidTarget, tok)
			}
			addr := rawAddr
			bits := prefix.Bits()
			hostBits := 32 - bits
			if hostBits > 16 {
				return nil, fmt.Errorf("%w (max %d)", ErrTooManyHosts, MaxHosts)
			}
			count := uint64(1) << hostBits
			start := ipv4ToUint32(addr)
			end := start + uint32(count-1)
			// Skip network and broadcast addresses for standard subnets (/0../30).
			if bits <= 30 && count > 2 {
				start++
				end--
			}
			if uint64(end-start)+1 > MaxHosts {
				return nil, fmt.Errorf("%w (max %d)", ErrTooManyHosts, MaxHosts)
			}
			for v := start; ; v++ {
				if err := add(uint32ToIPv4(v)); err != nil {
					return nil, err
				}
				if v == end {
					break
				}
			}

		case strings.Contains(tok, "-"):
			left, right, ok := strings.Cut(tok, "-")
			left, right = strings.TrimSpace(left), strings.TrimSpace(right)
			if !ok || left == "" || right == "" {
				return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
			}
			startAddr, err := netip.ParseAddr(left)
			if err != nil || !startAddr.Unmap().Is4() {
				return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
			}
			startAddr = startAddr.Unmap()
			var endAddr netip.Addr
			if !strings.Contains(right, ".") {
				// Shorthand last-octet form: 192.168.1.1-254
				octet, err := strconv.Atoi(right)
				if err != nil || octet < 0 || octet > 255 {
					return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
				}
				b := startAddr.As4()
				b[3] = byte(octet)
				endAddr = netip.AddrFrom4(b)
			} else {
				parsedEnd, err := netip.ParseAddr(right)
				if err != nil || !parsedEnd.Unmap().Is4() {
					return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
				}
				endAddr = parsedEnd.Unmap()
			}
			start := ipv4ToUint32(startAddr)
			end := ipv4ToUint32(endAddr)
			if start > end {
				return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
			}
			if uint64(end-start)+1 > MaxHosts {
				return nil, fmt.Errorf("%w (max %d)", ErrTooManyHosts, MaxHosts)
			}
			for v := start; ; v++ {
				if err := add(uint32ToIPv4(v)); err != nil {
					return nil, err
				}
				if v == end {
					break
				}
			}

		default:
			addr, err := netip.ParseAddr(tok)
			if err != nil {
				return nil, fmt.Errorf("%w: %q", ErrInvalidTarget, tok)
			}
			if err := add(addr); err != nil {
				return nil, err
			}
		}
	}

	slices.SortFunc(out, func(a, b netip.Addr) int {
		return a.Compare(b)
	})
	return out, nil
}

// ParsePorts parses a port list/range expression such as "22, 80, 443, 3389,
// 5900-5905" into a sorted, deduplicated slice of TCP port numbers.
func ParsePorts(input string) ([]uint16, error) {
	tokens := splitTokens(input)
	if len(tokens) == 0 {
		return nil, ErrEmptyPorts
	}

	var present [MaxPorts + 1]bool
	count := 0
	for _, tok := range tokens {
		if strings.Contains(tok, "-") {
			left, right, ok := strings.Cut(tok, "-")
			left, right = strings.TrimSpace(left), strings.TrimSpace(right)
			if !ok || left == "" || right == "" {
				return nil, fmt.Errorf("%w: %q", ErrInvalidPort, tok)
			}
			start, err := parsePortNumber(left)
			if err != nil {
				return nil, fmt.Errorf("%w: %q", ErrInvalidPort, tok)
			}
			end, err := parsePortNumber(right)
			if err != nil || start > end {
				return nil, fmt.Errorf("%w: %q", ErrInvalidPort, tok)
			}
			for p := int(start); p <= int(end); p++ {
				if !present[p] {
					present[p] = true
					count++
				}
			}
			continue
		}
		port, err := parsePortNumber(tok)
		if err != nil {
			return nil, fmt.Errorf("%w: %q", ErrInvalidPort, tok)
		}
		if !present[port] {
			present[port] = true
			count++
		}
	}

	out := make([]uint16, 0, count)
	for p := 1; p <= MaxPorts; p++ {
		if present[p] {
			out = append(out, uint16(p))
		}
	}
	return out, nil
}

// DefaultSubnet inspects local active network interfaces and returns a
// ready-to-scan LAN IPv4 range string (for example "192.168.1.1-254"). It never
// performs network I/O and falls back to "192.168.1.1-254" when no suitable
// interface is found.
func DefaultSubnet() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "192.168.1.1-254"
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, raw := range addrs {
			ipNet, ok := raw.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			addr, ok := netip.AddrFromSlice(ip4)
			if !ok {
				continue
			}
			ones, bits := ipNet.Mask.Size()
			if bits != 32 {
				continue
			}
			candidate := formatDefaultRange(addr, ones)
			if addr.IsPrivate() {
				return candidate
			}
			if fallback == "" {
				fallback = candidate
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "192.168.1.1-254"
}

func formatDefaultRange(addr netip.Addr, ones int) string {
	// Clamp networks wider than /24 to the host's /24 so the default range is
	// fast to scan on typical LANs.
	if ones < 24 {
		ones = 24
	}
	if ones >= 31 {
		return addr.String()
	}
	prefix := netip.PrefixFrom(addr, ones).Masked()
	start := ipv4ToUint32(prefix.Addr()) + 1
	end := ipv4ToUint32(prefix.Addr()) + (uint32(1) << (32 - ones)) - 2
	startAddr := uint32ToIPv4(start)
	endAddr := uint32ToIPv4(end)
	sb, eb := startAddr.As4(), endAddr.As4()
	if sb[0] == eb[0] && sb[1] == eb[1] && sb[2] == eb[2] {
		return fmt.Sprintf("%d.%d.%d.%d-%d", sb[0], sb[1], sb[2], sb[3], eb[3])
	}
	return fmt.Sprintf("%s-%s", startAddr, endAddr)
}

func parsePortNumber(s string) (uint16, error) {
	v, err := strconv.Atoi(s)
	if err != nil || v < 1 || v > MaxPorts {
		return 0, ErrInvalidPort
	}
	return uint16(v), nil
}

func splitTokens(input string) []string {
	var out []string
	// Normalize comma/semicolon separators while preserving spaces around "-".
	cleaned := strings.ReplaceAll(input, ";", ",")
	for _, part := range strings.Split(cleaned, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// If a user separated tokens with whitespace (and not around a dash),
		// split on whitespace too.
		if strings.ContainsAny(part, " \t\r\n") && !strings.Contains(part, " - ") {
			for _, field := range strings.Fields(part) {
				if field != "" {
					out = append(out, field)
				}
			}
			continue
		}
		out = append(out, part)
	}
	return out
}

func ipv4ToUint32(addr netip.Addr) uint32 {
	b := addr.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func uint32ToIPv4(v uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{
		byte(v >> 24),
		byte(v >> 16),
		byte(v >> 8),
		byte(v),
	})
}
