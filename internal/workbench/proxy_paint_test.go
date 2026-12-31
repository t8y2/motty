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
		Host{ID: 101, Label: "production-bastion", Protocol: protocolSSH, Address: "10.0.0.1", Port: 2222},
		Host{ID: 102, Label: "production-database", Protocol: protocolSSH, Address: "10.0.0.2", Port: 22})
	for i := range state.hosts {
		state.hosts[i].finish()
	}
	state.proxies = []proxyRecord{{ID: 1, JumpID: 101, TargetID: 102}}
	state.refreshProxies()
	state.setActiveSection(sectionProxies)

	hops := state.proxies[0].hops
	if len(hops) != 2 {
		t.Fatal("missing route hops")
	}
	for _, width := range []float32{960, 1700} {
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: width, Height: 800})
		row, rowOK := canvas.HitBounds(hitProxyRowList.At(0))
		status, statusOK := canvas.HitBounds(hitProxyRowSwitchList.At(1))
		edit, editOK := canvas.HitBounds(hitProxyRowEditList.At(1))
		remove, removeOK := canvas.HitBounds(hitProxyRowDeleteList.At(1))
		if !rowOK || !statusOK || !editOK || !removeOK || edit.Right() > remove.X || remove.Right() > row.Right() || edit.Y != remove.Y {
			t.Fatalf("width %v: row %v, status %v, edit %v, delete %v", width, row, status, edit, remove)
		}

		// Only the hop labels to the right of the switch belong to the
		// topology. The host names also appear in the fixed columns.
		inPath := func(label gfx.Text) bool {
			return label.HasClip && label.ClipOf.X >= status.Right() &&
				label.Bounds.Y >= row.Y && label.Bounds.Bottom() <= row.Bottom() &&
				label.Bounds.X < label.ClipOf.Right() && label.Bounds.Right() > label.ClipOf.X
		}
		if width == 960 {
			// A narrow path can truncate text or clip a hop altogether.
			// Any visible path text must stop before the actions.
			for _, label := range canvas.Texts() {
				if inPath(label) && label.ClipOf.Right() > edit.X {
					t.Errorf("width %v: path clip %v overlaps edit %v", width, label.ClipOf, edit)
				}
			}
			continue
		}

		pathText := func(value string) (gfx.Text, bool) {
			for _, label := range canvas.Texts() {
				if label.Value == value && inPath(label) {
					return label, true
				}
			}
			return gfx.Text{}, false
		}
		first, firstOK := pathText(hops[0].Address)
		last, lastOK := pathText(hops[1].Address)
		path := first.ClipOf
		if !firstOK || !lastOK || last.ClipOf != path || path.Right() > edit.X {
			t.Fatalf("width %v: path clip %v does not cover both hops before edit %v", width, path, edit)
		}

		// The first address gives the leading inset. The last should leave
		// only comparable room on the right, with the path next to the actions.
		leftGap := first.Bounds.X - path.X
		rightGap := path.Right() - last.Bounds.Right()
		if rightGap < 0 || rightGap > leftGap+1 || edit.X-path.Right() > edit.Width {
			t.Errorf("width %v: path leaves %.1f on the left and %.1f on the right, with %.1f before edit",
				width, leftGap, rightGap, edit.X-path.Right())
		}
		for _, hop := range hops {
			if label, ok := pathText(hop.Label); !ok || label.ClipOf != path || label.Bounds.Right() > path.Right() {
				t.Errorf("wide route truncated %q", hop.Label)
			}
		}
	}
}
