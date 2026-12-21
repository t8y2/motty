package spice

import (
	"encoding/binary"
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
