package sftpsync

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

// AgentHostCandidate describes one saved host record for MCP agent-host
// eligibility and internal SFTP sync target exclusion.
type AgentHostCandidate struct {
	ID       string
	Protocol string // "" or "ssh" is eligible; other protocols are skipped
	// Terminal distinguishes SSH terminal kinds (e.g. default SSH vs mosh/ET),
	// matching workbench mergeKeyOf so distinct terminal modes are not folded.
	Terminal string
	Address  string
	Port     uint16
	// User is the effective SSH login username (after credential/system user
	// resolution), used to match the local embedded SFTP server's user.
	User string
	// RawUser is the raw stored host.User field (before credential/system user
	// fallback), matching workbench mergeKeyOf for duplicate-host folding.
	RawUser string
	Label   string
	Group   string
	ViaSSH  bool
}

// AgentHostExclusionPolicy captures this installation's SFTP sync endpoints
// (both outbound SFTP sync target and local embedded SFTP sync server) so
// workbench (desktop & browser WASM) and motty-relay / standalone MCP always
// derive the exact same authorized host set.
type AgentHostExclusionPolicy struct {
	// OutboundHostID is sync.sftp.host_id when sync.kind == "sftp".
	OutboundHostID string
	// OutboundPort is the optional sync.sftp.port override (0 = host's own port).
	// The outbound target host is excluded by resolved CatalogID even when Port
	// overrides the host record's SSH port.
	OutboundPort uint16
	// MergedIDs maps dropped duplicate host catalog IDs to their surviving IDs.
	MergedIDs map[string]string

	// LocalServerEnabled reports whether this installation's embedded SFTP
	// sync server is enabled.
	LocalServerEnabled bool
	// LocalServerAddr is the active or configured listen address (host:port).
	LocalServerAddr string
	// LocalServerAliasHosts lists additional host/IP aliases for the machine
	// running the embedded server (such as the relay's LAN copy address in
	// Web/WASM builds where net.InterfaceAddrs() cannot inspect host NICs).
	LocalServerAliasHosts []string
	// LocalServerUser is the effective login username of the embedded server.
	LocalServerUser string
}

// IsSSHProtocol reports whether proto names an SSH host (empty defaults to SSH).
func IsSSHProtocol(proto string) bool {
	p := strings.ToLower(strings.TrimSpace(proto))
	return p == "" || p == "ssh"
}

// EffectivePort normalizes port 0 to SSH's default port 22.
func EffectivePort(port uint16) int {
	if port == 0 {
		return 22
	}
	return int(port)
}

func normalizeAgentHostGroup(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parts := strings.Split(raw, "/")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	return strings.Join(cleaned, "/")
}

type sshMergeKey struct {
	terminal string
	address  string
	user     string
	port     uint16
	viaSSH   bool
	label    string
	group    string
}

// DerivedMergedSSHHostIDs computes the same deterministic duplicate-host
// folding map as workbench's mergeSameHosts for SSH hosts: when two records
// describe the same destination/name/group/terminal with different IDs, the
// lexicographically smallest ID survives and the other maps to it.
func DerivedMergedSSHHostIDs(hosts []AgentHostCandidate) map[string]string {
	first := make(map[sshMergeKey]string, len(hosts))
	var aliases map[string]string
	for _, h := range hosts {
		if h.ID == "" || !IsSSHProtocol(h.Protocol) {
			continue
		}
		key := sshMergeKey{
			terminal: strings.ToLower(strings.TrimSpace(h.Terminal)),
			address:  h.Address,
			user:     h.RawUser,
			port:     h.Port,
			viaSSH:   h.ViaSSH,
			label:    strings.ToLower(strings.TrimSpace(h.Label)),
			group:    normalizeAgentHostGroup(h.Group),
		}
		kept, seen := first[key]
		if !seen {
			first[key] = h.ID
			continue
		}
		if kept == h.ID {
			continue
		}
		if aliases == nil {
			aliases = make(map[string]string)
		}
		if h.ID < kept {
			aliases[kept] = h.ID
			first[key] = h.ID
		} else {
			aliases[h.ID] = kept
		}
	}
	return flattenMergeAliases(aliases)
}

func flattenMergeAliases(aliases map[string]string) map[string]string {
	if len(aliases) == 0 {
		return nil
	}
	out := make(map[string]string, len(aliases))
	for dropped, kept := range aliases {
		for range len(aliases) {
			next, ok := aliases[kept]
			if !ok || next == "" || next == kept {
				break
			}
			kept = next
		}
		out[dropped] = kept
	}
	return out
}

func combinedMergeAliases(explicit map[string]string, hosts []AgentHostCandidate) map[string]string {
	derived := DerivedMergedSSHHostIDs(hosts)
	if len(explicit) == 0 {
		return derived
	}
	merged := make(map[string]string, len(explicit)+len(derived))
	for k, v := range derived {
		if k != "" && v != "" && k != v {
			merged[k] = v
		}
	}
	for k, v := range explicit {
		if k != "" && v != "" && k != v {
			merged[k] = v
		}
	}
	return flattenMergeAliases(merged)
}

// ResolveAgentHostID follows explicit and derived duplicate-host merge aliases
// to return the surviving catalog ID for id.
func ResolveAgentHostID(id string, explicit map[string]string, hosts []AgentHostCandidate) string {
	if id == "" {
		return ""
	}
	aliases := combinedMergeAliases(explicit, hosts)
	if kept, ok := aliases[id]; ok && kept != "" {
		return kept
	}
	return id
}

// IsLocalMachineAddress reports whether rawAddr points at this machine
// (loopback, localhost, explicit listenHost, extraLocalHosts, or any local
// network interface IP).
func IsLocalMachineAddress(rawAddr, listenHost string, extraLocalHosts []string) bool {
	addr := strings.Trim(strings.TrimSpace(rawAddr), "[]")
	if addr == "" {
		return false
	}
	if strings.EqualFold(addr, "localhost") {
		return true
	}
	matchHost := func(candidate string) bool {
		c := strings.Trim(strings.TrimSpace(candidate), "[]")
		if c == "" || c == "0.0.0.0" || c == "::" {
			return false
		}
		if strings.EqualFold(addr, c) {
			return true
		}
		ip := net.ParseIP(addr)
		cip := net.ParseIP(c)
		return ip != nil && cip != nil && !cip.IsUnspecified() && cip.Equal(ip)
	}
	if matchHost(listenHost) {
		return true
	}
	for _, extra := range extraLocalHosts {
		if matchHost(extra) {
			return true
		}
	}
	ip := net.ParseIP(addr)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		var lip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			lip = v.IP
		case *net.IPAddr:
			lip = v.IP
		}
		if lip != nil && lip.Equal(ip) {
			return true
		}
	}
	return false
}

// IsSyncInternalAgentHost reports whether host is an internal SFTP sync
// endpoint (either this installation's outbound SFTP sync target — including
// with a port override or through a merged host ID — or its own embedded SFTP
// sync server).
func IsSyncInternalAgentHost(host AgentHostCandidate, allHosts []AgentHostCandidate, policy AgentHostExclusionPolicy) bool {
	if !IsSSHProtocol(host.Protocol) {
		return false
	}
	if host.ID != "" && policy.OutboundHostID != "" {
		aliases := combinedMergeAliases(policy.MergedIDs, allHosts)
		targetID := policy.OutboundHostID
		if kept, ok := aliases[targetID]; ok && kept != "" {
			targetID = kept
		}
		hostID := host.ID
		if kept, ok := aliases[hostID]; ok && kept != "" {
			hostID = kept
		}
		if host.ID == policy.OutboundHostID || host.ID == targetID || hostID == targetID {
			return true
		}
	}
	if !policy.LocalServerEnabled || policy.LocalServerAddr == "" {
		return false
	}
	listenHost, portStr, err := net.SplitHostPort(policy.LocalServerAddr)
	if err != nil {
		return false
	}
	serverPort, err := strconv.Atoi(portStr)
	if err != nil || serverPort <= 0 {
		return false
	}
	serverUser := strings.TrimSpace(policy.LocalServerUser)
	if serverUser == "" {
		serverUser = DefaultUser
	}
	return EffectivePort(host.Port) == serverPort &&
		host.User == serverUser &&
		IsLocalMachineAddress(host.Address, listenHost, policy.LocalServerAliasHosts)
}

// EligibleAgentHostIDs returns the sorted catalog IDs of all SSH hosts in
// hosts that are eligible for MCP "all hosts" auto-authorization under policy.
func EligibleAgentHostIDs(hosts []AgentHostCandidate, policy AgentHostExclusionPolicy) []string {
	seen := make(map[string]bool, len(hosts))
	var ids []string
	for _, h := range hosts {
		if h.ID == "" || !IsSSHProtocol(h.Protocol) || seen[h.ID] {
			continue
		}
		if IsSyncInternalAgentHost(h, hosts, policy) {
			continue
		}
		seen[h.ID] = true
		ids = append(ids, h.ID)
	}
	sort.Strings(ids)
	return ids
}

// NormalizeAgentHosts computes the persisted MCP agent_hosts list for mode
// ("none", "follow", "all", or "") using the shared exclusion policy so the
// browser UI and standalone `motty mcp-serve` always share the same result.
func NormalizeAgentHosts(mode string, requested []string, hosts []AgentHostCandidate, policy AgentHostExclusionPolicy) []string {
	switch mode {
	case "none":
		return nil
	case "all":
		return EligibleAgentHostIDs(hosts, policy)
	default:
		aliases := combinedMergeAliases(policy.MergedIDs, hosts)
		validSSH := make(map[string]bool, len(hosts))
		for _, h := range hosts {
			if h.ID != "" && IsSSHProtocol(h.Protocol) {
				validSSH[h.ID] = true
			}
		}
		seen := make(map[string]bool, len(requested))
		var out []string
		for _, id := range requested {
			if id == "" {
				continue
			}
			if kept, ok := aliases[id]; ok && kept != "" {
				id = kept
			}
			if validSSH[id] && !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
		sort.Strings(out)
		return out
	}
}
