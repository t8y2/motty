//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
)

// TestMonitorProcessRowsFillTheScrolledViewport guards issue 2686: the process
// tab drew a blank band while scrolling because the cull viewport was taken from
// the top slot's paint, which Viva skips once it scrolls out of view, so the
// band slid down by the scrolled distance and the top rows were culled. Every
// offset from the one that lifts the rows to the top to the end must show rows
// across the whole visible band, with only culling still keeping the count to
// what fits.
func TestMonitorProcessRowsFillTheScrolledViewport(t *testing.T) {
	state, session := monitorFixture(t)
	p := &session.stats.panel
	p.page = 1
	p.procsOpen = true
	p.procs = p.procs[:0]
	for i := 0; i < 40; i++ {
		p.procs = append(p.procs, monitorProcessText{
			name: fmt.Sprintf("proc-%02d", i), pid: 2000 + i,
			cpu: "1.0%", memory: "2.0%", rss: "12.0 MB", cpuValue: 1, memoryValue: 2,
		})
	}
	view, err := headless.Open(state.WindowConfig(app.Config{
		Title: "Monitor", Width: 1280, Height: 900, Tree: Tree(), Paint: state.Paint,
		OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll, OnResize: state.Resize,
	}), nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	geometry := state.monitorScrollArea(p).Geometry()
	viewport, maxOffset := geometry.Viewport, geometry.MaxOffsetY

	// rowsAt frames twice at off: the scroll position is applied by ScrollTo,
	// which the layout honors on the next frame, so the second frame settles it.
	rowsAt := func(off float32) []float32 {
		p.scroll = off
		for range 2 {
			if err := view.Frame(); err != nil {
				t.Fatal(err)
			}
		}
		var ys []float32
		for _, hit := range view.Snapshot().Hits {
			if strings.HasPrefix(hit.Label, "proc-") {
				ys = append(ys, hit.Bounds.Y)
			}
		}
		sort.Slice(ys, func(i, j int) bool { return ys[i] < ys[j] })
		return ys
	}

	// With no scroll the rows begin below the viewport top; that y is the
	// content offset of the first row, and scrolling it brings the rows to the
	// top of the visible band.
	atRest := rowsAt(0)
	if len(atRest) == 0 {
		t.Fatal("the process rows are not painted even at the top of the page")
	}
	firstRowOffset := atRest[0] - viewport.Y
	if firstRowOffset <= 0 || firstRowOffset >= maxOffset {
		t.Fatalf("the fixture does not scroll the card: first row at %v, viewport top %v, max offset %v", atRest[0], viewport.Y, maxOffset)
	}

	offsets := []float32{firstRowOffset}
	for _, fraction := range []float32{.25, .5, .75, 1} {
		offsets = append(offsets, firstRowOffset+(maxOffset-firstRowOffset)*fraction)
	}
	for _, off := range offsets {
		ys := rowsAt(off)
		if len(ys) == 0 {
			t.Fatalf("offset %.0f: no process row is painted, the list went blank", off)
		}
		if gap := ys[0] - viewport.Y; gap > monitorProcessRowHeight {
			t.Fatalf("offset %.0f: %.0fpx blank band above the first row, want at most one row (%.0f)", off, gap, monitorProcessRowHeight)
		}
		for i := 1; i < len(ys); i++ {
			if gap := ys[i] - ys[i-1]; gap > monitorProcessRowHeight+1 {
				t.Fatalf("offset %.0f: %.0fpx gap between rows %d and %d, the list shows a blank band", off, gap, i-1, i)
			}
		}
		if len(ys) > int(viewport.Height/monitorProcessRowHeight)+2 {
			t.Fatalf("offset %.0f: %d rows painted, more than the %v that fit; culling stopped", off, len(ys), viewport.Height/monitorProcessRowHeight)
		}
	}

	if dir := os.Getenv("MOTTY_MONITOR_SCREENSHOTS"); dir != "" {
		rowsAt(firstRowOffset + (maxOffset-firstRowOffset)*0.1)
		if err = view.Screenshot(filepath.Join(dir, "monitor-process-scroll.png")); err != nil {
			t.Fatal(err)
		}
	}
}
