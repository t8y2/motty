package rdp

import (
	"motty/internal/desktop"
	rdpcore "motty/internal/rdpcore"
)

// textureLayer is one AVC surface's shared GPU texture placed on the picture.
// Regions are the parts of Dest still drawn from the texture: a CPU bitmap
// update that covers part of the surface cuts those parts out (the server's
// next AVC picture restores the whole refreshed rectangle).
type textureLayer struct {
	texture desktop.Texture
	dest    desktop.Rect
	regions []desktop.Rect
}

// onH264Texture records an AVC surface's GPU texture update and wakes the
// workbench. The surface texture itself lives in the decoder; this session
// keeps only where it sits and which parts of it are still visible.
func (session *Session) onH264Texture(update rdpcore.H264TextureUpdate) {
	session.syncSize()
	session.applyH264Texture(update)
	session.wake()
}

// applyH264Texture records update against the current picture without waking
// the painter. The caller has already followed the library's picture size.
func (session *Session) applyH264Texture(update rdpcore.H264TextureUpdate) {
	session.pictureMu.Lock()
	defer session.pictureMu.Unlock()
	w, h := session.width, session.height
	if w <= 0 || h <= 0 {
		return
	}
	if session.textures == nil {
		session.textures = make(map[uint16]*textureLayer)
	}
	picture := desktop.Rect{Width: w, Height: h}
	dest := desktop.Rect{
		X: update.OutputX, Y: update.OutputY,
		Width: update.SurfaceWidth, Height: update.SurfaceHeight,
	}
	refreshed := clipRectTo(desktop.Rect{
		X: update.DirtyX, Y: update.DirtyY,
		Width: update.DirtyWidth, Height: update.DirtyHeight,
	}, dest)
	refreshed = clipRectTo(refreshed, picture)
	layer := session.textures[update.SurfaceID]
	if layer == nil {
		layer = &textureLayer{}
		session.textures[update.SurfaceID] = layer
	}
	layer.texture = desktop.Texture{
		ID: update.Texture.ID, Handle: update.Texture.Handle,
		Width: update.Texture.Width, Height: update.Texture.Height,
		Version: update.Texture.Version,
	}
	layer.dest = dest
	// Keep the parts of the layer still inside the new placement and picture,
	// then make the refreshed rectangle fully GPU-drawn again.
	visible := clipRectTo(dest, picture)
	if len(layer.regions) > 0 {
		kept := layer.regions[:0]
		for _, region := range layer.regions {
			region = clipRectTo(region, visible)
			if !region.Empty() {
				kept = append(kept, region)
			}
		}
		layer.regions = kept
	}
	if !refreshed.Empty() {
		layer.regions = subtractRects(layer.regions, refreshed)
		layer.regions = append(layer.regions, refreshed)
	}
	if len(layer.regions) == 0 {
		delete(session.textures, update.SurfaceID)
		session.removeTextureOrderLocked(update.SurfaceID)
	} else {
		session.moveTextureToTopLocked(update.SurfaceID)
	}
}

// onH264TextureDrop removes a surface's GPU layer. The layer's pixels are no
// longer valid, so ask the server for a full picture of its CPU surface.
func (session *Session) onH264TextureDrop(surfaceID uint16) {
	session.pictureMu.Lock()
	_, existed := session.textures[surfaceID]
	if existed {
		delete(session.textures, surfaceID)
		session.removeTextureOrderLocked(surfaceID)
	}
	w, h := session.width, session.height
	session.mu.Lock()
	closed := session.closed
	session.mu.Unlock()
	session.pictureMu.Unlock()
	if !existed {
		return
	}
	if !closed && w > 0 && h > 0 {
		_ = session.client.RefreshRect(0, 0, w, h)
	}
	session.wake()
}

// Textures returns the shared GPU texture layers to draw over the CPU picture,
// bottom to top.
func (session *Session) Textures() []desktop.TextureLayer {
	session.pictureMu.Lock()
	defer session.pictureMu.Unlock()
	if len(session.textureOrder) == 0 {
		return nil
	}
	layers := make([]desktop.TextureLayer, 0, len(session.textureOrder))
	for _, id := range session.textureOrder {
		layer := session.textures[id]
		if layer == nil || len(layer.regions) == 0 {
			continue
		}
		regions := append([]desktop.Rect(nil), layer.regions...)
		layers = append(layers, desktop.TextureLayer{
			Texture: layer.texture,
			Dest:    layer.dest,
			Regions: regions,
		})
	}
	return layers
}

// carveTextureLayersLocked removes rect from every GPU layer's visible regions
// after a CPU bitmap update covered it. The caller holds pictureMu.
func (session *Session) carveTextureLayersLocked(rect desktop.Rect) {
	if len(session.textures) == 0 {
		return
	}
	for id, layer := range session.textures {
		layer.regions = subtractRects(layer.regions, rect)
		if len(layer.regions) == 0 {
			delete(session.textures, id)
			session.removeTextureOrderLocked(id)
		}
	}
}

// clearTextureLayersLocked forgets every GPU layer, for a picture size change.
// The caller holds pictureMu.
func (session *Session) clearTextureLayersLocked() {
	if len(session.textures) == 0 {
		return
	}
	clear(session.textures)
	session.textureOrder = session.textureOrder[:0]
}

func (session *Session) removeTextureOrderLocked(id uint16) {
	for i, other := range session.textureOrder {
		if other == id {
			copy(session.textureOrder[i:], session.textureOrder[i+1:])
			session.textureOrder = session.textureOrder[:len(session.textureOrder)-1]
			return
		}
	}
}

func (session *Session) moveTextureToTopLocked(id uint16) {
	session.removeTextureOrderLocked(id)
	session.textureOrder = append(session.textureOrder, id)
}

// clipRectTo clips r to the intersection with bounds.
func clipRectTo(r, bounds desktop.Rect) desktop.Rect {
	left := max(r.X, bounds.X)
	top := max(r.Y, bounds.Y)
	right := min(r.X+r.Width, bounds.X+bounds.Width)
	bottom := min(r.Y+r.Height, bounds.Y+bounds.Height)
	if right <= left || bottom <= top {
		return desktop.Rect{}
	}
	return desktop.Rect{X: left, Y: top, Width: right - left, Height: bottom - top}
}

// subtractRects returns the pieces of each rect not covered by cut. The
// result does not overlap cut. Empty results are dropped.
func subtractRects(rects []desktop.Rect, cut desktop.Rect) []desktop.Rect {
	if cut.Empty() || len(rects) == 0 {
		return rects
	}
	// One rect can become four pieces, so the output is written to a slice of
	// its own: reusing rects' backing array would overwrite rects not yet read.
	out := make([]desktop.Rect, 0, len(rects)+3)
	for _, r := range rects {
		overlap := clipRectTo(r, cut)
		if overlap.Empty() {
			out = append(out, r)
			continue
		}
		// Top strip.
		if overlap.Y > r.Y {
			out = append(out, desktop.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: overlap.Y - r.Y})
		}
		// Bottom strip.
		bottom := r.Y + r.Height
		if overlap.Y+overlap.Height < bottom {
			top := overlap.Y + overlap.Height
			out = append(out, desktop.Rect{X: r.X, Y: top, Width: r.Width, Height: bottom - top})
		}
		// Left strip between the top and bottom strips.
		if overlap.X > r.X {
			out = append(out, desktop.Rect{X: r.X, Y: overlap.Y, Width: overlap.X - r.X, Height: overlap.Height})
		}
		// Right strip between the top and bottom strips.
		right := r.X + r.Width
		if overlap.X+overlap.Width < right {
			left := overlap.X + overlap.Width
			out = append(out, desktop.Rect{X: left, Y: overlap.Y, Width: right - left, Height: overlap.Height})
		}
	}
	return out
}
