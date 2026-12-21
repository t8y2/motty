package workbench

import (
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// At the minimum window size the sidebar keeps the logo and Settings in view
// and scrolls its page rows; the last page row must come into view when the
// wheel scrolls the sidebar rather than staying offscreen.
func TestSidebarFitsMinimumWindowSize(t *testing.T) {
	state := newTestState(t, testOptions(t))
	size := gfx.Size{Width: MinimumWindowWidth, Height: MinimumWindowHeight}
	var canvas gfx.Canvas
	state.Paint(&canvas, size)
	snapshot := app.Snapshot{Width: int(size.Width), Height: int(size.Height), Texts: canvas.Texts(), Hits: canvas.Hits()}
	for _, problem := range headless.CheckLayout(snapshot) {
		t.Errorf("%s %q %s at %+v", problem.Kind, problem.Text, problem.Detail, problem.Bounds)
	}
	settings, ok := hitByID(&canvas, hitSettings)
	if !ok || settings.Bounds.Y+settings.Bounds.Height > size.Height+0.5 {
		t.Fatalf("Settings row is not fully in view at the minimum height: %+v", settings.Bounds)
	}
	logo := state.chrome.lockup.Rect()
	if logo.Height <= 0 || logo.Y < 0 {
		t.Fatalf("the sidebar logo is not in view at the minimum height: %+v", logo)
	}
	var last sidebarPage
	found := false
	for _, item := range state.navPages() {
		if state.navPageShown(item.page) {
			last, found = item, true
		}
	}
	if !found {
		t.Fatal("the sidebar shows no page rows")
	}

	state.scrollWindow(gfx.ScrollEvent{X: 100, Y: size.Height / 2, DeltaY: 600, Precise: true, Viewport: size})
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	row, ok := hitByID(&canvas, last.id)
	if !ok || row.Bounds.Y < logo.Y+logo.Height || row.Bounds.Y+row.Bounds.Height > size.Height+0.5 {
		t.Fatalf("the last page row %v did not scroll into view at the minimum height: %+v", last.id, row.Bounds)
	}
	settings, ok = hitByID(&canvas, hitSettings)
	if !ok || settings.Bounds.Y+settings.Bounds.Height > size.Height+0.5 {
		t.Fatalf("Settings row left the minimum height after scrolling: %+v", settings.Bounds)
	}
	if logoAfter := state.chrome.lockup.Rect(); logoAfter != logo {
		t.Fatalf("the sidebar logo moved while scrolling its rows: %+v -> %+v", logo, logoAfter)
	}
}
