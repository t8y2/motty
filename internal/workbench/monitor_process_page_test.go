package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/remotestats"
)

func TestMonitorProcessPageStartsWithProcesses(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 1700, 950)
	v := session.stats
	v.state = remoteStatsReady
	p := &v.panel
	p.count, p.procsOpen = 1, true
	p.data.Processes = []remotestats.Process{{PID: 2345, Name: "postgres: checkpointer"}}
	state.formatMonitor(v)
	state.clickMonitor(hitMonitorProcessPage)
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	for _, id := range []gfx.ID{hitMonitorProcesses, hitMonitorProcSearch, hitMonitorProcRows.At(0)} {
		if _, ok := hitByID(&canvas, id); !ok {
			t.Errorf("process control %v missing from first screen", id)
		}
	}
	for _, id := range []gfx.ID{hitMonitorCores, hitMonitorMemory} {
		if _, ok := hitByID(&canvas, id); ok {
			t.Errorf("resource section %v still on process page", id)
		}
	}
	if want := 8 + monitorProcessHeight(p) + monitorProcessHintHeight(); p.contentHeight != want {
		t.Errorf("process page height = %v, want %v", p.contentHeight, want)
	}
	state.clickMonitor(hitMonitorOverview)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if _, ok := hitByID(&canvas, hitMonitorMemory); !ok {
		t.Fatal("memory breakdown missing from overview")
	}
	before := p.contentHeight
	state.clickMonitor(hitMonitorMemory)
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	if p.contentHeight <= before {
		t.Fatal("expanding memory did not grow the overview")
	}
}
