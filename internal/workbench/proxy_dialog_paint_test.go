//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// openRouteDialogOverHosts is the route dialog open on a catalog of hosts, the
// way the page opens it.
func openRouteDialogOverHosts(t testing.TB, hosts int) *State {
	t.Helper()
	state := hostsState(t, hosts)
	state.Click(hitProxies)
	state.Click(hitProxyAdd)
	if state.modal != modalNewProxy {
		t.Fatalf("route dialog = %v", state.modal)
	}
	return state
}

// TestJumpRouteDialogPaintsQuicklyOverThousandsOfHosts guards the dialog's two
// host pickers: they name every host in every paint, and looking up each name
// down the catalog made one repaint take hundreds of milliseconds over a few
// thousand saved hosts, so the dialog could not be used.
func TestJumpRouteDialogPaintsQuicklyOverThousandsOfHosts(t *testing.T) {
	state := openRouteDialogOverHosts(t, 8000)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas
	// The first paint falls outside the measurement: it fills the pickers and
	// measures their labels, which the repaints then reuse.
	state.Paint(&canvas, size)
	started := time.Now()
	canvas.Reset()
	state.Paint(&canvas, size)
	elapsed := time.Since(started)
	t.Logf("a route dialog repaint over %d hosts took %v", len(state.hosts), elapsed)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("a route dialog repaint over %d hosts took %v", len(state.hosts), elapsed)
	}
}

// BenchmarkJumpRouteDialogPaint is what a repaint of the open route dialog costs
// over catalogs of different sizes.
func BenchmarkJumpRouteDialogPaint(b *testing.B) {
	size := gfx.Size{Width: 1400, Height: 900}
	for _, hosts := range []int{100, 1000, 8000} {
		b.Run(fmt.Sprintf("hosts-%d", hosts), func(b *testing.B) {
			state := openRouteDialogOverHosts(b, hosts)
			var canvas gfx.Canvas
			state.Paint(&canvas, size)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				canvas.Reset()
				state.Paint(&canvas, size)
			}
		})
	}
}
