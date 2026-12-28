package spice

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
)

const (
	displayPixmapCacheID     = 1
	displayPixmapCachePixels = 16 << 20 // 64 MiB of 32-bit pixels
	displayGLZDictID         = 1
	displayGLZWindowPixels   = 4 << 20 // 16 MiB of 32-bit pixels
	displayMaxDirty          = 16
)

type surface struct {
	id      uint32
	width   int
	height  int
	format  uint32
	primary bool
	pix     []byte
}

type dirtyRect struct{ x, y, w, h int }

type display struct {
	client *Client
	cc     *channelConn

	mu         sync.Mutex
	width      int
	height     int
	pix        []byte
	sized      bool
	dirty      []dirtyRect
	surfaces   map[uint32]*surface
	primary    *surface
	images     map[uint64]*cacheEntry
	cacheBytes int
	palettes   map[uint64]*palette
	glz        *glzWindow
	changed    bool
}

func newDisplay(client *Client, cc *channelConn) *display {
	return &display{
		client:   client,
		cc:       cc,
		surfaces: make(map[uint32]*surface),
		images:   make(map[uint64]*cacheEntry),
		palettes: make(map[uint64]*palette),
		glz:      newGLZWindow(),
	}
}

func (d *display) start(ctx context.Context, reply *linkReply) error {
	var msg [14]byte
	msg[0] = displayPixmapCacheID
	binary.LittleEndian.PutUint64(msg[1:9], uint64(displayPixmapCachePixels))
	msg[9] = displayGLZDictID
	binary.LittleEndian.PutUint32(msg[10:14], uint32(displayGLZWindowPixels))
	if err := d.cc.writeFrame(msgcDisplayInit, msg[:]); err != nil {
		return err
	}
	return nil
}

func (d *display) Size() (int, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.width, d.height
}

func (d *display) Snapshot(dst []byte) ([]byte, int, int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dst = append(dst[:0], d.pix...)
	return dst, d.width, d.height
}

func (d *display) Present(dst Presenter) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.sized && len(d.dirty) == 0 {
		return false
	}
	if d.sized {
		dst.Resize(d.width, d.height)
		d.sized = false
	}
	for _, r := range d.dirty {
		if r.w <= 0 || r.h <= 0 || d.width <= 0 || d.height <= 0 {
			continue
		}
		off := (r.y*d.width + r.x) * 4
		dst.Update(r.x, r.y, r.w, r.h, d.pix[off:], d.width*4)
	}
	d.dirty = d.dirty[:0]
	return true
}

func (d *display) markDirty(r clipRect) {
	rect := dirtyRect{r.x1, r.y1, r.x2 - r.x1, r.y2 - r.y1}
	if rect.w <= 0 || rect.h <= 0 {
		return
	}
	if len(d.dirty) >= displayMaxDirty {
		x1, y1, x2, y2 := d.dirty[0].x, d.dirty[0].y, d.dirty[0].x+d.dirty[0].w, d.dirty[0].y+d.dirty[0].h
		for _, o := range d.dirty[1:] {
			x1, y1 = min(x1, o.x), min(y1, o.y)
			x2, y2 = max(x2, o.x+o.w), max(y2, o.y+o.h)
		}
		x1, y1 = min(x1, rect.x), min(y1, rect.y)
		x2, y2 = max(x2, rect.x+rect.w), max(y2, rect.y+rect.h)
		d.dirty = append(d.dirty[:0], dirtyRect{x1, y1, x2 - x1, y2 - y1})
		return
	}
	d.dirty = append(d.dirty, rect)
}

func (d *display) handle(typ uint16, data []byte) error {
	d.mu.Lock()
	d.changed = false
	err := d.handleLocked(typ, data)
	changed := d.changed
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if changed {
		d.client.frameChanged()
	}
	return nil
}

func (d *display) createSurface(id uint32, width, height int, format uint32, primary bool) error {
	if width <= 0 || height <= 0 || width > maxDecodeDimension || height > maxDecodeDimension {
		return fmt.Errorf("spice: bad surface size %dx%d", width, height)
	}
	if int64(width)*int64(height) > maxDecodePixels {
		return fmt.Errorf("spice: surface %dx%d is too large", width, height)
	}
	s := &surface{
		id:      id,
		width:   width,
		height:  height,
		format:  format,
		primary: primary,
		pix:     make([]byte, width*height*4),
	}
	if old := d.surfaces[id]; old != nil && old.primary && d.primary == old {
		d.primary = nil
	}
	if primary {
		if d.primary != nil && d.primary != d.surfaces[id] {
			d.primary.primary = false
		}
		d.primary = s
		d.width, d.height = width, height
		d.pix = s.pix
		d.sized = true
		d.dirty = append(d.dirty[:0], dirtyRect{0, 0, width, height})
		d.changed = true
	}
	d.surfaces[id] = s
	return nil
}

func (d *display) destroySurface(id uint32) {
	s := d.surfaces[id]
	if s == nil {
		return
	}
	if d.primary == s {
		d.primary = nil
	}
	delete(d.surfaces, id)
}

func (d *display) handleLocked(typ uint16, data []byte) error {
	r := newMsgReader(data)
	switch typ {
	case msgDisplayMode:
		xres := r.u32()
		yres := r.u32()
		bits := r.u32()
		if r.err != nil {
			return r.err
		}
		format := uint32(surfaceFmt32xRGB)
		if bits != 32 {
			format = surfaceFmt16_555
		}
		return d.createSurface(0, int(xres), int(yres), format, true)
	case msgDisplayMark:
		return nil
	case msgDisplayReset:
		if d.primary != nil {
			clear(d.primary.pix)
			d.markDirty(clipRect{0, 0, d.primary.width, d.primary.height})
			d.changed = true
		}
		clear(d.palettes)
		return nil
	case msgDisplayCopyBits:
		base := parseDisplayBase(r)
		p := r.point()
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		d.drawCopyBits(surf, base, int(p.x), int(p.y))
		d.changed = true
		return nil
	case msgDisplayInvalList:
		count := int(r.u16())
		if r.err != nil {
			return r.err
		}
		if !r.need(count * 9) {
			return r.err
		}
		for i := 0; i < count; i++ {
			rt := r.u8()
			id := r.u64()
			if rt == 1 { // PIXMAP
				d.removeCache(id)
			}
		}
		return r.err
	case msgDisplayInvalAllPixmaps:
		wait := int(r.u8())
		if !r.need(wait * 10) {
			return r.err
		}
		d.clearImageCache()
		return r.err
	case msgDisplayInvalPalette:
		id := r.u64()
		if r.err == nil {
			delete(d.palettes, id)
		}
		return r.err
	case msgDisplayInvalAllPalettes:
		clear(d.palettes)
		return r.err
	case msgDisplaySurfaceCreate:
		id := r.u32()
		w := r.u32()
		h := r.u32()
		format := r.u32()
		flags := r.u32()
		if r.err != nil {
			return r.err
		}
		return d.createSurface(id, int(w), int(h), format, flags&surfaceFlagPrimary != 0)
	case msgDisplaySurfaceDestroy:
		id := r.u32()
		if r.err == nil {
			d.destroySurface(id)
		}
		return r.err
	case msgDisplayMonitorsConfig:
		return nil
	case msgDisplayDrawFill:
		base := parseDisplayBase(r)
		brush, err := d.parseBrush(r)
		if err != nil {
			return err
		}
		rop := r.u16()
		mask, err := d.parseMask(r)
		if err != nil {
			return err
		}
		if r.err != nil {
			return r.err
		}
		if surf := d.surfaces[base.surfaceID]; surf != nil {
			d.drawFill(surf, base, mask, &brush, rop)
			d.changed = true
		}
		return nil
	case msgDisplayDrawCopy, msgDisplayDrawBlend:
		base := parseDisplayBase(r)
		return d.handleCopy(r, base, typ == msgDisplayDrawBlend)
	case msgDisplayDrawOpaque:
		base := parseDisplayBase(r)
		ptr := r.u32()
		srcArea := r.rect()
		brush, err := d.parseBrush(r)
		if err != nil {
			return err
		}
		rop := r.u16()
		r.u8() // scale_mode
		mask, err := d.parseMask(r)
		if err != nil {
			return err
		}
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		src, err := d.parseImage(r, ptr, false)
		if err != nil {
			return err
		}
		d.drawOpaque(surf, base, mask, src, srcArea, &brush, rop)
		d.changed = true
		return nil
	case msgDisplayDrawBlackness, msgDisplayDrawWhiteness, msgDisplayDrawInvers:
		base := parseDisplayBase(r)
		mask, err := d.parseMask(r)
		if err != nil {
			return err
		}
		if r.err != nil {
			return r.err
		}
		if surf := d.surfaces[base.surfaceID]; surf != nil {
			switch typ {
			case msgDisplayDrawBlackness:
				d.drawSolidMasked(surf, base, mask, 0, false)
			case msgDisplayDrawWhiteness:
				d.drawSolidMasked(surf, base, mask, 0xffffffff, false)
			default:
				d.drawSolidMasked(surf, base, mask, 0, true)
			}
			d.changed = true
		}
		return nil
	case msgDisplayDrawTransparent:
		base := parseDisplayBase(r)
		ptr := r.u32()
		srcArea := r.rect()
		r.u32() // src_color
		trueColor := r.u32()
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		src, err := d.parseImage(r, ptr, false)
		if err != nil {
			return err
		}
		d.drawTransparent(surf, base, src, srcArea, trueColor)
		d.changed = true
		return nil
	case msgDisplayDrawAlphaBlend:
		base := parseDisplayBase(r)
		flags := r.u8()
		alpha := r.u8()
		ptr := r.u32()
		srcArea := r.rect()
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		// Decode even when alpha == 0 so CACHE_ME pixmaps, palettes, and GLZ
		// dictionary entries remain synchronized with the server.
		src, err := d.parseImage(r, ptr, false)
		if err != nil {
			return err
		}
		if alpha == 0 {
			return nil
		}
		d.drawAlphaBlend(surf, base, src, srcArea, flags, alpha)
		d.changed = true
		return nil
	case msgDisplayDrawRop3:
		base := parseDisplayBase(r)
		ptr := r.u32()
		srcArea := r.rect()
		brush, err := d.parseBrush(r)
		if err != nil {
			return err
		}
		rop3 := r.u8()
		r.u8() // scale_mode
		mask, err := d.parseMask(r)
		if err != nil {
			return err
		}
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		src, err := d.parseImage(r, ptr, false)
		if err != nil {
			return err
		}
		d.drawRop3(surf, base, mask, src, srcArea, &brush, rop3)
		d.changed = true
		return nil
	case msgDisplayDrawText:
		base := parseDisplayBase(r)
		strPtr := r.u32()
		backArea := r.rect()
		fore, err := d.parseBrush(r)
		if err != nil {
			return err
		}
		back, err := d.parseBrush(r)
		if err != nil {
			return err
		}
		r.u16() // fore_mode
		r.u16() // back_mode
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		d.drawText(surf, base, r, strPtr, backArea, &fore, &back)
		d.changed = true
		return nil
	case msgDisplayDrawStroke:
		base := parseDisplayBase(r)
		pathPtr := r.u32()
		// LineAttr: flags; when styled, style_nseg and style pointer.
		lineFlags := r.u8()
		if lineFlags&(1<<3) != 0 {
			nseg := r.u8()
			stylePtr := r.u32()
			if nseg > 0 && stylePtr != 0 {
				sr := r.at(stylePtr)
				if sr.err == nil {
					sr.skip(int(nseg) * 4)
				}
			}
		}
		brush, err := d.parseBrush(r)
		if err != nil {
			return err
		}
		foreMode := r.u16()
		r.u16() // back_mode
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		d.drawStroke(surf, base, r, pathPtr, &brush, foreMode)
		d.changed = true
		return nil
	case msgDisplayDrawComposite:
		base := parseDisplayBase(r)
		flags := r.u32()
		srcPtr := r.u32()
		var maskPtr uint32
		if flags&(1<<19) != 0 {
			maskPtr = r.u32()
		}
		var srcT, maskT [6]int32
		if flags&(1<<20) != 0 {
			for i := range srcT {
				srcT[i] = int32(r.u32())
			}
		}
		if flags&(1<<21) != 0 {
			for i := range maskT {
				maskT[i] = int32(r.u32())
			}
		}
		srcX, srcY := r.point16()
		maskX, maskY := r.point16()
		if r.err != nil {
			return r.err
		}
		surf := d.surfaces[base.surfaceID]
		if surf == nil {
			return nil
		}
		src, err := d.parseImage(r, srcPtr, false)
		if err != nil {
			return err
		}
		var mask *imageRef
		if flags&(1<<19) != 0 && maskPtr != 0 {
			mask, err = d.parseImage(r, maskPtr, false)
			if err != nil {
				return err
			}
		}
		d.drawComposite(surf, base, r, flags, src, mask, srcT, maskT, int(srcX), int(srcY), int(maskX), int(maskY))
		d.changed = true
		return nil
	case msgDisplayStreamCreate, msgDisplayStreamData, msgDisplayStreamClip,
		msgDisplayStreamDestroy, msgDisplayStreamDestroyAll, msgDisplayStreamDataSized,
		msgDisplayQuality, 319, 320, 321, 323:
		return nil
	default:
		return nil
	}
}

func (d *display) handleCopy(r *msgReader, base displayBase, blend bool) error {
	ptr := r.u32()
	srcArea := r.rect()
	rop := r.u16()
	r.u8() // scale_mode
	mask, err := d.parseMask(r)
	if err != nil {
		return err
	}
	if r.err != nil {
		return r.err
	}
	surf := d.surfaces[base.surfaceID]
	if surf == nil {
		return nil
	}
	src, err := d.parseImage(r, ptr, false)
	if err != nil {
		return err
	}
	if blend {
		// DrawBlend uses the same descriptor as Copy; the operation is
		// determined by the ROP descriptor.
	}
	d.drawCopy(surf, base, mask, src, srcArea, rop)
	d.changed = true
	return nil
}
