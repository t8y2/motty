package slurm

import (
	"context"
	"net/netip"
	"slices"
	"strings"
)

func sameNode(host, actual string) bool {
	short, _, _ := strings.Cut(actual, ".")
	return strings.EqualFold(host, actual) || strings.EqualFold(host, short)
}

type nodeAddress struct {
	hostname string
	address  string
}

// The input names have already passed slurmHost validation. Some clusters
// restrict scontrol, so retain NodeName as the default for missing records.
func nodeAddresses(ctx context.Context, r Runner, names []string) map[string]nodeAddress {
	if len(names) == 0 {
		return nil
	}
	nodes := make(map[string]nodeAddress, len(names))
	for _, name := range names {
		nodes[name] = nodeAddress{hostname: name}
	}
	slices.Sort(names)
	out, err := run(ctx, r, "scontrol -o show node "+strings.Join(names, ","))
	if err != nil {
		return nodes
	}
	for line := range strings.SplitSeq(out, "\n") {
		fields, _ := nodeFields(line)
		name := fields["NodeName"]
		node, ok := nodes[name]
		if !ok {
			continue
		}
		if host := fields["NodeHostName"]; slurmHost.MatchString(host) {
			node.hostname = host
		}
		addr := fields["NodeAddr"]
		ip, err := netip.ParseAddr(addr)
		if slurmHost.MatchString(addr) || err == nil && ip.Zone() == "" {
			node.address = addr
		}
		nodes[name] = node
	}
	return nodes
}

// Accept a short hostname for a configured FQDN (and vice versa), but
// never match two different domains or treat an IP prefix as a hostname.
func matchesHost(expected, actual string) bool {
	if strings.EqualFold(expected, actual) {
		return true
	}
	if _, err := netip.ParseAddr(expected); err == nil {
		return false
	}
	if _, err := netip.ParseAddr(actual); err == nil {
		return false
	}
	return sameNode(expected, actual) || sameNode(actual, expected)
}
