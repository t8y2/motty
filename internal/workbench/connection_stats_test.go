package workbench

import (
	"strings"
	"testing"

	"motty/internal/i18n"
	"motty/internal/remotestats"
)

func TestConnectionCopyTextUsesTheReachableEndpoint(t *testing.T) {
	cases := []struct {
		name      string
		host      Host
		localUser string
		want      string
	}{
		{name: "ssh default port", host: Host{Address: "example.com", User: "deploy", Port: 22}, want: "deploy@example.com"},
		{name: "ssh custom port", host: Host{Address: "example.com", User: "deploy", Port: 2222}, want: "deploy@example.com:2222"},
		{name: "ssh no user", host: Host{Address: "example.com", Port: 2222}, want: "example.com:2222"},
		{name: "ipv6 default port", host: Host{Address: "2001:db8::1", User: "deploy", Port: 22}, want: "deploy@[2001:db8::1]"},
		{name: "ipv6 custom port", host: Host{Address: "2001:db8::1", User: "deploy", Port: 2222}, want: "deploy@[2001:db8::1]:2222"},
		{name: "local account", host: Host{ID: localHostID}, localUser: "Administrator", want: "Administrator@localhost"},
		{name: "local domain account", host: Host{Protocol: protocolLocal}, localUser: `DOMAIN\Administrator`, want: "Administrator@localhost"},
		{name: "local unnamed account", host: Host{ID: localHostID}, want: "localhost"},
		{name: "wsl endpoint", host: Host{ID: 42, Protocol: protocolWSL, Address: "Ubuntu-22.04", User: "alice"}, want: "alice@Ubuntu-22.04"},
		{name: "serial endpoint", host: Host{ID: 42, Protocol: protocolSerial, Address: "COM3"}, want: "COM3"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := connectionCopyText(test.host, test.localUser); got != test.want {
				t.Fatalf("copy text = %q, want %q", got, test.want)
			}
		})
	}
}

func TestConnectionStatsLineFollowsTheMonitor(t *testing.T) {
	sample := remotestats.Sample{
		CPUPercent:            1,
		MemoryUsedBytes:       1932735283,
		MemoryTotalBytes:      25125558681,
		ReceiveBytesPerSecond: 7066,
		SendBytesPerSecond:    4506,
	}
	details := remotestats.Details{
		CPUCount:    4,
		PrimaryDisk: "/",
		Disks:       []remotestats.Disk{{Path: "/", Used: 38556742410, Total: 207939940352, Percent: 19}},
	}
	got := connectionStatsLine(connectionStatsLabels{cpu: "CPU", ram: "RAM", disk: "Disk"}, sample, details, true, "223ms")
	for _, want := range []string{"CPU 1% (4C)", "RAM 1.8/23.4G", "Disk 35.9/193.7G (19%)", "↓6.9K/s", "↑4.4K/s", "223ms"} {
		if !strings.Contains(got, want) {
			t.Fatalf("stats line = %q, missing %q", got, want)
		}
	}
}

func TestConnectionStatsLineUsesTheActiveLanguage(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Russian)
	sample := remotestats.Sample{CPUPercent: 1, MemoryUsedBytes: 1, MemoryTotalBytes: 2}
	got := connectionStatsLine(state.connectionStatsLabels(), sample, remotestats.Details{}, false, "")
	if !strings.Contains(got, "ОЗУ") || !strings.Contains(got, "Диск") {
		t.Fatalf("stats line = %q, want Russian labels", got)
	}
}

// The narrow-bar budget keeps the action group whole and gives the address its
// minimum before metric icons compete for the remaining pixels.
func TestConnectionBarAddressBudgetKeepsAddressAtNarrowWidths(t *testing.T) {
	if got := connectionBarAddressBudget(180, 160); got != 24 {
		t.Fatalf("address budget at 180px = %.0f, want 24", got)
	}
	if got := connectionBarAddressBudget(300, 160); got != 108 {
		t.Fatalf("address budget at 300px = %.0f, want a useful elided address", got)
	}
	if got := connectionBarAddressBudget(240, 160); got != 48 {
		t.Fatalf("address budget at 240px = %.0f, want 48", got)
	}
}
