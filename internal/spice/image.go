package spice

import (
	"fmt"

	"motty/internal/spice/quic"
)

const (
	maxCacheBytes   = 64 << 20
	maxCacheEntries = 1 << 16
	maxPalettes     = 4096
	maxClipRects    = 1 << 14
)

type cacheEntry struct {
	img      *decodedImage
	maskBits []byte
	maskW    int
	maskH    int
}

func (e *cacheEntry) size() int {
	n := 0
	if e.img != nil {
		n += len(e.img.Pix)
	}
	n += len(e.maskBits)
	return n
}

type imageRef struct {
	img  *decodedImage
	surf *surface

	maskBits []byte
	maskW    int
	maskH    int
}

func (ref *imageRef) dims() (int, int) {
	if ref == nil {
		return 0, 0
	}
	if ref.surf != nil {
		return ref.surf.width, ref.surf.height
	}
	if ref.img != nil {
		return ref.img.Width, ref.img.Height
	}
	return 0, 0
}

func (ref *imageRef) at(x, y int) (uint32, bool) {
	if ref == nil {
		return 0, false
	}
	if ref.surf != nil {
		if x < 0 || y < 0 || x >= ref.surf.width || y >= ref.surf.height {
			return 0, false
		}
		return pixAt(ref.surf.pix, ref.surf.width, x, y), true
	}
	if ref.img == nil {
		return 0, false
	}
	if x < 0 || y < 0 || x >= ref.img.Width || y >= ref.img.Height {
		return 0, false
	}
	return pixAt(ref.img.Pix, ref.img.Width, x, y), true
}

func pixAt(pix []byte, width, x, y int) uint32 {
	o := (y*width + x) * 4
	return uint32(pix[o]) | uint32(pix[o+1])<<8 | uint32(pix[o+2])<<16 | uint32(pix[o+3])<<24
}

func putPix(pix []byte, width, x, y int, v uint32) {
	o := (y*width + x) * 4
	pix[o] = byte(v)
	pix[o+1] = byte(v >> 8)
	pix[o+2] = byte(v >> 16)
	pix[o+3] = byte(v >> 24)
}

func colorWord(rgb uint32) uint32 {
	// Spice colors are 0x00RRGGBB; in BGRA memory order that is the same
	// 32-bit word on little-endian machines, with the alpha byte zero.
	return rgb & 0x00ffffff
}

func (d *display) parsePalette(r *msgReader, ptr uint32) (*palette, error) {
	if ptr == 0 {
		return nil, nil
	}
	pr := r.at(ptr)
	if pr.err != nil {
		return nil, pr.err
	}
	unique := pr.u64()
	n := int(pr.u16())
	if pr.err != nil {
		return nil, pr.err
	}
	if n > 65535 || pr.remaining() < n*4 {
		return nil, protocolError("display: bad palette size %d", n)
	}
	ents := make([]uint32, n)
	for i := range ents {
		ents[i] = pr.u32() & 0xffffff
	}
	if pr.err != nil {
		return nil, pr.err
	}
	return &palette{unique: unique, ents: ents}, nil
}

func (d *display) paletteFor(r *msgReader, flags uint8, cachedID uint64, ptr uint32) (*palette, error) {
	var pal *palette
	var err error
	if flags&bitmapFlagPalFromCache != 0 {
		pal = d.palettes[cachedID]
	} else if ptr != 0 {
		pal, err = d.parsePalette(r, ptr)
		if err != nil {
			return nil, err
		}
		if pal != nil && flags&bitmapFlagPalCacheMe != 0 && len(d.palettes) < maxPalettes {
			d.palettes[pal.unique] = pal
		}
	}
	return pal, nil
}

func (d *display) decodeImageData(r *msgReader, desc imageDescriptor) (*decodedImage, error) {
	switch desc.typ {
	case imageTypeQUIC:
		size := r.u32()
		data := r.bytes(int(size))
		if r.err != nil {
			return nil, r.err
		}
		im, err := quic.Decode(data)
		if err != nil {
			return nil, fmt.Errorf("spice: QUIC image: %w", err)
		}
		if im.Width != int(desc.width) || im.Height != int(desc.height) {
			return nil, fmt.Errorf("spice: QUIC image is %dx%d, want %dx%d", im.Width, im.Height, desc.width, desc.height)
		}
		return &decodedImage{Width: im.Width, Height: im.Height, Pix: im.Pix, HasAlpha: im.HasAlpha}, nil
	case imageTypeLZRGB:
		size := r.u32()
		data := r.bytes(int(size))
		if r.err != nil {
			return nil, r.err
		}
		img, err := decodeLZ(data, nil)
		if err != nil {
			return nil, err
		}
		return checkImageDims(img, desc)
	case imageTypeGLZRGB:
		size := r.u32()
		data := r.bytes(int(size))
		if r.err != nil {
			return nil, r.err
		}
		img, err := d.glz.decode(data, nil)
		if err != nil {
			return nil, err
		}
		return checkImageDims(img, desc)
	case imageTypeZlibGLZ:
		glzSize := r.u32()
		dataSize := r.u32()
		data := r.bytes(int(dataSize))
		if r.err != nil {
			return nil, r.err
		}
		img, err := d.glz.decodeZlibGLZ(glzSize, data, nil)
		if err != nil {
			return nil, err
		}
		return checkImageDims(img, desc)
	case imageTypeJPEG:
		size := r.u32()
		data := r.bytes(int(size))
		if r.err != nil {
			return nil, r.err
		}
		return decodeJPEG(data, int(desc.width), int(desc.height))
	case imageTypeJPEGAlpha:
		flags := r.u8()
		jpegSize := r.u32()
		dataSize := r.u32()
		if jpegSize > dataSize {
			return nil, protocolError("display: JPEG_ALPHA jpeg size exceeds data size")
		}
		data := r.bytes(int(dataSize))
		if r.err != nil {
			return nil, r.err
		}
		return decodeJPEGAlpha(data[:jpegSize], data[jpegSize:], flags, int(desc.width), int(desc.height))
	case imageTypeLZ4:
		size := r.u32()
		data := r.bytes(int(size))
		if r.err != nil {
			return nil, r.err
		}
		return decodeLZ4(data, int(desc.width), int(desc.height))
	case imageTypeLZPLT:
		flags := r.u8()
		dataSize := r.u32()
		var pal *palette
		var err error
		if flags&bitmapFlagPalFromCache != 0 {
			pal = d.palettes[r.u64()]
		} else {
			ptr := r.u32()
			pal, err = d.parsePalette(r, ptr)
			if err != nil {
				return nil, err
			}
			if pal != nil && flags&bitmapFlagPalCacheMe != 0 && len(d.palettes) < maxPalettes {
				d.palettes[pal.unique] = pal
			}
		}
		data := r.bytes(int(dataSize))
		if r.err != nil {
			return nil, r.err
		}
		img, err := decodeLZ(data, pal)
		if err != nil {
			return nil, err
		}
		return checkImageDims(img, desc)
	case imageTypeBitmap:
		format := r.u8()
		flags := r.u8()
		width := int(r.u32())
		height := int(r.u32())
		stride := int(r.u32())
		var pal *palette
		var err error
		if flags&bitmapFlagPalFromCache != 0 {
			pal = d.palettes[r.u64()]
		} else {
			ptr := r.u32()
			pal, err = d.parsePalette(r, ptr)
			if err != nil {
				return nil, err
			}
			if pal != nil && flags&bitmapFlagPalCacheMe != 0 && len(d.palettes) < maxPalettes {
				d.palettes[pal.unique] = pal
			}
		}
		if height < 0 || stride < 0 || int64(stride)*int64(height) > int64(len(r.buf)) {
			return nil, protocolError("display: bad bitmap stride %d height %d", stride, height)
		}
		var ents []uint32
		if pal != nil {
			ents = pal.ents
		}
		if r.err != nil {
			return nil, r.err
		}
		// The pixel data is inline and its size depends on stride*height.
		if stride*height > 0 && !r.need(stride*height) {
			return nil, r.err
		}
		data := r.bytes(stride * height)
		return decodeRawBitmap(format, flags, width, height, stride, data, ents)
	default:
		return nil, fmt.Errorf("spice: unsupported image type %d", desc.typ)
	}
}

func checkImageDims(img *decodedImage, desc imageDescriptor) (*decodedImage, error) {
	if img.Width != int(desc.width) || img.Height != int(desc.height) {
		return nil, fmt.Errorf("spice: image is %dx%d, want %dx%d", img.Width, img.Height, desc.width, desc.height)
	}
	return img, nil
}

type imageDescriptor struct {
	id     uint64
	typ    uint8
	flags  uint8
	width  uint32
	height uint32
}

func readImageDescriptor(r *msgReader) imageDescriptor {
	return imageDescriptor{
		id:     r.u64(),
		typ:    r.u8(),
		flags:  r.u8(),
		width:  r.u32(),
		height: r.u32(),
	}
}

// parseImage decodes the image at offset. When wantMask is true, a 1-bit
// bitmap is decoded as a mask (and a cached entry's mask is returned).
func (d *display) parseImage(root *msgReader, offset uint32, wantMask bool) (*imageRef, error) {
	if offset == 0 {
		return nil, protocolError("display: null image pointer")
	}
	r := root.at(offset)
	if r.err != nil {
		return nil, r.err
	}
	desc := readImageDescriptor(r)
	if r.err != nil {
		return nil, r.err
	}
	switch desc.typ {
	case imageTypeFromCache, imageTypeFromCacheLossless:
		entry := d.images[desc.id]
		if entry == nil {
			return nil, fmt.Errorf("spice: cached image %d is not present", desc.id)
		}
		if wantMask {
			if entry.maskBits == nil {
				return nil, fmt.Errorf("spice: cached image %d is not a mask", desc.id)
			}
			return &imageRef{maskBits: entry.maskBits, maskW: entry.maskW, maskH: entry.maskH}, nil
		}
		if entry.img == nil {
			return nil, fmt.Errorf("spice: cached image %d has no picture", desc.id)
		}
		return &imageRef{img: entry.img}, nil
	case imageTypeSurface:
		id := r.u32()
		if r.err != nil {
			return nil, r.err
		}
		surf := d.surfaces[id]
		if surf == nil {
			return nil, fmt.Errorf("spice: surface image refers to unknown surface %d", id)
		}
		return &imageRef{surf: surf}, nil
	}
	if wantMask && desc.typ == imageTypeBitmap {
		// Handle mask decoding without building a colored image.
		format := r.u8()
		flags := r.u8()
		width := int(r.u32())
		height := int(r.u32())
		stride := int(r.u32())
		if r.err != nil {
			return nil, r.err
		}
		if flags&bitmapFlagPalFromCache != 0 {
			r.u64()
		} else {
			r.skip(4)
		}
		if height < 0 || stride < 0 || int64(stride)*int64(height) > int64(len(r.buf)) {
			return nil, protocolError("display: bad mask bitmap geometry")
		}
		if !r.need(stride * height) {
			return nil, r.err
		}
		data := r.bytes(stride * height)
		maskBits, err := decodeMaskBitmap(format, flags, width, height, stride, data)
		if err != nil {
			// Non-1-bit masks are not supported; the reference clips the draw.
			return nil, err
		}
		ref := &imageRef{maskBits: maskBits, maskW: width, maskH: height}
		d.cachePut(desc, &cacheEntry{maskBits: maskBits, maskW: width, maskH: height})
		return ref, nil
	}
	img, err := d.decodeImageData(r, desc)
	if err != nil {
		return nil, err
	}
	if desc.flags&(imageFlagCacheMe|imageFlagCacheReplaceMe) != 0 {
		entry := d.images[desc.id]
		if entry == nil || desc.flags&imageFlagCacheReplaceMe != 0 {
			entry = &cacheEntry{}
		}
		entry.img = img
		if entry.maskBits == nil {
			// No mask form unless one was cached earlier.
		}
		d.storeCache(desc.id, entry)
	}
	return &imageRef{img: img}, nil
}

func (d *display) cachePut(desc imageDescriptor, entry *cacheEntry) {
	if desc.flags&(imageFlagCacheMe|imageFlagCacheReplaceMe) != 0 {
		d.storeCache(desc.id, entry)
	}
}

func (d *display) storeCache(id uint64, entry *cacheEntry) {
	if old := d.images[id]; old != nil {
		d.cacheBytes -= old.size()
		if old.img != nil && entry != nil && old.maskBits != nil && entry.maskBits == nil {
			entry.maskBits, entry.maskW, entry.maskH = old.maskBits, old.maskW, old.maskH
		}
	}
	if len(d.images) >= maxCacheEntries && d.images[id] == nil {
		// Refuse to grow without bound.
		return
	}
	if entry != nil && entry.img != nil {
		if entry.maskBits == nil && d.images[id] != nil {
			if old := d.images[id]; old != nil && old.maskBits != nil {
				entry.maskBits, entry.maskW, entry.maskH = old.maskBits, old.maskW, old.maskH
			}
		}
	}
	prevBytes := 0
	if old := d.images[id]; old != nil {
		prevBytes = old.size()
	}
	sz := 0
	if entry != nil {
		sz = entry.size()
	}
	if d.cacheBytes-prevBytes+sz > maxCacheBytes {
		return
	}
	d.images[id] = entry
	d.cacheBytes += sz - prevBytes
}

func (d *display) removeCache(id uint64) {
	if old := d.images[id]; old != nil {
		d.cacheBytes -= old.size()
		delete(d.images, id)
	}
}

func (d *display) clearImageCache() {
	clear(d.images)
	d.cacheBytes = 0
}

type clipRect struct{ x1, y1, x2, y2 int }

type spClip struct {
	typ   uint8
	rects []clipRect
}

func (c *spClip) rectsFor(box rect, w, h int) []clipRect {
	x1, y1, x2, y2 := clampBox(box, w, h)
	if x2 <= x1 || y2 <= y1 {
		return nil
	}
	if c.typ != clipTypeRects {
		return []clipRect{{x1, y1, x2, y2}}
	}
	out := make([]clipRect, 0, len(c.rects))
	for _, r := range c.rects {
		ix1, iy1 := max(r.x1, x1), max(r.y1, y1)
		ix2, iy2 := min(r.x2, x2), min(r.y2, y2)
		if ix2 > ix1 && iy2 > iy1 {
			out = append(out, clipRect{ix1, iy1, ix2, iy2})
		}
	}
	return out
}

func clampBox(box rect, w, h int) (int, int, int, int) {
	x1 := int(box.left)
	y1 := int(box.top)
	x2 := int(box.right)
	y2 := int(box.bottom)
	if x1 < 0 {
		x1 = 0
	}
	if y1 < 0 {
		y1 = 0
	}
	if x2 > w {
		x2 = w
	}
	if y2 > h {
		y2 = h
	}
	return x1, y1, x2, y2
}

func parseClip(r *msgReader) spClip {
	typ := r.u8()
	clip := spClip{typ: typ}
	if typ == clipTypeRects {
		n := int(r.u32())
		if n < 0 || n > maxClipRects {
			r.fail()
			return clip
		}
		if !r.need(n * 16) {
			return clip
		}
		clip.rects = make([]clipRect, 0, n)
		for i := 0; i < n; i++ {
			rr := r.rect()
			clip.rects = append(clip.rects, clipRect{int(rr.left), int(rr.top), int(rr.right), int(rr.bottom)})
		}
	}
	return clip
}

type displayBase struct {
	surfaceID uint32
	box       rect
	clip      spClip
}

func parseDisplayBase(r *msgReader) displayBase {
	var b displayBase
	b.surfaceID = r.u32()
	b.box = r.rect()
	b.clip = parseClip(r)
	return b
}

type brushRef struct {
	typ     uint8
	color   uint32
	pattern *imageRef
	posX    int32
	posY    int32
}

func (d *display) parseBrush(r *msgReader) (brushRef, error) {
	var b brushRef
	b.typ = r.u8()
	if r.err != nil {
		return b, r.err
	}
	switch b.typ {
	case brushTypeNone:
	case brushTypeSolid:
		b.color = r.u32()
	case brushTypePattern:
		ptr := r.u32()
		p := r.point()
		b.posX, b.posY = p.x, p.y
		if r.err != nil {
			return b, r.err
		}
		img, err := d.parseImage(r, ptr, false)
		if err != nil {
			return b, err
		}
		b.pattern = img
	default:
		return b, protocolError("display: unknown brush type %d", b.typ)
	}
	if r.err != nil {
		return b, r.err
	}
	return b, nil
}

type maskRef struct {
	present bool
	valid   bool
	bits    []byte
	w, h    int
	invert  bool
	posX    int32
	posY    int32
}

func (d *display) parseMask(r *msgReader) (maskRef, error) {
	var m maskRef
	flags := r.u8()
	p := r.point()
	ptr := r.u32()
	if r.err != nil {
		return m, r.err
	}
	if ptr == 0 {
		return m, nil
	}
	m.present = true
	m.invert = flags&maskFlagInvers != 0
	m.posX, m.posY = p.x, p.y
	ref, err := d.parseImage(r, ptr, true)
	if err != nil {
		// An undecodable mask clips the draw out, as in the reference.
		m.valid = false
		return m, nil
	}
	if ref.maskBits == nil {
		m.valid = false
		return m, nil
	}
	m.valid = true
	m.bits, m.w, m.h = ref.maskBits, ref.maskW, ref.maskH
	return m, nil
}

// allows reports whether destination pixel (dx, dy), inside a draw whose
// bounding box starts at (boxX, boxY), is drawn according to m.
func (m *maskRef) allows(dx, dy, boxX, boxY int) bool {
	if !m.present {
		return true
	}
	if !m.valid {
		return false
	}
	mx := int64(dx) - int64(boxX) + int64(m.posX)
	my := int64(dy) - int64(boxY) + int64(m.posY)
	if mx < 0 || my < 0 || mx >= int64(m.w) || my >= int64(m.h) {
		return false
	}
	bit := m.bits[int(my)*m.w+int(mx)] != 0
	if m.invert {
		bit = !bit
	}
	return bit
}
