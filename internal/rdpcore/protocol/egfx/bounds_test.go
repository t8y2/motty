package egfx

import (
	"encoding/binary"
	"log/slog"
	"testing"
)

// The server picks every size and rectangle in these PDUs, and MS-RDPEGFX
// carries them in 16 bits: a few bytes of CreateSurface used to be enough to
// allocate gigabytes. These tests hold the client to its surface and cache
// budgets, and to the
// surface each rectangle claims to be in.

func newTestHandler() *Handler {
	return NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
}

func createSurfacePDU(id, width, height uint16) []byte {
	data := make([]byte, 7)
	binary.LittleEndian.PutUint16(data[0:2], id)
	binary.LittleEndian.PutUint16(data[2:4], width)
	binary.LittleEndian.PutUint16(data[4:6], height)
	data[6] = PixelFormatXRGB8888
	return data
}

func wireToSurfacePDU(id, codec, left, top, right, bottom uint16, bitmap []byte) []byte {
	data := make([]byte, 17+len(bitmap))
	binary.LittleEndian.PutUint16(data[0:2], id)
	binary.LittleEndian.PutUint16(data[2:4], codec)
	data[4] = PixelFormatXRGB8888
	binary.LittleEndian.PutUint16(data[5:7], left)
	binary.LittleEndian.PutUint16(data[7:9], top)
	binary.LittleEndian.PutUint16(data[9:11], right)
	binary.LittleEndian.PutUint16(data[11:13], bottom)
	binary.LittleEndian.PutUint32(data[13:17], uint32(len(bitmap)))
	copy(data[17:], bitmap)
	return data
}

func surfaceToCachePDU(surfaceID, slot, left, top, right, bottom uint16) []byte {
	data := make([]byte, 20)
	binary.LittleEndian.PutUint16(data[0:2], surfaceID)
	binary.LittleEndian.PutUint16(data[10:12], slot)
	binary.LittleEndian.PutUint16(data[12:14], left)
	binary.LittleEndian.PutUint16(data[14:16], top)
	binary.LittleEndian.PutUint16(data[16:18], right)
	binary.LittleEndian.PutUint16(data[18:20], bottom)
	return data
}

func TestCreateSurfaceRefusesSurfaceOverBudget(t *testing.T) {
	h := newTestHandler()

	// 12000x12000 is 549 MiB, more than the client grants, and small enough
	// that a regression would not exhaust the machine running the test.
	h.handleCreateSurface(createSurfacePDU(1, 12000, 12000))
	if len(h.surfaces) != 0 {
		t.Fatalf("created %d surfaces, want none", len(h.surfaces))
	}
	if h.surfaceBytes != 0 {
		t.Fatalf("surfaceBytes = %d, want 0", h.surfaceBytes)
	}

	// A surface a display can actually show is still created.
	h.handleCreateSurface(createSurfacePDU(2, 1920, 1080))
	if h.surfaces[2] == nil {
		t.Fatal("a 1920x1080 surface was not created")
	}
}

func TestSurfaceBudgetFollowsReplaceAndDelete(t *testing.T) {
	h := newTestHandler()

	h.handleCreateSurface(createSurfacePDU(1, 100, 100))
	if want := 100 * 100 * 4; h.surfaceBytes != want {
		t.Fatalf("surfaceBytes = %d, want %d", h.surfaceBytes, want)
	}

	// Replacing a surface must hand back the old buffer instead of counting both.
	h.handleCreateSurface(createSurfacePDU(1, 200, 50))
	if want := 200 * 50 * 4; h.surfaceBytes != want {
		t.Fatalf("after replace surfaceBytes = %d, want %d", h.surfaceBytes, want)
	}

	h.handleDeleteSurface([]byte{1, 0})
	if h.surfaceBytes != 0 {
		t.Fatalf("after delete surfaceBytes = %d, want 0", h.surfaceBytes)
	}
}

// A graphics reset is not the end of a surface: the server keeps drawing into
// the one it had until it deletes it itself, so the budget follows the surface
// rather than the reset.
func TestResetGraphicsKeepsTheSurfaceBudgetUntilTheServerDeletesTheSurface(t *testing.T) {
	h := newTestHandler()
	h.handleCreateSurface(createSurfacePDU(1, 64, 64))
	held := h.surfaceBytes
	if held == 0 {
		t.Fatal("the surface took no budget")
	}

	reset := make([]byte, 12)
	binary.LittleEndian.PutUint32(reset[0:4], 800)
	binary.LittleEndian.PutUint32(reset[4:8], 600)
	h.handleResetGraphics(reset)

	if h.surfaces[1] == nil || h.surfaceBytes != held {
		t.Fatalf("after reset: surface 1 held = %v, %d surface bytes, want true and %d", h.surfaces[1] != nil, h.surfaceBytes, held)
	}

	h.handleDeleteSurface([]byte{1, 0})
	if h.surfaces[1] != nil || h.surfaceBytes != 0 {
		t.Fatalf("after delete: surface 1 held = %v, %d surface bytes, want false and 0", h.surfaces[1] != nil, h.surfaceBytes)
	}
}

func TestBitmapCacheEvictsToStayWithinItsCount(t *testing.T) {
	h := newTestHandler()
	h.handleCreateSurface(createSurfacePDU(1, 1, 1))

	for slot := 0; slot <= maxCacheEntries; slot++ {
		h.handleSurfaceToCache(surfaceToCachePDU(1, uint16(slot), 0, 0, 1, 1))
	}

	if len(h.cache) != maxCacheEntries {
		t.Fatalf("cache holds %d entries, want %d", len(h.cache), maxCacheEntries)
	}
	// The 1x1 surface is counted against its own budget, not the cache's.
	if want := 4; h.surfaceBytes != want {
		t.Fatalf("surfaceBytes = %d, want %d", h.surfaceBytes, want)
	}
	if want := maxCacheEntries * 4; h.cacheBytes != want {
		t.Fatalf("cacheBytes = %d, want %d", h.cacheBytes, want)
	}

	// Evicting a slot hands its buffer back to the cache budget.
	h.handleEvictCacheEntry([]byte{0, 0})
	if want := (maxCacheEntries - 1) * 4; h.cacheBytes != want {
		t.Fatalf("after evict cacheBytes = %d, want %d", h.cacheBytes, want)
	}
}

// TestBitmapCacheEvictsToStayWithinItsBytes holds the cache to the 100 MB a
// client that did not ask for a small cache is allowed (MS-RDPEGFX 3.3.1.4).
func TestBitmapCacheEvictsToStayWithinItsBytes(t *testing.T) {
	h := newTestHandler()
	h.handleCreateSurface(createSurfacePDU(1, 1000, 1000))
	entry := 1000 * 1000 * 4 // one full-surface copy

	for slot := 0; slot < 40; slot++ {
		h.handleSurfaceToCache(surfaceToCachePDU(1, uint16(slot), 0, 0, 1000, 1000))
		if h.cacheBytes > maxCacheBytes {
			t.Fatalf("cache holds %d bytes, budget is %d", h.cacheBytes, maxCacheBytes)
		}
	}
	if want := maxCacheBytes / entry; len(h.cache) != want {
		t.Fatalf("cache holds %d entries, want %d", len(h.cache), want)
	}
	if h.surfaceBytes != entry {
		t.Fatalf("surfaceBytes = %d, want %d", h.surfaceBytes, entry)
	}
}

func TestWireToSurfaceRefusesRectangleOutsideSurface(t *testing.T) {
	h := newTestHandler()
	h.handleCreateSurface(createSurfacePDU(1, 100, 100))

	// A 200x200 rectangle on a 100x100 surface: the old code sized a buffer
	// from it before checking anything.
	h.handleWireToSurface1(wireToSurfacePDU(1, CodecUncompressed, 0, 0, 200, 200, make([]byte, 200*200*4)))
	if len(h.codecBuf) != 0 {
		t.Fatalf("sized a %d byte buffer from a rectangle outside the surface", len(h.codecBuf))
	}
	for _, px := range h.surfaces[1].Data {
		if px != 0xFF {
			t.Fatal("a rectangle outside the surface painted it")
		}
	}
}

func TestWireToSurfaceRefusesShortUncompressedBitmap(t *testing.T) {
	h := newTestHandler()
	h.handleCreateSurface(createSurfacePDU(1, 10, 10))

	// A 10x10 rectangle needs 400 bytes; four used to be read past the end.
	h.handleWireToSurface1(wireToSurfacePDU(1, CodecUncompressed, 0, 0, 10, 10, make([]byte, 4)))
	for _, px := range h.surfaces[1].Data {
		if px != 0xFF {
			t.Fatal("a short bitmap painted the surface")
		}
	}
}

func solidFillPDU(surfaceID uint16, b, g, r byte, rects ...[4]uint16) []byte {
	data := make([]byte, 8+len(rects)*8)
	binary.LittleEndian.PutUint16(data[0:2], surfaceID)
	data[2], data[3], data[4], data[5] = b, g, r, 0xFF
	binary.LittleEndian.PutUint16(data[6:8], uint16(len(rects)))
	off := 8
	for _, rect := range rects {
		binary.LittleEndian.PutUint16(data[off:off+2], rect[0])
		binary.LittleEndian.PutUint16(data[off+2:off+4], rect[1])
		binary.LittleEndian.PutUint16(data[off+4:off+6], rect[2])
		binary.LittleEndian.PutUint16(data[off+6:off+8], rect[3])
		off += 8
	}
	return data
}

func testProgressiveSimpleTileAt(xIdx, yIdx uint16) []byte {
	body := make([]byte, 16)
	binary.LittleEndian.PutUint16(body[3:5], xIdx)
	binary.LittleEndian.PutUint16(body[5:7], yIdx)
	tile := testProgressiveBlock(testProgressiveTileSimpleBlock, body)

	region := make([]byte, 12+8+5)
	region[0] = 64
	binary.LittleEndian.PutUint16(region[1:3], 1)
	region[3] = 1
	binary.LittleEndian.PutUint16(region[6:8], 1)
	binary.LittleEndian.PutUint32(region[8:12], uint32(len(tile)))
	binary.LittleEndian.PutUint16(region[12:14], xIdx*64)
	binary.LittleEndian.PutUint16(region[14:16], yIdx*64)
	binary.LittleEndian.PutUint16(region[16:18], 64)
	binary.LittleEndian.PutUint16(region[18:20], 64)
	region = append(region, tile...)

	stream := testProgressiveFrameBegin(0)
	stream = append(stream, testProgressiveBlock(testProgressiveRegionBlock, region)...)
	return append(stream, testProgressiveBlock(testProgressiveFrameEndBlock, nil)...)
}

func TestSolidFillClampsRectanglesOutsideSurface(t *testing.T) {
	h := newTestHandler()
	defer h.Close()
	h.handleCreateSurface(createSurfacePDU(1, 1, 1))

	var notified [][4]int
	h.OnStridedBitmap(func(_ uint16, x, y, w, hh int, _ []byte, _ int) {
		notified = append(notified, [4]int{x, y, w, hh})
	})

	// An unchecked (0,0)-(65535,65535) rect would spin 4.29B iterations on a 1x1 surface.
	h.handleSolidFill(solidFillPDU(1, 0x33, 0x22, 0x11, [4]uint16{0, 0, 65535, 65535}, [4]uint16{10, 10, 20, 20}))

	px := h.surfaces[1].Data
	if px[0] != 0x11 || px[1] != 0x22 || px[2] != 0x33 || px[3] != 0xFF {
		t.Fatalf("pixel = %v, want [0x11 0x22 0x33 0xFF]", px)
	}
	if len(notified) != 1 || notified[0] != [4]int{0, 0, 1, 1} {
		t.Fatalf("notifications = %v, want [[0 0 1 1]]", notified)
	}
}

func TestProgressiveWireToSurface2AcceptsLargeValidSurfaceBoundary(t *testing.T) {
	h := newTestHandler()
	defer h.Close()

	// 7680x7680 is the largest supported desktop surface (120x120 tiles, 225 MiB).
	h.handleCreateSurface(createSurfacePDU(1, 7680, 7680))
	if h.surfaces[1] == nil {
		t.Fatal("7680x7680 surface was not created")
	}

	// Far-corner tile (119,119) is valid and must decode and cache.
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTileAt(119, 119)))
	if got := h.progressive.TotalTiles(); got != 1 {
		t.Fatalf("TotalTiles() after valid (119,119) = %d, want 1", got)
	}

	// Tile (120,0) lies outside 7680x7680 and must be rejected without allocating.
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTileAt(120, 0)))
	if got := h.progressive.TotalTiles(); got != 1 {
		t.Fatalf("TotalTiles() after out-of-bounds (120,0) = %d, want 1", got)
	}
}

func TestProgressiveWireToSurface2MalformedMultiSurfaceInput(t *testing.T) {
	h := newTestHandler()
	defer h.Close()
	h.progressive.SetMaxTiles(4)

	// Tiny 64x64 surfaces must reject out-of-bounds tiles with zero allocations
	// across every surface.
	for id := uint16(1); id <= 4; id++ {
		h.handleCreateSurface(createSurfacePDU(id, 64, 64))
		h.handleWireToSurface2(testWireToSurface2(id, testProgressiveSimpleTileAt(1, 0)))
		h.handleWireToSurface2(testWireToSurface2(id, testProgressiveSimpleTileAt(0, 1)))
	}
	if got := h.progressive.TotalTiles(); got != 0 {
		t.Fatalf("TotalTiles() after out-of-bounds multi-surface headers = %d, want 0", got)
	}

	// Valid in-bounds tiles across multiple surfaces are bounded by the aggregate
	// budget: surfaces 1 and 2 take 2 tiles each (hitting 4), and surface 3 is rejected.
	for id := uint16(1); id <= 3; id++ {
		h.handleCreateSurface(createSurfacePDU(id, 128, 64))
		h.handleWireToSurface2(testWireToSurface2(id, testProgressiveSimpleTileAt(0, 0)))
		h.handleWireToSurface2(testWireToSurface2(id, testProgressiveSimpleTileAt(1, 0)))
	}
	if got := h.progressive.TotalTiles(); got != 4 {
		t.Fatalf("TotalTiles() across 3 surfaces = %d, want 4", got)
	}

	// Replacing surface 1 with a smaller 64x64 surface trims tile (1,0) and
	// frees 1 slot in the aggregate budget while keeping (0,0).
	h.handleCreateSurface(createSurfacePDU(1, 64, 64))
	if got := h.progressive.TotalTiles(); got != 3 {
		t.Fatalf("TotalTiles() after shrinking surface 1 = %d, want 3", got)
	}

	// Deleting surface 2 returns its 2 tiles to the aggregate budget.
	h.handleDeleteSurface([]byte{2, 0})
	if got := h.progressive.TotalTiles(); got != 1 {
		t.Fatalf("TotalTiles() after deleting surface 2 = %d, want 1", got)
	}

	// Surface 3 can now allocate within the reclaimed aggregate budget.
	h.handleWireToSurface2(testWireToSurface2(3, testProgressiveSimpleTileAt(0, 0)))
	if got := h.progressive.TotalTiles(); got != 2 {
		t.Fatalf("TotalTiles() after allocating on surface 3 = %d, want 2", got)
	}
}
