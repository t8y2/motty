package egfx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"log/slog"
	"testing"
)

type fakeH264TextureDecoder struct {
	frames  [][]byte
	dests   []image.Rectangle
	closed  bool
	texture H264Texture
	updated image.Rectangle
	err     error
	failAt  int
}

func (d *fakeH264TextureDecoder) Decode(accessUnit []byte, x, y, width, height int, mask []H264Region) (H264Texture, []image.Rectangle, bool, error) {
	d.frames = append(d.frames, append([]byte(nil), accessUnit...))
	d.dests = append(d.dests, image.Rect(x, y, x+width, y+height))
	if d.err != nil && (d.failAt == 0 || len(d.frames) == d.failAt) {
		return H264Texture{}, nil, false, d.err
	}
	if len(mask) == 0 {
		return d.texture, []image.Rectangle{d.updated}, true, nil
	}
	var updated []image.Rectangle
	for _, r := range mask {
		rect := image.Rectangle{Min: image.Pt(int(r.Left), int(r.Top)), Max: image.Pt(int(r.Right), int(r.Bottom))}.Intersect(d.updated)
		if !rect.Empty() {
			updated = append(updated, rect)
		}
	}
	return d.texture, updated, len(updated) > 0, nil
}

func (d *fakeH264TextureDecoder) Close() { d.closed = true }

func createTestSurface(h *Handler, id uint16, width, height uint16) {
	data := make([]byte, 7)
	binary.LittleEndian.PutUint16(data[0:2], id)
	binary.LittleEndian.PutUint16(data[2:4], width)
	binary.LittleEndian.PutUint16(data[4:6], height)
	data[6] = PixelFormatXRGB8888
	h.handleCreateSurface(data)
}

func mapTestSurface(h *Handler, id uint16, x, y int) {
	data := make([]byte, 12)
	binary.LittleEndian.PutUint16(data[0:2], id)
	binary.LittleEndian.PutUint32(data[4:8], uint32(int32(x)))
	binary.LittleEndian.PutUint32(data[8:12], uint32(int32(y)))
	h.handleMapSurfaceToOutput(data)
}

func avc420Wire(id uint16, left, top, right, bottom int, nal []byte) []byte {
	meta := make([]byte, 14+len(nal))
	binary.LittleEndian.PutUint32(meta[0:4], 1)
	binary.LittleEndian.PutUint16(meta[4:6], uint16(left))
	binary.LittleEndian.PutUint16(meta[6:8], uint16(top))
	binary.LittleEndian.PutUint16(meta[8:10], uint16(right))
	binary.LittleEndian.PutUint16(meta[10:12], uint16(bottom))
	meta[12] = 26
	meta[13] = 85
	copy(meta[14:], nal)
	wire := make([]byte, 17+len(meta))
	binary.LittleEndian.PutUint16(wire[0:2], id)
	binary.LittleEndian.PutUint16(wire[2:4], CodecAVC420)
	wire[4] = PixelFormatXRGB8888
	binary.LittleEndian.PutUint16(wire[5:7], uint16(left))
	binary.LittleEndian.PutUint16(wire[7:9], uint16(top))
	binary.LittleEndian.PutUint16(wire[9:11], uint16(right))
	binary.LittleEndian.PutUint16(wire[11:13], uint16(bottom))
	binary.LittleEndian.PutUint32(wire[13:17], uint32(len(meta)))
	copy(wire[17:], meta)
	return wire
}

func TestAVC420TextureDecoderReportsTextureAndUpdatedRect(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	decoder := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 3},
		updated: image.Rect(10, 20, 12, 22),
	}
	var surfaceW, surfaceH int
	var cpuCreated int
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		surfaceW, surfaceH = w, hh
		return decoder, nil
	})
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return &fakeH264Decoder{}, nil
	})
	var updates []H264TextureUpdate
	h.OnH264Texture(func(update H264TextureUpdate) { updates = append(updates, update) })
	var drops []uint16
	h.OnH264Drop(func(id uint16) { drops = append(drops, id) })
	var bitmaps int
	h.OnBitmap(func(uint16, int, int, int, int, []byte) { bitmaps++ })
	var frames []*H264Frame
	h.OnH264Frame(func(frame *H264Frame) { frames = append(frames, frame) })

	createTestSurface(h, 1, 100, 100)
	mapTestSurface(h, 1, 5, 7)
	nal := []byte{0, 0, 0, 1, 0x65, 0xAA}
	h.handleWireToSurface1(avc420Wire(1, 10, 20, 12, 22, nal))

	if surfaceW != 100 || surfaceH != 100 {
		t.Fatalf("factory surface = %dx%d, want 100x100", surfaceW, surfaceH)
	}
	if len(decoder.frames) != 1 || !bytes.Equal(decoder.frames[0], nal) {
		t.Fatalf("decoder frames = %x, want %x", decoder.frames, nal)
	}
	if want := image.Rect(10, 20, 12, 22); decoder.dests[0] != want {
		t.Fatalf("decoder dest = %v, want %v", decoder.dests[0], want)
	}
	if cpuCreated != 0 || bitmaps != 0 || len(frames) != 0 {
		t.Fatalf("GPU picture reached CPU path: cpu=%d bitmaps=%d frames=%d", cpuCreated, bitmaps, len(frames))
	}
	if len(updates) != 1 {
		t.Fatalf("texture updates = %d, want 1", len(updates))
	}
	update := updates[0]
	if update.SurfaceID != 1 || update.Texture != decoder.texture {
		t.Fatalf("update = %+v, want surface 1 texture %+v", update, decoder.texture)
	}
	if update.OutputX != 5 || update.OutputY != 7 || update.SurfaceWidth != 100 || update.SurfaceHeight != 100 {
		t.Fatalf("surface placement = (%d,%d) %dx%d, want (5,7) 100x100", update.OutputX, update.OutputY, update.SurfaceWidth, update.SurfaceHeight)
	}
	if update.DirtyX != 15 || update.DirtyY != 27 || update.DirtyWidth != 2 || update.DirtyHeight != 2 {
		t.Fatalf("dirty = (%d,%d) %dx%d, want (15,27) 2x2", update.DirtyX, update.DirtyY, update.DirtyWidth, update.DirtyHeight)
	}
	if len(drops) != 0 {
		t.Fatalf("drops = %v before delete", drops)
	}

	h.handleDeleteSurface([]byte{1, 0})
	if !decoder.closed {
		t.Fatal("deleting the surface did not close the GPU decoder")
	}
	if len(drops) != 1 || drops[0] != 1 {
		t.Fatalf("drops = %v, want [1]", drops)
	}
}

func TestAVC420TextureDecoderFallsBackToCPUOnFailure(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	var gpuCreated int
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		gpuCreated++
		return nil, errors.New("no video processor")
	})
	cpu := &fakeH264Decoder{pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1}
	var cpuCreated int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return cpu, nil
	})
	var bitmaps int
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) { bitmaps++ })
	var updates int
	h.OnH264Texture(func(H264TextureUpdate) { updates++ })

	createTestSurface(h, 1, 100, 100)
	wire := avc420Wire(1, 10, 20, 12, 22, []byte{0, 0, 0, 1, 0x65, 0xAA})
	h.handleWireToSurface1(wire)
	h.handleWireToSurface1(wire)

	if gpuCreated != 1 {
		t.Fatalf("GPU factory calls = %d, want 1 (failed surface is not retried)", gpuCreated)
	}
	if cpuCreated != 1 || len(cpu.frames) != 2 {
		t.Fatalf("CPU factory calls = %d, frames = %d, want 1 and 2", cpuCreated, len(cpu.frames))
	}
	if bitmaps != 2 || updates != 0 {
		t.Fatalf("bitmaps = %d, texture updates = %d, want 2 and 0", bitmaps, updates)
	}
}

func TestAVC420TextureDecoderDecodeErrorDropsLayerAndFallsBack(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	flaky := fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(10, 20, 12, 22),
		err:     errors.New("decoder failed"),
		failAt:  2,
	}
	good := fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(10, 20, 12, 22),
	}
	var gpuCreated int
	var decoders []*fakeH264TextureDecoder
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		gpuCreated++
		decoder := &good
		if gpuCreated == 1 {
			decoder = &flaky
		}
		decoders = append(decoders, decoder)
		return decoder, nil
	})
	cpu := &fakeH264Decoder{pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1}
	var cpuCreated int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return cpu, nil
	})
	var drops []uint16
	h.OnH264Drop(func(id uint16) { drops = append(drops, id) })
	var updates, bitmaps int
	h.OnH264Texture(func(H264TextureUpdate) { updates++ })
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) { bitmaps++ })

	createTestSurface(h, 1, 100, 100)
	wire := avc420Wire(1, 10, 20, 12, 22, []byte{0, 0, 0, 1, 0x65, 0xAA})
	h.handleWireToSurface1(wire)
	h.handleWireToSurface1(wire)
	h.handleWireToSurface1(wire)

	if updates != 2 {
		t.Fatalf("texture updates = %d, want 2: the picture before and the one after the failure", updates)
	}
	if len(drops) != 1 || drops[0] != 1 {
		t.Fatalf("drops = %v, want [1]", drops)
	}
	if !decoders[0].closed {
		t.Fatal("the failed GPU decoder was not closed")
	}
	if gpuCreated != 2 {
		t.Fatalf("GPU factory calls = %d, want 2 (a transient failure is retried)", gpuCreated)
	}
	if cpuCreated != 1 || bitmaps != 1 {
		t.Fatalf("CPU fallback for the failed picture: factory=%d bitmaps=%d, want 1 and 1", cpuCreated, bitmaps)
	}
}

func TestAVC420TextureDecoderStaysOnCPUAfterRepeatedDecodeErrors(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	var gpuCreated int
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		gpuCreated++
		return &fakeH264TextureDecoder{err: errors.New("decoder failed")}, nil
	})
	cpu := &fakeH264Decoder{pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1}
	var cpuCreated int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return cpu, nil
	})
	var updates, bitmaps int
	h.OnH264Texture(func(H264TextureUpdate) { updates++ })
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) { bitmaps++ })

	createTestSurface(h, 1, 100, 100)
	wire := avc420Wire(1, 10, 20, 12, 22, []byte{0, 0, 0, 1, 0x65, 0xAA})
	for range maxTextureRuntimeErrors + 1 {
		h.handleWireToSurface1(wire)
	}
	if gpuCreated != maxTextureRuntimeErrors {
		t.Fatalf("GPU factory calls = %d, want %d (continuous failures stop retrying)", gpuCreated, maxTextureRuntimeErrors)
	}
	if cpuCreated != 1 || bitmaps != maxTextureRuntimeErrors+1 || updates != 0 {
		t.Fatalf("CPU fallback: factory=%d bitmaps=%d updates=%d, want 1, %d and 0", cpuCreated, bitmaps, updates, maxTextureRuntimeErrors+1)
	}
}

func TestAVC420TextureAndBitmapUpdatesKeepPDUOrder(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	decoder := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(10, 20, 12, 22),
	}
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) { return decoder, nil })
	var order []string
	h.OnH264Texture(func(H264TextureUpdate) { order = append(order, "texture") })
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) { order = append(order, "bitmap") })
	createTestSurface(h, 1, 100, 100)
	wire := avc420Wire(1, 10, 20, 12, 22, []byte{0, 0, 0, 1, 0x65, 0xAA})
	// SolidFill: surfaceId(2), BGRA(4), rectCount(2), rects(8 each).
	fill := make([]byte, 16)
	binary.LittleEndian.PutUint16(fill[0:2], 1)
	binary.LittleEndian.PutUint16(fill[6:8], 1)
	binary.LittleEndian.PutUint16(fill[8:10], 30)
	binary.LittleEndian.PutUint16(fill[10:12], 40)
	binary.LittleEndian.PutUint16(fill[12:14], 35)
	binary.LittleEndian.PutUint16(fill[14:16], 45)
	startFrame := make([]byte, 8)
	endFrame := make([]byte, 4)

	h.handleStartFrame(startFrame)
	h.handleWireToSurface1(wire)
	h.handleSolidFill(fill)
	h.handleEndFrame(endFrame)
	if want := []string{"texture", "bitmap"}; !equalStrings(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}

	order = order[:0]
	h.handleStartFrame(startFrame)
	h.handleSolidFill(fill)
	h.handleWireToSurface1(wire)
	h.handleEndFrame(endFrame)
	if want := []string{"bitmap", "texture"}; !equalStrings(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func equalStrings(a, b []string) bool {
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

func TestMappingSurfaceDropsTextureLayer(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	decoder := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(10, 20, 12, 22),
	}
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) { return decoder, nil })
	var updates []H264TextureUpdate
	h.OnH264Texture(func(update H264TextureUpdate) { updates = append(updates, update) })
	var drops []uint16
	h.OnH264Drop(func(id uint16) { drops = append(drops, id) })
	createTestSurface(h, 1, 100, 100)
	mapTestSurface(h, 1, 5, 7)
	wire := avc420Wire(1, 10, 20, 12, 22, []byte{0, 0, 0, 1, 0x65, 0xAA})
	h.handleWireToSurface1(wire)
	if len(updates) != 1 || len(drops) != 0 {
		t.Fatalf("after first picture: updates=%d drops=%v", len(updates), drops)
	}
	mapTestSurface(h, 1, 5, 7)
	if len(drops) != 0 {
		t.Fatalf("unchanged mapping dropped the layer: %v", drops)
	}
	mapTestSurface(h, 1, 8, 9)
	if len(drops) != 1 || drops[0] != 1 {
		t.Fatalf("mapping change drops = %v, want [1]", drops)
	}
	h.handleWireToSurface1(wire)
	if len(updates) != 2 || updates[1].OutputX != 8 || updates[1].OutputY != 9 {
		t.Fatalf("new picture placement = %+v, want origin (8,9)", updates)
	}
	if updates[1].DirtyX != 18 || updates[1].DirtyY != 29 {
		t.Fatalf("new dirty = (%d,%d), want (18,29)", updates[1].DirtyX, updates[1].DirtyY)
	}
}

func TestSendCapsAdvertiseTextureDecoderAdvertisesAVC420Only(t *testing.T) {
	var sent []byte
	h := NewHandler(func(data []byte) error {
		sent = append(sent[:0], data...)
		return nil
	}, slog.New(slog.DiscardHandler))
	defer h.Close()
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		return &fakeH264TextureDecoder{}, nil
	})
	h.SetAVCEnabled(true)
	if err := h.SendCapsAdvertise(); err != nil {
		t.Fatal(err)
	}
	const numCaps = 2
	const wantLen = 8 + 2 + numCaps*12
	if len(sent) != wantLen {
		t.Fatalf("sent %d bytes, want %d", len(sent), wantLen)
	}
	if got := binary.LittleEndian.Uint16(sent[8:10]); got != numCaps {
		t.Fatalf("capsSetCount = %d, want %d", got, numCaps)
	}
	if got := binary.LittleEndian.Uint32(sent[10:14]); got != CapVersion81 {
		t.Fatalf("first cap version = %#x, want %#x", got, CapVersion81)
	}
	if got := binary.LittleEndian.Uint32(sent[18:22]); got != FlagAVC420Enabled|FlagSmallCache {
		t.Fatalf("v8.1 flags = %#x, want %#x", got, FlagAVC420Enabled|FlagSmallCache)
	}
	if got := binary.LittleEndian.Uint32(sent[22:26]); got != CapVersion8 {
		t.Fatalf("second cap version = %#x, want %#x", got, CapVersion8)
	}
	if got := binary.LittleEndian.Uint32(sent[30:34]); got != 0 {
		t.Fatalf("v8.0 flags = %#x, want 0", got)
	}
}

type fakeH264TextureReader struct {
	*fakeH264TextureDecoder
	readErr  error
	readRect image.Rectangle
	pixels   []byte
	stride   int
}

func (d *fakeH264TextureReader) ReadPixels(dst []byte, x, y, width, height int) error {
	d.readRect = image.Rect(x, y, x+width, y+height)
	if d.readErr != nil {
		return d.readErr
	}
	rowBytes := width * 4
	for row := 0; row < height; row++ {
		copy(dst[row*rowBytes:(row+1)*rowBytes], d.pixels[(y+row)*d.stride+x*4:(y+row)*d.stride+x*4+rowBytes])
	}
	return nil
}

func TestSurfaceToSurfaceReadsGPUTexturePixels(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	base := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(0, 0, 100, 100),
	}
	pixels := make([]byte, 100*100*4)
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			off := (y*100 + x) * 4
			pixels[off], pixels[off+1], pixels[off+2], pixels[off+3] = byte(x), byte(y), 0x7A, 0xFF
		}
	}
	reader := &fakeH264TextureReader{fakeH264TextureDecoder: base, pixels: pixels, stride: 100 * 4}
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) { return reader, nil })
	createTestSurface(h, 1, 100, 100)
	createTestSurface(h, 2, 100, 100)
	h.handleWireToSurface1(avc420Wire(1, 0, 0, 100, 100, []byte{0, 0, 0, 1, 0x65, 0xAA}))
	var bitmaps []avcRect
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) {
		if id == 2 {
			bitmaps = append(bitmaps, avcRect{x, y, x + w, y + hh})
		}
	})
	// SurfaceToSurface PDU: src(2), dst(2), srcRect(8), destPtsCount(2), dest(4).
	pdu := make([]byte, 18)
	binary.LittleEndian.PutUint16(pdu[0:2], 1)
	binary.LittleEndian.PutUint16(pdu[2:4], 2)
	binary.LittleEndian.PutUint16(pdu[4:6], 10)
	binary.LittleEndian.PutUint16(pdu[6:8], 20)
	binary.LittleEndian.PutUint16(pdu[8:10], 14)
	binary.LittleEndian.PutUint16(pdu[10:12], 24)
	binary.LittleEndian.PutUint16(pdu[12:14], 1)
	binary.LittleEndian.PutUint16(pdu[14:16], 30)
	binary.LittleEndian.PutUint16(pdu[16:18], 40)
	h.handleSurfaceToSurface(pdu)
	if reader.readRect != (image.Rect(10, 20, 14, 24)) {
		t.Fatalf("read rect = %v, want (10,20)-(14,24)", reader.readRect)
	}
	if len(bitmaps) != 1 || bitmaps[0] != (avcRect{30, 40, 34, 44}) {
		t.Fatalf("bitmaps = %+v, want one 4x4 at (30,40)", bitmaps)
	}
	dst := h.surfaces[2]
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			off := ((40+y)*100 + 30 + x) * 4
			want := pixels[((20+y)*100+10+x)*4:]
			if !bytes.Equal(dst.Data[off:off+4], want[:4]) {
				t.Fatalf("dest pixel (%d,%d) = %x, want %x", 30+x, 40+y, dst.Data[off:off+4], want[:4])
			}
		}
	}
}

func TestSurfaceToCacheReadsGPUTexturePixels(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	base := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(0, 0, 100, 100),
	}
	pixels := make([]byte, 100*100*4)
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			off := (y*100 + x) * 4
			pixels[off], pixels[off+1], pixels[off+2], pixels[off+3] = byte(x), byte(y), 0xC3, 0xFF
		}
	}
	reader := &fakeH264TextureReader{fakeH264TextureDecoder: base, pixels: pixels, stride: 100 * 4}
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) { return reader, nil })
	createTestSurface(h, 1, 100, 100)
	createTestSurface(h, 2, 100, 100)
	h.handleWireToSurface1(avc420Wire(1, 0, 0, 100, 100, []byte{0, 0, 0, 1, 0x65, 0xAA}))
	// SurfaceToCache: surfaceId(2), cacheKey(8), cacheSlot(2), rect(8).
	toCache := make([]byte, 20)
	binary.LittleEndian.PutUint16(toCache[0:2], 1)
	binary.LittleEndian.PutUint16(toCache[10:12], 3)
	binary.LittleEndian.PutUint16(toCache[12:14], 10)
	binary.LittleEndian.PutUint16(toCache[14:16], 20)
	binary.LittleEndian.PutUint16(toCache[16:18], 14)
	binary.LittleEndian.PutUint16(toCache[18:20], 24)
	h.handleSurfaceToCache(toCache)
	if reader.readRect != (image.Rect(10, 20, 14, 24)) {
		t.Fatalf("read rect = %v, want (10,20)-(14,24)", reader.readRect)
	}
	// CacheToSurface: cacheSlot(2), surfaceId(2), destPtsCount(2), dest(4).
	fromCache := make([]byte, 10)
	binary.LittleEndian.PutUint16(fromCache[0:2], 3)
	binary.LittleEndian.PutUint16(fromCache[2:4], 2)
	binary.LittleEndian.PutUint16(fromCache[4:6], 1)
	binary.LittleEndian.PutUint16(fromCache[6:8], 50)
	binary.LittleEndian.PutUint16(fromCache[8:10], 60)
	h.handleCacheToSurface(fromCache)
	dst := h.surfaces[2]
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			off := ((60+y)*100 + 50 + x) * 4
			want := pixels[((20+y)*100+10+x)*4:]
			if !bytes.Equal(dst.Data[off:off+4], want[:4]) {
				t.Fatalf("dest pixel (%d,%d) = %x, want %x", 50+x, 60+y, dst.Data[off:off+4], want[:4])
			}
		}
	}
}

func TestReadbackFailureAbandonsTextureLayerAndFallsBack(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	base := &fakeH264TextureDecoder{
		texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: 1},
		updated: image.Rect(0, 0, 100, 100),
	}
	reader := &fakeH264TextureReader{fakeH264TextureDecoder: base, readErr: errors.New("surface busy")}
	var gpuCreated int
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		gpuCreated++
		return reader, nil
	})
	cpu := &fakeH264Decoder{pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1}
	var cpuCreated int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return cpu, nil
	})
	var drops []uint16
	h.OnH264Drop(func(id uint16) { drops = append(drops, id) })
	var updates, bitmaps int
	h.OnH264Texture(func(H264TextureUpdate) { updates++ })
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) { bitmaps++ })
	createTestSurface(h, 1, 100, 100)
	wire := avc420Wire(1, 0, 0, 100, 100, []byte{0, 0, 0, 1, 0x65, 0xAA})
	h.handleWireToSurface1(wire)
	// SurfaceToCache forces a readback.
	toCache := make([]byte, 20)
	binary.LittleEndian.PutUint16(toCache[0:2], 1)
	binary.LittleEndian.PutUint16(toCache[10:12], 3)
	binary.LittleEndian.PutUint16(toCache[16:18], 10)
	binary.LittleEndian.PutUint16(toCache[18:20], 10)
	h.handleSurfaceToCache(toCache)
	if !base.closed {
		t.Fatal("failed readback did not close the GPU decoder")
	}
	if len(drops) != 1 || drops[0] != 1 {
		t.Fatalf("drops = %v, want [1]", drops)
	}
	if h.cache[3] != nil {
		t.Fatal("failed readback still cached pixels")
	}
	// One failed readback does not end the GPU path: the next picture opens a
	// fresh decoder and draws through the shared texture again.
	h.handleWireToSurface1(wire)
	if gpuCreated != 2 || updates != 2 || cpuCreated != 0 || bitmaps != 0 {
		t.Fatalf("after one readback failure: factory=%d updates=%d cpu=%d bitmaps=%d, want 2, 2, 0, 0", gpuCreated, updates, cpuCreated, bitmaps)
	}
}

func TestReadbackFailureStaysOnCPUAfterRepeatedFailures(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	var gpuCreated int
	h.SetH264TextureDecoderFactory(func(w, hh int) (H264TextureDecoder, error) {
		gpuCreated++
		base := &fakeH264TextureDecoder{
			texture: H264Texture{ID: 9, Handle: 0x1234, Width: 100, Height: 100, Version: uint32(gpuCreated)},
			updated: image.Rect(0, 0, 100, 100),
		}
		return &fakeH264TextureReader{fakeH264TextureDecoder: base, readErr: errors.New("surface busy")}, nil
	})
	cpu := &fakeH264Decoder{pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1}
	var cpuCreated int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		cpuCreated++
		return cpu, nil
	})
	var bitmaps int
	h.OnStridedBitmap(func(id uint16, x, y, w, hh int, data []byte, stride int) { bitmaps++ })
	createTestSurface(h, 1, 100, 100)
	wire := avc420Wire(1, 0, 0, 100, 100, []byte{0, 0, 0, 1, 0x65, 0xAA})
	toCache := make([]byte, 20)
	binary.LittleEndian.PutUint16(toCache[0:2], 1)
	binary.LittleEndian.PutUint16(toCache[10:12], 3)
	binary.LittleEndian.PutUint16(toCache[16:18], 10)
	binary.LittleEndian.PutUint16(toCache[18:20], 10)
	for range maxTextureRuntimeErrors {
		h.handleWireToSurface1(wire)
		h.handleSurfaceToCache(toCache)
	}
	bitmaps = 0
	h.handleWireToSurface1(wire)
	if gpuCreated != maxTextureRuntimeErrors {
		t.Fatalf("GPU factory calls = %d, want %d", gpuCreated, maxTextureRuntimeErrors)
	}
	if cpuCreated != 1 || bitmaps != 1 {
		t.Fatalf("CPU fallback: factory=%d bitmaps=%d, want 1 and 1", cpuCreated, bitmaps)
	}
}

// A rectangle cut in the middle becomes up to four pieces. Writing those pieces
// into the input slice overwrote the regions still to be read, so later regions
// were lost and the pixel readback missed what their GPU texture still supplied.
func TestCarveTextureRegionKeepsRegionsAfterASplit(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	h.setTextureRegion(1, avcRect{0, 0, 40, 40})
	h.setTextureRegion(1, avcRect{40, 0, 60, 20})
	h.setTextureRegion(1, avcRect{40, 20, 60, 40})
	cut := avcRect{10, 10, 20, 20}
	h.carveTextureRegion(1, cut)
	regions := h.textureRegionsOf(1)
	covered := map[[2]int]int{}
	for _, r := range regions {
		for y := r.top; y < r.bottom; y++ {
			for x := r.left; x < r.right; x++ {
				covered[[2]int{x, y}]++
				if covered[[2]int{x, y}] != 1 {
					t.Fatalf("pixel (%d,%d) covered %d times by %+v", x, y, covered[[2]int{x, y}], regions)
				}
				if x >= cut.left && x < cut.right && y >= cut.top && y < cut.bottom {
					t.Fatalf("pixel (%d,%d) of %+v overlaps cut %+v", x, y, regions, cut)
				}
			}
		}
	}
	for y := 0; y < 40; y++ {
		for x := 0; x < 60; x++ {
			if x >= cut.left && x < cut.right && y >= cut.top && y < cut.bottom {
				continue
			}
			if covered[[2]int{x, y}] != 1 {
				t.Fatalf("pixel (%d,%d) is not covered once by %+v", x, y, regions)
			}
		}
	}
}

// An AVC picture can cover an entire surface but update only two strips.
// The gap must stay on the CPU layer, including during a later cache read.
func TestAVC420TextureRespectsDisjointRegions(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	dec := &fakeH264TextureDecoder{texture: H264Texture{ID: 1, Handle: 2, Width: 64, Height: 64, Version: 1}, updated: image.Rect(0, 0, 64, 64)}
	pixels := bytes.Repeat([]byte{3, 5, 9, 255}, 64*64)
	reader := &fakeH264TextureReader{fakeH264TextureDecoder: dec, pixels: pixels, stride: 64 * 4}
	h.SetH264TextureDecoderFactory(func(int, int) (H264TextureDecoder, error) { return reader, nil })
	createTestSurface(h, 1, 64, 64)
	mapTestSurface(h, 1, 5, 7)
	var dirty []image.Rectangle
	h.OnH264Texture(func(u H264TextureUpdate) {
		dirty = append(dirty, image.Rect(u.DirtyX, u.DirtyY, u.DirtyX+u.DirtyWidth, u.DirtyY+u.DirtyHeight))
	})
	wire := avc420Wire(1, 0, 0, 64, 64, nil)[:17]
	meta := make([]byte, 24)
	binary.LittleEndian.PutUint32(meta, 2)
	for i, v := range []uint16{0, 0, 8, 64, 56, 0, 64, 64} {
		binary.LittleEndian.PutUint16(meta[4+i*2:], v)
	}
	meta = append(meta, 0, 0, 0, 1, 0x65, 0xaa)
	binary.LittleEndian.PutUint32(wire[13:], uint32(len(meta)))
	h.handleStartFrame(make([]byte, 8))
	wire = append(wire, meta...)
	h.handleWireToSurface1(wire)
	h.handleEndFrame(make([]byte, 4))
	if len(dec.frames) != 1 || len(dirty) != 2 || dirty[0] != image.Rect(5, 7, 13, 71) || dirty[1] != image.Rect(61, 7, 69, 71) {
		t.Fatalf("decoded %d times, dirty output %v", len(dec.frames), dirty)
	}
	// A full-surface readback must not copy the stale pixels in the gap.
	cache := make([]byte, 20)
	binary.LittleEndian.PutUint16(cache, 1)
	binary.LittleEndian.PutUint16(cache[16:], 64)
	binary.LittleEndian.PutUint16(cache[18:], 64)
	h.handleSurfaceToCache(cache)
	if h.cache[0] == nil {
		t.Fatal("missing cache entry")
	}

	// Compare against the CPU fallback from the same PDU, pixel for pixel.
	cpu := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer cpu.Close()
	createTestSurface(cpu, 1, 64, 64)
	cpu.SetH264TextureDecoderFactory(func(int, int) (H264TextureDecoder, error) { return nil, errors.New("no hardware decoder") })
	cpu.SetH264DecoderFactory(func() (H264Decoder, error) {
		return &fakeH264Decoder{pix: pixels, stride: 64 * 4, width: 64, height: 64}, nil
	})
	cpu.handleWireToSurface1(wire)
	if !bytes.Equal(h.cache[0].data, cpu.surfaces[1].Data) {
		t.Fatal("GPU cache read disagrees with CPU fallback")
	}
	for x := 0; x < 64; x++ {
		if got := h.cache[0].data[x*4]; (got == pixels[0]) != (x < 8 || x >= 56) {
			t.Fatalf("cache used wrong layer at x=%d", x)
		}
	}
}

func TestAVC420LocalPictureClipsAfterGPUFailure(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	createTestSurface(h, 1, 64, 64)
	h.SetH264TextureDecoderFactory(func(int, int) (H264TextureDecoder, error) {
		return &fakeH264TextureDecoder{err: errors.New("GPU decode failed")}, nil
	})
	pixels := make([]byte, 16*16*4)
	for x := 0; x < 16; x++ {
		pixels[x*4] = byte(x + 1)
	}
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		return &fakeH264Decoder{pix: pixels, stride: 16 * 4, width: 16, height: 16}, nil
	})
	h.decodeAVC420(1, 32, 8, 48, 24, []H264Region{{Left: 35, Top: 8, Right: 40, Bottom: 14}}, []byte{1})
	row := h.surfaces[1].Data[(8*64+32)*4:]
	for x := 0; x < 16; x++ {
		want := byte(255)
		if x >= 3 && x < 8 {
			want = pixels[x*4]
		}
		if row[4*x] != want {
			t.Fatalf("x=%d, got %d, want %d", x, row[4*x], want)
		}
	}
}
