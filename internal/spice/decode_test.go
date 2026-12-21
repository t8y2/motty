package spice

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math/rand/v2"
	"testing"
)

func be32s(vals ...uint32) []byte {
	b := make([]byte, 4*len(vals))
	for i, v := range vals {
		binary.BigEndian.PutUint32(b[i*4:], v)
	}
	return b
}

func lzHeader(typ, w, h, stride uint32, topDown bool) []byte {
	td := uint32(0)
	if topDown {
		td = 1
	}
	return append(be32s(lzMagic, lzVersion, typ, w, h, stride, td), nil...)
}

func TestDecodeLZRGB32(t *testing.T) {
	stream := lzHeader(lzImageTypeRGB32, 2, 1, 8, true)
	stream = append(stream, 1, 10, 20, 30, 40, 50, 60)
	img, err := decodeLZ(stream, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{10, 20, 30, 0xff, 40, 50, 60, 0xff}
	if !bytes.Equal(img.Pix, want) {
		t.Fatalf("got %v want %v", img.Pix, want)
	}
}

func TestDecodeLZRGB32ReferenceAndFlip(t *testing.T) {
	// 3x2, bottom-up, first row two pixels then a 1-pixel reference.
	stream := lzHeader(lzImageTypeRGB32, 3, 2, 12, false)
	// row 0 (bottom): literal 1,2,3 then literal 4,5,6, then ref distance 1 len 1.
	stream = append(stream, 1, 1, 2, 3, 4, 5, 6)
	// ref: len=1 -> base (ctrl>>5)=1; ofs distance 1 -> stored 0.
	stream = append(stream, 0x20, 0)
	// row 1 (top): literal 7,8,9,10,11,12,13,14,15
	stream = append(stream, 2, 7, 8, 9, 10, 11, 12, 13, 14, 15)
	img, err := decodeLZ(stream, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Top row should be row 1 pixels, bottom row row 0.
	want := []byte{
		7, 8, 9, 0xff, 10, 11, 12, 0xff, 13, 14, 15, 0xff,
		1, 2, 3, 0xff, 4, 5, 6, 0xff, 4, 5, 6, 0xff,
	}
	if !bytes.Equal(img.Pix, want) {
		t.Fatalf("got %v want %v", img.Pix, want)
	}
}

func TestDecodeLZPLT8(t *testing.T) {
	pal := &palette{ents: []uint32{0x112233, 0xaabbcc}}
	stream := lzHeader(lzImageTypePLT8, 2, 1, 2, true)
	stream = append(stream, 1, 0, 1)
	img, err := decodeLZ(stream, pal)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x33, 0x22, 0x11, 0xff, 0xcc, 0xbb, 0xaa, 0xff}
	if !bytes.Equal(img.Pix, want) {
		t.Fatalf("got %v want %v", img.Pix, want)
	}
}

func TestDecodeLZRGBA(t *testing.T) {
	stream := lzHeader(lzImageTypeRGBA, 2, 1, 8, true)
	stream = append(stream, 1, 1, 2, 3, 4, 5, 6) // RGB literals
	stream = append(stream, 1, 0x40, 0x80)       // alpha literals
	img, err := decodeLZ(stream, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{1, 2, 3, 0x40, 4, 5, 6, 0x80}
	if !bytes.Equal(img.Pix, want) || !img.HasAlpha {
		t.Fatalf("got %v alpha=%v", img.Pix, img.HasAlpha)
	}
}

func TestDecodeLZRGBAReferences(t *testing.T) {
	t.Run("rgb_and_alpha_runs", func(t *testing.T) {
		// Two runs of eight pixels with constant alpha:
		// RGB matches encode lengths 6 and 5 directly (bias 1 after len--).
		// The alpha match encodes length 12 as 7-1+3+3 (bias 3 after len--).
		stream := lzHeader(lzImageTypeRGBA, 16, 1, 64, true)
		stream = append(stream,
			1, 0x10, 0x20, 0x30, 0x10, 0x20, 0x30, 0xc0, 0,
			0, 0x11, 0x20, 0x30, 0xa0, 0,
			1, 0x11, 0x20, 0x30, 0x11, 0x20, 0x30,
			1, 0x80, 0x80, 0xe0, 3, 0, 1, 0x80, 0x80,
		)
		img, err := decodeLZ(stream, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := bytes.Repeat([]byte{0x10, 0x20, 0x30, 0x80}, 8)
		want = append(want, bytes.Repeat([]byte{0x11, 0x20, 0x30, 0x80}, 8)...)
		if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %x alpha=%v, want %x", img.Pix, img.HasAlpha, want)
		}
	})

	t.Run("min_and_extended_lengths", func(t *testing.T) {
		// 12x1 RGBA:
		// RGB pass: 1 lit P0 + len-1 ref (0x20,0) + 1 lit P1 + len-7 extended ref (0xe0,0,0) + 2 lits P2,P3.
		// Alpha pass: 1 lit 0x40 + len-9 extended ref (0xe0,0,0) + 2 lits 0x50,0x60.
		stream := lzHeader(lzImageTypeRGBA, 12, 1, 48, true)
		stream = append(stream,
			0, 0x01, 0x02, 0x03,
			0x20, 0,
			0, 0x04, 0x05, 0x06,
			0xe0, 0, 0,
			1, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c,
			0, 0x40,
			0xe0, 0, 0,
			1, 0x50, 0x60,
		)
		img, err := decodeLZ(stream, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := make([]byte, 0, 12*4)
		want = append(want, 0x01, 0x02, 0x03, 0x40, 0x01, 0x02, 0x03, 0x40)
		for range 8 {
			want = append(want, 0x04, 0x05, 0x06, 0x40)
		}
		want = append(want, 0x07, 0x08, 0x09, 0x50, 0x0a, 0x0b, 0x0c, 0x60)
		if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %x alpha=%v, want %x", img.Pix, img.HasAlpha, want)
		}
	})

	t.Run("bottom_up", func(t *testing.T) {
		// 4x2 bottom-up RGBA:
		// Wire row 0 (bottom): P0 + 3-pixel ref (0x60,0).
		// Wire row 1 (top):    P1 + 3-pixel ref (0x60,0).
		// Alpha: 0x20 + 3-pixel ref (0x20,0), then 0x90 + 3-pixel ref (0x20,0).
		stream := lzHeader(lzImageTypeRGBA, 4, 2, 16, false)
		stream = append(stream,
			0, 1, 2, 3, 0x60, 0,
			0, 4, 5, 6, 0x60, 0,
			0, 0x20, 0x20, 0,
			0, 0x90, 0x20, 0,
		)
		img, err := decodeLZ(stream, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := bytes.Repeat([]byte{4, 5, 6, 0x90}, 4)
		want = append(want, bytes.Repeat([]byte{1, 2, 3, 0x20}, 4)...)
		if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %x alpha=%v, want %x", img.Pix, img.HasAlpha, want)
		}
	})
}

func TestDecodeLZRGBARejectsOversizedReferences(t *testing.T) {
	// One literal leaves three pixels. A four-pixel match must fail in either pass.
	for name, payload := range map[string][]byte{
		"rgb":   {0, 1, 2, 3, 0x80, 0},
		"alpha": {0, 1, 2, 3, 0x60, 0, 0, 0x80, 0x40, 0},
	} {
		stream := append(lzHeader(lzImageTypeRGBA, 4, 1, 16, true), payload...)
		if _, err := decodeLZ(stream, nil); err == nil || err.Error() != "spice: LZ reference out of bounds" {
			t.Errorf("%s overflow: got %v", name, err)
		}
	}
}

func encodeTestLZPass(rng *rand.Rand, n int, alphaOnly bool, writeLit func(i int, out *[]byte), equal func(i, j int) bool) []byte {
	minMatch := 1
	lengthBias := 1
	if alphaOnly {
		minMatch = 3
		lengthBias = 3
	}
	var out []byte
	var lits []int
	flushLits := func() {
		for len(lits) > 0 {
			chunk := min(len(lits), lzMaxCopy)
			out = append(out, byte(chunk-1))
			for _, idx := range lits[:chunk] {
				writeLit(idx, &out)
			}
			lits = lits[chunk:]
		}
	}
	for i := 0; i < n; {
		bestDist, bestLen := 0, 0
		if i > 0 && rng.IntN(4) != 0 {
			// Try a few candidate offsets including dist=1 (RLE) and recent pixels.
			maxDist := min(i, lzMaxDistance+0xffff)
			candidates := []int{1, 2, 3, 4}
			if maxDist > 4 {
				candidates = append(candidates, rng.IntN(maxDist)+1)
			}
			for _, d := range candidates {
				if d > i {
					continue
				}
				m := 0
				for i+m < n && m < 300 && equal(i+m, i+m-d) {
					m++
				}
				if m >= minMatch && m > bestLen {
					bestDist, bestLen = d, m
				}
			}
		}
		if bestLen >= minMatch {
			flushLits()
			// Choose a valid sub-length >= minMatch to exercise short and extended lengths.
			useLen := bestLen
			if bestLen > minMatch && rng.IntN(2) == 0 {
				useLen = minMatch + rng.IntN(bestLen-minMatch+1)
			}
			encodedLen := useLen - lengthBias // maps to (ctrl>>5) - 1 (+ extra bytes)
			ofs := bestDist - 1
			var ctrl byte
			if encodedLen >= 6 {
				ctrl = 7 << 5
			} else {
				ctrl = byte(encodedLen+1) << 5
			}
			if ofs >= lzMaxDistance {
				ctrl |= 31
				out = append(out, ctrl)
				if encodedLen >= 6 {
					rem := encodedLen - 6
					for rem >= 255 {
						out = append(out, 255)
						rem -= 255
					}
					out = append(out, byte(rem))
				}
				ext := ofs - lzMaxDistance
				out = append(out, 255, byte(ext>>8), byte(ext))
			} else {
				ctrl |= byte(ofs >> 8)
				out = append(out, ctrl)
				if encodedLen >= 6 {
					rem := encodedLen - 6
					for rem >= 255 {
						out = append(out, 255)
						rem -= 255
					}
					out = append(out, byte(rem))
				}
				out = append(out, byte(ofs))
			}
			i += useLen
			continue
		}
		lits = append(lits, i)
		i++
	}
	flushLits()
	return out
}

func TestDecodeLZRGBARandomRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x5a17, 0xcafe))
	for tc := range 150 {
		w := rng.IntN(32) + 1
		h := rng.IntN(16) + 1
		topDown := tc%2 == 0
		// Exercise 16-bit extended distance (>= 8192 pixels) on one case.
		if tc == 0 {
			w, h = 128, 70
		}
		n := w * h
		// Small palette of RGBA pixels so both RGB and alpha passes produce frequent matches.
		paletteSize := rng.IntN(5) + 1
		pal := make([][4]byte, paletteSize)
		for i := range pal {
			pal[i] = [4]byte{byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256)), byte(rng.IntN(256))}
		}
		wirePix := make([]byte, n*4)
		for i := range n {
			p := pal[rng.IntN(paletteSize)]
			copy(wirePix[i*4:], p[:])
		}
		stream := lzHeader(lzImageTypeRGBA, uint32(w), uint32(h), uint32(w*4), topDown)
		stream = append(stream, encodeTestLZPass(
			rng, n, false,
			func(i int, out *[]byte) { *out = append(*out, wirePix[i*4], wirePix[i*4+1], wirePix[i*4+2]) },
			func(i, j int) bool {
				return wirePix[i*4] == wirePix[j*4] && wirePix[i*4+1] == wirePix[j*4+1] && wirePix[i*4+2] == wirePix[j*4+2]
			},
		)...)
		stream = append(stream, encodeTestLZPass(
			rng, n, true,
			func(i int, out *[]byte) { *out = append(*out, wirePix[i*4+3]) },
			func(i, j int) bool { return wirePix[i*4+3] == wirePix[j*4+3] },
		)...)
		img, err := decodeLZ(stream, nil)
		if err != nil {
			t.Fatalf("case %d (%dx%d topDown=%v): %v", tc, w, h, topDown, err)
		}
		want := append([]byte(nil), wirePix...)
		if !topDown {
			flipRows(want, w, h)
		}
		if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
			t.Fatalf("case %d (%dx%d topDown=%v): pixel mismatch", tc, w, h, topDown)
		}
	}
}

func glzHeader(typ byte, topDown bool, w, h int, id uint64, win uint32) []byte {
	t := typ
	if topDown {
		t |= 0x10
	}
	b := be32s(glzMagic, glzVersion)
	b = append(b, t)
	b = append(b, be32s(uint32(w), uint32(h), uint32(w*4))...)
	var idb [8]byte
	binary.BigEndian.PutUint64(idb[:], id)
	b = append(b, idb[:]...)
	b = append(b, be32s(win)...)
	return b
}

func TestDecodeGLZLiteralAndDictionary(t *testing.T) {
	w := newGLZWindow()
	s0 := glzHeader(lzImageTypeRGB32, true, 1, 1, 0, 64)
	s0 = append(s0, 0, 0x10, 0x20, 0x30)
	img0, err := w.decode(s0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img0.Pix, []byte{0x10, 0x20, 0x30, 0xff}) {
		t.Fatalf("img0 = %v", img0.Pix)
	}
	// Image 1 references image 0 at pixel 0, length 1.
	s1 := glzHeader(lzImageTypeRGB32, true, 1, 1, 1, 64)
	s1 = append(s1, 0x20, 0x00, 0x01)
	img1, err := w.decode(s1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img1.Pix, img0.Pix) {
		t.Fatalf("img1 = %v want %v", img1.Pix, img0.Pix)
	}
}

func TestDecodeGLZRGBAReferences(t *testing.T) {
	// libspice-server 0.15.1, two runs of eight pixels with constant alpha.
	// RGB matches encode lengths 6 and 5 directly. The alpha match encodes
	// 12 as 10, with two literals on either side.
	stream := glzHeader(lzImageTypeRGBA, true, 16, 1, 0, 0)
	stream = append(stream,
		1, 0x10, 0x20, 0x30, 0x10, 0x20, 0x30, 0xc0, 0, 0,
		0, 0x11, 0x20, 0x30, 0xa0, 0, 0,
		1, 0x11, 0x20, 0x30, 0x11, 0x20, 0x30,
		1, 0x80, 0x80, 0xe0, 3, 0, 0, 1, 0x80, 0x80,
	)
	img, err := newGLZWindow().decode(stream, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte{0x10, 0x20, 0x30, 0x80}, 8)
	want = append(want, bytes.Repeat([]byte{0x11, 0x20, 0x30, 0x80}, 8)...)
	if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
		t.Fatalf("got %x alpha=%v, want %x", img.Pix, img.HasAlpha, want)
	}
}

func TestDecodeGLZRGBARejectsOversizedReferences(t *testing.T) {
	// One literal leaves three pixels. A four-pixel match must fail in either pass.
	for name, payload := range map[string][]byte{
		"rgb":   {0, 1, 2, 3, 0x80, 0, 0},
		"alpha": {0, 1, 2, 3, 0x60, 0, 0, 0, 0x80, 0x40, 0, 0},
	} {
		stream := append(glzHeader(lzImageTypeRGBA, true, 4, 1, 0, 0), payload...)
		if _, err := newGLZWindow().decode(stream, nil); err == nil || err.Error() != "spice: GLZ reference overflows image" {
			t.Errorf("%s overflow: got %v", name, err)
		}
	}
}

func TestDecodeRawBitmap(t *testing.T) {
	// 2x1 top-down 8-bit indexed.
	img, err := decodeRawBitmap(bitmapFormat8Bit, bitmapFlagTopDown, 2, 1, 2, []byte{0, 1}, []uint32{0x112233, 0x445566})
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x33, 0x22, 0x11, 0xff, 0x66, 0x55, 0x44, 0xff}
	if !bytes.Equal(img.Pix, want) {
		t.Fatalf("got %v want %v", img.Pix, want)
	}
	// 1-bit LE: bit 0 is leftmost pixel.
	img, err = decodeRawBitmap(bitmapFormat1BitLE, bitmapFlagTopDown, 8, 1, 1, []byte{0x01}, []uint32{0, 0xffffff})
	if err != nil {
		t.Fatal(err)
	}
	if img.Pix[0] != 0xff || img.Pix[4] != 0 {
		t.Fatalf("unexpected 1-bit LE pixels %v", img.Pix)
	}
}

func TestDecodeRawBitmapBottomUp(t *testing.T) {
	t.Run("8bit_alpha", func(t *testing.T) {
		// 2x2 bottom-up 8-bit alpha: wire row 0 is bottom, wire row 1 is top.
		img, err := decodeRawBitmap(bitmapFormat8BitA, 0, 2, 2, 2, []byte{
			0x10, 0x20,
			0x30, 0x40,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{
			0, 0, 0, 0x30, 0, 0, 0, 0x40,
			0, 0, 0, 0x10, 0, 0, 0, 0x20,
		}
		if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %x (alpha=%v), want %x", img.Pix, img.HasAlpha, want)
		}
	})

	t.Run("indexed_8bit", func(t *testing.T) {
		pal := []uint32{0x112233, 0x445566, 0x778899, 0xaabbcc}
		img, err := decodeRawBitmap(bitmapFormat8Bit, 0, 2, 2, 2, []byte{
			0, 1,
			2, 3,
		}, pal)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{
			0x99, 0x88, 0x77, 0xff, 0xcc, 0xbb, 0xaa, 0xff,
			0x33, 0x22, 0x11, 0xff, 0x66, 0x55, 0x44, 0xff,
		}
		if !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %x, want %x", img.Pix, want)
		}
	})

	t.Run("indexed_1bit_le", func(t *testing.T) {
		pal := []uint32{0x000000, 0xffffff}
		// Wire row 0 (bottom) sets x=0; wire row 1 (top) sets x=1.
		img, err := decodeRawBitmap(bitmapFormat1BitLE, 0, 2, 2, 1, []byte{0x01, 0x02}, pal)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{
			0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0xff, 0xff,
			0xff, 0xff, 0xff, 0xff, 0x00, 0x00, 0x00, 0xff,
		}
		if !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %x, want %x", img.Pix, want)
		}
	})

	t.Run("direct_32bit", func(t *testing.T) {
		img, err := decodeRawBitmap(bitmapFormat32Bit, 0, 2, 2, 8, []byte{
			1, 2, 3, 4, 5, 6, 7, 8,
			9, 10, 11, 12, 13, 14, 15, 16,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{
			9, 10, 11, 0xff, 13, 14, 15, 0xff,
			1, 2, 3, 0xff, 5, 6, 7, 0xff,
		}
		if !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %v, want %v", img.Pix, want)
		}
	})

	t.Run("direct_rgba_tight_last_row", func(t *testing.T) {
		// Stride 8 for a 1px-wide RGBA image, with a tightly-packed 4-byte final wire row.
		img, err := decodeRawBitmap(bitmapFormatRGBA, 0, 1, 2, 8, []byte{
			1, 2, 3, 0x40, 0, 0, 0, 0,
			5, 6, 7, 0x80,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{
			5, 6, 7, 0x80,
			1, 2, 3, 0x40,
		}
		if !img.HasAlpha || !bytes.Equal(img.Pix, want) {
			t.Fatalf("got %v (alpha=%v), want %v", img.Pix, img.HasAlpha, want)
		}
	})
}

func TestDecodeLZ4(t *testing.T) {
	// Format header top_down=1, 32BIT. One block with literal token: 2
	// pixels of 4 bytes each.
	raw := []byte{10, 20, 30, 40, 50, 60, 70, 80}
	var block []byte
	block = append(block, byte(len(raw)<<4))
	block = append(block, raw...)
	stream := []byte{1, bitmapFormat32Bit}
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(len(block)))
	stream = append(stream, sz[:]...)
	stream = append(stream, block...)
	img, err := decodeLZ4(stream, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{10, 20, 30, 0xff, 50, 60, 70, 0xff}
	if !bytes.Equal(img.Pix, want) {
		t.Fatalf("got %v want %v", img.Pix, want)
	}
}

func TestDecodeJPEGAlpha(t *testing.T) {
	im := image.NewRGBA(image.Rect(0, 0, 2, 1))
	im.Set(0, 0, color.RGBA{255, 0, 0, 255})
	im.Set(1, 0, color.RGBA{0, 255, 0, 255})
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, im, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	alpha := lzHeader(lzImageTypeXXXA, 2, 1, 2, true)
	alpha = append(alpha, 1, 0x40, 0x80)
	img, err := decodeJPEGAlpha(jb.Bytes(), alpha, 0, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if img.Pix[3] != 0x40 || img.Pix[7] != 0x80 || !img.HasAlpha {
		t.Fatalf("unexpected alpha pixels %v", img.Pix)
	}
}
