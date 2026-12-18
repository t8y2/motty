package rdp

import (
	"testing"

	"motty/internal/desktop"
	rdpcore "motty/internal/rdpcore"
	"motty/internal/rdpcore/protocol/egfx"
)

func textureUpdate(surface uint16, originX, originY int, version uint32, dirtyX, dirtyY, dirtyW, dirtyH int) rdpcore.H264TextureUpdate {
	return rdpcore.H264TextureUpdate{
		SurfaceID: surface,
		Texture: egfx.H264Texture{
			ID: uint64(surface) + 10, Handle: uintptr(surface) + 100,
			Width: 100, Height: 80, Version: version,
		},
		OutputX: originX, OutputY: originY, SurfaceWidth: 100, SurfaceHeight: 80,
		DirtyX: dirtyX, DirtyY: dirtyY, DirtyWidth: dirtyW, DirtyHeight: dirtyH,
	}
}

func TestTextureLayerTracksRefreshedRectAndPlacement(t *testing.T) {
	session := &Session{width: 200, height: 150}
	session.applyH264Texture(textureUpdate(1, 10, 20, 1, 15, 30, 40, 30))
	layers := session.Textures()
	if len(layers) != 1 {
		t.Fatalf("layers = %d, want 1", len(layers))
	}
	layer := layers[0]
	if layer.Dest != (desktop.Rect{X: 10, Y: 20, Width: 100, Height: 80}) {
		t.Fatalf("dest = %+v", layer.Dest)
	}
	if len(layer.Regions) != 1 || layer.Regions[0] != (desktop.Rect{X: 15, Y: 30, Width: 40, Height: 30}) {
		t.Fatalf("regions = %+v", layer.Regions)
	}
	if layer.Texture.ID != 11 || layer.Texture.Version != 1 || layer.Texture.Width != 100 || layer.Texture.Height != 80 {
		t.Fatalf("texture = %+v", layer.Texture)
	}
	// A second update over part of the old region replaces only that part.
	session.applyH264Texture(textureUpdate(1, 10, 20, 2, 35, 40, 30, 20))
	layers = session.Textures()
	if len(layers) != 1 || layers[0].Texture.Version != 2 {
		t.Fatalf("layers after update = %+v", layers)
	}
	regions := layers[0].Regions
	for _, r := range regions {
		if overlap := clipRectTo(r, desktop.Rect{X: 35, Y: 40, Width: 30, Height: 20}); !overlap.Empty() && overlap != r {
			t.Fatalf("region %+v straddles the new refresh", r)
		}
	}
	if len(regions) == 0 {
		t.Fatal("no regions left after second update")
	}
}

func TestCPUUpdateCarvesTextureRegions(t *testing.T) {
	session := &Session{width: 200, height: 150}
	session.applyH264Texture(textureUpdate(1, 10, 20, 1, 10, 20, 100, 80))
	session.markDirty(30, 40, 20, 20)
	layers := session.Textures()
	if len(layers) != 1 {
		t.Fatalf("layers = %d, want 1", len(layers))
	}
	cut := desktop.Rect{X: 30, Y: 40, Width: 20, Height: 20}
	for _, region := range layers[0].Regions {
		if overlap := clipRectTo(region, cut); !overlap.Empty() {
			t.Fatalf("region %+v still covers CPU update %+v", region, cut)
		}
	}
	// Covering the layer with a CPU update removes it entirely.
	session.markDirty(0, 0, 200, 150)
	if layers := session.Textures(); len(layers) != 0 {
		t.Fatalf("layers after full CPU update = %+v", layers)
	}
}

func TestTextureLayerClipToPictureAndPaintOrder(t *testing.T) {
	session := &Session{width: 80, height: 60}
	session.applyH264Texture(textureUpdate(1, 0, 0, 1, 0, 0, 100, 80))
	layers := session.Textures()
	if len(layers) != 1 {
		t.Fatalf("layers = %d, want 1", len(layers))
	}
	if len(layers[0].Regions) != 1 || layers[0].Regions[0] != (desktop.Rect{Width: 80, Height: 60}) {
		t.Fatalf("clipped regions = %+v, want 80x60", layers[0].Regions)
	}
	session.applyH264Texture(textureUpdate(2, 0, 0, 1, 0, 0, 20, 20))
	layers = session.Textures()
	if len(layers) != 2 || layers[0].Texture.ID != 11 || layers[1].Texture.ID != 12 {
		t.Fatalf("order = %+v, want surface 1 then 2", layers)
	}
	// A newer picture from surface 1 puts it back on top.
	session.applyH264Texture(textureUpdate(1, 0, 0, 2, 40, 40, 10, 10))
	layers = session.Textures()
	if len(layers) != 2 || layers[0].Texture.ID != 12 || layers[1].Texture.ID != 11 {
		t.Fatalf("order after update = %+v, want surface 2 then 1", layers)
	}
}

func TestTextureDropRemovesLayer(t *testing.T) {
	session := &Session{width: 100, height: 80, closed: true}
	session.applyH264Texture(textureUpdate(1, 0, 0, 1, 0, 0, 100, 80))
	if len(session.Textures()) != 1 {
		t.Fatal("layer missing before drop")
	}
	session.onH264TextureDrop(1)
	if len(session.Textures()) != 0 {
		t.Fatal("layer remained after drop")
	}
	session.onH264TextureDrop(1)
}

func TestSubtractRectsProducesDisjointRemainder(t *testing.T) {
	src := []desktop.Rect{{X: 0, Y: 0, Width: 100, Height: 80}}
	cut := desktop.Rect{X: 20, Y: 10, Width: 30, Height: 40}
	got := subtractRects(src, cut)
	if len(got) == 0 {
		t.Fatal("no remainder")
	}
	area := 0
	for _, r := range got {
		if !clipRectTo(r, cut).Empty() {
			t.Fatalf("piece %+v overlaps cut %+v", r, cut)
		}
		if r.X < 0 || r.Y < 0 || r.X+r.Width > 100 || r.Y+r.Height > 80 {
			t.Fatalf("piece %+v outside source", r)
		}
		area += r.Width * r.Height
	}
	if want := 100*80 - 30*40; area != want {
		t.Fatalf("area = %d, want %d (pieces %+v)", area, want, got)
	}
}

// assertRectPartition checks that got covers every pixel of before exactly once,
// except the pixels of cut, which none of it may cover.
func assertRectPartition(t *testing.T, got, before []desktop.Rect, cut desktop.Rect) {
	t.Helper()
	covered := map[[2]int]int{}
	for _, r := range got {
		for y := r.Y; y < r.Y+r.Height; y++ {
			for x := r.X; x < r.X+r.Width; x++ {
				covered[[2]int{x, y}]++
				if n := covered[[2]int{x, y}]; n != 1 {
					t.Fatalf("pixel (%d,%d) covered %d times by %+v", x, y, n, got)
				}
				if !clipRectTo(desktop.Rect{X: x, Y: y, Width: 1, Height: 1}, cut).Empty() {
					t.Fatalf("pixel (%d,%d) of %+v overlaps cut %+v", x, y, got, cut)
				}
			}
		}
	}
	for _, r := range before {
		for y := r.Y; y < r.Y+r.Height; y++ {
			for x := r.X; x < r.X+r.Width; x++ {
				if !clipRectTo(desktop.Rect{X: x, Y: y, Width: 1, Height: 1}, cut).Empty() {
					continue
				}
				if covered[[2]int{x, y}] != 1 {
					t.Fatalf("pixel (%d,%d) of %+v is not covered once by %+v", x, y, before, got)
				}
			}
		}
	}
}

// A region cut in the middle becomes up to four pieces. Writing those pieces
// into the input slice overwrote the regions still to be read: they were lost
// (a hole in the GPU layer showing the stale CPU picture) and another piece was
// drawn twice.
func TestSubtractRectsKeepsLaterRegionsWhenOneSplits(t *testing.T) {
	regions := []desktop.Rect{
		{X: 0, Y: 0, Width: 40, Height: 40},
		{X: 40, Y: 0, Width: 20, Height: 20},
		{X: 40, Y: 20, Width: 20, Height: 20},
	}
	cut := desktop.Rect{X: 10, Y: 10, Width: 10, Height: 10}
	assertRectPartition(t, subtractRects(regions, cut), regions, cut)
	// A region list that has filled its capacity is the same case.
	full := append(make([]desktop.Rect, 0, len(regions)), regions...)
	assertRectPartition(t, subtractRects(full, cut), full, cut)
}
