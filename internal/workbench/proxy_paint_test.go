package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// TestProxyRowSwitchUsesPageSwitchLook verifies that the jump-route row switch
// inherits the workbench page's Styles.Switch recipe (success-green track when
// enabled) instead of raw components.SwitchRecipe, which painted a near-white
// track behind a white thumb in dark mode.
func TestProxyRowSwitchUsesPageSwitchLook(t *testing.T) {
	for _, tc := range []struct {
		name string
		look appearance
	}{
		{name: "dark", look: appearanceDark},
		{name: "light", look: appearanceLight},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestState(t, freshOptions(t))
			state.setAppearance(tc.look)
			jump := Host{ID: 101, CatalogID: "jump-101", Label: "127.0.0.1", Protocol: protocolSSH, Address: "127.0.0.1", Port: 22, User: "root"}
			target := Host{ID: 102, CatalogID: "target-102", Label: "192.168.31.2", Protocol: protocolSSH, Address: "192.168.31.2", Port: 22, User: "root"}
			state.hosts = append(state.hosts, jump, target)
			route := proxyRecord{ID: 1, TargetID: target.ID, JumpID: jump.ID, Stopped: false}
			state.proxies = []proxyRecord{route}
			state.refreshProxies()
			state.setActiveSection(sectionProxies)

			viewport := gfx.Size{Width: 1280, Height: 800}
			var canvas gfx.Canvas
			state.Paint(&canvas, viewport)

			switchID := hitProxyRowSwitchList.At(int(route.ID))
			bounds, ok := canvas.HitBounds(switchID)
			if !ok {
				t.Fatalf("proxy row switch hit %v not found", switchID)
			}
			for _, hit := range canvas.Hits() {
				if hit.ID != switchID {
					continue
				}
				if hit.Cursor != gfx.PointerCursorHand {
					t.Errorf("%s theme: proxy switch cursor = %v, want the hand pointer", tc.name, hit.Cursor)
				}
				if hit.Bounds.Width != 24 || hit.Bounds.Height != 14 {
					t.Errorf("%s theme: proxy switch hit is %vx%v, want its 24x14 track", tc.name, hit.Bounds.Width, hit.Bounds.Height)
				}
			}

			var foundSuccess, foundPrimary bool
			primary := state.Theme().Primary
			for _, rect := range canvas.Rectangles() {
				if rect.Bounds.X >= bounds.X-1 && rect.Bounds.Y >= bounds.Y-1 &&
					rect.Bounds.X+rect.Bounds.Width <= bounds.X+bounds.Width+1 &&
					rect.Bounds.Y+rect.Bounds.Height <= bounds.Y+bounds.Height+1 {
					if rect.Color == state.pal.success {
						foundSuccess = true
					}
					if rect.Color == primary {
						foundPrimary = true
					}
				}
			}
			if !foundSuccess {
				t.Fatalf("%s theme: running proxy switch track did not use pal.success (%+v)", tc.name, state.pal.success)
			}
			if foundPrimary && primary != state.pal.success {
				t.Fatalf("%s theme: running proxy switch painted theme.Primary (%+v) instead of pal.success", tc.name, primary)
			}

			// When stopped, the switch track must not paint pal.success.
			state.proxies[0].Stopped = true
			state.refreshProxies()
			var stoppedCanvas gfx.Canvas
			state.Paint(&stoppedCanvas, viewport)
			bounds, ok = stoppedCanvas.HitBounds(switchID)
			if !ok {
				t.Fatalf("stopped proxy row switch hit %v not found", switchID)
			}
			for _, rect := range stoppedCanvas.Rectangles() {
				if rect.Bounds.X >= bounds.X-1 && rect.Bounds.Y >= bounds.Y-1 &&
					rect.Bounds.X+rect.Bounds.Width <= bounds.X+bounds.Width+1 &&
					rect.Bounds.Y+rect.Bounds.Height <= bounds.Y+bounds.Height+1 &&
					rect.Color == state.pal.success {
					t.Fatalf("%s theme: stopped proxy switch painted pal.success", tc.name)
				}
			}
		})
	}
}

// TestProxyRowHoverPaintsRowHighlight verifies that pointing at a jump-route
// row paints the shared row hover surface across the whole row, as the
// forwards and session-log tables do.
func TestProxyRowHoverPaintsRowHighlight(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.setAppearance(appearanceDark)
	jump := Host{ID: 101, CatalogID: "jump-101", Label: "v10sp1", Protocol: protocolSSH, Address: "127.0.0.1", Port: 22, User: "root"}
	target := Host{ID: 102, CatalogID: "target-102", Label: "v11-2503-mysql-wlm", Protocol: protocolSSH, Address: "192.168.31.2", Port: 22, User: "root"}
	state.hosts = append(state.hosts, jump, target)
	route := proxyRecord{ID: 1, TargetID: target.ID, JumpID: jump.ID, Stopped: true}
	state.proxies = []proxyRecord{route}
	state.refreshProxies()
	state.setActiveSection(sectionProxies)

	viewport := gfx.Size{Width: 1280, Height: 800}
	rowID := hitProxyRowList.At(0)
	var canvas gfx.Canvas
	state.Paint(&canvas, viewport)
	rowBounds, ok := canvas.HitBounds(rowID)
	if !ok {
		t.Fatalf("proxy row hit %v not found", rowID)
	}
	hover := state.Theme().Hover
	hasRowHover := func(c *gfx.Canvas) bool {
		for _, rect := range c.Rectangles() {
			if rect.Color == hover && rect.Bounds == rowBounds {
				return true
			}
		}
		return false
	}
	if hasRowHover(&canvas) {
		t.Fatal("proxy row painted the hover surface before the pointer entered it")
	}

	canvas.Reset()
	canvas.SetInteraction(rowID, gfx.ID{}, gfx.ID{}, false)
	state.Paint(&canvas, viewport)
	if !hasRowHover(&canvas) {
		t.Fatalf("hovered proxy row %v did not paint theme.Hover %+v", rowBounds, hover)
	}
}

func TestProxyHopsUseAvailableRouteWidth(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.hosts = append(state.hosts,
		Host{ID: 101, Label: "production-bastion", Protocol: protocolSSH, Address: "192.168.100.201", Port: 2222},
		Host{ID: 102, Label: "production-database", Protocol: protocolSSH, Address: "192.168.100.202", Port: 22022})
	for i := range state.hosts {
		state.hosts[i].finish()
	}
	state.proxies = []proxyRecord{{ID: 1, JumpID: 101, TargetID: 102}}
	state.refreshProxies()
	state.setActiveSection(sectionProxies)

	for _, width := range []float32{960, 1700} {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: width, Height: 800})
		edit, editOK := canvas.HitBounds(hitProxyRowEditList.At(1))
		remove, removeOK := canvas.HitBounds(hitProxyRowDeleteList.At(1))
		if !editOK || !removeOK || edit.X+edit.Width > remove.X || remove.X+remove.Width > width || edit.Y != remove.Y {
			t.Fatalf("width %v: edit %v, delete %v", width, edit, remove)
		}
		if width == 1700 {
			if len(state.proxies[0].hops) != 2 {
				t.Fatal("missing route hops")
			}
			status, _ := canvas.HitBounds(hitProxyRowSwitchList.At(1))
			for _, hop := range state.proxies[0].hops {
				for _, want := range []string{hop.Label, hop.Address} {
					found := false
					for _, label := range canvas.Texts() {
						if label.Value == want && label.Bounds.X > status.X && label.Bounds.X+label.Bounds.Width <= edit.X {
							found = true
						}
					}
					if !found {
						t.Errorf("wide route truncated %q", want)
					}
				}
			}
		}
	}
}
