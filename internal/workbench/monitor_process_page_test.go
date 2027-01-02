package workbench

import (
	"strconv"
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
	if !canvasTextContains(&canvas, state.messages.Monitor.ProcessFullListHint) {
		t.Error("SSH process panel did not paint the full-list hint")
	}
	if want := 8 + monitorProcessHeight(p) + monitorProcessHintHeight(true); p.contentHeight != want {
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

func TestMonitorProcessTabStartsAtTopAfterScrollingOverview(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 1700, 950)
	state.setAIPanelOpen(false)
	v := session.stats
	v.state = remoteStatsReady
	p := &v.panel
	p.count, p.coresMore, p.procsOpen = 1, true, true
	for i := range 64 {
		p.sample.Cores = append(p.sample.Cores, remotestats.Core{ID: strconv.Itoa(i)})
		p.data.Processes = append(p.data.Processes, remotestats.Process{PID: i + 1, Name: "worker-" + strconv.Itoa(i)})
	}
	state.formatMonitor(v)

	driver := modalEventDriverSize(t, state, int(size.Width), int(size.Height))
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	view := state.monitorUI.scroll.Rect()
	if err := driver.Scroll(gfx.ScrollEvent{
		X: view.X + view.Width/2, Y: view.Y + view.Height/2, DeltaY: 400, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if p.scroll <= 0 {
		t.Fatal("overview did not scroll")
	}

	tabID := gfx.ID{}
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role == gfx.RoleTab && hit.Label == state.messages.Monitor.ProcessSection {
			tabID = hit.ID
			break
		}
	}
	if tabID.IsZero() {
		t.Fatal("Processes tab was not painted")
	}
	clickPaintedHit(t, driver, tabID)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if p.page != 1 || p.scroll != 0 {
		t.Fatalf("Processes tab opened at page=%d, offset=%v, want page 1 at the top", p.page, p.scroll)
	}
	for _, id := range []gfx.ID{hitMonitorProcesses, hitMonitorProcSearch, hitMonitorProcRows.At(0)} {
		if _, ok := hitByIDSnapshot(driver.Snapshot().Hits, id); !ok {
			t.Errorf("process control %v missing from first screen after switching tabs", id)
		}
	}
}

func TestMonitorAndroidProcessSearchWithoutFullListHint(t *testing.T) {
	state, session, size := dockPanelsFixture(t, 1700, 950)
	session.host.Protocol = protocolADB
	v := session.stats
	v.state = remoteStatsReady
	p := &v.panel
	p.count, p.procsOpen = 1, true
	for i := range 30 {
		p.data.Processes = append(p.data.Processes, remotestats.Process{PID: 1000 + i, Name: "worker-" + strconv.Itoa(i), CPUPercent: 10})
	}
	p.data.Processes = append(p.data.Processes, remotestats.Process{PID: 1030, Name: "com.example.background"})
	state.formatMonitor(v)
	state.clickMonitor(hitMonitorProcessPage)

	for _, query := range []string{"example.background", "1030"} {
		t.Run(query, func(t *testing.T) {
			p.procSearch.SetText(query)
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			if len(p.procShown) != 1 || p.procShown[0].pid != 1030 {
				t.Fatalf("query %q matched %+v, want PID 1030", query, p.procShown)
			}
			if !canvasTextContains(&canvas, "com.example.background") {
				t.Error("matching Android process missing from the panel")
			}
			if canvasTextContains(&canvas, state.messages.Monitor.ProcessFullListHint) {
				t.Error("Android process panel painted a hint to an unavailable full list")
			}
			if want := 8 + monitorProcessHeight(p) + monitorBottomPadding; p.contentHeight != want {
				t.Errorf("Android process page height = %v, want %v", p.contentHeight, want)
			}
		})
	}
}
