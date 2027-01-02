package x11

import (
	"math"

	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

type gc struct {
	id      uint32
	client  *client
	depth   byte
	depthOK bool

	function          byte
	planeMask         uint32
	foreground        uint32
	background        uint32
	lineWidth         int
	lineStyle         byte
	capStyle          byte
	joinStyle         byte
	fillStyle         byte
	fillRule          byte
	tile              uint32
	stipple           uint32
	tileX, tileY      int
	font              uint32
	subwindowMode     byte
	graphicsExposures bool
	clipX, clipY      int
	clipMask          uint32
	clipRects         []rect
	useClipRects      bool
	dashOffset        int
	dashes            []byte
	arcMode           byte
}

func newGC(c *client, id uint32) *gc {
	return &gc{
		id:                id,
		client:            c,
		function:          3,
		planeMask:         0xffffffff,
		background:        1,
		lineWidth:         1,
		graphicsExposures: true,
	}
}

func (s *Server) createGC(c *client, seq uint16, r *requestReader) {
	gcid := r.u32()
	drawableID := r.u32()
	mask := r.u32()
	if gcid == 0 || !c.owns(gcid) {
		s.sendErrorLocked(c, seq, errBadIDChoice, gcid, 0, 0)
		return
	}
	if _, exists := s.gcs[gcid]; exists {
		s.sendErrorLocked(c, seq, errBadIDChoice, gcid, 0, 0)
		return
	}
	depth := byte(24)
	if d, ok := s.drawableDepthLocked(drawableID); ok {
		depth = d
	} else {
		s.sendErrorLocked(c, seq, errBadDrawable, drawableID, 0, 0)
		return
	}
	g := newGC(c, gcid)
	g.depth = depth
	s.applyGCValuesLocked(c, seq, g, mask, r)
	s.gcs[gcid] = g
}

func (s *Server) drawableDepthLocked(id uint32) (byte, bool) {
	if w, ok := s.windows[id]; ok {
		return w.depth, true
	}
	if p, ok := s.pixmaps[id]; ok {
		return p.depth, true
	}
	return 0, false
}

func (s *Server) applyGCValuesLocked(c *client, seq uint16, g *gc, mask uint32, r *requestReader) {
	hasDashes := false
	for bit := uint32(1); mask != 0; bit <<= 1 {
		if mask&bit == 0 {
			continue
		}
		mask &^= bit
		if bit == gcDashList {
			hasDashes = true
			continue
		}
		value := r.u32()
		switch bit {
		case gcFunction:
			g.function = byte(value & 0x0f)
		case gcPlaneMask:
			g.planeMask = value
		case gcForeground:
			g.foreground = value
		case gcBackground:
			g.background = value
		case gcLineWidth:
			if value == 0 {
				value = 1
			}
			g.lineWidth = int(value)
		case gcLineStyle:
			g.lineStyle = byte(value)
		case gcCapStyle:
			g.capStyle = byte(value)
		case gcJoinStyle:
			g.joinStyle = byte(value)
		case gcFillStyle:
			g.fillStyle = byte(value)
		case gcFillRule:
			g.fillRule = byte(value)
		case gcTile:
			g.tile = value
		case gcStipple:
			g.stipple = value
		case gcTileStipXOrigin:
			g.tileX = int(int16(value))
		case gcTileStipYOrigin:
			g.tileY = int(int16(value))
		case gcFont:
			if _, ok := s.fonts[value]; !ok {
				s.sendErrorLocked(c, seq, errBadFont, value, 0, 0)
				return
			}
			g.font = value
		case gcSubwindowMode:
			g.subwindowMode = byte(value)
		case gcGraphicsExposures:
			g.graphicsExposures = value != 0
		case gcClipXOrigin:
			g.clipX = int(int16(value))
		case gcClipYOrigin:
			g.clipY = int(int16(value))
		case gcClipMask:
			// A GC has a single client clip: setting the mask (including
			// None) replaces any clip rectangles.
			g.clipMask = value
			g.useClipRects = false
			g.clipRects = g.clipRects[:0]
		case gcDashOffset:
			g.dashOffset = int(value)
		case gcDashList:
			hasDashes = true
		case gcArcMode:
			g.arcMode = byte(value)
		}
	}
	if hasDashes {
		count := int(r.u8())
		g.dashes = append([]byte(nil), r.take(count)...)
	}
}

func (s *Server) changeGC(c *client, seq uint16, r *requestReader) {
	gcid := r.u32()
	mask := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	s.applyGCValuesLocked(c, seq, g, mask, r)
}

func (s *Server) copyGC(c *client, seq uint16, r *requestReader) {
	srcID := r.u32()
	dstID := r.u32()
	mask := r.u32()
	src, ok := s.gcs[srcID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, srcID, 0, 0)
		return
	}
	if dstID == 0 || !c.owns(dstID) {
		s.sendErrorLocked(c, seq, errBadIDChoice, dstID, 0, 0)
		return
	}
	copy := *src
	copy.id, copy.client = dstID, c
	copy.clipRects = append([]rect(nil), src.clipRects...)
	copy.dashes = append([]byte(nil), src.dashes...)
	// Apply mask values passed in this request to the copy.
	s.applyGCValuesLocked(c, seq, &copy, mask, r)
	s.gcs[dstID] = &copy
}

func (s *Server) setDashes(c *client, seq uint16, r *requestReader) {
	gcid := r.u32()
	offset := int(r.u16())
	count := int(r.u16())
	dashes := r.take(count)
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	g.dashOffset = offset
	g.dashes = append([]byte(nil), dashes...)
}

func (s *Server) setClipRectangles(c *client, seq uint16, r *requestReader) {
	gcid := r.u32()
	x := int(r.i16())
	y := int(r.i16())
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	// The rectangles are stored relative to the clip origin, which the
	// request sets and a later ChangeGC can move. An empty list is an empty
	// clip (nothing is drawn), not an absent one.
	g.clipRects = g.clipRects[:0]
	for r.remaining() >= 8 {
		g.clipRects = append(g.clipRects, rect{int(r.i16()), int(r.i16()), int(r.u16()), int(r.u16())})
	}
	g.clipX, g.clipY = x, y
	g.clipMask = 0
	g.useClipRects = true
}

func (s *Server) freeGC(c *client, seq uint16, r *requestReader) {
	gcid := r.u32()
	if _, ok := s.gcs[gcid]; !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	delete(s.gcs, gcid)
}

func (s *Server) createPixmap(c *client, seq uint16, r *requestReader) {
	depth := c.dataByte
	pid := r.u32()
	drawableID := r.u32()
	width, height := int(r.u16()), int(r.u16())
	if pid == 0 || !c.owns(pid) {
		s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
		return
	}
	if _, exists := s.pixmaps[pid]; exists {
		s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
		return
	}
	if _, ok := s.drawablesLocked(drawableID); !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawableID, 0, 0)
		return
	}
	if depth == 0 || !surfaceSizeOK(width, height) {
		if surfaceSizeOK(width, height) {
			s.sendErrorLocked(c, seq, errBadValue, uint32(depth), 0, 0)
		} else if width > 0 && height > 0 {
			s.sendErrorLocked(c, seq, errBadAlloc, 0, 0, 0)
		} else {
			s.sendErrorLocked(c, seq, errBadValue, uint32(depth), 0, 0)
		}
		return
	}
	s.pixmaps[pid] = &pixmap{id: pid, client: c, depth: depth, surf: newSurface(width, height, 0)}
}

func (s *Server) drawablesLocked(id uint32) (interface{}, bool) {
	if w, ok := s.windows[id]; ok {
		return w, true
	}
	if p, ok := s.pixmaps[id]; ok {
		return p, true
	}
	return nil, false
}

func (s *Server) freePixmap(c *client, seq uint16, r *requestReader) {
	pid := r.u32()
	if _, ok := s.pixmaps[pid]; !ok {
		s.sendErrorLocked(c, seq, errBadPixmap, pid, 0, 0)
		return
	}
	delete(s.pixmaps, pid)
}

// drawTarget describes where drawing lands and how it is clipped.
type drawTarget struct {
	surf     *surface
	window   *window // non-nil when drawing to a window
	clips    []rect
	depth    byte
	dirtyBox rect
}

func (s *Server) beginDrawLocked(id uint32, g *gc) (*drawTarget, bool) {
	var target drawTarget
	if w, ok := s.windows[id]; ok {
		if w.class != 1 || w.surf == nil {
			return nil, false
		}
		target = drawTarget{surf: w.surf, window: w, depth: w.depth}
		target.clips = []rect{{0, 0, w.width, w.height}}
		if g != nil && g.subwindowMode == 0 {
			for _, child := range w.children {
				if child.mapped && s.viewableLocked(child) && child.class == 1 {
					cr := rect{child.x, child.y, child.width + 2*child.borderWidth, child.height + 2*child.borderWidth}
					target.clips = subtractRect(target.clips, cr)
				}
			}
		}
	} else if p, ok := s.pixmaps[id]; ok {
		target = drawTarget{surf: p.surf, depth: p.depth}
		target.clips = []rect{{0, 0, p.surf.w, p.surf.h}}
	} else {
		return nil, false
	}
	if g != nil {
		if g.clipMask != 0 {
			if mask, ok := s.pixmaps[g.clipMask]; ok {
				target.clips = s.intersectBitmapClip(target.clips, mask, g.clipX, g.clipY)
			}
		}
		if g.useClipRects {
			target.clips = intersectTranslatedRectLists(target.clips, g.clipRects, g.clipX, g.clipY)
		}
	}
	return &target, true
}

func (s *Server) intersectBitmapClip(clips []rect, mask *pixmap, xoff, yoff int) []rect {
	if mask == nil || mask.surf == nil {
		return clips
	}
	var out []rect
	for _, c := range clips {
		// Walk rows; emit runs of set mask pixels.
		for y := c.Y; y < c.Y+c.H; y++ {
			runStart := -1
			for x := c.X; x < c.X+c.W; x++ {
				mx, my := x-xoff, y-yoff
				set := false
				if mx >= 0 && my >= 0 && mx < mask.surf.w && my < mask.surf.h {
					set = mask.surf.pix[my*mask.surf.w+mx]&0xffffff != 0
				}
				if set && runStart < 0 {
					runStart = x
				}
				if (!set || x == c.X+c.W-1) && runStart >= 0 {
					end := x
					if set && x == c.X+c.W-1 {
						end = x + 1
					}
					out = append(out, rect{runStart, y, end - runStart, 1})
					runStart = -1
				}
			}
		}
	}
	return out
}

func intersectRectLists(a, b []rect) []rect {
	return intersectTranslatedRectLists(a, b, 0, 0)
}

// intersectTranslatedRectLists intersects a with b after translating every
// rectangle of b by (ox, oy), as clip rectangles are stored relative to the
// clip origin.
func intersectTranslatedRectLists(a, b []rect, ox, oy int) []rect {
	var out []rect
	for _, ra := range a {
		for _, rb := range b {
			if r := ra.intersect(rect{rb.X + ox, rb.Y + oy, rb.W, rb.H}); !r.empty() {
				out = append(out, r)
			}
		}
	}
	return out
}

func subtractRect(clips []rect, cut rect) []rect {
	if cut.empty() {
		return clips
	}
	var out []rect
	for _, c := range clips {
		if c.intersect(cut).empty() {
			out = append(out, c)
			continue
		}
		if cut.Y > c.Y {
			out = append(out, rect{c.X, c.Y, c.W, cut.Y - c.Y})
		}
		bottom := c.Y + c.H
		if cut.Y+cut.H < bottom {
			out = append(out, rect{c.X, cut.Y + cut.H, c.W, bottom - (cut.Y + cut.H)})
		}
		midTop, midBottom := max(c.Y, cut.Y), min(c.Y+c.H, cut.Y+cut.H)
		if midBottom > midTop {
			if cut.X > c.X {
				out = append(out, rect{c.X, midTop, cut.X - c.X, midBottom - midTop})
			}
			right := c.X + c.W
			if cut.X+cut.W < right {
				out = append(out, rect{cut.X + cut.W, midTop, right - (cut.X + cut.W), midBottom - midTop})
			}
		}
	}
	return out
}

func (t *drawTarget) markRect(r rect) {
	t.dirtyBox = t.dirtyBox.union(r)
}

func (s *Server) endDrawLocked(t *drawTarget) {
	if t.window != nil && !t.dirtyBox.empty() {
		s.markWindowDirtyLocked(t.window, t.dirtyBox)
	}
}

func ropValue(fn byte, src, dst uint32) uint32 {
	switch fn & 0x0f {
	case 0:
		return 0
	case 1:
		return src & dst
	case 2:
		return src & ^dst
	case 3:
		return src
	case 4:
		return ^src & dst
	case 5:
		return dst
	case 6:
		return src ^ dst
	case 7:
		return src | dst
	case 8:
		return ^(src | dst)
	case 9:
		return ^(src ^ dst)
	case 10:
		return ^dst
	case 11:
		return src | ^dst
	case 12:
		return ^src
	case 13:
		return ^src | dst
	case 14:
		return ^(src & dst)
	default:
		return ^uint32(0)
	}
}

// gcColor converts a GC pixel value to the internal premultiplied color.
func gcColor(value uint32, depth byte) uint32 {
	if depth == 32 {
		// Depth-32 pixels are already premultiplied ARGB32, as RENDER and
		// Cairo expect, and are stored as sent.
		return value
	}
	return 0xff000000 | (value & 0xffffff)
}

// applyPixel applies the GC's function, plane mask and alpha rule.
func applyPixel(g *gc, src, dst uint32, opaque bool, mask uint32) uint32 {
	if mask == 0 {
		mask = g.planeMask
	}
	result := ropValue(g.function, src, dst)
	result = (dst & ^mask) | (result & mask)
	if opaque {
		result |= 0xff000000
	}
	return result
}

// fillRects paints rectangles with the GC's fill style.
func (s *Server) paintRectLocked(t *drawTarget, g *gc, r rect) {
	r = r.intersect(rect{0, 0, t.surf.w, t.surf.h})
	if r.empty() {
		return
	}
	clips := intersectRectLists(t.clips, []rect{r})
	if len(clips) == 0 {
		return
	}
	opaque := t.depth != 32
	src := gcColor(g.foreground, t.depth)
	style := g.fillStyle
	var tile, stipple *surface
	if style != 0 {
		if p, ok := s.pixmaps[g.tile]; ok {
			tile = p.surf
		}
	}
	if style == 2 || style == 3 {
		if p, ok := s.pixmaps[g.stipple]; ok {
			stipple = p.surf
		}
	}
	for _, clip := range clips {
		for y := clip.Y; y < clip.Y+clip.H; y++ {
			row := t.surf.pix[y*t.surf.w : y*t.surf.w+t.surf.w]
			for x := clip.X; x < clip.X+clip.W; x++ {
				pixelSrc := src
				switch style {
				case 0: // Solid
				case 1: // Tiled
					if tile == nil || tile.w == 0 || tile.h == 0 {
						continue
					}
					pixelSrc = tile.pix[mod(y-g.tileY, tile.h)*tile.w+mod(x-g.tileX, tile.w)]
					if opaque {
						pixelSrc |= 0xff000000
					}
				case 2: // FillStippled
					on := false
					if stipple != nil && stipple.w > 0 && stipple.h > 0 {
						on = stipple.pix[mod(y-g.tileY, stipple.h)*stipple.w+mod(x-g.tileX, stipple.w)]&0xffffff != 0
					}
					if !on {
						continue
					}
				case 3: // FillOpaqueStippled
					on := false
					if stipple != nil && stipple.w > 0 && stipple.h > 0 {
						on = stipple.pix[mod(y-g.tileY, stipple.h)*stipple.w+mod(x-g.tileX, stipple.w)]&0xffffff != 0
					}
					if on {
						pixelSrc = src
					} else {
						pixelSrc = gcColor(g.background, t.depth)
					}
				}
				row[x] = applyPixel(g, pixelSrc, row[x], opaque, g.planeMask)
			}
		}
	}
	t.markRect(r)
}

func mod(a, n int) int {
	if n <= 0 {
		return 0
	}
	r := a % n
	if r < 0 {
		r += n
	}
	return r
}

func (s *Server) clearArea(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	x, y := int(r.i16()), int(r.i16())
	w, h := int(r.u16()), int(r.u16())
	if _, ok := s.windows[wid]; !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	wnd := s.windows[wid]
	if w == 0 {
		w = wnd.width - x
	}
	if h == 0 {
		h = wnd.height - y
	}
	rr := rect{x, y, w, h}.intersect(rect{0, 0, wnd.width, wnd.height})
	if rr.empty() {
		return
	}
	s.fillWindowBackgroundLocked(wnd, rr)
	s.markWindowDirtyLocked(wnd, rr)
	if c.dataByte != 0 {
		s.sendExposeLocked(wnd, rr)
	}
}

func (s *Server) polyFillRectangle(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	for r.remaining() >= 8 {
		x, y := int(r.i16()), int(r.i16())
		w, h := int(r.u16()), int(r.u16())
		s.paintRectLocked(t, g, rect{x, y, w, h})
	}
	s.endDrawLocked(t)
}

func (s *Server) polyPoint(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	relative := c.dataByte == 1
	var px, py int
	for r.remaining() >= 4 {
		x, y := int(r.i16()), int(r.i16())
		if relative {
			x += px
			y += py
		}
		px, py = x, y
		s.paintPointLocked(t, g, x, y)
	}
	s.endDrawLocked(t)
}

func (s *Server) paintPointLocked(t *drawTarget, g *gc, x, y int) {
	s.paintRectLocked(t, g, rect{x, y, 1, 1})
}

func (s *Server) polyLine(c *client, seq uint16, r *requestReader) {
	s.polyLineCommon(c, seq, r, true)
}

func (s *Server) polySegment(c *client, seq uint16, r *requestReader) {
	s.polyLineCommon(c, seq, r, false)
}

func (s *Server) polyLineCommon(c *client, seq uint16, r *requestReader, poly bool) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	type pt struct{ x, y int }
	var prev pt
	first := true
	if poly {
		for r.remaining() >= 4 {
			p := pt{int(r.i16()), int(r.i16())}
			if first {
				prev, first = p, false
				continue
			}
			s.paintLineLocked(t, g, prev.x, prev.y, p.x, p.y)
			prev = p
		}
	} else {
		for r.remaining() >= 8 {
			x1, y1 := int(r.i16()), int(r.i16())
			x2, y2 := int(r.i16()), int(r.i16())
			s.paintLineLocked(t, g, x1, y1, x2, y2)
		}
	}
	s.endDrawLocked(t)
}

func (s *Server) paintLineLocked(t *drawTarget, g *gc, x1, y1, x2, y2 int) {
	width := max(g.lineWidth, 1)
	dx, dy := absInt(x2-x1), absInt(y2-y1)
	sx, sy := 1, 1
	if x1 > x2 {
		sx = -1
	}
	if y1 > y2 {
		sy = -1
	}
	err := dx - dy
	x, y := x1, y1
	for {
		s.paintRectLocked(t, g, rect{x - (width-1)/2, y - (width-1)/2, width, width})
		if x == x2 && y == y2 {
			break
		}
		e2 := 2 * err
		if e2 > -dy {
			err -= dy
			x += sx
		}
		if e2 < dx {
			err += dx
			y += sy
		}
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (s *Server) polyRectangle(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	for r.remaining() >= 8 {
		x, y := int(r.i16()), int(r.i16())
		w, h := int(r.u16()), int(r.u16())
		s.paintLineLocked(t, g, x, y, x+w, y)
		s.paintLineLocked(t, g, x+w, y, x+w, y+h)
		s.paintLineLocked(t, g, x+w, y+h, x, y+h)
		s.paintLineLocked(t, g, x, y+h, x, y)
	}
	s.endDrawLocked(t)
}

func (s *Server) polyArc(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	for r.remaining() >= 12 {
		x, y := int(r.i16()), int(r.i16())
		w, h := int(r.u16()), int(r.u16())
		a1, a2 := int(r.i16()), int(r.i16())
		s.paintArcOutlineLocked(t, g, x, y, w, h, a1, a2)
	}
	s.endDrawLocked(t)
}

func (s *Server) paintArcOutlineLocked(t *drawTarget, g *gc, x, y, w, h, a1, a2 int) {
	if w <= 0 || h <= 0 {
		return
	}
	if a2 < 0 {
		a2 += 360 * 64
	}
	steps := max(int(math.Abs(float64(a2/64))), 8)
	cx, cy := float64(x)+float64(w)/2, float64(y)+float64(h)/2
	rx, ry := float64(w)/2, float64(h)/2
	var prevX, prevY int
	for i := 0; i <= steps; i++ {
		angle := float64(a1+a2*i/steps) * math.Pi / (180 * 64)
		px := cx + rx*math.Cos(angle)
		py := cy - ry*math.Sin(angle)
		ix, iy := int(math.Round(px)), int(math.Round(py))
		if i > 0 {
			s.paintLineLocked(t, g, prevX, prevY, ix, iy)
		}
		prevX, prevY = ix, iy
	}
}

func (s *Server) polyFillArc(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	for r.remaining() >= 12 {
		x, y := int(r.i16()), int(r.i16())
		w, h := int(r.u16()), int(r.u16())
		a1, a2 := int(r.i16()), int(r.i16())
		s.paintFilledArcLocked(t, g, x, y, w, h, a1, a2)
	}
	s.endDrawLocked(t)
}

func (s *Server) paintFilledArcLocked(t *drawTarget, g *gc, x, y, w, h, a1, a2 int) {
	if w <= 0 || h <= 0 {
		return
	}
	cx, cy := float64(x)+float64(w)/2, float64(y)+float64(h)/2
	rx, ry := float64(w)/2, float64(h)/2
	for py := y; py < y+h; py++ {
		for px := x; px < x+w; px++ {
			dx := (float64(px) + 0.5 - cx) / rx
			dy := (float64(py) + 0.5 - cy) / ry
			if dx*dx+dy*dy > 1 {
				continue
			}
			if g.arcMode == 1 { // Chord
				if !angleInArc(math.Atan2(-dy, dx), a1, a2) {
					continue
				}
			} else if g.arcMode == 2 { // PieSlice
				if !angleInArc(math.Atan2(-dy, dx), a1, a2) {
					continue
				}
			}
			s.paintPointLocked(t, g, px, py)
		}
	}
}

func angleInArc(angle float64, a1, a2 int) bool {
	if a2 < 0 {
		a2 += 360 * 64
	}
	deg := angle * 180 / math.Pi
	start := float64(a1) / 64
	sweep := float64(a2) / 64
	d := math.Mod(deg-start, 360)
	if d < 0 {
		d += 360
	}
	return d <= sweep
}

func (s *Server) fillPoly(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	gcid := r.u32()
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	r.u8() // shape
	coordMode := r.u8()
	r.u16()
	type pt struct{ x, y int }
	var pts []pt
	minY, maxY := math.MaxInt32, math.MinInt32
	var px, py int
	for r.remaining() >= 4 {
		p := pt{int(r.i16()), int(r.i16())}
		if coordMode == 1 {
			p.x += px
			p.y += py
		}
		px, py = p.x, p.y
		pts = append(pts, p)
		minY = min(minY, p.y)
		maxY = max(maxY, p.y)
	}
	if len(pts) < 3 {
		s.endDrawLocked(t)
		return
	}
	for y := minY; y <= maxY; y++ {
		var xs []int
		for i := range pts {
			a, b := pts[i], pts[(i+1)%len(pts)]
			if (a.y <= y && b.y > y) || (b.y <= y && a.y > y) {
				num := (y - a.y) * (b.x - a.x)
				den := b.y - a.y
				xs = append(xs, a.x+num/den)
			}
		}
		sortInts(xs)
		for i := 0; i+1 < len(xs); i += 2 {
			s.paintRectLocked(t, g, rect{xs[i], y, xs[i+1] - xs[i] + 1, 1})
		}
	}
	s.endDrawLocked(t)
}

func sortInts(a []int) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

func (s *Server) copyArea(c *client, seq uint16, r *requestReader) {
	srcID := r.u32()
	dstID := r.u32()
	gcid := r.u32()
	srcX, srcY := int(r.i16()), int(r.i16())
	dstX, dstY := int(r.i16()), int(r.i16())
	width, height := int(r.u16()), int(r.u16())
	s.copyAreaCommon(c, seq, srcID, dstID, gcid, srcX, srcY, dstX, dstY, width, height, 0, false)
}

func (s *Server) copyPlane(c *client, seq uint16, r *requestReader) {
	srcID := r.u32()
	dstID := r.u32()
	gcid := r.u32()
	srcX, srcY := int(r.i16()), int(r.i16())
	dstX, dstY := int(r.i16()), int(r.i16())
	width, height := int(r.u16()), int(r.u16())
	plane := r.u32()
	// CopyPlane selects exactly one bit plane of the source, whatever its
	// depth; a plane that is not a single bit is BadValue.
	if plane == 0 || plane&(plane-1) != 0 {
		s.sendErrorLocked(c, seq, errBadValue, plane, 0, 0)
		return
	}
	s.copyAreaCommon(c, seq, srcID, dstID, gcid, srcX, srcY, dstX, dstY, width, height, plane, true)
}

func (s *Server) copyAreaCommon(c *client, seq uint16, srcID, dstID, gcid uint32, srcX, srcY, dstX, dstY, width, height int, plane uint32, planeCopy bool) {
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	srcT, ok := s.beginDrawLocked(srcID, nil)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, srcID, 0, 0)
		return
	}
	dstT, ok := s.beginDrawLocked(dstID, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, dstID, 0, 0)
		return
	}
	// CopyArea requires matching depths; CopyPlane converts the selected
	// plane to the GC's foreground and background colors at any depth.
	if !planeCopy && srcT.depth != dstT.depth {
		s.sendErrorLocked(c, seq, errBadMatch, 0, 0, 0)
		return
	}
	majorOpcode := byte(opCopyArea)
	if planeCopy {
		majorOpcode = opCopyPlane
	}
	if width <= 0 || height <= 0 {
		if g.graphicsExposures {
			s.sendNoExposeLocked(c, seq, dstID, majorOpcode)
		}
		return
	}
	if !surfaceSizeOK(width, height) {
		return
	}
	hasDstBg := false
	if dstT.window != nil {
		_, _, _, _, hasDstBg = s.resolveWindowBackgroundLocked(dstT.window)
	}
	srcBounds := rect{0, 0, srcT.surf.w, srcT.surf.h}
	var missingDst []rect
	if g.graphicsExposures || hasDstBg {
		srcReq := rect{srcX, srcY, width, height}
		for _, m := range subtractRect([]rect{srcReq}, srcBounds) {
			dr := rect{dstX + (m.X - srcX), dstY + (m.Y - srcY), m.W, m.H}
			missingDst = append(missingDst, intersectRectLists(dstT.clips, []rect{dr})...)
		}
	}
	// Take a copy of the source rectangle so overlapping copies are correct.
	tmp := newSurface(width, height, 0)
	for y := 0; y < height; y++ {
		sy := srcY + y
		if sy < 0 || sy >= srcT.surf.h {
			continue
		}
		for x := 0; x < width; x++ {
			sx := srcX + x
			if sx < 0 || sx >= srcT.surf.w {
				continue
			}
			tmp.pix[y*width+x] = srcT.surf.at(sx, sy)
		}
	}
	opaque := dstT.depth != 32
	for y := 0; y < height; y++ {
		srcPY := srcY + y
		if srcPY < 0 || srcPY >= srcT.surf.h {
			continue
		}
		for x := 0; x < width; x++ {
			srcPX := srcX + x
			if srcPX < 0 || srcPX >= srcT.surf.w {
				continue
			}
			sx, sy := dstX+x, dstY+y
			var srcPixel uint32
			if !planeCopy {
				srcPixel = tmp.pix[y*width+x]
			} else {
				bit := (tmp.pix[y*width+x] & plane) != 0
				if bit {
					srcPixel = gcColor(g.foreground, dstT.depth)
				} else {
					srcPixel = gcColor(g.background, dstT.depth)
				}
			}
			inClip := false
			for _, clip := range dstT.clips {
				if sx >= clip.X && sy >= clip.Y && sx < clip.X+clip.W && sy < clip.Y+clip.H {
					inClip = true
					break
				}
			}
			if !inClip {
				continue
			}
			dstT.surf.set(sx, sy, applyPixel(g, srcPixel, dstT.surf.at(sx, sy), opaque, g.planeMask))
		}
	}
	if hasDstBg {
		for _, dr := range missingDst {
			s.fillWindowBackgroundLocked(dstT.window, dr)
		}
	}
	dstT.markRect(rect{dstX, dstY, width, height})
	if g.graphicsExposures {
		if len(missingDst) > 0 {
			s.sendGraphicsExposeLocked(c, seq, dstID, majorOpcode, missingDst)
		} else {
			s.sendNoExposeLocked(c, seq, dstID, majorOpcode)
		}
	}
	s.endDrawLocked(dstT)
}

func (s *Server) sendGraphicsExposeLocked(c *client, seq uint16, drawable uint32, majorOpcode byte, rects []rect) {
	if c == nil {
		return
	}
	for i, r := range rects {
		ev := eventPacket(c.order, evGraphicsExpose, seq)
		c.order.PutUint32(ev[4:], drawable)
		c.order.PutUint16(ev[8:], uint16(r.X))
		c.order.PutUint16(ev[10:], uint16(r.Y))
		c.order.PutUint16(ev[12:], uint16(r.W))
		c.order.PutUint16(ev[14:], uint16(r.H))
		c.order.PutUint16(ev[16:], 0)
		c.order.PutUint16(ev[18:], uint16(len(rects)-1-i))
		ev[20] = majorOpcode
		c.send(ev)
	}
}

func (s *Server) sendNoExposeLocked(c *client, seq uint16, drawable uint32, majorOpcode byte) {
	if c == nil {
		return
	}
	ev := eventPacket(c.order, evNoExpose, seq)
	c.order.PutUint32(ev[4:], drawable)
	c.order.PutUint16(ev[8:], 0)
	ev[10] = majorOpcode
	c.send(ev)
}

func (s *Server) putImage(c *client, seq uint16, r *requestReader) {
	format := c.dataByte
	drawable := r.u32()
	gcid := r.u32()
	width, height := int(r.u16()), int(r.u16())
	dstX, dstY := int(r.i16()), int(r.i16())
	leftPad := int(r.u8())
	depth := r.u8()
	r.u16()
	_ = depth
	if !surfaceSizeOK(width, height) {
		s.sendErrorLocked(c, seq, errBadValue, 0, 0, 0)
		return
	}
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	data := r.data[r.pos:]
	switch format {
	case 2: // ZPixmap
		var rowBytes int
		switch {
		case t.depth <= 1:
			rowBytes = (width + 7) / 8
		case t.depth <= 4:
			rowBytes = (width + 1) / 2
		case t.depth <= 8:
			rowBytes = width
		case t.depth <= 16:
			rowBytes = width * 2
		default:
			rowBytes = width * 4
		}
		for y := 0; y < height; y++ {
			if (y+1)*rowBytes > len(data) {
				break
			}
			row := data[y*rowBytes : (y+1)*rowBytes]
			for x := 0; x < width; x++ {
				var value uint32
				switch {
				case t.depth <= 1:
					value = uint32((row[x/8] >> uint(x%8)) & 1)
				case t.depth <= 4:
					if x%2 == 0 {
						value = uint32(row[x/2] & 0x0f)
					} else {
						value = uint32(row[x/2] >> 4)
					}
				case t.depth <= 8:
					value = uint32(row[x])
				case t.depth <= 16:
					value = uint32(c.order.Uint16(row[x*2:]))
				default:
					value = c.order.Uint32(row[x*4:])
				}
				src := gcColor(value, t.depth)
				s.setPixelClipped(t, g, dstX+x, dstY+y, src, t.depth != 32)
			}
		}
		t.markRect(rect{dstX, dstY, width, height})
	case 0, 1: // Bitmap / XYPixmap (one bit per pixel per plane)
		// The connection setup advertises a 32-bit bitmap scanline pad, so
		// each scanline is padded to a 4-byte boundary after leftPad bits.
		rowBytes := pad4((leftPad + width + 7) / 8)
		for y := 0; y < height; y++ {
			if (y+1)*rowBytes > len(data) {
				break
			}
			row := data[y*rowBytes : (y+1)*rowBytes]
			for x := 0; x < width; x++ {
				bitIndex := leftPad + x
				bit := (row[bitIndex/8] >> uint(bitIndex%8)) & 1
				src := gcColor(g.background, t.depth)
				if bit != 0 {
					src = gcColor(g.foreground, t.depth)
				}
				s.setPixelClipped(t, g, dstX+x, dstY+y, src, t.depth != 32)
			}
		}
		t.markRect(rect{dstX, dstY, width, height})
	}
	s.endDrawLocked(t)
}

func (s *Server) setPixelClipped(t *drawTarget, g *gc, x, y int, src uint32, opaque bool) {
	if x < 0 || y < 0 || x >= t.surf.w || y >= t.surf.h {
		return
	}
	for _, clip := range t.clips {
		if x >= clip.X && y >= clip.Y && x < clip.X+clip.W && y < clip.Y+clip.H {
			t.surf.pix[y*t.surf.w+x] = applyPixel(g, src, t.surf.pix[y*t.surf.w+x], opaque, g.planeMask)
			return
		}
	}
}

func (s *Server) getImage(c *client, seq uint16, r *requestReader) {
	format := c.dataByte
	drawable := r.u32()
	x, y := int(r.i16()), int(r.i16())
	width, height := int(r.u16()), int(r.u16())
	planeMask := r.u32()
	t, ok := s.beginDrawLocked(drawable, nil)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	if format != 2 || !surfaceSizeOK(width, height) {
		s.sendErrorLocked(c, seq, errBadValue, uint32(format), 0, 0)
		return
	}
	bpp := 32
	switch {
	case t.depth <= 1:
		bpp = 1
	case t.depth <= 4:
		bpp = 4
	case t.depth <= 8:
		bpp = 8
	case t.depth <= 16:
		bpp = 16
	}
	rowBytes := ((width*bpp + 31) / 32) * 4
	dataLen := rowBytes * height
	rep := newReply(c.order, dataLen)
	rep.setType(1)
	rep.setData(t.depth)
	rep.setU32(8, rootVisualID)
	out := rep.buf[32:]
	for py := 0; py < height; py++ {
		row := out[py*rowBytes : (py+1)*rowBytes]
		for px := 0; px < width; px++ {
			pixel := t.surf.at(x+px, y+py)
			red, green, blue := (pixel>>16)&0xff, (pixel>>8)&0xff, pixel&0xff
			if p := planeMask; p != 0 && p != 0xffffffff {
				red &= p & 0xff
				green &= (p >> 8) & 0xff
				blue &= (p >> 16) & 0xff
			}
			switch bpp {
			case 1:
				if pixel != 0 {
					row[px/8] |= 1 << uint(px%8)
				}
			case 4:
				v := uint8(pixel&0x0f) & 0x0f
				if px%2 == 0 {
					row[px/2] |= v
				} else {
					row[px/2] |= v << 4
				}
			case 8:
				row[px] = byte(pixel & 0xff)
			case 16:
				value := uint16(((red >> 3) << 11) | ((green >> 2) << 5) | (blue >> 3))
				c.order.PutUint16(row[px*2:], value)
			default:
				var value uint32
				if t.depth == 32 {
					value = pixel
				} else {
					value = uint32(red)<<16 | uint32(green)<<8 | uint32(blue)
				}
				c.order.PutUint32(row[px*4:], value)
			}
		}
	}
	s.reply(c, seq, rep)
}

// ---- Fonts and text ----

type glyph struct {
	width  int
	height int
	bitmap []byte // width*height coverage 0..255
}

type font struct {
	id      uint32
	client  *client
	name    string
	ascent  int
	descent int
	height  int
	width   int
	glyphs  map[rune]*glyph
}

var builtinFont = buildBuiltinFont()

func buildBuiltinFont() *font {
	face := basicfont.Face7x13
	f := &font{name: "fixed", ascent: face.Ascent, descent: face.Descent, height: face.Height, width: face.Advance, glyphs: map[rune]*glyph{}}
	for r := rune(0x20); r <= 0x7e; r++ {
		f.glyphs[r] = buildGlyph(face, r)
	}
	f.glyphs[0xfffd] = buildGlyph(face, 0xfffd)
	return f
}

func buildGlyph(face *basicfont.Face, r rune) *glyph {
	dr, mask, maskp, advance, ok := face.Glyph(fixed.Point26_6{}, r)
	if !ok || dr.Empty() {
		w := int(advance / 64)
		if w <= 0 {
			w = face.Advance
		}
		return &glyph{width: w, height: face.Height}
	}
	w := int(advance / 64)
	if w <= 0 {
		w = face.Advance
	}
	height := face.Height
	g := &glyph{width: w, height: height, bitmap: make([]byte, w*height)}
	for y := dr.Min.Y; y < dr.Max.Y; y++ {
		for x := dr.Min.X; x < dr.Max.X; x++ {
			_, _, _, a := mask.At(maskp.X+x-dr.Min.X, maskp.Y+y-dr.Min.Y).RGBA()
			if a == 0 {
				continue
			}
			gx, gy := x, y+face.Ascent
			if gx < 0 || gy < 0 || gx >= w || gy >= height {
				continue
			}
			g.bitmap[gy*w+gx] = byte(a >> 8)
		}
	}
	return g
}

func (s *Server) openFont(c *client, seq uint16, r *requestReader) {
	fid := r.u32()
	nameLen := int(r.u16())
	r.u16()
	name := string(r.take(nameLen))
	if fid == 0 || !c.owns(fid) {
		s.sendErrorLocked(c, seq, errBadIDChoice, fid, 0, 0)
		return
	}
	if nameLen == 0 {
		s.sendErrorLocked(c, seq, errBadName, 0, 0, 0)
		return
	}
	f := *builtinFont
	f.id, f.client, f.name = fid, c, name
	s.fonts[fid] = &f
}

func (s *Server) closeFont(c *client, seq uint16, r *requestReader) {
	fid := r.u32()
	if _, ok := s.fonts[fid]; !ok {
		s.sendErrorLocked(c, seq, errBadFont, fid, 0, 0)
		return
	}
	delete(s.fonts, fid)
}

func (s *Server) fontForLocked(id uint32) *font {
	if f, ok := s.fonts[id]; ok {
		return f
	}
	if g, ok := s.gcs[id]; ok {
		if f, ok := s.fonts[g.font]; ok {
			return f
		}
	}
	return nil
}

func writeCharInfo(rep *replyWriter, off int, width, ascent, descent int) {
	rep.setU16(off, 0)
	rep.setU16(off+2, uint16(width-1))
	rep.setU16(off+4, uint16(width))
	rep.setU16(off+6, uint16(ascent))
	rep.setU16(off+8, uint16(descent))
	rep.setU16(off+10, 0)
}

func (s *Server) writeFontReply(c *client, nameLength byte, f *font, charInfos int, trailing []byte) *replyWriter {
	rep := newReply(c.order, 28+charInfos*12+len(trailing))
	rep.setType(1)
	rep.setData(nameLength)
	writeCharInfo(rep, 8, f.width, f.ascent, f.descent)
	writeCharInfo(rep, 24, f.width, f.ascent, f.descent)
	rep.setU16(40, 0x20) // min-char-or-byte2
	rep.setU16(42, 0x7e) // max-char-or-byte2
	rep.setU16(44, 0x20) // default-char
	rep.setU16(46, 0)    // properties-len
	rep.setU8(48, 0)     // draw-direction LeftToRight
	rep.setU8(49, 0)     // min-byte1
	rep.setU8(50, 0)     // max-byte1
	rep.setU8(51, 1)     // all-chars-exist
	rep.setU16(52, uint16(f.ascent))
	rep.setU16(54, uint16(f.descent))
	rep.setU32(56, uint32(charInfos))
	copy(rep.buf[60:], trailing)
	for i := 0; i < charInfos; i++ {
		writeCharInfo(rep, 60+i*12, f.width, f.ascent, f.descent)
	}
	return rep
}

func (s *Server) queryFont(c *client, seq uint16, r *requestReader) {
	fid := r.u32()
	f := s.fontForLocked(fid)
	if f == nil {
		s.sendErrorLocked(c, seq, errBadFont, fid, 0, 0)
		return
	}
	rep := s.writeFontReply(c, 0, f, 95, nil)
	s.reply(c, seq, rep)
}

func (s *Server) queryTextExtents(c *client, seq uint16, r *requestReader) {
	fid := r.u32()
	f := s.fontForLocked(fid)
	if f == nil {
		s.sendErrorLocked(c, seq, errBadFont, fid, 0, 0)
		return
	}
	remaining := r.remaining()
	if c.dataByte != 0 {
		remaining -= 2
	}
	count := max(remaining, 0) / 2
	width := count * f.width
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(0)
	rep.setU16(8, uint16(f.ascent))
	rep.setU16(10, uint16(f.descent))
	rep.setU16(12, uint16(f.ascent))
	rep.setU16(14, uint16(f.descent))
	rep.setU32(16, uint32(width<<6)) // overall width
	rep.setU32(20, 0)                // overall left
	rep.setU32(24, uint32(width<<6)) // overall right
	s.reply(c, seq, rep)
}

func (s *Server) listFonts(c *client, seq uint16, r *requestReader) {
	// maxNames u16, patternLen u16, pattern.
	_ = r.u16()
	_ = r.u16()
	name := "fixed"
	encoded := make([]byte, pad4(1+len(name)))
	encoded[0] = byte(len(name))
	copy(encoded[1:], name)
	rep := newReply(c.order, len(encoded))
	rep.setType(1)
	rep.setU16(8, 1)
	copy(rep.extra(), encoded)
	s.reply(c, seq, rep)
}

func (s *Server) listFontsWithInfo(c *client, seq uint16, r *requestReader) {
	_ = r.u16() // maxNames
	nameLen := int(r.u16())
	r.take(nameLen)
	f := builtinFont
	name := f.name
	rep := s.writeFontReply(c, byte(len(name)), f, 0, []byte(name))
	// ListFontsWithInfo uses the last CARD32 for the number of remaining
	// replies rather than a char-info count.
	rep.setU32(56, 0)
	s.reply(c, seq, rep)
	// Terminating reply with name length zero.
	end := s.writeFontReply(c, 0, f, 0, nil)
	end.setU32(56, 0)
	s.reply(c, seq, end)
}

func (s *Server) drawStringLocked(t *drawTarget, g *gc, x, y int, text []rune, f *font, paintBackground bool) {
	if f == nil {
		return
	}
	opaque := t.depth != 32
	fg := gcColor(g.foreground, t.depth)
	if paintBackground && g.fillStyle != 3 {
		s.paintRectLocked(t, g, rect{x, y - f.ascent, len(text) * f.width, f.height})
	}
	penX := x
	for _, ch := range text {
		gl := f.glyphs[ch]
		if gl == nil {
			gl = f.glyphs[0xfffd]
		}
		if gl == nil {
			penX += f.width
			continue
		}
		for gy := 0; gy < gl.height; gy++ {
			for gx := 0; gx < gl.width; gx++ {
				coverage := gl.bitmap[gy*gl.width+gx]
				dx, dy := penX+gx, y-f.ascent+gy
				if coverage == 0 {
					continue
				}
				s.setPixelClipped(t, g, dx, dy, fg, opaque)
			}
		}
		penX += gl.width
		t.markRect(rect{penX - gl.width, y - f.ascent, gl.width, gl.height})
	}
}

func (s *Server) imageText8(c *client, seq uint16, r *requestReader) {
	length := int(c.dataByte)
	drawable := r.u32()
	gcid := r.u32()
	x, y := int(r.i16()), int(r.i16())
	text := r.take(length)
	s.drawTextRequest(c, seq, drawable, gcid, x, y, []rune(string(text)), true)
}

func (s *Server) imageText16(c *client, seq uint16, r *requestReader) {
	length := int(c.dataByte)
	drawable := r.u32()
	gcid := r.u32()
	x, y := int(r.i16()), int(r.i16())
	raw := r.take(length * 2)
	chars := make([]rune, 0, length)
	for i := 0; i+1 < len(raw); i += 2 {
		chars = append(chars, rune(c.order.Uint16(raw[i:])))
	}
	s.drawTextRequest(c, seq, drawable, gcid, x, y, chars, true)
}

func (s *Server) drawTextRequest(c *client, seq uint16, drawable, gcid uint32, x, y int, chars []rune, paintBackground bool) {
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	f := s.fonts[g.font]
	if f == nil {
		f = builtinFont
	}
	s.drawStringLocked(t, g, x, y, chars, f, paintBackground)
	s.endDrawLocked(t)
}

func (s *Server) polyText8(c *client, seq uint16, r *requestReader) {
	s.polyTextCommon(c, seq, r, 8)
}

func (s *Server) polyText16(c *client, seq uint16, r *requestReader) {
	s.polyTextCommon(c, seq, r, 16)
}

func (s *Server) polyTextCommon(c *client, seq uint16, r *requestReader, size int) {
	drawable := r.u32()
	gcid := r.u32()
	x, y := int(r.i16()), int(r.i16())
	g, ok := s.gcs[gcid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadGContext, gcid, 0, 0)
		return
	}
	t, ok := s.beginDrawLocked(drawable, g)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
		return
	}
	f := s.fonts[g.font]
	if f == nil {
		f = builtinFont
	}
	penX := x
	for r.remaining() > 0 {
		length := int(r.u8())
		delta := int(int8(r.u8()))
		penX += delta
		if length == 255 { // font change
			fontID := r.u32()
			if nf := s.fonts[fontID]; nf != nil {
				f = nf
			}
			r.take(2)
			continue
		}
		if length == 0 {
			continue
		}
		pad := (4 - (length*size/8+2)%4) % 4
		if size == 8 {
			text := r.take(length)
			chars := make([]rune, len(text))
			for i, b := range text {
				chars[i] = rune(b)
			}
			s.drawStringLocked(t, g, penX, y, chars, f, false)
			penX += len(chars) * f.width
		} else {
			raw := r.take(length * 2)
			chars := make([]rune, 0, length)
			for i := 0; i+1 < len(raw); i += 2 {
				chars = append(chars, rune(c.order.Uint16(raw[i:])))
			}
			s.drawStringLocked(t, g, penX, y, chars, f, false)
			penX += len(chars) * f.width
		}
		if pad > 0 {
			r.take(pad)
		}
	}
	s.endDrawLocked(t)
}

// ---- Colormaps, colors, cursors, miscellaneous replies ----

type colormap struct {
	id     uint32
	client *client
}

type cursor struct {
	id     uint32
	client *client
}

func (s *Server) createColormap(c *client, seq uint16, r *requestReader) {
	cmapID := r.u32()
	wid := r.u32()
	r.u32() // visual
	if _, ok := s.windows[wid]; !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	if cmapID == 0 || !c.owns(cmapID) {
		s.sendErrorLocked(c, seq, errBadIDChoice, cmapID, 0, 0)
		return
	}
	s.colormaps[cmapID] = &colormap{id: cmapID, client: c}
}

func (s *Server) freeColormap(c *client, seq uint16, r *requestReader) {
	id := r.u32()
	if _, ok := s.colormaps[id]; !ok {
		// Default colormap and unknown ones are ignored by many clients.
		return
	}
	delete(s.colormaps, id)
}

func (s *Server) listInstalledColormaps(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	if _, ok := s.windows[wid]; !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	rep := newReply(c.order, 4)
	rep.setType(1)
	rep.setU16(8, 1)
	rep.setU32(4, 1)
	c.order.PutUint32(rep.extra(), defaultColormapID)
	s.reply(c, seq, rep)
}

func rgbFromPixel(pixel uint32) (r, g, b uint16) {
	return uint16((pixel>>16)&0xff) * 257, uint16((pixel>>8)&0xff) * 257, uint16(pixel&0xff) * 257
}

func (s *Server) allocColor(c *client, seq uint16, r *requestReader) {
	_ = r.u32() // colormap
	red, green, blue := r.u16(), r.u16(), r.u16()
	r.u16()
	pixel := uint32(red>>8)<<16 | uint32(green>>8)<<8 | uint32(blue>>8)
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU16(8, red)
	rep.setU16(10, green)
	rep.setU16(12, blue)
	rep.setU32(16, pixel)
	s.reply(c, seq, rep)
}

func (s *Server) allocNamedColor(c *client, seq uint16, r *requestReader) {
	_ = r.u32() // colormap
	nameLen := int(r.u16())
	r.u16()
	name := string(r.take(nameLen))
	pixel, ok := parseColorName(name)
	if !ok {
		s.sendErrorLocked(c, seq, errBadName, 0, 0, 0)
		return
	}
	red, green, blue := rgbFromPixel(pixel)
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU32(8, pixel)
	rep.setU16(12, red)
	rep.setU16(14, green)
	rep.setU16(16, blue)
	rep.setU16(18, red)
	rep.setU16(20, green)
	rep.setU16(22, blue)
	s.reply(c, seq, rep)
}

func (s *Server) lookupColor(c *client, seq uint16, r *requestReader) {
	_ = r.u32()
	nameLen := int(r.u16())
	r.u16()
	name := string(r.take(nameLen))
	pixel, ok := parseColorName(name)
	if !ok {
		s.sendErrorLocked(c, seq, errBadName, 0, 0, 0)
		return
	}
	red, green, blue := rgbFromPixel(pixel)
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU16(8, red)
	rep.setU16(10, green)
	rep.setU16(12, blue)
	rep.setU16(14, red)
	rep.setU16(16, green)
	rep.setU16(18, blue)
	s.reply(c, seq, rep)
}

func (s *Server) queryColors(c *client, seq uint16, r *requestReader) {
	_ = r.u32()
	var pixels []uint32
	for r.remaining() >= 4 {
		pixels = append(pixels, r.u32())
	}
	rep := newReply(c.order, len(pixels)*8)
	rep.setType(1)
	rep.setU16(8, uint16(len(pixels)))
	rep.setU32(4, uint32(len(pixels)*2))
	data := rep.extra()
	for i, pixel := range pixels {
		red, green, blue := rgbFromPixel(pixel)
		c.order.PutUint16(data[i*8:], red)
		c.order.PutUint16(data[i*8+2:], green)
		c.order.PutUint16(data[i*8+4:], blue)
	}
	s.reply(c, seq, rep)
}

func (s *Server) createCursor(c *client, seq uint16, r *requestReader) {
	cid := r.u32()
	sourceID := r.u32()
	r.u32()
	r.u16()
	r.u16()
	r.u16()
	r.u16()
	if _, ok := s.pixmaps[sourceID]; !ok && sourceID != 0 {
		if _, ok := s.windows[sourceID]; !ok {
			s.sendErrorLocked(c, seq, errBadPixmap, sourceID, 0, 0)
			return
		}
	}
	if cid == 0 || !c.owns(cid) {
		s.sendErrorLocked(c, seq, errBadIDChoice, cid, 0, 0)
		return
	}
	s.cursors[cid] = &cursor{id: cid, client: c}
}

func (s *Server) freeCursor(c *client, seq uint16, r *requestReader) {
	cid := r.u32()
	delete(s.cursors, cid)
}

func (s *Server) createGlyphCursor(c *client, seq uint16, r *requestReader) {
	cid := r.u32()
	if cid == 0 || !c.owns(cid) {
		s.sendErrorLocked(c, seq, errBadIDChoice, cid, 0, 0)
		return
	}
	s.cursors[cid] = &cursor{id: cid, client: c}
}

func (s *Server) recolorCursor(c *client, seq uint16, r *requestReader) {
	r.u32()
}

func (s *Server) queryBestSize(c *client, seq uint16, r *requestReader) {
	drawable := r.u32()
	width, height := int(r.u16()), int(r.u16())
	if _, ok := s.windows[drawable]; !ok {
		if _, ok := s.pixmaps[drawable]; !ok {
			s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
			return
		}
	}
	if width <= 0 {
		width = 1
	}
	if height <= 0 {
		height = 1
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU16(8, uint16(width))
	rep.setU16(10, uint16(height))
	s.reply(c, seq, rep)
}

func (s *Server) colormapExistsLocked(id uint32) bool {
	if id == defaultColormapID {
		return true
	}
	_, ok := s.colormaps[id]
	return ok
}

// allocColorCells and allocColorPlanes answer like Xorg on a TrueColor
// colormap: its cells are read-only, so a valid request fails with BadAlloc.
func (s *Server) allocColorCells(c *client, seq uint16, r *requestReader) {
	cmap := r.u32()
	colors := r.u16()
	r.u16() // planes
	s.allocWritableColorsLocked(c, seq, cmap, colors)
}

func (s *Server) allocColorPlanes(c *client, seq uint16, r *requestReader) {
	cmap := r.u32()
	colors := r.u16()
	s.allocWritableColorsLocked(c, seq, cmap, colors)
}

func (s *Server) allocWritableColorsLocked(c *client, seq uint16, cmap uint32, colors uint16) {
	switch {
	case !s.colormapExistsLocked(cmap):
		s.sendErrorLocked(c, seq, errBadColormap, cmap, 0, 0)
	case colors == 0:
		s.sendErrorLocked(c, seq, errBadValue, 0, 0, 0)
	default:
		s.sendErrorLocked(c, seq, errBadAlloc, 0, 0, 0)
	}
}

// screenSaverSettings holds the SetScreenSaver values; the screen itself
// is never blanked because it is presented in host windows.
type screenSaverSettings struct {
	timeout, interval int16
	preferBlanking    byte
	allowExposures    byte
}

// Xorg defaults: a 10-minute timeout and interval, blanking and exposures
// preferred.
var defaultScreenSaver = screenSaverSettings{timeout: 600, interval: 600, preferBlanking: 1, allowExposures: 1}

const screenSaverDefault = 2 // the Default value of prefer-blanking/allow-exposures

func (s *Server) setScreenSaver(c *client, seq uint16, r *requestReader) {
	timeout, interval := r.i16(), r.i16()
	prefer, allow := r.u8(), r.u8()
	switch {
	case timeout < -1:
		s.sendErrorLocked(c, seq, errBadValue, uint32(uint16(timeout)), 0, 0)
		return
	case interval < -1:
		s.sendErrorLocked(c, seq, errBadValue, uint32(uint16(interval)), 0, 0)
		return
	case prefer > screenSaverDefault:
		s.sendErrorLocked(c, seq, errBadValue, uint32(prefer), 0, 0)
		return
	case allow > screenSaverDefault:
		s.sendErrorLocked(c, seq, errBadValue, uint32(allow), 0, 0)
		return
	}
	next := s.screenSaver
	next.timeout, next.interval = timeout, interval
	if timeout == -1 {
		next.timeout = defaultScreenSaver.timeout
	}
	if interval == -1 {
		next.interval = defaultScreenSaver.interval
	}
	next.preferBlanking, next.allowExposures = prefer, allow
	if prefer == screenSaverDefault {
		next.preferBlanking = defaultScreenSaver.preferBlanking
	}
	if allow == screenSaverDefault {
		next.allowExposures = defaultScreenSaver.allowExposures
	}
	s.screenSaver = next
}

func (s *Server) getScreenSaver(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU16(8, uint16(s.screenSaver.timeout))
	rep.setU16(10, uint16(s.screenSaver.interval))
	rep.setU8(12, s.screenSaver.preferBlanking)
	rep.setU8(13, s.screenSaver.allowExposures)
	s.reply(c, seq, rep)
}

// defaultFontPath names the server's compiled-in fonts, as Xorg does.
var defaultFontPath = []string{"built-ins"}

func (s *Server) setFontPath(c *client, seq uint16, r *requestReader) {
	count := int(r.u16())
	r.u16()
	if count == 0 {
		s.fontPath = defaultFontPath
		return
	}
	path := make([]string, 0, count)
	for i := 0; i < count; i++ {
		if r.remaining() < 1 {
			s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
			return
		}
		n := int(r.u8())
		if r.remaining() < n {
			s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
			return
		}
		path = append(path, string(r.take(n)))
	}
	s.fontPath = path
}

func (s *Server) getFontPath(c *client, seq uint16, r *requestReader) {
	size := 0
	for _, entry := range s.fontPath {
		size += 1 + len(entry)
	}
	rep := newReply(c.order, size)
	rep.setType(1)
	rep.setU32(4, uint32(pad4(size)/4))
	rep.setU16(8, uint16(len(s.fontPath)))
	data := rep.extra()
	pos := 0
	for _, entry := range s.fontPath {
		data[pos] = byte(len(entry))
		pos += 1 + copy(data[pos+1:], entry)
	}
	s.reply(c, seq, rep)
}

// listHosts reports access control as disabled with no host entries: the
// server only accepts connections handed to it by the SSH session.
func (s *Server) listHosts(c *client, seq uint16, r *requestReader) {
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setData(0) // Disabled
	rep.setU16(8, 0)
	s.reply(c, seq, rep)
}
