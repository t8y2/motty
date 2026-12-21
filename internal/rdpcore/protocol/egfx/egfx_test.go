package egfx

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"
)

func TestSendCapsAdvertise(t *testing.T) {
	var sent []byte
	h := NewHandler(func(data []byte) error {
		sent = make([]byte, len(data))
		copy(sent, data)
		return nil
	}, slog.New(slog.DiscardHandler))

	if err := h.SendCapsAdvertise(); err != nil {
		t.Fatalf("SendCapsAdvertise error: %v", err)
	}

	// 9 capsets: v10.7..v10.0 (AVC_DISABLED) + v8.1 + v8.0 (flags=0)
	const numCaps = 9
	const wantLen = 8 + 2 + numCaps*12 // 118
	if len(sent) != wantLen {
		t.Fatalf("sent %d bytes, want %d", len(sent), wantLen)
	}

	cmdId := binary.LittleEndian.Uint16(sent[0:2])
	if cmdId != CmdCapsAdvertise {
		t.Fatalf("cmdId = 0x%04X, want 0x%04X", cmdId, CmdCapsAdvertise)
	}

	pduLen := binary.LittleEndian.Uint32(sent[4:8])
	if pduLen != wantLen {
		t.Fatalf("pduLength = %d, want %d", pduLen, wantLen)
	}

	capsCount := binary.LittleEndian.Uint16(sent[8:10])
	if capsCount != numCaps {
		t.Fatalf("capsSetCount = %d, want %d", capsCount, numCaps)
	}

	// Verify each capset
	wantCaps := []struct {
		ver   uint32
		flags uint32
	}{
		{CapVersion107, CapsFlagAVCDisabled},
		{CapVersion106, CapsFlagAVCDisabled},
		{CapVersion105, CapsFlagAVCDisabled},
		{CapVersion104, CapsFlagAVCDisabled},
		{CapVersion103, CapsFlagAVCDisabled},
		{CapVersion102, CapsFlagAVCDisabled},
		{CapVersion10, CapsFlagAVCDisabled},
		{CapVersion81, 0},
		{CapVersion8, 0},
	}
	off := 10
	for i, want := range wantCaps {
		ver := binary.LittleEndian.Uint32(sent[off:])
		dataLen := binary.LittleEndian.Uint32(sent[off+4:])
		flags := binary.LittleEndian.Uint32(sent[off+8:])
		if ver != want.ver {
			t.Fatalf("cap[%d] version = 0x%08X, want 0x%08X", i, ver, want.ver)
		}
		if dataLen != 4 {
			t.Fatalf("cap[%d] capsDataLength = %d, want 4", i, dataLen)
		}
		if flags != want.flags {
			t.Fatalf("cap[%d] flags = 0x%08X, want 0x%08X", i, flags, want.flags)
		}
		off += 12
	}
}

func TestCreateAndDeleteSurface(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	// Create surface
	data := make([]byte, 7)
	binary.LittleEndian.PutUint16(data[0:2], 1)   // surfaceId
	binary.LittleEndian.PutUint16(data[2:4], 100) // width
	binary.LittleEndian.PutUint16(data[4:6], 200) // height
	data[6] = PixelFormatXRGB8888

	h.handleCreateSurface(data)

	surf := h.surfaces[1]
	if surf == nil {
		t.Fatal("surface not created")
	}
	if surf.Width != 100 || surf.Height != 200 {
		t.Fatalf("surface size = %dx%d, want 100x200", surf.Width, surf.Height)
	}
	if len(surf.Data) != 100*200*4 {
		t.Fatalf("surface data size = %d, want %d", len(surf.Data), 100*200*4)
	}

	// Map to output
	mapData := make([]byte, 12)
	binary.LittleEndian.PutUint16(mapData[0:2], 1)   // surfaceId
	binary.LittleEndian.PutUint32(mapData[4:8], 10)  // outputOriginX
	binary.LittleEndian.PutUint32(mapData[8:12], 20) // outputOriginY

	h.handleMapSurfaceToOutput(mapData)

	origin, ok := h.outputMap[1]
	if !ok {
		t.Fatal("output map not set")
	}
	if origin[0] != 10 || origin[1] != 20 {
		t.Fatalf("origin = (%d, %d), want (10, 20)", origin[0], origin[1])
	}

	// Delete surface
	delData := make([]byte, 2)
	binary.LittleEndian.PutUint16(delData[0:2], 1)
	h.handleDeleteSurface(delData)

	if _, ok := h.surfaces[1]; ok {
		t.Fatal("surface not deleted")
	}
	if _, ok := h.outputMap[1]; ok {
		t.Fatal("output map not cleared")
	}
}

func TestFrameAcknowledge(t *testing.T) {
	var mu sync.Mutex
	var sent []byte
	h := NewHandler(func(data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		sent = make([]byte, len(data))
		copy(sent, data)
		return nil
	}, slog.New(slog.DiscardHandler))

	// Start frame
	startData := make([]byte, 8)
	binary.LittleEndian.PutUint32(startData[0:4], 0)  // timestamp
	binary.LittleEndian.PutUint32(startData[4:8], 42) // frameId
	h.handleStartFrame(startData)

	// End frame — ACK is sent asynchronously via ackCh goroutine
	endData := make([]byte, 4)
	binary.LittleEndian.PutUint32(endData[0:4], 42) // frameId
	h.handleEndFrame(endData)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock() // Motty fix: the test raced with the sender goroutine

	if len(sent) != 20 {
		t.Fatalf("frame ack = %d bytes, want 20", len(sent))
	}

	cmdId := binary.LittleEndian.Uint16(sent[0:2])
	if cmdId != CmdFrameAcknowledge {
		t.Fatalf("cmdId = 0x%04X, want 0x%04X", cmdId, CmdFrameAcknowledge)
	}

	queueDepth := binary.LittleEndian.Uint32(sent[8:12])
	if queueDepth != 0x00000000 { // QUEUE_DEPTH_UNAVAILABLE per MS-RDPEGFX 2.2.3.1
		t.Fatalf("queueDepth = 0x%08X, want 0x00000000 (QUEUE_DEPTH_UNAVAILABLE); 0xFFFFFFFF would be SUSPEND_FRAME_ACKNOWLEDGEMENT and disables adaptive throttling", queueDepth)
	}

	frameId := binary.LittleEndian.Uint32(sent[12:16])
	if frameId != 42 {
		t.Fatalf("frameId = %d, want 42", frameId)
	}

	totalDecoded := binary.LittleEndian.Uint32(sent[16:20])
	if totalDecoded != 1 {
		t.Fatalf("totalDecoded = %d, want 1", totalDecoded)
	}
}

// TestQoEFrameAcknowledge verifies that on cap version 10+ a
// RDPGFX_QOE_FRAME_ACKNOWLEDGE_PDU is sent in addition to the regular
// frame ack, with non-zero timeDiffSE and the correct frame ID.
func TestQoEFrameAcknowledge(t *testing.T) {
	var mu sync.Mutex
	var sends [][]byte
	h := NewHandler(func(data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		buf := make([]byte, len(data))
		copy(buf, data)
		sends = append(sends, buf)
		return nil
	}, slog.New(slog.DiscardHandler))

	// Negotiate cap version 10 so QoE acks are enabled.
	confirmData := make([]byte, 12)
	binary.LittleEndian.PutUint32(confirmData[0:4], CapVersion10)
	binary.LittleEndian.PutUint32(confirmData[4:8], 4)
	h.handleCapsConfirm(confirmData)

	// Start frame
	startData := make([]byte, 8)
	binary.LittleEndian.PutUint32(startData[0:4], 0)  // timestamp
	binary.LittleEndian.PutUint32(startData[4:8], 99) // frameId
	h.handleStartFrame(startData)

	// Brief delay so timeDiffSE is measurable.
	time.Sleep(5 * time.Millisecond)

	// End frame — expect regular ack + QoE ack via ackCh goroutine
	endData := make([]byte, 4)
	binary.LittleEndian.PutUint32(endData[0:4], 99)
	h.handleEndFrame(endData)
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(sends) != 2 {
		t.Fatalf("send count = %d, want 2 (regular ack + QoE ack)", len(sends))
	}

	// Find the QoE ack (cmdId 0x0016) — order is not guaranteed across the
	// async ack channel, but in practice the regular ack is sent first.
	var qoe []byte
	for _, b := range sends {
		if len(b) >= 2 && binary.LittleEndian.Uint16(b[0:2]) == CmdQoEFrameAcknowledge {
			qoe = b
			break
		}
	}
	if qoe == nil {
		t.Fatal("no QoE frame ack found in sent buffers")
	}

	if len(qoe) != 20 {
		t.Fatalf("QoE ack = %d bytes, want 20", len(qoe))
	}
	if got := binary.LittleEndian.Uint32(qoe[4:8]); got != 20 {
		t.Errorf("pduLength = %d, want 20", got)
	}
	if got := binary.LittleEndian.Uint32(qoe[8:12]); got != 99 {
		t.Errorf("frameId = %d, want 99", got)
	}
	if got := binary.LittleEndian.Uint32(qoe[12:16]); got == 0 {
		t.Errorf("timestamp = 0, want non-zero")
	}
	diffSE := binary.LittleEndian.Uint16(qoe[16:18])
	if diffSE == 0 {
		t.Errorf("timeDiffSE = 0, want >= 5 (we slept 5ms before EndFrame)")
	}
	// timeDiffEDR may legitimately be 0 since no display callbacks are wired.
}

// TestQoEFrameAcknowledgeOnV81Suppressed verifies that QoE acks are NOT
// sent when the negotiated cap version is below v10 — sending them on
// v8/v8.1 is a protocol error per MS-RDPEGFX 2.2.3.2.
func TestQoEFrameAcknowledgeOnV81Suppressed(t *testing.T) {
	var mu sync.Mutex
	var sends [][]byte
	h := NewHandler(func(data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		buf := make([]byte, len(data))
		copy(buf, data)
		sends = append(sends, buf)
		return nil
	}, slog.New(slog.DiscardHandler))

	// Negotiate cap version 8.1 — QoE must be suppressed.
	confirmData := make([]byte, 12)
	binary.LittleEndian.PutUint32(confirmData[0:4], CapVersion81)
	binary.LittleEndian.PutUint32(confirmData[4:8], 4)
	h.handleCapsConfirm(confirmData)

	startData := make([]byte, 8)
	binary.LittleEndian.PutUint32(startData[4:8], 7)
	h.handleStartFrame(startData)

	endData := make([]byte, 4)
	binary.LittleEndian.PutUint32(endData[0:4], 7)
	h.handleEndFrame(endData)
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	for _, b := range sends {
		if len(b) >= 2 && binary.LittleEndian.Uint16(b[0:2]) == CmdQoEFrameAcknowledge {
			t.Fatal("QoE frame ack must not be sent on cap version below 10")
		}
	}
}

func TestSolidFill(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	// Create a 10x10 surface
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 10)
	binary.LittleEndian.PutUint16(createData[4:6], 10)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	// Solid fill: blue(0xFF) green(0x80) red(0x00) alpha(0xFF), rect 2,3→5,7
	fillData := make([]byte, 16)
	binary.LittleEndian.PutUint16(fillData[0:2], 1) // surfaceId
	fillData[2] = 0xFF                              // B
	fillData[3] = 0x80                              // G
	fillData[4] = 0x00                              // R
	fillData[5] = 0xFF                              // A
	binary.LittleEndian.PutUint16(fillData[6:8], 1) // rectCount
	// rect: left=2, top=3, right=5, bottom=7
	binary.LittleEndian.PutUint16(fillData[8:10], 2)
	binary.LittleEndian.PutUint16(fillData[10:12], 3)
	binary.LittleEndian.PutUint16(fillData[12:14], 5)
	binary.LittleEndian.PutUint16(fillData[14:16], 7)

	h.handleSolidFill(fillData)

	surf := h.surfaces[1]
	// Check a pixel at (3, 4) — should be filled
	stride := 10 * 4
	off := 4*stride + 3*4
	// Wire: B=0xFF, G=0x80, R=0x00 → RGBA surface: R=0x00, G=0x80, B=0xFF
	if surf.Data[off] != 0x00 || surf.Data[off+1] != 0x80 || surf.Data[off+2] != 0xFF {
		t.Fatalf("pixel at (3,4) = (%d,%d,%d), want (0,128,255)",
			surf.Data[off], surf.Data[off+1], surf.Data[off+2])
	}

	// Check a pixel at (0, 0) — should be opaque white (surfaces init to 0xFF).
	if surf.Data[0] != 0xFF || surf.Data[1] != 0xFF || surf.Data[2] != 0xFF || surf.Data[3] != 0xFF {
		t.Fatalf("pixel at (0,0) should be opaque white, got (%d,%d,%d,%d)",
			surf.Data[0], surf.Data[1], surf.Data[2], surf.Data[3])
	}
}

func TestResetGraphics(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	// Create a surface first
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 100)
	binary.LittleEndian.PutUint16(createData[4:6], 100)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	var resetW, resetH int
	h.OnResetGraphics(func(w, hh int) {
		resetW = w
		resetH = hh
	})

	resetData := make([]byte, 12)
	binary.LittleEndian.PutUint32(resetData[0:4], 1920)
	binary.LittleEndian.PutUint32(resetData[4:8], 1080)
	binary.LittleEndian.PutUint32(resetData[8:12], 1) // monitorCount
	h.handleResetGraphics(resetData)

	if resetW != 1920 || resetH != 1080 {
		t.Fatalf("reset dimensions = %dx%d, want 1920x1080", resetW, resetH)
	}

	// The reset only resizes the output: the surface it had stays, because the
	// server keeps drawing into it until it deletes it itself.
	if h.surfaces[1] == nil {
		t.Fatal("the reset dropped surface 1, which the server keeps drawing into")
	}
}

func TestSurfaceToSurfaceOverlap(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	// Create a 10x1 surface with pixels [0,1,2,3,4,5,6,7,8,9]
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 10)
	binary.LittleEndian.PutUint16(createData[4:6], 1)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	surf := h.surfaces[1]
	for i := 0; i < 10; i++ {
		surf.Data[i*4] = byte(i)
		surf.Data[i*4+1] = byte(i)
		surf.Data[i*4+2] = byte(i)
		surf.Data[i*4+3] = 0xFF
	}

	// Copy pixels [0..4] to [2..6] on same surface (overlapping right-shift)
	// Without overlap handling, this would smear: pixel[2]=pixel[0], pixel[3]=pixel[1](corrupted), ...
	s2sData := make([]byte, 18)                      // srcSurf(2)+dstSurf(2)+srcRect(8)+destPtsCount(2)+destPt(4)
	binary.LittleEndian.PutUint16(s2sData[0:2], 1)   // srcSurfId
	binary.LittleEndian.PutUint16(s2sData[2:4], 1)   // dstSurfId (same)
	binary.LittleEndian.PutUint16(s2sData[4:6], 0)   // srcLeft
	binary.LittleEndian.PutUint16(s2sData[6:8], 0)   // srcTop
	binary.LittleEndian.PutUint16(s2sData[8:10], 5)  // srcRight
	binary.LittleEndian.PutUint16(s2sData[10:12], 1) // srcBottom
	binary.LittleEndian.PutUint16(s2sData[12:14], 1) // destPtsCount
	binary.LittleEndian.PutUint16(s2sData[14:16], 2) // destX
	binary.LittleEndian.PutUint16(s2sData[16:18], 0) // destY

	h.handleSurfaceToSurface(s2sData)

	// After the copy, pixels at x=2..6 should be the ORIGINAL values 0..4
	for x := 2; x < 7; x++ {
		expected := byte(x - 2)
		got := surf.Data[x*4]
		if got != expected {
			t.Fatalf("pixel[%d] = %d, want %d (overlap corruption)", x, got, expected)
		}
	}
}

// fillColumn gives every row of a one-pixel-wide surface its row number.
func fillColumn(h *Handler, id uint16, height int) {
	surf := h.surfaces[id]
	for y := 0; y < height; y++ {
		surf.Data[y*4] = byte(y)
		surf.Data[y*4+3] = 0xFF
	}
}

func oneColumnSurface(h *Handler, id uint16, height int) {
	data := make([]byte, 7)
	binary.LittleEndian.PutUint16(data[0:2], id)
	binary.LittleEndian.PutUint16(data[2:4], 1)
	binary.LittleEndian.PutUint16(data[4:6], uint16(height))
	data[6] = PixelFormatXRGB8888
	h.handleCreateSurface(data)
	fillColumn(h, id, height)
}

func columnValues(h *Handler, id uint16, height int) []byte {
	surf := h.surfaces[id]
	values := make([]byte, height)
	for y := 0; y < height; y++ {
		values[y] = surf.Data[y*4]
	}
	return values
}

// TestSurfaceToSurfaceVerticalOverlap moves rows down over themselves: the
// copy must go bottom-up or each row would read what the previous one wrote.
func TestSurfaceToSurfaceVerticalOverlap(t *testing.T) {
	h := newTestHandler()
	oneColumnSurface(h, 1, 4) // rows 0,1,2,3

	data := make([]byte, 18)
	binary.LittleEndian.PutUint16(data[0:2], 1)
	binary.LittleEndian.PutUint16(data[2:4], 1)
	binary.LittleEndian.PutUint16(data[4:6], 0)  // srcLeft
	binary.LittleEndian.PutUint16(data[6:8], 0)  // srcTop
	binary.LittleEndian.PutUint16(data[8:10], 1) // srcRight
	binary.LittleEndian.PutUint16(data[10:12], 3)
	binary.LittleEndian.PutUint16(data[12:14], 1) // one destination
	binary.LittleEndian.PutUint16(data[14:16], 0) // destX
	binary.LittleEndian.PutUint16(data[16:18], 1) // destY
	h.handleSurfaceToSurface(data)

	want := []byte{0, 0, 1, 2}
	if got := columnValues(h, 1, 4); !bytes.Equal(got, want) {
		t.Fatalf("after moving rows down: %v, want %v", got, want)
	}
}

// TestSurfaceToSurfaceSeveralDestinationsMove tests the case a single row-wise
// copy cannot serve: the first destination writes over the source rows the
// second still needs, so the source is kept for the PDU.
func TestSurfaceToSurfaceSeveralDestinationsMove(t *testing.T) {
	h := newTestHandler()
	oneColumnSurface(h, 1, 4) // rows 0,1,2,3

	data := make([]byte, 22) // header 14 + two destinations
	binary.LittleEndian.PutUint16(data[0:2], 1)
	binary.LittleEndian.PutUint16(data[2:4], 1)
	binary.LittleEndian.PutUint16(data[4:6], 0)  // srcLeft
	binary.LittleEndian.PutUint16(data[6:8], 1)  // srcTop
	binary.LittleEndian.PutUint16(data[8:10], 1) // srcRight
	binary.LittleEndian.PutUint16(data[10:12], 3)
	binary.LittleEndian.PutUint16(data[12:14], 2) // two destinations
	binary.LittleEndian.PutUint16(data[14:16], 0) // first: x
	binary.LittleEndian.PutUint16(data[16:18], 0) // first: y
	binary.LittleEndian.PutUint16(data[18:20], 0) // second: x
	binary.LittleEndian.PutUint16(data[20:22], 1) // second: y
	h.handleSurfaceToSurface(data)

	// Both destinations must show the original rows 1,2.
	want := []byte{1, 1, 2, 3}
	if got := columnValues(h, 1, 4); !bytes.Equal(got, want) {
		t.Fatalf("after two destinations: %v, want %v", got, want)
	}
}

func TestWireToSurface1Uncompressed(t *testing.T) {
	var gotX, gotY, gotW, gotH int
	var gotData []byte

	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	h.OnBitmap(func(_ uint16, x, y, w, hh int, data []byte) {
		gotX = x
		gotY = y
		gotW = w
		gotH = hh
		gotData = data
	})

	// Create 10x10 surface mapped at (100, 200)
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 5)
	binary.LittleEndian.PutUint16(createData[2:4], 10)
	binary.LittleEndian.PutUint16(createData[4:6], 10)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	mapData := make([]byte, 12)
	binary.LittleEndian.PutUint16(mapData[0:2], 5)
	binary.LittleEndian.PutUint32(mapData[4:8], 100)
	binary.LittleEndian.PutUint32(mapData[8:12], 200)
	h.handleMapSurfaceToOutput(mapData)

	// WireToSurface1: uncompressed 2x2 rect at (3,4)
	w, hh := 2, 2
	pixels := make([]byte, w*hh*4)
	for i := range pixels {
		pixels[i] = byte(i)
	}

	wire := make([]byte, 17+len(pixels))
	binary.LittleEndian.PutUint16(wire[0:2], 5)                 // surfaceId
	binary.LittleEndian.PutUint16(wire[2:4], CodecUncompressed) // codecId
	wire[4] = PixelFormatXRGB8888                               // pixelFormat
	binary.LittleEndian.PutUint16(wire[5:7], 3)                 // left
	binary.LittleEndian.PutUint16(wire[7:9], 4)                 // top
	binary.LittleEndian.PutUint16(wire[9:11], 5)                // right
	binary.LittleEndian.PutUint16(wire[11:13], 6)               // bottom
	binary.LittleEndian.PutUint32(wire[13:17], uint32(len(pixels)))
	copy(wire[17:], pixels)

	h.handleWireToSurface1(wire)

	if gotX != 103 || gotY != 204 {
		t.Fatalf("bitmap pos = (%d, %d), want (103, 204)", gotX, gotY)
	}
	if gotW != 2 || gotH != 2 {
		t.Fatalf("bitmap size = %dx%d, want 2x2", gotW, gotH)
	}
	if len(gotData) != 2*2*4 {
		t.Fatalf("bitmap data = %d bytes, want %d", len(gotData), 2*2*4)
	}
}

func TestParseAVC420Metablock(t *testing.T) {
	// Build a metablock with 2 regions + some NAL data
	numRegions := uint32(2)
	nalPayload := []byte{0x00, 0x00, 0x00, 0x01, 0x67, 0xAA, 0xBB} // fake NAL with start code

	size := 4 + int(numRegions)*8 + int(numRegions)*2 + len(nalPayload)
	data := make([]byte, size)
	binary.LittleEndian.PutUint32(data[0:4], numRegions)

	off := 4
	// Region 0: left=10, top=20, right=100, bottom=200
	binary.LittleEndian.PutUint16(data[off:], 10)
	binary.LittleEndian.PutUint16(data[off+2:], 20)
	binary.LittleEndian.PutUint16(data[off+4:], 100)
	binary.LittleEndian.PutUint16(data[off+6:], 200)
	off += 8
	// Region 1: left=0, top=0, right=50, bottom=50
	binary.LittleEndian.PutUint16(data[off:], 0)
	binary.LittleEndian.PutUint16(data[off+2:], 0)
	binary.LittleEndian.PutUint16(data[off+4:], 50)
	binary.LittleEndian.PutUint16(data[off+6:], 50)
	off += 8
	// Quant/quality for region 0
	data[off] = 26   // qpVal
	data[off+1] = 85 // qualityVal
	off += 2
	// Quant/quality for region 1
	data[off] = 30
	data[off+1] = 90
	off += 2
	copy(data[off:], nalPayload)

	regions, nal, err := parseAVC420Metablock(nil, data)
	if err != nil {
		t.Fatalf("parseAVC420Metablock error: %v", err)
	}
	if len(regions) != 2 {
		t.Fatalf("regions = %d, want 2", len(regions))
	}
	if regions[0].Left != 10 || regions[0].Top != 20 || regions[0].Right != 100 || regions[0].Bottom != 200 {
		t.Fatalf("region[0] = %+v, want 10,20,100,200", regions[0])
	}
	if regions[0].QPVal != 26 || regions[0].QualityVal != 85 {
		t.Fatalf("region[0] qp=%d quality=%d, want 26,85", regions[0].QPVal, regions[0].QualityVal)
	}
	if regions[1].Left != 0 || regions[1].Right != 50 {
		t.Fatalf("region[1] = %+v", regions[1])
	}
	if len(nal) != len(nalPayload) {
		t.Fatalf("NAL data = %d bytes, want %d", len(nal), len(nalPayload))
	}
	for i, b := range nalPayload {
		if nal[i] != b {
			t.Fatalf("NAL[%d] = 0x%02X, want 0x%02X", i, nal[i], b)
		}
	}
}

func TestSendCapsAdvertiseAVCEnabled(t *testing.T) {
	var sent []byte
	h := NewHandler(func(data []byte) error {
		sent = make([]byte, len(data))
		copy(sent, data)
		return nil
	}, slog.New(slog.DiscardHandler))

	h.SetAVCEnabled(true)
	if err := h.SendCapsAdvertise(); err != nil {
		t.Fatalf("SendCapsAdvertise error: %v", err)
	}

	// Same structure: 9 capsets
	const numCaps = 9
	const wantLen = 8 + 2 + numCaps*12
	if len(sent) != wantLen {
		t.Fatalf("sent %d bytes, want %d", len(sent), wantLen)
	}

	// v10.x caps should have flags=0 (AVC enabled), v8.1 should have AVC420_ENABLED
	off := 10
	for i := 0; i < 7; i++ { // v10.7 through v10.0
		flags := binary.LittleEndian.Uint32(sent[off+8:])
		if flags != 0 {
			t.Fatalf("cap[%d] flags = 0x%08X, want 0 (AVC enabled)", i, flags)
		}
		off += 12
	}
	// v8.1: should have FlagAVC420Enabled with the SMALL_CACHE it must be
	// combined with (MS-RDPEGFX 2.2.3.2)
	flags81 := binary.LittleEndian.Uint32(sent[off+8:])
	if flags81 != FlagAVC420Enabled|FlagSmallCache {
		t.Fatalf("v8.1 flags = 0x%08X, want 0x%08X (AVC420_ENABLED|SMALL_CACHE)", flags81, FlagAVC420Enabled|FlagSmallCache)
	}
	off += 12
	// v8.0: flags=0
	flags80 := binary.LittleEndian.Uint32(sent[off+8:])
	if flags80 != 0 {
		t.Fatalf("v8.0 flags = 0x%08X, want 0", flags80)
	}
}

// The confirmed capability set says how large the server may keep its bitmap
// cache (MS-RDPEGFX 2.2.3.1): SMALL_CACHE and THINCLIENT constrain it to
// 16 MB, anything else leaves it at 100 MB. The client's own ceiling follows
// the declaration, so what the server may send is what the client holds.
func TestCapsConfirmSetsTheCacheCeiling(t *testing.T) {
	cases := []struct {
		name  string
		flags uint32
		want  int
	}{
		{"no cache flag", 0, maxCacheBytes},
		{"small cache", FlagSmallCache, maxSmallCacheBytes},
		{"thin client", FlagThinsClient, maxSmallCacheBytes},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
			defer h.Close()
			confirm := make([]byte, 12)
			binary.LittleEndian.PutUint32(confirm[0:4], CapVersion81)
			binary.LittleEndian.PutUint32(confirm[4:8], 4)
			binary.LittleEndian.PutUint32(confirm[8:12], tc.flags)
			h.handleCapsConfirm(confirm)
			if h.cacheLimit != tc.want {
				t.Fatalf("cache limit = %d, want %d", h.cacheLimit, tc.want)
			}
			if !h.fitsCacheBytes(tc.want) {
				t.Fatalf("the cache does not admit its ceiling of %d bytes", tc.want)
			}
			if h.fitsCacheBytes(tc.want + 1) {
				t.Fatalf("the cache admits more than its ceiling of %d bytes", tc.want)
			}
		})
	}
}

// The built-in H.264 decoder only decodes AVC420 and drops AVC444/AVC444v2.
// Advertising any v10.x capability set without CapsFlagAVCDisabled tells a
// conforming MS-RDPEGFX server that AVC444/AVC444v2 is supported, causing
// servers that prioritize AVC444 to stream frames the client drops (black
// screen). When H264DecoderFactory is installed, SendCapsAdvertise must offer
// only v8.1 (with FlagAVC420Enabled) and v8.0.
//
// MS-RDPEGFX 2.2.3.2 asks for SMALL_CACHE or THINCLIENT next to
// AVC420_ENABLED; a Windows server that sees AVC420_ENABLED alone confirms
// v8.0 instead of v8.1.
func TestSendCapsAdvertiseBuiltInH264AdvertisesAVC420Only(t *testing.T) {
	var sent []byte
	h := NewHandler(func(data []byte) error {
		sent = make([]byte, len(data))
		copy(sent, data)
		return nil
	}, slog.New(slog.DiscardHandler))

	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		return &fakeH264Decoder{}, nil
	})
	h.SetAVCEnabled(true)
	if err := h.SendCapsAdvertise(); err != nil {
		t.Fatalf("SendCapsAdvertise error: %v", err)
	}

	wantCaps := []struct {
		ver   uint32
		flags uint32
	}{
		{CapVersion81, FlagAVC420Enabled | FlagSmallCache},
		{CapVersion8, 0},
	}
	wantLen := 8 + 2 + len(wantCaps)*12
	if len(sent) != wantLen {
		t.Fatalf("sent %d bytes, want %d", len(sent), wantLen)
	}
	if got := binary.LittleEndian.Uint16(sent[0:2]); got != CmdCapsAdvertise {
		t.Fatalf("cmdId = 0x%04X, want 0x%04X", got, CmdCapsAdvertise)
	}
	if got := binary.LittleEndian.Uint32(sent[4:8]); got != uint32(wantLen) {
		t.Fatalf("pduLength = %d, want %d", got, wantLen)
	}
	if got := binary.LittleEndian.Uint16(sent[8:10]); got != uint16(len(wantCaps)) {
		t.Fatalf("capsSetCount = %d, want %d", got, len(wantCaps))
	}

	off := 10
	for i, want := range wantCaps {
		ver := binary.LittleEndian.Uint32(sent[off:])
		dataLen := binary.LittleEndian.Uint32(sent[off+4:])
		flags := binary.LittleEndian.Uint32(sent[off+8:])
		if ver != want.ver {
			t.Fatalf("cap[%d] version = 0x%08X, want 0x%08X", i, ver, want.ver)
		}
		if dataLen != 4 {
			t.Fatalf("cap[%d] capsDataLength = %d, want 4", i, dataLen)
		}
		if flags != want.flags {
			t.Fatalf("cap[%d] flags = 0x%08X, want 0x%08X", i, flags, want.flags)
		}
		off += 12
	}
}

// When AVC is disabled (e.g. NoH264), even if a factory was installed, the
// client advertises v10.7..v10.0 with CapsFlagAVCDisabled and v8.1/v8.0 with
// flags=0 so the server uses non-AVC codecs.
func TestSendCapsAdvertiseBuiltInH264DisabledStillOffersV10WithAVCDisabled(t *testing.T) {
	var sent []byte
	h := NewHandler(func(data []byte) error {
		sent = make([]byte, len(data))
		copy(sent, data)
		return nil
	}, slog.New(slog.DiscardHandler))

	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		return &fakeH264Decoder{}, nil
	})
	h.SetAVCEnabled(false)
	if err := h.SendCapsAdvertise(); err != nil {
		t.Fatalf("SendCapsAdvertise error: %v", err)
	}

	const numCaps = 9
	const wantLen = 8 + 2 + numCaps*12
	if len(sent) != wantLen {
		t.Fatalf("sent %d bytes, want %d", len(sent), wantLen)
	}
	off := 10
	for i := 0; i < 7; i++ {
		if flags := binary.LittleEndian.Uint32(sent[off+8:]); flags != CapsFlagAVCDisabled {
			t.Fatalf("cap[%d] flags = 0x%08X, want 0x%08X", i, flags, CapsFlagAVCDisabled)
		}
		off += 12
	}
	if flags81 := binary.LittleEndian.Uint32(sent[off+8:]); flags81 != 0 {
		t.Fatalf("v8.1 flags = 0x%08X, want 0", flags81)
	}
}

func TestWireToSurface1AVC420(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	var gotFrame *H264Frame
	h.OnH264Frame(func(f *H264Frame) {
		gotFrame = f
	})

	// Create 100x100 surface
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 100)
	binary.LittleEndian.PutUint16(createData[4:6], 100)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	// Build AVC420 metablock: 1 region + fake NAL
	numRegions := uint32(1)
	nalPayload := []byte{0x00, 0x00, 0x01, 0x67, 0x42, 0x00, 0x28} // SPS NAL
	metaSize := 4 + 8 + 2 + len(nalPayload)
	meta := make([]byte, metaSize)
	binary.LittleEndian.PutUint32(meta[0:4], numRegions)
	binary.LittleEndian.PutUint16(meta[4:], 0)    // left
	binary.LittleEndian.PutUint16(meta[6:], 0)    // top
	binary.LittleEndian.PutUint16(meta[8:], 100)  // right
	binary.LittleEndian.PutUint16(meta[10:], 100) // bottom
	meta[12] = 26                                 // qpVal
	meta[13] = 85                                 // qualityVal
	copy(meta[14:], nalPayload)

	// Build WireToSurface1 PDU
	wire := make([]byte, 17+len(meta))
	binary.LittleEndian.PutUint16(wire[0:2], 1)           // surfaceId
	binary.LittleEndian.PutUint16(wire[2:4], CodecAVC420) // codecId
	wire[4] = PixelFormatXRGB8888
	binary.LittleEndian.PutUint16(wire[5:7], 0)     // left
	binary.LittleEndian.PutUint16(wire[7:9], 0)     // top
	binary.LittleEndian.PutUint16(wire[9:11], 100)  // right
	binary.LittleEndian.PutUint16(wire[11:13], 100) // bottom
	binary.LittleEndian.PutUint32(wire[13:17], uint32(len(meta)))
	copy(wire[17:], meta)

	h.handleWireToSurface1(wire)

	if gotFrame == nil {
		t.Fatal("H264Frame callback not called")
	}
	if gotFrame.SurfaceID != 1 {
		t.Fatalf("SurfaceID = %d, want 1", gotFrame.SurfaceID)
	}
	if gotFrame.CodecMode != 0 {
		t.Fatalf("CodecMode = %d, want 0 (AVC420)", gotFrame.CodecMode)
	}
	if gotFrame.Left != 0 || gotFrame.Top != 0 || gotFrame.Right != 100 || gotFrame.Bottom != 100 {
		t.Fatalf("destRect = %d,%d,%d,%d want 0,0,100,100", gotFrame.Left, gotFrame.Top, gotFrame.Right, gotFrame.Bottom)
	}
	if len(gotFrame.Regions) != 1 {
		t.Fatalf("regions = %d, want 1", len(gotFrame.Regions))
	}
	if len(gotFrame.NALData) != len(nalPayload) {
		t.Fatalf("NALData = %d bytes, want %d", len(gotFrame.NALData), len(nalPayload))
	}

	// Verify surface pixels are UNCHANGED (H.264 doesn't write to surface)
	surf := h.surfaces[1]
	// Surfaces are initialized to 0xFF (opaque white)
	if surf.Data[0] != 0xFF || surf.Data[1] != 0xFF || surf.Data[2] != 0xFF {
		t.Fatalf("surface pixel was modified by AVC420 — expected unchanged (0xFF)")
	}
}

// fakeH264Decoder returns a fixed picture and records what it was fed, so the
// compositing of a decoded AVC picture is tested without a platform decoder.
type fakeH264Decoder struct {
	frames [][]byte
	closed bool
	pix    []byte
	stride int
	width  int
	height int
	err    error
}

func (d *fakeH264Decoder) Decode(accessUnit []byte) ([]byte, int, int, int, error) {
	d.frames = append(d.frames, append([]byte(nil), accessUnit...))
	if d.err != nil {
		return nil, 0, 0, 0, d.err
	}
	return d.pix, d.stride, d.width, d.height, nil
}

func (d *fakeH264Decoder) Close() { d.closed = true }

func TestAVC420DecodedPictureIsBlittedIntoItsSurface(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	decoder := &fakeH264Decoder{
		pix: []byte{
			1, 2, 3, 255, 4, 5, 6, 255,
			7, 8, 9, 255, 10, 11, 12, 255,
		},
		stride: 8, width: 2, height: 2,
	}
	var created int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		created++
		return decoder, nil
	})
	var delivered []*H264Frame
	h.OnH264Frame(func(f *H264Frame) { delivered = append(delivered, f) })
	var gotX, gotY, gotW, gotH int
	var gotPixels []byte
	h.OnStridedBitmap(func(_ uint16, x, y, w, hh int, data []byte, stride int) {
		gotX, gotY, gotW, gotH = x, y, w, hh
		gotPixels = gotPixels[:0]
		for row := 0; row < hh; row++ {
			gotPixels = append(gotPixels, data[row*stride:row*stride+w*4]...)
		}
	})

	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 100)
	binary.LittleEndian.PutUint16(createData[4:6], 100)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	// One region, a 2x2 destination rectangle, and an access unit the fake
	// decoder records.
	nal := []byte{0x00, 0x00, 0x00, 0x01, 0x65, 0xAA}
	meta := make([]byte, 14+len(nal))
	binary.LittleEndian.PutUint32(meta[0:4], 1)
	binary.LittleEndian.PutUint16(meta[4:], 10)
	binary.LittleEndian.PutUint16(meta[6:], 20)
	binary.LittleEndian.PutUint16(meta[8:], 12)
	binary.LittleEndian.PutUint16(meta[10:], 22)
	meta[12] = 26
	meta[13] = 85
	copy(meta[14:], nal)

	wire := make([]byte, 17+len(meta))
	binary.LittleEndian.PutUint16(wire[0:2], 1)
	binary.LittleEndian.PutUint16(wire[2:4], CodecAVC420)
	wire[4] = PixelFormatXRGB8888
	binary.LittleEndian.PutUint16(wire[5:7], 10)
	binary.LittleEndian.PutUint16(wire[7:9], 20)
	binary.LittleEndian.PutUint16(wire[9:11], 12)
	binary.LittleEndian.PutUint16(wire[11:13], 22)
	binary.LittleEndian.PutUint32(wire[13:17], uint32(len(meta)))
	copy(wire[17:], meta)
	h.handleWireToSurface1(wire)

	if created != 1 {
		t.Fatalf("decoders created = %d, want 1", created)
	}
	if len(decoder.frames) != 1 || !bytes.Equal(decoder.frames[0], nal) {
		t.Fatalf("decoder got %d access units %x, want %x", len(decoder.frames), decoder.frames, nal)
	}
	if len(delivered) != 0 {
		t.Fatal("the pass-through callback ran for a decoded picture")
	}
	if gotX != 10 || gotY != 20 || gotW != 2 || gotH != 2 {
		t.Fatalf("dirty rect = %d,%d %dx%d, want 10,20 2x2", gotX, gotY, gotW, gotH)
	}
	if !bytes.Equal(gotPixels, decoder.pix) {
		t.Fatalf("delivered pixels = %x, want %x", gotPixels, decoder.pix)
	}
	surf := h.surfaces[1]
	stride := int(surf.Width) * 4
	if !bytes.Equal(surf.Data[20*stride+10*4:20*stride+12*4], decoder.pix[:8]) ||
		!bytes.Equal(surf.Data[21*stride+10*4:21*stride+12*4], decoder.pix[8:]) {
		t.Fatal("the decoded picture was not written at its destination rectangle")
	}

	// A second frame reuses the surface's decoder.
	h.handleWireToSurface1(wire)
	if created != 1 || len(decoder.frames) != 2 {
		t.Fatalf("after the second frame: decoders %d, units %d", created, len(decoder.frames))
	}

	// Deleting the surface releases the decoder.
	h.handleDeleteSurface([]byte{1, 0})
	if !decoder.closed {
		t.Fatal("deleting the surface did not close its decoder")
	}
}

func TestAVC420DecoderFailureLeavesTheSurfaceAlone(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	var calls int
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		calls++
		return nil, errors.New("no decoder")
	})
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 100)
	binary.LittleEndian.PutUint16(createData[4:6], 100)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)
	wire := make([]byte, 17+14+4)
	binary.LittleEndian.PutUint16(wire[0:2], 1)
	binary.LittleEndian.PutUint16(wire[2:4], CodecAVC420)
	binary.LittleEndian.PutUint16(wire[9:11], 100)
	binary.LittleEndian.PutUint16(wire[11:13], 100)
	binary.LittleEndian.PutUint32(wire[13:17], 18)
	binary.LittleEndian.PutUint32(wire[17:21], 1)
	binary.LittleEndian.PutUint16(wire[21:23], 0)
	binary.LittleEndian.PutUint16(wire[23:25], 0)
	binary.LittleEndian.PutUint16(wire[25:27], 100)
	binary.LittleEndian.PutUint16(wire[27:29], 100)
	wire[29], wire[30] = 26, 85
	wire[31] = 0x65
	h.handleWireToSurface1(wire)
	// The factory is asked once; a failed surface is not retried per frame.
	h.handleWireToSurface1(wire)
	if calls != 1 {
		t.Fatalf("factory calls = %d, want 1", calls)
	}
	if h.surfaces[1].Data[0] != 0xFF {
		t.Fatal("a failed decoder modified the surface")
	}
}

func TestAVC444IsNotDecodedByTheAVC420Decoder(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	decoder := &fakeH264Decoder{pix: []byte{1, 2, 3, 255}, stride: 4, width: 1, height: 1}
	h.SetH264DecoderFactory(func() (H264Decoder, error) { return decoder, nil })
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 100)
	binary.LittleEndian.PutUint16(createData[4:6], 100)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)
	wire := make([]byte, 17+4)
	binary.LittleEndian.PutUint16(wire[0:2], 1)
	binary.LittleEndian.PutUint16(wire[2:4], CodecAVC444)
	binary.LittleEndian.PutUint16(wire[9:11], 100)
	binary.LittleEndian.PutUint16(wire[11:13], 100)
	binary.LittleEndian.PutUint32(wire[13:17], 4)
	h.handleWireToSurface1(wire)
	if len(decoder.frames) != 0 {
		t.Fatal("an AVC444 frame reached the AVC420 decoder")
	}
}

func TestAVC420FrameBatching(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	var frames []*H264Frame
	h.OnH264Frame(func(f *H264Frame) {
		cp := *f
		cp.NALData = make([]byte, len(f.NALData))
		copy(cp.NALData, f.NALData)
		frames = append(frames, &cp)
	})

	// Create surface
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 100)
	binary.LittleEndian.PutUint16(createData[4:6], 100)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	// Start frame
	startData := make([]byte, 8)
	binary.LittleEndian.PutUint32(startData[4:8], 1) // frameId
	h.handleStartFrame(startData)

	// Send two AVC420 WTS1 PDUs within the frame
	for i := 0; i < 2; i++ {
		meta := make([]byte, 4+8+2+4) // 1 region + 4 bytes fake NAL
		binary.LittleEndian.PutUint32(meta[0:4], 1)
		binary.LittleEndian.PutUint16(meta[4:], 0)
		binary.LittleEndian.PutUint16(meta[6:], 0)
		binary.LittleEndian.PutUint16(meta[8:], 50)
		binary.LittleEndian.PutUint16(meta[10:], 50)
		meta[12] = 26
		meta[13] = 85
		meta[14] = 0x00
		meta[15] = 0x00
		meta[16] = 0x01
		meta[17] = byte(0x65 + i) // different NAL type per frame

		wire := make([]byte, 17+len(meta))
		binary.LittleEndian.PutUint16(wire[0:2], 1)
		binary.LittleEndian.PutUint16(wire[2:4], CodecAVC420)
		wire[4] = PixelFormatXRGB8888
		binary.LittleEndian.PutUint16(wire[5:7], 0)
		binary.LittleEndian.PutUint16(wire[7:9], 0)
		binary.LittleEndian.PutUint16(wire[9:11], 50)
		binary.LittleEndian.PutUint16(wire[11:13], 50)
		binary.LittleEndian.PutUint32(wire[13:17], uint32(len(meta)))
		copy(wire[17:], meta)
		h.handleWireToSurface1(wire)
	}

	// Frames should NOT have been delivered yet (batched)
	if len(frames) != 0 {
		t.Fatalf("frames delivered before EndFrame: %d", len(frames))
	}

	// End frame
	endData := make([]byte, 4)
	binary.LittleEndian.PutUint32(endData[0:4], 1)
	h.handleEndFrame(endData)
	time.Sleep(50 * time.Millisecond) // allow async ACK

	// Now both frames should have been delivered
	if len(frames) != 2 {
		t.Fatalf("frames after EndFrame = %d, want 2", len(frames))
	}
	if frames[0].NALData[3] != 0x65 {
		t.Fatalf("frame[0] NAL type = 0x%02X, want 0x65", frames[0].NALData[3])
	}
	if frames[1].NALData[3] != 0x66 {
		t.Fatalf("frame[1] NAL type = 0x%02X, want 0x66", frames[1].NALData[3])
	}
}

// The progressive codec's tile state is not part of the graphics output. A
// ResetGraphics PDU only resizes that output; Windows keeps sending UPGRADE
// tiles for a surface recreated with the same ID and does not repeat the
// SYNC/CONTEXT blocks of the first pass. Rebuilding the decoder here loses
// those base tiles and leaves the resized desktop black or fragmented.
func TestProgressiveTilesSurviveResetGraphics(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))

	updates := 0
	h.OnStridedBitmap(func(_ uint16, _, _, w, hh int, _ []byte, stride int) {
		if w != 64 || hh != 64 || stride != 64*4 {
			t.Fatalf("update = %dx%d stride %d, want 64x64 stride %d", w, hh, stride, 64*4)
		}
		updates++
	})

	testCreateSurface(h, 1, 64, 64)
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleStream()))
	if updates != 1 {
		t.Fatalf("first pass emitted %d updates, want 1", updates)
	}

	// ResetGraphics resizes the output but not the progressive tile context that
	// later upgrade passes refine, and it is not the end of the surface either.
	reset := make([]byte, 12)
	binary.LittleEndian.PutUint32(reset[0:4], 64)
	binary.LittleEndian.PutUint32(reset[4:8], 64)
	h.handleResetGraphics(reset)

	testCreateSurface(h, 1, 64, 64)
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveUpgradeStream()))
	if updates != 2 {
		t.Fatalf("upgrade after reset emitted %d total updates, want 2", updates)
	}
}

// Windows keeps drawing into the surfaces it had before a ResetGraphics until it
// deletes and recreates each of them, and it fills its bitmap cache from them
// first (SurfaceToCache). Dropping the surfaces on the reset threw those paints
// away, so the cache the server went on to paste from held something the client
// never stored: black rectangles and wrong glyphs over the new desktop.
func TestResetGraphicsKeepsDrawingIntoTheSurfacesTheServerStillUses(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()

	painted := 0
	h.OnStridedBitmap(func(_ uint16, _, _, _, _ int, _ []byte, _ int) { painted++ })

	testCreateSurface(h, 1, 64, 64)
	h.handleWireToSurface1(wireToSurfacePDU(1, CodecUncompressed, 0, 0, 64, 64, make([]byte, 64*64*4)))
	h.handleSurfaceToCache(surfaceToCachePDU(1, 7, 0, 0, 64, 64))
	if painted != 1 || h.cache[7] == nil {
		t.Fatalf("before the reset: %d updates, cache slot 7 held = %v, want 1 and true", painted, h.cache[7] != nil)
	}

	reset := make([]byte, 12)
	binary.LittleEndian.PutUint32(reset[0:4], 128)
	binary.LittleEndian.PutUint32(reset[4:8], 64)
	h.handleResetGraphics(reset)

	h.handleCacheToSurface(cacheToSurfacePDU(7, 1, 0, 0))
	if painted != 2 {
		t.Fatalf("CacheToSurface after the reset painted %d updates in total, want 2: the server pasted a bitmap into the surface it never deleted and the window never saw it", painted)
	}
	if h.surfaces[1] == nil {
		t.Fatal("the reset dropped surface 1, which the server keeps drawing into")
	}
}

func cacheToSurfacePDU(slot, surfaceID, x, y uint16) []byte {
	data := make([]byte, 10)
	binary.LittleEndian.PutUint16(data[0:2], slot)
	binary.LittleEndian.PutUint16(data[2:4], surfaceID)
	binary.LittleEndian.PutUint16(data[4:6], 1)
	binary.LittleEndian.PutUint16(data[6:8], x)
	binary.LittleEndian.PutUint16(data[8:10], y)
	return data
}

func TestProgressiveDoesNotReplayTilesFromAnEarlierFrame(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	testCreateSurface(h, 1, 128, 64)

	start := make([]byte, 8)
	binary.LittleEndian.PutUint32(start[4:8], 1)
	h.handleStartFrame(start)
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStream(2, 128)))
	h.handleEndFrame(make([]byte, 4))

	surface := h.surfaces[1]
	cached := h.progressive.GetCachedTiles(1, 0, 0, 128, 64)
	if len(cached) != 2 {
		t.Fatalf("cached tiles = %d, want 2", len(cached))
	}
	for i := 64 * 4; i < len(surface.Data); i += 4 {
		surface.Data[i], surface.Data[i+1], surface.Data[i+2], surface.Data[i+3] = 1, 2, 3, 0xFF
	}

	binary.LittleEndian.PutUint32(start[4:8], 2)
	h.handleStartFrame(start)
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStream(1, 128)))

	if got := surface.Data[64*4 : 64*4+4]; !bytes.Equal(got, []byte{1, 2, 3, 0xFF}) {
		t.Fatalf("an old tile replaced the current frame's right-hand pixels: %v", got)
	}
}

func TestProgressiveReplaysTilesUpdatedEarlierInFrame(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	testCreateSurface(h, 1, 128, 64)

	start := make([]byte, 8)
	binary.LittleEndian.PutUint32(start[4:8], 1)
	h.handleStartFrame(start)
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStream(2, 128)))
	h.handleEndFrame(make([]byte, 4))

	binary.LittleEndian.PutUint32(start[4:8], 2)
	h.handleStartFrame(start)
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStreamAt(0, 1, 64)))
	surface := h.surfaces[1]
	copy(surface.Data[:4], []byte{1, 2, 3, 0xFF})
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStreamAt(1, 1, 128)))

	if got := surface.Data[:4]; !bytes.Equal(got, []byte{128, 128, 128, 0xFF}) {
		t.Fatalf("a tile updated earlier in the frame was not replayed: %v", got)
	}
}

func TestProgressiveOutOfFramePDUsDoNotShareTiles(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()
	testCreateSurface(h, 1, 64, 64)

	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStreamAt(0, 1, 32)))
	surface := h.surfaces[1]
	copy(surface.Data[40*4:40*4+4], []byte{1, 2, 3, 0xFF})
	h.handleWireToSurface2(testWireToSurface2(1, testProgressiveSimpleTilesStreamAt(0, 0, 64)))

	if got := surface.Data[40*4 : 40*4+4]; !bytes.Equal(got, []byte{1, 2, 3, 0xFF}) {
		t.Fatalf("a tile from an earlier out-of-frame PDU replaced newer pixels: %v", got)
	}
}

func testCreateSurface(h *Handler, id, width, height uint16) {
	data := make([]byte, 7)
	binary.LittleEndian.PutUint16(data[0:2], id)
	binary.LittleEndian.PutUint16(data[2:4], width)
	binary.LittleEndian.PutUint16(data[4:6], height)
	data[6] = PixelFormatXRGB8888
	h.handleCreateSurface(data)
}

func testWireToSurface2(surfaceID uint16, bitmap []byte) []byte {
	data := make([]byte, 13+len(bitmap))
	binary.LittleEndian.PutUint16(data[0:2], surfaceID)
	binary.LittleEndian.PutUint16(data[2:4], CodecProgressive)
	binary.LittleEndian.PutUint32(data[4:8], 7)
	data[8] = PixelFormatXRGB8888
	binary.LittleEndian.PutUint32(data[9:13], uint32(len(bitmap)))
	copy(data[13:], bitmap)
	return data
}

// Progressive block types (MS-RDPEGFX 2.2.4.2).
const (
	testProgressiveSyncBlock        = 0xCCC0
	testProgressiveContextBlock     = 0xCCC1
	testProgressiveFrameBeginBlock  = 0xCCC2
	testProgressiveFrameEndBlock    = 0xCCC3
	testProgressiveRegionBlock      = 0xCCC4
	testProgressiveTileSimpleBlock  = 0xCCC5
	testProgressiveTileUpgradeBlock = 0xCCC7
)

func testProgressiveBlock(kind uint16, body []byte) []byte {
	block := make([]byte, 6+len(body))
	binary.LittleEndian.PutUint16(block[0:2], kind)
	binary.LittleEndian.PutUint32(block[2:6], uint32(len(block)))
	copy(block[6:], body)
	return block
}

func testProgressiveSimpleStream() []byte {
	return testProgressiveSimpleTilesStream(1, 64)
}

func testProgressiveSimpleTilesStream(tileCount, width int) []byte {
	return testProgressiveSimpleTilesStreamAt(0, tileCount, width)
}

func testProgressiveSimpleTilesStreamAt(first, tileCount, width int) []byte {
	sync := make([]byte, 8)
	binary.LittleEndian.PutUint32(sync[0:4], 0xCACCACCA)
	binary.LittleEndian.PutUint32(sync[4:8], 0x00000100)
	context := make([]byte, 8)
	binary.LittleEndian.PutUint16(context[4:6], 64)

	var tiles []byte
	for index := range tileCount {
		body := make([]byte, 16)
		binary.LittleEndian.PutUint16(body[3:5], uint16(first+index))
		tiles = append(tiles, testProgressiveBlock(testProgressiveTileSimpleBlock, body)...)
	}
	region := make([]byte, 12+8+5)
	region[0] = 64
	binary.LittleEndian.PutUint16(region[1:3], 1)
	region[3] = 1
	binary.LittleEndian.PutUint16(region[6:8], uint16(tileCount))
	binary.LittleEndian.PutUint32(region[8:12], uint32(len(tiles)))
	binary.LittleEndian.PutUint16(region[16:18], uint16(width))
	binary.LittleEndian.PutUint16(region[18:20], 64)
	region = append(region, tiles...)

	stream := testProgressiveBlock(testProgressiveSyncBlock, sync)
	stream = append(stream, testProgressiveBlock(testProgressiveContextBlock, context)...)
	stream = append(stream, testProgressiveFrameBegin(0)...)
	stream = append(stream, testProgressiveBlock(testProgressiveRegionBlock, region)...)
	return append(stream, testProgressiveBlock(testProgressiveFrameEndBlock, nil)...)
}

func testProgressiveUpgradeStream() []byte {
	upgrade := make([]byte, 20)
	upgrade[7] = 0xFF // full quality: no progressive quantization

	stream := testProgressiveFrameBegin(1)
	stream = append(stream, testProgressiveRegion(testProgressiveTileUpgradeBlock, upgrade)...)
	return append(stream, testProgressiveBlock(testProgressiveFrameEndBlock, nil)...)
}

func testProgressiveFrameBegin(frame uint32) []byte {
	body := make([]byte, 6)
	binary.LittleEndian.PutUint32(body[0:4], frame)
	binary.LittleEndian.PutUint16(body[4:6], 1)
	return testProgressiveBlock(testProgressiveFrameBeginBlock, body)
}

func testProgressiveRegion(tileType uint16, tileBody []byte) []byte {
	tile := testProgressiveBlock(tileType, tileBody)
	region := make([]byte, 12+8+5)
	region[0] = 64 // tile size
	binary.LittleEndian.PutUint16(region[1:3], 1)
	region[3] = 1 // one quantization table
	binary.LittleEndian.PutUint16(region[6:8], 1)
	binary.LittleEndian.PutUint32(region[8:12], uint32(len(tile)))
	binary.LittleEndian.PutUint16(region[12:14], 0)
	binary.LittleEndian.PutUint16(region[14:16], 0)
	binary.LittleEndian.PutUint16(region[16:18], 64)
	binary.LittleEndian.PutUint16(region[18:20], 64)
	region = append(region, tile...)
	return testProgressiveBlock(testProgressiveRegionBlock, region)
}

// A server that codes the whole surface and names only the changed part sends
// a picture addressed in surface coordinates: the rectangle's pixels must come
// from where the rectangle lies, not from the picture's top-left corner.
func TestAVC420SurfaceSizedPictureIsReadAtTheRegion(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	const size = 8
	pix := make([]byte, size*size*4)
	for i := 0; i < len(pix); i += 4 {
		pix[i], pix[i+3] = byte(i/4), 255
	}
	h.SetH264DecoderFactory(func() (H264Decoder, error) {
		return &fakeH264Decoder{pix: pix, stride: size * 4, width: size, height: size}, nil
	})
	type update struct{ x, y, w, h int }
	var updates []update
	h.OnStridedBitmap(func(_ uint16, x, y, w, hh int, _ []byte, _ int) { updates = append(updates, update{x, y, w, hh}) })
	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], size)
	binary.LittleEndian.PutUint16(createData[4:6], size)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	// Destination (2,3)-(6,7), one region (4,4)-(6,6) inside it.
	nal := []byte{0, 0, 0, 1, 0x65, 0xAA}
	meta := make([]byte, 14+len(nal))
	binary.LittleEndian.PutUint32(meta[0:4], 1)
	for i, v := range []uint16{4, 4, 6, 6} {
		binary.LittleEndian.PutUint16(meta[4+i*2:], v)
	}
	copy(meta[14:], nal)
	wire := make([]byte, 17+len(meta))
	binary.LittleEndian.PutUint16(wire[0:2], 1)
	binary.LittleEndian.PutUint16(wire[2:4], CodecAVC420)
	wire[4] = PixelFormatXRGB8888
	for i, v := range []uint16{2, 3, 6, 7} {
		binary.LittleEndian.PutUint16(wire[5+i*2:], v)
	}
	binary.LittleEndian.PutUint32(wire[13:17], uint32(len(meta)))
	copy(wire[17:], meta)
	h.handleWireToSurface1(wire)

	if len(updates) != 1 || updates[0] != (update{4, 4, 2, 2}) {
		t.Fatalf("updates = %v, want one at 4,4 2x2", updates)
	}
	surf := h.surfaces[1]
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			got := surf.Data[(y*size+x)*4]
			inside := x >= 4 && x < 6 && y >= 4 && y < 6
			if inside && got != pix[(y*size+x)*4] {
				t.Fatalf("pixel %d,%d = %d, want the picture's own %d", x, y, got, pix[(y*size+x)*4])
			}
			if !inside && got != 0xFF {
				t.Fatalf("pixel %d,%d outside the region was modified", x, y)
			}
		}
	}
}

// TestWireToSurface2ProgressiveTileSimpleDifference verifies end-to-end EGFX
// WireToSurface2 handling when a server (such as xrdp 0.10 / librfxcodec) sends
// RFX_PROGRESSIVE_TILE_SIMPLE frames with RFX_TILE_DIFFERENCE (flags & 0x01)
// across incrementing codecContextIds on the same surface.
func TestWireToSurface2ProgressiveTileSimpleDifference(t *testing.T) {
	h := NewHandler(func([]byte) error { return nil }, slog.New(slog.DiscardHandler))
	defer h.Close()

	createData := make([]byte, 7)
	binary.LittleEndian.PutUint16(createData[0:2], 1)
	binary.LittleEndian.PutUint16(createData[2:4], 64)
	binary.LittleEndian.PutUint16(createData[4:6], 64)
	createData[6] = PixelFormatXRGB8888
	h.handleCreateSurface(createData)

	// Encode a single RLGR1 coefficient at extrapolate LL3[0] (index 4015).
	encodeLL3 := func(val int16) []byte {
		var out []byte
		var cur byte
		var nbits uint
		writeBit := func(b uint32) {
			cur = (cur << 1) | byte(b&1)
			nbits++
			if nbits == 8 {
				out = append(out, cur)
				cur = 0
				nbits = 0
			}
		}
		writeBits := func(v, count uint32) {
			for i := int(count) - 1; i >= 0; i-- {
				writeBit((v >> uint(i)) & 1)
			}
		}
		k, kp, kr := uint32(1), uint32(8), uint32(1)
		run := uint32(4015)
		for run >= (1 << k) {
			writeBit(0)
			run -= 1 << k
			kp = min(kp+4, 80)
			k = kp >> 3
		}
		writeBit(1)
		writeBits(run, k)
		var mag uint32
		if val < 0 {
			writeBit(1)
			mag = uint32(-int32(val)) - 1
		} else {
			writeBit(0)
			mag = uint32(val) - 1
		}
		for i := uint32(0); i < (mag >> kr); i++ {
			writeBit(1)
		}
		writeBit(0)
		writeBits(mag&((1<<kr)-1), kr)
		if nbits > 0 {
			out = append(out, cur<<(8-nbits))
		}
		return out
	}

	makeSimpleRegion := func(flags byte, yData []byte) []byte {
		tileBody := make([]byte, 16+len(yData))
		tileBody[7] = flags
		binary.LittleEndian.PutUint16(tileBody[8:10], uint16(len(yData)))
		copy(tileBody[16:], yData)
		tile := testProgressiveBlock(testProgressiveTileSimpleBlock, tileBody)

		region := make([]byte, 12+8+5)
		region[0] = 64
		binary.LittleEndian.PutUint16(region[1:3], 1)
		region[3] = 1    // numQuants
		region[5] = 0x01 // RFX_DWT_REDUCE_EXTRAPOLATE
		binary.LittleEndian.PutUint16(region[6:8], 1)
		binary.LittleEndian.PutUint32(region[8:12], uint32(len(tile)))
		binary.LittleEndian.PutUint16(region[16:18], 64)
		binary.LittleEndian.PutUint16(region[18:20], 64)
		for i := 20; i < 25; i++ {
			region[i] = 0x66 // quant=6 → shift=5
		}
		region = append(region, tile...)
		return testProgressiveBlock(testProgressiveRegionBlock, region)
	}

	sendWTS2 := func(ctxID uint32, stream []byte) {
		pdu := make([]byte, 13+len(stream))
		binary.LittleEndian.PutUint16(pdu[0:2], 1)
		binary.LittleEndian.PutUint16(pdu[2:4], CodecProgressive)
		binary.LittleEndian.PutUint32(pdu[4:8], ctxID)
		pdu[8] = PixelFormatXRGB8888
		binary.LittleEndian.PutUint32(pdu[9:13], uint32(len(stream)))
		copy(pdu[13:], stream)
		h.handleWireToSurface2(pdu)
	}

	// Frame 0: initial non-diff TILE_SIMPLE with Y = -80 → RGB(48, 48, 48).
	syncBody := make([]byte, 8)
	binary.LittleEndian.PutUint32(syncBody[0:4], 0xCACCACCA)
	binary.LittleEndian.PutUint32(syncBody[4:8], 0x00000100)
	ctxBody := make([]byte, 8)
	binary.LittleEndian.PutUint16(ctxBody[4:6], 64)
	stream0 := testProgressiveBlock(testProgressiveSyncBlock, syncBody)
	stream0 = append(stream0, testProgressiveBlock(testProgressiveContextBlock, ctxBody)...)
	stream0 = append(stream0, testProgressiveFrameBegin(0)...)
	stream0 = append(stream0, makeSimpleRegion(0x00, encodeLL3(-80))...)
	stream0 = append(stream0, testProgressiveBlock(testProgressiveFrameEndBlock, nil)...)
	sendWTS2(1, stream0)

	// Frame 1: RFX_TILE_DIFFERENCE with zero delta on a new codecContextId.
	stream1 := testProgressiveFrameBegin(1)
	stream1 = append(stream1, makeSimpleRegion(0x01, nil)...)
	stream1 = append(stream1, testProgressiveBlock(testProgressiveFrameEndBlock, nil)...)
	sendWTS2(2, stream1)

	surf := h.surfaces[1]
	mid := (32*64 + 32) * 4
	if surf.Data[mid] != 48 || surf.Data[mid+1] != 48 || surf.Data[mid+2] != 48 {
		t.Fatalf("surface center pixel after zero-delta TILE_SIMPLE diff = (%d,%d,%d), want (48,48,48)",
			surf.Data[mid], surf.Data[mid+1], surf.Data[mid+2])
	}
}
