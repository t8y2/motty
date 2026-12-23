package spice

const (
	roleSrc = iota
	roleBrush
	roleDest
)

type ropFunc func(src, dst uint32) uint32

var invertMasks = [3]uint16{ropdInversSrc, ropdInversBrush, ropdInversDest}

func ropdToFunc(desc uint16, srcRole, destRole int) ropFunc {
	invertSrc := desc&invertMasks[srcRole] != 0
	invertDest := desc&invertMasks[destRole] != 0
	invertRes := desc&ropdInversRes != 0
	op := desc &^ (ropdInversSrc | ropdInversBrush | ropdInversDest | ropdInversRes)
	return func(src, dst uint32) uint32 {
		if invertSrc {
			src = ^src
		}
		if invertDest {
			dst = ^dst
		}
		var r uint32
		switch {
		case op&ropdOpPut != 0:
			r = src
		case op&ropdOpOr != 0:
			r = src | dst
		case op&ropdOpAnd != 0:
			r = src & dst
		case op&ropdOpXor != 0:
			r = src ^ dst
		case op&ropdOpBlackness != 0:
			r = 0
		case op&ropdOpWhiteness != 0:
			r = ^uint32(0)
		case op&ropdOpInvers != 0:
			r = ^dst
		default:
			r = src
		}
		if invertRes {
			r = ^r
		}
		return r
	}
}

func isCopyRop(desc uint16, srcRole, destRole int) bool {
	op := desc &^ (ropdInversSrc | ropdInversBrush | ropdInversDest | ropdInversRes)
	if op != ropdOpPut {
		return false
	}
	if desc&ropdInversRes != 0 {
		return false
	}
	if desc&invertMasks[srcRole] != 0 {
		return false
	}
	if desc&invertMasks[destRole] != 0 {
		return false
	}
	return true
}

// brushPixel returns the brush's 32-bit BGRA word for destination pixel x,y.
func brushPixel(b *brushRef, x, y int) (uint32, bool) {
	switch b.typ {
	case brushTypeSolid:
		return colorWord(b.color), true
	case brushTypePattern:
		if b.pattern == nil {
			return 0, false
		}
		tw, th := b.pattern.dims()
		if tw <= 0 || th <= 0 {
			return 0, false
		}
		px := (x - int(b.posX)) % tw
		if px < 0 {
			px += tw
		}
		py := (y - int(b.posY)) % th
		if py < 0 {
			py += th
		}
		return b.pattern.at(px, py)
	default:
		// NONE still participates in ROPs as color zero.
		return 0, true
	}
}

func (d *display) regionFor(surf *surface, base displayBase) []clipRect {
	return base.clip.rectsFor(base.box, surf.width, surf.height)
}

func (d *display) markDrawn(surf *surface, r clipRect) {
	if surf == d.primary && r.x2 > r.x1 && r.y2 > r.y1 {
		d.markDirty(r)
	}
}

func (d *display) drawFill(surf *surface, base displayBase, mask maskRef, brush *brushRef, ropDesc uint16) {
	rop := ropdToFunc(ropDesc, roleBrush, roleDest)
	boxX, boxY := int(base.box.left), int(base.box.top)
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				if !mask.allows(x, y, boxX, boxY) {
					continue
				}
				sp, ok := brushPixel(brush, x, y)
				if !ok {
					continue
				}
				dst := pixAt(surf.pix, surf.width, x, y)
				putPix(surf.pix, surf.width, x, y, rop(sp, dst))
			}
		}
		d.markDrawn(surf, r)
	}
}

func mapSourceCoord(lx, ly, bw, bh int, srcArea rect) (int, int) {
	sw := int(srcArea.right - srcArea.left)
	sh := int(srcArea.bottom - srcArea.top)
	if bw <= 0 || bh <= 0 {
		return 0, 0
	}
	if bw == sw && bh == sh {
		return int(srcArea.left) + lx, int(srcArea.top) + ly
	}
	sx := int(srcArea.left) + (lx*sw)/bw
	sy := int(srcArea.top) + (ly*sh)/bh
	return sx, sy
}

func (d *display) drawCopy(surf *surface, base displayBase, mask maskRef, src *imageRef, srcArea rect, ropDesc uint16) {
	if src == nil {
		return
	}
	rop := ropdToFunc(ropDesc, roleSrc, roleDest)
	plain := isCopyRop(ropDesc, roleSrc, roleDest)
	boxX, boxY := int(base.box.left), int(base.box.top)
	bw := int(base.box.right - base.box.left)
	bh := int(base.box.bottom - base.box.top)
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				if !mask.allows(x, y, boxX, boxY) {
					continue
				}
				sx, sy := mapSourceCoord(x-boxX, y-boxY, bw, bh, srcArea)
				sp, ok := src.at(sx, sy)
				if !ok {
					continue
				}
				if plain {
					putPix(surf.pix, surf.width, x, y, sp)
				} else {
					dst := pixAt(surf.pix, surf.width, x, y)
					putPix(surf.pix, surf.width, x, y, rop(sp, dst))
				}
			}
		}
		d.markDrawn(surf, r)
	}
}

func (d *display) drawOpaque(surf *surface, base displayBase, mask maskRef, src *imageRef, srcArea rect, brush *brushRef, ropDesc uint16) {
	if src == nil {
		return
	}
	// Brush is the ROP's "src" operand; the image is its "dest" operand.
	rop := ropdToFunc(ropDesc, roleBrush, roleSrc)
	boxX, boxY := int(base.box.left), int(base.box.top)
	bw := int(base.box.right - base.box.left)
	bh := int(base.box.bottom - base.box.top)
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				if !mask.allows(x, y, boxX, boxY) {
					continue
				}
				tmp := pixAt(surf.pix, surf.width, x, y)
				sx, sy := mapSourceCoord(x-boxX, y-boxY, bw, bh, srcArea)
				if sp, ok := src.at(sx, sy); ok {
					tmp = sp
				}
				bp, ok := brushPixel(brush, x, y)
				if !ok {
					continue
				}
				putPix(surf.pix, surf.width, x, y, rop(bp, tmp))
			}
		}
		d.markDrawn(surf, r)
	}
}

func (d *display) drawSolidMasked(surf *surface, base displayBase, mask maskRef, color uint32, invert bool) {
	boxX, boxY := int(base.box.left), int(base.box.top)
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				if !mask.allows(x, y, boxX, boxY) {
					continue
				}
				if invert {
					putPix(surf.pix, surf.width, x, y, ^pixAt(surf.pix, surf.width, x, y))
				} else {
					putPix(surf.pix, surf.width, x, y, color)
				}
			}
		}
		d.markDrawn(surf, r)
	}
}

func (d *display) drawTransparent(surf *surface, base displayBase, src *imageRef, srcArea rect, trueColor uint32) {
	if src == nil {
		return
	}
	key := trueColor & 0xffffff
	boxX, boxY := int(base.box.left), int(base.box.top)
	bw := int(base.box.right - base.box.left)
	bh := int(base.box.bottom - base.box.top)
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				sx, sy := mapSourceCoord(x-boxX, y-boxY, bw, bh, srcArea)
				sp, ok := src.at(sx, sy)
				if !ok {
					continue
				}
				if sp&0xffffff != key {
					putPix(surf.pix, surf.width, x, y, sp)
				}
			}
		}
		d.markDrawn(surf, r)
	}
}

// blendOver blends straight-alpha source sp with effective alpha sa over dst.
func blendOver(sp uint32, sa byte, dst uint32, destAlpha bool) uint32 {
	if sa == 0 {
		return dst
	}
	da := byte(255)
	if destAlpha {
		da = byte(dst >> 24)
	}
	// Treat a transparent destination as no contribution.
	sr, sg, sb := int((sp>>16)&0xff), int((sp>>8)&0xff), int(sp&0xff)
	dr, dg, db := int((dst>>16)&0xff), int((dst>>8)&0xff), int(dst&0xff)
	if destAlpha && da == 0 {
		outA := sa
		if outA == 255 {
			return (uint32(255) << 24) | (uint32(sr) << 16) | (uint32(sg) << 8) | uint32(sb)
		}
		r := (sr*int(sa) + 127) / 255
		g := (sg*int(sa) + 127) / 255
		b := (sb*int(sa) + 127) / 255
		return (uint32(outA) << 24) | (uint32(r) << 16) | (uint32(g) << 8) | uint32(b)
	}
	saI, daI := int(sa), int(da)
	inv := 255 - saI
	dWeight := (daI * inv) / 255
	outA := saI + dWeight
	if outA <= 0 {
		return 0
	}
	r := (sr*saI + dr*dWeight) / outA
	g := (sg*saI + dg*dWeight) / outA
	b := (sb*saI + db*dWeight) / outA
	var a byte
	if destAlpha {
		a = byte(outA)
	}
	return (uint32(a) << 24) | (uint32(r) << 16) | (uint32(g) << 8) | uint32(b)
}

func (d *display) drawAlphaBlend(surf *surface, base displayBase, src *imageRef, srcArea rect, alphaFlags uint8, alpha byte) {
	if src == nil || alpha == 0 {
		return
	}
	destHasAlpha := surf.format == surfaceFmt32ARGB || alphaFlags&1 != 0
	srcHasAlpha := alphaFlags&2 != 0
	boxX, boxY := int(base.box.left), int(base.box.top)
	bw := int(base.box.right - base.box.left)
	bh := int(base.box.bottom - base.box.top)
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				sx, sy := mapSourceCoord(x-boxX, y-boxY, bw, bh, srcArea)
				sp, ok := src.at(sx, sy)
				if !ok {
					continue
				}
				sa := byte(sp >> 24)
				if src.surf != nil && !srcHasAlpha {
					sa = 255
				}
				sa = byte(int(sa) * int(alpha) / 255)
				dst := pixAt(surf.pix, surf.width, x, y)
				putPix(surf.pix, surf.width, x, y, blendOver(sp, sa, dst, destHasAlpha))
			}
		}
		d.markDrawn(surf, r)
	}
}

func (d *display) drawRop3(surf *surface, base displayBase, mask maskRef, src *imageRef, srcArea rect, brush *brushRef, rop3 uint8) {
	if src == nil {
		return
	}
	boxX, boxY := int(base.box.left), int(base.box.top)
	bw := int(base.box.right - base.box.left)
	bh := int(base.box.bottom - base.box.top)
	rop := func(p, s, dst uint32) uint32 {
		var out uint32
		for bit := uint(0); bit < 32; bit++ {
			pb := (p >> bit) & 1
			sb := (s >> bit) & 1
			db := (dst >> bit) & 1
			idx := (pb << 2) | (sb << 1) | db
			out |= ((uint32(rop3) >> idx) & 1) << bit
		}
		return out
	}
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				if !mask.allows(x, y, boxX, boxY) {
					continue
				}
				sx, sy := mapSourceCoord(x-boxX, y-boxY, bw, bh, srcArea)
				sp, ok := src.at(sx, sy)
				if !ok {
					continue
				}
				pp, ok := brushPixel(brush, x, y)
				if !ok {
					continue
				}
				dst := pixAt(surf.pix, surf.width, x, y)
				putPix(surf.pix, surf.width, x, y, rop(pp, sp, dst))
			}
		}
		d.markDrawn(surf, r)
	}
}

func (d *display) drawCopyBits(surf *surface, base displayBase, srcX, srcY int) {
	for _, r := range d.regionFor(surf, base) {
		w, h := r.x2-r.x1, r.y2-r.y1
		tmp := make([]byte, w*h*4)
		valid := make([]bool, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dx, dy := r.x1+x, r.y1+y
				sx := srcX + (dx - int(base.box.left))
				sy := srcY + (dy - int(base.box.top))
				if sx < 0 || sy < 0 || sx >= surf.width || sy >= surf.height {
					continue
				}
				putPix(tmp, w, x, y, pixAt(surf.pix, surf.width, sx, sy))
				valid[y*w+x] = true
			}
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if valid[y*w+x] {
					putPix(surf.pix, surf.width, r.x1+x, r.y1+y, pixAt(tmp, w, x, y))
				}
			}
		}
		d.markDrawn(surf, r)
	}
}

type glyphMask struct {
	left, top, width, height int
	cov                      []byte
}

type rasterGlyph struct {
	renderX, renderY int32
	originX, originY int32
	width, height    int
	data             []byte
}

func parseString(root *msgReader, ptr uint32) ([]rasterGlyph, uint8, error) {
	r := root.at(ptr)
	if r.err != nil {
		return nil, 0, r.err
	}
	length := int(r.u16())
	flags := r.u8()
	if r.err != nil {
		return nil, 0, r.err
	}
	if length < 0 || length > 1<<16 {
		return nil, 0, protocolError("display: bad string length %d", length)
	}
	glyphs := make([]rasterGlyph, 0, length)
	// Each glyph is a pointer in the message buffer.
	for i := 0; i < length; i++ {
		gp := r.u32()
		if r.err != nil {
			return nil, 0, r.err
		}
		gr := root.at(gp)
		if gr.err != nil {
			return nil, 0, gr.err
		}
		var g rasterGlyph
		g.renderX = gr.i32()
		g.renderY = gr.i32()
		g.originX = gr.i32()
		g.originY = gr.i32()
		g.width = int(gr.u16())
		g.height = int(gr.u16())
		if gr.err != nil {
			return nil, 0, gr.err
		}
		if g.width < 0 || g.height < 0 || g.width > 16384 || g.height > 16384 {
			return nil, 0, protocolError("display: bad glyph size %dx%d", g.width, g.height)
		}
		bpp := 0
		switch {
		case flags&1 != 0:
			bpp = 1
		case flags&2 != 0:
			bpp = 4
		case flags&4 != 0:
			bpp = 8
		default:
			return nil, 0, protocolError("display: unsupported string flags %d", flags)
		}
		stride := (g.width*bpp + 7) / 8
		n := stride * g.height
		if !gr.need(n) {
			return nil, 0, gr.err
		}
		buf := gr.bytes(n)
		g.data = append([]byte(nil), buf...)
		glyphs = append(glyphs, g)
	}
	return glyphs, flags, nil
}

func buildGlyphMask(glyphs []rasterGlyph, flags uint8) *glyphMask {
	if len(glyphs) == 0 {
		return nil
	}
	minL, minT := int(0x7fffffff), int(0x7fffffff)
	maxR, maxB := int(-0x7fffffff), int(-0x7fffffff)
	for _, g := range glyphs {
		l := int(g.renderX + g.originX)
		t := int(g.renderY + g.originY)
		r := l + g.width
		b := t + g.height
		minL, minT = min(minL, l), min(minT, t)
		maxR, maxB = max(maxR, r), max(maxB, b)
	}
	w, h := maxR-minL, maxB-minT
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil
	}
	cov := make([]byte, w*h)
	bpp := 1
	if flags&2 != 0 {
		bpp = 4
	} else if flags&4 != 0 {
		bpp = 8
	}
	for _, g := range glyphs {
		l := int(g.renderX+g.originX) - minL
		t := int(g.renderY+g.originY) - minT
		if g.width == 0 || g.height == 0 {
			continue
		}
		stride := (g.width*bpp + 7) / 8
		for row := 0; row < g.height; row++ {
			// Glyph rows are stored bottom-up.
			srcRow := g.data[(g.height-1-row)*stride:]
			dy := t + row
			if dy < 0 || dy >= h {
				continue
			}
			for col := 0; col < g.width; col++ {
				dx := l + col
				if dx < 0 || dx >= w {
					continue
				}
				var c byte
				switch bpp {
				case 1:
					if (srcRow[col>>3]>>(7-uint(col&7)))&1 != 0 {
						c = 255
					}
				case 4:
					if col&1 == 0 {
						c = (srcRow[col>>1] >> 4) << 4
					} else {
						c = (srcRow[col>>1] & 0x0f) << 4
					}
				case 8:
					c = srcRow[col]
				}
				o := dy*w + dx
				if c > cov[o] {
					cov[o] = c
				}
			}
		}
	}
	return &glyphMask{left: minL, top: minT, width: w, height: h, cov: cov}
}

func (d *display) drawText(surf *surface, base displayBase, root *msgReader, strPtr uint32, backArea rect, fore, back *brushRef) {
	rects := d.regionFor(surf, base)
	if len(rects) == 0 {
		return
	}
	// Background first, clipped to the display region.
	if backArea.right > backArea.left && backArea.bottom > backArea.top {
		bgBox := rect{top: backArea.top, left: backArea.left, bottom: backArea.bottom, right: backArea.right}
		for _, r := range rects {
			x1, y1 := max(r.x1, int(bgBox.left)), max(r.y1, int(bgBox.top))
			x2, y2 := min(r.x2, int(bgBox.right)), min(r.y2, int(bgBox.bottom))
			for y := y1; y < y2; y++ {
				for x := x1; x < x2; x++ {
					bp, ok := brushPixel(back, x, y)
					if !ok {
						continue
					}
					putPix(surf.pix, surf.width, x, y, bp)
				}
			}
			d.markDrawn(surf, clipRect{x1, y1, x2, y2})
		}
	}
	glyphs, flags, err := parseString(root, strPtr)
	if err != nil {
		return
	}
	gm := buildGlyphMask(glyphs, flags)
	if gm == nil {
		return
	}
	hasAlphaDest := surf.format == surfaceFmt32ARGB
	for _, r := range rects {
		x1, y1 := max(r.x1, gm.left), max(r.y1, gm.top)
		x2, y2 := min(r.x2, gm.left+gm.width), min(r.y2, gm.top+gm.height)
		for y := y1; y < y2; y++ {
			for x := x1; x < x2; x++ {
				cov := gm.cov[(y-gm.top)*gm.width+(x-gm.left)]
				if cov == 0 {
					continue
				}
				fp, ok := brushPixel(fore, x, y)
				if !ok {
					continue
				}
				sa := byte(int(cov) * int(fp>>24) / 255)
				if fore.typ != brushTypePattern ||
					(fore.pattern != nil && fore.pattern.surf != nil && fore.pattern.surf.format != surfaceFmt32ARGB) {
					sa = cov
				}
				dst := pixAt(surf.pix, surf.width, x, y)
				putPix(surf.pix, surf.width, x, y, blendOver(fp, sa, dst, hasAlphaDest))
			}
		}
		d.markDrawn(surf, clipRect{x1, y1, x2, y2})
	}
}

type pathSeg struct {
	flags uint8
	pts   []pointFix
}

type pointFix struct{ x, y int32 }

func parsePath(root *msgReader, ptr uint32) ([]pathSeg, error) {
	r := root.at(ptr)
	if r.err != nil {
		return nil, r.err
	}
	n := int(r.u32())
	if n < 0 || n > 1<<16 {
		return nil, protocolError("display: bad path segment count %d", n)
	}
	segs := make([]pathSeg, 0, n)
	for i := 0; i < n; i++ {
		sp := r.u32()
		if r.err != nil {
			return nil, r.err
		}
		sr := root.at(sp)
		if sr.err != nil {
			return nil, sr.err
		}
		flags := sr.u8()
		count := int(sr.u32())
		if sr.err != nil {
			return nil, sr.err
		}
		if count < 0 || count > 1<<20 || sr.remaining() < count*8 {
			return nil, protocolError("display: bad path point count %d", count)
		}
		pts := make([]pointFix, count)
		for j := range pts {
			pts[j].x = sr.i32()
			pts[j].y = sr.i32()
		}
		segs = append(segs, pathSeg{flags: flags, pts: pts})
	}
	return segs, nil
}

func (d *display) drawStroke(surf *surface, base displayBase, root *msgReader, pathPtr uint32, brush *brushRef, foreMode uint16) {
	segs, err := parsePath(root, pathPtr)
	if err != nil {
		return
	}
	rects := d.regionFor(surf, base)
	if len(rects) == 0 {
		return
	}
	rop := ropdToFunc(foreMode, roleBrush, roleDest)
	inRegion := func(x, y int) bool {
		for _, r := range rects {
			if x >= r.x1 && x < r.x2 && y >= r.y1 && y < r.y2 {
				return true
			}
		}
		return false
	}
	plot := func(x, y int) {
		if !inRegion(x, y) {
			return
		}
		bp, ok := brushPixel(brush, x, y)
		if !ok {
			return
		}
		dst := pixAt(surf.pix, surf.width, x, y)
		putPix(surf.pix, surf.width, x, y, rop(bp, dst))
	}
	var line []pointFix
	var prev *pointFix
	lineTo := func(a, b pointFix) {
		x0, y0 := int(a.x>>4), int(a.y>>4)
		x1, y1 := int(b.x>>4), int(b.y>>4)
		dx, dy := absInt(x1-x0), -absInt(y1-y0)
		sx, sy := 1, 1
		if x0 > x1 {
			sx = -1
		}
		if y0 > y1 {
			sy = -1
		}
		err := dx + dy
		for {
			plot(x0, y0)
			if x0 == x1 && y0 == y1 {
				break
			}
			e2 := 2 * err
			if e2 >= dy {
				err += dy
				x0 += sx
			}
			if e2 <= dx {
				err += dx
				y0 += sy
			}
		}
	}
	flush := func() {
		for i := 1; i < len(line); i++ {
			lineTo(line[i-1], line[i])
		}
		line = line[:0]
		prev = nil
	}
	for _, seg := range segs {
		if seg.flags&1 != 0 { // BEGIN
			flush()
			line = append(line, seg.pts...)
			if len(seg.pts) > 0 {
				p := seg.pts[len(seg.pts)-1]
				prev = &p
			}
		} else if seg.flags&(1<<4) != 0 && prev != nil { // BEZIER
			for i := 0; i+2 < len(seg.pts); i += 3 {
				p0 := *prev
				p1, p2, p3 := seg.pts[i], seg.pts[i+1], seg.pts[i+2]
				steps := 16
				for s := 1; s <= steps; s++ {
					t := float64(s) / float64(steps)
					mt := 1 - t
					x := mt*mt*mt*float64(p0.x) + 3*mt*mt*t*float64(p1.x) + 3*mt*t*t*float64(p2.x) + t*t*t*float64(p3.x)
					y := mt*mt*mt*float64(p0.y) + 3*mt*mt*t*float64(p1.y) + 3*mt*t*t*float64(p2.y) + t*t*t*float64(p3.y)
					line = append(line, pointFix{int32(x), int32(y)})
				}
				prev = &p3
			}
		} else {
			line = append(line, seg.pts...)
			if len(seg.pts) > 0 {
				p := seg.pts[len(seg.pts)-1]
				prev = &p
			}
		}
		if seg.flags&2 != 0 { // END
			if seg.flags&(1<<3) != 0 && len(line) > 1 { // CLOSE
				line = append(line, line[0])
			}
			flush()
		}
	}
	flush()
	for _, r := range rects {
		d.markDrawn(surf, r)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

type rgba8888 struct{ r, g, b, a int }

func unpack(v uint32) rgba8888 {
	return rgba8888{int((v >> 16) & 0xff), int((v >> 8) & 0xff), int(v & 0xff), int((v >> 24) & 0xff)}
}

func pack(c rgba8888) uint32 {
	clamp := func(v int) uint32 {
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint32(v)
	}
	return clamp(c.r)<<16 | clamp(c.g)<<8 | clamp(c.b) | clamp(c.a)<<24
}

// compositePixel performs a subset of pixman's operators on straight alpha.
func compositePixel(op uint32, s rgba8888, maskA int, d rgba8888, destAlpha bool) rgba8888 {
	sa := s.a * maskA / 255
	da := d.a
	if !destAlpha {
		da = 255
	}
	sr, sg, sb := s.r, s.g, s.b
	dr, dg, db := d.r, d.g, d.b
	var out rgba8888
	switch op {
	case 0: // CLEAR
		return rgba8888{}
	case 1: // SRC
		if sa == 0 {
			return rgba8888{}
		}
		out = rgba8888{sr, sg, sb, sa}
	case 2: // DST
		if da == 0 {
			return rgba8888{}
		}
		out = rgba8888{dr, dg, db, da}
	case 3, 9, 10, 4, 5, 6, 7, 8: // OVER and alpha ops
		// Compute with generic Porter-Duff formulas where needed.
		switch op {
		case 3: // OVER
			sw, dw := sa*255, da*(255-sa)
			denom := sw + dw
			outA := denom / 255
			if outA == 0 {
				return rgba8888{}
			}
			out = rgba8888{
				(sr*sw + dr*dw) / denom,
				(sg*sw + dg*dw) / denom,
				(sb*sw + db*dw) / denom,
				outA,
			}
		case 9: // ATOP: src*da + dst*(1-sa)
			if da == 0 {
				return rgba8888{}
			}
			out = rgba8888{
				(sr*sa + dr*(255-sa)) / 255,
				(sg*sa + dg*(255-sa)) / 255,
				(sb*sa + db*(255-sa)) / 255,
				da,
			}
		case 10: // ATOP_REVERSE: dst*sa + src*(1-da)
			if sa == 0 {
				return rgba8888{}
			}
			out = rgba8888{
				(dr*da + sr*(255-da)) / 255,
				(dg*da + sg*(255-da)) / 255,
				(db*da + sb*(255-da)) / 255,
				sa,
			}
		case 5: // IN: src * da
			outA := sa * da / 255
			if outA == 0 {
				return rgba8888{}
			}
			out = rgba8888{sr, sg, sb, outA}
		case 6: // IN_REVERSE: dst * sa
			outA := da * sa / 255
			if outA == 0 {
				return rgba8888{}
			}
			out = rgba8888{dr, dg, db, outA}
		case 7: // OUT: src * (1-da)
			outA := sa * (255 - da) / 255
			if outA == 0 {
				return rgba8888{}
			}
			out = rgba8888{sr, sg, sb, outA}
		case 8: // OUT_REVERSE: dst * (1-sa)
			outA := da * (255 - sa) / 255
			if outA == 0 {
				return rgba8888{}
			}
			out = rgba8888{dr, dg, db, outA}
		default: // OVER_REVERSE
			sw, dw := sa*(255-da), da*255
			denom := sw + dw
			outA := denom / 255
			if outA == 0 {
				return rgba8888{}
			}
			out = rgba8888{
				(sr*sw + dr*dw) / denom,
				(sg*sw + dg*dw) / denom,
				(sb*sw + db*dw) / denom,
				outA,
			}
		}
	case 11: // XOR
		sw, dw := sa*(255-da), da*(255-sa)
		denom := sw + dw
		outA := denom / 255
		if outA == 0 {
			return rgba8888{}
		}
		out = rgba8888{
			(sr*sw + dr*dw) / denom,
			(sg*sw + dg*dw) / denom,
			(sb*sw + db*dw) / denom,
			outA,
		}
	case 12: // ADD
		outA := min(255, sa+da)
		if outA == 0 {
			return rgba8888{}
		}
		out = rgba8888{
			min(255, (sr*sa+dr*da)/outA),
			min(255, (sg*sa+dg*da)/outA),
			min(255, (sb*sa+db*da)/outA),
			outA,
		}
	case 13: // SATURATE
		saEff := min(sa, 255-da)
		outA := saEff + da
		if outA == 0 {
			return rgba8888{}
		}
		out = rgba8888{
			(sr*saEff + dr*da) / outA,
			(sg*saEff + dg*da) / outA,
			(sb*saEff + db*da) / outA,
			outA,
		}
	default:
		if sa == 0 {
			return rgba8888{}
		}
		out = rgba8888{sr, sg, sb, sa}
	}
	if !destAlpha {
		if out.a < 255 {
			out.r = out.r * out.a / 255
			out.g = out.g * out.a / 255
			out.b = out.b * out.a / 255
		}
		out.a = 0
	}
	return out
}

func repeatCoord(v, n, mode int) (int, bool) {
	if n <= 0 {
		return 0, false
	}
	if v >= 0 && v < n {
		return v, true
	}
	switch mode {
	case 1: // NORMAL
		v %= n
		if v < 0 {
			v += n
		}
		return v, true
	case 2: // REFLECT
		period := 2 * n
		v %= period
		if v < 0 {
			v += period
		}
		if v >= n {
			v = period - 1 - v
		}
		return v, true
	case 3: // PAD
		if v < 0 {
			return 0, true
		}
		return n - 1, true
	default:
		return 0, false
	}
}

func transformPoint(t [6]int32, x, y int) (int, int) {
	// pixman fixed-point transform, mapping destination to source coords.
	fx := int64(t[0])*int64(x) + int64(t[1])*int64(y) + int64(t[2])
	fy := int64(t[3])*int64(x) + int64(t[4])*int64(y) + int64(t[5])
	return int(fx >> 16), int(fy >> 16)
}

func surfaceHasAlpha(format uint32) bool {
	return format == surfaceFmt32ARGB || format == surfaceFmt8A || format == surfaceFmt1A
}

func opClearsOnZeroSrc(op uint32) bool {
	switch op {
	case 0, 1, 5, 6, 7, 10: // CLEAR, SRC, IN, IN_REVERSE, OUT, ATOP_REVERSE
		return true
	default:
		return false
	}
}

func (d *display) drawComposite(surf *surface, base displayBase, root *msgReader, flags uint32, src *imageRef, mask *imageRef, srcTransform, maskTransform [6]int32, srcOriginX, srcOriginY, maskOriginX, maskOriginY int) {
	if src == nil {
		return
	}
	op := flags & 0xff
	componentAlpha := flags&(1<<18) != 0
	hasMask := flags&(1<<19) != 0
	hasSrcT := flags&(1<<20) != 0
	hasMaskT := flags&(1<<21) != 0
	srcOpaque := flags&(1<<22) != 0
	maskOpaque := flags&(1<<23) != 0
	destOpaque := flags&(1<<24) != 0
	srcRepeat := int((flags >> 14) & 3)
	maskRepeat := int((flags >> 16) & 3)
	destAlpha := surfaceHasAlpha(surf.format) && !destOpaque
	boxX, boxY := int(base.box.left), int(base.box.top)
	sw, sh := src.dims()
	mw, mh := 0, 0
	if mask != nil {
		mw, mh = mask.dims()
	}
	for _, r := range d.regionFor(surf, base) {
		for y := r.y1; y < r.y2; y++ {
			for x := r.x1; x < r.x2; x++ {
				lx, ly := x-boxX, y-boxY
				var sx, sy int
				if hasSrcT {
					sx, sy = transformPoint(srcTransform, lx+srcOriginX, ly+srcOriginY)
				} else {
					sx, sy = srcOriginX+lx, srcOriginY+ly
				}
				var sc rgba8888
				if rx, ok := repeatCoord(sx, sw, srcRepeat); ok {
					if ry, ok := repeatCoord(sy, sh, srcRepeat); ok {
						if sp, ok := src.at(rx, ry); ok {
							sc = unpack(sp)
							if srcOpaque || (src.surf != nil && !surfaceHasAlpha(src.surf.format)) {
								sc.a = 255
							}
						}
					}
				}
				maskA := 255
				if hasMask && mask != nil {
					var mx, my int
					if hasMaskT {
						mx, my = transformPoint(maskTransform, lx+maskOriginX, ly+maskOriginY)
					} else {
						mx, my = maskOriginX+lx, maskOriginY+ly
					}
					mx, ok := repeatCoord(mx, mw, maskRepeat)
					if !ok {
						maskA = 0
					} else {
						my, ok = repeatCoord(my, mh, maskRepeat)
						if !ok {
							maskA = 0
						} else if mp, ok := mask.at(mx, my); ok {
							mc := unpack(mp)
							switch {
							case componentAlpha:
								maskA = (mc.r + mc.g + mc.b + 1) / 3
							case maskOpaque || (mask.surf != nil && !surfaceHasAlpha(mask.surf.format)):
								maskA = 255
							default:
								maskA = mc.a
							}
						} else {
							maskA = 0
						}
					}
				} else if hasMask {
					maskA = 0
				}
				if (sc.a == 0 || maskA == 0) && !opClearsOnZeroSrc(op) {
					continue
				}
				dp := pixAt(surf.pix, surf.width, x, y)
				dc := unpack(dp)
				if !destAlpha {
					dc.a = 255
				}
				out := compositePixel(op, sc, maskA, dc, destAlpha)
				putPix(surf.pix, surf.width, x, y, pack(out))
			}
		}
		d.markDrawn(surf, r)
	}
}
