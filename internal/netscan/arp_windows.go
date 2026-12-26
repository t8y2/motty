//go:build windows

package netscan

import (
	"context"
	"net/netip"
	"os/exec"
	"syscall"
	"time"
)

func readARPTable(ctx context.Context) map[netip.Addr]string {
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "arp", "-a")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseARPOutput(string(out))
}
