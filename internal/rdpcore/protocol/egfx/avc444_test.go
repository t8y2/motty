package egfx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"log/slog"
	"testing"
)

func avc420MetaForTest(regions []avcRect, nal []byte) []byte {
	b := make([]byte, 4+len(regions)*10+len(nal))
	binary.LittleEndian.PutUint32(b[0:4], uint32(len(regions)))
	off := 4
	for _, r := range regions {
		binary.LittleEndian.PutUint16(b[off:], uint16(r.left))
		binary.LittleEndian.PutUint16(b[off+2:], uint16(r.top))
		binary.LittleEndian.PutUint16(b[off+4:], uint16(r.right))
		binary.LittleEndian.PutUint16(b[off+6:], uint16(r.bottom))
		off += 8
	}
	for range regions {
		b[off], b[off+1] = 26, 85
		off += 2
	}
	copy(b[off:], nal)
	return b
}

// avc444StreamForTest builds RFX_AVC444_BITMAP_STREAM data. lc is the
// subframe layout (0 both, 1 luma only, 2 chroma only).
func avc444StreamForTest(lc uint32, first, second []byte) []byte {
	cb := 0
	if lc == 0 || lc == 1 {
		cb = len(first)
	}
	var out []byte
	hdr := make([]byte, 4)
	binary.LittleEndian.PutUint32(hdr, uint32(cb)|(lc<<30))
	out = append(out, hdr...)
	if lc == 0 || lc == 1 {
		out = append(out, first...)
	}
	if lc == 0 {
		out = append(out, second...)
	}
	if lc == 2 {
		out = append(out, first...)
	}
	return out
}

func avc444WireForTest(surfID, codecID uint16, dest avcRect, data []byte) []byte {
	wire := make([]byte, 17+len(data))
	binary.LittleEndian.PutUint16(wire[0:2], surfID)
	binary.LittleEndian.PutUint16(wire[2:4], codecID)
	wire[4] = PixelFormatXRGB8888
	binary.LittleEndian.PutUint16(wire[5:7], uint16(dest.left))
	binary.LittleEndian.PutUint16(wire[7:9], uint16(dest.top))
	binary.LittleEndian.PutUint16(wire[9:11], uint16(dest.right))
	binary.LittleEndian.PutUint16(wire[11:13], uint16(dest.bottom))
	binary.LittleEndian.PutUint32(wire[13:17], uint32(len(data)))
	copy(wire[17:], data)
	return wire
}

func nv12ForTest(width, height int) H264YUV420 {
	uvStride := (width + 1) &^ 1
	uvRows := height/2 + height%2
	return H264YUV420{
		Y:       make([]byte, width*height),
		UV:      make([]byte, uvStride*uvRows),
		YStride: width, UVStride: uvStride,
		Width: width, Height: height,
	}
}

func setLumaForTest(p *H264YUV420, x, y int, v byte) {
	p.Y[y*p.YStride+x] = v
}

func setChromaForTest(p *H264YUV420, cx, cy int, u, v byte) {
	off := cy*p.UVStride + cx*2
	p.UV[off], p.UV[off+1] = u, v
}

type rgbForTest [4]byte

func wantRGBA(r, g, b byte) rgbForTest { return rgbForTest{r, g, b, 255} }

func checkSurfaceRectForTest(t *testing.T, surf *Surface, rect avcRect, want [][]rgbForTest) {
	t.Helper()
	stride := int(surf.Width) * 4
	for y := rect.top; y < rect.bottom; y++ {
		for x := rect.left; x < rect.right; x++ {
			off := y*stride + x*4
			got := surf.Data[off : off+4]
			w := want[y-rect.top][x-rect.left]
			if !bytes.Equal(got, w[:]) {
				t.Fatalf("pixel (%d,%d) = %v, want %v", x, y, got, w)
			}
		}
	}
}

// decoderWithAVC444 fakes the platform decoder for a two-view update: the
// first DecodeYUV420 returns main, the second auxiliary.
func decoderWithAVC444(mainNAL, auxNAL []byte, main, aux H264YUV420) *fakeH264Decoder {
	d := &fakeH264Decoder{}
	d.onYUV = func(unit []byte) (H264YUV420, bool, error) {
		switch {
		case bytes.Equal(unit, mainNAL):
			return main, true, nil
		case bytes.Equal(unit, auxNAL):
			return aux, true, nil
		default:
			return H264YUV420{}, false, errors.New("unexpected access unit")
		}
	}
	return d
}

// decoderForView fakes one independent AVC444 view decoder: it accepts only
// that view's access units.
func decoderForView(nal []byte, pic H264YUV420) *fakeH264Decoder {
	d := &fakeH264Decoder{}
	d.onYUV = func(unit []byte) (H264YUV420, bool, error) {
		if !bytes.Equal(unit, nal) {
			return H264YUV420{}, false, errors.New("unexpected access unit")
		}
		return pic, true, nil
	}
	return d
}

func TestParseAVC444Views(t *testing.T) {
	mainNAL := []byte{0, 0, 0, 1, 0x65, 0xAA}
	auxNAL := []byte{0, 0, 0, 1, 0x41, 0xBB}
	mainMeta := avc420MetaForTest([]avcRect{{1, 2, 3, 4}, {5, 6, 7, 8}}, mainNAL)
	auxMeta := avc420MetaForTest([]avcRect{{9, 10, 11, 12}}, auxNAL)

	t.Run("both views", func(t *testing.T) {
		views, err := parseAVC444Views(avc444StreamForTest(0, mainMeta, auxMeta))
		if err != nil {
			t.Fatal(err)
		}
		if !views.hasMain || !views.hasAux {
			t.Fatalf("hasMain=%v hasAux=%v, want both", views.hasMain, views.hasAux)
		}
		if !bytes.Equal(views.main.nal, mainNAL) || !bytes.Equal(views.aux.nal, auxNAL) {
			t.Fatalf("NALs = %x and %x, want %x and %x", views.main.nal, views.aux.nal, mainNAL, auxNAL)
		}
		if len(views.main.regions) != 2 || views.main.regions[0] != (H264Region{Left: 1, Top: 2, Right: 3, Bottom: 4, QPVal: 26, QualityVal: 85}) {
			t.Fatalf("main regions = %+v", views.main.regions)
		}
		if len(views.aux.regions) != 1 || views.aux.regions[0] != (H264Region{Left: 9, Top: 10, Right: 11, Bottom: 12, QPVal: 26, QualityVal: 85}) {
			t.Fatalf("aux regions = %+v", views.aux.regions)
		}
	})
	t.Run("luma only", func(t *testing.T) {
		views, err := parseAVC444Views(avc444StreamForTest(1, mainMeta, nil))
		if err != nil {
			t.Fatal(err)
		}
		if !views.hasMain || views.hasAux || !bytes.Equal(views.main.nal, mainNAL) {
			t.Fatalf("views = main %v aux %v", views.hasMain, views.hasAux)
		}
	})
	t.Run("chroma only", func(t *testing.T) {
		views, err := parseAVC444Views(avc444StreamForTest(2, auxMeta, nil))
		if err != nil {
			t.Fatal(err)
		}
		if views.hasMain || !views.hasAux || !bytes.Equal(views.aux.nal, auxNAL) {
			t.Fatalf("views = main %v aux %v", views.hasMain, views.hasAux)
		}
	})
	t.Run("invalid", func(t *testing.T) {
		if _, err := parseAVC444Views([]byte{0, 0, 0}); err == nil {
			t.Fatal("short header accepted")
		}
		badLC := avc444StreamForTest(0, mainMeta, auxMeta)
		badLC[3] |= 0xC0
		if _, err := parseAVC444Views(badLC); err == nil {
			t.Fatal("LC=3 accepted")
		}
		truncated := avc444StreamForTest(0, mainMeta, auxMeta)
		binary.LittleEndian.PutUint32(truncated[0:4], uint32(len(mainMeta)+10))
		if _, err := parseAVC444Views(truncated); err == nil {
			t.Fatal("first stream past the buffer accepted")
		}
		if _, err := parseAVC444Views(avc444StreamForTest(0, []byte{0, 0, 0, 1}, nil)); err == nil {
			t.Fatal("truncated metablock accepted")
		}
	})
}

func TestReverseFilterThreshold(t *testing.T) {
	cases := []struct {
		name                        string
		avg, right, below, diagonal byte
		want                        byte
	}{
		{"reversed", 100, 60, 40, 120, 180},
		{"clamp high", 150, 180, 90, 60, 255},
		{"below threshold keeps average", 140, 170, 200, 70, 140},
		{"difference 29 keeps average", 100, 92, 92, 92, 100},
		{"difference 30 applies", 100, 90, 90, 90, 130},
	}
	for _, tc := range cases {
		if got := reverseFilter(tc.avg, tc.right, tc.below, tc.diagonal); got != tc.want {
			t.Errorf("%s: reverseFilter = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestAVC444MainViewColorsTheSurface(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(16, 16)
	setLumaForTest(&main, 0, 0, 0)
	setLumaForTest(&main, 1, 0, 50)
	setLumaForTest(&main, 2, 0, 10)
	setLumaForTest(&main, 3, 0, 20)
	setLumaForTest(&main, 0, 1, 100)
	setLumaForTest(&main, 1, 1, 235)
	setLumaForTest(&main, 2, 1, 30)
	setLumaForTest(&main, 3, 1, 40)
	setChromaForTest(&main, 0, 0, 128, 128)
	setChromaForTest(&main, 1, 0, 200, 150)
	decoder := &fakeH264Decoder{}
	decoder.onYUV = func(unit []byte) (H264YUV420, bool, error) {
		if !bytes.Equal(unit, mainNAL) {
			return H264YUV420{}, false, errors.New("unexpected access unit")
		}
		return main, true, nil
	}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	var notifications []imageRectForTest
	h.OnStridedBitmap(func(_ uint16, x, y, w, hh int, _ []byte, _ int) {
		notifications = append(notifications, imageRectForTest{x, y, w, hh})
	})
	createTestSurface(h, 1, 4, 2)
	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))

	if len(notifications) != 1 || notifications[0] != (imageRectForTest{0, 0, 4, 2}) {
		t.Fatalf("notifications = %v, want [0,0 4x2]", notifications)
	}
	want := [][]rgbForTest{
		{wantRGBA(0, 0, 0), wantRGBA(50, 50, 50), wantRGBA(44, 0, 143), wantRGBA(54, 0, 153)},
		{wantRGBA(100, 100, 100), wantRGBA(235, 235, 235), wantRGBA(64, 6, 163), wantRGBA(74, 16, 173)},
	}
	checkSurfaceRectForTest(t, h.surfaces[1], avcRect{0, 0, 4, 2}, want)
	if len(decoder.yuvInputs) != 1 || !bytes.Equal(decoder.yuvInputs[0], mainNAL) {
		t.Fatalf("decoder inputs = %x, want [%x]", decoder.yuvInputs, mainNAL)
	}
}

type imageRectForTest struct {
	x, y, w, h int
}

func TestAVC444V1CombinesAuxiliaryChroma(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	auxNAL := []byte{0, 0, 0, 1, 0x41, 2}
	main := nv12ForTest(16, 16)
	aux := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 128)
		}
	}
	setChromaForTest(&main, 0, 0, 100, 150)
	setChromaForTest(&main, 1, 0, 110, 140)
	// B4/B5: odd rows (row 1) take all columns from auxiliary luma row 0
	// (U) and row 8 (V); B6/B7: even row (row 0) odd columns from its chroma.
	setChromaForTest(&aux, 0, 0, 60, 180)
	setChromaForTest(&aux, 1, 0, 70, 170)
	for x, v := range []byte{40, 120, 80, 130} {
		setLumaForTest(&aux, x, 0, v)
	}
	for x, v := range []byte{90, 60, 200, 70} {
		setLumaForTest(&aux, x, 8, v)
	}
	decoder := decoderWithAVC444(mainNAL, auxNAL, main, aux)
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	var bitmaps int
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	createTestSurface(h, 1, 4, 2)
	stream := avc444StreamForTest(0,
		avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL),
		avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, auxNAL))
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))

	want := [][]rgbForTest{
		{wantRGBA(255, 58, 224), wantRGBA(209, 116, 1), wantRGBA(146, 116, 187), wantRGBA(194, 119, 20)},
		{wantRGBA(68, 162, 0), wantRGBA(20, 161, 113), wantRGBA(241, 103, 38), wantRGBA(36, 154, 131)},
	}
	checkSurfaceRectForTest(t, h.surfaces[1], avcRect{0, 0, 4, 2}, want)
	if len(decoder.yuvInputs) != 2 || !bytes.Equal(decoder.yuvInputs[0], mainNAL) || !bytes.Equal(decoder.yuvInputs[1], auxNAL) {
		t.Fatalf("decoder inputs = %x, want main then aux", decoder.yuvInputs)
	}
	if bitmaps != 1 {
		t.Fatalf("bitmaps = %d, want 1", bitmaps)
	}
}

func TestAVC444V2CombinesAuxiliaryChroma(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	auxNAL := []byte{0, 0, 0, 1, 0x41, 2}
	// A 12-pixel surface codes AVC444v2 at the 32-aligned width W=32: U sits
	// in cols [0,6) and V at col 16+[0,6) of the auxiliary luma row, and the
	// chroma planes hold four-column groups at quarter offset 8.
	main := nv12ForTest(32, 16)
	aux := nv12ForTest(32, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 12; x++ {
			setLumaForTest(&main, x, y, 128)
		}
	}
	for bx := 0; bx < 6; bx++ {
		setChromaForTest(&main, bx, 0, 100, 150)
	}
	uRow0 := []byte{60, 62, 64, 66, 68, 70}
	vRow0 := []byte{180, 178, 176, 174, 172, 170}
	uRow1 := []byte{80, 82, 84, 86, 88, 90}
	vRow1 := []byte{120, 122, 124, 126, 128, 130}
	for k := range uRow0 {
		setLumaForTest(&aux, k, 0, uRow0[k])
		setLumaForTest(&aux, 16+k, 0, vRow0[k])
		setLumaForTest(&aux, k, 1, uRow1[k])
		setLumaForTest(&aux, 16+k, 1, vRow1[k])
	}
	// Chroma plane row 0: left quarter samples 0..2 (U-side) and right
	// quarter samples 8..10 (V-side), each sample carrying U and V bytes.
	for k, uv := range [][2]byte{{10, 20}, {12, 22}, {14, 24}, {150, 160}, {152, 162}, {154, 164}} {
		cx := k
		if k >= 3 {
			cx = 8 + (k - 3)
		}
		setChromaForTest(&aux, cx, 0, uv[0], uv[1])
	}
	decoder := decoderWithAVC444(mainNAL, auxNAL, main, aux)
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	createTestSurface(h, 1, 12, 2)
	stream := avc444StreamForTest(0,
		avc420MetaForTest([]avcRect{{0, 0, 12, 2}}, mainNAL),
		avc420MetaForTest([]avcRect{{0, 0, 12, 2}}, auxNAL))
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444v2, avcRect{0, 0, 12, 2}, stream))

	want := [][]rgbForTest{
		{
			wantRGBA(162, 94, 255), wantRGBA(209, 116, 1), wantRGBA(162, 97, 255), wantRGBA(206, 116, 5),
			wantRGBA(162, 96, 255), wantRGBA(203, 117, 9), wantRGBA(162, 99, 255), wantRGBA(200, 118, 12),
			wantRGBA(162, 98, 255), wantRGBA(197, 118, 16), wantRGBA(162, 101, 255), wantRGBA(194, 119, 20),
		},
		{
			wantRGBA(162, 139, 0), wantRGBA(115, 140, 38), wantRGBA(178, 133, 0), wantRGBA(118, 139, 42),
			wantRGBA(165, 138, 0), wantRGBA(121, 138, 46), wantRGBA(181, 131, 0), wantRGBA(124, 136, 50),
			wantRGBA(168, 137, 0), wantRGBA(128, 135, 53), wantRGBA(184, 130, 0), wantRGBA(131, 134, 57),
		},
	}
	checkSurfaceRectForTest(t, h.surfaces[1], avcRect{0, 0, 12, 2}, want)
}

func TestAVC444LumaThenChromaOnlyUpdatesCombine(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	auxNAL := []byte{0, 0, 0, 1, 0x41, 2}
	main := nv12ForTest(16, 16)
	aux := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 128)
		}
	}
	setChromaForTest(&main, 0, 0, 100, 150)
	setChromaForTest(&main, 1, 0, 100, 150)
	setChromaForTest(&aux, 0, 0, 60, 180)
	setChromaForTest(&aux, 1, 0, 70, 170)
	for x, v := range []byte{40, 120, 80, 130} {
		setLumaForTest(&aux, x, 0, v)
	}
	for x, v := range []byte{90, 60, 200, 70} {
		setLumaForTest(&aux, x, 8, v)
	}
	mainDec := decoderForView(mainNAL, main)
	auxDec := decoderForView(auxNAL, aux)
	var created int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		created++
		if created == 1 {
			return mainDec, nil
		}
		return auxDec, nil
	})
	var bitmaps int
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	createTestSurface(h, 1, 4, 2)

	lumaStream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, lumaStream))
	gray := wantRGBA(162, 122, 76)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			off := y*16 + x*4
			if got := h.surfaces[1].Data[off : off+4]; !bytes.Equal(got, gray[:]) {
				t.Fatalf("after luma-only update pixel (%d,%d) = %v, want %v", x, y, got, gray)
			}
		}
	}

	chromaStream := avc444StreamForTest(2, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, auxNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, chromaStream))
	want := [][]rgbForTest{
		{wantRGBA(255, 58, 224), wantRGBA(209, 116, 1), wantRGBA(162, 122, 76), wantRGBA(194, 119, 20)},
		{wantRGBA(68, 162, 0), wantRGBA(20, 161, 113), wantRGBA(241, 103, 38), wantRGBA(36, 154, 131)},
	}
	// px2 keeps the main view's block chroma (100,150): the reverse filter
	// change is below the threshold.
	checkSurfaceRectForTest(t, h.surfaces[1], avcRect{0, 0, 4, 2}, want)
	if created != 2 {
		t.Fatalf("decoder factory calls = %d, want 2 (main and auxiliary views use separate decoders)", created)
	}
	if len(mainDec.yuvInputs) != 1 || !bytes.Equal(mainDec.yuvInputs[0], mainNAL) {
		t.Fatalf("main decoder inputs = %x, want only %x", mainDec.yuvInputs, mainNAL)
	}
	if len(auxDec.yuvInputs) != 1 || !bytes.Equal(auxDec.yuvInputs[0], auxNAL) {
		t.Fatalf("auxiliary decoder inputs = %x, want only %x", auxDec.yuvInputs, auxNAL)
	}
	if bitmaps != 2 {
		t.Fatalf("bitmaps = %d, want 2", bitmaps)
	}
}

func TestAVC444ChromaOnlyWithoutPicturePaintsNothing(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	auxNAL := []byte{0, 0, 0, 1, 0x41, 2}
	aux := nv12ForTest(16, 16)
	decoder := &fakeH264Decoder{yuv: aux, yuvOK: true}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	var bitmaps int
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	createTestSurface(h, 1, 4, 2)
	before := append([]byte(nil), h.surfaces[1].Data...)
	chromaStream := avc444StreamForTest(2, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, auxNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, chromaStream))
	if bitmaps != 0 || len(decoder.yuvInputs) != 0 {
		t.Fatalf("bitmaps = %d, decoder calls = %d, want 0 and 0", bitmaps, len(decoder.yuvInputs))
	}
	if !bytes.Equal(before, h.surfaces[1].Data) {
		t.Fatal("a chroma-only update changed a surface with no picture")
	}
}

func TestAVC444LocalPictureIsPlacedAtDestinationOrigin(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(4, 2)
	setLumaForTest(&main, 0, 0, 10)
	setLumaForTest(&main, 1, 0, 20)
	setLumaForTest(&main, 2, 0, 30)
	setLumaForTest(&main, 3, 0, 40)
	setLumaForTest(&main, 0, 1, 50)
	setLumaForTest(&main, 1, 1, 60)
	setLumaForTest(&main, 2, 1, 70)
	setLumaForTest(&main, 3, 1, 80)
	setChromaForTest(&main, 0, 0, 128, 128)
	setChromaForTest(&main, 1, 0, 128, 128)
	decoder := &fakeH264Decoder{yuv: main, yuvOK: true}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	var gotX, gotY, gotW, gotH int
	h.OnStridedBitmap(func(_ uint16, x, y, w, hh int, _ []byte, _ int) { gotX, gotY, gotW, gotH = x, y, w, hh })
	createTestSurface(h, 1, 20, 20)
	dest := avcRect{5, 7, 9, 9}
	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{dest}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, dest, stream))
	if gotX != 5 || gotY != 7 || gotW != 4 || gotH != 2 {
		t.Fatalf("notification = (%d,%d) %dx%d, want (5,7) 4x2", gotX, gotY, gotW, gotH)
	}
	want := [][]rgbForTest{
		{wantRGBA(10, 10, 10), wantRGBA(20, 20, 20), wantRGBA(30, 30, 30), wantRGBA(40, 40, 40)},
		{wantRGBA(50, 50, 50), wantRGBA(60, 60, 60), wantRGBA(70, 70, 70), wantRGBA(80, 80, 80)},
	}
	checkSurfaceRectForTest(t, h.surfaces[1], dest, want)
	// Outside the destination the surface keeps its initial opaque white.
	white := [4]byte{255, 255, 255, 255}
	for _, p := range [][2]int{{4, 7}, {9, 7}, {5, 6}, {5, 9}} {
		off := p[1]*20*4 + p[0]*4
		if got := h.surfaces[1].Data[off : off+4]; !bytes.Equal(got, white[:]) {
			t.Fatalf("pixel %v outside destination = %v, want %v", p, got, white)
		}
	}
}

func TestAVC444RegionMaskAppliesAfterChromaBlock(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 16)
		}
	}
	setChromaForTest(&main, 0, 0, 128, 128)
	setChromaForTest(&main, 1, 0, 128, 128)
	decoder := &fakeH264Decoder{yuv: main, yuvOK: true}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	var rects []imageRectForTest
	h.OnStridedBitmap(func(_ uint16, x, y, w, hh int, _ []byte, _ int) {
		rects = append(rects, imageRectForTest{x, y, w, hh})
	})
	createTestSurface(h, 1, 4, 2)
	before := append([]byte(nil), h.surfaces[1].Data...)
	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{1, 0, 2, 1}}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))
	if len(rects) != 1 || rects[0] != (imageRectForTest{1, 0, 1, 1}) {
		t.Fatalf("rects = %v, want [1,0 1x1]", rects)
	}
	if got := h.surfaces[1].Data[4:8]; !bytes.Equal(got, []byte{16, 16, 16, 255}) {
		t.Fatalf("updated pixel = %v, want opaque 16", got)
	}
	for _, off := range []int{0, 8, 12, 16} {
		if !bytes.Equal(h.surfaces[1].Data[off:off+4], before[off:off+4]) {
			t.Fatalf("pixel outside the mask at byte %d changed", off)
		}
	}
}

func TestAVC444DecodeErrorDropsDecoderAndFrame(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 16)
		}
	}
	setChromaForTest(&main, 0, 0, 128, 128)
	var decoders []*fakeH264Decoder
	var failNext = true
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		d := &fakeH264Decoder{}
		d.onYUV = func([]byte) (H264YUV420, bool, error) {
			if failNext {
				return H264YUV420{}, false, errors.New("broken bitstream")
			}
			return main, true, nil
		}
		decoders = append(decoders, d)
		return d, nil
	})
	createTestSurface(h, 1, 4, 2)
	before := append([]byte(nil), h.surfaces[1].Data...)
	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL), nil)
	wire := avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream)
	h.handleWireToSurface1(wire)
	if len(decoders) != 1 || !decoders[0].closed {
		t.Fatalf("decoders = %d, closed = %v, want one closed decoder", len(decoders), len(decoders) == 1 && decoders[0].closed)
	}
	if len(h.avc444Frames) != 0 {
		t.Fatalf("combined frame kept after decode error: %d", len(h.avc444Frames))
	}
	if h.surfaceBytes != 4*2*4 {
		t.Fatalf("surface budget = %d after decode error, want %d", h.surfaceBytes, 4*2*4)
	}
	if !bytes.Equal(before, h.surfaces[1].Data) {
		t.Fatal("a failed decode changed the surface")
	}

	failNext = false
	h.handleWireToSurface1(wire)
	if len(decoders) != 2 {
		t.Fatalf("decoder factory calls = %d, want 2 (the next IDR opens a fresh decoder)", len(decoders))
	}
	if len(h.avc444Frames) != 1 || h.surfaceBytes != 4*2*4+int(yuv444FrameBytes(4, 2)) {
		t.Fatalf("after recovery: frames=%d budget=%d", len(h.avc444Frames), h.surfaceBytes)
	}
	if got := h.surfaces[1].Data[0:4]; !bytes.Equal(got, []byte{16, 16, 16, 255}) {
		t.Fatalf("pixel after recovery = %v, want opaque 16", got)
	}
}

func TestAVC444DropsTextureLayerAndUsesCPU(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	texture := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 4, Height: 2, Version: 1},
		updated: image.Rect(0, 0, 4, 2),
	}
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) { return texture, nil })
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 16)
		}
	}
	setChromaForTest(&main, 0, 0, 128, 128)
	cpu := &fakeH264Decoder{
		pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1,
		yuv: main, yuvOK: true,
	}
	var cpuCreated int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return cpu, nil
	})
	var updates, bitmaps int
	var drops []uint16
	h.OnH264Texture(func(H264TextureUpdate) { updates++ })
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	h.OnH264Drop(func(id uint16) { drops = append(drops, id) })
	createTestSurface(h, 1, 4, 2)
	mapTestSurface(h, 1, 0, 0)

	nal420 := []byte{0, 0, 0, 1, 0x65, 0xAA}
	h.handleWireToSurface1(avc420Wire(1, 0, 0, 4, 2, nal420))
	if updates != 1 || bitmaps != 0 || len(drops) != 0 {
		t.Fatalf("after AVC420: updates=%d bitmaps=%d drops=%v", updates, bitmaps, drops)
	}

	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))
	if !texture.closed {
		t.Fatal("the GPU texture decoder was not closed when AVC444 arrived")
	}
	if len(drops) != 1 || drops[0] != 1 {
		t.Fatalf("drops = %v, want [1]", drops)
	}
	if updates != 1 || bitmaps != 1 {
		t.Fatalf("after AVC444: updates=%d bitmaps=%d, want 1 and 1", updates, bitmaps)
	}
	if got := h.surfaces[1].Data[0:4]; !bytes.Equal(got, []byte{16, 16, 16, 255}) {
		t.Fatalf("AVC444 pixel = %v, want opaque 16", got)
	}

	// Later AVC420 frames on this surface stay on the CPU decoder.
	h.handleWireToSurface1(avc420Wire(1, 0, 0, 4, 2, nal420))
	if updates != 1 || bitmaps != 2 || len(cpu.frames) != 1 || cpuCreated != 1 {
		t.Fatalf("after AVC420 fallback: updates=%d bitmaps=%d cpu frames=%d created=%d", updates, bitmaps, len(cpu.frames), cpuCreated)
	}
}

func TestAVC444CombinedFrameIsChargedToTheSurfaceBudget(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 16)
		}
	}
	setChromaForTest(&main, 0, 0, 128, 128)
	decoder := &fakeH264Decoder{yuv: main, yuvOK: true}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	createTestSurface(h, 1, 4, 2)
	surfaceBytes := 4 * 2 * 4
	if h.surfaceBytes != surfaceBytes {
		t.Fatalf("surface budget after create = %d, want %d", h.surfaceBytes, surfaceBytes)
	}
	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))
	frameBytes := int(yuv444FrameBytes(4, 2))
	if h.surfaceBytes != surfaceBytes+frameBytes {
		t.Fatalf("surface budget after AVC444 = %d, want %d", h.surfaceBytes, surfaceBytes+frameBytes)
	}
	h.handleDeleteSurface([]byte{1, 0})
	if h.surfaceBytes != 0 {
		t.Fatalf("surface budget after delete = %d, want 0", h.surfaceBytes)
	}
	if len(h.avc444Frames) != 0 {
		t.Fatalf("combined frame kept after surface delete: %d", len(h.avc444Frames))
	}
	if !decoder.closed {
		t.Fatal("deleting the surface did not close its decoder")
	}
	h.Close()
}

func TestAVC444CombinedFrameRespectsTheSurfaceBudgetLimit(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	main := nv12ForTest(16, 16)
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			setLumaForTest(&main, x, y, 16)
		}
	}
	setChromaForTest(&main, 0, 0, 128, 128)
	decoder := &fakeH264Decoder{yuv: main, yuvOK: true}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	var bitmaps int
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	createTestSurface(h, 1, 4, 2)
	h.surfaceBytes = maxSurfaceBytes
	before := append([]byte(nil), h.surfaces[1].Data...)
	stream := avc444StreamForTest(1, avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL), nil)
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))
	if len(h.avc444Frames) != 0 || bitmaps != 0 {
		t.Fatalf("frame with no budget: frames=%d bitmaps=%d, want 0 and 0", len(h.avc444Frames), bitmaps)
	}
	if h.surfaceBytes != maxSurfaceBytes {
		t.Fatalf("surface budget = %d after rejection, want %d", h.surfaceBytes, maxSurfaceBytes)
	}
	if !bytes.Equal(before, h.surfaces[1].Data) {
		t.Fatal("a combined frame without budget changed the surface")
	}
}

func TestAVC444PassThroughFrames(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	var frames []*H264Frame
	h.OnH264Frame(func(f *H264Frame) { frames = append(frames, f) })
	createTestSurface(h, 1, 20, 20)
	mapTestSurface(h, 1, 4, 5)
	mainNAL := []byte{0, 0, 0, 1, 0x65, 0xAA}
	auxNAL := []byte{0, 0, 0, 1, 0x41, 0xBB}
	stream := avc444StreamForTest(0,
		avc420MetaForTest([]avcRect{{1, 2, 10, 11}}, mainNAL),
		avc420MetaForTest([]avcRect{{2, 3, 9, 10}}, auxNAL))
	dest := avcRect{0, 0, 20, 20}
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444v2, dest, stream))
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2 (luma and chroma views)", len(frames))
	}
	for i, want := range []struct {
		mode byte
		nal  []byte
		rect H264Region
	}{
		{1, mainNAL, H264Region{Left: 1, Top: 2, Right: 10, Bottom: 11, QPVal: 26, QualityVal: 85}},
		{2, auxNAL, H264Region{Left: 2, Top: 3, Right: 9, Bottom: 10, QPVal: 26, QualityVal: 85}},
	} {
		f := frames[i]
		if f.SurfaceID != 1 || f.CodecMode != want.mode || !f.AVC444v2 || f.OutputOriginX != 4 || f.OutputOriginY != 5 {
			t.Fatalf("frame[%d] = %+v", i, f)
		}
		if f.Left != dest.left || f.Top != dest.top || f.Right != dest.right || f.Bottom != dest.bottom {
			t.Fatalf("frame[%d] dest = %+v, want %+v", i, f, dest)
		}
		if !bytes.Equal(f.NALData, want.nal) || len(f.Regions) != 1 || f.Regions[0] != want.rect {
			t.Fatalf("frame[%d] nal=%x regions=%+v", i, f.NALData, f.Regions)
		}
	}
}

func TestAVC444AuxFailureDoesNotBlockMainView(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	auxNAL := []byte{0, 0, 0, 1, 0x65, 2}
	main := nv12ForTest(4, 2)
	for i := range main.Y {
		main.Y[i] = 160
	}
	mainDec := decoderWithAVC444(mainNAL, auxNAL, main, nv12ForTest(4, 2))
	calls := 0
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		calls++
		if calls == 1 {
			return mainDec, nil
		}
		return nil, errors.New("aux decoder unavailable")
	})
	var bitmaps int
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	createTestSurface(h, 1, 4, 2)

	stream := avc444StreamForTest(0,
		avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL),
		avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, auxNAL))
	h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))

	if bitmaps != 1 {
		t.Fatalf("bitmaps = %d, want 1 (main view should still paint when aux decoder fails)", bitmaps)
	}
	if _, failed := h.h264Failed[1]; failed {
		t.Fatal("aux decoder failure must not be recorded in h264Failed")
	}
	if _, failed := h.h264AuxFailed[1]; !failed {
		t.Fatal("aux decoder failure was not recorded in h264AuxFailed")
	}
}

func TestAVC444AuxFailureRetriesAfterMainDecoderRestart(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	mainNAL := []byte{0, 0, 0, 1, 0x65, 1}
	auxNAL := []byte{0, 0, 0, 1, 0x65, 2}
	main := nv12ForTest(4, 2)
	for i := range main.Y {
		main.Y[i] = 160
	}
	aux := nv12ForTest(4, 2)
	mainDec := decoderForView(mainNAL, main)
	mainDec2 := decoderForView(mainNAL, main)
	auxDec2 := decoderForView(auxNAL, aux)
	calls := 0
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		calls++
		switch calls {
		case 1:
			return mainDec, nil
		case 2:
			return nil, errors.New("aux decoder unavailable")
		case 3:
			return mainDec2, nil
		default:
			return auxDec2, nil
		}
	})
	var bitmaps int
	h.OnStridedBitmap(func(uint16, int, int, int, int, []byte, int) { bitmaps++ })
	createTestSurface(h, 1, 4, 2)
	stream := avc444StreamForTest(0,
		avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, mainNAL),
		avc420MetaForTest([]avcRect{{0, 0, 4, 2}}, auxNAL))
	update := func() {
		h.handleWireToSurface1(avc444WireForTest(1, CodecAVC444, avcRect{0, 0, 4, 2}, stream))
	}

	update()
	if bitmaps != 1 {
		t.Fatalf("bitmaps after aux creation failure = %d, want 1", bitmaps)
	}
	if _, failed := h.h264AuxFailed[1]; !failed {
		t.Fatal("aux decoder failure was not recorded")
	}

	// The next update fails in the main decoder; dropping the decoders must
	// clear the auxiliary failure so the restarted stream can recreate both.
	mainDec.onYUV = func([]byte) (H264YUV420, bool, error) {
		return H264YUV420{}, false, errors.New("decode failed")
	}
	update()
	if _, failed := h.h264AuxFailed[1]; failed {
		t.Fatal("aux failure state survived main decoder restart")
	}

	update()
	if calls != 4 {
		t.Fatalf("decoder factory calls = %d, want 4 (main, failed aux, restarted main, restarted aux)", calls)
	}
	if len(mainDec2.yuvInputs) != 1 || !bytes.Equal(mainDec2.yuvInputs[0], mainNAL) {
		t.Fatalf("restarted main decoder inputs = %x, want %x", mainDec2.yuvInputs, mainNAL)
	}
	if len(auxDec2.yuvInputs) != 1 || !bytes.Equal(auxDec2.yuvInputs[0], auxNAL) {
		t.Fatalf("restarted auxiliary decoder inputs = %x, want %x", auxDec2.yuvInputs, auxNAL)
	}
	if bitmaps != 2 {
		t.Fatalf("bitmaps after restart = %d, want 2", bitmaps)
	}
}

func TestAVC444AuxDecoderRespectsDecoderLimit(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	calls := 0
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		calls++
		return &fakeH264Decoder{}, nil
	})
	for i := uint16(1); i <= maxH264Decoders; i++ {
		if h.h264Decoder(i) == nil {
			t.Fatalf("main decoder %d unexpectedly nil", i)
		}
	}
	if got := h.h264AuxDecoder(1); got != nil {
		t.Fatalf("aux decoder should be rejected at maxH264Decoders=%d, got %v", maxH264Decoders, got)
	}
	if calls != maxH264Decoders {
		t.Fatalf("factory calls = %d, want %d", calls, maxH264Decoders)
	}
	if !h.h264LimitWarned {
		t.Fatal("expected h264LimitWarned to be set when aux decoder hits limit")
	}
}

func BenchmarkAVC444Render1080p(b *testing.B) {
	const width, height = 1920, 1080
	frame := newYUV444Frame(width, height)
	for i := range frame.y {
		frame.y[i] = byte(i)
	}
	dst := make([]byte, width*height*4)
	rect := avcRect{0, 0, width, height}
	b.ReportAllocs()
	for b.Loop() {
		frame.renderRGBA(dst, width*4, rect, 0, 0)
	}
}

func BenchmarkAVC444Combine1080p(b *testing.B) {
	const width, height = 1920, 1080
	main := nv12ForTest(1920, 1088)
	aux := nv12ForTest(1920, 1088)
	for i := range main.Y {
		main.Y[i] = byte(i)
	}
	for i := range aux.Y {
		aux.Y[i] = byte(i >> 1)
	}
	for i := range main.UV {
		main.UV[i] = byte(i)
	}
	for i := range aux.UV {
		aux.UV[i] = byte(i >> 1)
	}
	frame := newYUV444Frame(width, height)
	regions := []H264Region{{Left: 0, Top: 0, Right: width, Bottom: height}}
	dest := avcRect{0, 0, width, height}
	mainPicture := avc444Picture{pic: main}
	auxPicture := avc444Picture{pic: aux}
	b.ReportAllocs()
	for b.Loop() {
		frame.applyMainView(mainPicture, regions, dest)
		frame.applyAuxiliaryView(false, auxPicture, regions, dest)
	}
}

func TestAVC444RowPartitionsPreserveOriginAndPadding(t *testing.T) {
	for _, width := range []int{17, 1051} {
		height := width + 2
		frame := newYUV444Frame(width, height)
		for i := range frame.y {
			frame.y[i], frame.u[i], frame.v[i] = byte(i*7), byte(i*23), byte(i>>4)
		}
		stride := width*4 + 13
		for _, rect := range []avcRect{{-1, -5, width + 3, height + 7}, {3, 5, width - 1, height - 1}, {width, 0, width + 1, 3}} {
			got := bytes.Repeat([]byte{171}, stride*height)
			want := bytes.Clone(got)
			frame.renderRGBA(got, stride, rect, 3, 5)
			for y := max(0, rect.top); y < min(height, rect.bottom); y++ {
				for x := max(0, rect.left); x < min(width, rect.right); x++ {
					i := y*frame.stride + x
					u, v := frame.u[i], frame.v[i]
					if (y-5)&1 == 0 && (x-3)&1 == 0 {
						j := i + frame.stride
						u = reverseFilter(u, frame.u[i+1], frame.u[j], frame.u[j+1])
						v = reverseFilter(v, frame.v[i+1], frame.v[j], frame.v[j+1])
					}
					yy, uu, vv := int(frame.y[i])*256, int(u)-128, int(v)-128
					p := y*stride + x*4
					want[p], want[p+1], want[p+2], want[p+3] = clampChannel((yy+403*vv)>>8), clampChannel((yy-48*uu-120*vv)>>8), clampChannel((yy+475*uu)>>8), 255
				}
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("mismatch width=%d rect=%v", width, rect)
			}
		}
	}
}
