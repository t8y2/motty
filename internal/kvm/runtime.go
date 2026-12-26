package kvm

import (
	"context"
	"encoding/json"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

var diskTargetPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

type neighborKey struct {
	bridge, mac string
}

// RuntimeReader 仅供同一宿主机的一次列表刷新顺序使用，避免跨连接或刷新复用邻居表。
type RuntimeReader struct {
	Runner    Runner
	neighbors map[neighborKey][]string
}

// Runtime fills in IP addresses and disk capacities that are not part of the
// persistent definition. Only running guests are queried and every lookup is
// best effort: a failure leaves that value empty instead of failing the read.
func Runtime(ctx context.Context, r Runner, c Config) Config {
	return (&RuntimeReader{Runner: r}).Read(ctx, c)
}

func (reader *RuntimeReader) Read(ctx context.Context, c Config) Config {
	r := reader.Runner
	if c.State != "running" || ctx.Err() != nil {
		return c
	}
	if c.Source == Proxmox {
		if !vmid.MatchString(c.ID) {
			return c
		}
		runtimePVE(ctx, r, &c)
		return c
	}
	if c.Source != Libvirt || !uuid.MatchString(c.ID) {
		return c
	}
	if hasNetworkMAC(c.Networks) {
		applyLibvirtAddresses(ctx, r, &c)
		reader.fillBridgeAddresses(ctx, c.Networks)
	}
	for i := range c.Disks {
		if ctx.Err() != nil {
			break
		}
		target := c.Disks[i].Target
		if !diskTargetPattern.MatchString(target) {
			continue
		}
		raw, err := run(ctx, r, "virsh domblkinfo", virsh+"domblkinfo "+c.ID+" "+target)
		if err != nil {
			continue
		}
		c.Disks[i].Size = parseCapacity(raw)
	}
	return c
}

func hasNetworkMAC(networks []Network) bool {
	for _, network := range networks {
		if network.mac != "" {
			return true
		}
	}
	return false
}

func appendAddress(ips []string, ip string) []string {
	if ip == "" {
		return ips
	}
	for _, existing := range ips {
		if existing == ip {
			return ips
		}
	}
	return append(ips, ip)
}

// applyLibvirtAddresses tries the default domifaddr sources first, then each
// source explicitly. A bridged guest often has no libvirt DHCP lease, and some
// virsh versions return an empty table from the default instead of falling
// through to the guest agent or the host ARP table.
func applyLibvirtAddresses(ctx context.Context, r Runner, c *Config) {
	if raw, err := run(ctx, r, "virsh domifaddr", virsh+"domifaddr "+c.ID); err == nil {
		if applyInterfaceAddresses(c, raw) {
			return
		}
	}
	for _, source := range []string{"agent", "lease", "arp"} {
		if ctx.Err() != nil {
			return
		}
		raw, err := run(ctx, r, "virsh domifaddr", virsh+"domifaddr "+c.ID+" --source "+source)
		if err != nil {
			continue
		}
		if applyInterfaceAddresses(c, raw) {
			return
		}
	}
}

// applyInterfaceAddresses joins virsh domifaddr rows to the persistent
// interfaces by MAC. Host-side interface names are ignored and never stored.
func applyInterfaceAddresses(c *Config, raw string) bool {
	found := false
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.EqualFold(fields[2], "ipv4") {
			continue
		}
		mac := strings.ToLower(fields[1])
		if !macValue.MatchString(mac) {
			continue
		}
		ip, _, _ := strings.Cut(fields[3], "/")
		addr, err := netip.ParseAddr(ip)
		if err != nil || !addr.Is4() {
			continue
		}
		for i := range c.Networks {
			if c.Networks[i].mac != "" && c.Networks[i].mac == mac {
				c.Networks[i].IPs = appendAddress(c.Networks[i].IPs, ip)
				found = true
			}
		}
	}
	return found
}

func (reader *RuntimeReader) fillBridgeAddresses(ctx context.Context, networks []Network) {
	for i := range networks {
		n := &networks[i]
		if len(n.IPs) != 0 || n.Source == "" || n.namedNetwork || !macValue.MatchString(n.mac) {
			continue
		}
		if reader.neighbors == nil {
			raw, _ := run(ctx, reader.Runner, "ip neigh", "(LC_ALL=C ip -4 neigh show 2>/dev/null || cat /proc/net/arp)")
			reader.neighbors = parseNeighbors(raw)
		}
		n.IPs = reader.neighbors[neighborKey{n.Source, n.mac}]
	}
}

func parseNeighbors(raw string) map[neighborKey][]string {
	neighbors := make(map[neighborKey][]string)
	for line := range strings.SplitSeq(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		var bridge, mac string
		switch {
		case f[1] == "dev" && f[3] == "lladdr":
			// STALE 表示近期未确认可达性，但仍有有效的 MAC 映射。
			switch f[len(f)-1] {
			case "REACHABLE", "STALE", "DELAY", "PROBE", "PERMANENT":
			default:
				continue
			}
			bridge, mac = f[2], f[4]
		case f[1] == "0x1":
			// /proc/net/arp 中只有设置了 ATF_COM 的以太网记录才已完成解析。
			flags, err := strconv.ParseUint(f[2], 0, 32)
			if err != nil || flags&0x2 == 0 {
				continue
			}
			bridge, mac = f[5], f[3]
		default:
			continue
		}
		ip, err := netip.ParseAddr(f[0])
		if err != nil || !ip.Is4() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || !macValue.MatchString(mac) {
			continue
		}
		key := neighborKey{bridge, strings.ToLower(mac)}
		neighbors[key] = appendAddress(neighbors[key], f[0])
	}
	return neighbors
}

func parseCapacity(raw string) uint64 {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Capacity:") {
			n, err := strconv.ParseUint(fields[1], 10, 64)
			if err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func runtimePVE(ctx context.Context, r Runner, c *Config) {
	if !hasNetworkMAC(c.Networks) {
		return
	}
	raw, err := run(ctx, r, "qm agent", "qm agent "+c.ID+" network-get-interfaces")
	if err != nil {
		return
	}
	applyPVEAddresses(c, raw)
}

func applyPVEAddresses(c *Config, raw string) {
	type address struct {
		Address string `json:"ip-address"`
		Type    string `json:"ip-address-type"`
	}
	type iface struct {
		HardwareAddress string    `json:"hardware-address"`
		IPs             []address `json:"ip-addresses"`
	}
	body := []byte(strings.TrimSpace(raw))
	var interfaces []iface
	if json.Unmarshal(body, &interfaces) != nil {
		var wrapped struct {
			Result json.RawMessage `json:"result"`
			Return json.RawMessage `json:"return"`
		}
		if json.Unmarshal(body, &wrapped) != nil {
			return
		}
		list := wrapped.Result
		if len(list) == 0 || string(list) == "null" {
			list = wrapped.Return
		}
		if len(list) == 0 || json.Unmarshal(list, &interfaces) != nil {
			return
		}
	}
	for _, entry := range interfaces {
		mac := strings.ToLower(strings.TrimSpace(entry.HardwareAddress))
		for _, addr := range entry.IPs {
			if !strings.EqualFold(addr.Type, "ipv4") {
				continue
			}
			if mac == "" {
				continue
			}
			ip := strings.TrimSpace(addr.Address)
			parsed, err := netip.ParseAddr(ip)
			if err != nil || !parsed.Is4() || parsed.IsLoopback() {
				continue
			}
			for i := range c.Networks {
				if c.Networks[i].mac != "" && c.Networks[i].mac == mac {
					c.Networks[i].IPs = appendAddress(c.Networks[i].IPs, ip)
				}
			}
		}
	}
}
