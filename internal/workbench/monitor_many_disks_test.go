//go:build windows || darwin || linux

package workbench

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/remotestats"
)

func dockerDiskFixture(count int) []remotestats.Disk {
	disks := make([]remotestats.Disk, count)
	for i := range disks {
		path := fmt.Sprintf("/var/lib/docker/volumes/%03d/_data", i)
		if i == count-1 {
			path = "/last"
		}
		disks[i] = remotestats.Disk{
			Path:    path,
			Used:    uint64(i+1) << 30,
			Total:   100 << 30,
			Percent: float64(i + 1),
		}
	}
	return disks
}

func paintedDockerDisks(canvas *gfx.Canvas) int {
	count := 0
	for _, text := range canvas.Texts() {
		if strings.HasPrefix(text.Value, "/var/lib") || text.Value == "/last" {
			count++
		}
	}
	return count
}

func TestMonitorManyDockerMountsPaintOnlyVisibleRows(t *testing.T) {
	state, session := monitorFixture(t)
	p := &session.stats.panel
	p.page = 0
	p.data.Disks = dockerDiskFixture(64)
	state.formatMonitor(session.stats)

	size := gfx.Size{Width: 1280, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	if monitorDiskCount(p) != 3 {
		t.Fatalf("collapsed disk rows = %d, want 3", monitorDiskCount(p))
	}

	if !state.clickMonitor(hitMonitorDisks) || !p.disksOpen {
		t.Fatal("More did not expand the disk list")
	}
	canvas.Reset()
	state.Paint(&canvas, size)
	area := state.monitorScrollArea(p).Geometry()
	// Rows are 43 high: a viewport shows at most this many whole or partial ones.
	most := int(area.Viewport.Height/43) + 2
	if got := paintedDockerDisks(&canvas); got > most {
		t.Fatalf("painted disk rows at the top = %d, want at most %d for a %v high viewport", got, most, area.Viewport.Height)
	}
	if hasPaintedText(&canvas, "/last") {
		t.Fatal("the last mount is painted while scrolled to the top")
	}
	if area.MaxOffsetX != 0 || area.HorizontalTrack != (gfx.Rect{}) || area.HorizontalThumb != (gfx.Rect{}) {
		t.Fatalf("expanded disks added horizontal scrolling: %+v", area)
	}
	viewport := area.Viewport
	diskSectionTop := float32(8 + monitorTileHeight + monitorLowerTileHeight + monitorGap*2 +
		monitorHostSummaryHeight + monitorCoresHeight(p) + monitorGap)
	// ScrollTo takes effect on the next layout, so paint once to advance the
	// scroll and then paint the settled frame the test inspects.
	settle := func() {
		state.Paint(&canvas, size)
		canvas.Reset()
		state.Paint(&canvas, size)
	}
	p.scroll = diskSectionTop
	settle()
	if got := paintedDockerDisks(&canvas); got == 0 || got > most {
		t.Fatalf("painted disk rows after scrolling = %d, want between 1 and %d", got, most)
	}

	p.scroll = max(p.contentHeight-viewport.Height, 0)
	settle()
	if got := paintedDockerDisks(&canvas); got == 0 || got > most {
		t.Fatalf("painted disk rows at the bottom = %d, want between 1 and %d", got, most)
	}
	if !hasPaintedText(&canvas, "/last") {
		t.Fatal("the final Docker mount is not reachable by scrolling")
	}
}

func hasPaintedText(canvas *gfx.Canvas, value string) bool {
	for _, text := range canvas.Texts() {
		if text.Value == value {
			return true
		}
	}
	return false
}

func BenchmarkPaintMonitorManyDisksExpanded(b *testing.B) {
	state, session := monitorFixture(b)
	p := &session.stats.panel
	p.page = 0
	p.disksOpen = true
	p.data.Disks = dockerDiskFixture(64)
	state.formatMonitor(session.stats)
	size := gfx.Size{Width: 1280, Height: 900}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		canvas.Reset()
		state.Paint(&canvas, size)
	}
}
