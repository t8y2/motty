package orders

import (
	"encoding/binary"
	"testing"
)

func TestBresenhamHorizontal(t *testing.T) {
	w, h := 10, 5
	fb := make([]byte, w*h*4)
	s := &LineToState{
		StartX: 2, StartY: 2, EndX: 7, EndY: 2,
		PenColor: 0x0000FF, // red (wire: R in low byte)
		Rop2:     0x0D,     // COPYPEN
	}
	x, y, bw, bh := DrawLineTo(fb, w, h, s, 24, nil)
	if x != 2 || y != 2 || bw != 6 || bh != 1 {
		t.Errorf("bbox = (%d,%d,%d,%d), want (2,2,6,1)", x, y, bw, bh)
	}
	// Check pixel at (2,2) — bottom-up row = h-1-y = 2
	stride := w * 4
	for px := 2; px <= 7; px++ {
		off := (h-1-2)*stride + px*4
		if fb[off] != 0xFF || fb[off+1] != 0x00 || fb[off+2] != 0x00 {
			t.Errorf("pixel(%d,2) = RGBA(%d,%d,%d), want (255,0,0)",
				px, fb[off], fb[off+1], fb[off+2])
		}
	}
	// Check pixel outside the line is untouched
	off := (h-1-2)*stride + 1*4
	if fb[off] != 0 || fb[off+1] != 0 || fb[off+2] != 0 {
		t.Errorf("pixel(1,2) should be black, got RGBA(%d,%d,%d)", fb[off], fb[off+1], fb[off+2])
	}
}

func TestBresenhamVertical(t *testing.T) {
	w, h := 5, 10
	fb := make([]byte, w*h*4)
	s := &LineToState{
		StartX: 2, StartY: 1, EndX: 2, EndY: 8,
		PenColor: 0x00FF00, // green (wire: G in mid byte)
		Rop2:     0x0D,
	}
	_, _, bw, bh := DrawLineTo(fb, w, h, s, 24, nil)
	if bw != 1 || bh != 8 {
		t.Errorf("bbox size = (%d,%d), want (1,8)", bw, bh)
	}
	stride := w * 4
	for py := 1; py <= 8; py++ {
		off := (h-1-py)*stride + 2*4
		if fb[off+1] != 0xFF {
			t.Errorf("pixel(2,%d) G=%d, want 255", py, fb[off+1])
		}
	}
}

func TestBresenhamDiagonal(t *testing.T) {
	w, h := 10, 10
	fb := make([]byte, w*h*4)
	s := &LineToState{
		StartX: 0, StartY: 0, EndX: 4, EndY: 4,
		PenColor: 0xFFFFFF,
		Rop2:     0x0D,
	}
	DrawLineTo(fb, w, h, s, 24, nil)
	stride := w * 4
	// Diagonal: each (i,i) from 0..4 should be set
	for i := 0; i <= 4; i++ {
		off := (h-1-i)*stride + i*4
		if fb[off] != 0xFF || fb[off+1] != 0xFF || fb[off+2] != 0xFF {
			t.Errorf("pixel(%d,%d) not white", i, i)
		}
	}
}

func TestBresenhamROP2XOR(t *testing.T) {
	w, h := 5, 1
	fb := make([]byte, w*h*4)
	// Pre-fill pixel (2,0) with white
	fb[2*4] = 0xFF
	fb[2*4+1] = 0xFF
	fb[2*4+2] = 0xFF
	fb[2*4+3] = 0xFF

	s := &LineToState{
		StartX: 2, StartY: 0, EndX: 2, EndY: 0,
		PenColor: 0x0000FF, // red (wire: R in low byte)
		Rop2:     0x07,     // R2_XORPEN
	}
	DrawLineTo(fb, w, h, s, 24, nil)
	// White XOR Red(R=FF,G=0,B=0) → R=FF^FF=00, G=FF^00=FF, B=FF^00=FF
	off := 2 * 4
	if fb[off] != 0x00 || fb[off+1] != 0xFF || fb[off+2] != 0xFF {
		t.Errorf("XOR result RGBA(%d,%d,%d), want (0,255,255)", fb[off], fb[off+1], fb[off+2])
	}
}

func TestApplyROP3(t *testing.T) {
	tests := []struct {
		name          string
		rop           byte
		pat, src, dst byte
		want          byte
	}{
		{"SRCCOPY", 0xCC, 0x00, 0xAB, 0x55, 0xAB},
		{"BLACKNESS", 0x00, 0xFF, 0xFF, 0xFF, 0x00},
		{"WHITENESS", 0xFF, 0x00, 0x00, 0x00, 0xFF},
		{"SRCPAINT", 0xEE, 0x00, 0xA0, 0x55, 0xF5},   // src | dst
		{"SRCAND", 0x88, 0x00, 0xA0, 0x55, 0x00},     // src & dst
		{"SRCINVERT", 0x66, 0x00, 0xA0, 0x55, 0xF5},  // src ^ dst
		{"PATCOPY", 0xF0, 0xAB, 0x00, 0x00, 0xAB},    // pat
		{"NOTSRCCOPY", 0x33, 0x00, 0xA0, 0x55, 0x5F}, // ~src
		{"MERGEPAINT", 0xBB, 0x00, 0xA0, 0x55, 0x5F}, // ~src | dst
	}
	for _, tt := range tests {
		got := ApplyROP3(tt.rop, tt.pat, tt.src, tt.dst)
		if got != tt.want {
			t.Errorf("ROP3(%s): ApplyROP3(0x%02X, 0x%02X, 0x%02X, 0x%02X) = 0x%02X, want 0x%02X",
				tt.name, tt.rop, tt.pat, tt.src, tt.dst, got, tt.want)
		}
	}
}

func TestDecodeDeltaPoints(t *testing.T) {
	// Encode 2 delta entries: (10, -5), (0, 20)
	// Zero flags: entry0 x=present, y=present; entry1 x=zero, y=present
	// Flags byte: 0b00100000 = 0x20 (MSB first: 0,0,1,0, padding)
	//   bit7=0 (entry0.x present), bit6=0 (entry0.y present)
	//   bit5=1 (entry1.x zero), bit4=0 (entry1.y present)

	var buf [20]byte
	off := 0

	// cbData placeholder
	cbDataOff := off
	off++

	// flags: 1 byte for 2 entries
	buf[off] = 0x20 // entry0.x=present, entry0.y=present, entry1.x=zero, entry1.y=present
	off++

	// entry0.x = 10 (positive, fits in 6 bits, 1 byte)
	buf[off] = 10
	off++

	// entry0.y = -5 (negative, 1 byte: sign bit 6 set, bits 0-5 = 0x3B)
	// -5 as 6-bit signed = 0x3B, with sign flag = 0x7B
	buf[off] = 0x7B
	off++

	// entry1.y = 20 (positive, fits in 6 bits, 1 byte)
	buf[off] = 20
	off++

	// Write cbData
	buf[cbDataOff] = byte(off - 1) // total data after cbData byte

	dst := make([]int, 4)
	if !decodeDeltaPoints(buf[:off], 2, dst) {
		t.Fatal("decodeDeltaPoints returned false")
	}

	want := []int{10, -5, 0, 20}
	for i, w := range want {
		if dst[i] != w {
			t.Errorf("deltas[%d] = %d, want %d", i, dst[i], w)
		}
	}
}

func TestDecodeDeltaPointsTwoByteValue(t *testing.T) {
	// Single entry with a 2-byte X delta = 300
	// 300 = 0x012C. Encoded: first byte = 0x80 | (0x01) = 0x81, second byte = 0x2C
	var buf [10]byte
	off := 0

	cbDataOff := off
	off++

	// flags: 1 byte, entry0.x=present, entry0.y=zero
	buf[off] = 0x40 // bit7=0 (x present), bit6=1 (y zero)
	off++

	// entry0.x = 300: two-byte encoding
	buf[off] = 0x80 | 0x01 // bit7=twoBytes, bits0-5=high(0x01), bit6=0(positive)
	off++
	buf[off] = 0x2C // low byte
	off++

	buf[cbDataOff] = byte(off - 1)

	dst := make([]int, 2)
	if !decodeDeltaPoints(buf[:off], 1, dst) {
		t.Fatal("decode failed")
	}
	if dst[0] != 300 {
		t.Errorf("x delta = %d, want 300", dst[0])
	}
	if dst[1] != 0 {
		t.Errorf("y delta = %d, want 0", dst[1])
	}
}

func TestDrawPolyline(t *testing.T) {
	w, h := 20, 20
	fb := make([]byte, w*h*4)

	// Build coded delta list: 2 entries, both (5,0) → horizontal line segments
	var varBuf [20]byte
	off := 0
	varBuf[off] = 0 // cbData placeholder
	off++
	varBuf[off] = 0x00 // flags: all present
	off++
	varBuf[off] = 5 // entry0.x = 5
	off++
	varBuf[off] = 0 // entry0.y = 0 (but flag says present, so encode 0)
	off++
	varBuf[off] = 5 // entry1.x = 5
	off++
	varBuf[off] = 0 // entry1.y = 0
	off++
	varBuf[0] = byte(off - 1)

	s := &PolylineState{
		StartX:          5,
		StartY:          10,
		Rop2:            0x0D,
		PenColor:        0x0000FF, // red (wire: R in low byte)
		NumDeltaEntries: 2,
		VarLen:          uint8(off),
	}
	copy(s.VarBytes[:], varBuf[:off])

	x, y, bw, bh, _ := DrawPolyline(fb, w, h, s, nil, 24, nil)
	if x != 5 || y != 10 {
		t.Errorf("bbox origin = (%d,%d), want (5,10)", x, y)
	}
	if bw != 11 || bh != 1 {
		t.Errorf("bbox size = (%d,%d), want (11,1)", bw, bh)
	}

	// Check that pixels from x=5 to x=15 at y=10 are set
	stride := w * 4
	for px := 5; px <= 15; px++ {
		pOff := (h-1-10)*stride + px*4
		if fb[pOff] != 0xFF {
			t.Errorf("pixel(%d,10) R=%d, want 255", px, fb[pOff])
		}
	}
}

func TestDrawEllipseSCFilled(t *testing.T) {
	w, h := 30, 30
	fb := make([]byte, w*h*4)
	s := &EllipseSCState{
		Left: 5, Top: 5, Right: 25, Bottom: 25,
		Rop2:     0x0D,
		FillMode: 1,        // filled
		Color:    0x00FF00, // green (wire: G in mid byte)
	}
	x, y, bw, bh := DrawEllipseSC(fb, w, h, s, 24, nil)
	if x != 5 || y != 5 || bw != 20 || bh != 20 {
		t.Errorf("bbox = (%d,%d,%d,%d), want (5,5,20,20)", x, y, bw, bh)
	}

	// Center (15,15) must be filled
	stride := w * 4
	off := (h-1-15)*stride + 15*4
	if fb[off+1] != 0xFF {
		t.Errorf("center pixel G=%d, want 255", fb[off+1])
	}

	// Corner outside the ellipse (5,5) should be empty
	off = (h-1-5)*stride + 5*4
	if fb[off+1] != 0 {
		t.Errorf("corner pixel G=%d, want 0", fb[off+1])
	}
}

func TestDrawEllipseSCOutline(t *testing.T) {
	w, h := 30, 30
	fb := make([]byte, w*h*4)
	s := &EllipseSCState{
		Left: 5, Top: 5, Right: 25, Bottom: 25,
		Rop2:     0x0D,
		FillMode: 0,        // outline
		Color:    0x0000FF, // red (wire: R in low byte)
	}
	DrawEllipseSC(fb, w, h, s, 24, nil)

	// Center should NOT be filled (outline only)
	stride := w * 4
	off := (h-1-15)*stride + 15*4
	if fb[off] != 0 {
		t.Errorf("center pixel R=%d, want 0 (outline only)", fb[off])
	}

	// Top of ellipse (x=15, y=5) should be drawn
	off = (h-1-5)*stride + 15*4
	if fb[off] != 0xFF {
		t.Errorf("top pixel R=%d, want 255", fb[off])
	}
}

func TestDecodeLineTo(t *testing.T) {
	var s LineToState
	// Build field data: all 10 fields present (flags = 0x03FF)
	var data [32]byte
	off := 0
	binary.LittleEndian.PutUint16(data[off:], 2) // backMode=OPAQUE
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(10))) // startX
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(20))) // startY
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(100))) // endX
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(50))) // endY
	off += 2
	data[off] = 0x00   // backColor B
	data[off+1] = 0xFF // backColor G
	data[off+2] = 0x00 // backColor R
	off += 3
	data[off] = 0x0D // rop2 = COPYPEN
	off++
	data[off] = 0x00 // penStyle
	off++
	data[off] = 0x01 // penWidth
	off++
	data[off] = 0xFF   // penColor B
	data[off+1] = 0x00 // penColor G
	data[off+2] = 0x00 // penColor R
	off += 3

	newOff := decodeLineTo(data[:], 0, 0x03FF, false, &s)
	if newOff != off {
		t.Errorf("offset = %d, want %d", newOff, off)
	}
	if s.BackMode != 2 {
		t.Errorf("BackMode = %d, want 2", s.BackMode)
	}
	if s.StartX != 10 || s.StartY != 20 {
		t.Errorf("Start = (%d,%d), want (10,20)", s.StartX, s.StartY)
	}
	if s.EndX != 100 || s.EndY != 50 {
		t.Errorf("End = (%d,%d), want (100,50)", s.EndX, s.EndY)
	}
	if s.Rop2 != 0x0D {
		t.Errorf("Rop2 = 0x%02X, want 0x0D", s.Rop2)
	}
	if s.PenColor != 0x0000FF {
		t.Errorf("PenColor = 0x%06X, want 0x0000FF", s.PenColor)
	}
}

func TestDecodeEllipseSC(t *testing.T) {
	var s EllipseSCState
	// All 7 fields present (flags = 0x7F)
	var data [16]byte
	off := 0
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(5))) // left
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(10))) // top
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(50))) // right
	off += 2
	binary.LittleEndian.PutUint16(data[off:], uint16(int16(40))) // bottom
	off += 2
	data[off] = 0x0D // rop2
	off++
	data[off] = 0x01 // fillMode
	off++
	data[off] = 0x00   // color B
	data[off+1] = 0xFF // color G
	data[off+2] = 0x00 // color R
	off += 3

	newOff := decodeEllipseSC(data[:], 0, 0x7F, false, &s)
	if newOff != off {
		t.Errorf("offset = %d, want %d", newOff, off)
	}
	if s.Left != 5 || s.Top != 10 || s.Right != 50 || s.Bottom != 40 {
		t.Errorf("rect = (%d,%d,%d,%d), want (5,10,50,40)", s.Left, s.Top, s.Right, s.Bottom)
	}
	if s.Rop2 != 0x0D {
		t.Errorf("Rop2 = 0x%02X, want 0x0D", s.Rop2)
	}
	if s.FillMode != 1 {
		t.Errorf("FillMode = %d, want 1", s.FillMode)
	}
}

func TestRenderFastGlyphInline(t *testing.T) {
	var cache GlyphCache
	s := &FastIndexState{
		CacheID:   0,
		FDrawing:  0x0100,   // flAccel=1 (SO_CHAR_INC_EQUAL_BM_BASE), ulCharInc=0
		BackColor: 0xFFFFFF, // wire field 4: actually the glyph colour
		ForeColor: 0x000000, // wire field 5: actually the background colour
		BkLeft:    0, BkTop: 0, BkRight: 8, BkBottom: 8,
		OpLeft: 0, OpTop: 0, OpRight: 0, OpBottom: 0,
		X: 0, Y: 8,
	}

	// GLYPH_DATA_V2: glyph index 42, then x=0, y=0, cx=4, cy=4. The FastGlyph
	// order encodes these with "2-byte" variable fields, so a small value takes
	// a single byte each. The remaining bytes are the 4x4 1bpp bitmap.
	s.VarLen = 9
	copy(s.VarBytes[:], []byte{
		42,                     // glyph index
		0x00,                   // x = 0 (signed, one byte)
		0x00,                   // y = 0 (signed, one byte)
		0x04,                   // cx = 4 (unsigned, one byte)
		0x04,                   // cy = 4 (unsigned, one byte)
		0xF0, 0xF0, 0xF0, 0xF0, // 4 rows, 1 byte each
	})

	pixels, x, y, w, h, _ := RenderFastGlyph(nil, s, &cache, 24, nil, 800, 600)
	if pixels == nil {
		t.Fatal("RenderFastGlyph returned nil pixels")
	}
	if x != 0 || y != 0 || w != 8 || h != 8 {
		t.Errorf("rect = (%d,%d,%d,%d), want (0,0,8,8)", x, y, w, h)
	}

	g := cache.Get(0, 42)
	if g == nil {
		t.Fatal("glyph not cached")
	}
	if g.CX != 4 || g.CY != 4 {
		t.Errorf("cached glyph size = (%d,%d), want (4,4)", g.CX, g.CY)
	}
	if len(g.Data) != 4 || g.Data[0] != 0xF0 {
		t.Errorf("cached glyph data = %v, want four 0xF0 bytes", g.Data)
	}
}

func TestParseGlyphDataV2TwoByteFields(t *testing.T) {
	// x=0 (one byte), y=-10 (signed: 0x40|10 = 0x4A), cx=200 (two bytes
	// 0x80,0xC8), cy=1 (one byte), then the 25-byte bitmap for a 200x1 cell.
	data := []byte{
		0x00,       // x = 0
		0x4A,       // y = -10
		0x80, 0xC8, // cx = 200
		0x01, // cy = 1
	}
	data = append(data, make([]byte, (200+7)/8)...)

	g, ok := parseGlyphDataV2(data)
	if !ok {
		t.Fatal("parseGlyphDataV2 rejected a valid two-byte cx")
	}
	if g.X != 0 || g.Y != -10 {
		t.Errorf("origin = (%d,%d), want (0,-10)", g.X, g.Y)
	}
	if g.CX != 200 || g.CY != 1 {
		t.Errorf("cell = (%d,%d), want (200,1)", g.CX, g.CY)
	}
	if len(g.Data) != 25 {
		t.Errorf("bitmap length = %d, want 25", len(g.Data))
	}
}

func TestParseGlyphDataV2RejectsShortBitmap(t *testing.T) {
	// cx=4, cy=4 needs 4 bitmap bytes; providing three must be rejected rather
	// than caching a truncated glyph.
	data := []byte{0x00, 0x00, 0x04, 0x04, 0xF0, 0xF0, 0xF0}
	if _, ok := parseGlyphDataV2(data); ok {
		t.Fatal("parseGlyphDataV2 accepted a truncated bitmap")
	}
}

func TestResolveFastOpaqueRect(t *testing.T) {
	// Background rect: (10,20)-(18,30).
	const bkL, bkT, bkR, bkH = 10, 20, 18, 30
	tests := []struct {
		name                       string
		opL, opT, opR, opB         int16
		wantL, wantT, wantR, wantB int16
	}{
		{"all-absent 0x0F", 0, 0x0F, 0, -32768, bkL, bkT, bkR, bkH},
		{"erase-to-end 0x0D", 0, 0x0D, 32766, -32768, bkL, bkT, 32766, bkH},
		{"zero left/right substitute", 0, 20, 0, 30, bkL, 20, bkR, 30},
		{"explicit rect kept", 12, 22, 16, 28, 12, 22, 16, 28},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, top, r, b := resolveFastOpaqueRect(bkL, bkT, bkR, bkH, tt.opL, tt.opT, tt.opR, tt.opB)
			if l != tt.wantL || top != tt.wantT || r != tt.wantR || b != tt.wantB {
				t.Errorf("resolved = (%d,%d,%d,%d), want (%d,%d,%d,%d)",
					l, top, r, b, tt.wantL, tt.wantT, tt.wantR, tt.wantB)
			}
		})
	}
}

// TestRenderFastIndexCompactOpaqueRectFillsBackground pins the fix for
// MS-RDPEGDI 2.2.2.2.1.1.2.14's compact opaque rectangle: when the four edges
// match the text background (0x0F), the cell background MUST be painted
// opaque. Reading OpLeft/OpRight as literal zero made the rectangle empty, so
// the pixels stayed transparent (alpha=0) and the compositor kept stale
// content — the transparent ghosting seen on legacy GDI-order servers.
func TestRenderFastIndexCompactOpaqueRectFillsBackground(t *testing.T) {
	var cache GlyphCache
	s := &FastIndexState{
		CacheID:   0,
		FDrawing:  0x0300,   // flAccel=SO_HORIZONTAL|DEFAULT, ulCharInc=0
		BackColor: 0xFFFFFF, // text colour
		ForeColor: 0x000000, // opaque-rectangle (background) colour
		BkLeft:    0, BkTop: 0, BkRight: 8, BkBottom: 10,
		OpLeft: 0, OpTop: 0x0F, OpRight: 0, OpBottom: -32768, // all four edges == bk
		X: 0, Y: 0,
	}
	s.VarLen = 1
	s.VarBytes[0] = 7 // one glyph index, not cached: only the background is drawn

	pixels, x, y, w, h, _ := RenderFastIndex(nil, s, &cache, 24, nil, 800, 600)
	if pixels == nil {
		t.Fatal("RenderFastIndex returned nil pixels for a compact opaque rect")
	}
	if x != 0 || y != 0 || w != 8 || h != 10 {
		t.Fatalf("rect = (%d,%d,%d,%d), want (0,0,8,10)", x, y, w, h)
	}
	for i := 3; i < w*h*4; i += 4 {
		if pixels[i] != 0xFF {
			t.Fatalf("background pixel %d has alpha %d, want 255 (opaque)", i/4, pixels[i])
		}
	}
}

// TestRenderFastIndexEraseToEndOfLineClamped mirrors the annotated FastGlyph
// dump in MS-RDPEGDI 4.1.15: OpBottom=-32768 with OpTop=0x0D keeps the real
// OpRight (0x7FFE = "erase all the way right"), which must be clamped to the
// framebuffer and painted, not dropped because OpBottom is a sentinel.
func TestRenderFastIndexEraseToEndOfLineClamped(t *testing.T) {
	var cache GlyphCache
	fbW, fbH := 200, 200
	fb := make([]byte, fbW*fbH*4)
	s := &FastIndexState{
		CacheID:   6,
		FDrawing:  0x0300,
		BackColor: 0xFFFFFF,
		ForeColor: 0x000000,
		BkLeft:    139, BkTop: 177, BkRight: 147, BkBottom: 190,
		OpLeft: 0, OpTop: 0x0D, OpRight: 32766, OpBottom: -32768,
		X: -32768, Y: 187,
	}
	s.VarLen = 1
	s.VarBytes[0] = 9

	x, y, w, h := RenderFastIndexFB(fb, fbW, fbH, s, &cache, 24, nil)
	if x != 139 || y != 177 || w != 200-139 || h != 13 {
		t.Fatalf("dirty rect = (%d,%d,%d,%d), want (139,177,%d,13)", x, y, w, h, 200-139)
	}
	// A pixel that only the background fill can paint (right of the 8px glyph cell).
	row := fbH - 1 - 180
	off := row*fbW*4 + 150*4
	if fb[off+3] != 0xFF {
		t.Fatalf("pixel(150,180) alpha = %d, want 255 (opaque background fill)", fb[off+3])
	}
}
