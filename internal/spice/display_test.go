package spice

import (
	"encoding/binary"
	"math/rand/v2"
	"testing"
)

func le16(buf []byte, v uint16) []byte {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[:], v)
	return append(buf, b[:]...)
}
func le32(buf []byte, v uint32) []byte {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	return append(buf, b[:]...)
}
func le64(buf []byte, v uint64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return append(buf, b[:]...)
}
func rectBytes(x1, y1, x2, y2 int32) []byte {
	// wire order: top, left, bottom, right
	var b []byte
	b = le32(b, uint32(y1))
	b = le32(b, uint32(x1))
	b = le32(b, uint32(y2))
	b = le32(b, uint32(x2))
	return b
}
func baseBytes(surface uint32, x1, y1, x2, y2 int32) []byte {
	var b []byte
	b = le32(b, surface)
	b = append(b, rectBytes(x1, y1, x2, y2)...)
	b = append(b, clipTypeNone)
	return b
}
func maskNone() []byte { return append([]byte{0}, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0) }
func testDisplay() *display {
	return newDisplay(&Client{}, nil)
}
func modeMsg(w, h int) []byte {
	var b []byte
	b = le32(b, uint32(w))
	b = le32(b, uint32(h))
	b = le32(b, 32)
	return b
}

func TestDisplayFillAndPresent(t *testing.T) {
	d := testDisplay()
	if err := d.handle(msgDisplayMode, modeMsg(4, 4)); err != nil {
		t.Fatal(err)
	}
	var msg []byte
	msg = append(msg, baseBytes(0, 1, 1, 3, 3)...)
	msg = append(msg, brushTypeSolid)
	msg = le32(msg, 0x00ff0000) // blue in BGR? 0x00RRGGBB = red
	msg = le16(msg, ropdOpPut)
	msg = append(msg, maskNone()...)
	if err := d.handle(msgDisplayDrawFill, msg); err != nil {
		t.Fatal(err)
	}
	w, h := d.Size()
	if w != 4 || h != 4 {
		t.Fatalf("size %dx%d", w, h)
	}
	// Pixel (1,1) should be red: B=0,G=0,R=255.
	got := pixAt(d.pix, d.width, 1, 1)
	if got&0xffffff != 0xff0000 {
		t.Fatalf("filled pixel = %#x", got)
	}
	if pixAt(d.pix, d.width, 0, 0) != 0 {
		t.Fatalf("untouched pixel changed")
	}
	type presenter struct {
		resized bool
		updates int
	}
	var p presenter
	// Use a tiny inline adapter via a struct implementing Presenter locally.
	present := &presenterAdapter{}
	if !d.Present(present) {
		t.Fatal("expected Present to report change")
	}
	if !present.resized || present.updates == 0 {
		t.Fatalf("presenter resized=%v updates=%d", present.resized, present.updates)
	}
	_ = p
	if d.Present(present) {
		t.Fatal("second Present should have nothing pending")
	}
}

type presenterAdapter struct {
	resized bool
	updates int
}

func (p *presenterAdapter) Resize(w, h int) { p.resized = true }
func (p *presenterAdapter) Update(x, y, w, h int, pix []byte, stride int) {
	p.updates++
}

func TestDisplayCopyBitmapAndMask(t *testing.T) {
	d := testDisplay()
	if err := d.handle(msgDisplayMode, modeMsg(4, 4)); err != nil {
		t.Fatal(err)
	}
	// Build a DrawCopy message with an inline 2x2 top-down 32-bit bitmap.
	// Layout: base(21), ptr(4), srcArea(16), rop(2), scale(1), mask(13) = 57.
	const imageOff = 57
	var msg []byte
	msg = append(msg, baseBytes(0, 0, 0, 2, 2)...)
	msg = le32(msg, imageOff)
	msg = append(msg, rectBytes(0, 0, 2, 2)...)
	msg = le16(msg, ropdOpPut)
	msg = append(msg, 0) // nearest
	msg = append(msg, maskNone()...)
	// Image at imageOff.
	var img []byte
	img = le64(img, 1) // id
	img = append(img, imageTypeBitmap)
	img = append(img, 0) // flags
	img = le32(img, 2)   // descriptor width
	img = le32(img, 2)   // descriptor height
	img = append(img, bitmapFormat32Bit)
	img = append(img, bitmapFlagTopDown)
	img = le32(img, 2) // x = width
	img = le32(img, 2) // y = height
	img = le32(img, 8) // stride
	img = le32(img, 0) // palette null
	pixels := []byte{
		1, 2, 3, 4, 5, 6, 7, 8,
		9, 10, 11, 12, 13, 14, 15, 16,
	}
	img = append(img, pixels...)
	msg = append(msg, img...)
	if len(msg) != imageOff+len(img) {
		t.Fatalf("layout mismatch %d", len(msg))
	}
	if err := d.handle(msgDisplayDrawCopy, msg); err != nil {
		t.Fatal(err)
	}
	if pixAt(d.pix, 4, 0, 0)&0xffffff != 0x030201 || pixAt(d.pix, 4, 1, 1)&0xffffff != 0x0f0e0d {
		t.Fatalf("copy pixels wrong: %#x %#x", pixAt(d.pix, 4, 0, 0), pixAt(d.pix, 4, 1, 1))
	}
	// Masked fill using a 2x2 1-bit mask, only upper-left pixel set.
	// Layout: base21 + brush(5) + rop2 + mask(13) + image...
	const maskImageOff = 21 + 5 + 2 + 13
	var fill []byte
	fill = append(fill, baseBytes(0, 0, 0, 2, 2)...)
	fill = append(fill, brushTypeSolid)
	fill = le32(fill, 0x000000ff) // blue-ish (R=0,G=0,B=255)
	fill = le16(fill, ropdOpPut)
	fill = append(fill, 0) // mask flags
	fill = le32(fill, 0)   // pos.x
	fill = le32(fill, 0)   // pos.y
	fill = le32(fill, maskImageOff)
	var mimg []byte
	mimg = le64(mimg, 2)
	mimg = append(mimg, imageTypeBitmap, 0)
	mimg = le32(mimg, 1)
	mimg = le32(mimg, 1)
	mimg = append(mimg, bitmapFormat1BitLE, bitmapFlagTopDown)
	mimg = le32(mimg, 2)
	mimg = le32(mimg, 2)
	mimg = le32(mimg, 1) // stride
	mimg = le32(mimg, 0)
	mimg = append(mimg, 0x01, 0x00) // only pixel 0 (top-left) set; row 1 empty
	fill = append(fill, mimg...)
	if len(fill) != maskImageOff+len(mimg) {
		t.Fatalf("mask layout mismatch %d", len(fill))
	}
	// Clear first.
	clear(d.pix)
	if err := d.handle(msgDisplayDrawFill, fill); err != nil {
		t.Fatal(err)
	}
	if pixAt(d.pix, 4, 0, 0)&0xffffff != 0xff || pixAt(d.pix, 4, 1, 0) != 0 {
		t.Fatalf("masked fill wrong: %#x %#x", pixAt(d.pix, 4, 0, 0), pixAt(d.pix, 4, 1, 0))
	}
}

func TestDisplayText(t *testing.T) {
	d := testDisplay()
	if err := d.handle(msgDisplayMode, modeMsg(4, 4)); err != nil {
		t.Fatal(err)
	}
	// Text message: base21 + strPtr4 + backArea16 + fore brush (type+solid=5)
	// + back brush (type none=1) + fore/back mode (4) = 51. String at 51,
	// glyph at 51 + 2 + 1 + 4 = 58.
	const strOff = 51
	const glyphOff = 58
	var msg []byte
	msg = append(msg, baseBytes(0, 0, 0, 4, 4)...)
	msg = le32(msg, strOff)
	msg = append(msg, rectBytes(0, 0, 0, 0)...) // empty back area
	msg = append(msg, brushTypeSolid)
	msg = le32(msg, 0x00ffffff)
	msg = append(msg, brushTypeNone)
	msg = le16(msg, ropdOpPut)
	msg = le16(msg, ropdOpPut)
	// String: length u16=1, flags u8=A1, glyph pointer u32.
	msg = le16(msg, 1)
	msg = append(msg, 1)
	msg = le32(msg, glyphOff)
	// Glyph: render_pos (0,0), glyph_origin (0,0), width=2, height=2,
	// data bottom-up: last row (top) bits 10 (MSB-first => 0x80), first
	// row (bottom) 01 => 0x40.
	msg = le32(msg, 0)
	msg = le32(msg, 0)
	msg = le32(msg, 0)
	msg = le32(msg, 0)
	msg = le16(msg, 2)
	msg = le16(msg, 2)
	msg = append(msg, 0x40, 0x80)
	if len(msg) != glyphOff+22 {
		t.Fatalf("text layout %d", len(msg))
	}
	if err := d.handle(msgDisplayDrawText, msg); err != nil {
		t.Fatal(err)
	}
	// Top row has left pixel set: (0,0) white; (1,0) untouched; bottom row
	// right pixel set: (1,1) white; (0,1) untouched.
	if pixAt(d.pix, 4, 0, 0)&0xffffff != 0xffffff {
		t.Fatalf("glyph (0,0) wrong %#x", pixAt(d.pix, 4, 0, 0))
	}
	if pixAt(d.pix, 4, 1, 0) != 0 || pixAt(d.pix, 4, 0, 1) != 0 {
		t.Fatal("unset glyph pixels drawn")
	}
	if pixAt(d.pix, 4, 1, 1)&0xffffff != 0xffffff {
		t.Fatalf("glyph (1,1) wrong %#x", pixAt(d.pix, 4, 1, 1))
	}
}

func TestDisplayAlphaBlend(t *testing.T) {
	d := testDisplay()
	if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
		t.Fatal(err)
	}
	// Fill background blue via draw fill, then alpha blend red 50%.
	var fill []byte
	fill = append(fill, baseBytes(0, 0, 0, 1, 1)...)
	fill = append(fill, brushTypeSolid)
	fill = le32(fill, 0x0000ff)
	fill = le16(fill, ropdOpPut)
	fill = append(fill, maskNone()...)
	if err := d.handle(msgDisplayDrawFill, fill); err != nil {
		t.Fatal(err)
	}
	const imageOff = 21 + 1 + 1 + 4 + 16
	var msg []byte
	msg = append(msg, baseBytes(0, 0, 0, 1, 1)...)
	msg = append(msg, 0, 128) // flags, alpha
	msg = le32(msg, imageOff)
	msg = append(msg, rectBytes(0, 0, 1, 1)...)
	var img []byte
	img = le64(img, 9)
	img = append(img, imageTypeBitmap, 0)
	img = le32(img, 1)
	img = le32(img, 1)
	img = append(img, bitmapFormatRGBA, bitmapFlagTopDown)
	img = le32(img, 1)
	img = le32(img, 1)
	img = le32(img, 4)
	img = le32(img, 0)
	img = append(img, 0, 0, 255, 255) // B=0,G=0,R=255,A=255
	msg = append(msg, img...)
	if len(msg) != imageOff+len(img) {
		t.Fatalf("blend layout %d", len(msg))
	}
	if err := d.handle(msgDisplayDrawAlphaBlend, msg); err != nil {
		t.Fatal(err)
	}
	got := pixAt(d.pix, 1, 0, 0)
	if b, r := got&0xff, (got>>16)&0xff; b == 0xff || r == 0 {
		t.Fatalf("alpha blend did not mix: %#x", got)
	}
}

func TestDisplayCopyBottomUpBitmap(t *testing.T) {
	d := testDisplay()
	if err := d.handle(msgDisplayMode, modeMsg(4, 4)); err != nil {
		t.Fatal(err)
	}
	const imageOff = 57
	var msg []byte
	msg = append(msg, baseBytes(0, 0, 0, 2, 2)...)
	msg = le32(msg, imageOff)
	msg = append(msg, rectBytes(0, 0, 2, 2)...)
	msg = le16(msg, ropdOpPut)
	msg = append(msg, 0) // nearest
	msg = append(msg, maskNone()...)

	var img []byte
	img = le64(img, 10)
	img = append(img, imageTypeBitmap, 0)
	img = le32(img, 2)
	img = le32(img, 2)
	img = append(img, bitmapFormat32Bit, 0) // bottom-up (bitmapFlagTopDown unset)
	img = le32(img, 2)
	img = le32(img, 2)
	img = le32(img, 8)
	img = le32(img, 0)
	// Row 0 in wire order is the bottom row; row 1 is the top row.
	img = append(img,
		1, 2, 3, 4, 5, 6, 7, 8,
		9, 10, 11, 12, 13, 14, 15, 16,
	)
	msg = append(msg, img...)
	if len(msg) != imageOff+len(img) {
		t.Fatalf("layout mismatch %d", len(msg))
	}
	if err := d.handle(msgDisplayDrawCopy, msg); err != nil {
		t.Fatal(err)
	}
	if got := pixAt(d.pix, 4, 0, 0) & 0xffffff; got != 0x0b0a09 {
		t.Fatalf("top-left pixel = %#x, want 0x0b0a09", got)
	}
	if got := pixAt(d.pix, 4, 1, 1) & 0xffffff; got != 0x070605 {
		t.Fatalf("bottom-right pixel = %#x, want 0x070605", got)
	}
}

func TestDisplayDrawAlphaBlendLZRGBA(t *testing.T) {
	d := testDisplay()
	if err := d.handle(msgDisplayMode, modeMsg(4, 1)); err != nil {
		t.Fatal(err)
	}
	// Fill background with white so blending a red semi-transparent LZ RGBA image is observable.
	var fill []byte
	fill = append(fill, baseBytes(0, 0, 0, 4, 1)...)
	fill = append(fill, brushTypeSolid)
	fill = le32(fill, 0x00ffffff)
	fill = le16(fill, ropdOpPut)
	fill = append(fill, maskNone()...)
	if err := d.handle(msgDisplayDrawFill, fill); err != nil {
		t.Fatal(err)
	}

	// 4x1 LZ_IMAGE_TYPE_RGBA with a 3-pixel RGB back-reference (0x60, 0) and a
	// 3-pixel alpha back-reference (0x20, 0), all B=0, G=0, R=255, A=128.
	lzData := lzHeader(lzImageTypeRGBA, 4, 1, 16, true)
	lzData = append(lzData,
		0, 0, 0, 255, 0x60, 0, // RGB pass: 1 literal + 3-pixel ref
		0, 128, 0x20, 0, // alpha pass: 1 literal + 3-pixel ref
	)

	const imageOff = 21 + 1 + 1 + 4 + 16
	var msg []byte
	msg = append(msg, baseBytes(0, 0, 0, 4, 1)...)
	msg = append(msg, 0, 255) // flags, global alpha = 255 (use per-pixel alpha)
	msg = le32(msg, imageOff)
	msg = append(msg, rectBytes(0, 0, 4, 1)...)
	var img []byte
	img = le64(img, 11)
	img = append(img, imageTypeLZRGB, 0)
	img = le32(img, 4)
	img = le32(img, 1)
	img = le32(img, uint32(len(lzData)))
	img = append(img, lzData...)
	msg = append(msg, img...)
	if len(msg) != imageOff+len(img) {
		t.Fatalf("blend layout %d", len(msg))
	}
	if err := d.handle(msgDisplayDrawAlphaBlend, msg); err != nil {
		t.Fatal(err)
	}
	for x := range 4 {
		got := pixAt(d.pix, 4, x, 0)
		b, g, r := got&0xff, (got>>8)&0xff, (got>>16)&0xff
		if r != 0xff || b == 0xff || b == 0 || g != b {
			t.Fatalf("pixel (%d,0) = %#x (B=%d G=%d R=%d), want blended red over white", x, got, b, g, r)
		}
	}
}

func inlineBitmap(id uint64, format uint8, width, height, stride int, pixels []byte) []byte {
	var img []byte
	img = le64(img, id)
	img = append(img, imageTypeBitmap, 0)
	img = le32(img, uint32(width))
	img = le32(img, uint32(height))
	img = append(img, format, bitmapFlagTopDown)
	img = le32(img, uint32(width))
	img = le32(img, uint32(height))
	img = le32(img, uint32(stride))
	img = le32(img, 0) // null palette
	img = append(img, pixels...)
	return img
}

func compositeMsg(width, height int, flags uint32, srcImg, maskImg []byte) []byte {
	const headerSize = 21 + 4 + 4 + 4 + 4 + 4 // base + flags + srcPtr + maskPtr + srcOrigin + maskOrigin
	srcOff := uint32(headerSize)
	maskOff := srcOff + uint32(len(srcImg))
	var msg []byte
	msg = append(msg, baseBytes(0, 0, 0, int32(width), int32(height))...)
	msg = le32(msg, flags)
	msg = le32(msg, srcOff)
	msg = le32(msg, maskOff)
	msg = le16(msg, 0) // srcOrigin.x
	msg = le16(msg, 0) // srcOrigin.y
	msg = le16(msg, 0) // maskOrigin.x
	msg = le16(msg, 0) // maskOrigin.y
	msg = append(msg, srcImg...)
	msg = append(msg, maskImg...)
	return msg
}

func TestDisplayDrawCompositeMaskAlpha(t *testing.T) {
	const (
		opOver         uint32 = 3
		componentAlpha uint32 = 1 << 18
		hasMask        uint32 = 1 << 19
		maskOpaque     uint32 = 1 << 23
	)

	fillBlue := func(t *testing.T, d *display, w, h int) {
		t.Helper()
		var fill []byte
		fill = append(fill, baseBytes(0, 0, 0, int32(w), int32(h))...)
		fill = append(fill, brushTypeSolid)
		fill = le32(fill, 0x000000ff) // blue: B=255, G=0, R=0
		fill = le16(fill, ropdOpPut)
		fill = append(fill, maskNone()...)
		if err := d.handle(msgDisplayDrawFill, fill); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("8bitA mask uses alpha channel", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(3, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 3, 1)

		// Solid red 3x1 source (BGRA: B=0, G=0, R=255, A=255).
		src := inlineBitmap(20, bitmapFormat32Bit, 3, 1, 12, []byte{
			0, 0, 255, 255,
			0, 0, 255, 255,
			0, 0, 255, 255,
		})
		// 8-bit alpha-only mask with 0, half, and full coverage.
		mask := inlineBitmap(21, bitmapFormat8BitA, 3, 1, 3, []byte{0, 128, 255})

		if err := d.handle(msgDisplayDrawComposite, compositeMsg(3, 1, opOver|hasMask, src, mask)); err != nil {
			t.Fatal(err)
		}

		// Pixel 0 (mask=0): remains blue.
		if got := pixAt(d.pix, 3, 0, 0) & 0xffffff; got != 0x0000ff {
			t.Fatalf("pixel (0,0) = %#06x, want 0x0000ff", got)
		}
		// Pixel 1 (mask=128): blended red over blue.
		p1 := pixAt(d.pix, 3, 1, 0)
		b1, r1 := p1&0xff, (p1>>16)&0xff
		if r1 == 0 || b1 == 0 || r1 == 0xff || b1 == 0xff {
			t.Fatalf("pixel (1,0) = %#06x (R=%d B=%d), want blended red/blue", p1&0xffffff, r1, b1)
		}
		// Pixel 2 (mask=255): fully replaced by red.
		if got := pixAt(d.pix, 3, 2, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (2,0) = %#06x, want 0xff0000", got)
		}
	})

	t.Run("RGBA mask without component alpha ignores RGB", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 1, 1)

		src := inlineBitmap(22, bitmapFormat32Bit, 1, 1, 4, []byte{0, 0, 255, 255})
		// Mask pixel has R=0, G=0, B=255, A=255. Without component alpha, only A=255 counts.
		mask := inlineBitmap(23, bitmapFormatRGBA, 1, 1, 4, []byte{255, 0, 0, 255})

		if err := d.handle(msgDisplayDrawComposite, compositeMsg(1, 1, opOver|hasMask, src, mask)); err != nil {
			t.Fatal(err)
		}
		if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (0,0) = %#06x, want 0xff0000", got)
		}
	})

	t.Run("component alpha averages RGB channels even when mask is opaque", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(2, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 2, 1)

		src := inlineBitmap(24, bitmapFormat32Bit, 2, 1, 8, []byte{
			0, 0, 255, 255,
			0, 0, 255, 255,
		})
		// Pixel 0: pure blue subpixel (B=255, G=0, R=0, A=0) -> 1/3 coverage.
		// Pixel 1: full white subpixel (B=255, G=255, R=255, A=0) -> full coverage.
		mask := inlineBitmap(25, bitmapFormatRGBA, 2, 1, 8, []byte{
			255, 0, 0, 0,
			255, 255, 255, 0,
		})

		flags := opOver | hasMask | componentAlpha | maskOpaque
		if err := d.handle(msgDisplayDrawComposite, compositeMsg(2, 1, flags, src, mask)); err != nil {
			t.Fatal(err)
		}
		p0 := pixAt(d.pix, 2, 0, 0)
		b0, r0 := p0&0xff, (p0>>16)&0xff
		if r0 == 0 || b0 == 0 || r0 == 0xff || b0 == 0xff {
			t.Fatalf("pixel (0,0) = %#06x (R=%d B=%d), want ~1/3 blended red/blue", p0&0xffffff, r0, b0)
		}
		if got := pixAt(d.pix, 2, 1, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (1,0) = %#06x, want 0xff0000", got)
		}
	})

	t.Run("maskOpaque without component alpha forces full coverage", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 1, 1)

		src := inlineBitmap(26, bitmapFormat32Bit, 1, 1, 4, []byte{0, 0, 255, 255})
		// Alpha byte is 0, but SPICE_COMPOSITE_MASK_OPAQUE treats the mask as fully opaque.
		mask := inlineBitmap(27, bitmapFormatRGBA, 1, 1, 4, []byte{0, 0, 0, 0})

		if err := d.handle(msgDisplayDrawComposite, compositeMsg(1, 1, opOver|hasMask|maskOpaque, src, mask)); err != nil {
			t.Fatal(err)
		}
		if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (0,0) = %#06x, want 0xff0000", got)
		}
	})

	t.Run("surface mask preserves 8A alpha channel", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(2, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 2, 1)

		if err := d.createSurface(1, 2, 1, surfaceFmt8A, false); err != nil {
			t.Fatal(err)
		}
		putPix(d.surfaces[1].pix, 2, 0, 0, 0x00000000)
		putPix(d.surfaces[1].pix, 2, 1, 0, 0xff000000)

		src := inlineBitmap(28, bitmapFormat32Bit, 2, 1, 8, []byte{
			0, 0, 255, 255,
			0, 0, 255, 255,
		})
		var maskSurf []byte
		maskSurf = le64(maskSurf, 29)
		maskSurf = append(maskSurf, imageTypeSurface, 0)
		maskSurf = le32(maskSurf, 2)
		maskSurf = le32(maskSurf, 1)
		maskSurf = le32(maskSurf, 1) // surface id 1

		if err := d.handle(msgDisplayDrawComposite, compositeMsg(2, 1, opOver|hasMask, src, maskSurf)); err != nil {
			t.Fatal(err)
		}
		if got := pixAt(d.pix, 2, 0, 0) & 0xffffff; got != 0x0000ff {
			t.Fatalf("pixel (0,0) = %#06x, want 0x0000ff", got)
		}
		if got := pixAt(d.pix, 2, 1, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (1,0) = %#06x, want 0xff0000", got)
		}
	})
}

func refPorterDuff(op uint32, s rgba8888, maskA int, d rgba8888, destAlpha bool) rgba8888 {
	sa := float64(s.a*maskA/255) / 255.0
	da := float64(d.a) / 255.0
	if !destAlpha {
		da = 1.0
	}
	sr, sg, sb := float64(s.r)/255.0, float64(s.g)/255.0, float64(s.b)/255.0
	dr, dg, db := float64(d.r)/255.0, float64(d.g)/255.0, float64(d.b)/255.0

	var fs, fd float64
	switch op {
	case 0: // CLEAR
		fs, fd = 0, 0
	case 1: // SRC
		fs, fd = 1, 0
	case 2: // DST
		fs, fd = 0, 1
	case 3: // OVER
		fs, fd = 1, 1-sa
	case 4: // OVER_REVERSE
		fs, fd = 1-da, 1
	case 5: // IN
		fs, fd = da, 0
	case 6: // IN_REVERSE
		fs, fd = 0, sa
	case 7: // OUT
		fs, fd = 1-da, 0
	case 8: // OUT_REVERSE
		fs, fd = 0, 1-sa
	case 9: // ATOP
		fs, fd = da, 1-sa
	case 10: // ATOP_REVERSE
		fs, fd = 1-da, sa
	case 11: // XOR
		fs, fd = 1-da, 1-sa
	case 12: // ADD
		fs, fd = 1, 1
	case 13: // SATURATE
		if sa > 0 {
			fs = min(1.0, (1-da)/sa)
		}
		fd = 1
	}

	outA := min(1.0, fs*sa+fd*da)
	preR := min(1.0, fs*sa*sr+fd*da*dr)
	preG := min(1.0, fs*sa*sg+fd*da*dg)
	preB := min(1.0, fs*sa*sb+fd*da*db)

	if !destAlpha {
		return rgba8888{
			r: int(preR*255.0 + 0.5),
			g: int(preG*255.0 + 0.5),
			b: int(preB*255.0 + 0.5),
			a: 0,
		}
	}
	if outA <= 0 {
		return rgba8888{}
	}
	return rgba8888{
		r: int(min(1.0, preR/outA)*255.0 + 0.5),
		g: int(min(1.0, preG/outA)*255.0 + 0.5),
		b: int(min(1.0, preB/outA)*255.0 + 0.5),
		a: int(outA*255.0 + 0.5),
	}
}

func TestCompositePixelPorterDuff(t *testing.T) {
	alphas := []int{0, 64, 128, 192, 255}
	colors := [][3]int{
		{255, 0, 0},
		{0, 200, 100},
		{40, 80, 240},
	}
	for op := uint32(0); op <= 13; op++ {
		for _, destAlpha := range []bool{false, true} {
			for _, sc := range colors {
				for _, sa := range alphas {
					for _, maskA := range []int{0, 128, 255} {
						for _, dc := range colors {
							for _, da := range alphas {
								s := rgba8888{sc[0], sc[1], sc[2], sa}
								d := rgba8888{dc[0], dc[1], dc[2], da}
								got := compositePixel(op, s, maskA, d, destAlpha)
								if got.r < 0 || got.r > 255 || got.g < 0 || got.g > 255 || got.b < 0 || got.b > 255 || got.a < 0 || got.a > 255 {
									t.Fatalf("op=%d destAlpha=%v s=%+v mask=%d d=%+v: out-of-range channel %+v", op, destAlpha, s, maskA, d, got)
								}
								want := refPorterDuff(op, s, maskA, d, destAlpha)
								if want.a == 0 && destAlpha {
									if got != (rgba8888{}) {
										t.Fatalf("op=%d destAlpha=%v s=%+v mask=%d d=%+v: got %+v, want zero", op, destAlpha, s, maskA, d, got)
									}
									continue
								}
								if absInt(got.r-want.r) > 3 || absInt(got.g-want.g) > 3 || absInt(got.b-want.b) > 3 || absInt(got.a-want.a) > 2 {
									t.Fatalf("op=%d destAlpha=%v s=%+v mask=%d d=%+v: got %+v, want %+v", op, destAlpha, s, maskA, d, got, want)
								}
							}
						}
					}
				}
			}
		}
	}
}

type framePresenter struct {
	w, h int
	pix  []byte
}

func (p *framePresenter) Resize(w, h int) {
	p.w, p.h = w, h
	p.pix = make([]byte, w*h*4)
}

func (p *framePresenter) Update(x, y, w, h int, pix []byte, stride int) {
	for row := 0; row < h; row++ {
		dstOff := ((y+row)*p.w + x) * 4
		copy(p.pix[dstOff:dstOff+w*4], pix[row*stride:row*stride+w*4])
	}
}

func TestDisplayDrawCompositeOperators(t *testing.T) {
	const (
		opClear       uint32 = 0
		opSrc         uint32 = 1
		opOver        uint32 = 3
		opIn          uint32 = 5
		opInReverse   uint32 = 6
		opOut         uint32 = 7
		opOutReverse  uint32 = 8
		opAtopReverse uint32 = 10
		opAdd         uint32 = 12
		opSaturate    uint32 = 13
		hasMask       uint32 = 1 << 19
	)

	fillBlue := func(t *testing.T, d *display, surfID uint32, w, h int) {
		t.Helper()
		var fill []byte
		fill = append(fill, baseBytes(surfID, 0, 0, int32(w), int32(h))...)
		fill = append(fill, brushTypeSolid)
		fill = le32(fill, 0x000000ff) // blue: B=255, G=0, R=0
		fill = le16(fill, ropdOpPut)
		fill = append(fill, maskNone()...)
		if err := d.handle(msgDisplayDrawFill, fill); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("zero mask clears clearing ops on opaque primary surface", func(t *testing.T) {
		for _, op := range []uint32{opClear, opSrc, opIn, opInReverse, opOut, opAtopReverse} {
			d := testDisplay()
			if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
				t.Fatal(err)
			}
			fillBlue(t, d, 0, 1, 1)

			src := inlineBitmap(40+uint64(op), bitmapFormat32Bit, 1, 1, 4, []byte{0, 0, 255, 255})
			mask := inlineBitmap(60+uint64(op), bitmapFormat8BitA, 1, 1, 1, []byte{0})
			if err := d.handle(msgDisplayDrawComposite, compositeMsg(1, 1, op|hasMask, src, mask)); err != nil {
				t.Fatal(err)
			}
			present := &framePresenter{}
			if !d.Present(present) {
				t.Fatalf("op=%d: expected Present update", op)
			}
			if got := pixAt(present.pix, 1, 0, 0) & 0xffffff; got != 0 {
				t.Fatalf("op=%d with mask=0: got %#06x, want 0x000000", op, got)
			}
		}
	})

	t.Run("IN_REVERSE and ATOP_REVERSE keep destination under opaque mask", func(t *testing.T) {
		for _, op := range []uint32{opInReverse, opAtopReverse} {
			d := testDisplay()
			if err := d.handle(msgDisplayMode, modeMsg(2, 1)); err != nil {
				t.Fatal(err)
			}
			fillBlue(t, d, 0, 2, 1)

			src := inlineBitmap(80+uint64(op), bitmapFormat32Bit, 2, 1, 8, []byte{
				0, 0, 255, 255,
				0, 0, 255, 255,
			})
			mask := inlineBitmap(90+uint64(op), bitmapFormat8BitA, 2, 1, 2, []byte{0, 255})
			if err := d.handle(msgDisplayDrawComposite, compositeMsg(2, 1, op|hasMask, src, mask)); err != nil {
				t.Fatal(err)
			}
			if got := pixAt(d.pix, 2, 0, 0) & 0xffffff; got != 0 {
				t.Fatalf("op=%d pixel (0,0) = %#06x, want 0x000000", op, got)
			}
			if got := pixAt(d.pix, 2, 1, 0) & 0xffffff; got != 0x0000ff {
				t.Fatalf("op=%d pixel (1,0) = %#06x, want 0x0000ff", op, got)
			}
		}
	})

	t.Run("OUT and OUT_REVERSE clear opaque primary surface", func(t *testing.T) {
		for _, op := range []uint32{opOut, opOutReverse} {
			d := testDisplay()
			if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
				t.Fatal(err)
			}
			fillBlue(t, d, 0, 1, 1)

			src := inlineBitmap(100+uint64(op), bitmapFormat32Bit, 1, 1, 4, []byte{0, 0, 255, 255})
			mask := inlineBitmap(110+uint64(op), bitmapFormat8BitA, 1, 1, 1, []byte{255})
			if err := d.handle(msgDisplayDrawComposite, compositeMsg(1, 1, op|hasMask, src, mask)); err != nil {
				t.Fatal(err)
			}
			if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0 {
				t.Fatalf("op=%d: got %#06x, want 0x000000", op, got)
			}
		}
	})

	t.Run("ADD and SATURATE preserve straight alpha and opaque destination", func(t *testing.T) {
		d := testDisplay()
		if err := d.createSurface(1, 2, 1, surfaceFmt32ARGB, false); err != nil {
			t.Fatal(err)
		}
		// Pixel 0: transparent; pixel 1: opaque blue.
		putPix(d.surfaces[1].pix, 2, 0, 0, 0x00000000)
		putPix(d.surfaces[1].pix, 2, 1, 0, 0xff0000ff)

		const headerSize = 21 + 4 + 4 + 4 + 4 // base + flags + srcPtr + srcOrigin + maskOrigin
		makeMsg := func(op uint32, id uint64) []byte {
			img := inlineBitmap(id, bitmapFormatRGBA, 2, 1, 8, []byte{
				0, 0, 200, 128,
				0, 0, 200, 255,
			})
			var m []byte
			m = append(m, baseBytes(1, 0, 0, 2, 1)...)
			m = le32(m, op)
			m = le32(m, headerSize)
			m = le16(m, 0)
			m = le16(m, 0)
			m = le16(m, 0)
			m = le16(m, 0)
			m = append(m, img...)
			return m
		}

		// ADD onto transparent pixel 0 must keep straight R=200 with A=128.
		if err := d.handle(msgDisplayDrawComposite, makeMsg(opAdd, 121)); err != nil {
			t.Fatal(err)
		}
		p0 := pixAt(d.surfaces[1].pix, 2, 0, 0)
		if r, a := (p0>>16)&0xff, (p0>>24)&0xff; r != 200 || a != 128 {
			t.Fatalf("ADD on transparent pixel = %#08x (R=%d A=%d), want R=200 A=128", p0, r, a)
		}

		// Reset surface 1 and test SATURATE onto opaque blue pixel 1: must stay pure blue.
		putPix(d.surfaces[1].pix, 2, 0, 0, 0x00000000)
		putPix(d.surfaces[1].pix, 2, 1, 0, 0xff0000ff)
		if err := d.handle(msgDisplayDrawComposite, makeMsg(opSaturate, 122)); err != nil {
			t.Fatal(err)
		}
		p1 := pixAt(d.surfaces[1].pix, 2, 1, 0)
		if p1 != 0xff0000ff {
			t.Fatalf("SATURATE on opaque blue = %#08x, want 0xff0000ff", p1)
		}
	})

	t.Run("composite onto 8A surface preserves destination alpha for later mask use", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(2, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 0, 2, 1)
		if err := d.createSurface(2, 2, 1, surfaceFmt8A, false); err != nil {
			t.Fatal(err)
		}

		// Populate A8 surface 2 via DrawComposite(SRC) from an 8-bit alpha bitmap.
		alphaSrc := inlineBitmap(130, bitmapFormat8BitA, 2, 1, 2, []byte{0, 255})
		const noMaskHeader = 21 + 4 + 4 + 4 + 4
		var buildMask []byte
		buildMask = append(buildMask, baseBytes(2, 0, 0, 2, 1)...)
		buildMask = le32(buildMask, opSrc)
		buildMask = le32(buildMask, noMaskHeader)
		buildMask = le16(buildMask, 0)
		buildMask = le16(buildMask, 0)
		buildMask = le16(buildMask, 0)
		buildMask = le16(buildMask, 0)
		buildMask = append(buildMask, alphaSrc...)
		if err := d.handle(msgDisplayDrawComposite, buildMask); err != nil {
			t.Fatal(err)
		}

		// Use A8 surface 2 as mask to composite solid red over blue primary surface.
		redSrc := inlineBitmap(131, bitmapFormat32Bit, 2, 1, 8, []byte{
			0, 0, 255, 255,
			0, 0, 255, 255,
		})
		var maskSurf []byte
		maskSurf = le64(maskSurf, 132)
		maskSurf = append(maskSurf, imageTypeSurface, 0)
		maskSurf = le32(maskSurf, 2)
		maskSurf = le32(maskSurf, 1)
		maskSurf = le32(maskSurf, 2)
		if err := d.handle(msgDisplayDrawComposite, compositeMsg(2, 1, opOver|hasMask, redSrc, maskSurf)); err != nil {
			t.Fatal(err)
		}
		if got := pixAt(d.pix, 2, 0, 0) & 0xffffff; got != 0x0000ff {
			t.Fatalf("pixel (0,0) = %#06x, want 0x0000ff", got)
		}
		if got := pixAt(d.pix, 2, 1, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (1,0) = %#06x, want 0xff0000", got)
		}
	})

	t.Run("REPEAT_NONE out-of-bounds source clears clearing ops", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(2, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 0, 2, 1)

		// 1x1 red source composited onto 2x1 destination with SRC and repeat=NONE.
		src := inlineBitmap(140, bitmapFormat32Bit, 1, 1, 4, []byte{0, 0, 255, 255})
		const noMaskHeader = 21 + 4 + 4 + 4 + 4
		var msg []byte
		msg = append(msg, baseBytes(0, 0, 0, 2, 1)...)
		msg = le32(msg, opSrc)
		msg = le32(msg, noMaskHeader)
		msg = le16(msg, 0)
		msg = le16(msg, 0)
		msg = le16(msg, 0)
		msg = le16(msg, 0)
		msg = append(msg, src...)
		if err := d.handle(msgDisplayDrawComposite, msg); err != nil {
			t.Fatal(err)
		}
		if got := pixAt(d.pix, 2, 0, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("in-bounds pixel (0,0) = %#06x, want 0xff0000", got)
		}
		if got := pixAt(d.pix, 2, 1, 0) & 0xffffff; got != 0 {
			t.Fatalf("out-of-bounds pixel (1,0) = %#06x, want 0x000000", got)
		}
	})

	t.Run("SRC with translucent mask scales RGB on opaque primary surface", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(2, 1)); err != nil {
			t.Fatal(err)
		}
		fillBlue(t, d, 0, 2, 1)

		src := inlineBitmap(141, bitmapFormat32Bit, 2, 1, 8, []byte{
			0, 0, 255, 255,
			0, 0, 255, 255,
		})
		mask := inlineBitmap(142, bitmapFormat8BitA, 2, 1, 2, []byte{128, 255})
		if err := d.handle(msgDisplayDrawComposite, compositeMsg(2, 1, opSrc|hasMask, src, mask)); err != nil {
			t.Fatal(err)
		}
		p0 := pixAt(d.pix, 2, 0, 0)
		if r, g, b := (p0>>16)&0xff, (p0>>8)&0xff, p0&0xff; r != 128 || g != 0 || b != 0 {
			t.Fatalf("pixel (0,0) = %#06x (R=%d G=%d B=%d), want R=128 G=0 B=0", p0&0xffffff, r, g, b)
		}
		if got := pixAt(d.pix, 2, 1, 0) & 0xffffff; got != 0xff0000 {
			t.Fatalf("pixel (1,0) = %#06x, want 0xff0000", got)
		}
	})
}

func TestBlendOverMatchesCompositeOver(t *testing.T) {
	// Transparent ARGB destination must retain straight RGB rather than premultiplying it.
	sp := uint32(0x80c86432) // R=200, G=100, B=50, A=128
	got := blendOver(sp, 128, 0x00000000, true)
	if got != sp {
		t.Fatalf("blendOver on transparent ARGB = %#08x, want %#08x", got, sp)
	}

	// Low-alpha translucent destination must retain destination weight instead of truncating it to 0.
	low := blendOver(0x01000000, 1, 0x01ff0000, true)
	if r := (low >> 16) & 0xff; r != 127 {
		t.Fatalf("blendOver low-alpha red = %d (%#08x), want 127", r, low)
	}

	// Property check: blendOver must match compositePixel(OVER) across boundary and random inputs.
	check := func(sp uint32, sa byte, dst uint32, destAlpha bool) {
		t.Helper()
		got := blendOver(sp, sa, dst, destAlpha)
		var want uint32
		if sa == 0 {
			want = dst
		} else {
			sc := unpack(sp)
			sc.a = 255
			want = pack(compositePixel(3, sc, int(sa), unpack(dst), destAlpha))
		}
		if got != want {
			t.Fatalf("blendOver(%#08x, %d, %#08x, %v) = %#08x, want %#08x", sp, sa, dst, destAlpha, got, want)
		}
	}

	alphas := []byte{0, 1, 2, 63, 127, 128, 254, 255}
	for _, sa := range alphas {
		for _, da := range alphas {
			for _, destAlpha := range []bool{false, true} {
				dst := uint32(da)<<24 | 0x00336699
				check(0x00c86432, sa, dst, destAlpha)
				check(0x00000000, sa, uint32(da)<<24|0x00ffffff, destAlpha)
				check(0x00ffffff, sa, uint32(da)<<24|0x00000000, destAlpha)
			}
		}
	}

	rng := rand.New(rand.NewPCG(0xb1e4, 0x07e2))
	for range 5000 {
		sp := rng.Uint32()
		sa := byte(rng.UintN(256))
		dst := rng.Uint32()
		destAlpha := rng.IntN(2) == 1
		check(sp, sa, dst, destAlpha)
	}
}

func TestDisplayAlphaBlendAndTextPreserveStraightAlpha(t *testing.T) {
	t.Run("alpha_blend_to_transparent_argb_surface_then_to_primary", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
			t.Fatal(err)
		}
		if err := d.createSurface(1, 1, 1, surfaceFmt32ARGB, false); err != nil {
			t.Fatal(err)
		}

		// Step 1: DrawAlphaBlend a semi-transparent pixel onto empty ARGB surface 1.
		const imageOff = 21 + 1 + 1 + 4 + 16
		var toOffscreen []byte
		toOffscreen = append(toOffscreen, baseBytes(1, 0, 0, 1, 1)...)
		toOffscreen = append(toOffscreen, 1, 255) // DEST_HAS_ALPHA, global alpha=255
		toOffscreen = le32(toOffscreen, imageOff)
		toOffscreen = append(toOffscreen, rectBytes(0, 0, 1, 1)...)
		toOffscreen = append(toOffscreen, inlineBitmap(201, bitmapFormatRGBA, 1, 1, 4, []byte{50, 100, 200, 128})...)
		if err := d.handle(msgDisplayDrawAlphaBlend, toOffscreen); err != nil {
			t.Fatal(err)
		}
		offPix := pixAt(d.surfaces[1].pix, 1, 0, 0)
		if offPix != 0x80c86432 {
			t.Fatalf("offscreen ARGB pixel = %#08x, want straight 0x80c86432", offPix)
		}

		// Step 2: Blend offscreen surface 1 onto black primary surface 0.
		var surfImg []byte
		surfImg = le64(surfImg, 202)
		surfImg = append(surfImg, imageTypeSurface, 0)
		surfImg = le32(surfImg, 1)
		surfImg = le32(surfImg, 1)
		surfImg = le32(surfImg, 1) // surface ID 1

		var toPrimary []byte
		toPrimary = append(toPrimary, baseBytes(0, 0, 0, 1, 1)...)
		toPrimary = append(toPrimary, 2, 255) // SRC_SURFACE_HAS_ALPHA, global alpha=255
		toPrimary = le32(toPrimary, imageOff)
		toPrimary = append(toPrimary, rectBytes(0, 0, 1, 1)...)
		toPrimary = append(toPrimary, surfImg...)
		if err := d.handle(msgDisplayDrawAlphaBlend, toPrimary); err != nil {
			t.Fatal(err)
		}
		got := pixAt(d.pix, 1, 0, 0)
		// (200*128)/255=100, (100*128)/255=50, (50*128)/255=25.
		if r, g, b := (got>>16)&0xff, (got>>8)&0xff, got&0xff; r != 100 || g != 50 || b != 25 {
			t.Fatalf("primary pixel = %#06x (R=%d G=%d B=%d), want R=100 G=50 B=25", got&0xffffff, r, g, b)
		}
	})

	t.Run("draw_text_antialiased_glyph_to_transparent_argb_surface_then_composite", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
			t.Fatal(err)
		}
		if err := d.createSurface(1, 1, 1, surfaceFmt32ARGB, false); err != nil {
			t.Fatal(err)
		}

		// Step 1: DrawText an 8-bit anti-aliased glyph (coverage 128) in RGB(200,200,200) onto empty ARGB surface 1.
		const strOff = 21 + 4 + 16 + 5 + 1 + 2 + 2
		const glyphOff = strOff + 2 + 1 + 4
		var msg []byte
		msg = append(msg, baseBytes(1, 0, 0, 1, 1)...)
		msg = le32(msg, strOff)
		msg = append(msg, rectBytes(0, 0, 0, 0)...)
		msg = append(msg, brushTypeSolid)
		msg = le32(msg, 0x00c8c8c8)
		msg = append(msg, brushTypeNone)
		msg = le16(msg, ropdOpPut)
		msg = le16(msg, ropdOpPut)
		msg = le16(msg, 1)
		msg = append(msg, 4) // A8
		msg = le32(msg, glyphOff)
		msg = le32(msg, 0)
		msg = le32(msg, 0)
		msg = le32(msg, 0)
		msg = le32(msg, 0)
		msg = le16(msg, 1)
		msg = le16(msg, 1)
		msg = append(msg, 128)
		if err := d.handle(msgDisplayDrawText, msg); err != nil {
			t.Fatal(err)
		}
		offPix := pixAt(d.surfaces[1].pix, 1, 0, 0)
		if offPix != 0x80c8c8c8 {
			t.Fatalf("offscreen text pixel = %#08x, want straight 0x80c8c8c8", offPix)
		}

		// Step 2: Composite surface 1 onto black primary surface 0 using OP_OVER.
		const noMaskHeader = 21 + 4 + 4 + 4 + 4
		var surfImg []byte
		surfImg = le64(surfImg, 203)
		surfImg = append(surfImg, imageTypeSurface, 0)
		surfImg = le32(surfImg, 1)
		surfImg = le32(surfImg, 1)
		surfImg = le32(surfImg, 1)
		var comp []byte
		comp = append(comp, baseBytes(0, 0, 0, 1, 1)...)
		comp = le32(comp, 3) // OP_OVER
		comp = le32(comp, noMaskHeader)
		comp = le16(comp, 0)
		comp = le16(comp, 0)
		comp = le16(comp, 0)
		comp = le16(comp, 0)
		comp = append(comp, surfImg...)
		if err := d.handle(msgDisplayDrawComposite, comp); err != nil {
			t.Fatal(err)
		}
		got := pixAt(d.pix, 1, 0, 0)
		if r, g, b := (got>>16)&0xff, (got>>8)&0xff, got&0xff; r != 100 || g != 100 || b != 100 {
			t.Fatalf("primary text pixel = %#06x (R=%d G=%d B=%d), want R=100 G=100 B=100", got&0xffffff, r, g, b)
		}
	})
}

func TestDisplayAlphaBlendZeroAlphaTouchesImage(t *testing.T) {
	t.Run("caches_pixmap_for_later_from_cache", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
			t.Fatal(err)
		}
		// Seed primary pixel with blue so we can confirm alpha=0 does not overwrite it.
		putPix(d.pix, 1, 0, 0, 0x000000ff)

		const imageOff = 21 + 1 + 1 + 4 + 16
		var img []byte
		img = le64(img, 301)
		img = append(img, imageTypeBitmap, imageFlagCacheMe)
		img = le32(img, 1)
		img = le32(img, 1)
		img = append(img, bitmapFormat32Bit, bitmapFlagTopDown)
		img = le32(img, 1)
		img = le32(img, 1)
		img = le32(img, 4)
		img = le32(img, 0)
		img = append(img, 0x11, 0x22, 0x33, 0xff) // B=0x11, G=0x22, R=0x33

		var blend []byte
		blend = append(blend, baseBytes(0, 0, 0, 1, 1)...)
		blend = append(blend, 0, 0) // flags=0, alpha=0
		blend = le32(blend, imageOff)
		blend = append(blend, rectBytes(0, 0, 1, 1)...)
		blend = append(blend, img...)
		if err := d.handle(msgDisplayDrawAlphaBlend, blend); err != nil {
			t.Fatal(err)
		}
		if d.changed {
			t.Fatal("alpha=0 DrawAlphaBlend marked display changed")
		}
		if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0x0000ff {
			t.Fatalf("alpha=0 modified pixel to %#06x, want 0x0000ff", got)
		}

		// Subsequent DrawCopy referencing cached image 301 must succeed.
		const copyOff = 57
		var fromCache []byte
		fromCache = le64(fromCache, 301)
		fromCache = append(fromCache, imageTypeFromCache, 0)
		fromCache = le32(fromCache, 1)
		fromCache = le32(fromCache, 1)

		var copyMsg []byte
		copyMsg = append(copyMsg, baseBytes(0, 0, 0, 1, 1)...)
		copyMsg = le32(copyMsg, copyOff)
		copyMsg = append(copyMsg, rectBytes(0, 0, 1, 1)...)
		copyMsg = le16(copyMsg, ropdOpPut)
		copyMsg = append(copyMsg, 0)
		copyMsg = append(copyMsg, maskNone()...)
		copyMsg = append(copyMsg, fromCache...)
		if err := d.handle(msgDisplayDrawCopy, copyMsg); err != nil {
			t.Fatalf("DrawCopy FROM_CACHE after alpha=0 failed: %v", err)
		}
		if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0x332211 {
			t.Fatalf("cached pixel = %#06x, want 0x332211", got)
		}
	})

	t.Run("updates_glz_window_for_later_glz_reference", func(t *testing.T) {
		d := testDisplay()
		if err := d.handle(msgDisplayMode, modeMsg(1, 1)); err != nil {
			t.Fatal(err)
		}
		putPix(d.pix, 1, 0, 0, 0x000000ff)

		// GLZ image 0: 1x1 literal B=0x10, G=0x20, R=0x30.
		s0 := glzHeader(lzImageTypeRGB32, true, 1, 1, 0, 64)
		s0 = append(s0, 0, 0x10, 0x20, 0x30)
		var img0 []byte
		img0 = le64(img0, 302)
		img0 = append(img0, imageTypeGLZRGB, 0)
		img0 = le32(img0, 1)
		img0 = le32(img0, 1)
		img0 = le32(img0, uint32(len(s0)))
		img0 = append(img0, s0...)

		const imageOff = 21 + 1 + 1 + 4 + 16
		var blend []byte
		blend = append(blend, baseBytes(0, 0, 0, 1, 1)...)
		blend = append(blend, 0, 0) // alpha=0
		blend = le32(blend, imageOff)
		blend = append(blend, rectBytes(0, 0, 1, 1)...)
		blend = append(blend, img0...)
		if err := d.handle(msgDisplayDrawAlphaBlend, blend); err != nil {
			t.Fatal(err)
		}
		if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0x0000ff {
			t.Fatalf("alpha=0 GLZ modified pixel to %#06x, want 0x0000ff", got)
		}

		// GLZ image 1 references image 0 at pixel 0, length 1.
		s1 := glzHeader(lzImageTypeRGB32, true, 1, 1, 1, 64)
		s1 = append(s1, 0x20, 0x00, 0x01)
		var img1 []byte
		img1 = le64(img1, 303)
		img1 = append(img1, imageTypeGLZRGB, 0)
		img1 = le32(img1, 1)
		img1 = le32(img1, 1)
		img1 = le32(img1, uint32(len(s1)))
		img1 = append(img1, s1...)

		const copyOff = 57
		var copyMsg []byte
		copyMsg = append(copyMsg, baseBytes(0, 0, 0, 1, 1)...)
		copyMsg = le32(copyMsg, copyOff)
		copyMsg = append(copyMsg, rectBytes(0, 0, 1, 1)...)
		copyMsg = le16(copyMsg, ropdOpPut)
		copyMsg = append(copyMsg, 0)
		copyMsg = append(copyMsg, maskNone()...)
		copyMsg = append(copyMsg, img1...)
		if err := d.handle(msgDisplayDrawCopy, copyMsg); err != nil {
			t.Fatalf("GLZ image referencing alpha=0 image failed: %v", err)
		}
		if got := pixAt(d.pix, 1, 0, 0) & 0xffffff; got != 0x302010 {
			t.Fatalf("GLZ pixel = %#06x, want 0x302010", got)
		}
	})
}
