package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/monitoring"
	"motty/internal/remotestats"
)

func TestDashboardSimpleOverviewMountSummaryOpensDiskView(t *testing.T) {
	state := newTestState(t, testOptions(t))
	first := addStreamHost(state, Host{Label: "First host", Address: "server-one.example", Port: 22, Protocol: protocolSSH})
	host := addStreamHost(state, Host{Label: "Second host", Address: "server-two.example", Port: 22, Protocol: protocolSSH})
	panel := monitoring.Panel{ID: "panel-mounts", Name: "Mounts", Hosts: []string{first.CatalogID, host.CatalogID}, Simple: true, Interval: 5, Retention: 60}
	state.dashboard.panels = append(state.dashboard.panels, panel)
	state.dashboard.active = panel.ID
	state.dashboard.engine.Set(panel, true)
	disks := []remotestats.Disk{
		{Path: "/", Used: 6_389_400 * 1024, Total: 209_608_704 * 1024, Available: 203_219_304 * 1024, Percent: 4},
		{Path: "/boot", Used: 153_912 * 1024, Total: 1_039_616 * 1024, Available: 885_704 * 1024, Percent: 15},
		{Path: "/home", Used: 5_725_271_912 * 1024, Total: 16_187_918_336 * 1024, Available: 10_462_646_424 * 1024, Percent: 36},
		{Path: "/mnt/mfs", Used: 31_347_642_048 * 1024, Total: 48_563_755_008 * 1024, Available: 17_216_112_960 * 1024, Percent: 65},
	}
	for _, id := range panel.Hosts {
		state.dashboard.engine.Details(id, remotestats.Details{CPUCount: 4, Disks: disks}, false)
		state.dashboard.engine.Publish(id, time.Now(), remotestats.Sample{
			CPUPercent: 12, MemoryTotalBytes: 8 << 30, MemoryUsedBytes: 2 << 30,
		})
	}
	state.activeSection = sectionDashboard

	view := openWorkbenchHeadless(t, state)
	row := state.dashboard.rows[panel.ID+"/"+host.CatalogID]
	if row == nil {
		t.Fatal("simple overview did not create the host row")
	}
	if got := dashboardSimpleHeight(row); got != dashboardSimpleRowLeast {
		t.Fatalf("simple overview row height = %v, want compact %v", got, dashboardSimpleRowLeast)
	}
	if contains(view.Texts(), "/home") {
		t.Fatal("the compact overview should not list secondary mounts before opening the disk view")
	}
	if !contains(view.Texts(), "/ · 4 mounts") {
		t.Fatalf("the compact overview does not show its mount summary: %v", view.Texts())
	}

	summaryID := hitDashboardSimpleMounts.At(int(host.ID))
	summary, ok := hitByIDSnapshot(view.Snapshot().Hits, summaryID)
	if !ok {
		t.Fatal("the disk mount summary is not a hit")
	}
	if summary.Role != gfx.RoleButton || !summary.Focusable {
		t.Fatalf("the disk mount summary is not a focusable button: %+v", summary)
	}

	reached := false
	for range 80 {
		if view.Snapshot().Focused == summaryID {
			reached = true
			break
		}
		if err := view.Driver().Key(gfx.KeyTab, 0); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	if !reached {
		t.Fatal("keyboard focus never reached the disk mount summary")
	}
	if err := view.Driver().Key(gfx.KeyEnter, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if row.simplePage != 1 {
		t.Fatalf("activating the mount summary left simplePage = %d, want the disk view", row.simplePage)
	}
	firstRow := state.dashboard.rows[panel.ID+"/"+first.CatalogID]
	if firstRow == nil || firstRow.simplePage != 0 {
		t.Fatal("opening Disks on the second row changed the first row")
	}
	snapshot := view.Snapshot()
	diskTab, ok := hitByIDSnapshot(snapshot.Hits, snapshot.Focused)
	if !ok || diskTab.Role != gfx.RoleTab || diskTab.Label != state.messages.Monitor.Disks || !diskTab.Selected {
		t.Fatalf("opening Disks did not focus the second row's selected tab: %+v", diskTab)
	}
	for _, disk := range disks {
		if !contains(view.Texts(), disk.Path) {
			t.Fatalf("the in-place disk view does not show mount %q: %v", disk.Path, view.Texts())
		}
	}
	if err := view.Driver().Key(gfx.KeyUp, 0); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if row.simplePage != 0 || firstRow.simplePage != 0 {
		t.Fatalf("Up did not return to Overview in the second row: tabs %d and %d", firstRow.simplePage, row.simplePage)
	}
}
