package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/remotestats"
)

func TestMonitorDiskPageListsAllMounts(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 1700, 950)
	v := session.stats
	v.state = remoteStatsReady
	p := &v.panel
	p.count = 2
	p.data.Disks = []remotestats.Disk{
		{Path: "/"}, {Path: "/srv"}, {Path: "/run", Virtual: true},
		{Path: "/mnt/archive"}, {Path: "/var/lib/postgresql"},
	}
	state.formatMonitor(v)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if got := monitorDiskCount(p); got != 3 {
		t.Fatalf("overview rows = %d, want 3", got)
	}
	label := fmt.Sprintf(state.messages.Dashboard.MountCount, len(p.disks))
	hit, ok := hitByLabel(&canvas, label)
	if !ok {
		t.Errorf("primary disk tile missing %q", label)
	} else {
		if plot, ok := hitByID(&canvas, monitorChartHits[monitorDisk]); !ok || plot.Bounds.Y < hit.Bounds.Y+hit.Bounds.Height {
			t.Error("mount action hides the disk trend")
		}
		p.disksCollapsed = true
		if !state.clickMonitor(hit.ID) || p.page != 2 || p.disksCollapsed {
			t.Fatal("mount count did not open the full list")
		}
	}
	state.clickMonitor(hitMonitorDiskPage)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if got := monitorDiskCount(p); got != len(p.disks) {
		t.Errorf("disk page rows = %d, want %d", got, len(p.disks))
	}
	if _, ok := hitByID(&canvas, hitMonitorDisks); ok {
		t.Error("disk page still offers the overview expander")
	}
	state.clickMonitor(hitMonitorOverview)
	if got := monitorDiskCount(p); got != 3 {
		t.Errorf("returning to overview showed %d rows", got)
	}
}

func TestMonitorOverviewCanExpandOnlyVirtualMounts(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 1700, 950)
	v := session.stats
	v.state = remoteStatsReady
	p := &v.panel
	p.count = 1
	p.data.Disks = []remotestats.Disk{{Path: "/run", Virtual: true}}
	state.formatMonitor(v)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitMonitorDisks); !ok {
		t.Fatal("no way to expand an overview with only virtual mounts")
	}
	state.clickMonitor(hitMonitorDisks)
	if monitorDiskCount(p) != 1 {
		t.Fatal("expanded list did not include the virtual mount")
	}
}
