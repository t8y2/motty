package x11

import (
	"math"
	"sort"
)

type extension struct {
	name       string
	firstEvent byte
	firstError byte
	handle     func(*Server, *client, uint16, *requestReader)
}

func (s *Server) registerExtensions() {
	s.addExtension("BIG-REQUESTS", 0, 0, (*Server).bigReqRequest)
	s.addExtension("SHAPE", 0, 0, (*Server).shapeRequest)
	s.addExtension("RENDER", 0, 0, (*Server).renderRequest)
	s.registerXKB()
}

func (s *Server) addExtension(name string, firstEvent, firstError byte, handle func(*Server, *client, uint16, *requestReader)) {
	major := s.nextExtMajor
	s.nextExtMajor++
	s.extByMajor[major] = len(s.extensions)
	s.extByName[name] = major
	s.extensions = append(s.extensions, extension{name: name, firstEvent: firstEvent, firstError: firstError, handle: handle})
}

func (s *Server) listExtensions(c *client, seq uint16, r *requestReader) {
	total := 0
	for _, ext := range s.extensions {
		total += 1 + len(ext.name)
	}
	extra := pad4(total)
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setData(byte(len(s.extensions)))
	rep.setU32(4, uint32(extra/4))
	data := rep.extra()
	pos := 0
	for _, ext := range s.extensions {
		data[pos] = byte(len(ext.name))
		pos++
		copy(data[pos:], ext.name)
		pos += len(ext.name)
	}
	s.reply(c, seq, rep)
}

func (s *Server) queryExtension(c *client, seq uint16, r *requestReader) {
	length := int(r.u16())
	r.u16()
	name := string(r.take(length))
	major, ok := s.extByName[name]
	rep := newReply(c.order, 0)
	rep.setType(1)
	if ok {
		rep.setU8(8, 1) // present
		rep.setU8(9, major)
		if idx, found := s.extByMajor[major]; found {
			rep.setU8(10, s.extensions[idx].firstEvent)
			rep.setU8(11, s.extensions[idx].firstError)
		}
	}
	s.reply(c, seq, rep)
}

// ---- BIG-REQUESTS ----

func (s *Server) bigReqRequest(c *client, seq uint16, r *requestReader) {
	minor := c.secondByte
	if minor != 0 {
		s.sendErrorLocked(c, seq, errBadRequest, 0, minor, c.majorOpcode)
		return
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU32(8, maxRequestWords) // maximum request length in 4-byte units
	s.reply(c, seq, rep)
}

// ---- SHAPE ----

const (
	shapeSet       = 0
	shapeUnion     = 1
	shapeIntersect = 2
	shapeSubtract  = 3
	shapeInvert    = 4
	shapeBounding  = 0
	shapeClip      = 1
	shapeInput     = 2
)

func normalizeRects(rects []rect, bounds rect) []rect {
	var out []rect
	for _, r := range rects {
		r = r.intersect(bounds)
		if !r.empty() {
			out = append(out, r)
		}
	}
	return out
}

func subtractRectList(base []rect, cut []rect) []rect {
	result := append([]rect(nil), base...)
	for _, c := range cut {
		var next []rect
		for _, r := range result {
			next = append(next, subtractRect([]rect{r}, c)...)
		}
		result = next
	}
	return result
}

func applyShapeOp(op byte, current, other []rect, bounds rect) []rect {
	switch op {
	case shapeSet:
		return normalizeRects(other, bounds)
	case shapeUnion:
		return normalizeRects(append(append([]rect(nil), current...), other...), bounds)
	case shapeIntersect:
		return normalizeRects(intersectRectLists(current, other), bounds)
	case shapeSubtract:
		return normalizeRects(subtractRectList(current, other), bounds)
	case shapeInvert:
		return normalizeRects(subtractRectList([]rect{bounds}, current), bounds)
	}
	return current
}

func (s *Server) shapeRequest(c *client, seq uint16, r *requestReader) {
	minor := c.secondByte
	switch minor {
	case 0: // QueryVersion
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setU16(8, 1)
		rep.setU16(10, 1)
		s.reply(c, seq, rep)
	case 1: // Rectangles
		op := r.u8()
		destKind := r.u8()
		r.u8()
		r.u8()
		destID := r.u32()
		xOff, yOff := int(r.i16()), int(r.i16())
		w, ok := s.windows[destID]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, destID, 0, 0)
			return
		}
		bounds := rect{0, 0, w.width, w.height}
		var rects []rect
		for r.remaining() >= 8 {
			rr := rect{int(r.i16()) + xOff, int(r.i16()) + yOff, int(r.u16()), int(r.u16())}
			rects = append(rects, rr)
		}
		s.applyShapeLocked(w, op, destKind, rects, bounds)
		s.markWindowDirtyLocked(w, bounds)
	case 2: // Mask
		op := r.u8()
		destKind := r.u8()
		r.u16()
		destID := r.u32()
		xOff, yOff := int(r.i16()), int(r.i16())
		srcID := r.u32()
		w, ok := s.windows[destID]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, destID, 0, 0)
			return
		}
		bounds := rect{0, 0, w.width, w.height}
		var rects []rect
		if srcID == 0 {
			// A None source mask is the full rectangle.
			rects = []rect{bounds}
		} else if src, ok := s.pixmaps[srcID]; ok && src.surf != nil {
			rects = rectsFromMask(src.surf, xOff, yOff, bounds)
		} else {
			s.sendErrorLocked(c, seq, errBadPixmap, srcID, 0, 0)
			return
		}
		s.applyShapeLocked(w, op, destKind, rects, bounds)
		s.markWindowDirtyLocked(w, bounds)
	case 3: // Combine
		op := r.u8()
		destKind := r.u8()
		srcKind := r.u8()
		r.u8()
		destID := r.u32()
		xOff, yOff := int(r.i16()), int(r.i16())
		srcID := r.u32()
		dest, ok := s.windows[destID]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, destID, 0, 0)
			return
		}
		src, ok := s.windows[srcID]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, srcID, 0, 0)
			return
		}
		var other []rect
		if srcKind == shapeBounding {
			if src.shape != nil {
				other = src.shape.rects
			} else {
				other = []rect{{0, 0, src.width, src.height}}
			}
		}
		shifted := make([]rect, 0, len(other))
		for _, rr := range other {
			shifted = append(shifted, rect{rr.X + xOff, rr.Y + yOff, rr.W, rr.H})
		}
		bounds := rect{0, 0, dest.width, dest.height}
		s.applyShapeLocked(dest, op, destKind, shifted, bounds)
		s.markWindowDirtyLocked(dest, bounds)
	case 4: // Offset
		destKind := r.u8()
		r.u8()
		r.u16()
		destID := r.u32()
		xOff, yOff := int(r.i16()), int(r.i16())
		w, ok := s.windows[destID]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, destID, 0, 0)
			return
		}
		if destKind == shapeBounding && w.shape != nil {
			for i := range w.shape.rects {
				w.shape.rects[i].X += xOff
				w.shape.rects[i].Y += yOff
			}
			s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
		}
	case 5: // QueryExtents
		wid := r.u32()
		w, ok := s.windows[wid]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
			return
		}
		rep := newReply(c.order, 0)
		rep.setType(1)
		bb := rect{0, 0, w.width, w.height}
		if w.shape != nil {
			rep.setU8(8, 1)
			bb = boundingRect(w.shape.rects)
		}
		rep.setU16(12, uint16(int16(bb.X)))
		rep.setU16(14, uint16(int16(bb.Y)))
		rep.setU16(16, uint16(bb.W))
		rep.setU16(18, uint16(bb.H))
		rep.setU16(20, uint16(int16(bb.X)))
		rep.setU16(22, uint16(int16(bb.Y)))
		rep.setU16(24, uint16(bb.W))
		rep.setU16(26, uint16(bb.H))
		s.reply(c, seq, rep)
	case 6: // SelectInput
		r.u32()
		r.u8()
		r.u8()
		r.u16()
	case 7: // InputSelected
		r.u32()
		rep := newReply(c.order, 0)
		rep.setType(1)
		s.reply(c, seq, rep)
	case 8: // GetRectangles
		wid := r.u32()
		kind := r.u8()
		_ = r.u8()
		_ = r.u16()
		w, ok := s.windows[wid]
		if !ok {
			s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
			return
		}
		var rects []rect
		if kind == shapeBounding && w.shape != nil {
			rects = w.shape.rects
		} else if kind == shapeBounding {
			rects = []rect{{0, 0, w.width, w.height}}
		}
		extra := len(rects) * 8
		rep := newReply(c.order, extra)
		rep.setType(1)
		rep.setData(0) // UnSorted
		rep.setU32(8, uint32(len(rects)))
		rep.setU32(4, uint32(extra/4))
		data := rep.extra()
		for i, rr := range rects {
			c.order.PutUint16(data[i*8:], uint16(int16(rr.X)))
			c.order.PutUint16(data[i*8+2:], uint16(int16(rr.Y)))
			c.order.PutUint16(data[i*8+4:], uint16(rr.W))
			c.order.PutUint16(data[i*8+6:], uint16(rr.H))
		}
		s.reply(c, seq, rep)
	default:
		s.sendErrorLocked(c, seq, errBadRequest, 0, minor, c.majorOpcode)
	}
}

func (s *Server) applyShapeLocked(w *window, op byte, kind byte, rects []rect, bounds rect) {
	if kind != shapeBounding {
		return
	}
	switch op {
	case shapeSet:
		if sameRects(rects, []rect{bounds}) {
			w.shape = nil
		} else {
			w.shape = &region{rects: applyShapeOp(shapeSet, nil, rects, bounds)}
		}
	case shapeInvert:
		if w.shape == nil {
			w.shape = &region{rects: applyShapeOp(shapeInvert, nil, rects, bounds)}
		} else {
			applied := applyShapeOp(shapeInvert, w.shape.rects, rects, bounds)
			if sameRects(applied, []rect{bounds}) {
				w.shape = nil
			} else {
				w.shape = &region{rects: applied}
			}
		}
	default:
		current := []rect{bounds}
		if w.shape != nil {
			current = w.shape.rects
		}
		applied := applyShapeOp(op, current, rects, bounds)
		if sameRects(applied, []rect{bounds}) {
			w.shape = nil
		} else {
			w.shape = &region{rects: applied}
		}
	}
}

func sameRects(a, b []rect) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func boundingRect(rects []rect) rect {
	var out rect
	for _, r := range rects {
		out = out.union(r)
	}
	return out
}

func rectsFromMask(mask *surface, xOff, yOff int, bounds rect) []rect {
	var out []rect
	for y := bounds.Y; y < bounds.Y+bounds.H; y++ {
		run := -1
		for x := bounds.X; x < bounds.X+bounds.W; x++ {
			sx, sy := x-xOff, y-yOff
			set := sx >= 0 && sy >= 0 && sx < mask.w && sy < mask.h && mask.pix[sy*mask.w+sx]&0xffffff != 0
			if set && run < 0 {
				run = x
			}
			if (!set || x == bounds.X+bounds.W-1) && run >= 0 {
				end := x
				if set && x == bounds.X+bounds.W-1 {
					end = x + 1
				}
				out = append(out, rect{run, y, end - run, 1})
				run = -1
			}
		}
	}
	return out
}

// ---- RENDER ----

const (
	pictOpClear       = 0
	pictOpSrc         = 1
	pictOpDst         = 2
	pictOpOver        = 3
	pictOpOverReverse = 4
	pictOpIn          = 5
	pictOpInReverse   = 6
	pictOpOut         = 7
	pictOpOutReverse  = 8
	pictOpAtop        = 9
	pictOpAtopReverse = 10
	pictOpXor         = 11
	pictOpAdd         = 12
	pictOpSaturate    = 13
)

const (
	formatARGB32 = 1
	formatRGB24  = 2
	formatA8     = 3
	formatA4     = 4
	formatA1     = 5
	formatRGB16  = 6
	formatRGB15  = 7
)

type gradientStop struct {
	pos   float64
	color uint32
}

type gradient struct {
	kind               byte // 1 linear, 2 radial, 3 conical
	p1x, p1y, p2x, p2y float64
	cx, cy, angle      float64
	innerR, outerR     float64
	stops              []gradientStop
}

// Picture repeat modes from the RENDER protocol.
const (
	pictRepeatNone byte = iota
	pictRepeatNormal
	pictRepeatPad
	pictRepeatReflect
)

type picture struct {
	id             uint32
	client         *client
	drawable       uint32
	format         uint32
	solid          bool
	solidColor     uint32
	gradient       *gradient
	repeat         byte
	alphaMap       uint32
	componentAlpha bool
	clipX, clipY   int
	clipRects      []rect
	useClipRects   bool
	transform      [9]int32
	hasTransform   bool
	filter         string
}

type pictureGlyph struct {
	width, height int
	x, y          int16
	xOff, yOff    int16
	bitmap        []byte   // width*height coverage for A1/A4/A8 glyph sets
	pixels        []uint32 // width*height ARGB32 values for formatARGB32 glyph sets
}

type glyphSet struct {
	id     uint32
	client *client
	format uint32
	glyphs map[uint32]*pictureGlyph
}

func (s *Server) renderRequest(c *client, seq uint16, r *requestReader) {
	minor := c.secondByte
	switch minor {
	case 0: // QueryVersion
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setU32(8, 0)
		rep.setU32(12, 10)
		s.reply(c, seq, rep)
	case 1: // QueryPictFormats
		s.renderQueryPictFormats(c, seq)
	case 2: // QueryPictIndexValues
		// Every format this server offers is direct, not indexed. Xorg
		// answers BadMatch for a format without index values.
		format := r.u32()
		s.sendErrorLocked(c, seq, errBadMatch, format, 0, 0)
	case 4: // CreatePicture
		pid := r.u32()
		drawable := r.u32()
		format := r.u32()
		mask := r.u32()
		if pid == 0 || !c.owns(pid) {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		if _, ok := s.drawablesLocked(drawable); !ok {
			s.sendErrorLocked(c, seq, errBadDrawable, drawable, 0, 0)
			return
		}
		pic := &picture{id: pid, client: c, drawable: drawable, format: format}
		pic.transform = [9]int32{65536, 0, 0, 0, 65536, 0, 0, 0, 65536}
		if !s.renderPictureValuesLocked(c, seq, pic, mask, r) {
			return
		}
		s.pictures[pid] = pic
	case 5: // ChangePicture
		pid := r.u32()
		mask := r.u32()
		pic, ok := s.pictures[pid]
		if !ok {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		next := *pic
		if !s.renderPictureValuesLocked(c, seq, &next, mask, r) {
			return
		}
		*pic = next
	case 6: // SetPictureClipRectangles
		pid := r.u32()
		xOrigin, yOrigin := int(r.i16()), int(r.i16())
		pic, ok := s.pictures[pid]
		if !ok {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		// Rectangles are stored relative to the clip origin, which this
		// request sets and CPClipXOrigin/CPClipYOrigin can move later. Like
		// SetClipRectangles on a GC, an empty list clips everything out; a
		// client clears the clip with CPClipMask=None.
		pic.clipRects = pic.clipRects[:0]
		for r.remaining() >= 8 {
			pic.clipRects = append(pic.clipRects, rect{int(r.i16()), int(r.i16()), int(r.u16()), int(r.u16())})
		}
		pic.clipX, pic.clipY = xOrigin, yOrigin
		pic.useClipRects = true
	case 7: // FreePicture
		pid := r.u32()
		delete(s.pictures, pid)
	case 8: // Composite
		s.renderComposite(c, seq, r)
	case 9: // Scale
		// Scale is deprecated; handle as a simple nearest-neighbour composite.
		s.renderScale(c, seq, r)
	case 10, 11, 12, 13: // Trapezoids / Triangles / TriStrip / TriFan
		s.renderTriangles(c, seq, r, minor)
	case 17: // CreateGlyphSet
		gsid := r.u32()
		format := r.u32()
		if gsid == 0 || !c.owns(gsid) {
			s.sendErrorLocked(c, seq, errBadIDChoice, gsid, 0, 0)
			return
		}
		s.glyphSets[gsid] = &glyphSet{id: gsid, client: c, format: format, glyphs: make(map[uint32]*pictureGlyph)}
	case 18: // ReferenceGlyphSet
		gsid := r.u32()
		existing := r.u32()
		src, ok := s.glyphSets[existing]
		if !ok {
			s.sendErrorLocked(c, seq, errBadIDChoice, existing, 0, 0)
			return
		}
		s.glyphSets[gsid] = &glyphSet{id: gsid, client: c, format: src.format, glyphs: src.glyphs}
	case 19: // FreeGlyphSet
		gsid := r.u32()
		delete(s.glyphSets, gsid)
	case 20: // AddGlyphs
		s.renderAddGlyphs(c, seq, r)
	case 22: // FreeGlyphs
		gsid := r.u32()
		gs, ok := s.glyphSets[gsid]
		if !ok {
			return
		}
		for r.remaining() >= 4 {
			delete(gs.glyphs, r.u32())
		}
	case 23, 24, 25: // CompositeGlyphs8/16/32
		idSize := int(minor - 22)
		if idSize == 3 {
			idSize = 4
		}
		s.renderCompositeGlyphs(c, seq, r, idSize)
	case 26: // FillRectangles
		s.renderFillRectangles(c, seq, r)
	case 27: // CreateCursor
		cid := r.u32()
		source := r.u32()
		r.i16() // hotspot x
		r.i16() // hotspot y
		if cid == 0 || !c.owns(cid) {
			s.sendErrorLocked(c, seq, errBadIDChoice, cid, 0, 0)
			return
		}
		if _, ok := s.pictures[source]; !ok {
			s.sendErrorLocked(c, seq, errBadMatch, 0, 0, 0)
			return
		}
		s.cursors[cid] = &cursor{id: cid, client: c}
	case 28: // SetPictureTransform
		pid := r.u32()
		pic, ok := s.pictures[pid]
		if !ok {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		for i := 0; i < 9; i++ {
			pic.transform[i] = int32(r.u32())
		}
		pic.hasTransform = !isIdentityTransform(pic.transform)
	case 29: // QueryFilters
		rep := newReply(c.order, 0)
		rep.setType(1)
		s.reply(c, seq, rep)
	case 30: // SetPictureFilter
		pid := r.u32()
		length := int(r.u16())
		r.u16()
		name := string(r.take(length))
		if pic, ok := s.pictures[pid]; ok {
			pic.filter = name
		}
	case 31: // CreateAnimCursor
		cid := r.u32()
		if cid == 0 || !c.owns(cid) {
			s.sendErrorLocked(c, seq, errBadIDChoice, cid, 0, 0)
			return
		}
		// The body is n (CURSOR, delay) pairs.
		if r.remaining()%8 != 0 {
			s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
			return
		}
		for r.remaining() >= 8 {
			cur := r.u32()
			r.u32() // delay
			if _, ok := s.cursors[cur]; !ok {
				s.sendErrorLocked(c, seq, errBadCursor, cur, 0, 0)
				return
			}
		}
		s.cursors[cid] = &cursor{id: cid, client: c}
	case 32: // AddTraps
		pid := r.u32()
		r.i16() // x offset
		r.i16() // y offset
		if _, ok := s.pictures[pid]; !ok {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		// Traps add antialiased coverage on top of a picture's mask. This
		// server draws glyphs and trapezoids without antialiasing, so
		// there is no coverage mask to add them to; accepting the request
		// keeps clients that composite through traps running.
	case 33: // CreateSolidFill
		pid := r.u32()
		red, green, blue, alpha := r.u16(), r.u16(), r.u16(), r.u16()
		if pid == 0 || !c.owns(pid) {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		s.pictures[pid] = &picture{id: pid, client: c, format: formatARGB32, solid: true, solidColor: preColor(red, green, blue, alpha)}
	case 34, 35, 36: // Linear/Radial/ConicalGradient
		pid := r.u32()
		if pid == 0 || !c.owns(pid) {
			s.sendErrorLocked(c, seq, errBadIDChoice, pid, 0, 0)
			return
		}
		g := &gradient{kind: byte(minor - 33)}
		switch minor {
		case 34: // p1, p2
			g.p1x = float64(int32(r.u32())) / 65536
			g.p1y = float64(int32(r.u32())) / 65536
			g.p2x = float64(int32(r.u32())) / 65536
			g.p2y = float64(int32(r.u32())) / 65536
		case 35: // inner center, outer center, inner radius, outer radius
			r.u32() // inner center x
			r.u32() // inner center y
			g.cx = float64(int32(r.u32())) / 65536
			g.cy = float64(int32(r.u32())) / 65536
			g.innerR = float64(int32(r.u32())) / 65536
			g.outerR = float64(int32(r.u32())) / 65536
		case 36: // center, angle
			g.cx = float64(int32(r.u32())) / 65536
			g.cy = float64(int32(r.u32())) / 65536
			g.angle = float64(int32(r.u32())) / 65536
		}
		nStops := int(r.u32())
		if nStops < 0 || nStops > r.remaining()/12 {
			s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
			return
		}
		positions := make([]float64, nStops)
		for i := range positions {
			positions[i] = float64(int32(r.u32())) / 65536
		}
		for i := 0; i < nStops; i++ {
			red, green, blue, alpha := r.u16(), r.u16(), r.u16(), r.u16()
			g.stops = append(g.stops, gradientStop{pos: positions[i], color: preColor(red, green, blue, alpha)})
		}
		sort.SliceStable(g.stops, func(i, j int) bool { return g.stops[i].pos < g.stops[j].pos })
		s.pictures[pid] = &picture{id: pid, client: c, format: formatARGB32, gradient: g}
	default:
		s.sendErrorLocked(c, seq, errBadRequest, 0, minor, c.majorOpcode)
	}
}

func isIdentityTransform(m [9]int32) bool {
	return m[0] == 65536 && m[1] == 0 && m[2] == 0 && m[3] == 0 && m[4] == 65536 && m[5] == 0 && m[6] == 0 && m[7] == 0 && m[8] == 65536
}

func (s *Server) renderPictureValuesLocked(c *client, seq uint16, pic *picture, mask uint32, r *requestReader) bool {
	for bit := uint32(1); bit <= 1<<12; bit <<= 1 {
		if mask&bit == 0 {
			continue
		}
		value := r.u32()
		switch bit {
		case 1 << 0: // Repeat
			pic.repeat = byte(value)
		case 1 << 1:
			pic.alphaMap = value
		case 1 << 2, 1 << 3:
			// alpha origins not used
		case 1 << 4:
			pic.clipX = int(int16(value))
		case 1 << 5:
			pic.clipY = int(int16(value))
		case 1 << 6:
			if value == 0 {
				pic.useClipRects = false
				pic.clipRects = nil
				continue
			}
			maskPix, ok := s.pixmaps[value]
			if !ok {
				s.sendErrorLocked(c, seq, errBadPixmap, value, 0, 0)
				return false
			}
			if maskPix.depth != 1 {
				s.sendErrorLocked(c, seq, errBadMatch, value, 0, 0)
				return false
			}
			// Snapshot the depth-1 bitmap as clip rectangles so freeing or
			// mutating the temporary pixmap does not alter the picture's clip.
			pic.clipRects = bitmapToClipRects(maskPix)
			pic.useClipRects = true
		case 1 << 7, 1 << 8, 1 << 9, 1 << 10, 1 << 11:
		case 1 << 12:
			pic.componentAlpha = value != 0
		}
	}
	return true
}

// bitmapToClipRects converts a depth-1 pixmap into clip rectangles relative to
// the bitmap origin, merging vertically identical spans.
func bitmapToClipRects(mask *pixmap) []rect {
	if mask == nil || mask.surf == nil {
		return nil
	}
	w, h := mask.surf.w, mask.surf.h
	var out []rect
	var prev, cur []int
	for y := 0; y < h; y++ {
		cur = cur[:0]
		row := mask.surf.pix[y*w : (y+1)*w]
		runStart := -1
		for x := 0; x <= w; x++ {
			set := x < w && row[x]&0xffffff != 0
			if set && runStart < 0 {
				runStart = x
			} else if !set && runStart >= 0 {
				runW := x - runStart
				merged := false
				for _, idx := range prev {
					r := &out[idx]
					if r.X == runStart && r.W == runW && r.Y+r.H == y {
						r.H++
						cur = append(cur, idx)
						merged = true
						break
					}
				}
				if !merged {
					out = append(out, rect{X: runStart, Y: y, W: runW, H: 1})
					cur = append(cur, len(out)-1)
				}
				runStart = -1
			}
		}
		prev, cur = cur, prev
	}
	return out
}

func (s *Server) renderQueryPictFormats(c *client, seq uint16) {
	// Formats: 7 formats, 28 bytes each.
	type formatDef struct {
		id                  uint32
		depth               byte
		red, rm, green, gm  uint16
		blue, bm, alpha, am uint16
	}
	formats := []formatDef{
		{formatARGB32, 32, 16, 0xff, 8, 0xff, 0, 0xff, 24, 0xff},
		{formatRGB24, 24, 16, 0xff, 8, 0xff, 0, 0xff, 0, 0},
		{formatA8, 8, 0, 0, 0, 0, 0, 0, 0, 0xff},
		{formatA4, 4, 0, 0, 0, 0, 0, 0, 0, 0x0f},
		{formatA1, 1, 0, 0, 0, 0, 0, 0, 0, 0x01},
		{formatRGB16, 16, 11, 0x1f, 5, 0x3f, 0, 0x1f, 0, 0},
		{formatRGB15, 15, 10, 0x1f, 5, 0x1f, 0, 0x1f, 0, 0},
	}
	body := make([]byte, 0, 512)
	put32 := func(v uint32) {
		var b [4]byte
		c.order.PutUint32(b[:], v)
		body = append(body, b[:]...)
	}
	put16 := func(v uint16) {
		var b [2]byte
		c.order.PutUint16(b[:], v)
		body = append(body, b[:]...)
	}
	for _, f := range formats {
		put32(f.id)
		body = append(body, 1, f.depth, 0, 0) // direct, depth, pad
		// xDirectFormat: red, redMask, green, greenMask, blue, blueMask, alpha, alphaMask
		put16(f.red)
		put16(f.rm)
		put16(f.green)
		put16(f.gm)
		put16(f.blue)
		put16(f.bm)
		put16(f.alpha)
		put16(f.am)
		put32(0) // colormap
	}
	// One screen.
	put32(2)           // nDepth
	put32(formatRGB24) // fallback
	// depth 24
	body = append(body, 24, 0)
	put16(1)
	put32(0)
	put32(rootVisualID)
	put32(formatRGB24)
	// depth 32
	body = append(body, 32, 0)
	put16(1)
	put32(0)
	put32(0x22)
	put32(formatARGB32)
	// subpixel: 1 entry, unknown
	put32(0)

	rep := newReply(c.order, len(body))
	rep.setType(1)
	rep.setU32(4, uint32(len(body)/4))
	rep.setU32(8, uint32(len(formats)))
	rep.setU32(12, 1) // numScreens
	rep.setU32(16, 2) // numDepths
	rep.setU32(20, 2) // numVisuals
	rep.setU32(24, 1) // numSubpixel
	copy(rep.extra(), body)
	s.reply(c, seq, rep)
}

func (s *Server) pictureSurfaceLocked(pic *picture) (*surface, *window, byte, bool) {
	if w, ok := s.windows[pic.drawable]; ok {
		return w.surf, w, w.depth, w.surf != nil
	}
	if p, ok := s.pixmaps[pic.drawable]; ok {
		return p.surf, nil, p.depth, p.surf != nil
	}
	return nil, nil, 0, false
}

func (s *Server) picturePixelLocked(pic *picture, surf *surface, x, y int) uint32 {
	if pic.solid {
		return pic.solidColor
	}
	if pic.gradient != nil {
		return gradientColorAt(pic.gradient, pic.repeat, x, y)
	}
	if surf == nil {
		return 0
	}
	if pic.hasTransform {
		// Axis-aligned scale transforms: map the sample into the picture.
		m := pic.transform
		if m[1] == 0 && m[3] == 0 && m[6] == 0 && m[7] == 0 {
			if m[0] != 65536 || m[4] != 65536 {
				fx := float64(x)*float64(m[0])/65536 + float64(m[2])/65536
				fy := float64(y)*float64(m[4])/65536 + float64(m[5])/65536
				x, y = int(math.Floor(fx)), int(math.Floor(fy))
			} else {
				x += int(m[2] / 65536)
				y += int(m[5] / 65536)
			}
		}
	}
	sx, okX := sampleCoord(pic.repeat, x, surf.w)
	sy, okY := sampleCoord(pic.repeat, y, surf.h)
	if !okX || !okY {
		return 0
	}
	raw := surf.pix[sy*surf.w+sx]
	switch pic.format {
	case formatRGB24, formatRGB16, formatRGB15:
		return raw | 0xff000000
	case formatA8:
		a := raw & 0xff
		return a << 24
	case formatA4:
		a := (raw & 0x0f) * 17
		return uint32(a) << 24
	case formatA1:
		if raw&1 != 0 {
			return 0xff000000
		}
		return 0
	}
	return raw
}

// sampleCoord maps a picture coordinate into [0, n) according to a RENDER
// repeat mode. It reports false when the coordinate falls outside a
// non-repeating picture.
func sampleCoord(mode byte, v, n int) (int, bool) {
	if n <= 0 {
		return 0, false
	}
	if v >= 0 && v < n {
		return v, true
	}
	switch mode {
	case pictRepeatNormal:
		return mod(v, n), true
	case pictRepeatPad:
		if v < 0 {
			return 0, true
		}
		return n - 1, true
	case pictRepeatReflect:
		if n == 1 {
			return 0, true
		}
		period := 2 * n
		v = mod(v, period)
		if v >= n {
			v = period - 1 - v
		}
		return v, true
	default:
		return 0, false
	}
}

func gradientColorAt(g *gradient, repeat byte, x, y int) uint32 {
	var t float64
	switch g.kind {
	case 1:
		dx, dy := g.p2x-g.p1x, g.p2y-g.p1y
		den := dx*dx + dy*dy
		if den == 0 {
			t = 0
		} else {
			t = ((float64(x)-g.p1x)*dx + (float64(y)-g.p1y)*dy) / den
		}
	case 2:
		d := math.Hypot(float64(x)-g.cx, float64(y)-g.cy)
		if g.outerR == g.innerR {
			t = 0
		} else {
			t = (d - g.innerR) / (g.outerR - g.innerR)
		}
	case 3:
		angle := math.Atan2(float64(y)-g.cy, float64(x)-g.cx) + g.angle*math.Pi/180
		t = angle / (2 * math.Pi)
		t -= math.Floor(t)
	}
	switch repeat {
	case pictRepeatNormal:
		t -= math.Floor(t)
	case pictRepeatReflect:
		t = math.Mod(t, 2)
		if t < 0 {
			t += 2
		}
		if t > 1 {
			t = 2 - t
		}
	case pictRepeatPad, pictRepeatNone:
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	default:
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	}
	stops := g.stops
	if len(stops) == 0 {
		return 0
	}
	if t <= stops[0].pos {
		return stops[0].color
	}
	if t >= stops[len(stops)-1].pos {
		return stops[len(stops)-1].color
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].pos {
			p0, p1 := stops[i-1], stops[i]
			span := p1.pos - p0.pos
			f := 1.0
			if span > 0 {
				f = (t - p0.pos) / span
			}
			return mixARGB(p0.color, p1.color, f)
		}
	}
	return stops[len(stops)-1].color
}

func mixARGB(a, b uint32, f float64) uint32 {
	lerp := func(x, y uint32) uint32 {
		return uint32(float64(x) + (float64(y)-float64(x))*f + 0.5)
	}
	return lerp((a>>24)&0xff, (b>>24)&0xff)<<24 |
		lerp((a>>16)&0xff, (b>>16)&0xff)<<16 |
		lerp((a>>8)&0xff, (b>>8)&0xff)<<8 |
		lerp(a&0xff, b&0xff)
}

func (s *Server) renderFillPixelsLocked(pic *picture, surf *surface, win *window, clip rect, paint func(x, y int, dst uint32) uint32) rect {
	if surf == nil || clip.empty() {
		return rect{}
	}
	changed := rect{}
	for _, c := range s.pictureClipsLocked(pic, surf, win) {
		r := c.intersect(clip)
		if r.empty() {
			continue
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				idx := y*surf.w + x
				surf.pix[idx] = paint(x, y, surf.pix[idx])
			}
		}
		changed = changed.union(r)
	}
	if win != nil && !changed.empty() {
		s.markWindowDirtyLocked(win, changed)
	}
	return changed
}

func (s *Server) pictureClipsLocked(pic *picture, surf *surface, win *window) []rect {
	clips := []rect{{0, 0, surf.w, surf.h}}
	if win != nil && win.shape != nil {
		clips = intersectRectLists(clips, win.shape.rects)
	}
	if pic.useClipRects {
		clips = intersectTranslatedRectLists(clips, pic.clipRects, pic.clipX, pic.clipY)
	}
	return clips
}

// premultiply a render color (16-bit channels) into premultiplied ARGB32.
func preColor(r, g, b, a uint16) uint32 {
	fa := uint32(a >> 8)
	r8, g8, b8 := uint32(r>>8), uint32(g>>8), uint32(b>>8)
	return (fa << 24) | ((r8 * fa / 255) << 16) | ((g8 * fa / 255) << 8) | (b8 * fa / 255)
}

// scaleARGB multiplies each channel of a premultiplied ARGB32 pixel by alpha
// in [0, 255] without letting carries bleed across channels.
func scaleARGB(pixel, alpha uint32) uint32 {
	if alpha == 0 {
		return 0
	}
	if alpha >= 255 {
		return pixel
	}
	a := ((pixel >> 24) & 0xff) * alpha / 255
	r := ((pixel >> 16) & 0xff) * alpha / 255
	g := ((pixel >> 8) & 0xff) * alpha / 255
	b := (pixel & 0xff) * alpha / 255
	return a<<24 | r<<16 | g<<8 | b
}

// blendChannelInt applies one RENDER operator to a premultiplied channel in
// 0..255 arithmetic, rounded to the nearest 8-bit value.
func blendChannelInt(op byte, sc, sa, dc, da uint32, alpha bool) uint32 {
	var v uint32
	switch op {
	case pictOpClear:
		return 0
	case pictOpSrc:
		return min(sc, 255)
	case pictOpDst:
		return min(dc, 255)
	case pictOpOver:
		v = sc + (dc*(255-sa)+127)/255
	case pictOpOverReverse:
		v = dc + (sc*(255-da)+127)/255
	case pictOpIn:
		v = (dc*sa + 127) / 255
	case pictOpInReverse:
		v = (sc*da + 127) / 255
	case pictOpOut:
		v = (dc*(255-sa) + 127) / 255
	case pictOpOutReverse:
		v = (sc*(255-da) + 127) / 255
	case pictOpAtop:
		v = (sc*da + dc*(255-sa) + 127) / 255
	case pictOpAtopReverse:
		v = (sc*(255-da) + dc*sa + 127) / 255
	case pictOpXor:
		v = (sc*(255-da) + dc*(255-sa) + 127) / 255
	case pictOpAdd:
		v = sc + dc
	case pictOpSaturate:
		if alpha {
			v = sa + da
		} else {
			v = sc + (dc*(255-sa)+127)/255
		}
	default:
		// Unsupported blend operators approximate with Over.
		v = sc + (dc*(255-sa)+127)/255
	}
	return min(v, 255)
}

func blendChannel(op byte, sc, sa, dc, da float64, isAlpha bool) float64 {
	switch op {
	case pictOpClear:
		return 0
	case pictOpSrc:
		return sc
	case pictOpDst:
		return dc
	case pictOpOver:
		return sc + dc*(1-sa)
	case pictOpOverReverse:
		return dc + sc*(1-da)
	case pictOpIn:
		return dc * sa
	case pictOpInReverse:
		return sc * da
	case pictOpOut:
		return dc * (1 - sa)
	case pictOpOutReverse:
		return sc * (1 - da)
	case pictOpAtop:
		return sc*da + dc*(1-sa)
	case pictOpAtopReverse:
		return sc*(1-da) + dc*sa
	case pictOpXor:
		return sc*(1-da) + dc*(1-sa)
	case pictOpAdd:
		return sc + dc
	case pictOpSaturate:
		if isAlpha {
			return min(1, sa+da)
		}
		return sc + dc*(1-sa)
	default:
		// Unsupported blend operators approximate with Over.
		return sc + dc*(1-sa)
	}
}

func clampChannel(v float64) uint32 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint32(v*255 + 0.5)
}

func renderOp(op byte, src, dst uint32) uint32 {
	if op == pictOpDst {
		return dst
	}
	if op == pictOpSrc {
		return src
	}
	if op == pictOpOver {
		return blendOverPixel(src, dst)
	}
	sa, da := (src>>24)&0xff, (dst>>24)&0xff
	sr, sg, sb := (src>>16)&0xff, (src>>8)&0xff, src&0xff
	dr, dg, db := (dst>>16)&0xff, (dst>>8)&0xff, dst&0xff
	ra := blendChannelInt(op, sa, sa, da, da, true)
	rr := blendChannelInt(op, sr, sa, dr, da, false)
	rg := blendChannelInt(op, sg, sa, dg, da, false)
	rb := blendChannelInt(op, sb, sa, db, da, false)
	return ra<<24 | rr<<16 | rg<<8 | rb
}

// blendOverPixel is the premultiplied Over operator for one pixel.
func blendOverPixel(src, dst uint32) uint32 {
	if sa := src >> 24; sa == 255 {
		return src
	}
	sa := src >> 24
	if src == 0 {
		return dst
	}
	inv := 255 - sa
	rr := min(((src>>16)&0xff)+(((dst>>16)&0xff)*inv+127)/255, 255)
	rg := min(((src>>8)&0xff)+(((dst>>8)&0xff)*inv+127)/255, 255)
	rb := min((src&0xff)+((dst&0xff)*inv+127)/255, 255)
	ra := min(sa+(((dst>>24)&0xff)*inv+127)/255, 255)
	return ra<<24 | rr<<16 | rg<<8 | rb
}

// renderOpCA applies a RENDER blend operator with a component-alpha mask,
// weighting each RGB channel independently by the corresponding mask channel.
func renderOpCA(op byte, src, mask, dst uint32) uint32 {
	if op == pictOpDst {
		return dst
	}
	if op == pictOpSrc {
		ma := (mask >> 24) & 0xff
		return scaleMaskChannel((src>>24)&0xff, ma)<<24 |
			scaleMaskChannel((src>>16)&0xff, (mask>>16)&0xff)<<16 |
			scaleMaskChannel((src>>8)&0xff, (mask>>8)&0xff)<<8 |
			scaleMaskChannel(src&0xff, mask&0xff)
	}
	if op == pictOpOver {
		return renderCAOver(src, mask, dst)
	}
	sr, sg, sb, sa := float64((src>>16)&0xff)/255, float64((src>>8)&0xff)/255, float64(src&0xff)/255, float64((src>>24)&0xff)/255
	mr, mg, mb, ma := float64((mask>>16)&0xff)/255, float64((mask>>8)&0xff)/255, float64(mask&0xff)/255, float64((mask>>24)&0xff)/255
	dr, dg, db, da := float64((dst>>16)&0xff)/255, float64((dst>>8)&0xff)/255, float64(dst&0xff)/255, float64((dst>>24)&0xff)/255
	rr := blendChannel(op, sr*mr, sa*mr, dr, da, false)
	rg := blendChannel(op, sg*mg, sa*mg, dg, da, false)
	rb := blendChannel(op, sb*mb, sa*mb, db, da, false)
	ra := blendChannel(op, sa*ma, sa*ma, da, da, true)
	return clampChannel(ra)<<24 | clampChannel(rr)<<16 | clampChannel(rg)<<8 | clampChannel(rb)
}

func scaleMaskChannel(s, m uint32) uint32 {
	return min((s*m+127)/255, 255)
}

// renderCAOver blends a source weighted per channel by a component-alpha mask
// over dst, matching renderOpCA's Over path in integer arithmetic.
func renderCAOver(src, mask, dst uint32) uint32 {
	sa := (src >> 24) & 0xff
	ma := (mask >> 24) & 0xff
	channel := func(sc, mc, dc uint32) uint32 {
		return min((sc*mc*255+dc*(65025-sa*mc)+32512)/65025, 255)
	}
	alphaCommon := uint32(65025) - sa*ma
	ra := min((sa*ma*255+((dst>>24)&0xff)*alphaCommon+32512)/65025, 255)
	rr := channel((src>>16)&0xff, (mask>>16)&0xff, (dst>>16)&0xff)
	rg := channel((src>>8)&0xff, (mask>>8)&0xff, (dst>>8)&0xff)
	rb := channel(src&0xff, mask&0xff, dst&0xff)
	return ra<<24 | rr<<16 | rg<<8 | rb
}

func (s *Server) renderComposite(c *client, seq uint16, r *requestReader) {
	op := r.u8()
	r.u8()
	r.u16()
	srcID := r.u32()
	maskID := r.u32()
	dstID := r.u32()
	xSrc, ySrc := int(r.i16()), int(r.i16())
	xMask, yMask := int(r.i16()), int(r.i16())
	xDst, yDst := int(r.i16()), int(r.i16())
	width, height := int(r.u16()), int(r.u16())
	srcPic, ok := s.pictures[srcID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadIDChoice, srcID, 0, 0)
		return
	}
	dstPic, ok := s.pictures[dstID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadIDChoice, dstID, 0, 0)
		return
	}
	var maskPic *picture
	if maskID != 0 {
		maskPic, ok = s.pictures[maskID]
		if !ok {
			s.sendErrorLocked(c, seq, errBadIDChoice, maskID, 0, 0)
			return
		}
	}
	srcSurf, _, _, ok := s.pictureSurfaceLocked(srcPic)
	if !ok && !srcPic.solid && srcPic.gradient == nil {
		s.sendErrorLocked(c, seq, errBadDrawable, srcPic.drawable, 0, 0)
		return
	}
	dstSurf, dstWin, _, ok := s.pictureSurfaceLocked(dstPic)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, dstPic.drawable, 0, 0)
		return
	}
	var maskSurf *surface
	if maskPic != nil {
		maskSurf, _, _, ok = s.pictureSurfaceLocked(maskPic)
		if !ok && !maskPic.solid && maskPic.gradient == nil {
			s.sendErrorLocked(c, seq, errBadDrawable, maskPic.drawable, 0, 0)
			return
		}
	}
	if width <= 0 || height <= 0 {
		return
	}
	rClip := rect{xDst, yDst, width, height}
	if maskPic == nil && srcPic.alphaMap == 0 && !srcPic.hasTransform && (op == pictOpOver || op == pictOpSrc) {
		if srcPic.solid {
			changed := s.fillSolidClippedLocked(dstPic, dstSurf, dstWin, rClip, srcPic.solidColor, op)
			if dstWin != nil && !changed.empty() {
				s.markWindowDirtyLocked(dstWin, changed)
			}
			return
		}
		if srcPic.gradient == nil && srcPic.repeat == pictRepeatNone && srcSurf != nil {
			if changed, ok := s.compositeDirectLocked(dstPic, dstSurf, dstWin, srcPic, srcSurf, rClip, xSrc, ySrc, xDst, yDst, op); ok {
				if dstWin != nil && !changed.empty() {
					s.markWindowDirtyLocked(dstWin, changed)
				}
				return
			}
		}
	}
	maskCA := maskPic != nil && maskPic.componentAlpha &&
		maskPic.format != formatA8 && maskPic.format != formatA4 && maskPic.format != formatA1
	s.renderFillPixelsLocked(dstPic, dstSurf, dstWin, rClip, func(x, y int, dst uint32) uint32 {
		dx, dy := x-xDst, y-yDst
		src := s.picturePixelLocked(srcPic, srcSurf, xSrc+dx, ySrc+dy)
		if srcPic.alphaMap != 0 {
			if am, ok := s.pictures[srcPic.alphaMap]; ok {
				if as, _, _, ok := s.pictureSurfaceLocked(am); ok && as != nil {
					a := s.picturePixelLocked(am, as, xSrc+dx, ySrc+dy)
					src = scaleARGB(src, (a>>24)&0xff)
				}
			}
		}
		if maskPic != nil {
			m := s.picturePixelLocked(maskPic, maskSurf, xMask+dx, yMask+dy)
			if maskCA {
				return renderOpCA(op, src, m, dst)
			}
			src = scaleARGB(src, (m>>24)&0xff)
		}
		return renderOp(op, src, dst)
	})
}

func (s *Server) renderScale(c *client, seq uint16, r *requestReader) {
	srcID := r.u32()
	dstID := r.u32()
	_ = r.u32()
	_ = r.u32()
	xSrc, ySrc := int(r.i16()), int(r.i16())
	xDst, yDst := int(r.i16()), int(r.i16())
	width, height := int(r.u16()), int(r.u16())
	srcPic, ok := s.pictures[srcID]
	if !ok {
		return
	}
	dstPic, ok := s.pictures[dstID]
	if !ok {
		return
	}
	srcSurf, _, _, ok := s.pictureSurfaceLocked(srcPic)
	if !ok {
		return
	}
	dstSurf, dstWin, _, ok := s.pictureSurfaceLocked(dstPic)
	if !ok {
		return
	}
	s.renderFillPixelsLocked(dstPic, dstSurf, dstWin, rect{xDst, yDst, width, height}, func(x, y int, dst uint32) uint32 {
		dx, dy := x-xDst, y-yDst
		src := s.picturePixelLocked(srcPic, srcSurf, xSrc+dx, ySrc+dy)
		return renderOp(pictOpSrc, src, dst)
	})
	_ = seq
	_ = c
}

// renderTriangles handles the Trapezoids, Triangles, TriStrip and TriFan
// requests with a scanline rasterizer.
func (s *Server) renderTriangles(c *client, seq uint16, r *requestReader, minor byte) {
	op := r.u8()
	r.u8()
	r.u16()
	srcID := r.u32()
	dstID := r.u32()
	_ = r.u32() // maskFormat
	xSrc, ySrc := int(r.i16()), int(r.i16())
	srcPic, ok := s.pictures[srcID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, srcID, 0, 0)
		return
	}
	dstPic, ok := s.pictures[dstID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, dstID, 0, 0)
		return
	}
	srcSurf, _, _, ok := s.pictureSurfaceLocked(srcPic)
	if !ok && !srcPic.solid && srcPic.gradient == nil {
		s.sendErrorLocked(c, seq, errBadDrawable, srcPic.drawable, 0, 0)
		return
	}
	dstSurf, dstWin, _, ok := s.pictureSurfaceLocked(dstPic)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, dstPic.drawable, 0, 0)
		return
	}
	type point struct{ x, y float64 }
	drawTri := func(a, b, d point) {
		minX := int(math.Floor(math.Min(a.x, math.Min(b.x, d.x))))
		maxX := int(math.Ceil(math.Max(a.x, math.Max(b.x, d.x))))
		minY := int(math.Floor(math.Min(a.y, math.Min(b.y, d.y))))
		maxY := int(math.Ceil(math.Max(a.y, math.Max(b.y, d.y))))
		clip := rect{minX, minY, maxX - minX + 1, maxY - minY + 1}
		s.renderFillPixelsLocked(dstPic, dstSurf, dstWin, clip, func(x, y int, dst uint32) uint32 {
			px, py := float64(x)+0.5, float64(y)+0.5
			d1 := (px-b.x)*(a.y-b.y) - (a.x-b.x)*(py-b.y)
			d2 := (px-d.x)*(b.y-d.y) - (b.x-d.x)*(py-d.y)
			d3 := (px-a.x)*(d.y-a.y) - (d.x-a.x)*(py-a.y)
			hasNeg := d1 < 0 || d2 < 0 || d3 < 0
			hasPos := d1 > 0 || d2 > 0 || d3 > 0
			if hasNeg && hasPos {
				return dst
			}
			src := s.picturePixelLocked(srcPic, srcSurf, xSrc+x, ySrc+y)
			return renderOp(op, src, dst)
		})
	}
	readPoint := func() point {
		return point{float64(int32(r.u32())) / 65536, float64(int32(r.u32())) / 65536}
	}
	switch minor {
	case 10: // Trapezoids
		for r.remaining() >= 40 {
			top := float64(int32(r.u32())) / 65536
			bottom := float64(int32(r.u32())) / 65536
			lx1, ly1 := float64(int32(r.u32()))/65536, float64(int32(r.u32()))/65536
			lx2, ly2 := float64(int32(r.u32()))/65536, float64(int32(r.u32()))/65536
			rx1, ry1 := float64(int32(r.u32()))/65536, float64(int32(r.u32()))/65536
			rx2, ry2 := float64(int32(r.u32()))/65536, float64(int32(r.u32()))/65536
			if bottom <= top {
				continue
			}
			xAt := func(x1, y1, x2, y2, y float64) float64 {
				if y2 == y1 {
					return math.Min(x1, x2)
				}
				return x1 + (x2-x1)*(y-y1)/(y2-y1)
			}
			minY := int(math.Ceil(top - 0.5))
			maxY := int(math.Floor(bottom - 0.5))
			clip := rect{int(math.Floor(math.Min(math.Min(lx1, lx2), math.Min(rx1, rx2)))), minY, int(math.Ceil(math.Max(math.Max(lx1, lx2), math.Max(rx1, rx2))-math.Min(math.Min(lx1, lx2), math.Min(rx1, rx2)))) + 2, maxY - minY + 1}
			s.renderFillPixelsLocked(dstPic, dstSurf, dstWin, clip, func(x, y int, dst uint32) uint32 {
				py := float64(y) + 0.5
				if py < top || py >= bottom {
					return dst
				}
				left := xAt(lx1, ly1, lx2, ly2, py)
				right := xAt(rx1, ry1, rx2, ry2, py)
				if left > right {
					left, right = right, left
				}
				px := float64(x) + 0.5
				if px < left || px >= right {
					return dst
				}
				src := s.picturePixelLocked(srcPic, srcSurf, xSrc+x, ySrc+y)
				return renderOp(op, src, dst)
			})
		}
	case 11: // Triangles
		for r.remaining() >= 24 {
			drawTri(readPoint(), readPoint(), readPoint())
		}
	case 12: // TriStrip
		var pts []point
		for r.remaining() >= 8 {
			pts = append(pts, readPoint())
		}
		for i := 0; i+2 < len(pts); i++ {
			if i%2 == 0 {
				drawTri(pts[i], pts[i+1], pts[i+2])
			} else {
				drawTri(pts[i+1], pts[i], pts[i+2])
			}
		}
	case 13: // TriFan
		var pts []point
		for r.remaining() >= 8 {
			pts = append(pts, readPoint())
		}
		for i := 1; i+1 < len(pts); i++ {
			drawTri(pts[0], pts[i], pts[i+1])
		}
	}
}

// fillSolidRect fills r of surf with a premultiplied color using a RENDER
// blend operator. r must already be clipped to surf.
func fillSolidRect(surf *surface, r rect, color uint32, op byte) {
	if r.empty() {
		return
	}
	fillRows := func(value uint32) {
		for y := r.Y; y < r.Y+r.H; y++ {
			row := surf.pix[y*surf.w+r.X : y*surf.w+r.X+r.W]
			for i := range row {
				row[i] = value
			}
		}
	}
	switch op {
	case pictOpSrc:
		fillRows(color)
		return
	case pictOpDst:
		return
	case pictOpClear:
		fillRows(0)
		return
	case pictOpOver:
		sa := color >> 24
		if sa == 255 {
			fillRows(color)
			return
		}
		if color == 0 {
			return
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			row := surf.pix[y*surf.w+r.X : y*surf.w+r.X+r.W]
			for i := range row {
				row[i] = blendOverPixel(color, row[i])
			}
		}
		return
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		row := surf.pix[y*surf.w+r.X : y*surf.w+r.X+r.W]
		for i := range row {
			row[i] = renderOp(op, color, row[i])
		}
	}
}

// fillSolidClippedLocked fills area with a solid color through dst's picture
// clipping and returns the rectangles it touched.
func (s *Server) fillSolidClippedLocked(dstPic *picture, dstSurf *surface, dstWin *window, area rect, color uint32, op byte) rect {
	changed := rect{}
	bounds := rect{0, 0, dstSurf.w, dstSurf.h}
	for _, c := range s.pictureClipsLocked(dstPic, dstSurf, dstWin) {
		r := c.intersect(area).intersect(bounds)
		if r.empty() {
			continue
		}
		fillSolidRect(dstSurf, r, color, op)
		changed = changed.union(r)
	}
	return changed
}

// compositeDirectLocked blits a surface picture into dst with a 1:1
// non-repeating source, no mask and no transform. It reports false when the
// picture needs the general sampling path.
func (s *Server) compositeDirectLocked(dstPic *picture, dstSurf *surface, dstWin *window, srcPic *picture, srcSurf *surface, rClip rect, xSrc, ySrc, xDst, yDst int, op byte) (rect, bool) {
	switch srcPic.format {
	case formatARGB32, formatRGB24, formatA8:
	default:
		return rect{}, false
	}
	valid := rect{xDst - xSrc, yDst - ySrc, srcSurf.w, srcSurf.h}.intersect(rClip).
		intersect(rect{0, 0, dstSurf.w, dstSurf.h})
	changed := rect{}
	for _, c := range s.pictureClipsLocked(dstPic, dstSurf, dstWin) {
		r := c.intersect(rClip).intersect(rect{0, 0, dstSurf.w, dstSurf.h})
		if r.empty() {
			continue
		}
		vr := r.intersect(valid)
		for y := vr.Y; y < vr.Y+vr.H; y++ {
			sy := ySrc + (y - yDst)
			sx0 := xSrc + (vr.X - xDst)
			srcRow := srcSurf.pix[sy*srcSurf.w+sx0 : sy*srcSurf.w+sx0+vr.W]
			dstRow := dstSurf.pix[y*dstSurf.w+vr.X : y*dstSurf.w+vr.X+vr.W]
			switch srcPic.format {
			case formatARGB32:
				if op == pictOpSrc {
					copy(dstRow, srcRow)
				} else {
					for i, p := range srcRow {
						dstRow[i] = blendOverPixel(p, dstRow[i])
					}
				}
			case formatRGB24:
				if op == pictOpSrc {
					for i, p := range srcRow {
						dstRow[i] = p | 0xff000000
					}
				} else {
					for i, p := range srcRow {
						dstRow[i] = blendOverPixel(p|0xff000000, dstRow[i])
					}
				}
			case formatA8:
				if op == pictOpSrc {
					for i, p := range srcRow {
						dstRow[i] = (p & 0xff) << 24
					}
				} else {
					for i, p := range srcRow {
						dstRow[i] = blendOverPixel((p&0xff)<<24, dstRow[i])
					}
				}
			}
		}
		if op == pictOpSrc && vr != r {
			// With repeat none, samples outside the source are transparent
			// black, which Src writes into every part of r outside vr.
			if vr.empty() {
				fillSolidRect(dstSurf, r, 0, pictOpSrc)
			} else {
				if vr.Y > r.Y {
					fillSolidRect(dstSurf, rect{r.X, r.Y, r.W, vr.Y - r.Y}, 0, pictOpSrc)
				}
				if vr.Y+vr.H < r.Y+r.H {
					fillSolidRect(dstSurf, rect{r.X, vr.Y + vr.H, r.W, r.Y + r.H - vr.Y - vr.H}, 0, pictOpSrc)
				}
				for y := vr.Y; y < vr.Y+vr.H; y++ {
					row := dstSurf.pix[y*dstSurf.w+r.X : y*dstSurf.w+r.X+r.W]
					if vr.X > r.X {
						clear(row[:vr.X-r.X])
					}
					if end := vr.X + vr.W; end < r.X+r.W {
						clear(row[end-r.X:])
					}
				}
			}
		}
		changed = changed.union(r)
	}
	return changed, true
}

func (s *Server) renderFillRectangles(c *client, seq uint16, r *requestReader) {
	op := r.u8()
	r.u8()
	r.u16()
	dstID := r.u32()
	red, green, blue, alpha := r.u16(), r.u16(), r.u16(), r.u16()
	dstPic, ok := s.pictures[dstID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadIDChoice, dstID, 0, 0)
		return
	}
	dstSurf, dstWin, _, ok := s.pictureSurfaceLocked(dstPic)
	if !ok {
		s.sendErrorLocked(c, seq, errBadDrawable, dstPic.drawable, 0, 0)
		return
	}
	color := preColor(red, green, blue, alpha)
	bounds := rect{0, 0, dstSurf.w, dstSurf.h}
	clips := s.pictureClipsLocked(dstPic, dstSurf, dstWin)
	changed := rect{}
	for r.remaining() >= 8 {
		rr := rect{int(r.i16()), int(r.i16()), int(r.u16()), int(r.u16())}
		if rr.empty() {
			continue
		}
		for _, c := range clips {
			fit := c.intersect(rr).intersect(bounds)
			if fit.empty() {
				continue
			}
			fillSolidRect(dstSurf, fit, color, op)
			changed = changed.union(fit)
		}
	}
	if dstWin != nil && !changed.empty() {
		s.markWindowDirtyLocked(dstWin, changed)
	}
}

func (s *Server) renderAddGlyphs(c *client, seq uint16, r *requestReader) {
	gsid := r.u32()
	nglyphs := int(r.u32())
	gs, ok := s.glyphSets[gsid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadIDChoice, gsid, 0, 0)
		return
	}
	if nglyphs < 0 || nglyphs > r.remaining()/16 {
		s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
		return
	}
	ids := make([]uint32, nglyphs)
	for i := range ids {
		ids[i] = r.u32()
	}
	type glyphInfo struct {
		width, height int
		x, y          int16
		xOff, yOff    int16
	}
	infos := make([]glyphInfo, nglyphs)
	for i := range infos {
		infos[i].width = int(r.u16())
		infos[i].height = int(r.u16())
		infos[i].x = int16(r.u16())
		infos[i].y = int16(r.u16())
		infos[i].xOff = int16(r.u16())
		infos[i].yOff = int16(r.u16())
	}
	for i := 0; i < nglyphs; i++ {
		info := infos[i]
		if info.width < 0 || info.height < 0 || !surfaceSizeOK(max(info.width, 1), max(info.height, 1)) {
			continue
		}
		var size int
		switch gs.format {
		case formatARGB32:
			size = info.width * info.height * 4
		case formatA8:
			size = pad4(info.width) * info.height
		case formatA4:
			row := pad4((info.width + 1) / 2)
			size = row * info.height
		case formatA1:
			row := pad4((info.width + 7) / 8)
			size = row * info.height
		default:
			size = pad4(info.width) * info.height
		}
		data := r.take(size)
		var bitmap []byte
		var pixels []uint32
		if gs.format == formatARGB32 {
			if info.width > 0 && info.height > 0 {
				pixels = make([]uint32, info.width*info.height)
				for idx := range pixels {
					off := idx * 4
					if off+4 <= len(data) {
						pixels[idx] = c.order.Uint32(data[off:])
					}
				}
			}
		} else {
			bitmap = make([]byte, max(info.width, 1)*max(info.height, 1))
			switch gs.format {
			case formatA8:
				for y := 0; y < info.height; y++ {
					for x := 0; x < info.width; x++ {
						if y*pad4(info.width)+x < len(data) {
							bitmap[y*info.width+x] = data[y*pad4(info.width)+x]
						}
					}
				}
			case formatA1:
				rowBytes := (info.width + 7) / 8
				for y := 0; y < info.height; y++ {
					for x := 0; x < info.width; x++ {
						off := y*pad4(rowBytes) + x/8
						if off < len(data) && data[off]&(1<<uint(x%8)) != 0 {
							bitmap[y*info.width+x] = 255
						}
					}
				}
			case formatA4:
				rowBytes := (info.width + 1) / 2
				for y := 0; y < info.height; y++ {
					for x := 0; x < info.width; x++ {
						off := y*pad4(rowBytes) + x/2
						if off < len(data) {
							v := data[off]
							if x%2 == 0 {
								v &= 0x0f
							} else {
								v >>= 4
							}
							bitmap[y*info.width+x] = v * 17
						}
					}
				}
			}
		}
		gs.glyphs[ids[i]] = &pictureGlyph{
			width: info.width, height: info.height, x: info.x, y: info.y, xOff: info.xOff, yOff: info.yOff,
			bitmap: bitmap, pixels: pixels,
		}
	}
}

func (s *Server) renderCompositeGlyphs(c *client, seq uint16, r *requestReader, idSize int) {
	op := r.u8()
	r.u8()
	r.u16()
	srcID := r.u32()
	dstID := r.u32()
	_ = r.u32() // mask format
	gsid := r.u32()
	xSrc, ySrc := int(r.i16()), int(r.i16())
	srcPic, ok := s.pictures[srcID]
	if !ok {
		return
	}
	dstPic, ok := s.pictures[dstID]
	if !ok {
		return
	}
	gs, ok := s.glyphSets[gsid]
	if !ok {
		return
	}
	srcSurf, _, _, ok := s.pictureSurfaceLocked(srcPic)
	if !ok && !srcPic.solid && srcPic.gradient == nil {
		return
	}
	dstSurf, dstWin, _, ok := s.pictureSurfaceLocked(dstPic)
	if !ok {
		return
	}
	// The common text path: a solid color stamped through an A8/A4/A1 or
	// component-alpha ARGB32 glyph with Over or Src. Writing the pixels
	// directly avoids a per-pixel closure and marks the request's damage
	// once instead of once per glyph.
	fast := srcPic.solid && srcPic.alphaMap == 0 && (op == pictOpOver || op == pictOpSrc)
	var clips []rect
	if fast {
		clips = s.pictureClipsLocked(dstPic, dstSurf, dstWin)
	}
	changed := rect{}
	bounds := rect{0, 0, dstSurf.w, dstSurf.h}
	penX, penY := 0, 0
	drawGlyph := func(id uint32) {
		g := gs.glyphs[id]
		if g == nil {
			return
		}
		// The glyph origin is at (penX, penY); the bitmap's top-left is at
		// (penX - g.x, penY - g.y).
		ox, oy := penX-int(g.x), penY-int(g.y)
		if fast {
			gr := rect{ox, oy, g.width, g.height}.intersect(bounds)
			if !gr.empty() {
				srcColor := srcPic.solidColor
				for _, clip := range clips {
					cr := gr.intersect(clip)
					if cr.empty() {
						continue
					}
					if g.pixels != nil {
						for y := cr.Y; y < cr.Y+cr.H; y++ {
							gy := y - oy
							grow := g.pixels[gy*g.width : gy*g.width+g.width]
							drow := dstSurf.pix[y*dstSurf.w+cr.X : y*dstSurf.w+cr.X+cr.W]
							for i := range drow {
								gx := cr.X + i - ox
								m := grow[gx]
								mr, mg, mb := (m>>16)&0xff, (m>>8)&0xff, m&0xff
								ma := max(mr, max(mg, mb))
								if ma == 0 {
									continue
								}
								if op == pictOpOver {
									mask := ma<<24 | (m & 0x00ffffff)
									drow[i] = renderCAOver(srcColor, mask, drow[i])
								} else {
									drow[i] = scaleMaskChannel((srcColor>>24)&0xff, ma)<<24 |
										scaleMaskChannel((srcColor>>16)&0xff, mr)<<16 |
										scaleMaskChannel((srcColor>>8)&0xff, mg)<<8 |
										scaleMaskChannel(srcColor&0xff, mb)
								}
							}
						}
					} else {
						for y := cr.Y; y < cr.Y+cr.H; y++ {
							gy := y - oy
							grow := g.bitmap[gy*g.width : gy*g.width+g.width]
							drow := dstSurf.pix[y*dstSurf.w+cr.X : y*dstSurf.w+cr.X+cr.W]
							for i := range drow {
								gx := cr.X + i - ox
								coverage := uint32(grow[gx])
								if coverage == 0 {
									continue
								}
								src := srcColor
								if coverage < 255 {
									src = scaleARGB(src, coverage)
								}
								if op == pictOpOver {
									drow[i] = blendOverPixel(src, drow[i])
								} else {
									drow[i] = src
								}
							}
						}
					}
					changed = changed.union(cr)
				}
			}
			penX += int(g.xOff)
			penY += int(g.yOff)
			return
		}
		s.renderFillPixelsLocked(dstPic, dstSurf, dstWin, rect{ox, oy, g.width, g.height}, func(x, y int, dst uint32) uint32 {
			gx, gy := x-ox, y-oy
			if gx < 0 || gy < 0 || gx >= g.width || gy >= g.height {
				return dst
			}
			if g.pixels != nil {
				m := g.pixels[gy*g.width+gx]
				mr, mg, mb := (m>>16)&0xff, (m>>8)&0xff, m&0xff
				ma := max(mr, max(mg, mb))
				if ma == 0 {
					return dst
				}
				src := s.picturePixelLocked(srcPic, srcSurf, xSrc+gx, ySrc+gy)
				return renderOpCA(op, src, ma<<24|(m&0x00ffffff), dst)
			}
			coverage := int(g.bitmap[gy*g.width+gx])
			if coverage == 0 {
				return dst
			}
			src := s.picturePixelLocked(srcPic, srcSurf, xSrc+gx, ySrc+gy)
			return renderOp(op, scaleARGB(src, uint32(coverage)), dst)
		})
		penX += int(g.xOff)
		penY += int(g.yOff)
	}
	for r.remaining() >= 8 {
		var count int
		if idSize == 4 {
			count = int(r.u32())
		} else {
			count = int(r.u8())
			r.u8()
			r.u16()
		}
		dx, dy := int(r.i16()), int(r.i16())
		if count < 0 || count > r.remaining()/idSize {
			break
		}
		penX += dx
		penY += dy
		for i := 0; i < count; i++ {
			var id uint32
			switch idSize {
			case 1:
				id = uint32(r.u8())
			case 2:
				id = uint32(r.u16())
			default:
				id = r.u32()
			}
			drawGlyph(id)
		}
		if pad := (4 - (count*idSize)%4) % 4; pad > 0 {
			r.take(pad)
		}
	}
	if fast && dstWin != nil && !changed.empty() {
		s.markWindowDirtyLocked(dstWin, changed)
	}
	_ = seq
	_ = c
}

// sortedRects is kept so deterministic ordering is available for tests.
func sortedRects(rects []rect) []rect {
	out := append([]rect(nil), rects...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		return out[i].X < out[j].X
	})
	return out
}
