//go:build darwin || windows || linux

package workbench

import (
	"fmt"
	"slices"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func openDashboardDialogOverHosts(t testing.TB, hosts int) *State {
	t.Helper()
	state := hostsState(t, hosts)
	state.Click(hitDashboard)
	state.Click(hitDashboardNew)
	if state.modal != modalDashboard {
		t.Fatalf("dashboard dialog = %v", state.modal)
	}
	return state
}

// TestDashboardDialogPaintsQuicklyOverThousandsOfHosts guards the monitor panel
// creation dialog's host picker, select-all toggle, and order tab against
// unvirtualized layout and quadratic selection/catalog lookups.
func TestDashboardDialogPaintsQuicklyOverThousandsOfHosts(t *testing.T) {
	state := openDashboardDialogOverHosts(t, 8000)
	size := gfx.Size{Width: 1400, Height: 900}
	var canvas gfx.Canvas

	state.Paint(&canvas, size)
	if !hasPaintedText(&canvas, "Host 0000") {
		t.Fatal("first host is not painted in the dashboard picker")
	}
	if hasPaintedText(&canvas, "Host 0200") || hasPaintedText(&canvas, "Host 7999") {
		t.Fatal("dashboard picker painted hosts far beyond its visible rows")
	}

	canvas.Reset()
	state.Paint(&canvas, size)
	t.Logf("dashboard dialog paint over %d hosts used rects=%d, texts=%d", len(state.hosts), len(canvas.Rectangles()), len(canvas.Texts()))

	// Selecting every matching host and repainting both the picker and order
	// tabs must stay linear/virtualized rather than scanning selected or hosts
	// quadratically.
	state.Click(hitDashboardSelectMatches)
	if len(state.dashboard.editor.selected) != 8000 {
		t.Fatalf("selected = %d, want 8000", len(state.dashboard.editor.selected))
	}
	canvas.Reset()
	state.Paint(&canvas, size)

	state.Click(hitDashboardOrderTab)
	canvas.Reset()
	state.Paint(&canvas, size)
	canvas.Reset()
	state.Paint(&canvas, size)
}

// TestDashboardDialogVirtualizedScrollAndSelection verifies through the
// headless driver that scrolling a large host picker reaches the end, toggling
// a host card there preserves scroll position, and filtering finds a host.
func TestDashboardDialogVirtualizedScrollAndSelection(t *testing.T) {
	state := openDashboardDialogOverHosts(t, 1200)
	config := state.WindowConfig(app.Config{
		Title: "Dashboard picker", Width: 1400, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnKey: state.Key, OnPointer: state.Pointer, OnScroll: state.Scroll, OnResize: state.Resize,
	})
	config.TextInput = func(context app.TextInputContext) *app.TextInput {
		if editor := state.EditorFor(context.ID); editor != nil {
			return &app.TextInput{Editor: editor, NavigationKeys: context.NavigationKeys}
		}
		return nil
	}
	view, err := headless.Open(config, nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}

	painted := func(label string) bool {
		for _, item := range view.Snapshot().Texts {
			if item.Value == label {
				return true
			}
		}
		return false
	}

	if !painted("Host 0000") {
		t.Fatal("first host is not painted")
	}
	if painted("Host 1199") {
		t.Fatal("last host was painted before scrolling")
	}

	viewport := state.dashboard.editor.bounds
	if err := view.Scroll(gfx.ScrollEvent{X: viewport.X + 20, Y: viewport.Y + 20, DeltaY: 200000, Precise: true}); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !painted("Host 1199") || painted("Host 0000") {
		t.Fatal("scrolling did not reach the last host in the virtualized picker")
	}
	scrollBefore := state.dashboard.editor.scroll
	if scrollBefore <= 0 {
		t.Fatalf("scroll = %v, want > 0", scrollBefore)
	}

	lastCard, ok := view.Hit("Host 1199")
	if !ok {
		t.Fatal("last host card has no hit target")
	}
	if err := view.Click(lastCard.Bounds.X+lastCard.Bounds.Width/2, lastCard.Bounds.Y+lastCard.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(state.dashboard.editor.selected, state.hosts[1199].CatalogID) {
		t.Fatal("clicking the scrolled host card did not select it")
	}
	if state.dashboard.editor.scroll <= 0 || !painted("Host 1199") {
		t.Fatalf("toggling a host card jumped the scroll position from %v to %v", scrollBefore, state.dashboard.editor.scroll)
	}

	searchHit, ok := view.Hit(state.messages.Dashboard.HostSearch)
	if !ok {
		t.Fatal("host search field has no hit target")
	}
	if err := view.Click(searchHit.Bounds.X+searchHit.Bounds.Width/2, searchHit.Bounds.Y+searchHit.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Type("Host 0042"); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if !painted("Host 0042") || painted("Host 1199") {
		t.Fatal("filtering the virtualized picker did not show the matching host")
	}
}

func BenchmarkDashboardDialogPaint(b *testing.B) {
	size := gfx.Size{Width: 1400, Height: 900}
	for _, hosts := range []int{100, 1000, 8000} {
		b.Run(fmt.Sprintf("hosts-%d", hosts), func(b *testing.B) {
			state := openDashboardDialogOverHosts(b, hosts)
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
