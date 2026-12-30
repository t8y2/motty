package workbench

import (
	"testing"
	"time"

	"motty/internal/monitoring"
	"motty/internal/remotestats"
)

func TestDashboardSimpleOverviewShowsEveryMount(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := addStreamHost(state, Host{Label: "CentOS", Address: "10.30.1.10", Port: 22, Protocol: protocolSSH})
	panel := monitoring.Panel{ID: "panel-mounts", Name: "Mounts", Hosts: []string{host.CatalogID}, Simple: true, Interval: 5, Retention: 60}
	state.dashboard.panels = append(state.dashboard.panels, panel)
	state.dashboard.active = panel.ID
	state.dashboard.engine.Set(panel, true)
	disks := []remotestats.Disk{
		{Path: "/", Used: 6_389_400 * 1024, Total: 209_608_704 * 1024, Available: 203_219_304 * 1024, Percent: 4},
		{Path: "/boot", Used: 153_912 * 1024, Total: 1_039_616 * 1024, Available: 885_704 * 1024, Percent: 15},
		{Path: "/home", Used: 5_725_271_912 * 1024, Total: 16_187_918_336 * 1024, Available: 10_462_646_424 * 1024, Percent: 36},
		{Path: "/mnt/mfs", Used: 31_347_642_048 * 1024, Total: 48_563_755_008 * 1024, Available: 17_216_112_960 * 1024, Percent: 65},
	}
	state.dashboard.engine.Details(host.CatalogID, remotestats.Details{CPUCount: 4, Disks: disks}, false)
	state.dashboard.engine.Publish(host.CatalogID, time.Now(), remotestats.Sample{
		CPUPercent: 12, MemoryTotalBytes: 8 << 30, MemoryUsedBytes: 2 << 30,
	})
	state.activeSection = sectionDashboard

	_, texts := paintedTexts(state)
	for _, disk := range disks[1:] {
		if !contains(texts, disk.Path) {
			t.Fatalf("simple overview disk card does not show mount %q: %v", disk.Path, texts)
		}
	}
	for _, percent := range []string{"15%", "36%", "65%"} {
		if !contains(texts, percent) {
			t.Fatalf("simple overview disk card does not show mount usage %q: %v", percent, texts)
		}
	}

	row := state.dashboard.rows[panel.ID+"/"+host.CatalogID]
	if row == nil {
		t.Fatal("simple overview did not create the host row")
	}
	want := dashboardSimpleMountTop + dashboardSimpleMountLine + 3*dashboardSimpleMountRow + dashboardSimpleMountPad
	if got := dashboardSimpleHeight(row); got < want {
		t.Fatalf("simple overview row height = %v, want at least %v for every mount", got, want)
	}

	state.Click(hitDashboardSimpleMounts.At(int(host.ID)))
	if row.simplePage != 1 {
		t.Fatalf("clicking the mount summary left simplePage = %d, want the disk view", row.simplePage)
	}
}
