package rfx

import (
	"encoding/binary"
	"errors"
	"log/slog"
	"testing"
	"time"
)

type testProgressiveTile struct {
	kind    uint16
	xIdx    uint16
	yIdx    uint16
	flags   byte
	quality byte
	yData   []byte
	ySrl    []byte
}

func buildProgressiveStream(frameIdx uint32, extrapolate bool, quantByte, progQuantByte byte, tiles []testProgressiveTile) []byte {
	var stream []byte
	appendBlock := func(kind uint16, body []byte) {
		blk := make([]byte, 6+len(body))
		binary.LittleEndian.PutUint16(blk[0:2], kind)
		binary.LittleEndian.PutUint32(blk[2:6], uint32(len(blk)))
		copy(blk[6:], body)
		stream = append(stream, blk...)
	}

	if frameIdx == 0 {
		syncBody := make([]byte, 8)
		binary.LittleEndian.PutUint32(syncBody[0:4], 0xCACCACCA)
		binary.LittleEndian.PutUint32(syncBody[4:8], 0x0100)
		appendBlock(blockSync, syncBody)

		ctxBody := make([]byte, 8)
		binary.LittleEndian.PutUint16(ctxBody[4:6], 64)
		appendBlock(blockCtx, ctxBody)
	}

	fbBody := make([]byte, 6)
	binary.LittleEndian.PutUint32(fbBody[0:4], frameIdx)
	binary.LittleEndian.PutUint16(fbBody[4:6], 1)
	appendBlock(blockFrameBegin, fbBody)

	var tileBlocks []byte
	for _, tile := range tiles {
		var body []byte
		switch tile.kind {
		case blockTileSimple:
			body = make([]byte, 16+len(tile.yData))
			binary.LittleEndian.PutUint16(body[3:5], tile.xIdx)
			binary.LittleEndian.PutUint16(body[5:7], tile.yIdx)
			body[7] = tile.flags
			binary.LittleEndian.PutUint16(body[8:10], uint16(len(tile.yData)))
			copy(body[16:], tile.yData)
		case blockTileFirst:
			body = make([]byte, 17+len(tile.yData))
			binary.LittleEndian.PutUint16(body[3:5], tile.xIdx)
			binary.LittleEndian.PutUint16(body[5:7], tile.yIdx)
			body[7] = tile.flags
			body[8] = tile.quality
			binary.LittleEndian.PutUint16(body[9:11], uint16(len(tile.yData)))
			copy(body[17:], tile.yData)
		case blockTileUpgr:
			body = make([]byte, 20+len(tile.ySrl))
			binary.LittleEndian.PutUint16(body[3:5], tile.xIdx)
			binary.LittleEndian.PutUint16(body[5:7], tile.yIdx)
			body[7] = tile.quality
			binary.LittleEndian.PutUint16(body[8:10], uint16(len(tile.ySrl)))
			copy(body[20:], tile.ySrl)
		}
		blk := make([]byte, 6+len(body))
		binary.LittleEndian.PutUint16(blk[0:2], tile.kind)
		binary.LittleEndian.PutUint32(blk[2:6], uint32(len(blk)))
		copy(blk[6:], body)
		tileBlocks = append(tileBlocks, blk...)
	}

	numProgQuants := 0
	if progQuantByte != 0 {
		numProgQuants = 1
	}
	regionBody := make([]byte, 12+8+5+numProgQuants*16+len(tileBlocks))
	regionBody[0] = 64
	binary.LittleEndian.PutUint16(regionBody[1:3], 1) // numRects
	regionBody[3] = 1                                 // numQuants
	regionBody[4] = byte(numProgQuants)               // numProgQuants
	if extrapolate {
		regionBody[5] = 0x01
	}
	binary.LittleEndian.PutUint16(regionBody[6:8], uint16(len(tiles)))
	binary.LittleEndian.PutUint32(regionBody[8:12], uint32(len(tileBlocks)))
	binary.LittleEndian.PutUint16(regionBody[16:18], 64)
	binary.LittleEndian.PutUint16(regionBody[18:20], 64)
	for i := 20; i < 25; i++ {
		regionBody[i] = quantByte
	}
	off := 25
	if numProgQuants == 1 {
		regionBody[off] = 0x00 // quality index 0
		for i := off + 1; i < off+16; i++ {
			regionBody[i] = progQuantByte
		}
		off += 16
	}
	copy(regionBody[off:], tileBlocks)
	appendBlock(blockRegion, regionBody)
	appendBlock(blockFrameEnd, nil)
	return stream
}

func newQuietDecoder() *Decoder {
	return NewDecoder(slog.New(slog.DiscardHandler))
}

// TestProgressiveLargeValidSurfacePreservesPerCoordinateState verifies that a
// maximum supported 7680x7680 surface (120x120 = 14,400 tiles) retains
// independent per-coordinate state past 8,192 tiles so both RFX_TILE_DIFFERENCE
// and TILE_UPGRADE operate on the right coordinate without cross-contamination.
func TestProgressiveLargeValidSurfacePreservesPerCoordinateState(t *testing.T) {
	const width, height = 7680, 7680
	tilesX, tilesY := surfaceTileGrid(width, height)
	if tilesX != 120 || tilesY != 120 {
		t.Fatalf("surfaceTileGrid(7680, 7680) = (%d, %d), want (120, 120)", tilesX, tilesY)
	}
	if tilesX*tilesY > maxProgressiveTiles {
		t.Fatalf("maxProgressiveTiles = %d, must admit at least %d tiles for 7680x7680", maxProgressiveTiles, tilesX*tilesY)
	}

	dec := newQuietDecoder()

	// Pre-populate 14,398 entries in context 1 (all coordinates except (118,119)
	// and (119,119)) with lightweight placeholders so the test exercises real
	// tile counts above 8,192 and up to 14,400 quickly under -race.
	ctx := &contextState{tiles: make(map[[2]int]*tileCoeffs, tilesX*tilesY)}
	for y := 0; y < tilesY; y++ {
		for x := 0; x < tilesX; x++ {
			if y == 119 && x >= 118 {
				continue
			}
			ctx.tiles[[2]int{x, y}] = &tileCoeffs{}
		}
	}
	dec.contexts[1] = ctx
	dec.totalTiles = len(ctx.tiles) // 14,398

	// Decode two distinct tiles at the far corner of 7680x7680, bringing total to 14,400.
	darkY := rlgr1EncodeSingle(4015, -80)  // Y = 128 - 80 = 48
	brightY := rlgr1EncodeSingle(4015, 40) // Y = 128 + 40 = 168
	frame0 := buildProgressiveStream(0, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 118, yIdx: 119, flags: 0x00, yData: darkY},
		{kind: blockTileSimple, xIdx: 119, yIdx: 119, flags: 0x00, yData: brightY},
	})
	regions, err := dec.DecodeForSurface(frame0, 1, width, height)
	if err != nil {
		t.Fatalf("DecodeForSurface(7680x7680) failed: %v", err)
	}
	if dec.TotalTiles() != 14400 {
		t.Fatalf("TotalTiles() = %d, want 14400", dec.TotalTiles())
	}
	if len(regions) != 1 || len(regions[0].Tiles) != 2 {
		t.Fatalf("got %d regions / %d tiles, want 1 / 2", len(regions), len(regions[0].Tiles))
	}
	for _, tile := range regions[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}
	if ctx.tiles[[2]int{118, 119}] == ctx.tiles[[2]int{119, 119}] {
		t.Fatal("distinct coordinates (118,119) and (119,119) aliased the same tileCoeffs")
	}

	// Send RFX_TILE_DIFFERENCE updates to both coordinates; each must accumulate
	// against its own prior state independently.
	deltaY := rlgr1EncodeSingle(4015, 20) // -80 + 20 = -60 -> Y = 68
	frame1 := buildProgressiveStream(1, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 118, yIdx: 119, flags: tileFlagDifference, yData: deltaY},
		{kind: blockTileSimple, xIdx: 119, yIdx: 119, flags: tileFlagDifference},
	})
	regions1, err := dec.DecodeForSurface(frame1, 1, width, height)
	if err != nil {
		t.Fatalf("diff DecodeForSurface failed: %v", err)
	}
	mid := (32*64 + 32) * 4
	got118 := regions1[0].Tiles[0].Data[mid]
	got119 := regions1[0].Tiles[1].Data[mid]
	for _, tile := range regions1[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}
	if got118 != 68 || got119 != 168 {
		t.Fatalf("after diff: tile(118,119)=%d tile(119,119)=%d, want 68 and 168", got118, got119)
	}

	// Verify TILE_UPGRADE finds its base at (119,119) at tile index 14,400.
	frame2 := buildProgressiveStream(2, true, 0x66, 0x11, []testProgressiveTile{
		{kind: blockTileFirst, xIdx: 119, yIdx: 119, quality: 0, yData: brightY},
	})
	regions2, err := dec.DecodeForSurface(frame2, 1, width, height)
	if err != nil {
		t.Fatalf("TILE_FIRST at (119,119) failed: %v", err)
	}
	for _, tile := range regions2[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}
	frame3 := buildProgressiveStream(3, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileUpgr, xIdx: 119, yIdx: 119, quality: 0xFF},
	})
	regions3, err := dec.DecodeForSurface(frame3, 1, width, height)
	if err != nil {
		t.Fatalf("TILE_UPGRADE at (119,119) failed: %v", err)
	}
	if len(regions3) != 1 || len(regions3[0].Tiles) != 1 {
		t.Fatalf("TILE_UPGRADE emitted %d tiles, want 1", len(regions3[0].Tiles))
	}
	ReleaseTileBuffer(regions3[0].Tiles[0].Data)

	// Coordinates immediately past 7680x7680 must be rejected.
	for _, oob := range [][2]uint16{{120, 0}, {0, 120}} {
		bad := buildProgressiveStream(4, true, 0x66, 0, []testProgressiveTile{
			{kind: blockTileSimple, xIdx: oob[0], yIdx: oob[1]},
		})
		if _, err := dec.DecodeForSurface(bad, 1, width, height); !errors.Is(err, ErrTileOutOfBounds) {
			t.Fatalf("tile %v on 7680x7680: err = %v, want ErrTileOutOfBounds", oob, err)
		}
	}
	if dec.TotalTiles() != 14400 {
		t.Fatalf("TotalTiles() changed after OOB rejections: got %d, want 14400", dec.TotalTiles())
	}
}

// TestProgressiveRejectsOutOfBoundsWithoutAllocating verifies that out-of-bounds
// tiles are rejected atomically before any tile state is allocated.
func TestProgressiveRejectsOutOfBoundsWithoutAllocating(t *testing.T) {
	dec := newQuietDecoder()

	// Region mixes a valid (0,0) tile with an out-of-bounds (1,0) tile on a 64x64 surface.
	stream := buildProgressiveStream(0, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
		{kind: blockTileSimple, xIdx: 1, yIdx: 0},
	})
	if _, err := dec.DecodeForSurface(stream, 1, 64, 64); !errors.Is(err, ErrTileOutOfBounds) {
		t.Fatalf("err = %v, want ErrTileOutOfBounds", err)
	}
	if dec.TotalTiles() != 0 {
		t.Fatalf("TotalTiles() = %d after rejected region, want 0", dec.TotalTiles())
	}

	// Non-multiple-of-64 surface (100x70 -> 2x2 tiles) allows (1,1) and rejects (2,0)/(0,2).
	validEdge := buildProgressiveStream(1, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 1, yIdx: 1},
	})
	regions, err := dec.DecodeForSurface(validEdge, 2, 100, 70)
	if err != nil {
		t.Fatalf("valid edge tile (1,1) on 100x70 failed: %v", err)
	}
	for _, tile := range regions[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}
	if dec.TotalTiles() != 1 {
		t.Fatalf("TotalTiles() = %d, want 1", dec.TotalTiles())
	}
	for _, oob := range [][2]uint16{{2, 0}, {0, 2}} {
		bad := buildProgressiveStream(2, true, 0x66, 0, []testProgressiveTile{
			{kind: blockTileSimple, xIdx: oob[0], yIdx: oob[1]},
		})
		if _, err := dec.DecodeForSurface(bad, 2, 100, 70); !errors.Is(err, ErrTileOutOfBounds) {
			t.Fatalf("tile %v on 100x70: err = %v, want ErrTileOutOfBounds", oob, err)
		}
	}
}

// TestProgressiveAggregateBudgetAcrossContexts verifies that the tile budget is
// enforced across all contexts combined, updates to existing tiles still succeed
// at the limit, and TrimContext/ClearContext return freed tiles to the budget.
func TestProgressiveAggregateBudgetAcrossContexts(t *testing.T) {
	dec := newQuietDecoder()
	dec.SetMaxTiles(8)

	// Populate 4 tiles in context 1 and 4 tiles in context 2 on 256x256 surfaces.
	makeRow := func(y uint16) []testProgressiveTile {
		return []testProgressiveTile{
			{kind: blockTileSimple, xIdx: 0, yIdx: y},
			{kind: blockTileSimple, xIdx: 1, yIdx: y},
			{kind: blockTileSimple, xIdx: 2, yIdx: y},
			{kind: blockTileSimple, xIdx: 3, yIdx: y},
		}
	}
	for _, ctxID := range []uint32{1, 2} {
		regions, err := dec.DecodeForSurface(buildProgressiveStream(0, true, 0x66, 0, makeRow(0)), ctxID, 256, 256)
		if err != nil {
			t.Fatalf("context %d decode failed: %v", ctxID, err)
		}
		for _, tile := range regions[0].Tiles {
			ReleaseTileBuffer(tile.Data)
		}
	}
	if dec.TotalTiles() != 8 {
		t.Fatalf("TotalTiles() = %d, want 8", dec.TotalTiles())
	}

	// Updating an existing tile in context 1 does not consume additional budget.
	upd, err := dec.DecodeForSurface(buildProgressiveStream(1, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
	}), 1, 256, 256)
	if err != nil {
		t.Fatalf("updating existing tile at budget failed: %v", err)
	}
	for _, tile := range upd[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}

	// A new tile in context 3 must fail with ErrTileBudgetExceeded without allocating.
	if _, err := dec.DecodeForSurface(buildProgressiveStream(0, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
	}), 3, 256, 256); !errors.Is(err, ErrTileBudgetExceeded) {
		t.Fatalf("context 3 over aggregate budget: err = %v, want ErrTileBudgetExceeded", err)
	}
	if dec.TotalTiles() != 8 {
		t.Fatalf("TotalTiles() = %d after rejected context 3, want 8", dec.TotalTiles())
	}

	// Shrinking context 1 to 64x64 trims 3 tiles and keeps (0,0) intact.
	dec.TrimContext(1, 64, 64)
	if dec.TotalTiles() != 5 {
		t.Fatalf("after TrimContext(1, 64, 64) TotalTiles() = %d, want 5", dec.TotalTiles())
	}

	// Context 3 can now allocate within the reclaimed budget.
	regions3, err := dec.DecodeForSurface(buildProgressiveStream(0, true, 0x66, 0, []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
	}), 3, 256, 256)
	if err != nil {
		t.Fatalf("context 3 after TrimContext failed: %v", err)
	}
	for _, tile := range regions3[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}
	if dec.TotalTiles() != 6 {
		t.Fatalf("TotalTiles() = %d, want 6", dec.TotalTiles())
	}

	dec.ClearContext(2)
	if dec.TotalTiles() != 2 {
		t.Fatalf("after ClearContext(2) TotalTiles() = %d, want 2", dec.TotalTiles())
	}
	dec.ClearAllContexts()
	if dec.TotalTiles() != 0 {
		t.Fatalf("after ClearAllContexts TotalTiles() = %d, want 0", dec.TotalTiles())
	}
}

// TestProgressiveDuplicateTileCoordinatesNoRace verifies that duplicate (xIdx,yIdx)
// tiles in a single region with >=4 tiles decode sequentially without a data race.
func TestProgressiveDuplicateTileCoordinatesNoRace(t *testing.T) {
	dec := newQuietDecoder()
	tiles := []testProgressiveTile{
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
		{kind: blockTileSimple, xIdx: 0, yIdx: 0},
	}
	regions, err := dec.DecodeForSurface(buildProgressiveStream(0, false, 0x66, 0, tiles), 1, 64, 64)
	if err != nil {
		t.Fatalf("duplicate coordinate decode failed: %v", err)
	}
	if dec.TotalTiles() != 1 {
		t.Fatalf("TotalTiles() = %d, want 1", dec.TotalTiles())
	}
	for _, r := range regions {
		for _, tile := range r.Tiles {
			ReleaseTileBuffer(tile.Data)
		}
	}
}

// TestProgressiveSRLUpgradeStopsAtEOF verifies that a truncated SRL stream with
// maximum bit depth difference does not spin in srlRead's unary magnitude loop.
func TestProgressiveSRLUpgradeStopsAtEOF(t *testing.T) {
	dec := newQuietDecoder()
	// First pass with max quant=15 and progQuant=15 (bitPos=30).
	first := buildProgressiveStream(0, false, 0xFF, 0xFF, []testProgressiveTile{
		{kind: blockTileFirst, xIdx: 0, yIdx: 0, quality: 0},
	})
	regions, err := dec.DecodeForSurface(first, 1, 64, 64)
	if err != nil {
		t.Fatalf("TILE_FIRST failed: %v", err)
	}
	for _, tile := range regions[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}

	// Upgrade to quant=0 (numBits=30) with a 1-byte SRL payload 0x80 (short zero run=0, sign=0, then EOF).
	upgr := buildProgressiveStream(1, false, 0x00, 0, []testProgressiveTile{
		{kind: blockTileUpgr, xIdx: 0, yIdx: 0, quality: 0xFF, ySrl: []byte{0x80}},
	})
	start := time.Now()
	regions2, err := dec.DecodeForSurface(upgr, 1, 64, 64)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("TILE_UPGRADE failed: %v", err)
	}
	for _, tile := range regions2[0].Tiles {
		ReleaseTileBuffer(tile.Data)
	}
	if elapsed > time.Second {
		t.Fatalf("truncated SRL upgrade took %v, expected immediate EOF termination", elapsed)
	}
}
