package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/desktop"
)

type texturedDesktop struct {
	*followingDesktop
	layers []desktop.TextureLayer
}

func (s *texturedDesktop) Textures() []desktop.TextureLayer { return s.layers }

func TestPaintDesktopTexturesMapsDestAndClipsRegions(t *testing.T) {
	base := newFollowingDesktop(100, 80, false)
	server := &texturedDesktop{followingDesktop: base, layers: []desktop.TextureLayer{{
		Texture: desktop.Texture{ID: 7, Handle: 0x1234, Width: 100, Height: 80, Version: 4},
		Dest:    desktop.Rect{X: 5, Y: 5, Width: 100, Height: 80},
		Regions: []desktop.Rect{
			{X: 10, Y: 10, Width: 20, Height: 20},
			{X: 40, Y: 40, Width: 10, Height: 10},
		},
	}}}
	view := &desktopView{session: server, width: 100, height: 80, pixelScale: 1}
	var canvas gfx.Canvas
	var state State
	origin := gfx.Point{X: 10, Y: 20}
	state.paintDesktopTextures(&canvas, view, origin, 2)

	images := canvas.Images()
	if len(images) != 2 {
		t.Fatalf("images = %d, want 2 clipped regions", len(images))
	}
	wantBounds := gfx.Rect{X: 20, Y: 30, Width: 200, Height: 160}
	wantClips := []gfx.Rect{
		{X: 30, Y: 40, Width: 40, Height: 40},
		{X: 90, Y: 100, Width: 20, Height: 20},
	}
	for i, image := range images {
		if image.Texture == nil {
			t.Fatalf("image %d has no texture", i)
		}
		if image.Texture.ID != 7 || image.Texture.Handle != 0x1234 || image.Texture.Version != 4 || image.Texture.Width != 100 || image.Texture.Height != 80 {
			t.Fatalf("image %d texture = %+v", i, image.Texture)
		}
		if image.Bounds != wantBounds {
			t.Fatalf("image %d bounds = %+v, want %+v", i, image.Bounds, wantBounds)
		}
		if !image.HasClip || image.ClipOf != wantClips[i] {
			t.Fatalf("image %d clip = %+v (%v), want %+v", i, image.ClipOf, image.HasClip, wantClips[i])
		}
	}
	if clips := canvas.Clips(); len(clips) != 0 {
		t.Fatalf("canvas left %d clips open", len(clips))
	}
}

func TestPaintDesktopTexturesDrawsUnclippedWithoutRegions(t *testing.T) {
	base := newFollowingDesktop(50, 40, false)
	server := &texturedDesktop{followingDesktop: base, layers: []desktop.TextureLayer{
		{Texture: desktop.Texture{ID: 0, Handle: 1, Width: 50, Height: 40}, Dest: desktop.Rect{Width: 50, Height: 40}},
		{Texture: desktop.Texture{ID: 8, Handle: 2, Width: 50, Height: 40, Version: 2}, Dest: desktop.Rect{X: 10, Y: 20, Width: 50, Height: 40}},
	}}
	view := &desktopView{session: server, width: 50, height: 40, pixelScale: 1}
	var canvas gfx.Canvas
	var state State
	state.paintDesktopTextures(&canvas, view, gfx.Point{}, 1)
	images := canvas.Images()
	if len(images) != 1 {
		t.Fatalf("images = %d, want 1 valid texture", len(images))
	}
	if images[0].Texture.ID != 8 || images[0].Bounds != (gfx.Rect{X: 10, Y: 20, Width: 50, Height: 40}) {
		t.Fatalf("image = %+v (texture %+v)", images[0], images[0].Texture)
	}
	if images[0].HasClip {
		t.Fatalf("unclipped layer has clip %+v", images[0].ClipOf)
	}
}
