package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestGlobalBackgroundStaysAlignedAsPanelsOpen(t *testing.T) {
	state, _, _, _ := liveSession(t)
	size := gfx.Size{Width: 1400, Height: 900}
	state.Resize(size)
	state.bg.set = true
	state.bg.pix = []byte{40, 90, 160, 255}
	state.bg.width, state.bg.height = 1, 1
	state.bg.id = 1 << 62
	state.bg.visibility.Value = 50

	readImage := func(canvas *gfx.Canvas) (gfx.Image, int) {
		var picture gfx.Image
		count := 0
		for _, image := range canvas.Images() {
			if image.Bitmap.ID == state.bg.id {
				picture = image
				count++
			}
		}
		return picture, count
	}
	paint := func() *gfx.Canvas {
		canvas, _ := paintAt(state, size)
		return canvas
	}

	local, count := readImage(paint())
	if count != 1 || local.Bounds.Y < windowBarHeight {
		t.Fatalf("terminal-only picture count = %d, bounds = %+v", count, local.Bounds)
	}

	state.Click(hitBgGlobal)
	global, count := readImage(paint())
	if count != 1 || global.Bounds != (gfx.Rect{Width: size.Width, Height: size.Height}) {
		t.Fatalf("whole-window picture count = %d, bounds = %+v", count, global.Bounds)
	}

	if !state.hostsPanel.open {
		state.toggleHostsPanel()
	}
	state.setAIPanelOpen(true)
	canvas := paint()
	withPanels, count := readImage(canvas)
	if count != 1 || withPanels.Bounds != global.Bounds || withPanels.Source != global.Source {
		t.Fatalf("opening the panels moved or duplicated the image: count = %d, bounds = %+v, source = %+v", count, withPanels.Bounds, withPanels.Source)
	}
	for name, bounds := range map[string]gfx.Rect{"hosts": state.hostsPanel.bounds, "assistant": state.ai.panel.rect} {
		if bounds.Width <= 0 || bounds.Height <= 0 {
			t.Fatalf("%s was not docked in the test", name)
		}
		found := false
		for _, rect := range canvas.Rectangles() {
			if rect.Bounds == bounds && rect.Color.Alpha > 0 && rect.Color.Alpha < 1 {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("%s has no translucent surface at %+v", name, bounds)
		}
	}

	state.setActiveSection(sectionHosts)
	if _, count := readImage(paint()); count != 1 {
		t.Fatalf("the hosts page painted %d background images, want 1", count)
	}
	state.Click(hitBgGlobal)
	if _, count := readImage(paint()); count != 0 {
		t.Fatalf("the hosts page kept a terminal-only background image")
	}
}
