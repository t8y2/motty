//go:build unix

package netscan

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"time"
)

func readARPTable(ctx context.Context) map[netip.Addr]string {
	// Linux exposes the neighbor cache directly in /proc/net/arp without
	// spawning a child process.
	if data, err := os.ReadFile("/proc/net/arp"); err == nil {
		if table := parseProcNetARP(string(data)); len(table) > 0 {
			return table
		}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "arp", "-an").Output()
	if err != nil {
		return nil
	}
	return parseARPOutput(string(out))
}
