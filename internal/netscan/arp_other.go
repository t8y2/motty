//go:build !unix && !windows

package netscan

import (
	"context"
	"net/netip"
)

func readARPTable(context.Context) map[netip.Addr]string {
	return nil
}
